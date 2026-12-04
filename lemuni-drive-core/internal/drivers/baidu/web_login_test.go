package baidu

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func cookieJSON(t *testing.T, cs []map[string]any) string {
	t.Helper()
	b, err := json.Marshal(cs)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInfoWebViewModes(t *testing.T) {
	info := driver{}.Info()
	if !info.Auth.IsWebViewMode(modeWebLogin) || info.Auth.IsWebViewMode(modeWeb) || info.Auth.IsWebViewMode(modeCookie) {
		t.Fatalf("WebViewModes = %v", info.Auth.WebViewModes)
	}
	modes := map[string]bool{}
	for _, m := range info.Auth.Modes {
		modes[m] = true
	}
	for _, m := range []string{modeWeb, modeWebLogin, modeCookie, modeOpenAPI} {
		if !modes[m] {
			t.Fatalf("缺少登录方式 %s", m)
		}
	}
}

func TestWebViewLogin(t *testing.T) {
	newMockServer(t)
	ctx := context.Background()
	sess, err := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeWebLogin}, testDeps(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	st := sess.Current()
	if st.Kind != "webview" || st.WebView == nil || !strings.HasPrefix(st.WebView.URL, "https://passport.baidu.com/") {
		t.Fatalf("第一步 %+v", st)
	}
	w := st.WebView
	if len(w.SuccessCookies) != 1 || w.SuccessCookies[0].Name != "BDUSS" || w.SuccessCookies[0].Domain != "baidu.com" ||
		len(w.AfterURLs) != 1 || !strings.Contains(w.AfterURLs[0], "tpl=netdisk") || len(w.CookieDomains) != 1 || w.CookieDomains[0] != "baidu.com" {
		t.Fatalf("webview 描述 %+v", w)
	}
	// 没有提交时原样返回。
	if st, err := sess.Poll(ctx, nil); err != nil || st.Kind != "webview" {
		t.Fatalf("空轮询 %+v %v", st, err)
	}
	cookies := cookieJSON(t, []map[string]any{
		{"name": "BDUSS", "value": mockBDUSS, "domain": ".baidu.com", "path": "/", "httpOnly": true, "secure": true, "expires": 1900000000},
		{"name": "STOKEN", "value": "st-passport", "domain": "passport.baidu.com", "httpOnly": true},
		{"name": "STOKEN", "value": "st-netdisk", "domain": "pan.baidu.com", "httpOnly": true},
		{"name": "PTOKEN", "value": "pt-1", "domain": "passport.baidu.com", "httpOnly": true},
		{"name": "BAIDUID", "value": "id-1", "domain": ".baidu.com"},
		// 其他域名的 Cookie 一律丢弃（包括伪装成 baidu.com 后缀的）
		{"name": "BDUSS", "value": "evil", "domain": "evilbaidu.com"},
		{"name": "SESSION", "value": "qq-secret", "domain": ".qq.com"},
	})
	st, err = sess.Poll(ctx, map[string]string{vfs.InputWebViewCookies: cookies, vfs.InputWebViewURL: "https://pan.baidu.com/disk/home"})
	if err != nil || st.Kind != "done" {
		t.Fatalf("提交 %+v %v", st, err)
	}
	res := sess.Result()
	if res["cookie"] != "BDUSS="+mockBDUSS+"; STOKEN=st-netdisk; PTOKEN=pt-1" || res["login_mode"] != modeWebLogin || res["username"] != "tester" {
		t.Fatalf("结果 %+v", res)
	}
	cfg := vfs.Config{}
	for k, v := range res {
		cfg[k] = v
	}
	s := openStorage(t, cfg, nil)
	if err := s.(vfs.Tester).Test(ctx); err != nil {
		t.Fatalf("用登录页 Cookie 测试：%v", err)
	}
	if _, ok := s.(vfs.Sharer); !ok {
		t.Fatal("web_login 应该是网页模式（支持分享）")
	}
}

func TestWebViewLoginRejects(t *testing.T) {
	newMockServer(t)
	ctx := context.Background()
	start := func() vfs.AuthSession {
		sess, err := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeWebLogin}, testDeps(t, nil))
		if err != nil {
			t.Fatal(err)
		}
		return sess
	}
	cases := map[string]string{
		"没有 BDUSS":   cookieJSON(t, []map[string]any{{"name": "STOKEN", "value": "x", "domain": "pan.baidu.com"}}),
		"只有别的域名":     cookieJSON(t, []map[string]any{{"name": "BDUSS", "value": mockBDUSS, "domain": "baidu.com.evil.example"}}),
		"BDUSS 无效":   cookieJSON(t, []map[string]any{{"name": "BDUSS", "value": "wrong", "domain": ".baidu.com"}}),
		"Cookie 值非法": cookieJSON(t, []map[string]any{{"name": "BDUSS", "value": mockBDUSS + "; evil=1", "domain": ".baidu.com"}}),
		"格式不对":       `{"name":"BDUSS"}`,
	}
	for name, c := range cases {
		sess := start()
		st, err := sess.Poll(ctx, map[string]string{vfs.InputWebViewCookies: c})
		if err != nil || st.Kind != "failed" || st.Message == "" {
			t.Fatalf("%s：%+v %v", name, st, err)
		}
		if sess.Result() != nil {
			t.Fatalf("%s：失败时不应有结果", name)
		}
	}
}

func TestPasteCookieLogin(t *testing.T) {
	newMockServer(t)
	ctx := context.Background()
	sess, err := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeCookie}, testDeps(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	st := sess.Current()
	if st.Kind != "input" || len(st.Fields) != 1 || st.Fields[0].Key != "cookie" || !st.Fields[0].Secret || !st.Fields[0].Required {
		t.Fatalf("第一步 %+v", st)
	}
	// 无效的 Cookie：停在 input 步骤并给出说明，可以改了再交。
	st, err = sess.Poll(ctx, map[string]string{"cookie": "BDUSS=wrong"})
	if err != nil || st.Kind != "input" || !strings.Contains(st.Message, "重新") {
		t.Fatalf("无效 Cookie %+v %v", st, err)
	}
	st, err = sess.Poll(ctx, map[string]string{"cookie": "STOKEN=only"})
	if err != nil || st.Kind != "input" || !strings.Contains(st.Message, "BDUSS") {
		t.Fatalf("缺 BDUSS %+v %v", st, err)
	}
	st, err = sess.Poll(ctx, map[string]string{"cookie": "Cookie: BDUSS=" + mockBDUSS + ";\n STOKEN=st-netdisk"})
	if err != nil || st.Kind != "done" {
		t.Fatalf("有效 Cookie %+v %v", st, err)
	}
	res := sess.Result()
	if res["cookie"] != "BDUSS="+mockBDUSS+"; STOKEN=st-netdisk" || res["login_mode"] != modeCookie || res["username"] != "tester" {
		t.Fatalf("结果 %+v", res)
	}
	s := openStorage(t, vfs.Config(res), nil)
	if err := s.(vfs.Tester).Test(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyCookieNetworkError(t *testing.T) {
	m := newMockServer(t)
	m.srv.Close()
	ep := defaultEndpoints
	_, err := verifyCookie(context.Background(), testDeps(t, nil).HTTPClient, ep, "BDUSS="+mockBDUSS)
	if !errors.Is(err, vfs.ErrUnavailable) {
		t.Fatalf("网络错误应可重试：%v", err)
	}
}
