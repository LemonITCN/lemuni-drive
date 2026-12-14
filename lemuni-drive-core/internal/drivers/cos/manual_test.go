package cos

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

// TestManualConformance 用真实账号跑一致性测试（scripts/manual/cos.sh test）。
// 配置文件路径由 LEMUNI_COS_CONFIG 给出，内容是驱动配置 JSON；没有设置时跳过。测试输出不打印配置与密钥。
func TestManualConformance(t *testing.T) {
	path := os.Getenv("LEMUNI_COS_CONFIG")
	if path == "" {
		t.Skip("未设置 LEMUNI_COS_CONFIG，跳过真实账号手测")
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

// TestManualPublicLink 用真实账号手测访问链接（LEMUNI_COS_CONFIG 同上；没有设置时跳过）：
// 列出自动发现的域名（只打印主机与类别，不打印地址里的签名），默认域名上的签名地址能下载、带附件头，
// 每个可签名域名上的签名地址都能下载。私有读存储桶上不带签名的地址应返回 403。
func TestManualPublicLink(t *testing.T) {
	path := os.Getenv("LEMUNI_COS_CONFIG")
	if path == "" {
		t.Skip("未设置 LEMUNI_COS_CONFIG，跳过真实账号手测")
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
	t.Logf("权限：%s（%s）", pub, info.PublicSource)
	for _, d := range info.Domains {
		t.Logf("域名：%s://%s 类别 %s 可签名 %v 默认 %v", d.Scheme, d.Host, d.Kind, d.Signable, d.Default)
	}
	for _, w := range info.Warnings {
		t.Logf("提示：%s", w)
	}
	get := func(u string) (int, http.Header) {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatalf("下载失败：%v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode, resp.Header
	}
	for _, d := range info.Domains {
		if !d.Signable {
			continue
		}
		lk, err := pl.PublicLink(ctx, p, vfs.PublicLinkOptions{Domain: d.Host, Signed: true, Expires: 40 * time.Minute, Download: true})
		if err != nil {
			t.Fatalf("生成 %s 上的签名地址失败：%v", d.Host, err)
		}
		code, h := get(lk.URL)
		if code != 200 {
			t.Errorf("%s 上的签名地址返回 %d", d.Host, code)
		} else if !strings.Contains(h.Get("Content-Disposition"), "attachment") {
			t.Errorf("%s 上的签名地址没有附件头", d.Host)
		}
	}
	lk, err := pl.PublicLink(ctx, p, vfs.PublicLinkOptions{})
	if err != nil {
		t.Fatalf("生成不带签名的地址失败：%v", err)
	}
	code, _ := get(lk.URL)
	t.Logf("默认域名不带签名的地址返回 %d", code)
	if info.Public != nil && *info.Public != (code == 200) {
		t.Errorf("权限判断（%s）与实际访问结果（%d）不一致", pub, code)
	}
}
