package remote_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 远程服务器上的存储用内嵌登录页登录：本机客户端经管理代理发起，能力声明（X-Lemuni-Client-Caps）原样转发，
// 服务器下发的 webview 步骤原样回到本机客户端，客户端提交的 inputs 原样转发给服务器。
func TestProxyWebViewLogin(t *testing.T) {
	s := newServer(t)
	c := newClient(t)
	rem := c.add(t, s)

	call := func(rest, body string, hdr map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/remotes/1/proxy"+rest, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		c.mgr.Proxy(w, req, rem.ID, rest)
		return w
	}
	bucket := enginetest.UniqueBucket()
	start := `{"driver":"memwebview","config":{"bucket":"` + bucket + `","login_mode":"web_login"}}`

	// 不声明能力：服务器拒绝（Web 界面管理服务器时就是这样）
	if w := call("/storages/login/start", start, nil); w.Code != 501 || !strings.Contains(w.Body.String(), "not_supported") {
		t.Fatalf("未声明能力 = %d %s", w.Code, w.Body.String())
	}
	w := call("/storages/login/start", start, map[string]string{vfs.ClientCapsHeader: vfs.ClientCapWebView})
	if w.Code != 200 {
		t.Fatalf("开始登录 = %d %s", w.Code, w.Body.String())
	}
	var ls struct {
		Session string       `json:"session"`
		Step    vfs.AuthStep `json:"step"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ls); err != nil {
		t.Fatal(err)
	}
	sess, step := ls.Session, ls.Step
	if step.Kind != "webview" || step.WebView == nil || !reflect.DeepEqual(*step.WebView, enginetest.WebViewTestSpec) {
		t.Fatalf("webview 步骤没有原样转发：%s", w.Body.String())
	}

	poll := `{"session":"` + sess + `","inputs":{"webview_cookies":[{"name":"SID","value":"remote-sid","domain":"login.example.test","httpOnly":true}],"webview_result":"r","webview_url":"https://login.example.test/"}}`
	w = call("/storages/login/poll", poll, map[string]string{vfs.ClientCapsHeader: vfs.ClientCapWebView})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"kind":"done"`) {
		t.Fatalf("提交 = %d %s", w.Code, w.Body.String())
	}
	w = call("/storages", `{"name":"wv","driver":"memwebview","config":{"bucket":"`+bucket+`","login_mode":"web_login"},"auth_session":"`+sess+`"}`, nil)
	if w.Code != 201 {
		t.Fatalf("在服务器上添加存储 = %d %s", w.Code, w.Body.String())
	}
	rec, err := s.env.Store.StorageByName(t.Context(), "wv")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Secrets["token"] != "remote-sid|r" {
		t.Fatal("服务器没有收到原样转发的 inputs")
	}
}
