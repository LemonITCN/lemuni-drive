package mount

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/studio-b12/gowebdav"
	nfs "github.com/willscott/go-nfs"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache/fakefs"
)

var bg = context.Background()

func admin() *engine.Principal {
	return &engine.Principal{UserID: 1, Username: "admin", IsAdmin: true, LocalOwner: true, Source: engine.SourceLocal}
}

func newTestManager(t *testing.T, fs *fakefs.FS, onStatus func(Status)) *Manager {
	t.Helper()
	m, err := NewManager(Options{
		FS: fs, CacheDir: t.TempDir(), CacheMaxSize: 1 << 30,
		BlockSize: 64 << 10, WriteBackDelay: 100 * time.Millisecond, OnStatus: onStatus,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(bg, 10*time.Second)
		defer cancel()
		m.Close(ctx)
	})
	return m
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func waitUntil(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("超时：%s", what)
}

func TestValidateConfig(t *testing.T) {
	good := Config{ID: "m1", Name: "照片", Source: "/oss/photos"}
	if c, err := ValidateConfig(good); err != nil || c.Backend != BackendAuto || c.CacheMode != "full" {
		t.Fatalf("%+v %v", c, err)
	}
	bad := []Config{
		{ID: "../x", Source: "/"},
		{ID: "a b", Source: "/"},
		{ID: "ok", Name: "a/b", Source: "/"},
		{ID: "ok", Name: "a:b", Source: "/"},
		{ID: "ok", Source: "/a/../b"},
		{ID: "ok", Source: "/", Backend: "smb"},
		{ID: "ok", Source: "/", CacheMode: "turbo"},
		{ID: "ok", Source: "/", WebDAVAddr: "0.0.0.0:8080"},
		{ID: "ok", Source: "/", WebDAVAddr: "192.168.1.2:8080"},
	}
	for _, c := range bad {
		if _, err := ValidateConfig(c); err == nil {
			t.Fatalf("应拒绝 %+v", c)
		}
	}
	if _, err := ValidateConfig(Config{ID: "ok", Source: "/", WebDAVAddr: "127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareDirMountPoint(t *testing.T) {
	dir := t.TempDir()
	if err := prepareDirMountPoint(filepath.Join(dir, "new", "mp")); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(dir, "full")
	os.MkdirAll(full, 0o700)
	os.WriteFile(filepath.Join(full, "x"), []byte("x"), 0o600)
	if err := prepareDirMountPoint(full); err == nil {
		t.Fatal("非空目录应拒绝")
	}
	f := filepath.Join(dir, "file")
	os.WriteFile(f, nil, 0o600)
	if err := prepareDirMountPoint(f); err == nil {
		t.Fatal("文件应拒绝")
	}
}

// webdavMount 用 WebDAV 后端挂载 /s，返回客户端与状态。
func webdavMount(t *testing.T, m *Manager, id, source string, ro bool) (*gowebdav.Client, Status) {
	t.Helper()
	st, err := m.Mount(bg, admin(), Config{ID: id, Name: id, Source: source, Backend: BackendWebDAV, ReadOnly: ro})
	if err != nil {
		t.Fatal(err)
	}
	if st.State != StateMounted || st.WebDAV == nil || !strings.HasPrefix(st.WebDAV.URL, "http://127.0.0.1:") {
		t.Fatalf("状态不对：%+v", st)
	}
	cl := gowebdav.NewClient(st.WebDAV.URL, st.WebDAV.Username, st.WebDAV.Password)
	return cl, st
}

func TestWebDAVEndToEnd(t *testing.T) {
	fs := fakefs.New()
	fs.PutFile("/s/hello.txt", []byte("hello"))
	big := randBytes(300 << 10)
	fs.PutFile("/s/dir/big.bin", big)
	var mu sync.Mutex
	var events []Status
	m := newTestManager(t, fs, func(s Status) {
		mu.Lock()
		events = append(events, s)
		mu.Unlock()
	})
	cl, st := webdavMount(t, m, "w1", "/s", false)

	// 认证与 Host 校验
	resp, err := http.Get(st.WebDAV.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("没有口令应返回 401，实际 %d", resp.StatusCode)
	}
	req, _ := http.NewRequest("PROPFIND", st.WebDAV.URL, nil)
	req.SetBasicAuth(st.WebDAV.Username, "wrong")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错误口令应返回 401，实际 %d", resp.StatusCode)
	}
	req, _ = http.NewRequest("PROPFIND", st.WebDAV.URL, nil)
	req.Host = "evil.example.com"
	req.SetBasicAuth(st.WebDAV.Username, st.WebDAV.Password)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("外部 Host 应返回 403（防 DNS 重绑定），实际 %d", resp.StatusCode)
	}

	// 列目录、读取、区间读取
	infos, err := cl.ReadDir("/")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, fi := range infos {
		names = append(names, fi.Name())
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "dir,hello.txt" {
		t.Fatalf("列目录：%v", names)
	}
	if b, err := cl.Read("/hello.txt"); err != nil || string(b) != "hello" {
		t.Fatalf("读取：%q %v", b, err)
	}
	rc, err := cl.ReadStreamRange("/dir/big.bin", 200<<10, 1000)
	if err != nil {
		t.Fatal(err)
	}
	part, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(part, big[200<<10:200<<10+1000]) {
		t.Fatal("区间读取内容不对")
	}
	if got := fs.BytesRead.Load(); got > 128<<10 {
		t.Fatalf("区间读取不应下载整个文件，已读 %d 字节", got)
	}

	// 写入：先落缓存，延迟上传
	payload := randBytes(150 << 10)
	if err := cl.Write("/dir/up.bin", payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := cl.Read("/dir/up.bin"); err != nil || !bytes.Equal(b, payload) {
		t.Fatal("写入后立即读回不对")
	}
	waitUntil(t, 3*time.Second, "上传到存储", func() bool {
		b, err := fs.ReadFile("/s/dir/up.bin")
		return err == nil && bytes.Equal(b, payload)
	})

	// 目录、改名、删除
	if err := cl.Mkdir("/newdir", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cl.Rename("/hello.txt", "/newdir/hi.txt", false); err != nil {
		t.Fatal(err)
	}
	if b, _ := fs.ReadFile("/s/newdir/hi.txt"); string(b) != "hello" {
		t.Fatal("改名后存储里应在新位置")
	}
	if err := cl.Remove("/newdir/hi.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.ReadFile("/s/newdir/hi.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatal("删除后存储里应不存在")
	}
	if _, err := cl.Stat("/nothing"); err == nil {
		t.Fatal("不存在的文件 Stat 应失败")
	}

	// 固定、释放缓存、状态
	if err := m.PinPath("/s/dir", true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, "固定后完整下载", func() bool {
		items, _ := m.Items("w1", "/dir/big.bin")
		return len(items) == 1 && items[0].Cached == int64(len(big)) && items[0].Pinned
	})
	res, err := m.FreePath("/s/dir")
	if err != nil || res.Freed == 0 {
		t.Fatalf("释放缓存：%+v %v", res, err)
	}
	if st, ok := m.Get("w1"); !ok || len(st.Cache.Pins) != 0 {
		t.Fatalf("释放后应取消固定：%+v", st.Cache)
	}
	if _, err := m.FreePath("/other"); err == nil {
		t.Fatal("不在挂载里的路径应报错")
	}

	// 卸载前写入：卸载时会先上传
	last := randBytes(10)
	if err := cl.Write("/last.bin", last, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Unmount(bg, "w1", false); err != nil {
		t.Fatal(err)
	}
	if b, err := fs.ReadFile("/s/last.bin"); err != nil || !bytes.Equal(b, last) {
		t.Fatal("卸载时应把待上传文件传完")
	}
	if len(m.List()) != 0 {
		t.Fatal("卸载后列表应为空")
	}
	if _, err := cl.Read("/dir/up.bin"); err == nil {
		t.Fatal("卸载后 WebDAV 服务应已停止")
	}
	mu.Lock()
	n := len(events)
	mu.Unlock()
	if n == 0 {
		t.Fatal("应收到状态事件")
	}
}

func TestWebDAVReadOnlyAndErrors(t *testing.T) {
	fs := fakefs.New()
	fs.PutFile("/s/a.txt", []byte("a"))
	m := newTestManager(t, fs, nil)
	cl, _ := webdavMount(t, m, "ro", "/s", true)
	if b, err := cl.Read("/a.txt"); err != nil || string(b) != "a" {
		t.Fatal("只读挂载应能读")
	}
	if err := cl.Write("/b.txt", []byte("b"), 0o644); err == nil {
		t.Fatal("只读挂载写入应失败")
	}
	if err := cl.Remove("/a.txt"); err == nil {
		t.Fatal("只读挂载删除应失败")
	}
	// 重复 ID、挂载源不存在
	if _, err := m.Mount(bg, admin(), Config{ID: "ro", Source: "/s", Backend: BackendWebDAV}); err == nil {
		t.Fatal("重复 ID 应拒绝")
	}
	if _, err := m.Mount(bg, admin(), Config{ID: "x", Source: "/missing", Backend: BackendWebDAV}); err == nil {
		t.Fatal("挂载源不存在应失败")
	}
	if _, err := m.Mount(bg, admin(), Config{ID: "y", Source: "/s/a.txt", Backend: BackendWebDAV}); err == nil {
		t.Fatal("挂载源是文件应失败")
	}
	if len(m.List()) != 1 {
		t.Fatalf("失败的挂载不应留在列表里：%d", len(m.List()))
	}
}

func TestPendingUploadsSurviveRemount(t *testing.T) {
	fs := fakefs.New()
	fs.Mem.Mkdir(bg, "/s")
	m := newTestManager(t, fs, nil)
	cl, _ := webdavMount(t, m, "p1", "/s", false)
	fs.FailWrites(1000) // 存储一直失败
	if err := cl.Write("/keep.txt", []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(bg, 500*time.Millisecond)
	defer cancel()
	if err := m.Unmount(ctx, "p1", false); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteCache("p1", false); err == nil {
		t.Fatal("有未上传文件时不应删除缓存")
	}
	fs.FailWrites(0)
	webdavMount(t, m, "p1", "/s", false)
	waitUntil(t, 5*time.Second, "重新挂载后继续上传", func() bool {
		b, err := fs.ReadFile("/s/keep.txt")
		return err == nil && string(b) == "keep"
	})
}

func TestNFSMountRequestIsSingleUseAndSecret(t *testing.T) {
	fs := fakefs.New()
	fs.Mem.Mkdir(bg, "/s")
	m := newTestManager(t, fs, nil)
	webdavMount(t, m, "c", "/s", false)
	e, _ := m.entry("c")
	srv := newNFSServer(e.cache, m.log)
	h := newNFSHandler(&billyFS{c: e.cache}, srv.export, m.log)
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if st, _, _ := h.Mount(bg, a, nfs.MountRequest{Dirpath: []byte("/")}); st == nfs.MountStatusOk {
		t.Fatal("错误的导出路径应被拒绝")
	}
	if st, fsys, _ := h.Mount(bg, a, nfs.MountRequest{Dirpath: []byte(srv.export)}); st != nfs.MountStatusOk || fsys == nil {
		t.Fatal("正确的导出路径应允许挂载")
	}
	if st, _, _ := h.Mount(bg, a, nfs.MountRequest{Dirpath: []byte(srv.export)}); st == nfs.MountStatusOk {
		t.Fatal("第二次挂载请求应被拒绝")
	}
	// 句柄带随机前缀，伪造的句柄一律失效
	hd := h.ToHandle(nil, []string{"x"})
	if _, p, err := h.FromHandle(hd); err != nil || strings.Join(p, "/") != "x" {
		t.Fatal("合法句柄应能解析")
	}
	forged := append([]byte(nil), hd...)
	forged[0] ^= 0xff
	if _, _, err := h.FromHandle(forged); err == nil {
		t.Fatal("伪造的句柄应失效")
	}
	if _, _, err := h.FromHandle([]byte{1, 2, 3}); err == nil {
		t.Fatal("长度不对的句柄应失效")
	}
}
