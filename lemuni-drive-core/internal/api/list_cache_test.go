package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
)

// 「先显缓存后刷新」：cache=only 只读守护进程里的目录缓存；正常列表带 ETag，If-None-Match 相同返回 304；
// 经引擎的写操作会丢弃受影响目录的缓存；权限过滤与正常列表相同。
func TestListCacheAndETag(t *testing.T) {
	f := newFixture(t)
	f.env.Add(t, "lc", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Put(t, "/lc/pub/a.txt", "a")
	f.env.Put(t, "/lc/secret/b.txt", "b")
	c := f.localClient()

	var lr listResp
	r := c.get("/api/v1/fs/list?path=/lc&cache=only")
	want(t, r, 200, "")
	r.json(t, &lr)
	if lr.Cached == nil || *lr.Cached || len(lr.Items) != 0 {
		t.Fatalf("没列过的目录不应命中缓存：%s", r.body)
	}

	r = c.get("/api/v1/fs/list?path=/lc")
	want(t, r, 200, "")
	r.json(t, &lr)
	etag := r.header.Get("ETag")
	if etag == "" || etag != lr.ETag || len(lr.Items) != 2 || lr.ListedAt.IsZero() || time.Since(lr.ListedAt) > time.Minute {
		t.Fatalf("列表缺少 etag / listed_at：%s %q", r.body, etag)
	}
	listedAt := lr.ListedAt

	r = c.get("/api/v1/fs/list?path=/lc&cache=only")
	want(t, r, 200, "")
	var cr listResp
	r.json(t, &cr)
	if cr.Cached == nil || !*cr.Cached || len(cr.Items) != 2 || cr.ETag != etag || !cr.ListedAt.Equal(listedAt) {
		t.Fatalf("应命中缓存且 etag、listed_at 与上次一致：%s", r.body)
	}

	// 内容没变：304
	r = c.do(http.MethodGet, "/api/v1/fs/list?path=/lc", nil, map[string]string{"If-None-Match": etag})
	if r.status != http.StatusNotModified || len(r.body) != 0 {
		t.Fatalf("内容未变应返回 304：%d %s", r.status, r.body)
	}

	// 写入后缓存失效，新列表 etag 不同
	f.env.Put(t, "/lc/c.txt", "c")
	r = c.get("/api/v1/fs/list?path=/lc&cache=only")
	r.json(t, &cr)
	if cr.Cached == nil || *cr.Cached {
		t.Fatalf("写入后应丢弃缓存：%s", r.body)
	}
	r = c.do(http.MethodGet, "/api/v1/fs/list?path=/lc", nil, map[string]string{"If-None-Match": etag})
	want(t, r, 200, "")
	if r.header.Get("ETag") == etag {
		t.Fatal("内容变了 etag 应不同")
	}

	// 权限：普通账号读缓存也只看到授权的部分
	_, _ = f.bindUser("admin", true)
	bob, _ := f.bindUser("bob", false)
	f.env.Grant(t, bob.ID, "lc", "/pub", "read")
	b := f.sessionFor(bob)
	r = b.get("/api/v1/fs/list?path=/lc&cache=only")
	want(t, r, 200, "")
	r.json(t, &cr)
	if cr.Cached == nil || !*cr.Cached || len(cr.Items) != 1 || cr.Items[0].Name != "pub" {
		t.Fatalf("普通账号读缓存看到了不该看到的条目：%s", r.body)
	}
	want(t, b.get("/api/v1/fs/list?path=/lc/secret&cache=only"), 404, "not_found")
}
