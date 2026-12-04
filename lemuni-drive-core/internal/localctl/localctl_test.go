//go:build unix

package localctl

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
)

// shortDir 在 /tmp 下建数据目录（socket 路径有长度上限，t.TempDir 在 macOS 上太长）。
func shortDir(t *testing.T) datadir.Dir {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "lmd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return datadir.Dir{Root: d}
}

func TestListenServeDial(t *testing.T) {
	dir := shortDir(t)
	if Running(dir) {
		t.Fatal("还没监听不应显示运行中")
	}
	if _, err := Dial(context.Background(), dir); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("没有守护进程时应返回 ErrNotRunning，实际 %v", err)
	}
	ln, err := Listen(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "pong "+r.URL.Path) }), nil)
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	fi, err := os.Stat(dir.SockPath())
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket 权限应为 0600，实际 %o", fi.Mode().Perm())
	}
	if di, _ := os.Stat(dir.Root); di.Mode().Perm() != 0o700 {
		t.Fatalf("数据目录权限应为 0700，实际 %o", di.Mode().Perm())
	}
	res, err := HTTPClient(dir).Get(BaseURL + "/api/v1/info")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(b) != "pong /api/v1/info" {
		t.Fatalf("响应不对：%q", b)
	}
	if !Running(dir) {
		t.Fatal("应显示运行中")
	}
	// 同一数据目录不能有第二个监听者
	if _, err := Listen(dir, nil); err == nil {
		t.Fatal("第二次监听应失败")
	}
	_ = srv.Close()
	_ = ln.Close()
	if _, err := os.Stat(dir.SockPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("关闭后应删除 socket 文件")
	}
}

func TestStaleSocketReplaced(t *testing.T) {
	dir := shortDir(t)
	// 留下一个没有人监听的 socket 文件
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: dir.SockPath(), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	_ = l.Close()
	ln, err := Listen(dir, nil)
	if err != nil {
		t.Fatalf("残留的 socket 应被清理：%v", err)
	}
	_ = ln.Close()
}

func TestRefuseNonSocketFile(t *testing.T) {
	dir := shortDir(t)
	if err := os.WriteFile(dir.SockPath(), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(dir, nil); err == nil {
		t.Fatal("同名普通文件不应被覆盖")
	}
}

func TestPeerUIDCheck(t *testing.T) {
	dir := shortDir(t)
	ln, err := Listen(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	acc := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Listener.Accept()
		if err == nil {
			acc <- c
		}
	}()
	c, err := net.DialTimeout("unix", dir.SockPath(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	sc := <-acc
	defer sc.Close()
	if err := checkPeerUID(sc, os.Getuid()); err != nil {
		t.Fatalf("同一用户应通过：%v", err)
	}
	if uid, err := peerUID(sc.(*net.UnixConn)); err == nil {
		if err := checkPeerUID(sc, uid+1); !errors.Is(err, ErrPeerRejected) {
			t.Fatalf("UID 不一致应被拒绝：%v", err)
		}
	}
}

func TestPathTooLong(t *testing.T) {
	long := "/tmp/" + string(make([]byte, 0))
	for len(long) < 120 {
		long += "abcdefghij"
	}
	if _, err := Address(datadir.Dir{Root: long}); err == nil {
		t.Fatal("过长的 socket 路径应报错")
	}
}

func TestListenPathExtraSocket(t *testing.T) {
	base := shortDir(t).Root
	// 目录不存在时以 0700 创建
	p := base + "/grp/daemon.sock"
	ln, err := ListenPath(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "extra") }), nil)
	go func() { _ = srv.Serve(ln) }()
	if ln.Address() != p {
		t.Fatalf("地址不对：%s", ln.Address())
	}
	if di, _ := os.Stat(base + "/grp"); di.Mode().Perm() != 0o700 {
		t.Fatalf("目录权限应为 0700，实际 %o", di.Mode().Perm())
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket 权限应为 0600，实际 %v", fi.Mode())
	}
	c, err := net.DialTimeout("unix", p, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(c, "GET / HTTP/1.0\r\nHost: x\r\n\r\n")
	b, _ := io.ReadAll(c)
	c.Close()
	if !strings.HasSuffix(string(b), "extra") {
		t.Fatalf("响应不对：%q", b)
	}
	// 同一路径不能有第二个监听者
	if _, err := ListenPath(p, nil); err == nil {
		t.Fatal("第二次监听应失败")
	}
	_ = srv.Close()
	_ = ln.Close()
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("关闭后应删除 socket 文件")
	}

	// 已存在的宽权限目录收紧到 0700
	loose := base + "/loose"
	if err := os.Mkdir(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err = ListenPath(loose+"/d.sock", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	if di, _ := os.Stat(loose); di.Mode().Perm() != 0o700 {
		t.Fatalf("已有目录应收紧到 0700，实际 %o", di.Mode().Perm())
	}

	// 相对路径、过长路径、同名普通文件、父目录是符号链接都拒绝
	if _, err := ListenPath("rel/d.sock", nil); err == nil {
		t.Fatal("相对路径应被拒绝")
	}
	long := base + "/"
	for len(long) < 120 {
		long += "abcdefghij"
	}
	if _, err := ListenPath(long+"/d.sock", nil); err == nil {
		t.Fatal("过长的路径应被拒绝")
	}
	if err := os.WriteFile(base+"/f.sock", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ListenPath(base+"/f.sock", nil); err == nil {
		t.Fatal("同名普通文件不应被覆盖")
	}
	if err := os.Symlink(loose, base+"/link"); err != nil {
		t.Fatal(err)
	}
	if _, err := ListenPath(base+"/link/d.sock", nil); err == nil {
		t.Fatal("父目录是符号链接时应拒绝")
	}
}

func TestListenPathGroupContainer(t *testing.T) {
	for in, want := range map[string]string{
		"/Users/a/Library/Group Containers/T.cn.x/daemon.sock":     "/Users/a/Library/Group Containers/T.cn.x",
		"/Users/a/Library/Group Containers/T.cn.x/sub/daemon.sock": "/Users/a/Library/Group Containers/T.cn.x",
		"/Users/a/Library/Group Containers/daemon.sock":            "",
		"/tmp/x/daemon.sock": "",
	} {
		if got := inGroupContainer(in); got != want {
			t.Errorf("inGroupContainer(%q) = %q，应为 %q", in, got, want)
		}
	}
	// 组容器不存在时不代为创建（自己建出的是系统不认的残缺容器）
	base := shortDir(t).Root
	g := base + "/Library/Group Containers/T.x"
	if _, err := ListenPath(g+"/d.sock", nil); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("组容器不存在时应拒绝：%v", err)
	}
	if _, err := os.Stat(g); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("不应创建组容器目录")
	}
	// 已存在（这里是普通目录，模拟系统建好的容器）时照常监听
	if err := os.MkdirAll(g, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := ListenPath(g+"/d.sock", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
}
