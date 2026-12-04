package smb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudsoda/go-smb2"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

type dialCounter struct{ n atomic.Int64 }

func (d *dialCounter) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.n.Add(1)
	var nd net.Dialer
	return nd.DialContext(ctx, network, addr)
}

func TestConfig(t *testing.T) {
	dial := (&dialCounter{}).dial
	bad := []vfs.Config{
		{"share": "s"},
		{"host": "h"},
		{"host": `\\nas`, "share": "s"},
		{"host": "h", "share": "a:b"},
		{"host": "h", "share": "s", "port": float64(70000)},
		{"host": "h", "share": "s", "root": "a/../b"},
	}
	for _, c := range bad {
		if _, err := (driver{}).Open(context.Background(), c, vfs.Deps{Dial: dial}); !errors.Is(err, vfs.ErrInvalidConfig) {
			t.Errorf("配置 %v 应报 ErrInvalidConfig：%v", c, err)
		}
	}
	st, err := (driver{}).Open(context.Background(), vfs.Config{"host": "nas", "share": `\public\`, "root": `/照片\2026/`}, vfs.Deps{Dial: dial})
	if err != nil {
		t.Fatal(err)
	}
	s := st.(*Storage)
	if s.addr != "nas:445" || s.share != "public" || s.user != "guest" || s.base != "照片/2026" {
		t.Fatalf("配置解析不对：%+v", s)
	}
	if s.name("/") != "照片/2026" || s.name("/a/b") != "照片/2026/a/b" {
		t.Fatalf("路径映射不对：%q %q", s.name("/"), s.name("/a/b"))
	}
	s.base = ""
	if s.name("/") != "" || s.name("/a") != "a" {
		t.Fatal("共享根目录的路径映射不对")
	}
}

func TestMapErr(t *testing.T) {
	cases := []struct {
		err  error
		kind error
	}{
		{&fs.PathError{Op: "open", Path: "x", Err: os.ErrNotExist}, vfs.ErrNotExist},
		{&fs.PathError{Op: "open", Path: "x", Err: os.ErrPermission}, vfs.ErrPermission},
		{&os.LinkError{Op: "rename", Err: os.ErrExist}, vfs.ErrExist},
		{&smb2.ResponseError{Code: ntStatusDiskFull}, vfs.ErrQuotaExceeded},
		{&smb2.ResponseError{Code: ntStatusDirNotEmpty}, vfs.ErrNotEmpty},
		{&smb2.ResponseError{Code: ntStatusObjectNameInvalid}, vfs.ErrInvalidPath},
		{&smb2.TransportError{Err: errors.New("reset")}, vfs.ErrUnavailable},
		{context.Canceled, vfs.ErrUnavailable},
	}
	for _, c := range cases {
		if got := mapErr("op", "/p", c.err); !errors.Is(got, c.kind) {
			t.Errorf("%v => %v，应为 %v", c.err, got, c.kind)
		}
	}
}

func TestConnectRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	st, err := (driver{}).Open(context.Background(), vfs.Config{"host": "127.0.0.1", "port": float64(port), "share": "s"},
		vfs.Deps{Dial: (&dialCounter{}).dial})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Stat(context.Background(), "/"); !errors.Is(err, vfs.ErrUnavailable) {
		t.Fatalf("连不上时应报 ErrUnavailable：%v", err)
	}
}

// 真实 SMB 服务器测试：设置 LEMUNI_TEST_SMB_ADDR（主机:端口）/ SHARE / USER / PASSWORD 时运行。
// CI 用 Samba 服务容器跑（.github/workflows/ci.yml 的 protocols 任务）；本机没有 SMB 服务器时跳过。
func TestReal(t *testing.T) {
	addr := os.Getenv("LEMUNI_TEST_SMB_ADDR")
	if addr == "" {
		t.Skip("未设置 LEMUNI_TEST_SMB_ADDR，跳过真实 SMB 测试")
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)
	base := fmt.Sprintf("lemuni-test-%s", randHex())
	cfg := vfs.Config{"host": host, "port": float64(port), "share": os.Getenv("LEMUNI_TEST_SMB_SHARE"),
		"username": os.Getenv("LEMUNI_TEST_SMB_USER"), "password": os.Getenv("LEMUNI_TEST_SMB_PASSWORD"), "root": base + "/存储 根"}
	var dc dialCounter
	ctx := context.Background()
	open := func(c vfs.Config) *Storage {
		st, err := (driver{}).Open(ctx, c, vfs.Deps{Dial: dc.dial})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return st.(*Storage)
	}
	st := open(cfg)
	t.Cleanup(func() {
		_ = st.with(context.Background(), true, func(fsys *smb2.Share) error { return fsys.RemoveAll(base) })
	})
	vfstest.Run(t, st, vfstest.Options{BigSize: 9<<20 + 13, Features: driver{}.Features(cfg)})
	if dc.n.Load() == 0 {
		t.Fatal("SMB 应经 Deps.Dial 拨号")
	}
	if q, err := st.Quota(ctx); err != nil || q.Total <= 0 {
		t.Fatalf("容量：%+v %v", q, err)
	}
	// 断线后自动重连
	st.drop(st.current())
	if _, err := st.Put(ctx, "/after-drop.txt", strings.NewReader("ok"), vfs.PutOptions{Size: 2}); err != nil {
		t.Fatal(err)
	}
	// 目录复制
	if _, err := st.Put(ctx, "/cpd/a/x.txt", strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Copy(ctx, "/cpd", "/cpd2", false); err != nil {
		t.Fatal(err)
	}
	if e, err := st.Stat(ctx, "/cpd2/a/x.txt"); err != nil || e.Size != 1 {
		t.Fatalf("复制后的文件：%+v %v", e, err)
	}
	// 共享不存在
	missing := cfg.Clone()
	missing["share"] = "no-such-share"
	if err := open(missing).Test(ctx); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("共享不存在应报 ErrInvalidConfig：%v", err)
	}
	// 密码错误
	wrong := cfg.Clone()
	wrong["password"] = "wrong-password"
	err = open(wrong).Test(ctx)
	if !errors.Is(err, vfs.ErrAuthExpired) || strings.Contains(err.Error(), "wrong-password") {
		t.Fatalf("密码错误应报 ErrAuthExpired 且不含密码：%v", err)
	}
}
