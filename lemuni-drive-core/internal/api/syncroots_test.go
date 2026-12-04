package api

import (
	"net/http"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/placeholder"
)

// 同步根接口：列表与参数校验在任何平台都可用；新建在 Windows 之外返回 not_supported（真正的注册在 Windows 客户端 CI 里实测）。
func TestSyncRootsAPI(t *testing.T) {
	f := newFixture(t)
	c := f.localClient()
	var list struct {
		Items     []placeholder.RootView `json:"items"`
		Supported bool                   `json:"supported"`
		Reason    string                 `json:"reason"`
	}
	r := c.get("/api/v1/fp/syncroots")
	want(t, r, 200, "")
	r.json(t, &list)
	if len(list.Items) != 0 || list.Supported != (placeholder.Supported() == nil) {
		t.Fatalf("初始列表不对：%+v", list)
	}
	want(t, c.post("/api/v1/fp/syncroots/pin", map[string]any{"path": ""}), 400, "bad_request")
	want(t, c.post("/api/v1/fp/syncroots/free", map[string]any{}), 400, "bad_request")
	if placeholder.Supported() != nil {
		want(t, c.post("/api/v1/fp/syncroots", map[string]any{"name": "x", "source": "/s1"}), 501, "not_supported")
		want(t, c.post("/api/v1/fp/syncroots/pin", map[string]any{"path": "/tmp/x", "pinned": true}), 404, "not_found")
	}
	want(t, c.do(http.MethodDelete, "/api/v1/fp/syncroots/r000000000000", nil, nil), 404, "not_found")

	// 只限本机控制通道
	u, _ := f.bindUser("admin2", true)
	admin := f.sessionFor(u)
	want(t, admin.get("/api/v1/fp/syncroots"), 403, "forbidden")
}
