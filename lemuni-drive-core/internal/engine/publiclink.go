package engine

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// ---------- 访问链接（docs/spec.md §8.5） ----------

const (
	// MaxPublicLinkExport 是一次导出访问链接的文件数上限（HTTP 接口默认与最大都是它）。
	MaxPublicLinkExport = 100000
	// maxExportWalk 是导出时遍历的条目（含目录）上限，防止只有空目录的超大树把遍历拖得没完没了。
	maxExportWalk = 1000000
	// exportDepth 是递归导出的最大层数（实际上不限：对象存储的「目录」只是前缀）。
	exportDepth = 1 << 16
)

// 导出格式。
const (
	ExportTXT = "txt"
	ExportCSV = "csv"
)

// PublicLinkResult 是 Engine.PublicLink 的结果：地址 + 这次顺带判断的公共读状态（nil 表示判断不了）。
type PublicLinkResult struct {
	vfs.PublicLink
	Public *bool
}

// PublicLinkExport 是导出访问链接的选项。
type PublicLinkExport struct {
	Link      vfs.PublicLinkOptions
	Format    string // ExportTXT（默认）或 ExportCSV
	Recursive bool
	// Limit 是最多导出的文件数；<= 0 或超过 MaxPublicLinkExport 时取 MaxPublicLinkExport。
	Limit int
	// Ready 在开始往 w 写之前调用一次：文件已列完、第一个地址已生成成功（参数不对的错误在这之前返回）。
	// HTTP 接口在这里写响应头（数量、是否截断）。可以为 nil。
	Ready func(count int, truncated bool)
}

// PublicLinkExportResult 是导出的结果。
type PublicLinkExportResult struct {
	Count     int  // 实际写出的地址数
	Truncated bool // 文件数超过 Limit，只导出了前 Limit 个
}

// publicLinker 取 l 所在存储的 PublicLinker。
func publicLinker(ctx context.Context, l *loc) (vfs.Storage, vfs.PublicLinker, error) {
	st, err := l.storage(ctx)
	if err != nil {
		return nil, nil, err
	}
	lk, ok := st.(vfs.PublicLinker)
	if !ok {
		return nil, nil, vfs.Errorf("public_link", l.uni(l.inner), vfs.ErrNotSupported, "该存储不支持生成访问链接")
	}
	return st, lk, nil
}

// PublicLinkInfo 返回生成访问链接前要展示的信息（权限、可选域名、有效期上限）。path 可以是文件或目录；需要 read。
func (e *Engine) PublicLinkInfo(ctx context.Context, p *Principal, path string) (vfs.PublicLinkInfo, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return vfs.PublicLinkInfo{}, err
	}
	l, err := e.locate(ctx, a, path, PermRead)
	if err != nil {
		return vfs.PublicLinkInfo{}, err
	}
	_, lk, err := publicLinker(ctx, l)
	if err != nil {
		return vfs.PublicLinkInfo{}, err
	}
	info, err := lk.PublicLinkInfo(ctx, l.inner)
	l.inst.noteErr(err)
	if err != nil {
		return vfs.PublicLinkInfo{}, err
	}
	if info.Domains == nil {
		info.Domains = []vfs.LinkDomain{}
	}
	return info, nil
}

// checkPublicLinkOptions 校验与驱动无关的参数。
func checkPublicLinkOptions(uni string, opt vfs.PublicLinkOptions) error {
	if opt.Signed && opt.Expires < time.Second {
		return vfs.Errorf("public_link", uni, vfs.ErrInvalidArgument, "带签名的地址请设置有效期")
	}
	if opt.Expires < 0 {
		return vfs.Errorf("public_link", uni, vfs.ErrInvalidArgument, "有效期不能为负数")
	}
	if opt.Filename != "" {
		if err := vfs.ValidName(opt.Filename); err != nil {
			return err
		}
	}
	return nil
}

func publicLinkDetail(opt vfs.PublicLinkOptions) map[string]any {
	d := map[string]any{"domain": opt.Domain, "signed": opt.Signed}
	if opt.Signed {
		d["expires_seconds"] = int64(opt.Expires / time.Second)
		if opt.Download {
			d["download"] = true
		}
	}
	return d
}

// PublicLink 为文件生成访问链接（交给别人用的地址）。需要 write（与创建分享一样：数据会公开出去），记审计 link.public
// （路径、域名、是否签名、有效期；不记地址本身）。
func (e *Engine) PublicLink(ctx context.Context, p *Principal, path string, opt vfs.PublicLinkOptions) (PublicLinkResult, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return PublicLinkResult{}, err
	}
	l, err := e.locate(ctx, a, path, PermWrite)
	if err != nil {
		return PublicLinkResult{}, err
	}
	uni := l.uni(l.inner)
	var res PublicLinkResult
	err = func() error {
		if err := checkPublicLinkOptions(uni, opt); err != nil {
			return err
		}
		if !opt.Signed {
			opt.Expires, opt.Download, opt.Filename = 0, false, ""
		}
		if l.inner == "/" {
			return vfs.Errorf("public_link", uni, vfs.ErrIsDir, "是目录，请用「导出访问链接」")
		}
		_, lk, err := publicLinker(ctx, l)
		if err != nil {
			return err
		}
		link, err := lk.PublicLink(ctx, l.inner, opt)
		l.inst.noteErr(err)
		if err != nil {
			return err
		}
		res.PublicLink = link
		// 顺带判断公共读（界面据此提示「不带签名的地址别人打不开」）；判断不了不影响结果
		if info, err := lk.PublicLinkInfo(ctx, l.inner); err == nil {
			res.Public = info.Public
		}
		return nil
	}()
	detail := publicLinkDetail(opt)
	if res.Domain != "" {
		detail["domain"] = res.Domain
	}
	e.audit(ctx, p, auditRec{action: audit.ActLinkPublic, path: uni, detail: detail}, err)
	return res, err
}

// ExportPublicLinks 把目录 dir 以下全部文件的访问链接写进 w（txt 每行一个地址；csv 带 UTF-8 BOM 与表头
// path,name,size,url,expires）。需要对目录有 write；子路径上权限不足 write 的文件跳过；内部目录不导出。
// 签名在本机计算：驱动实现 vfs.PublicLinkExporter 时只查一次域名，否则逐个调用 PublicLink。
// 记审计 link.public_export（目录、数量、域名、签名、有效期）。
func (e *Engine) ExportPublicLinks(ctx context.Context, p *Principal, dir string, opt PublicLinkExport, w io.Writer) (PublicLinkExportResult, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return PublicLinkExportResult{}, err
	}
	l, err := e.locate(ctx, a, dir, PermWrite)
	if err != nil {
		return PublicLinkExportResult{}, err
	}
	uni := l.uni(l.inner)
	var res PublicLinkExportResult
	err = e.exportPublicLinks(ctx, a, l, &opt, w, &res)
	detail := publicLinkDetail(opt.Link)
	detail["count"] = res.Count
	detail["format"] = opt.Format
	detail["recursive"] = opt.Recursive
	if res.Truncated {
		detail["truncated"] = true
	}
	e.audit(ctx, p, auditRec{action: audit.ActLinkPublicExport, path: uni, detail: detail}, err)
	return res, err
}

func (e *Engine) exportPublicLinks(ctx context.Context, a *access, l *loc, opt *PublicLinkExport, w io.Writer, res *PublicLinkExportResult) error {
	uni := l.uni(l.inner)
	switch opt.Format {
	case "":
		opt.Format = ExportTXT
	case ExportTXT, ExportCSV:
	default:
		return vfs.Errorf("public_link", uni, vfs.ErrInvalidArgument, "导出格式只能是 txt 或 csv")
	}
	if opt.Limit <= 0 || opt.Limit > MaxPublicLinkExport {
		opt.Limit = MaxPublicLinkExport
	}
	if err := checkPublicLinkOptions(uni, opt.Link); err != nil {
		return err
	}
	if !opt.Link.Signed {
		opt.Link.Expires, opt.Link.Download, opt.Link.Filename = 0, false, ""
	}
	// 批量导出时每个文件用自己的名字做附件名
	opt.Link.Filename = ""
	st, lk, err := publicLinker(ctx, l)
	if err != nil {
		return err
	}
	if l.inner != "/" {
		ent, err := e.stat(ctx, a, uni)
		if err != nil {
			return err
		}
		if !ent.IsDir {
			return vfs.Errorf("public_link", uni, vfs.ErrNotDir, "不是目录，单个文件请用「生成访问链接」")
		}
	}

	// 1. 列出文件（网络请求都在这一步；地址在本机生成）
	var files []Entry
	depth := 1
	if opt.Recursive {
		depth = exportDepth
	}
	walkTrunc, err := e.walk(ctx, a, uni, depth, maxExportWalk, func(ent Entry, _ int) (bool, error) {
		if ent.IsDir {
			return true, nil
		}
		inner := innerOf(l, ent.Path)
		if inner == "" || vfs.IsInternal(inner) || a.perm(l.inst, ent.Path) < PermWrite {
			return false, nil
		}
		if len(files) >= opt.Limit {
			res.Truncated = true
			return false, errStop
		}
		files = append(files, ent)
		return false, nil
	})
	if err != nil {
		return err
	}
	if walkTrunc {
		res.Truncated = true
	}

	// 2. 准备生成函数
	var gen vfs.PublicLinkFunc
	if ex, ok := st.(vfs.PublicLinkExporter); ok {
		gen, err = ex.PublicLinkBatch(ctx, l.inner, opt.Link)
		l.inst.noteErr(err)
		if err != nil {
			return err
		}
	} else {
		gen = func(ctx context.Context, p string) (vfs.PublicLink, error) { return lk.PublicLink(ctx, p, opt.Link) }
	}

	// 3. 先生成第一个，参数不对（域名、有效期）在写出任何内容之前报错
	var first vfs.PublicLink
	start := 0
	for start < len(files) {
		first, err = gen(ctx, innerOf(l, files[start].Path))
		if err == nil {
			break
		}
		if !errors.Is(err, vfs.ErrNotExist) {
			l.inst.noteErr(err)
			return err
		}
		start++ // 列完之后被删掉的文件跳过
	}
	if start > 0 {
		files = files[start:]
	}
	if opt.Ready != nil {
		opt.Ready(len(files), res.Truncated)
	}

	// 4. 写出
	var cw *csv.Writer
	if opt.Format == ExportCSV {
		if _, err := io.WriteString(w, "\uFEFF"); err != nil {
			return err
		}
		cw = csv.NewWriter(w)
		if err := cw.Write([]string{"path", "name", "size", "url", "expires"}); err != nil {
			return err
		}
	}
	for i, ent := range files {
		link := first
		if i > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			link, err = gen(ctx, innerOf(l, ent.Path))
			if err != nil {
				if errors.Is(err, vfs.ErrNotExist) {
					continue
				}
				l.inst.noteErr(err)
				return err
			}
		}
		if cw != nil {
			exp := ""
			if !link.Expires.IsZero() {
				exp = link.Expires.UTC().Format(time.RFC3339)
			}
			if err := cw.Write([]string{audit.SafeCell(ent.Path), audit.SafeCell(ent.Name), strconv.FormatInt(ent.Size, 10), link.URL, exp}); err != nil {
				return err
			}
			if res.Count%1000 == 999 {
				cw.Flush()
				if err := cw.Error(); err != nil {
					return err
				}
			}
		} else if _, err := io.WriteString(w, link.URL+"\n"); err != nil {
			return err
		}
		res.Count++
	}
	if cw != nil {
		cw.Flush()
		return cw.Error()
	}
	return nil
}

// innerOf 把 l 所在存储里的统一路径换成存储内路径；不在这个存储里时返回空。
func innerOf(l *loc, uni string) string {
	if strings.EqualFold(uni, l.prefix) {
		return "/"
	}
	if len(uni) > len(l.prefix) && strings.EqualFold(uni[:len(l.prefix)], l.prefix) && uni[len(l.prefix)] == '/' {
		return uni[len(l.prefix):]
	}
	return ""
}
