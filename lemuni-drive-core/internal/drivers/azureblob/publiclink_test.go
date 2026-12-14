package azureblob

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func getBody(t *testing.T, u string) (int, string) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestPublicLinkAzure(t *testing.T) {
	info := driver{}.Info()
	if len(info.Links) != 1 || info.Links[0] != vfs.LinkCapPublic {
		t.Fatalf("Links %v", info.Links)
	}
	has := false
	for _, fd := range info.Fields {
		has = has || (fd.Key == "link_domains" && !strings.Contains(fd.Help, "只能生成不带签名"))
	}
	if !has {
		t.Fatal("缺少访问域名配置项")
	}

	f := newFake(t, "")
	cfg := f.config()
	// localhost 与 127.0.0.1 指向同一个假服务：手填域名上的签名地址也能实际验证
	host := strings.TrimPrefix(f.srv.URL, "http://")
	manual := "http://" + strings.Replace(host, "127.0.0.1", "localhost", 1)
	cfg["link_domains"] = manual
	st := openT(t, cfg)
	ctx := context.Background()
	if _, err := st.Put(ctx, "/目录/报告 1.txt", strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}

	set := func(access string, denied bool) {
		f.mu.Lock()
		f.publicAccess, f.propsDenied = access, denied
		f.mu.Unlock()
	}
	set("blob", false)
	pi, err := st.PublicLinkInfo(ctx, "/目录/报告 1.txt")
	if err != nil {
		t.Fatal(err)
	}
	if pi.Public == nil || !*pi.Public || pi.PublicSource != "container_access" || pi.MaxExpires != 0 {
		t.Fatalf("%+v", pi)
	}
	if len(pi.Domains) != 2 || pi.Domains[0].Host != host || !pi.Domains[0].Signable || !pi.Domains[0].Default ||
		pi.Domains[1].Kind != vfs.LinkDomainManual || !pi.Domains[1].Signable || pi.Domains[1].Note != "" {
		t.Fatalf("域名 %+v", pi.Domains)
	}
	set("", false)
	if pi, _ = st.PublicLinkInfo(ctx, "/目录"); pi.Public == nil || *pi.Public {
		t.Fatalf("私有容器：%+v", pi)
	}
	set("", true)
	if pi, _ = st.PublicLinkInfo(ctx, "/目录/报告 1.txt"); pi.Public != nil {
		t.Fatalf("没权限时应判断不了：%+v", pi)
	}
	set("", false)

	// 不带签名：默认域名
	l, err := st.PublicLink(ctx, "/目录/报告 1.txt", vfs.PublicLinkOptions{})
	if err != nil || l.URL != f.srv.URL+"/data/%E7%9B%AE%E5%BD%95/%E6%8A%A5%E5%91%8A%201.txt" {
		t.Fatalf("%+v %v", l, err)
	}
	// 带签名：默认域名与手填域名都能下载，不设上限，可带附件名
	for _, dom := range []string{"", strings.TrimPrefix(manual, "http://")} {
		l, err := st.PublicLink(ctx, "/目录/报告 1.txt", vfs.PublicLinkOptions{Domain: dom, Signed: true, Expires: 3 * 365 * 24 * time.Hour, Download: true, Filename: "下载.txt"})
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(l.URL)
		if u.Query().Get("sp") != "r" || u.Query().Get("sr") != "b" || u.Query().Get("spr") != "" || !strings.Contains(u.Query().Get("rscd"), "attachment") {
			t.Fatalf("签名参数 %s", l.URL)
		}
		if code, body := getBody(t, l.URL); code != 200 || body != "hello" {
			t.Fatalf("%s 下载 %d %q", dom, code, body)
		}
	}
	f.mu.Lock()
	bad := f.badSigs
	f.mu.Unlock()
	if bad != 0 {
		t.Fatalf("%d 个签名校验失败", bad)
	}
	if _, err := st.PublicLink(ctx, "/目录", vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrIsDir) {
		t.Fatalf("目录：%v", err)
	}
	if _, err := st.PublicLink(ctx, "/目录/报告 1.txt", vfs.PublicLinkOptions{Domain: "x.example.com"}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("别的域名：%v", err)
	}
}

// https 域名的 SAS 限定 https；自定义域名路径是 /<容器>/<blob>，不带端点里的路径。
func TestPublicLinkAzureHTTPS(t *testing.T) {
	c, err := ParseConfig(vfs.Config{"account": "lemunitest", "account_key": "a2V5", "container": "data",
		"endpoint": "https://127.0.0.1:10000/lemunitest", "link_domains": "cdn.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	st := open(c, &http.Client{}, time.Now)
	b := st.Backend().(*backend)
	ds, _, _, _ := b.LinkDomains(context.Background())
	if u := b.ObjectURL(ds[0], "a b"); u != "https://127.0.0.1:10000/lemunitest/data/a%20b" {
		t.Fatalf("默认域名地址 %s", u)
	}
	md := vfs.LinkDomain{Host: "cdn.example.com", Scheme: "https"}
	su, err := b.PresignURL(context.Background(), md, "a b", time.Hour, "")
	if err != nil || !strings.HasPrefix(su, "https://cdn.example.com/data/a%20b?") || !strings.Contains(su, "spr=https") {
		t.Fatalf("%s %v", su, err)
	}
}

// 用 SAS 令牌认证时不能签名：默认域名与手填域名都标为不可签名并说明原因。
func TestPublicLinkAzureSASMode(t *testing.T) {
	f := newFake(t, "")
	f.sas = "fake-sig"
	cfg := f.config()
	delete(cfg, "account_key")
	cfg["sas"] = "sv=2022-11-02&sig=fake-sig"
	cfg["link_domains"] = "cdn.example.com"
	st := openT(t, cfg)
	ctx := context.Background()
	if _, err := st.Put(ctx, "/a.txt", strings.NewReader("hi"), vfs.PutOptions{Size: 2}); err != nil {
		t.Fatal(err)
	}
	pi, err := st.PublicLinkInfo(ctx, "/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range pi.Domains {
		if d.Signable || !strings.Contains(d.Note, "SAS") {
			t.Fatalf("%+v", d)
		}
	}
	if _, err := st.PublicLink(ctx, "/a.txt", vfs.PublicLinkOptions{Signed: true, Expires: time.Hour}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("%v", err)
	}
	if l, err := st.PublicLink(ctx, "/a.txt", vfs.PublicLinkOptions{}); err != nil || strings.Contains(l.URL, "sig") {
		t.Fatalf("不带签名的地址不能带用户的令牌：%+v %v", l, err)
	}
}
