package s3account

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 账号型：按路径所在的存储桶转给桶内实现；根目录不能生成；存储桶本身按桶判断、不能生成单个地址。
func TestPublicLinkAccount(t *testing.T) {
	ctx := context.Background()
	_, u := newFake(t, "alpha", "beta")
	fs, _ := open(t, u, vfs.Config{"link_domains": "files.example.com"})
	info := driver{}.Info()
	if len(info.Links) != 1 || info.Links[0] != vfs.LinkCapPublic {
		t.Fatalf("Links %v", info.Links)
	}
	has := false
	for _, f := range info.Fields {
		has = has || (f.Key == "link_domains" && strings.Contains(f.Help, "所有存储桶"))
	}
	if !has {
		t.Fatal("缺少访问域名配置项")
	}
	if _, err := fs.Put(ctx, "/alpha/d/x y.txt", strings.NewReader("alpha"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}

	if _, err := fs.PublicLinkInfo(ctx, "/"); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("根目录：%v", err)
	}
	if _, err := fs.PublicLink(ctx, "/", vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("根目录：%v", err)
	}
	if _, err := fs.PublicLinkInfo(ctx, "/nope/a"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("不存在的桶：%v", err)
	}
	bi, err := fs.PublicLinkInfo(ctx, "/alpha")
	if err != nil || len(bi.Domains) != 2 {
		t.Fatalf("存储桶：%+v %v", bi, err)
	}
	if _, err := fs.PublicLink(ctx, "/alpha", vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrIsDir) {
		t.Fatalf("存储桶本身：%v", err)
	}
	var pe *vfs.Error
	if _, err := fs.PublicLink(ctx, "/alpha/d", vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrIsDir) || !errors.As(err, &pe) || pe.Path != "/alpha/d" {
		t.Fatalf("目录（错误路径应换回存储路径）：%v", err)
	}
	if _, err := fs.PublicLink(ctx, "/alpha/none", vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("不存在：%v", err)
	}

	l, err := fs.PublicLink(ctx, "/alpha/d/x y.txt", vfs.PublicLinkOptions{})
	if err != nil || l.URL != u+"/alpha/d/x%20y.txt" {
		t.Fatalf("%+v %v", l, err)
	}
	l, err = fs.PublicLink(ctx, "/alpha/d/x y.txt", vfs.PublicLinkOptions{Signed: true, Expires: time.Hour})
	if err != nil || !l.Signed {
		t.Fatalf("%+v %v", l, err)
	}
	resp, err := http.Get(l.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "alpha" {
		t.Fatalf("签名地址下载 %d %q", resp.StatusCode, body)
	}
	// 手填域名对所有桶通用，地址带桶名
	l, err = fs.PublicLink(ctx, "/alpha/d/x y.txt", vfs.PublicLinkOptions{Domain: "files.example.com"})
	if err != nil || l.URL != "https://files.example.com/alpha/d/x%20y.txt" {
		t.Fatalf("%+v %v", l, err)
	}

	x, inner, err := fs.PublicLinkTarget(ctx, "/alpha/d/x y.txt")
	if err != nil || x == nil || inner != "/d/x y.txt" {
		t.Fatalf("PublicLinkTarget %q %v", inner, err)
	}

	// 批量导出
	var bt objfs.PublicLinkBatcher = fs
	if _, err := bt.PublicLinkBatch(ctx, "/", vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("根目录导出：%v", err)
	}
	if _, err := bt.PublicLinkBatch(ctx, "/alpha", vfs.PublicLinkOptions{Signed: true, Domain: "files.example.com", Expires: time.Hour}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("手填域名不能签名：%v", err)
	}
	gen, err := bt.PublicLinkBatch(ctx, "/alpha/d", vfs.PublicLinkOptions{Signed: true, Expires: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if l, err := gen(ctx, "/alpha/d/x y.txt"); err != nil || !l.Signed || !strings.HasPrefix(l.URL, u+"/alpha/d/x%20y.txt?") {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := gen(ctx, "/beta/d/x.txt"); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("别的桶：%v", err)
	}
	if _, err := gen(ctx, "/alpha"); !errors.Is(err, vfs.ErrIsDir) {
		t.Fatalf("桶本身：%v", err)
	}
}
