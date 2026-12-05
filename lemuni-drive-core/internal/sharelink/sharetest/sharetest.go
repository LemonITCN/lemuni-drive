// Package sharetest 是分享链接的测试替身（只在测试二进制里被导入）：两个基于 memfs 的假网盘，
// 既注册分享链接能力（vfs.RegisterShareProvider），也注册存储驱动（实例实现 vfs.ShareOpener / vfs.ShareSaver）。
//
//   - memshare：分享链接 https://pan.share.test/s/<ID>[?pwd=xxxx][&dir=/子目录]，允许匿名打开；
//   - memshare2：分享链接 https://pan2.share.test/s/<ID>，必须用已登录的 memshare2 存储打开（OpenAnonymous 为 nil）。
//
// 存储配置：bucket（内存桶，与 enginetest.Bucket 共用）、no_share（实例不实现分享能力，模拟开放平台模式）、
// quota（总容量字节数，用于容量预检）。分享由 Add 注册：内容是一棵 memfs 树，可设提取码、失效、人工验证、分页大小、
// 指定条目转存失败与转存时的错误注入。
package sharetest

import (
	"context"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/memfs"
)

// Share 是一个假分享。
type Share struct {
	Provider string
	ID       string
	Password string
	Title    string
	FS       *memfs.FS
	PageSize int // 每页条数（默认 2，用来覆盖分页）

	mu          sync.Mutex
	unavailable bool
	verify      bool
	failSave    map[string]string // 分享内路径 → 转存失败原因
	// SaveErr 在每次 SaveShare 开始时调用（错误注入：返回非 nil 时本次转存失败）。
	saveErr func(ctx context.Context, call int) error
	saves   int
}

// SetUnavailable 让分享失效。
func (s *Share) SetUnavailable(v bool) { s.mu.Lock(); s.unavailable = v; s.mu.Unlock() }

// SetVerify 让网盘要求人工验证。
func (s *Share) SetVerify(v bool) { s.mu.Lock(); s.verify = v; s.mu.Unlock() }

// FailSave 让某个分享内路径的转存失败（reason 为空表示取消注入）。
func (s *Share) FailSave(path, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failSave == nil {
		s.failSave = map[string]string{}
	}
	if reason == "" {
		delete(s.failSave, path)
	} else {
		s.failSave[path] = reason
	}
}

// SetSaveErr 设置转存错误注入。
func (s *Share) SetSaveErr(f func(ctx context.Context, call int) error) {
	s.mu.Lock()
	s.saveErr = f
	s.mu.Unlock()
}

// Saves 返回 SaveShare 被调用的次数。
func (s *Share) Saves() int { s.mu.Lock(); defer s.mu.Unlock(); return s.saves }

func (s *Share) check() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unavailable {
		return vfs.Errorf("share", "", vfs.ErrShareUnavailable, "分享已被取消")
	}
	if s.verify {
		return vfs.Errorf("share", "", vfs.ErrVerificationRequired, "网盘要求输入验证码")
	}
	return nil
}

var (
	mu     sync.Mutex
	shares = map[string]*Share{} // provider + "/" + id
	// Opens 统计真正打开分享的次数（验证会话缓存）。
	Opens atomic.Int64
)

// Put 往分享里写一个文件（路径以 / 开头，父目录自动创建）。
func (s *Share) Put(path, content string) *Share {
	_, err := s.FS.Put(context.Background(), path, strings.NewReader(content), vfs.PutOptions{Size: int64(len(content)), Overwrite: true})
	if err != nil {
		panic(err)
	}
	return s
}

// Add 注册一个分享。provider 为 memshare 或 memshare2。
func Add(provider, id, password, title string) *Share {
	s := &Share{Provider: provider, ID: id, Password: password, Title: title, FS: memfs.New(), PageSize: 2}
	mu.Lock()
	shares[provider+"/"+id] = s
	mu.Unlock()
	return s
}

func lookup(provider, id string) *Share {
	mu.Lock()
	defer mu.Unlock()
	return shares[provider+"/"+id]
}

func init() {
	for _, p := range []struct {
		id, host string
		anon     bool
	}{{"memshare", "pan.share.test", true}, {"memshare2", "pan2.share.test", false}} {
		p := p
		prov := vfs.ShareProvider{ID: p.id, Name: "测试网盘" + strings.TrimPrefix(p.id, "memshare"), NameEN: "Test disk", Hosts: []string{p.host},
			Parse: func(u *url.URL, pwd string) (vfs.ShareRef, bool) {
				rest, ok := strings.CutPrefix(u.Path, "/s/")
				if !ok || rest == "" || strings.Contains(rest, "/") {
					return vfs.ShareRef{}, false
				}
				if q := u.Query().Get("pwd"); q != "" {
					pwd = q
				}
				return vfs.ShareRef{Provider: p.id, URL: "https://" + p.host + "/s/" + rest, ID: rest, Password: pwd, SubPath: u.Query().Get("dir")}, true
			}}
		if p.anon {
			prov.OpenAnonymous = func(ctx context.Context, ref vfs.ShareRef, deps vfs.Deps) (vfs.ShareSession, error) {
				return open(ref, true, "")
			}
		}
		vfs.RegisterShareProvider(prov)
		vfs.Register(driver{id: p.id})
	}
}

// open 校验提取码并返回会话。
func open(ref vfs.ShareRef, anon bool, opener string) (vfs.ShareSession, error) {
	s := lookup(ref.Provider, ref.ID)
	if s == nil {
		return nil, vfs.Errorf("share", "", vfs.ErrShareUnavailable, "分享不存在或已被删除")
	}
	if err := s.check(); err != nil {
		return nil, err
	}
	if s.Password != "" && ref.Password == "" {
		return nil, vfs.Errorf("share", "", vfs.ErrSharePassword, "请输入提取码")
	}
	if s.Password != "" && ref.Password != s.Password {
		return nil, vfs.Errorf("share", "", vfs.ErrSharePassword, "提取码不正确")
	}
	Opens.Add(1)
	return &session{s: s, ref: ref, anon: anon, opener: opener}, nil
}

type session struct {
	s      *Share
	ref    vfs.ShareRef
	anon   bool
	opener string
}

func (x *session) Ref() vfs.ShareRef { return x.ref }
func (x *session) Anonymous() bool   { return x.anon }
func (x *session) Info() vfs.ShareInfo {
	c := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	return vfs.ShareInfo{Title: x.s.Title, Owner: "分享者\x1b[31m", Created: &c, FileCount: -1, TotalSize: -1}
}

func (x *session) List(ctx context.Context, dir, cursor string) ([]vfs.ShareEntry, string, error) {
	if err := x.s.check(); err != nil {
		return nil, "", err
	}
	pg, err := x.s.FS.List(ctx, dir, vfs.ListOptions{})
	if err != nil {
		return nil, "", err
	}
	all := pg.Entries
	sort.Slice(all, func(i, j int) bool { return all[i].Path < all[j].Path })
	off := 0
	if cursor != "" {
		off, _ = strconv.Atoi(cursor)
	}
	size := x.s.PageSize
	if size <= 0 {
		size = 1000
	}
	end := min(off+size, len(all))
	var out []vfs.ShareEntry
	for _, e := range all[min(off, len(all)):end] {
		se := vfs.ShareEntry{Path: e.Path, Name: e.Name, IsDir: e.IsDir, Size: e.Size, ModTime: e.ModTime, ID: "id:" + e.Path}
		if e.IsDir {
			se.Size = -1
		}
		out = append(out, se)
	}
	next := ""
	if end < len(all) {
		next = strconv.Itoa(end)
	}
	return out, next, nil
}

// ---------- 存储驱动 ----------

type driver struct{ id string }

func (d driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: d.id, Name: "测试网盘", NameEN: "Test disk", Group: "netdisk", Icon: "test",
		Fields: []vfs.Field{
			{Key: "bucket", Label: "桶", Type: "text", Required: true, Endpoint: true},
			{Key: "no_share", Label: "不支持分享", Type: "bool", Advanced: true},
			{Key: "quota", Label: "容量", Type: "number", Advanced: true},
		}}
}

func (d driver) Features(vfs.Config) vfs.Features { return vfs.Features{} }

func (d driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if err := cfg.Require("bucket"); err != nil {
		return nil, err
	}
	fs := enginetest.Bucket(cfg.String("bucket"))
	base := &storage{FS: fs, provider: d.id, bucket: cfg.String("bucket"), quota: int64(cfg.Int("quota", 0))}
	if cfg.Bool("no_share", false) {
		return plain{base}, nil
	}
	return base, nil
}

// storage 是带分享能力的存储实例。
type storage struct {
	*memfs.FS
	provider string
	bucket   string
	quota    int64
}

// plain 隐藏分享能力（开放平台模式）。
type plain struct{ s *storage }

func (p plain) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	return p.s.List(ctx, dir, opt)
}
func (p plain) Stat(ctx context.Context, path string) (vfs.Entry, error) { return p.s.Stat(ctx, path) }
func (p plain) Open(ctx context.Context, path string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	return p.s.Open(ctx, path, opt)
}
func (p plain) Put(ctx context.Context, path string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	return p.s.Put(ctx, path, r, opt)
}
func (p plain) Mkdir(ctx context.Context, path string) error  { return p.s.Mkdir(ctx, path) }
func (p plain) Remove(ctx context.Context, path string) error { return p.s.Remove(ctx, path) }
func (p plain) Close() error                                  { return nil }

var (
	_ vfs.ShareOpener = (*storage)(nil)
	_ vfs.ShareSaver  = (*storage)(nil)
)

// Quota 实现 vfs.Quotaer（配置了 quota 时给出总量与剩余）。
func (st *storage) Quota(ctx context.Context) (vfs.Quota, error) {
	q, err := st.FS.Quota(ctx)
	if err != nil || st.quota <= 0 {
		return q, err
	}
	q.Total, q.Free = st.quota, max(st.quota-q.Used, 0)
	return q, nil
}

func (st *storage) OpenShare(ctx context.Context, ref vfs.ShareRef) (vfs.ShareSession, error) {
	if ref.Provider != st.provider {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "不是本网盘的分享")
	}
	return open(ref, false, st.bucket)
}

func (st *storage) SaveShare(ctx context.Context, sess vfs.ShareSession, opt vfs.ShareSaveOptions) (vfs.ShareSaveResult, error) {
	x, ok := sess.(*session)
	if !ok || x.s.Provider != st.provider {
		return vfs.ShareSaveResult{}, vfs.Errorf("share", "", vfs.ErrNotSupported, "不是本网盘的会话")
	}
	s := x.s
	if err := s.check(); err != nil {
		return vfs.ShareSaveResult{}, err
	}
	s.mu.Lock()
	s.saves++
	n := s.saves
	hook := s.saveErr
	fails := map[string]string{}
	for k, v := range s.failSave {
		fails[k] = v
	}
	s.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, n); err != nil {
			return vfs.ShareSaveResult{}, err
		}
	}
	if opt.Conflict == "error" {
		return vfs.ShareSaveResult{}, vfs.Errorf("share", "", vfs.ErrNotSupported, "网盘不支持 error 策略")
	}
	res := vfs.ShareSaveResult{Failed: map[string]string{}}
	for i, e := range opt.Entries {
		if reason, bad := fails[e.Path]; bad {
			res.Failed[e.Path] = reason
			continue
		}
		dst := vfs.Join(opt.DstDir, e.Name)
		if _, err := st.FS.Stat(ctx, dst); err == nil {
			switch opt.Conflict {
			case "skip":
				res.Skipped = append(res.Skipped, e.Path)
				continue
			case "overwrite":
				_ = st.FS.Remove(ctx, dst)
			default:
				for k := 1; ; k++ {
					cand := vfs.Join(opt.DstDir, renamed(e.Name, k))
					if _, err := st.FS.Stat(ctx, cand); err != nil {
						dst = cand
						break
					}
				}
				res.Note = "网盘自动重命名了同名文件"
			}
		}
		if err := copyTree(ctx, s.FS, e.Path, st.FS, dst); err != nil {
			return res, err
		}
		res.Saved = append(res.Saved, dst)
		if opt.Progress != nil {
			opt.Progress(i+1, len(opt.Entries))
		}
	}
	return res, nil
}

func renamed(name string, k int) string {
	ext := ""
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		name, ext = name[:i], name[i:]
	}
	return name + " (" + strconv.Itoa(k) + ")" + ext
}

func copyTree(ctx context.Context, src *memfs.FS, sp string, dst *memfs.FS, dp string) error {
	e, err := src.Stat(ctx, sp)
	if err != nil {
		return err
	}
	if !e.IsDir {
		rc, err := src.Open(ctx, sp, vfs.ReadOptions{Length: -1})
		if err != nil {
			return err
		}
		defer rc.Close()
		_, err = dst.Put(ctx, dp, rc, vfs.PutOptions{Size: e.Size, Overwrite: true})
		return err
	}
	if err := dst.Mkdir(ctx, dp); err != nil {
		return err
	}
	pg, err := src.List(ctx, sp, vfs.ListOptions{})
	if err != nil {
		return err
	}
	for _, k := range pg.Entries {
		if err := copyTree(ctx, src, k.Path, dst, vfs.Join(dp, k.Name)); err != nil {
			return err
		}
	}
	return nil
}
