package transfer

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// item 是任务里的一个条目，Rel 相对任务的源根（"" 表示根本身）。
type item struct {
	Rel    string
	IsDir  bool
	Size   int64
	Mod    time.Time
	Hashes map[string]string
}

func fromEntry(rel string, ve vfs.Entry) item {
	return item{Rel: rel, IsDir: ve.IsDir, Size: ve.Size, Mod: ve.ModTime, Hashes: ve.Hashes}
}

func joinRel(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "/" + b
}

// srcEnd 是任务的源。
type srcEnd interface {
	Stat(ctx context.Context) (item, error)
	// Walk 递归列出根以下全部条目（不含根）；fn 对目录返回 false 时不进入。
	Walk(ctx context.Context, fn func(item) (bool, error)) error
	Open(ctx context.Context, rel string, off, n int64) (io.ReadCloser, error)
	Remove(ctx context.Context, rel string) error
	Target(rel string) (*engine.Target, error)
	Key() string
	Close()
}

// dstEnd 是任务的目标。
type dstEnd interface {
	Stat(ctx context.Context, rel string) (item, bool, error)
	Mkdir(ctx context.Context, rel string) error
	// FreeName 返回 rel 的一个不冲突的同级新名字（rel 为 "" 时改的是目标根本身）。
	FreeName(ctx context.Context, rel string) (string, error)
	Rebase(newRoot string) error
	// Descend 把目标根换成根下名为 name 的子项（单个文件放进已存在的目录）。
	Descend(name string) error
	Target(rel string) (*engine.Target, error)
	Key() string
	Close()
}

// ---------- 存储端 ----------

type storageEnd struct {
	root *engine.Target
}

func (s *storageEnd) Target(rel string) (*engine.Target, error) { return s.root.Child(rel) }
func (s *storageEnd) Key() string                               { return s.root.StorageKey() }
func (s *storageEnd) Close()                                    {}

func (s *storageEnd) Stat(ctx context.Context) (item, error) {
	ve, err := s.root.Stat(ctx)
	if err != nil {
		return item{}, err
	}
	return fromEntry("", ve), nil
}

func (s *storageEnd) Walk(ctx context.Context, fn func(item) (bool, error)) error {
	return s.walk(ctx, s.root, "", fn)
}

func (s *storageEnd) walk(ctx context.Context, t *engine.Target, rel string, fn func(item) (bool, error)) error {
	kids, err := t.ListAll(ctx, 0)
	if err != nil {
		return err
	}
	for _, k := range kids {
		if err := ctx.Err(); err != nil {
			return err
		}
		crel := joinRel(rel, vfs.Base(k.Path))
		it := fromEntry(crel, k)
		descend, err := fn(it)
		if err != nil {
			return err
		}
		if k.IsDir && descend {
			ct, err := s.root.Child(crel)
			if err != nil {
				return err
			}
			if err := s.walk(ctx, ct, crel, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *storageEnd) Open(ctx context.Context, rel string, off, n int64) (io.ReadCloser, error) {
	t, err := s.root.Child(rel)
	if err != nil {
		return nil, err
	}
	return t.Open(ctx, vfs.ReadOptions{Offset: off, Length: n})
}

func (s *storageEnd) Remove(ctx context.Context, rel string) error {
	t, err := s.root.Child(rel)
	if err != nil {
		return err
	}
	return t.Remove(ctx)
}

func (s *storageEnd) StatRel(ctx context.Context, rel string) (item, bool, error) {
	t, err := s.root.Child(rel)
	if err != nil {
		return item{}, false, err
	}
	ve, err := t.Stat(ctx)
	if errors.Is(err, vfs.ErrNotExist) {
		return item{}, false, nil
	}
	if err != nil {
		return item{}, false, err
	}
	return fromEntry(rel, ve), true, nil
}

type storageDst struct {
	storageEnd
}

func (d *storageDst) Stat(ctx context.Context, rel string) (item, bool, error) {
	return d.StatRel(ctx, rel)
}

func (d *storageDst) Mkdir(ctx context.Context, rel string) error {
	t, err := d.root.Child(rel)
	if err != nil {
		return err
	}
	return t.Mkdir(ctx)
}

func (d *storageDst) FreeName(ctx context.Context, rel string) (string, error) {
	t, err := d.root.Child(rel)
	if err != nil {
		return "", err
	}
	name := vfs.Base(t.Inner())
	if name == "" {
		return "", vfs.Errorf("rename", t.Path(), vfs.ErrInvalidPath, "存储根目录不能改名")
	}
	parentRel := path.Dir(rel)
	if parentRel == "." {
		parentRel = ""
	}
	for i := 1; i <= 1000; i++ {
		cand := engine.RenameCandidate(name, i)
		sib, err := t.Sibling(cand)
		if err != nil {
			return "", err
		}
		if _, err := sib.Stat(ctx); errors.Is(err, vfs.ErrNotExist) {
			if rel == "" {
				return cand, nil
			}
			return joinRel(parentRel, cand), nil
		} else if err != nil {
			return "", err
		}
	}
	return "", vfs.Errorf("rename", t.Path(), vfs.ErrExist, "找不到可用的新名字")
}

func (d *storageDst) Descend(name string) error {
	t, err := d.root.Child(name)
	if err != nil {
		return err
	}
	d.root = t
	return nil
}

func (d *storageDst) Rebase(newName string) error {
	t, err := d.root.Sibling(newName)
	if err != nil {
		return err
	}
	d.root = t
	return nil
}

// ---------- 本机文件 ----------

// hostRoot 是本机文件桥上的一个位置：在 dir 上打开 os.Root（所有访问不能逃出 dir，含符号链接），
// base 是根条目在 dir 里的名字（源 / 目标本身是目录时为 "."）。
type hostRoot struct {
	root *os.Root
	dir  string
	base string
}

func (h *hostRoot) name(rel string) string {
	if rel == "" {
		return h.base
	}
	if h.base == "." {
		return filepath.FromSlash(rel)
	}
	return filepath.Join(h.base, filepath.FromSlash(rel))
}

func (h *hostRoot) Close() {
	if h.root != nil {
		_ = h.root.Close()
	}
}

func (h *hostRoot) Target(string) (*engine.Target, error) {
	return nil, vfs.ErrNotSupported
}
func (h *hostRoot) Key() string { return "" }

// checkHost 校验身份对本机路径的权限，返回解析了符号链接的真实路径。
func checkHost(p *engine.Principal, raw string, need engine.Perm) (string, error) {
	if !p.HostAllowed() {
		return "", vfs.Errorf("host", "", vfs.ErrPermission, "没有访问本机文件的权限")
	}
	real, err := tokens.ResolveHostPath(raw)
	if err != nil {
		return "", vfs.Errorf("host", "", vfs.ErrInvalidPath, "本机路径不正确")
	}
	if p.Token != nil && tokens.HostPerm(p.Token, real) < need {
		return "", vfs.Errorf("host", "", vfs.ErrPermission, "令牌没有这个本机路径的%s权限", map[engine.Perm]string{engine.PermRead: "读取", engine.PermWrite: "写入"}[need])
	}
	return real, nil
}

func hostErr(op string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return vfs.Errorf(op, "", vfs.ErrNotExist, "本机路径不存在")
	case errors.Is(err, fs.ErrExist):
		return vfs.Errorf(op, "", vfs.ErrExist, "本机路径已存在")
	case errors.Is(err, fs.ErrPermission):
		return vfs.Errorf(op, "", vfs.ErrPermission, "没有本机路径的访问权限")
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return vfs.Errorf(op, "", vfs.ErrUnavailable, "本机文件操作失败：%s", pe.Err.Error())
	}
	return vfs.Wrap(op, "", vfs.ErrUnavailable, err)
}

type hostSrc struct{ hostRoot }

func openHostSrc(real string) (*hostSrc, error) {
	fi, err := os.Stat(real)
	if err != nil {
		return nil, hostErr("host", err)
	}
	h := &hostSrc{}
	if fi.IsDir() {
		h.dir, h.base = real, "."
	} else {
		h.dir, h.base = filepath.Dir(real), filepath.Base(real)
	}
	h.root, err = os.OpenRoot(h.dir)
	if err != nil {
		return nil, hostErr("host", err)
	}
	return h, nil
}

func hostItem(rel string, fi fs.FileInfo) item {
	it := item{Rel: rel, IsDir: fi.IsDir(), Mod: fi.ModTime()}
	if !it.IsDir {
		it.Size = fi.Size()
	}
	return it
}

func (h *hostSrc) Stat(ctx context.Context) (item, error) {
	fi, err := h.root.Stat(h.base)
	if err != nil {
		return item{}, hostErr("stat", err)
	}
	return hostItem("", fi), nil
}

func (h *hostSrc) Walk(ctx context.Context, fn func(item) (bool, error)) error {
	return fs.WalkDir(h.root.FS(), filepath.ToSlash(h.base), func(p string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			return hostErr("list", err)
		}
		rel := p
		if h.base != "." {
			rel = strings.TrimPrefix(strings.TrimPrefix(p, filepath.ToSlash(h.base)), "/")
		}
		if rel == "." || rel == "" {
			return nil
		}
		// 不跟随符号链接，跳过设备、管道等特殊文件
		if d.Type()&fs.ModeSymlink != 0 || (!d.IsDir() && !d.Type().IsRegular()) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		descend, err := fn(hostItem(rel, fi))
		if err != nil {
			return err
		}
		if d.IsDir() && !descend {
			return fs.SkipDir
		}
		return nil
	})
}

func (h *hostSrc) Open(ctx context.Context, rel string, off, n int64) (io.ReadCloser, error) {
	f, err := h.root.Open(h.name(rel))
	if err != nil {
		return nil, hostErr("open", err)
	}
	if n >= 0 {
		// 区间读取同时实现 vfs.RandomReader：分片上传可以边读边传，不必把整片读进内存
		return struct {
			*io.SectionReader
			io.Closer
		}{io.NewSectionReader(f, off, n), f}, nil
	}
	if off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			f.Close()
			return nil, hostErr("open", err)
		}
	}
	return f, nil
}

func (h *hostSrc) Remove(ctx context.Context, rel string) error {
	return hostErr("remove", h.root.Remove(h.name(rel)))
}

type hostDst struct{ hostRoot }

func openHostDst(real string) (*hostDst, error) {
	h := &hostDst{}
	h.dir, h.base = filepath.Dir(real), filepath.Base(real)
	if err := os.MkdirAll(h.dir, 0o755); err != nil {
		return nil, hostErr("mkdir", err)
	}
	var err error
	h.root, err = os.OpenRoot(h.dir)
	if err != nil {
		return nil, hostErr("host", err)
	}
	return h, nil
}

func (h *hostDst) Stat(ctx context.Context, rel string) (item, bool, error) {
	fi, err := h.root.Stat(h.name(rel))
	if errors.Is(err, fs.ErrNotExist) {
		return item{}, false, nil
	}
	if err != nil {
		return item{}, false, hostErr("stat", err)
	}
	return hostItem(rel, fi), true, nil
}

func (h *hostDst) Mkdir(ctx context.Context, rel string) error {
	return hostErr("mkdir", h.root.MkdirAll(h.name(rel), 0o755))
}

func (h *hostDst) FreeName(ctx context.Context, rel string) (string, error) {
	var name, parent string
	if rel == "" {
		name, parent = filepath.Base(h.base), filepath.Dir(h.base)
	} else {
		name = path.Base(rel)
		if parent = path.Dir(rel); parent == "." {
			parent = ""
		}
	}
	for i := 1; i <= 1000; i++ {
		cand := engine.RenameCandidate(name, i)
		var full string
		if rel == "" {
			full = filepath.Join(parent, cand)
		} else {
			full = h.name(joinRel(parent, cand))
		}
		if _, err := h.root.Lstat(full); errors.Is(err, fs.ErrNotExist) {
			if rel == "" {
				return cand, nil
			}
			return joinRel(parent, cand), nil
		}
	}
	return "", vfs.Errorf("rename", "", vfs.ErrExist, "找不到可用的新名字")
}

func (h *hostDst) Descend(name string) error {
	if strings.ContainsAny(name, `/\`) || name == "" || name == "." || name == ".." {
		return vfs.Errorf("download", "", vfs.ErrInvalidPath, "名字不正确")
	}
	h.base = filepath.Join(h.base, name)
	return nil
}

func (h *hostDst) Rebase(newName string) error {
	if strings.ContainsAny(newName, `/\`) || newName == "" || newName == "." || newName == ".." {
		return vfs.Errorf("rename", "", vfs.ErrInvalidPath, "名字不正确")
	}
	h.base = filepath.Join(filepath.Dir(h.base), newName)
	return nil
}

const partSuffix = ".lemuni-part"

// write 把 r 写到 rel：先写 <名字>.lemuni-part（resume 时从已有长度续写），完成后改名为正式文件。
func (h *hostDst) write(ctx context.Context, rel string, open func(off int64) (io.ReadCloser, error), it item, overwrite bool, prog func(int64)) (item, error) {
	name := h.name(rel)
	if dir := filepath.Dir(name); dir != "." {
		if err := h.root.MkdirAll(dir, 0o755); err != nil {
			return item{}, hostErr("mkdir", err)
		}
	}
	part := name + partSuffix
	var off int64
	if fi, err := h.root.Lstat(part); err == nil && fi.Mode().IsRegular() && it.Size > 0 && fi.Size() <= it.Size {
		off = fi.Size()
	}
	flag := os.O_WRONLY | os.O_CREATE
	if off == 0 {
		flag |= os.O_TRUNC
	}
	f, err := h.root.OpenFile(part, flag, 0o644)
	if err != nil {
		return item{}, hostErr("create", err)
	}
	if off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			f.Close()
			return item{}, hostErr("write", err)
		}
		if prog != nil {
			prog(off)
		}
	}
	written := off
	var rc io.ReadCloser
	if off < it.Size || it.Size < 0 || off == 0 {
		rc, err = open(off)
		if err != nil {
			f.Close()
			return item{}, err
		}
		buf := make([]byte, 256<<10)
		for {
			if cerr := ctx.Err(); cerr != nil {
				err = cerr
				break
			}
			n, rerr := rc.Read(buf)
			if n > 0 {
				if _, werr := f.Write(buf[:n]); werr != nil {
					err = hostErr("write", werr)
					break
				}
				written += int64(n)
				if prog != nil {
					prog(int64(n))
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				err = rerr
				break
			}
		}
		rc.Close()
	}
	if err == nil {
		err = hostErr("write", f.Sync())
	}
	if cerr := f.Close(); err == nil && cerr != nil {
		err = hostErr("write", cerr)
	}
	if err != nil {
		return item{}, err
	}
	if it.Size >= 0 && written != it.Size {
		_ = h.root.Remove(part)
		return item{}, vfs.Errorf("download", "", vfs.ErrSizeMismatch, "下载长度 %d 与源文件 %d 不符", written, it.Size)
	}
	if !overwrite {
		if _, err := h.root.Lstat(name); err == nil {
			return item{}, vfs.Errorf("download", "", vfs.ErrExist, "本机已存在同名文件")
		}
	}
	if err := h.root.Rename(part, name); err != nil {
		return item{}, hostErr("rename", err)
	}
	if !it.Mod.IsZero() {
		_ = h.root.Chtimes(name, time.Now(), it.Mod)
	}
	return item{Rel: rel, Size: written, Mod: it.Mod}, nil
}

// ---------- URL ----------

// urlSrc 是 fetch_url 的源：一个 http(s) 地址（出站经 netsafe 公网客户端，拒绝内网与云元数据地址）。
type urlSrc struct {
	u      *url.URL
	client *http.Client
	size   int64
	name   string
	resp   *http.Response
}

func parseFetchURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, vfs.Errorf("fetch_url", "", vfs.ErrInvalidPath, "只支持不带账号密码的 http / https 地址")
	}
	return u, nil
}

func (s *urlSrc) Target(string) (*engine.Target, error) { return nil, vfs.ErrNotSupported }
func (s *urlSrc) Key() string                           { return "" }
func (s *urlSrc) Close() {
	if s.resp != nil {
		s.resp.Body.Close()
		s.resp = nil
	}
}

func (s *urlSrc) Stat(ctx context.Context) (item, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.u.String(), nil)
	if err != nil {
		return item{}, vfs.Errorf("fetch_url", "", vfs.ErrInvalidPath, "地址不正确")
	}
	req.Header.Set("User-Agent", "LemuniDrive")
	resp, err := s.client.Do(req)
	if err != nil {
		return item{}, vfs.Errorf("fetch_url", "", vfs.ErrUnavailable, "下载失败：%s", redactURLErr(err, s.u))
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		kind := vfs.ErrUnavailable
		if resp.StatusCode == http.StatusNotFound {
			kind = vfs.ErrNotExist
		} else if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
			kind = vfs.ErrPermission
		}
		return item{}, vfs.Errorf("fetch_url", "", kind, "服务器返回 HTTP %d", resp.StatusCode)
	}
	s.resp = resp
	s.size = resp.ContentLength
	if s.size < 0 {
		s.size = -1
	}
	s.name = urlFileName(s.u, resp)
	mod := time.Time{}
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		if t, err := http.ParseTime(lm); err == nil {
			mod = t
		}
	}
	return item{Size: s.size, Mod: mod}, nil
}

// redactURLErr 去掉错误里的地址（可能带签名参数）。
func redactURLErr(err error, u *url.URL) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := err.Error()
	msg = strings.ReplaceAll(msg, u.String(), u.Host)
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return msg
}

func urlFileName(u *url.URL, resp *http.Response) string {
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if n := sanitizeName(params["filename"]); n != "" {
				return n
			}
		}
	}
	if n := sanitizeName(path.Base(u.Path)); n != "" && n != "/" && n != "." {
		return n
	}
	return "download-" + strconv.FormatInt(time.Now().Unix(), 10)
}

func sanitizeName(n string) string {
	n = strings.TrimSpace(n)
	n = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return '_'
		}
		return r
	}, n)
	if n == "." || n == ".." || len(n) > 200 {
		return ""
	}
	if vfs.ValidName(n) != nil {
		return ""
	}
	return n
}

func (s *urlSrc) Walk(ctx context.Context, fn func(item) (bool, error)) error { return nil }

func (s *urlSrc) Open(ctx context.Context, rel string, off, n int64) (io.ReadCloser, error) {
	if off != 0 {
		return nil, vfs.Errorf("fetch_url", "", vfs.ErrNotSupported, "URL 下载不支持区间续传")
	}
	if s.resp == nil {
		// 重试：重新请求一次
		if _, err := s.Stat(ctx); err != nil {
			return nil, err
		}
	}
	resp := s.resp
	s.resp = nil
	return resp.Body, nil
}

func (s *urlSrc) Remove(ctx context.Context, rel string) error {
	return vfs.ErrNotSupported
}
