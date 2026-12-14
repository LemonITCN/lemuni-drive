package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
)

func TestPublicLinkEndpoints(t *testing.T) {
	f := newFixture(t)
	b := enginetest.UniqueBucket()
	f.env.Add(t, "s", "memlink", map[string]any{"bucket": b, "public": true})
	f.env.Put(t, "/s/a.txt", "a")
	f.env.Put(t, "/s/资料/b.txt", "bb")
	f.env.Put(t, "/s/资料/c.txt", "ccc")
	c := f.localClient()
	f.bindUser("admin", true)
	bob, _ := f.bindUser("bob", false)
	f.env.Grant(t, bob.ID, "s", "/", "read")
	bc := f.sessionFor(bob)

	// info：read 就行；public 为 true；max_expires_seconds 由 MaxExpires 转出
	for _, cl := range []*client{c, bc} {
		r := cl.do(http.MethodPost, "/api/v1/fs/public-link/info", map[string]any{"path": "/s/a.txt"}, nil)
		var info struct {
			Public     *bool            `json:"public"`
			Domains    []map[string]any `json:"domains"`
			MaxExpires int64            `json:"max_expires_seconds"`
			Warnings   []string         `json:"warnings"`
		}
		r.json(t, &info)
		if r.status != 200 || info.Public == nil || !*info.Public || len(info.Domains) != 2 || info.MaxExpires != 7*24*3600 || len(info.Warnings) != 1 {
			t.Fatalf("info：%d %s", r.status, r.body)
		}
	}
	// 生成：read 不行
	want(t, bc.do(http.MethodPost, "/api/v1/fs/public-link", map[string]any{"path": "/s/a.txt"}, nil), 403, "")
	// 不带签名：没有 expires
	r := c.do(http.MethodPost, "/api/v1/fs/public-link", map[string]any{"path": "/s/a.txt"}, nil)
	want(t, r, 200, "")
	if !strings.Contains(string(r.body), `"url":"https://`+b+`.obj.test/a.txt"`) || strings.Contains(string(r.body), "expires") ||
		!strings.Contains(string(r.body), `"public":true`) || !strings.Contains(string(r.body), `"signed":false`) {
		t.Fatalf("不带签名：%s", r.body)
	}
	// 带签名
	r = c.do(http.MethodPost, "/api/v1/fs/public-link", map[string]any{"path": "/s/a.txt", "signed": true, "expires_seconds": 2400, "download": true}, nil)
	var link struct {
		URL     string     `json:"url"`
		Signed  bool       `json:"signed"`
		Expires *time.Time `json:"expires"`
	}
	r.json(t, &link)
	if r.status != 200 || !link.Signed || link.Expires == nil || !strings.Contains(link.URL, "exp=2400&download=1") {
		t.Fatalf("带签名：%d %s", r.status, r.body)
	}
	want(t, c.do(http.MethodPost, "/api/v1/fs/public-link", map[string]any{"path": "/s/a.txt", "signed": true}, nil), 400, "bad_request")
	want(t, c.do(http.MethodPost, "/api/v1/fs/public-link", map[string]any{"path": "/s/a.txt", "domain": "cdn." + b + ".test", "signed": true, "expires_seconds": 60}, nil), 400, "bad_request")

	// 导出 txt
	r = c.do(http.MethodPost, "/api/v1/fs/public-link/export", map[string]any{"path": "/s"}, nil)
	want(t, r, 200, "")
	if r.header.Get(HeaderExportCount) != "3" || r.header.Get(HeaderExportTruncated) != "" ||
		!strings.HasPrefix(r.header.Get("Content-Type"), "text/plain") || len(strings.Split(strings.TrimSpace(string(r.body)), "\n")) != 3 {
		t.Fatalf("导出 txt：%v %s", r.header, r.body)
	}
	// 导出 csv：BOM、中文文件名按 UTF-8 编码
	r = c.do(http.MethodPost, "/api/v1/fs/public-link/export", map[string]any{"path": "/s/资料", "format": "csv", "signed": true, "expires_seconds": 3600}, nil)
	want(t, r, 200, "")
	if !strings.HasPrefix(string(r.body), "\uFEFFpath,name,size,url,expires\n") || r.header.Get(HeaderExportCount) != "2" ||
		!strings.HasPrefix(r.header.Get("Content-Type"), "text/csv") ||
		!strings.Contains(r.header.Get("Content-Disposition"), "filename*=utf-8''%E8%B5%84%E6%96%99-links.csv") {
		t.Fatalf("导出 csv：%v %q", r.header, r.body)
	}
	// 截断、不递归
	r = c.do(http.MethodPost, "/api/v1/fs/public-link/export", map[string]any{"path": "/s", "limit": 1}, nil)
	if r.status != 200 || r.header.Get(HeaderExportTruncated) != "true" || r.header.Get(HeaderExportCount) != "1" {
		t.Fatalf("截断：%d %v", r.status, r.header)
	}
	r = c.do(http.MethodPost, "/api/v1/fs/public-link/export", map[string]any{"path": "/s", "recursive": false}, nil)
	if r.status != 200 || r.header.Get(HeaderExportCount) != "1" {
		t.Fatalf("不递归：%d %v", r.status, r.header)
	}
	// 参数错误在开始写之前以 JSON 报错
	want(t, c.do(http.MethodPost, "/api/v1/fs/public-link/export", map[string]any{"path": "/s", "domain": "evil.test"}, nil), 400, "bad_request")
	want(t, c.do(http.MethodPost, "/api/v1/fs/public-link/export", map[string]any{"path": "/s", "format": "xls"}, nil), 400, "bad_request")
	want(t, c.do(http.MethodPost, "/api/v1/fs/public-link/export", map[string]any{"path": "/s", "limit": -1}, nil), 400, "bad_request")
	// read 不能导出
	want(t, bc.do(http.MethodPost, "/api/v1/fs/public-link/export", map[string]any{"path": "/s"}, nil), 403, "")
	// 不支持的驱动
	f.env.Add(t, "m", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Put(t, "/m/a.txt", "a")
	want(t, c.do(http.MethodPost, "/api/v1/fs/public-link/info", map[string]any{"path": "/m/a.txt"}, nil), 501, "not_supported")
}

func TestSharesListAll(t *testing.T) {
	old := shareListTimeout
	shareListTimeout = 300 * time.Millisecond
	t.Cleanup(func() { shareListTimeout = old })
	f := newFixture(t)
	f.env.Add(t, "ok", "memlink", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Add(t, "only", "memshareonly", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Add(t, "bad", "memlink", map[string]any{"bucket": enginetest.UniqueBucket(), "share": "fail"})
	f.env.Add(t, "open", "memlink", map[string]any{"bucket": enginetest.UniqueBucket(), "share": "unsupported"})
	f.env.Add(t, "slow", "memlink", map[string]any{"bucket": enginetest.UniqueBucket(), "share": "slow"})
	f.env.Add(t, "plain", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Add(t, "nolink", "memlinkslow", map[string]any{"bucket": enginetest.UniqueBucket()})
	c := f.localClient()

	r := c.do(http.MethodGet, "/api/v1/shares", nil, nil)
	var out struct {
		Items []struct {
			ID      string `json:"id"`
			Storage string `json:"storage"`
		} `json:"items"`
		Errors []struct {
			Storage string `json:"storage"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	r.json(t, &out)
	if r.status != 200 || len(out.Items) != 2 || len(out.Errors) != 2 {
		t.Fatalf("列出全部分享：%d %s", r.status, r.body)
	}
	got := map[string]string{}
	for _, e := range out.Errors {
		got[e.Storage] = e.Code
	}
	if got["bad"] != "unavailable" || got["slow"] != "unavailable" {
		t.Fatalf("errors：%s", r.body)
	}
	// 指定存储时失败即报错
	want(t, c.do(http.MethodGet, "/api/v1/shares?storage=bad", nil, nil), 503, "unavailable")
	r = c.do(http.MethodGet, "/api/v1/shares?storage=ok", nil, nil)
	if r.status != 200 || !strings.Contains(string(r.body), `"storage":"ok"`) {
		t.Fatalf("单个存储：%d %s", r.status, r.body)
	}
	// 没有存储时 errors 是空数组
	f2 := newFixture(t)
	r = f2.localClient().do(http.MethodGet, "/api/v1/shares", nil, nil)
	if r.status != 200 || !strings.Contains(string(r.body), `"items":[]`) || !strings.Contains(string(r.body), `"errors":[]`) {
		t.Fatalf("空：%s", r.body)
	}
}
