package ftp

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

// 真实 FTP 服务器测试：设置 LEMUNI_TEST_FTP_ADDR（主机:端口）/ USER / PASSWORD / TLS（none、explicit、implicit，默认 none）
// / INSECURE（1 表示不校验证书）时运行。CI 用 vsftpd 服务容器跑（.github/workflows/ci.yml 的 protocols 任务），
// 手测见 scripts/manual/ftp.sh。会在登录目录下建临时目录 lemuni-test-<随机>，结束后删除。
func TestReal(t *testing.T) {
	addr := os.Getenv("LEMUNI_TEST_FTP_ADDR")
	if addr == "" {
		t.Skip("未设置 LEMUNI_TEST_FTP_ADDR，跳过真实 FTP 测试")
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)
	mode := os.Getenv("LEMUNI_TEST_FTP_TLS")
	if mode == "" {
		mode = tlsNone
	}
	base := "lemuni-test-" + randHex()
	cfg := vfs.Config{"host": host, "port": float64(port), "username": os.Getenv("LEMUNI_TEST_FTP_USER"),
		"password": os.Getenv("LEMUNI_TEST_FTP_PASSWORD"), "tls": mode, "insecure_skip_verify": os.Getenv("LEMUNI_TEST_FTP_INSECURE") == "1",
		"root": base + "/存储 根"}
	var dc dialCounter
	ctx := context.Background()
	open := func(c vfs.Config) *Storage {
		st, err := driver{}.Open(ctx, c, vfs.Deps{Dial: dc.dial})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		return st.(*Storage)
	}
	st := open(cfg)
	vfstest.Run(t, st, vfstest.Options{BigSize: 9<<20 + 13, Features: driver{}.Features(cfg)})
	// 清理临时目录（根目录的上一级）
	parent := cfg.Clone()
	parent["root"] = ""
	pst := open(parent)
	if err := pst.Remove(ctx, "/"+base); err != nil && !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("清理失败：%v", err)
	}
	wrong := cfg.Clone()
	wrong["password"] = "wrong-password"
	err = open(wrong).Test(ctx)
	if !errors.Is(err, vfs.ErrAuthExpired) || strings.Contains(err.Error(), "wrong-password") {
		t.Fatalf("密码错误应报 ErrAuthExpired 且不含密码：%v", err)
	}
}
