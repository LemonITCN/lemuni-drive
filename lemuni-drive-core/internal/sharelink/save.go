package sharelink

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// SaveRequest 是 POST /shares/save 与 MCP save_share 的输入。
type SaveRequest struct {
	Text     string   `json:"text"`
	Password string   `json:"password,omitempty"`
	Index    *int     `json:"index,omitempty"`
	Paths    []string `json:"paths,omitempty"`
	All      bool     `json:"all,omitempty"`
	Include  []string `json:"include,omitempty"`
	Exclude  []string `json:"exclude,omitempty"`
	// Target 是目标目录（统一路径 /<存储>/<目录>，不存在时创建）。
	Target   string `json:"target"`
	Conflict string `json:"conflict,omitempty"`
	// ViaStorage 跨网盘时的中转存储（同网盘时忽略）。
	ViaStorage string `json:"via_storage,omitempty"`
}

// Save 校验并创建 share_save 任务（spec §8.4「转存」）。立即返回任务，进度经任务接口与事件流。
func (s *Service) Save(ctx context.Context, p *engine.Principal, req SaveRequest) (engine.Task, error) {
	if p == nil {
		return engine.Task{}, vfs.Errorf("share", "", vfs.ErrPermission, "缺少身份")
	}
	if s.tasks == nil {
		return engine.Task{}, apierr.New(apierr.CodeNotSupported, "传输任务未启用")
	}
	if ok, wait := s.save.allow(acctKey(p)); !ok {
		return engine.Task{}, apierr.New(apierr.CodeRateLimited, "转存过于频繁（每分钟最多 10 次），请稍后再试").WithRetry(wait)
	}
	l, err := s.prepare(ctx, req.Text, req.Password, req.Index)
	if err != nil {
		return engine.Task{}, err
	}
	task, spec, n, err := s.save1(ctx, p, l, req)
	detail := map[string]any{"provider": l.Provider, "share_id": l.ref.ID, "entries": n}
	if spec.Share != nil {
		detail["staged"] = spec.Share.Staged
		detail["opener"] = spec.Share.Opener
		detail["all"] = spec.Share.All
	}
	if task.ID != "" {
		detail["task_id"] = task.ID
	}
	s.eng.Audit(ctx, p, actSave, l.URL, req.Target, 0, err, detail)
	return task, err
}

func (s *Service) save1(ctx context.Context, p *engine.Principal, l Link, req SaveRequest) (engine.Task, engine.TaskSpec, int, error) {
	var spec engine.TaskSpec
	if strings.TrimSpace(req.Target) == "" {
		return engine.Task{}, spec, 0, apierr.BadRequest("请给出目标目录 target（形如 /<存储名>/<目录>）")
	}
	if req.All && len(req.Paths) > 0 {
		return engine.Task{}, spec, 0, apierr.BadRequest("paths 与 all 只能给一个")
	}
	if !req.All && len(req.Paths) == 0 {
		return engine.Task{}, spec, 0, apierr.BadRequest("请给出要转存的分享内路径 paths，或 all=true 转存全部")
	}
	if len(req.Paths) > MaxSavePaths {
		return engine.Task{}, spec, 0, apierr.BadRequest("一次最多转存 %d 个路径", MaxSavePaths)
	}
	conflict := engine.Conflict(strings.TrimSpace(req.Conflict))
	switch conflict {
	case "":
		conflict = engine.ConflictRename
	case engine.ConflictRename, engine.ConflictSkip, engine.ConflictOverwrite, engine.ConflictError:
	default:
		return engine.Task{}, spec, 0, apierr.BadRequest("conflict 只能是 rename / skip / overwrite / error")
	}
	paths := make([]string, 0, len(req.Paths))
	seen := map[string]bool{}
	for _, raw := range req.Paths {
		c, err := normSharePath(raw)
		if err != nil {
			return engine.Task{}, spec, 0, err
		}
		if !seen[c] {
			seen[c] = true
			paths = append(paths, c)
		}
	}

	// 目标：要求 write（只读存储同样拒绝）
	dst, err := s.eng.Locate(ctx, p, req.Target, engine.PermWrite)
	if err != nil {
		return engine.Task{}, spec, 0, err
	}
	if vfs.IsUnder(dst.Inner(), StagingRoot) {
		return engine.Task{}, spec, 0, apierr.Newf(apierr.CodeInvalidPath, "不能转存到中转目录 %s 里", StagingRoot)
	}
	prov, _ := vfs.LookupShareProvider(l.Provider)

	// 同网盘：目标存储自己就能在网盘服务端转存；否则跨网盘，先转存到中转存储
	opener, staged := "", false
	if si, err := s.storageByName(ctx, p, dst.StorageName()); err == nil && si.Driver == l.Provider {
		st, serr := dst.Storage(ctx)
		if serr != nil {
			return engine.Task{}, spec, 0, serr
		}
		if _, ok := st.(vfs.ShareSaver); ok {
			opener = si.Name
		}
	}
	if opener == "" {
		staged = true
		name, err := s.stagingStorage(ctx, p, prov, l.Provider, req.ViaStorage)
		if err != nil {
			return engine.Task{}, spec, 0, err
		}
		opener = name
	}

	// 用执行转存的那个存储打开分享：顺便校验提取码与所选路径都存在
	sess, err := s.openWith(ctx, p, l, opener)
	if err != nil {
		return engine.Task{}, spec, 0, err
	}
	sel, err := s.Select(ctx, sess, l, paths, req.All)
	if err != nil {
		s.dropOnShareErr(p, l, opener, err)
		return engine.Task{}, spec, 0, err
	}
	if len(sel) == 0 {
		return engine.Task{}, spec, 0, apierr.BadRequest("分享里没有可转存的条目")
	}
	// 容量预检：能算出所选总大小、网盘也给出剩余空间时才比较
	var total int64 = -1
	if req.All && sess.Info().TotalSize >= 0 {
		total = sess.Info().TotalSize
	} else if t := knownSize(sel); t >= 0 {
		total = t
	}
	if total > 0 {
		if err := s.quotaCheck(ctx, p, req.Target, total); err != nil {
			return engine.Task{}, spec, len(sel), err
		}
		if staged {
			if err := s.quotaCheck(ctx, p, "/"+opener, total); err != nil {
				return engine.Task{}, spec, len(sel), err
			}
		}
	}

	spec = engine.TaskSpec{Kind: "share_save", Src: l.URL, Dst: dst.Path(), Conflict: conflict, Include: req.Include, Exclude: req.Exclude,
		Share: &engine.ShareTaskSpec{Provider: l.Provider, ID: l.ref.ID, SubPath: l.ref.SubPath, Title: clean(sess.Info().Title),
			Paths: paths, All: req.All, Opener: opener, Staged: staged}}
	task, err := s.tasks.CreateShareSave(ctx, p, spec, l.ref.Password)
	return task, spec, len(sel), err
}

// stagingStorage 选跨网盘的中转存储：via_storage（必须是该网盘、调用者有 write、能转存），
// 否则调用者可写的同网盘存储里按名字第一个能转存的。
func (s *Service) stagingStorage(ctx context.Context, p *engine.Principal, prov vfs.ShareProvider, provider, via string) (string, error) {
	via = strings.Trim(strings.TrimSpace(via), "/")
	check := func(name string) error {
		_, st, err := s.storageOf(ctx, p, name, engine.PermWrite)
		if err != nil {
			return err
		}
		_, okO := st.(vfs.ShareOpener)
		_, okS := st.(vfs.ShareSaver)
		if !okO || !okS {
			return vfs.Errorf("share", "/"+name, vfs.ErrNotSupported, "存储 %s 不能转存分享", name)
		}
		return nil
	}
	if via != "" {
		si, err := s.storageByName(ctx, p, via)
		if err != nil {
			return "", err
		}
		if si.Driver != provider {
			return "", apierr.Newf(apierr.CodeInvalidConfig, "中转存储 via_storage 必须是%s存储（%s 是 %s）", prov.Name, si.Name, si.Driver)
		}
		if err := check(si.Name); err != nil {
			return "", err
		}
		return si.Name, nil
	}
	cands, err := s.candidates(ctx, p, provider, engine.PermWrite)
	if err != nil {
		return "", err
	}
	for _, si := range cands {
		if check(si.Name) == nil {
			return si.Name, nil
		}
	}
	return "", apierr.Newf(apierr.CodeNotSupported,
		"目标不是%s：跨网盘转存要先存进一个你有写权限、已登录的%s存储做中转，再复制过去。请先添加这样的存储，或改为转存到%s存储",
		prov.Name, prov.Name, prov.Name)
}

func knownSize(sel []vfs.ShareEntry) int64 {
	var t int64
	for _, e := range sel {
		if e.IsDir || e.Size < 0 {
			return -1
		}
		t += e.Size
	}
	return t
}

// QuotaCheck 剩余空间不够时报 quota_exceeded；存储不给容量时不检查（任务展开后再查一次用）。
func (s *Service) QuotaCheck(ctx context.Context, p *engine.Principal, path string, need int64) error {
	return s.quotaCheck(ctx, p, path, need)
}

// quotaCheck 剩余空间明显不够时报 quota_exceeded；网盘不给容量时不检查。
func (s *Service) quotaCheck(ctx context.Context, p *engine.Principal, path string, need int64) error {
	q, err := s.eng.Quota(ctx, p, path)
	if err != nil || q.Total <= 0 || q.Free < 0 {
		return nil
	}
	if q.Free < need {
		return vfs.Errorf("share", path, vfs.ErrQuotaExceeded, "空间不足：需要 %s，%s 只剩 %s", human(need), path, human(q.Free))
	}
	return nil
}

func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// ---------- 给 internal/transfer 用 ----------

// TaskLink 由任务定义与（解密后的）提取码还原链接。
func TaskLink(spec engine.TaskSpec, password string) Link {
	sh := spec.Share
	if sh == nil {
		return Link{}
	}
	ref := vfs.ShareRef{Provider: sh.Provider, URL: spec.Src, ID: sh.ID, Password: password, SubPath: sh.SubPath}
	return Link{Provider: sh.Provider, ProviderName: knownName(sh.Provider), Supported: true, URL: spec.Src, ID: sh.ID,
		HasPassword: password != "", SubPath: sh.SubPath, ref: ref}
}

// OpenFor 以指定存储的身份打开分享（任务执行用，不限速、不回退到其他身份）。
func (s *Service) OpenFor(ctx context.Context, p *engine.Principal, l Link, storage string) (vfs.ShareSession, error) {
	sess, err := s.openWith(ctx, p, l, storage)
	if err != nil {
		return nil, err
	}
	return sess, nil
}

// Forget 丢掉某个会话缓存（任务里会话报错后重开前调用）。
func (s *Service) Forget(p *engine.Principal, l Link, storage string) {
	k := s.baseKey(p, l)
	k.via = storage
	s.cache.drop(k)
}

// Select 把分享内路径解析成条目（all 为真时取根或链接子目录下的全部直接子项）。返回的是驱动原始条目（转存要用）。
func (s *Service) Select(ctx context.Context, sess vfs.ShareSession, l Link, paths []string, all bool) ([]vfs.ShareEntry, error) {
	lst := newLister(sess)
	root := l.ref.SubPath
	if root == "" {
		root = "/"
	}
	if all {
		return lst.all(ctx, root)
	}
	var out []vfs.ShareEntry
	for _, want := range paths {
		e, err := s.find(ctx, lst, l, want)
		if err != nil {
			return nil, err
		}
		if cleanPath(e.Path) == cleanPath(root) || e.Path == "/" {
			// 选的是根本身：等于全部
			kids, err := lst.all(ctx, e.Path)
			if err != nil {
				return nil, err
			}
			out = append(out, kids...)
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// Item 是递归展开后的一个文件与它在目标里的相对目录（"" 表示目标目录本身）。
type Item struct {
	Entry vfs.ShareEntry
	// Rel 是文件在目标里的相对路径（含文件名，名字已去掉控制字符），用于过滤与显示。
	Rel string
	// Dir 是 Rel 的父目录（"" 为目标根）。
	Dir string
}

// Expand 把所选条目递归展开成文件（include / exclude 过滤要作用在展开后的文件上）。
// keep 判断文件是否保留（rel 为相对目标的路径）；为 nil 时全部保留。
func (s *Service) Expand(ctx context.Context, sess vfs.ShareSession, sel []vfs.ShareEntry, keep func(rel string, e vfs.ShareEntry) bool) ([]Item, error) {
	lst := newLister(sess)
	var out []Item
	count := 0
	var walk func(dir, relDir string, depth int) error
	walk = func(dir, relDir string, depth int) error {
		if depth > 64 {
			return vfs.Errorf("share", dir, vfs.ErrTooLarge, "目录层级过深")
		}
		kids, err := lst.all(ctx, dir)
		if err != nil {
			return err
		}
		for _, k := range kids {
			count++
			if count > MaxExpand {
				return vfs.Errorf("share", "", vfs.ErrTooLarge, "分享里的条目超过 %d 个，请分批转存", MaxExpand)
			}
			name := cleanEntry(k).Name
			rel := joinRel(relDir, name)
			if k.IsDir {
				if err := walk(k.Path, rel, depth+1); err != nil {
					return err
				}
				continue
			}
			if keep == nil || keep(rel, k) {
				out = append(out, Item{Entry: k, Rel: rel, Dir: relDir})
			}
		}
		return nil
	}
	for _, e := range sel {
		name := cleanEntry(e).Name
		if !e.IsDir {
			if keep == nil || keep(name, e) {
				out = append(out, Item{Entry: e, Rel: name})
			}
			continue
		}
		if err := walk(e.Path, name, 1); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func joinRel(a, b string) string {
	if a == "" {
		return b
	}
	return a + "/" + b
}

// IsShareError 判断错误是不是分享本身的问题（提取码、失效、人工验证）：任务遇到时不重试。
func IsShareError(err error) bool { return isShareErr(err) || errors.Is(err, vfs.ErrQuotaExceeded) }
