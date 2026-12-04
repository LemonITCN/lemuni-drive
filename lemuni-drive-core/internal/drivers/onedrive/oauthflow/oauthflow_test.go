package oauthflow

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func init() {
	RetryBaseDelay = time.Millisecond
	RetryMaxDelay = 5 * time.Millisecond
}

// fakeAS 是最小的授权服务器：设备码、授权码 + PKCE、refresh_token 轮换（旧的立即作废）。
type fakeAS struct {
	mu        sync.Mutex
	polls     int
	challenge string
	refresh   string
	refreshes int
	srv       *httptest.Server
}

func newFakeAS(t *testing.T) *fakeAS {
	f := &fakeAS{refresh: "rt-0"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAS) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = r.ParseForm()
	w.Header().Set("Content-Type", "application/json")
	out := func(status int, v map[string]any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	if r.Form.Get("client_id") != "cid" {
		out(401, map[string]any{"error": "invalid_client"})
		return
	}
	switch r.URL.Path {
	case "/device":
		out(200, map[string]any{"device_code": "dc", "user_code": "ABCD-1234", "verification_uri": "https://example.com/device", "interval": 1, "expires_in": 600})
	case "/token":
		switch r.Form.Get("grant_type") {
		case "urn:ietf:params:oauth:grant-type:device_code":
			f.polls++
			if f.polls < 2 {
				out(400, map[string]any{"error": "authorization_pending"})
				return
			}
			out(200, map[string]any{"access_token": "at-dev", "refresh_token": f.refresh, "expires_in": 3600})
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "good-code" || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge {
				out(400, map[string]any{"error": "invalid_grant", "error_description": "bad code\r\nTrace ID: x"})
				return
			}
			out(200, map[string]any{"access_token": "at-code", "refresh_token": f.refresh, "expires_in": 3600})
		case "refresh_token":
			if r.Form.Get("refresh_token") != f.refresh {
				out(400, map[string]any{"error": "invalid_grant"})
				return
			}
			f.refreshes++
			f.refresh = "rt-" + string(rune('0'+f.refreshes))
			out(200, map[string]any{"access_token": "at-" + f.refresh, "refresh_token": f.refresh, "expires_in": 3600})
		}
	}
}

func (f *fakeAS) provider() *Provider {
	return &Provider{Name: "测试", AuthURL: "https://example.com/authorize", TokenURL: f.srv.URL + "/token", DeviceURL: f.srv.URL + "/device",
		ClientID: "cid", Scopes: []string{"files", "offline_access"}, RedirectURI: "http://localhost"}
}

func finishOK(ctx context.Context, tok *Token) (map[string]any, error) {
	m := tok.Fields()
	m["account"] = "me"
	return m, nil
}

func TestDeviceFlow(t *testing.T) {
	f := newFakeAS(t)
	s, err := NewDeviceSession(context.Background(), f.provider(), f.srv.Client(), "打开链接输入代码", finishOK)
	if err != nil {
		t.Fatal(err)
	}
	st := s.Current()
	if st.Kind != "url" || st.UserCode != "ABCD-1234" || st.URL != "https://example.com/device" {
		t.Fatalf("%+v", st)
	}
	for i := 0; i < 3 && st.Kind != "done"; i++ {
		if st, err = s.Poll(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if st.Kind != "done" || s.Result()[KeyRefreshToken] != "rt-0" || s.Result()["account"] != "me" {
		t.Fatalf("%+v %v", st, s.Result())
	}
}

func TestCodeFlow(t *testing.T) {
	f := newFakeAS(t)
	s := NewCodeSession(f.provider(), f.srv.Client(), "打开授权页", finishOK)
	st := s.Current()
	if st.Kind != "input" || st.URL == "" || !strings.Contains(st.Message, st.URL) {
		t.Fatalf("%+v", st)
	}
	u, _ := url.Parse(st.URL)
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("redirect_uri") != "http://localhost" || q.Get("state") == "" {
		t.Fatalf("授权页参数不对：%s", st.URL)
	}
	f.mu.Lock()
	f.challenge = q.Get("code_challenge")
	f.mu.Unlock()
	// state 不一致
	st, err := s.Poll(context.Background(), map[string]string{InputCode: "http://localhost/?code=good-code&state=other"})
	if err != nil || st.Kind != "input" || !strings.Contains(st.Message, "state") {
		t.Fatalf("state 不一致应停在 input：%+v %v", st, err)
	}
	// 错误的授权码：说明里不带服务端的跟踪 ID 换行
	st, _ = s.Poll(context.Background(), map[string]string{InputCode: "bad-code"})
	if st.Kind != "input" || strings.Contains(st.Message, "Trace") {
		t.Fatalf("%+v", st)
	}
	s = NewCodeSession(f.provider(), f.srv.Client(), "打开授权页", finishOK)
	u, _ = url.Parse(s.Current().URL)
	f.mu.Lock()
	f.challenge = u.Query().Get("code_challenge")
	f.mu.Unlock()
	st, err = s.Poll(context.Background(), map[string]string{InputCode: "http://localhost/?code=good-code&state=" + u.Query().Get("state")})
	if err != nil || st.Kind != "done" || s.Result()[KeyAccessToken] != "at-code" {
		t.Fatalf("%+v %v %v", st, err, s.Result())
	}
}

func TestRefreshSavesBeforeUse(t *testing.T) {
	f := newFakeAS(t)
	var saved []map[string]any
	failSave := true
	save := func(ctx context.Context, m map[string]any) error {
		if failSave {
			return errors.New("disk full")
		}
		saved = append(saved, m)
		return nil
	}
	src := NewSource(f.provider(), f.srv.Client(), Token{Access: "old", Refresh: "rt-0", Expiry: time.Now().Add(time.Minute)}, save)
	if _, err := src.Token(context.Background()); !errors.Is(err, vfs.ErrUnavailable) {
		t.Fatalf("写盘失败时不应使用新令牌：%v", err)
	}
	failSave = false
	tok, err := src.Token(context.Background())
	if err != nil || tok != "at-rt-1" {
		t.Fatalf("%s %v", tok, err)
	}
	if f.refreshes != 1 {
		t.Fatalf("写盘失败后不应再次用旧 refresh_token 刷新（刷新了 %d 次）", f.refreshes)
	}
	if len(saved) != 1 || saved[0][KeyRefreshToken] != "rt-1" {
		t.Fatalf("%v", saved)
	}
	// 401 后强制刷新
	src.Invalidate("at-rt-1")
	if tok, _ := src.Token(context.Background()); tok != "at-rt-2" {
		t.Fatalf("强制刷新后 %s", tok)
	}
	// refresh_token 失效
	src2 := NewSource(f.provider(), f.srv.Client(), Token{Refresh: "revoked"}, save)
	if _, err := src2.Token(context.Background()); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("应报 ErrAuthExpired：%v", err)
	}
}

func TestParseCodeInput(t *testing.T) {
	for in, want := range map[string]string{
		"abc":                                   "abc",
		" abc \n":                               "abc",
		"http://localhost/?code=xyz&state=s":    "xyz",
		"http://127.0.0.1:1/cb?state=s&code=k1": "k1",
	} {
		if got, err := parseCodeInput(in, "s"); err != nil || got != want {
			t.Errorf("%q => %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "http://localhost/?error=access_denied", "a b"} {
		if _, err := parseCodeInput(in, "s"); err == nil {
			t.Errorf("%q 应报错", in)
		}
	}
}
