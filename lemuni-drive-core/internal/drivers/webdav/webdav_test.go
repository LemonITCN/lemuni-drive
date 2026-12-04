package webdav

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	xwebdav "golang.org/x/net/webdav"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

const (
	testUser = "alice"
	testPass = "s3cret-pass"
)

// newServer 起一个进程内 WebDAV 服务（golang.org/x/net/webdav），挂在 prefix 下，带 Basic 认证。
// 返回服务端的文件系统，用于直接检查服务端存下了什么。
//
// 驱动面对的是远端服务器，与本机系统无关；测试服务端在 Unix 上落到真实磁盘（webdav.Dir），
// 在 Windows 上改用内存文件系统：Windows 磁盘存不了 ? * " < > | 与结尾的点，用磁盘会把服务端的限制
// 当成驱动的问题，而这些名字正是要验证驱动编码是否正确的用例。
func newServer(t *testing.T, prefix string) (*httptest.Server, xwebdav.FileSystem, *int64) {
	t.Helper()
	var fs xwebdav.FileSystem = xwebdav.Dir(t.TempDir())
	if runtime.GOOS == "windows" {
		fs = xwebdav.NewMemFS()
	}
	h := &xwebdav.Handler{
		Prefix:     prefix,
		FileSystem: fs,
		LockSystem: xwebdav.NewMemLS(),
	}
	var count int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&count, 1)
		u, p, ok := r.BasicAuth()
		if !ok || u != testUser || p != testPass {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, fs, &count
}

// serverFiles 列出服务端文件系统里的全部文件（不含目录）。
func serverFiles(t *testing.T, fs xwebdav.FileSystem) []string {
	t.Helper()
	var out []string
	var walk func(dir string)
	walk = func(dir string) {
		f, err := fs.OpenFile(context.Background(), dir, os.O_RDONLY, 0)
		if err != nil {
			t.Fatalf("open %s: %v", dir, err)
		}
		fis, err := f.Readdir(-1)
		f.Close()
		if err != nil {
			t.Fatalf("readdir %s: %v", dir, err)
		}
		for _, fi := range fis {
			p := path.Join(dir, fi.Name())
			if fi.IsDir() {
				walk(p)
			} else {
				out = append(out, p)
			}
		}
	}
	walk("/")
	return out
}

// serverRead 读出服务端文件系统里 p 的内容。
func serverRead(fs xwebdav.FileSystem, p string) ([]byte, error) {
	f, err := fs.OpenFile(context.Background(), p, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func openStorage(t *testing.T, srv *httptest.Server, path, pass string) *Storage {
	t.Helper()
	s, err := driver{}.Open(context.Background(), vfs.Config{
		"preset": presetGeneric, "url": srv.URL + path, "username": testUser, "password": pass,
	}, vfs.Deps{HTTPClient: srv.Client(), SpoolDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s.(*Storage)
}

func TestConformance(t *testing.T) {
	srv, _, _ := newServer(t, "/dav")
	s := openStorage(t, srv, "/dav/", testPass)
	vfstest.Run(t, s, vfstest.Options{})
}

func TestConformanceRootPrefix(t *testing.T) {
	srv, _, _ := newServer(t, "")
	s := openStorage(t, srv, "", testPass)
	vfstest.Run(t, s, vfstest.Options{BigSize: 4 << 20})
}

func TestAuthExpired(t *testing.T) {
	srv, _, _ := newServer(t, "/dav")
	s := openStorage(t, srv, "/dav/", "wrong")
	if _, err := s.Stat(context.Background(), "/"); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("want ErrAuthExpired, got %v", err)
	}
	if err := s.Test(context.Background()); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("Test: want ErrAuthExpired, got %v", err)
	}
	if strings.Contains(s.Test(context.Background()).Error(), "wrong") {
		t.Fatalf("error leaks password")
	}
}

func TestNoHalfFileOnServer(t *testing.T) {
	srv, fs, _ := newServer(t, "/dav")
	s := openStorage(t, srv, "/dav/", testPass)
	ctx := context.Background()
	_, err := s.Put(ctx, "/x/half.bin", io.MultiReader(bytes.NewReader(make([]byte, 1<<20)), errReader{}), vfs.PutOptions{Size: 4 << 20})
	if err == nil {
		t.Fatal("put should fail")
	}
	// 服务端磁盘上不能留下任何文件（包括临时文件）
	if left := serverFiles(t, fs); len(left) > 0 {
		t.Fatalf("files left on server: %v", left)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("broken source") }

func TestPathEncoding(t *testing.T) {
	srv, fs, _ := newServer(t, "/dav")
	s := openStorage(t, srv, "/dav/", testPass)
	ctx := context.Background()
	name := "/a b/c#d?e%20f+g&h.txt"
	if _, err := s.Put(ctx, name, strings.NewReader("ok"), vfs.PutOptions{Size: 2}); err != nil {
		t.Fatal(err)
	}
	b, err := serverRead(fs, "/a b/c#d?e%20f+g&h.txt")
	if err != nil || string(b) != "ok" {
		t.Fatalf("server file: %q %v", b, err)
	}
	pg, err := s.List(ctx, "/a b", vfs.ListOptions{})
	if err != nil || len(pg.Entries) != 1 || pg.Entries[0].Path != name {
		t.Fatalf("list: %+v %v", pg.Entries, err)
	}
}

func TestQuotaNotSupported(t *testing.T) {
	srv, _, _ := newServer(t, "/dav")
	s := openStorage(t, srv, "/dav/", testPass)
	if _, err := s.Quota(context.Background()); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("want ErrNotSupported, got %v", err)
	}
}

func TestQuotaParse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(207)
		io.WriteString(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/remote.php/dav/files/u/</d:href>
<d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype><d:quota-available-bytes>1000</d:quota-available-bytes><d:quota-used-bytes>234</d:quota-used-bytes></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`)
	}))
	defer srv.Close()
	s := openStorage(t, srv, "/remote.php/dav/files/u/", testPass)
	q, err := s.Quota(context.Background())
	if err != nil || q.Free != 1000 || q.Used != 234 || q.Total != 1234 {
		t.Fatalf("quota %+v %v", q, err)
	}
}

func TestOpenConfig(t *testing.T) {
	ctx := context.Background()
	deps := vfs.Deps{HTTPClient: http.DefaultClient}
	for _, u := range []string{"", "ftp://x/", "http://user:pw@host/dav/", "notaurl"} {
		if _, err := (driver{}).Open(ctx, vfs.Config{"url": u}, deps); !errors.Is(err, vfs.ErrInvalidConfig) {
			t.Errorf("url %q: want ErrInvalidConfig, got %v", u, err)
		}
	}
	s, err := (driver{}).Open(ctx, vfs.Config{"preset": presetJianguoyun}, deps)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.(*Storage).urlFor("/我的坚果云/a b.txt", false); got != "https://dav.jianguoyun.com/dav/%E6%88%91%E7%9A%84%E5%9D%9A%E6%9E%9C%E4%BA%91/a%20b.txt" {
		t.Errorf("urlFor = %s", got)
	}
}
