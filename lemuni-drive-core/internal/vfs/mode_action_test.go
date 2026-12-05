package vfs

import "testing"

// 没有 mode_actions 时按登录方式名推断（界面对老内核用同样的规则）。
func TestModeAction(t *testing.T) {
	cases := map[string]string{
		"web_qrcode": ModeActionQRCode, "open_qrcode": ModeActionQRCode, "paste_cookie": ModeActionPasteCookie,
		"paste_token": ModeActionPasteToken, "device_code": ModeActionDevice, "openapi_device": ModeActionDevice,
		"web_login": ModeActionWebView, "auth_code": ModeActionAuthorize, "oauth_web": ModeActionAuthorize,
	}
	for m, want := range cases {
		if got := InferModeAction(m); got != want {
			t.Errorf("%s 推断为 %s，期望 %s", m, got, want)
		}
	}
	a := &AuthInfo{Modes: []string{"oauth_web", "x"}, WebViewModes: []string{"oauth_web"}, ModeActions: map[string]string{"x": ModeActionPasteToken}}
	if a.ModeAction("oauth_web") != ModeActionWebView || a.ModeAction("x") != ModeActionPasteToken {
		t.Fatalf("声明优先、内嵌登录页方式推断为 webview：%s %s", a.ModeAction("oauth_web"), a.ModeAction("x"))
	}
	var nilInfo *AuthInfo
	if nilInfo.ModeAction("x") != ModeActionNone {
		t.Fatal("没有交互登录时是 none")
	}
}
