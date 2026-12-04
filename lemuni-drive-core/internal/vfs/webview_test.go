package vfs

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCookieDomainMatch(t *testing.T) {
	for _, c := range []struct {
		d, w string
		ok   bool
	}{
		{".baidu.com", "baidu.com", true}, {"baidu.com", "baidu.com", true}, {"pan.baidu.com", "baidu.com", true},
		{"PAN.Baidu.COM", ".baidu.com", true}, {"evilbaidu.com", "baidu.com", false}, {"baidu.com.evil.io", "baidu.com", false},
		{"", "baidu.com", false}, {"baidu.com", "", false}, {"baidu.com", "pan.baidu.com", false},
	} {
		if CookieDomainMatch(c.d, c.w) != c.ok {
			t.Errorf("CookieDomainMatch(%q, %q) != %v", c.d, c.w, c.ok)
		}
	}
}

func TestParseWebViewInputs(t *testing.T) {
	in := map[string]string{
		InputWebViewCookies: `[{"name":"A","value":"1","domain":".x.com","path":"/","expires":1900000000,"httpOnly":true,"secure":true},
			{"name":"B","value":"2","domain":"y.x.com","expires":1900000000123},
			{"name":"C","value":"3","domain":"x.com","expires":"2030-01-02T03:04:05Z","http_only":true},
			{"name":"D","value":"4","domain":"other.com","expires":null},
			{"name":"bad name","value":"5","domain":"x.com"},
			{"name":"E","value":"a;b","domain":"x.com"}]`,
		InputWebViewResult: "  ok  ",
		InputWebViewURL:    "https://x.com/home",
	}
	r, err := ParseWebViewInputs(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Cookies) != 6 || r.Result != "ok" || r.URL != "https://x.com/home" {
		t.Fatalf("%+v", r)
	}
	if r.Cookies[0].Expires != 1900000000 || !r.Cookies[0].HTTPOnly || !r.Cookies[0].Secure || r.Cookies[1].Expires != 1900000000 ||
		r.Cookies[2].Expires != time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC).Unix() || !r.Cookies[2].HTTPOnly || r.Cookies[3].Expires != 0 {
		t.Fatalf("expires / httpOnly 解析不对：%+v", r.Cookies)
	}
	got := r.CookiesFor("x.com")
	names := []string{}
	for _, c := range got {
		names = append(names, c.Name)
	}
	if !reflect.DeepEqual(names, []string{"A", "B", "C"}) {
		t.Fatalf("CookiesFor = %v（其他域名、非法名字与值必须丢弃）", names)
	}
	if v := PickCookie(got, "A", []string{"y.x.com", "x.com"}, nil); v != "1" {
		t.Fatal(v)
	}
	if v := PickCookie(got, "B", []string{"x.com"}, nil); v != "" {
		t.Fatal("没有回退条件时不应取别的域名")
	}
	if v := PickCookie(got, "B", []string{"x.com"}, func(WebCookie) bool { return true }); v != "2" {
		t.Fatal(v)
	}
	// 序列化回去 expires 为秒
	b, _ := json.Marshal(r.Cookies[1])
	if !strings.Contains(string(b), `"expires":1900000000`) {
		t.Fatal(string(b))
	}

	if _, err := ParseWebViewInputs(map[string]string{InputWebViewCookies: `{"name":"A"}`}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("不是数组：%v", err)
	}
	if _, err := ParseWebViewInputs(map[string]string{InputWebViewResult: strings.Repeat("x", maxWebViewInputBytes+1)}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("过大：%v", err)
	}
	if HasWebViewInputs(nil) || HasWebViewInputs(map[string]string{"x": "1"}) || !HasWebViewInputs(map[string]string{InputWebViewResult: ""}) {
		t.Fatal("HasWebViewInputs")
	}
}

func TestWebViewSession(t *testing.T) {
	ctx := context.Background()
	calls := 0
	verify := func(_ context.Context, r WebViewResult) (map[string]any, error) {
		calls++
		switch r.Result {
		case "ok":
			return map[string]any{"token": "t"}, nil
		case "net":
			return nil, Errorf("auth", "", ErrUnavailable, "网络不通")
		}
		return nil, Errorf("auth", "", ErrAuthExpired, "凭据无效")
	}
	spec := WebViewSpec{URL: "https://x.com/login", SuccessJS: "1"}
	s := NewWebViewSession(spec, "请登录", verify)
	st := s.Current()
	if st.Kind != "webview" || st.WebView.URL != spec.URL || st.WebView.TimeoutSec != 600 || st.Message != "请登录" || st.ExpiresAt.IsZero() {
		t.Fatalf("%+v", st)
	}
	if st, err := s.Poll(ctx, nil); err != nil || st.Kind != "webview" || calls != 0 {
		t.Fatalf("空轮询 %+v %v", st, err)
	}
	if st, err := s.Poll(ctx, map[string]string{InputWebViewResult: "net"}); err == nil || st.Kind != "webview" {
		t.Fatalf("暂时性错误应保留会话：%+v %v", st, err)
	}
	if st, err := s.Poll(ctx, map[string]string{InputWebViewResult: "ok"}); err != nil || st.Kind != "done" || s.Result()["token"] != "t" {
		t.Fatalf("成功 %+v %v", st, err)
	}
	s = NewWebViewSession(spec, "", verify)
	if st, _ := s.Poll(ctx, map[string]string{InputWebViewResult: "bad"}); st.Kind != "failed" || st.Message != "凭据无效" {
		t.Fatalf("失败 %+v", st)
	}
	if st, _ := s.Poll(ctx, map[string]string{InputWebViewResult: "ok"}); st.Kind != "failed" {
		t.Fatal("失败后不能再提交")
	}
	s = NewWebViewSession(WebViewSpec{URL: "https://x.com", TimeoutSec: 1}, "", verify)
	s.(*webViewSession).step.ExpiresAt = time.Now().Add(-time.Second)
	if st, _ := s.Poll(ctx, map[string]string{InputWebViewResult: "ok"}); st.Kind != "expired" {
		t.Fatalf("超时 %+v", st)
	}
}

func TestInputSession(t *testing.T) {
	ctx := context.Background()
	f := Field{Key: "cookie", Type: "textarea", Secret: true, Required: true}
	s := NewInputSession([]Field{f}, "粘贴", func(_ context.Context, in map[string]string) (map[string]any, error) {
		switch in["cookie"] {
		case "good":
			return map[string]any{"cookie": "good"}, nil
		case "net":
			return nil, Errorf("auth", "", ErrRateLimited, "限流")
		}
		return nil, Errorf("auth", "", ErrInvalidConfig, "格式不对")
	})
	if st := s.Current(); st.Kind != "input" || len(st.Fields) != 1 {
		t.Fatalf("%+v", st)
	}
	if st, err := s.Poll(ctx, map[string]string{"cookie": "  "}); err != nil || st.Kind != "input" || st.Message != "粘贴" {
		t.Fatalf("空提交 %+v %v", st, err)
	}
	if st, err := s.Poll(ctx, map[string]string{"cookie": "bad"}); err != nil || st.Kind != "input" || !strings.Contains(st.Message, "格式不对") {
		t.Fatalf("无效 %+v %v", st, err)
	}
	if _, err := s.Poll(ctx, map[string]string{"cookie": "net"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("暂时性错误 %v", err)
	}
	if st, err := s.Poll(ctx, map[string]string{"cookie": "good"}); err != nil || st.Kind != "done" || s.Result()["cookie"] != "good" {
		t.Fatalf("成功 %+v %v", st, err)
	}
}

func TestClientCaps(t *testing.T) {
	caps := ParseClientCaps(" WebView, foo bar,webview,,bad$cap ")
	if !reflect.DeepEqual(caps, []string{"webview", "foo", "bar"}) {
		t.Fatal(caps)
	}
	ctx := WithClientCaps(context.Background(), caps)
	if !HasClientCap(ctx, ClientCapWebView) || HasClientCap(context.Background(), ClientCapWebView) || HasClientCap(ctx, "x") {
		t.Fatal("HasClientCap")
	}
}

func TestAuthInfoAndShowIf(t *testing.T) {
	a := &AuthInfo{Modes: []string{"a", "b"}, WebViewModes: []string{"b"}}
	if a.IsWebViewMode("a") || !a.IsWebViewMode("b") || (*AuthInfo)(nil).IsWebViewMode("b") {
		t.Fatal("IsWebViewMode")
	}
	if !reflect.DeepEqual(ShowIfValues("x"), []any{"x"}) || !reflect.DeepEqual(ShowIfValues([]string{"x", "y"}), []any{"x", "y"}) ||
		!reflect.DeepEqual(ShowIfValues([]any{"x"}), []any{"x"}) {
		t.Fatal("ShowIfValues")
	}
	// 新字段在 JSON 里的名字（各端按这个解析）
	b, _ := json.Marshal(AuthStep{Kind: "webview", WebView: &WebViewSpec{URL: "u", UserAgent: "ua", SuccessCookies: []WebViewCookieRule{{Domain: "d", Name: "n"}},
		SuccessJS: "js", AfterURLs: []string{"a"}, CookieDomains: []string{"d"}, CookieURLs: []string{"https://d/"}, TimeoutSec: 5}})
	for _, k := range []string{`"webview":{`, `"url":"u"`, `"user_agent":"ua"`, `"success_cookies":[{"domain":"d","name":"n"}]`, `"success_js":"js"`,
		`"after_urls":["a"]`, `"cookie_domains":["d"]`, `"cookie_urls":["https://d/"]`, `"timeout_sec":5`} {
		if !strings.Contains(string(b), k) {
			t.Fatalf("缺少 %s：%s", k, b)
		}
	}
	b, _ = json.Marshal(a)
	if !strings.Contains(string(b), `"webview_modes":["b"]`) {
		t.Fatal(string(b))
	}
}
