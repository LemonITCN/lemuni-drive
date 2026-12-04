package aliyundrive

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const longRT = "0123456789abcdef0123456789abcdef"

func TestInfoWebViewModes(t *testing.T) {
	info := driver{}.Info()
	if !info.Auth.IsWebViewMode(modeWebLogin) || info.Auth.IsWebViewMode(modeWeb) || info.Auth.IsWebViewMode(modeToken) || info.Auth.IsWebViewMode(modeOpen) {
		t.Fatalf("WebViewModes = %v", info.Auth.WebViewModes)
	}
	if len(info.Auth.Modes) != 4 {
		t.Fatalf("Modes = %v", info.Auth.Modes)
	}
	if loginMode(vfs.Config{"login_mode": modeWebLogin}) != modeWeb || loginMode(vfs.Config{"login_mode": modeToken}) != modeWeb {
		t.Fatal("web_login / paste_token 应走网页模式")
	}
}

func startTest(t *testing.T, f *fakeDrive, mode string) vfs.AuthSession {
	t.Helper()
	sess, err := driver{}.StartAuth(context.Background(), vfs.Config{"login_mode": mode}, vfs.Deps{HTTPClient: f.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func TestWebViewLogin(t *testing.T) {
	f := newFake(t, true)
	f.refreshToken = longRT
	ctx := context.Background()
	sess := startTest(t, f, modeWebLogin)
	st := sess.Current()
	if st.Kind != "webview" || st.WebView == nil || st.WebView.URL != "https://www.alipan.com/sign/in" ||
		!strings.Contains(st.WebView.SuccessJS, "refresh_token") || len(st.WebView.SuccessCookies) != 0 || len(st.WebView.CookieDomains) != 0 {
		t.Fatalf("第一步 %+v", st)
	}
	if st, err := sess.Poll(ctx, map[string]string{}); err != nil || st.Kind != "webview" {
		t.Fatalf("空轮询 %+v %v", st, err)
	}
	result := `{"refresh_token":"` + longRT + `","user_id":"","nick_name":"小明"}`
	st, err := sess.Poll(ctx, map[string]string{vfs.InputWebViewResult: result, vfs.InputWebViewCookies: "[]", vfs.InputWebViewURL: "https://www.alipan.com/drive/home"})
	if err != nil || st.Kind != "done" {
		t.Fatalf("提交 %+v %v", st, err)
	}
	res := sess.Result()
	// 换令牌后保存的是新 refresh_token；user_id 取接口返回，昵称取页面里的
	if res["refresh_token"] != f.refreshToken || res["refresh_token"] == longRT || res["user_id"] != fakeUser || res["nickname"] != "小明" || res["login_mode"] != modeWebLogin {
		t.Fatalf("结果 %+v", res)
	}
	s, _ := openTest(t, f, vfs.Config(res))
	if err := s.Test(ctx); err != nil {
		t.Fatalf("用登录页令牌测试：%v", err)
	}
}

func TestWebViewLoginRejects(t *testing.T) {
	f := newFake(t, true)
	f.refreshToken = longRT
	ctx := context.Background()
	for name, in := range map[string]map[string]string{
		"空结果":    {vfs.InputWebViewResult: "", vfs.InputWebViewCookies: "[]"},
		"令牌非法":   {vfs.InputWebViewResult: `{"refresh_token":"abc def"}`},
		"令牌无效":   {vfs.InputWebViewResult: `{"refresh_token":"ffffffffffffffffffffffffffffffff"}`},
		"不是JSON": {vfs.InputWebViewResult: `{oops`},
	} {
		sess := startTest(t, f, modeWebLogin)
		st, err := sess.Poll(ctx, in)
		if err != nil || st.Kind != "failed" || st.Message == "" || sess.Result() != nil {
			t.Fatalf("%s：%+v %v", name, st, err)
		}
	}
	// 只给令牌字符串也接受
	sess := startTest(t, f, modeWebLogin)
	if st, err := sess.Poll(ctx, map[string]string{vfs.InputWebViewResult: longRT}); err != nil || st.Kind != "done" {
		t.Fatalf("纯令牌：%+v %v", st, err)
	}
}

func TestPasteTokenLogin(t *testing.T) {
	f := newFake(t, true)
	f.refreshToken = longRT
	ctx := context.Background()
	sess := startTest(t, f, modeToken)
	st := sess.Current()
	if st.Kind != "input" || len(st.Fields) != 1 || st.Fields[0].Key != "refresh_token" || !st.Fields[0].Secret {
		t.Fatalf("第一步 %+v", st)
	}
	st, err := sess.Poll(ctx, map[string]string{"refresh_token": "short"})
	if err != nil || st.Kind != "input" || !strings.Contains(st.Message, "格式") {
		t.Fatalf("格式不对 %+v %v", st, err)
	}
	st, err = sess.Poll(ctx, map[string]string{"refresh_token": "ffffffffffffffffffffffffffffffff"})
	if err != nil || st.Kind != "input" || st.Message == "" {
		t.Fatalf("无效令牌 %+v %v", st, err)
	}
	st, err = sess.Poll(ctx, map[string]string{"refresh_token": ` "` + longRT + `" `})
	if err != nil || st.Kind != "done" {
		t.Fatalf("有效令牌 %+v %v", st, err)
	}
	res := sess.Result()
	if res["refresh_token"] != f.refreshToken || res["login_mode"] != modeToken || res["user_id"] != fakeUser {
		t.Fatalf("结果 %+v", res)
	}
	s, _ := openTest(t, f, vfs.Config(res))
	if err := s.Test(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestExchangeNetworkError(t *testing.T) {
	f := newFake(t, true)
	f.srv.Close()
	// 缩短退避等待：上下文到期后直接返回网络错误
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := exchangeWebToken(ctx, currentEndpoints(), f.srv.Client(), longRT)
	if !errors.Is(err, vfs.ErrUnavailable) {
		t.Fatalf("网络错误应可重试：%v", err)
	}
}

func TestParseWebLoginResult(t *testing.T) {
	rt, uid, nick := parseWebLoginResult(`{"refresh_token":"` + longRT + `","user_id":"u1","nick_name":"n"}`)
	if rt != longRT || uid != "u1" || nick != "n" {
		t.Fatal(rt, uid, nick)
	}
	if rt, _, _ := parseWebLoginResult(`"` + longRT + `"`); rt != longRT {
		t.Fatal(rt)
	}
	if rt, _, _ := parseWebLoginResult(`{"access_token":"x"}`); rt != "" {
		t.Fatal(rt)
	}
}
