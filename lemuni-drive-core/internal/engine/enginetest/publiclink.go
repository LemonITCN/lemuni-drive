package enginetest

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/memfs"
)

// 访问链接与原生分享的测试驱动（docs/spec.md §8.5）：
//
//   - memlink：memfs + PublicLinker + PublicLinkExporter + Sharer，声明 share 与 public_link。
//     配置 bucket；public（桶是否公共读）；share（""、unsupported 列分享报不支持、fail 报不可用、slow 一直等到超时）。
//     域名：默认 <bucket>.obj.test（可签名）、cdn.<bucket>.test（CDN，不可签名）；签名最长 7 天。
//   - memlinkslow：同 memlink 但不实现 PublicLinkExporter（导出时退回逐个调用 PublicLink）。
//   - memshareonly：memfs + Sharer，只声明 share。

func init() {
	vfs.Register(linkDriver{id: "memlink", links: []string{vfs.LinkCapShare, vfs.LinkCapPublic}})
	vfs.Register(linkDriver{id: "memlinkslow", links: []string{vfs.LinkCapPublic}})
	vfs.Register(linkDriver{id: "memshareonly", links: []string{vfs.LinkCapShare}})
}

// LinkStats 是某个桶上访问链接接口被调用的次数（测试据此确认批量导出没有逐个查询）。
type LinkStats struct {
	Info, Link, Batch, BatchLink atomic.Int64
}

var (
	lmu   sync.Mutex
	lstat = map[string]*LinkStats{}
)

// Stats 返回桶的调用计数。
func Stats(bucket string) *LinkStats {
	lmu.Lock()
	defer lmu.Unlock()
	s := lstat[bucket]
	if s == nil {
		s = &LinkStats{}
		lstat[bucket] = s
	}
	return s
}

type linkDriver struct {
	id    string
	links []string
}

func (d linkDriver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: d.id, Name: "测试访问链接", NameEN: "Test links", Group: "object", Icon: "test", Links: d.links,
		Fields: []vfs.Field{
			{Key: "bucket", Label: "桶", Type: "text", Required: true, Endpoint: true},
			{Key: "public", Label: "公共读", Type: "bool"},
			{Key: "share", Label: "分享行为", Type: "text"},
		}}
}

func (linkDriver) Features(vfs.Config) vfs.Features { return vfs.Features{} }

func (d linkDriver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if err := cfg.Require("bucket"); err != nil {
		return nil, err
	}
	b := cfg.String("bucket")
	base := &linkFS{plainFS: plainFS{Bucket(b)}, mem: Bucket(b), bucket: b, public: cfg.Bool("public", false), share: cfg.String("share"),
		stats: Stats(b)}
	switch d.id {
	case "memlinkslow":
		return slowLinkFS{base}, nil
	case "memshareonly":
		return shareOnlyFS{base}, nil
	}
	return base, nil
}

type linkFS struct {
	plainFS
	mem    *memfs.FS
	bucket string
	public bool
	share  string
	stats  *LinkStats
}

func (f *linkFS) domains() []vfs.LinkDomain {
	return []vfs.LinkDomain{
		{Host: f.bucket + ".obj.test", Scheme: "https", Kind: vfs.LinkDomainDefault, Signable: true, Default: true},
		{Host: "cdn." + f.bucket + ".test", Scheme: "https", Kind: vfs.LinkDomainCDN, Note: "只能生成公开地址"},
	}
}

func (f *linkFS) PublicLinkInfo(ctx context.Context, p string) (vfs.PublicLinkInfo, error) {
	f.stats.Info.Add(1)
	if _, err := f.mem.Stat(ctx, p); err != nil {
		return vfs.PublicLinkInfo{}, err
	}
	pub := f.public
	return vfs.PublicLinkInfo{Public: &pub, PublicSource: "bucket_acl", Domains: f.domains(), MaxExpires: 7 * 24 * time.Hour,
		Warnings: []string{"测试提示"}, WarningsEN: []string{"test warning"}}, nil
}

func (f *linkFS) PublicLink(ctx context.Context, p string, opt vfs.PublicLinkOptions) (vfs.PublicLink, error) {
	f.stats.Link.Add(1)
	e, err := f.mem.Stat(ctx, p)
	if err != nil {
		return vfs.PublicLink{}, err
	}
	if e.IsDir {
		return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrIsDir, "是目录")
	}
	return f.link(p, opt)
}

func (f *linkFS) link(p string, opt vfs.PublicLinkOptions) (vfs.PublicLink, error) {
	var d *vfs.LinkDomain
	ds := f.domains()
	for i := range ds {
		if (opt.Domain == "" && ds[i].Default) || strings.EqualFold(opt.Domain, ds[i].Host) {
			d = &ds[i]
		}
	}
	if d == nil {
		return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrInvalidArgument, "域名「%s」不是这个存储桶可用的访问域名", opt.Domain)
	}
	u := d.Scheme + "://" + d.Host + p
	if !opt.Signed {
		return vfs.PublicLink{URL: u, Domain: d.Host}, nil
	}
	if !d.Signable {
		return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrInvalidArgument, "域名「%s」上不能生成带签名的地址", d.Host)
	}
	if opt.Expires > 7*24*time.Hour {
		return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrInvalidArgument, "有效期不能超过 7 天")
	}
	u += fmt.Sprintf("?sig=fake&exp=%d", int64(opt.Expires/time.Second))
	if opt.Download {
		u += "&download=1"
	}
	return vfs.PublicLink{URL: u, Domain: d.Host, Signed: true, Expires: time.Now().Add(opt.Expires)}, nil
}

func (f *linkFS) PublicLinkBatch(ctx context.Context, dir string, opt vfs.PublicLinkOptions) (vfs.PublicLinkFunc, error) {
	f.stats.Batch.Add(1)
	return func(ctx context.Context, p string) (vfs.PublicLink, error) {
		f.stats.BatchLink.Add(1)
		return f.link(p, opt)
	}, nil
}

func (f *linkFS) CreateShare(ctx context.Context, paths []string, opt vfs.ShareOptions) (vfs.Share, error) {
	return vfs.Share{ID: "s1", URL: "https://pan.test/s/s1", Paths: paths}, nil
}

func (f *linkFS) ListShares(ctx context.Context) ([]vfs.Share, error) {
	switch f.share {
	case "unsupported":
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "这种登录方式不支持分享")
	case "fail":
		return nil, vfs.Errorf("share", "", vfs.ErrUnavailable, "网盘暂时不可用")
	case "slow":
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []vfs.Share{{ID: "s-" + f.bucket, URL: "https://pan.test/s/" + f.bucket, Paths: []string{"/a.txt"}}}, nil
}

func (f *linkFS) CancelShare(ctx context.Context, id string) error { return nil }

// slowLinkFS 不实现 PublicLinkExporter（也不实现 Sharer）。
type slowLinkFS struct{ f *linkFS }

func (s slowLinkFS) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	return s.f.List(ctx, dir, opt)
}
func (s slowLinkFS) Stat(ctx context.Context, p string) (vfs.Entry, error) { return s.f.Stat(ctx, p) }
func (s slowLinkFS) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	return s.f.Open(ctx, p, opt)
}
func (s slowLinkFS) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	return s.f.Put(ctx, p, r, opt)
}
func (s slowLinkFS) Mkdir(ctx context.Context, p string) error  { return s.f.Mkdir(ctx, p) }
func (s slowLinkFS) Remove(ctx context.Context, p string) error { return s.f.Remove(ctx, p) }
func (s slowLinkFS) Close() error                               { return nil }
func (s slowLinkFS) PublicLinkInfo(ctx context.Context, p string) (vfs.PublicLinkInfo, error) {
	return s.f.PublicLinkInfo(ctx, p)
}
func (s slowLinkFS) PublicLink(ctx context.Context, p string, opt vfs.PublicLinkOptions) (vfs.PublicLink, error) {
	return s.f.PublicLink(ctx, p, opt)
}

// shareOnlyFS 只实现 Sharer。
type shareOnlyFS struct{ f *linkFS }

func (s shareOnlyFS) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	return s.f.List(ctx, dir, opt)
}
func (s shareOnlyFS) Stat(ctx context.Context, p string) (vfs.Entry, error) { return s.f.Stat(ctx, p) }
func (s shareOnlyFS) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	return s.f.Open(ctx, p, opt)
}
func (s shareOnlyFS) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	return s.f.Put(ctx, p, r, opt)
}
func (s shareOnlyFS) Mkdir(ctx context.Context, p string) error  { return s.f.Mkdir(ctx, p) }
func (s shareOnlyFS) Remove(ctx context.Context, p string) error { return s.f.Remove(ctx, p) }
func (s shareOnlyFS) Close() error                               { return nil }
func (s shareOnlyFS) CreateShare(ctx context.Context, paths []string, opt vfs.ShareOptions) (vfs.Share, error) {
	return s.f.CreateShare(ctx, paths, opt)
}
func (s shareOnlyFS) ListShares(ctx context.Context) ([]vfs.Share, error) { return s.f.ListShares(ctx) }
func (s shareOnlyFS) CancelShare(ctx context.Context, id string) error {
	return s.f.CancelShare(ctx, id)
}
