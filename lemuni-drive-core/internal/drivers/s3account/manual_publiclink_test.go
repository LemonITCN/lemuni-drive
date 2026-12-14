package s3account

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// TestManualPublicLink 用真实账号手测访问链接（docs/spec.md §8.5）：写一个文件，列出域名与公共读判断，
// 带签名的地址（40 分钟）必须能下载；不带签名的地址按公共读判断核对（公共读应 200，私有读应 403）。
// 配置文件路径由 LEMUNI_S3_ACCOUNT_CONFIG 给出，测试用的存储桶由 LEMUNI_S3_ACCOUNT_BUCKET 给出；没有设置时跳过。输出不打印配置、密钥与签名地址。
func TestManualPublicLink(t *testing.T) {
	path := os.Getenv("LEMUNI_S3_ACCOUNT_CONFIG")
	if path == "" || os.Getenv("LEMUNI_S3_ACCOUNT_BUCKET") == "" {
		t.Skip("未设置 LEMUNI_S3_ACCOUNT_CONFIG 或 LEMUNI_S3_ACCOUNT_BUCKET，跳过真实账号手测")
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
	root := "/" + os.Getenv("LEMUNI_S3_ACCOUNT_BUCKET")
	p := root + "/publiclink-manual-" + strconv.FormatInt(time.Now().UnixNano(), 36) + " 测试.txt"
	if _, err := st.Put(ctx, p, strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatalf("写入失败：%v", err)
	}
	defer st.Remove(context.WithoutCancel(ctx), p)
	pl := st.(vfs.PublicLinker)
	info, err := pl.PublicLinkInfo(ctx, p)
	if err != nil {
		t.Fatalf("查询访问链接信息失败：%v", err)
	}
	pub := "未知"
	if info.Public != nil {
		pub = strconv.FormatBool(*info.Public) + "（" + info.PublicSource + "）"
	}
	t.Logf("公共读：%s，最长有效期 %v，提示 %v", pub, info.MaxExpires, info.Warnings)
	for _, d := range info.Domains {
		t.Logf("  域名 %s://%s 类别=%s 可签名=%v 默认=%v", d.Scheme, d.Host, d.Kind, d.Signable, d.Default)
	}
	status := func(u string) int {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatalf("下载失败（地址已隐去）：%v", errors.Unwrap(err))
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	l, err := pl.PublicLink(ctx, p, vfs.PublicLinkOptions{Signed: true, Expires: 40 * time.Minute, Download: true})
	if err != nil {
		t.Fatalf("生成带签名的地址失败：%v", err)
	}
	if c := status(l.URL); c != 200 {
		t.Fatalf("带签名的地址返回 %d", c)
	}
	l, err = pl.PublicLink(ctx, p, vfs.PublicLinkOptions{})
	if err != nil {
		t.Fatalf("生成不带签名的地址失败：%v", err)
	}
	c := status(l.URL)
	t.Logf("不带签名的地址返回 %d", c)
	if info.Public != nil && *info.Public != (c == 200) {
		t.Errorf("公共读判断（%v）与实际访问结果（%d）不一致", *info.Public, c)
	}
}
