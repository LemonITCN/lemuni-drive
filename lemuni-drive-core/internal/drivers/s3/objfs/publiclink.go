package objfs

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// PublicBackend 是 Backend 的可选扩展：能生成访问链接（docs/spec.md §8.5）。
// 后端实现了它，FS 就实现 vfs.PublicLinker（路径换成对象键、校验参数、合并手填域名都由 FS 负责）。
type PublicBackend interface {
	// LinkDomains 列出这个桶自己能查到的访问域名：默认域名必须有且排第一（Default=true），
	// 其余按 全球加速 → 自定义源站 → 静态网站 → CDN 的顺序。查不到某类（没权限、没开通）不算错误，写进 warnings。
	// 后端自己负责缓存（建议 5 分钟）。
	LinkDomains(ctx context.Context) (domains []vfs.LinkDomain, warnings, warningsEN []string, err error)
	// ObjectPublic 判断匿名能否读取 key（key 为空表示按桶判断）。不能判断时返回 nil。source 见 vfs.PublicLinkInfo.PublicSource。
	ObjectPublic(ctx context.Context, key string) (public *bool, source string, err error)
	// ObjectURL 是 key 在域名 d 上不带签名的地址（键按段做百分号编码）。
	ObjectURL(d vfs.LinkDomain, key string) string
	// PresignURL 是 key 在域名 d 上带签名的 GET 地址；d.Signable 为 false 时不会被调用。
	// disposition 非空时让服务端返回该 Content-Disposition。
	PresignURL(ctx context.Context, d vfs.LinkDomain, key string, expires time.Duration, disposition string) (string, error)
	// MaxPublicExpiry 是签名地址的最长有效期，0 表示不限。
	MaxPublicExpiry() time.Duration
	// ManualSignable 表示签名不绑定主机，手填域名上也能生成签名地址（COS / OSS 原生签名、Azure SAS 为 true，S3 SigV4 为 false）。
	ManualSignable() bool
}

// ManualDomainNoter 是 PublicBackend 的可选扩展：手填域名不能签名（ManualSignable 为 false）时给界面看的说明。
// 没实现时用 S3 的说明（签名与域名绑定）。Azure 用 SAS 令牌认证时不能签名，说明不同。
type ManualDomainNoter interface {
	ManualDomainNote() (zh, en string)
}

// PublicLinkBatcher 就是 vfs.PublicLinkExporter（批量导出访问链接，docs/spec.md §8.5），objfs.FS 与 objacct.FS 实现。
type PublicLinkBatcher = vfs.PublicLinkExporter

var _ PublicLinkBatcher = (*FS)(nil)

// ParseLinkDomains 解析存储设置里手填的「对外访问域名」（textarea，每行或逗号分隔一个；可以带 http:// 或 https://，
// 不带时按 https）。只接受主机名[:端口]，带路径、查询、用户信息的报 ErrInvalidConfig。
func ParseLinkDomains(s string) ([]vfs.LinkDomain, error) {
	var out []vfs.LinkDomain
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ' ' || r == '\t' }) {
		raw := f
		scheme := "https"
		if i := strings.Index(f, "://"); i >= 0 {
			scheme = strings.ToLower(f[:i])
			f = f[i+3:]
		}
		f = strings.TrimSuffix(f, "/")
		u, err := url.Parse(scheme + "://" + f)
		if (scheme != "https" && scheme != "http") || err != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil || u.Fragment != "" {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "访问域名「%s」不正确：只填主机名，例如 files.example.com 或 https://files.example.com", raw)
		}
		h := strings.ToLower(u.Host)
		if seen[h] {
			continue
		}
		seen[h] = true
		out = append(out, vfs.LinkDomain{Host: h, Scheme: scheme, Kind: vfs.LinkDomainManual})
	}
	return out, nil
}

// LinkDomainsField 是对象存储驱动统一的「对外访问域名」配置项（放进「高级」）。
// S3 协议的签名绑定主机，所以 S3 的说明不同：只能生成不带签名的地址。
func LinkDomainsField(signable bool) vfs.Field {
	help := "生成访问链接时可选的域名，每行一个，例如 files.example.com。适用于自己配置了 CDN 或反向代理指向这个存储桶的情况；能自动查到的域名（自定义源站域名、CDN 加速域名等）不用填。"
	helpEN := "Extra domains offered when creating access links, one per line, e.g. files.example.com. Use this when your own CDN or reverse proxy points at this bucket; domains that can be discovered automatically need not be listed."
	if !signable {
		help += "S3 协议的签名与域名绑定，这些域名上只能生成不带签名的公开地址。"
		helpEN += " S3 signatures are bound to the host, so only unsigned public links can use these domains."
	}
	return vfs.Field{Key: "link_domains", Label: "对外访问域名", LabelEN: "Link domains", Type: "textarea", Advanced: true,
		Placeholder: "files.example.com", Help: help, HelpEN: helpEN}
}

// SetLinkDomains 设置手填的访问域名（驱动在 Open 时用 ParseLinkDomains 的结果调用）。
func (f *FS) SetLinkDomains(d []vfs.LinkDomain) { f.manual = d }

// PublicLinkInfo 见 vfs.PublicLinker。后端没实现 PublicBackend 时报 ErrNotSupported。
func (f *FS) PublicLinkInfo(ctx context.Context, p string) (vfs.PublicLinkInfo, error) {
	pb, ok := f.b.(PublicBackend)
	if !ok {
		return vfs.PublicLinkInfo{}, vfs.Errorf("public_link", p, vfs.ErrNotSupported, "%s 不支持生成访问链接", f.o.Label)
	}
	key := ""
	if p != "/" {
		if ok, _, err := f.dirExists(ctx, p); err == nil && ok {
			key = "" // 目录按桶判断
		} else {
			key = f.fileKey(p)
			if _, err := f.b.Head(ctx, key); err != nil {
				if notExist(err) {
					return vfs.PublicLinkInfo{}, vfs.Errorf("public_link", p, vfs.ErrNotExist, "文件不存在")
				}
				return vfs.PublicLinkInfo{}, f.fsErr("public_link", p, err)
			}
		}
	}
	domains, warn, warnEN, err := f.domains(ctx, pb)
	if err != nil {
		return vfs.PublicLinkInfo{}, f.fsErr("public_link", p, err)
	}
	pub, src, err := pb.ObjectPublic(ctx, key)
	if err != nil {
		// 判断不了权限不影响生成地址
		pub, src = nil, ""
	}
	// 后端在判断权限时顺带发现的问题（对象 ACL 与存储桶不一致、阻止公共访问等），单桶与账号型存储都经这里追加
	if pw, ok := pb.(PublicWarner); ok {
		zh, en := pw.PublicWarnings(key)
		warn = appendNew(warn, zh...)
		warnEN = appendNew(warnEN, en...)
	}
	return vfs.PublicLinkInfo{Public: pub, PublicSource: src, Domains: domains, MaxExpires: pb.MaxPublicExpiry(),
		Warnings: warn, WarningsEN: warnEN}, nil
}

// domains 是后端查到的域名加上手填域名（手填的与查到的重复时以查到的为准）。
func (f *FS) domains(ctx context.Context, pb PublicBackend) ([]vfs.LinkDomain, []string, []string, error) {
	got, warn, warnEN, err := pb.LinkDomains(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	// 复制一份再追加手填域名：后端可能返回自己缓存的切片，直接 append 会改到缓存（并发时还是数据竞争）
	ds := make([]vfs.LinkDomain, len(got), len(got)+len(f.manual))
	copy(ds, got)
	seen := map[string]bool{}
	for _, d := range ds {
		seen[strings.ToLower(d.Host)] = true
	}
	for _, d := range f.manual {
		if seen[d.Host] {
			continue
		}
		d.Signable = pb.ManualSignable()
		if !d.Signable {
			if n, ok := pb.(ManualDomainNoter); ok {
				d.Note, d.NoteEN = n.ManualDomainNote()
			} else {
				d.Note = "S3 协议的签名与域名绑定，这个域名只能生成不带签名的地址"
				d.NoteEN = "S3 signatures are bound to the host; only unsigned links on this domain"
			}
		}
		ds = append(ds, d)
	}
	return ds, warn, warnEN, nil
}

// PublicLink 见 vfs.PublicLinker。
func (f *FS) PublicLink(ctx context.Context, p string, opt vfs.PublicLinkOptions) (vfs.PublicLink, error) {
	pb, ok := f.b.(PublicBackend)
	if !ok {
		return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrNotSupported, "%s 不支持生成访问链接", f.o.Label)
	}
	if p == "/" {
		return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrIsDir, "是目录")
	}
	key := f.fileKey(p)
	if _, err := f.b.Head(ctx, key); err != nil {
		if !notExist(err) {
			return vfs.PublicLink{}, f.fsErr("public_link", p, err)
		}
		if ok, _, derr := f.dirExists(ctx, p); derr == nil && ok {
			return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrIsDir, "是目录")
		}
		return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrNotExist, "文件不存在")
	}
	domains, _, _, err := f.domains(ctx, pb)
	if err != nil {
		return vfs.PublicLink{}, f.fsErr("public_link", p, err)
	}
	return f.publicLinkFor(ctx, pb, domains, p, key, opt)
}

// PublicLinkNoCheck 与 PublicLink 相同但不检查对象是否存在、域名列表由调用方给（批量导出时逐个文件调用，省掉每个文件一次 HEAD）。
func (f *FS) PublicLinkNoCheck(ctx context.Context, domains []vfs.LinkDomain, p string, opt vfs.PublicLinkOptions) (vfs.PublicLink, error) {
	pb, ok := f.b.(PublicBackend)
	if !ok {
		return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrNotSupported, "%s 不支持生成访问链接", f.o.Label)
	}
	return f.publicLinkFor(ctx, pb, domains, p, f.fileKey(p), opt)
}

// PublicLinkBatch 见 PublicLinkBatcher。
func (f *FS) PublicLinkBatch(ctx context.Context, dir string, opt vfs.PublicLinkOptions) (vfs.PublicLinkFunc, error) {
	pb, ok := f.b.(PublicBackend)
	if !ok {
		return nil, vfs.Errorf("public_link", dir, vfs.ErrNotSupported, "%s 不支持生成访问链接", f.o.Label)
	}
	domains, _, _, err := f.domains(ctx, pb)
	if err != nil {
		return nil, f.fsErr("public_link", dir, err)
	}
	if _, err := checkLinkOptions(pb, domains, dir, opt); err != nil {
		return nil, err
	}
	return func(ctx context.Context, p string) (vfs.PublicLink, error) {
		if p == "/" || p == "" {
			return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrIsDir, "是目录")
		}
		return f.publicLinkFor(ctx, pb, domains, p, f.fileKey(p), opt)
	}, nil
}

// checkLinkOptions 选出 opt 指定的域名并校验签名选项（能否签名、有效期上下限）。
func checkLinkOptions(pb PublicBackend, domains []vfs.LinkDomain, p string, opt vfs.PublicLinkOptions) (*vfs.LinkDomain, error) {
	var d *vfs.LinkDomain
	for i := range domains {
		if (opt.Domain == "" && domains[i].Default) || (opt.Domain != "" && strings.EqualFold(domains[i].Host, opt.Domain)) {
			d = &domains[i]
			break
		}
	}
	if d == nil {
		if opt.Domain == "" && len(domains) > 0 {
			d = &domains[0]
		} else {
			return nil, vfs.Errorf("public_link", p, vfs.ErrInvalidArgument, "域名「%s」不是这个存储桶可用的访问域名", opt.Domain)
		}
	}
	if !opt.Signed {
		return d, nil
	}
	if !d.Signable {
		return nil, vfs.Errorf("public_link", p, vfs.ErrInvalidArgument, "域名「%s」上不能生成带签名的地址", d.Host)
	}
	if opt.Expires < time.Second {
		return nil, vfs.Errorf("public_link", p, vfs.ErrInvalidArgument, "请设置有效期")
	}
	if m := pb.MaxPublicExpiry(); m > 0 && opt.Expires > m {
		return nil, vfs.Errorf("public_link", p, vfs.ErrInvalidArgument, "有效期不能超过 %s", humanDuration(m))
	}
	return d, nil
}

func (f *FS) publicLinkFor(ctx context.Context, pb PublicBackend, domains []vfs.LinkDomain, p, key string, opt vfs.PublicLinkOptions) (vfs.PublicLink, error) {
	d, err := checkLinkOptions(pb, domains, p, opt)
	if err != nil {
		return vfs.PublicLink{}, err
	}
	if !opt.Signed {
		return vfs.PublicLink{URL: pb.ObjectURL(*d, key), Domain: d.Host}, nil
	}
	disp := ""
	if opt.Download {
		name := opt.Filename
		if name == "" {
			name = vfs.Base(p)
		}
		disp = ContentDisposition(name)
	}
	u, err := pb.PresignURL(ctx, *d, key, opt.Expires, disp)
	if err != nil {
		return vfs.PublicLink{}, f.fsErr("public_link", p, err)
	}
	return vfs.PublicLink{URL: u, Domain: d.Host, Signed: true, Expires: time.Now().Add(opt.Expires)}, nil
}

func humanDuration(d time.Duration) string {
	switch {
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%d 天", int64(d/(24*time.Hour)))
	case d%time.Hour == 0:
		return fmt.Sprintf("%d 小时", int64(d/time.Hour))
	default:
		return d.String()
	}
}

// EscapeKey 按段对对象键做百分号编码（/ 保留），拼不带签名的地址用。
func EscapeKey(key string) string {
	parts := strings.Split(key, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// PublicWarner 是 PublicBackend 的可选扩展：取最近一次 ObjectPublic(key) 附带的提示（中文、英文）。
type PublicWarner interface {
	PublicWarnings(key string) (zh, en []string)
}

func appendNew(dst []string, items ...string) []string {
	for _, s := range items {
		dup := false
		for _, d := range dst {
			if d == s {
				dup = true
				break
			}
		}
		if !dup {
			dst = append(dst, s)
		}
	}
	return dst
}
