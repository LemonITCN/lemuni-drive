package mount

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/webdav"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

// webdavBackend 是兜底后端：只监听回环地址的 WebDAV 服务，Basic 认证，口令每次挂载随机生成。
// 还校验 Host 头（只接受 127.0.0.1 / localhost / [::1] 加本端口），防止网页借 DNS 重绑定访问。
type webdavBackend struct {
	c    *vfscache.Cache
	cfg  Config
	log  *slog.Logger
	addr string

	user string
	pass string

	mu   sync.Mutex
	srv  *http.Server
	ln   net.Listener
	url  string
	port string
}

func newWebDAVBackend(cfg Config, c *vfscache.Cache, log *slog.Logger) *webdavBackend {
	addr := cfg.WebDAVAddr
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	return &webdavBackend{c: c, cfg: cfg, log: log, addr: addr}
}

func randomSecret(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (b *webdavBackend) Kind() string       { return BackendWebDAV }
func (b *webdavBackend) MountPoint() string { return "" }

func (b *webdavBackend) WebDAV() *WebDAVInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.url == "" {
		return nil
	}
	return &WebDAVInfo{URL: b.url, Username: b.user, Password: b.pass}
}

func (b *webdavBackend) Start(ctx context.Context) error {
	ln, err := net.Listen("tcp", b.addr)
	if err != nil {
		return fmt.Errorf("WebDAV 服务监听失败: %w", err)
	}
	if ta, ok := ln.Addr().(*net.TCPAddr); !ok || !ta.IP.IsLoopback() {
		ln.Close()
		return errors.New("WebDAV 兜底服务只能监听本机回环地址")
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	b.user = "lemuni"
	b.pass = randomSecret(24)
	h := &webdav.Handler{
		FileSystem: &davFS{c: b.c},
		LockSystem: webdav.NewMemLS(),
		Logger: func(r *http.Request, err error) {
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				b.log.Debug("WebDAV 请求出错", "method", r.Method, "err", err)
			}
		},
	}
	srv := &http.Server{
		Handler:           b.guard(port, h),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          nil,
	}
	b.mu.Lock()
	b.srv, b.ln, b.port = srv, ln, port
	b.url = "http://" + ln.Addr().String() + "/"
	b.mu.Unlock()
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			b.log.Error("WebDAV 服务异常退出", "err", err)
		}
	}()
	return nil
}

// guard 做 Host 校验与 Basic 认证。
func (b *webdavBackend) guard(port string, next http.Handler) http.Handler {
	allowed := map[string]bool{
		"127.0.0.1:" + port: true,
		"localhost:" + port: true,
		"[::1]:" + port:     true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed[strings.ToLower(r.Host)] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		u, p, ok := r.BasicAuth()
		uok := subtle.ConstantTimeCompare([]byte(u), []byte(b.user)) == 1
		pok := subtle.ConstantTimeCompare([]byte(p), []byte(b.pass)) == 1
		if !ok || !uok || !pok {
			time.Sleep(200 * time.Millisecond) // 拖慢暴力尝试
			w.Header().Set("WWW-Authenticate", `Basic realm="LemuniDrive", charset="UTF-8"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "sandbox")
		next.ServeHTTP(w, r)
	})
}

func (b *webdavBackend) Stop(ctx context.Context, force bool) error {
	b.mu.Lock()
	srv := b.srv
	b.srv = nil
	b.url = ""
	b.mu.Unlock()
	if srv == nil {
		return nil
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return srv.Close()
	}
	return nil
}

// ---- webdav.FileSystem 适配 ----

type davFS struct {
	c *vfscache.Cache
}

func davClean(name string) (string, error) {
	return vfs.CleanPath(name)
}

func (d *davFS) Mkdir(ctx context.Context, name string, perm os.FileMode) error {
	rel, err := davClean(name)
	if err != nil {
		return osErr("mkdir", name, err)
	}
	return osErr("mkdir", name, d.c.Mkdir(ctx, rel))
}

func (d *davFS) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	rel, err := davClean(name)
	if err != nil {
		return nil, osErr("open", name, err)
	}
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC) == 0 {
		a, err := d.c.Stat(ctx, rel)
		if err != nil {
			return nil, osErr("open", name, err)
		}
		if a.IsDir {
			return &davDir{c: d.c, rel: rel, attr: a}, nil
		}
	}
	h, err := d.c.Open(ctx, rel, flag)
	if err != nil {
		if kindOf(err) == kIsDir && flag&(os.O_WRONLY|os.O_RDWR) == 0 {
			a, serr := d.c.Stat(ctx, rel)
			if serr == nil {
				return &davDir{c: d.c, rel: rel, attr: a}, nil
			}
		}
		return nil, osErr("open", name, err)
	}
	return &davFile{c: d.c, h: h}, nil
}

func (d *davFS) RemoveAll(ctx context.Context, name string) error {
	rel, err := davClean(name)
	if err != nil {
		return osErr("remove", name, err)
	}
	return osErr("remove", name, d.c.RemoveAll(ctx, rel))
}

func (d *davFS) Rename(ctx context.Context, oldName, newName string) error {
	o, err := davClean(oldName)
	if err != nil {
		return osErr("rename", oldName, err)
	}
	n, err := davClean(newName)
	if err != nil {
		return osErr("rename", newName, err)
	}
	return osErr("rename", oldName, d.c.Rename(ctx, o, n))
}

func (d *davFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	rel, err := davClean(name)
	if err != nil {
		return nil, osErr("stat", name, err)
	}
	a, err := d.c.Stat(ctx, rel)
	if err != nil {
		return nil, osErr("stat", name, err)
	}
	return fileInfo{a: a, ro: d.c.ReadOnly()}, nil
}

// fileInfo 把 vfscache.Attr 包装成 os.FileInfo。
type fileInfo struct {
	a   vfscache.Attr
	ro  bool
	sys any
}

func (f fileInfo) Name() string {
	if f.a.Name == "" {
		return "/"
	}
	return f.a.Name
}
func (f fileInfo) Size() int64 { return f.a.Size }
func (f fileInfo) Mode() fs.FileMode {
	if f.a.IsDir {
		if f.ro {
			return fs.ModeDir | 0o555
		}
		return fs.ModeDir | 0o755
	}
	if f.ro {
		return 0o444
	}
	return 0o644
}
func (f fileInfo) ModTime() time.Time {
	if f.a.ModTime.IsZero() {
		return time.Unix(0, 0)
	}
	return f.a.ModTime
}
func (f fileInfo) IsDir() bool { return f.a.IsDir }
func (f fileInfo) Sys() any    { return f.sys }

// ContentType 实现 webdav.ContentTyper：按扩展名判断，避免为列目录打开每个文件嗅探内容。
func (f fileInfo) ContentType(ctx context.Context) (string, error) {
	if t := mime.TypeByExtension(path.Ext(f.a.Name)); t != "" {
		return t, nil
	}
	return "application/octet-stream", nil
}

// ETag 实现 webdav.ETager。
func (f fileInfo) ETag(ctx context.Context) (string, error) {
	return `"` + strconv.FormatInt(f.ModTime().UnixNano(), 36) + "-" + strconv.FormatInt(f.a.Size, 36) + `"`, nil
}

type davFile struct {
	c   *vfscache.Cache
	h   *vfscache.Handle
	mu  sync.Mutex
	pos int64
}

func (f *davFile) Close() error { return osErr("close", f.h.Path(), f.h.Close()) }

func (f *davFile) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.h.ReadAt(p, f.pos)
	f.pos += int64(n)
	if err != nil && err != io.EOF {
		return n, osErr("read", f.h.Path(), err)
	}
	if n > 0 && err == io.EOF {
		err = nil
	}
	return n, err
}

func (f *davFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.h.WriteAt(p, f.pos)
	f.pos += int64(n)
	return n, osErr("write", f.h.Path(), err)
}

func (f *davFile) Seek(offset int64, whence int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var np int64
	switch whence {
	case io.SeekStart:
		np = offset
	case io.SeekCurrent:
		np = f.pos + offset
	case io.SeekEnd:
		np = f.h.Size() + offset
	default:
		return 0, os.ErrInvalid
	}
	if np < 0 {
		return 0, os.ErrInvalid
	}
	f.pos = np
	return np, nil
}

func (f *davFile) Readdir(int) ([]fs.FileInfo, error) {
	return nil, &os.PathError{Op: "readdir", Path: f.h.Path(), Err: errors.New("不是目录")}
}

func (f *davFile) Stat() (fs.FileInfo, error) {
	a, err := f.c.Stat(context.Background(), f.h.Path())
	if err != nil {
		return nil, osErr("stat", f.h.Path(), err)
	}
	a.Size = f.h.Size()
	return fileInfo{a: a, ro: f.c.ReadOnly()}, nil
}

type davDir struct {
	c    *vfscache.Cache
	rel  string
	attr vfscache.Attr
	mu   sync.Mutex
	list []vfscache.Attr
	read bool
	pos  int
}

func (d *davDir) Close() error { return nil }
func (d *davDir) Read([]byte) (int, error) {
	return 0, &os.PathError{Op: "read", Path: d.rel, Err: errors.New("是目录")}
}
func (d *davDir) Write([]byte) (int, error) {
	return 0, &os.PathError{Op: "write", Path: d.rel, Err: errors.New("是目录")}
}
func (d *davDir) Seek(int64, int) (int64, error) { return 0, nil }
func (d *davDir) Stat() (fs.FileInfo, error)     { return fileInfo{a: d.attr, ro: d.c.ReadOnly()}, nil }
func (d *davDir) Readdir(count int) ([]fs.FileInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.read {
		l, err := d.c.List(context.Background(), d.rel)
		if err != nil {
			return nil, osErr("readdir", d.rel, err)
		}
		d.list, d.read = l, true
	}
	rest := d.list[d.pos:]
	if count > 0 {
		if len(rest) == 0 {
			return nil, io.EOF
		}
		if len(rest) > count {
			rest = rest[:count]
		}
	}
	d.pos += len(rest)
	out := make([]fs.FileInfo, len(rest))
	for i, a := range rest {
		out[i] = fileInfo{a: a, ro: d.c.ReadOnly()}
	}
	return out, nil
}
