package oss

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

// TestManualConformance 用真实账号跑一致性测试（scripts/manual/oss.sh test）。
// 配置文件路径由 LEMUNI_OSS_CONFIG 给出，内容是驱动配置 JSON；没有设置时跳过。测试输出不打印配置与密钥。
func TestManualConformance(t *testing.T) {
	path := os.Getenv("LEMUNI_OSS_CONFIG")
	if path == "" {
		t.Skip("未设置 LEMUNI_OSS_CONFIG，跳过真实账号手测")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取配置失败：%v", err)
	}
	var cfg vfs.Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal("配置文件不是合法的 JSON")
	}
	ctx := context.Background()
	st, err := driver{}.Open(ctx, cfg, vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatalf("打开存储失败：%v", err)
	}
	defer st.Close()
	if err := st.(vfs.Tester).Test(ctx); err != nil {
		t.Fatalf("连通性检查失败：%v", err)
	}
	vfstest.Run(t, st, vfstest.Options{Features: driver{}.Features(cfg)})

	// 预签名地址能直接下载。
	p := "/vfstest-link-" + strings.ReplaceAll(t.Name(), "/", "-") + ".txt"
	if _, err := st.Put(ctx, p, strings.NewReader("hello"), vfs.PutOptions{Size: 5, Overwrite: true}); err != nil {
		t.Fatalf("写入失败：%v", err)
	}
	defer st.Remove(ctx, p)
	lk, err := st.(vfs.Linker).Link(ctx, p, vfs.LinkOptions{Download: true, Filename: "下载 测试.txt"})
	if err != nil {
		t.Fatalf("生成预签名地址失败：%v", err)
	}
	resp, err := http.Get(lk.URL)
	if err != nil {
		t.Fatalf("预签名下载失败：%v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Equal(body, []byte("hello")) {
		t.Fatalf("预签名下载返回 %d，内容长度 %d", resp.StatusCode, len(body))
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Errorf("预签名下载没有附件头：%q", cd)
	}
}

// TestManualPublicLink 用真实账号核对访问链接（scripts/manual/oss.sh test 同一个配置）：列出查到的域名与公共读判断，
// 在每个可签名的域名上生成 10 分钟签名地址并下载。只打印主机、类别与状态码，不打印签名地址。
func TestManualPublicLink(t *testing.T) {
	path := os.Getenv("LEMUNI_OSS_CONFIG")
	if path == "" {
		t.Skip("未设置 LEMUNI_OSS_CONFIG，跳过真实账号手测")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取配置失败：%v", err)
	}
	var cfg vfs.Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal("配置文件不是合法的 JSON")
	}
	ctx := context.Background()
	st, err := driver{}.Open(ctx, cfg, vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatalf("打开存储失败：%v", err)
	}
	defer st.Close()
	p := "/vfstest-public-link.txt"
	if _, err := st.Put(ctx, p, strings.NewReader("hello"), vfs.PutOptions{Size: 5, Overwrite: true}); err != nil {
		t.Fatalf("写入失败：%v", err)
	}
	defer st.Remove(ctx, p)
	pl := st.(vfs.PublicLinker)
	info, err := pl.PublicLinkInfo(ctx, p)
	if err != nil {
		t.Fatalf("查询访问链接信息失败：%v", err)
	}
	pub := "未知"
	if info.Public != nil {
		pub = map[bool]string{true: "公共读", false: "私有读"}[*info.Public]
	}
	t.Logf("权限：%s（%s）；提示：%v", pub, info.PublicSource, info.Warnings)
	for _, d := range info.Domains {
		t.Logf("域名 %s %s://%s 可签名=%v 默认=%v", d.Kind, d.Scheme, d.Host, d.Signable, d.Default)
		if !d.Signable {
			continue
		}
		lk, err := pl.PublicLink(ctx, p, vfs.PublicLinkOptions{Domain: d.Host, Signed: true, Expires: 10 * time.Minute, Download: true})
		if err != nil {
			t.Errorf("%s 生成签名地址失败：%v", d.Host, err)
			continue
		}
		resp, err := http.Get(lk.URL)
		if err != nil {
			t.Logf("%s 下载失败（内网域名在外网打不开属正常）：%v", d.Host, netErrText(err))
			continue
		}
		resp.Body.Close()
		t.Logf("%s 签名地址下载状态 %d", d.Host, resp.StatusCode)
		if d.Kind == vfs.LinkDomainDefault && d.Default && resp.StatusCode != 200 {
			t.Errorf("默认域名上的签名地址应能下载，实际 %d", resp.StatusCode)
		}
	}
}
