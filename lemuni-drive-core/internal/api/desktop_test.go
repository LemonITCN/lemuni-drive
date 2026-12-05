package api

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/fileprovider"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

func TestClientHello(t *testing.T) {
	f := newFixture(t)
	c := f.localClient()
	exe, _ := os.Executable()

	var h helloResp
	r := c.post("/api/v1/client/hello", map[string]any{"name": "LemuniDrive", "platform": "macos", "version": version.Version, "protocol": ClientProtocol, "core_path": exe})
	want(t, r, 200, "")
	r.json(t, &h)
	if !h.Compatible || !h.SameVersion || !h.BundledCore || h.Action != "none" || h.Protocol != ClientProtocol || h.PID == 0 || h.DataDir != f.dir.Root {
		t.Fatalf("同版本握手不对：%+v", h)
	}
	if !strings.Contains(strings.Join(h.Features, ","), "fileprovider") {
		t.Fatalf("应声明 fileprovider：%v", h.Features)
	}
	// 本安装包的内核但版本不同：建议重启守护进程，仍兼容
	c.post("/api/v1/client/hello", map[string]any{"version": "9.9.9", "protocol": ClientProtocol, "core_path": exe}).json(t, &h)
	if !h.Compatible || h.SameVersion || h.Action != "restart_daemon" {
		t.Fatalf("版本不同的握手不对：%+v", h)
	}
	// 另外安装的守护进程，协议兼容：不打扰
	c.post("/api/v1/client/hello", map[string]any{"version": "9.9.9", "protocol": ClientProtocol, "core_path": "/nonexistent/lemuni-drive-core"}).json(t, &h)
	if !h.Compatible || h.BundledCore || h.Action != "none" {
		t.Fatalf("另装守护进程的握手不对：%+v", h)
	}
	// 界面协议比守护进程新
	c.post("/api/v1/client/hello", map[string]any{"version": "9.9.9", "protocol": ClientProtocol + 1}).json(t, &h)
	if h.Compatible || h.Action != "upgrade_daemon" {
		t.Fatalf("协议更新的界面握手不对：%+v", h)
	}
	want(t, c.post("/api/v1/client/hello", map[string]any{"version": "1"}), 400, "bad_request")

	// 只限本机控制通道
	u, _ := f.bindUser("admin1", true)
	admin := f.sessionFor(u)
	want(t, admin.post("/api/v1/client/hello", map[string]any{"protocol": 1}), 403, "forbidden")
	want(t, admin.get("/api/v1/fp/roots"), 403, "forbidden")
}

func TestFileProviderAPI(t *testing.T) {
	f := newFixture(t)
	f.env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Put(t, "/s1/docs/a.txt", "hello")
	c := f.localClient()
	root := url.QueryEscape("/s1/docs")

	var rv fileprovider.Root
	r := c.post("/api/v1/fp/roots", map[string]any{"path": "/s1/docs"})
	want(t, r, 200, "")
	r.json(t, &rv)
	if rv.DomainID != fileprovider.DomainID("/s1/docs") {
		t.Fatalf("根不对：%+v", rv)
	}
	want(t, c.post("/api/v1/fp/roots", map[string]any{"path": "/s1/docs/a.txt"}), 400, "invalid_path")
	want(t, c.post("/api/v1/fp/roots", map[string]any{"path": "/nope"}), 404, "not_found")

	var l fileprovider.ListResult
	r = c.get("/api/v1/fp/list?root=" + root)
	want(t, r, 200, "")
	r.json(t, &l)
	if len(l.Items) != 1 || l.Items[0].Name != "a.txt" || l.Anchor == "" || l.Items[0].ParentID != fileprovider.RootID {
		t.Fatalf("列表不对：%s", r.body)
	}
	a := l.Items[0]

	var it fileprovider.Item
	c.get("/api/v1/fp/item?root="+root+"&id="+a.ID).json(t, &it)
	if it.ID != a.ID || it.ContentVersion != a.ContentVersion {
		t.Fatalf("按标识查询不对：%+v", it)
	}
	want(t, c.get("/api/v1/fp/item?root="+root), 400, "bad_request")
	want(t, c.get("/api/v1/fp/item?root="+root+"&id=pnope"), 404, "not_found")

	var ch fileprovider.ChangesResult
	c.get("/api/v1/fp/changes?root="+root).json(t, &ch)
	base := ch.Anchor
	if base == "" || len(ch.Changes) != 0 {
		t.Fatalf("当前锚点不对：%+v", ch)
	}

	// 条件写入：正确版本成功，旧版本冲突
	r = c.do(http.MethodPut, "/api/v1/fp/content?root="+root+"&path="+url.QueryEscape("/s1/docs/a.txt")+"&if_version="+a.ContentVersion, "hello world", nil)
	want(t, r, 200, "")
	r.json(t, &it)
	if it.Size != 11 || it.ID != a.ID {
		t.Fatalf("写入结果不对：%s", r.body)
	}
	r = c.do(http.MethodPut, "/api/v1/fp/content?root="+root+"&path="+url.QueryEscape("/s1/docs/a.txt")+"&if_version="+a.ContentVersion, "stale", nil)
	want(t, r, 409, "conflict")
	if !strings.Contains(string(r.body), it.ContentVersion) {
		t.Fatalf("冲突应带当前条目：%s", r.body)
	}
	r = c.do(http.MethodPut, "/api/v1/fp/content?root="+root+"&path="+url.QueryEscape("/s1/docs/new.txt")+"&if_absent=1", "n", nil)
	want(t, r, 200, "")

	c.get("/api/v1/fp/changes?root="+root+"&anchor="+url.QueryEscape(base)).json(t, &ch)
	var got []string
	for _, x := range ch.Changes {
		got = append(got, x.Type+":"+x.Item.Name)
	}
	if strings.Join(got, ",") != "update:a.txt,update:new.txt" {
		t.Fatalf("变更不对：%v", got)
	}
	want(t, c.get("/api/v1/fp/changes?root="+root+"&anchor=v1.0000.1"), 410, CodeSyncAnchorExpired)
	want(t, c.get("/api/v1/fp/changes?root="+root+"&anchor=bad"), 400, "bad_request")
	want(t, c.get("/api/v1/fp/changes"), 400, "bad_request")

	var roots page[fileprovider.Root]
	c.get("/api/v1/fp/roots").json(t, &roots)
	if len(roots.Items) != 1 || roots.Items[0].Path != "/s1/docs" {
		t.Fatalf("根列表不对：%+v", roots)
	}
	want(t, c.do(http.MethodDelete, "/api/v1/fp/roots?root="+root, nil, nil), 204, "")
	c.get("/api/v1/fp/roots").json(t, &roots)
	if len(roots.Items) != 0 {
		t.Fatalf("删除后仍有根：%+v", roots)
	}

}

// 客户端整包升级接口：只在本机控制通道上；守护进程没有接入整包升级时 GET 给出原因、其余返回 not_supported。
func TestClientUpdateRoutes(t *testing.T) {
	f := newFixture(t)
	c := f.localClient()
	var info ClientUpdateInfo
	r := c.get("/api/v1/client/update?kind=app_bundle")
	want(t, r, 200, "")
	r.json(t, &info)
	if info.Current != version.Version || info.CanInstall || info.Reason == "" || info.Download.State != "idle" {
		t.Fatalf("没有接入时：%+v", info)
	}
	want(t, c.post("/api/v1/client/update", map[string]any{}), 501, "not_supported")
	want(t, c.post("/api/v1/client/update/download", map[string]any{}), 501, "not_supported")
	want(t, c.post("/api/v1/client/update/apply", map[string]any{"pid": 1}), 501, "not_supported")
	u, _ := f.bindUser("admin1", true)
	want(t, f.sessionFor(u).get("/api/v1/client/update"), 403, "forbidden")
}
