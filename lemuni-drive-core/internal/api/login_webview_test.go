package api

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 内嵌登录页（webview）：驱动列表带 webview_modes；没有声明客户端能力时拒绝开始；
// 声明后原样下发 webview 步骤，poll 的 inputs 可以直接放 JSON 数组。
func TestLoginWebViewPassThrough(t *testing.T) {
	f := newFixture(t)
	c := f.localClient()

	var drivers struct {
		Items []vfs.DriverInfo `json:"items"`
	}
	r := c.get("/api/v1/drivers")
	want(t, r, 200, "")
	r.json(t, &drivers)
	found := false
	for _, d := range drivers.Items {
		if d.ID == "memwebview" {
			found = true
			if d.Auth == nil || !reflect.DeepEqual(d.Auth.WebViewModes, []string{"web_login"}) {
				t.Fatalf("驱动列表缺少 webview_modes：%+v", d.Auth)
			}
		}
	}
	if !found {
		t.Fatal("驱动列表里没有 memwebview")
	}

	cfg := map[string]any{"bucket": enginetest.UniqueBucket(), "login_mode": "web_login"}
	start := map[string]any{"driver": "memwebview", "config": cfg}
	// Web 界面 / 命令行（没有声明 webview 能力）不能开始
	want(t, c.post("/api/v1/storages/login/start", start), 501, "not_supported")
	// 扫码方式不受影响
	want(t, c.post("/api/v1/storages/login/start", map[string]any{"driver": "memwebview", "config": map[string]any{"bucket": "b"}}), 200, "")

	r = c.do(http.MethodPost, "/api/v1/storages/login/start", start, map[string]string{"X-Lemuni-Client-Caps": "foo, WebView"})
	want(t, r, 200, "")
	var ls struct {
		Session string       `json:"session"`
		Step    vfs.AuthStep `json:"step"`
	}
	r.json(t, &ls)
	if ls.Step.Kind != "webview" || ls.Step.WebView == nil || !reflect.DeepEqual(*ls.Step.WebView, enginetest.WebViewTestSpec) {
		t.Fatalf("webview 步骤没有原样下发：%s", r.body)
	}
	// 查询参数也可以声明能力
	want(t, c.post("/api/v1/storages/login/start?client_caps=webview", start), 200, "")

	// 没有提交时停在 webview
	r = c.post("/api/v1/storages/login/poll", map[string]any{"session": ls.Session})
	want(t, r, 200, "")
	r.json(t, &ls)
	if ls.Step.Kind != "webview" {
		t.Fatalf("空轮询：%s", r.body)
	}
	// inputs 里直接放 JSON 数组
	body := map[string]any{"session": ls.Session, "inputs": map[string]any{
		vfs.InputWebViewCookies: []map[string]any{
			{"name": "SID", "value": "sid-1", "domain": ".login.example.test", "httpOnly": true, "expires": 1.9e12},
			{"name": "SID", "value": "evil", "domain": "evil.example"},
		},
		vfs.InputWebViewResult: "js-ok",
		vfs.InputWebViewURL:    "https://login.example.test/after",
	}}
	r = c.post("/api/v1/storages/login/poll", body)
	want(t, r, 200, "")
	r.json(t, &ls)
	if ls.Step.Kind != "done" {
		t.Fatalf("提交后：%s", r.body)
	}
	name := "wv"
	r = c.post("/api/v1/storages", map[string]any{"name": name, "driver": "memwebview", "config": cfg, "auth_session": ls.Session})
	want(t, r, 201, "")
	rec, err := f.env.Store.StorageByName(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Secrets["token"] != "sid-1|js-ok" {
		t.Fatal("授权结果没有按提交的 Cookie / 脚本结果写进配置")
	}
}

func TestAuthInputsDecode(t *testing.T) {
	var in struct {
		Inputs authInputs `json:"inputs"`
	}
	if err := json.Unmarshal([]byte(`{"inputs":{"a":"x","b":[{"n":1}],"c":null,"d":3,"e":{"k":"v"}}}`), &in); err != nil {
		t.Fatal(err)
	}
	wantMap := authInputs{"a": "x", "b": `[{"n":1}]`, "d": "3", "e": `{"k":"v"}`}
	if !reflect.DeepEqual(in.Inputs, wantMap) {
		t.Fatalf("%#v", in.Inputs)
	}
}
