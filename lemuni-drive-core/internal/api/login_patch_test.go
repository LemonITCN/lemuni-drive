package api

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// POST /storages/{id}/login/start 接受可选 {"config": {...}}：编辑存储时换了登录方式不必先保存。
func TestLoginStartWithConfigPatch(t *testing.T) {
	f := newFixture(t)
	c := f.localClient()
	r := c.post("/api/v1/storages", map[string]any{"name": "lp", "driver": "memwebview",
		"config": map[string]any{"bucket": enginetest.UniqueBucket()}})
	want(t, r, 201, "")
	var info struct {
		ID int64 `json:"id"`
	}
	r.json(t, &info)
	path := fmt.Sprintf("/api/v1/storages/%d/login/start", info.ID)

	var ls struct {
		Session string       `json:"session"`
		Step    vfs.AuthStep `json:"step"`
	}
	// 没有请求体：沿用已保存的登录方式（扫码）
	r = c.post(path, nil)
	want(t, r, 200, "")
	r.json(t, &ls)
	if ls.Step.Kind != "qrcode" {
		t.Fatalf("无补丁应按已保存方式扫码：%s", r.body)
	}
	// 补丁换成内嵌登录页：没有声明能力时按补丁后的方式拒绝，说明补丁生效
	patch := map[string]any{"config": map[string]any{"login_mode": "web_login"}}
	want(t, c.post(path, patch), 501, "not_supported")
	r = c.do(http.MethodPost, path, patch, map[string]string{"X-Lemuni-Client-Caps": "webview"})
	want(t, r, 200, "")
	r.json(t, &ls)
	if ls.Step.Kind != "webview" {
		t.Fatalf("补丁换方式后应下发 webview：%s", r.body)
	}
	// 未保存的改动在登录完成前不写回
	rec, _ := f.env.Store.StorageByID(t.Context(), info.ID)
	if rec.Config["login_mode"] != nil && rec.Config["login_mode"] != "qrcode" {
		t.Fatalf("登录完成前不应写回：%v", rec.Config)
	}
	// 未知字段：400
	r = c.post(path, map[string]any{"config": map[string]any{"nope": 1}})
	if r.status < 400 || r.status >= 500 {
		t.Fatalf("未知字段应报 4xx：%d %s", r.status, r.body)
	}
}
