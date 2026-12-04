package baidu

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func TestMain(m *testing.M) {
	httpRetryBase = time.Millisecond
	rateLimitDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	os.Exit(m.Run())
}

type saved struct {
	mu   sync.Mutex
	data map[string]any
	n    int
}

func (s *saved) save(_ context.Context, ch map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		s.data = map[string]any{}
	}
	for k, v := range ch {
		s.data[k] = v
	}
	s.n++
	return nil
}

func testDeps(t *testing.T, sv *saved) vfs.Deps {
	if sv == nil {
		sv = &saved{}
	}
	return vfs.Deps{HTTPClient: &http.Client{Timeout: time.Minute}, SaveConfig: sv.save, SpoolDir: t.TempDir(), CacheDir: t.TempDir()}
}

func webConfig() vfs.Config {
	return vfs.Config{"login_mode": modeWeb, "cookie": "BDUSS=" + mockBDUSS + "; STOKEN=st-netdisk"}
}

func openConfig() vfs.Config {
	return vfs.Config{"login_mode": modeOpenAPI, "app_key": mockAppKey, "secret_key": mockSecret,
		"access_token": "access-1", "refresh_token": "refresh-1", "expires_at": float64(time.Now().Add(20 * 24 * time.Hour).Unix())}
}

func openStorage(t *testing.T, cfg vfs.Config, sv *saved) vfs.Storage {
	t.Helper()
	s, err := driver{}.Open(context.Background(), cfg, testDeps(t, sv))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

func TestConformanceWeb(t *testing.T) {
	newMockServer(t)
	s := openStorage(t, webConfig(), nil)
	vfstest.Run(t, s, vfstest.Options{Features: driver{}.Features(webConfig()), BigSize: 9 << 20})
}

func TestConformanceOpenAPI(t *testing.T) {
	newMockServer(t)
	cfg := openConfig()
	cfg["root_path"] = "/apps/lemuni"
	s := openStorage(t, cfg, nil)
	vfstest.Run(t, s, vfstest.Options{Features: driver{}.Features(cfg), BigSize: 9 << 20})
}

func TestOpenValidation(t *testing.T) {
	ctx := context.Background()
	deps := testDeps(t, nil)
	cases := []struct {
		cfg  vfs.Config
		kind error
	}{
		{vfs.Config{"login_mode": modeWeb}, vfs.ErrAuthExpired},
		{vfs.Config{"cookie": "STOKEN=x"}, vfs.ErrInvalidConfig},
		{vfs.Config{"login_mode": modeOpenAPI, "app_key": "a"}, vfs.ErrInvalidConfig},
		{vfs.Config{"login_mode": modeOpenAPI, "app_key": "a", "secret_key": "b"}, vfs.ErrAuthExpired},
		{vfs.Config{"login_mode": "x"}, vfs.ErrInvalidConfig},
		{vfs.Config{"cookie": "BDUSS=1", "root_path": "/a/../b"}, vfs.ErrInvalidConfig},
	}
	for i, c := range cases {
		if _, err := (driver{}).Open(ctx, c.cfg, deps); !errors.Is(err, c.kind) {
			t.Errorf("case %d: want %v, got %v", i, c.kind, err)
		}
	}
	// 粘贴的 Cookie 带前缀与换行也能识别。
	if _, err := (driver{}).Open(ctx, vfs.Config{"cookie": "Cookie: BAIDUID=1;\nBDUSS=abc"}, deps); err != nil {
		t.Errorf("normalize cookie: %v", err)
	}
}

func TestAuthExpiredWeb(t *testing.T) {
	newMockServer(t)
	s := openStorage(t, vfs.Config{"cookie": "BDUSS=wrong"}, nil)
	_, err := s.List(context.Background(), "/", vfs.ListOptions{})
	if !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("want ErrAuthExpired, got %v", err)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Fatalf("error leaks cookie: %v", err)
	}
	if err := s.Mkdir(context.Background(), "/x"); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("Mkdir: want ErrAuthExpired, got %v", err)
	}
}

func TestRateLimit(t *testing.T) {
	m := newMockServer(t)
	s := openStorage(t, webConfig(), nil)
	ctx := context.Background()
	m.setRateFail("list", 2) // 退避后成功
	if _, err := s.List(ctx, "/", vfs.ListOptions{}); err != nil {
		t.Fatalf("List after retry: %v", err)
	}
	m.setRateFail("list", 10) // 超过重试次数
	_, err := s.List(ctx, "/", vfs.ListOptions{})
	var ve *vfs.Error
	if !errors.Is(err, vfs.ErrRateLimited) || !errors.As(err, &ve) || ve.Retry <= 0 {
		t.Fatalf("want ErrRateLimited with Retry, got %v", err)
	}
	m.setRateFail("list", 0)
	// 分片上传遇到 PCS 的限流也会退避。
	m.setRateFail("superfile2", 1)
	if _, err := s.Put(ctx, "/r.bin", bytes.NewReader([]byte("abc")), vfs.PutOptions{Size: 3}); err != nil {
		t.Fatalf("Put with part rate limit: %v", err)
	}
}

func TestRapidUpload(t *testing.T) {
	for _, cfg := range []vfs.Config{webConfig(), openConfig()} {
		m := newMockServer(t)
		s := openStorage(t, cfg, nil)
		ctx := context.Background()
		data := bytes.Repeat([]byte("lemuni"), 100000)
		if _, err := s.Put(ctx, "/a/one.bin", bytes.NewReader(data), vfs.PutOptions{Size: -1}); err != nil {
			t.Fatal(err)
		}
		parts := m.count("superfile2")
		var progress int64
		e, err := s.Put(ctx, "/b/two.bin", bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data)), Progress: func(n int64) { progress = n }})
		if err != nil {
			t.Fatal(err)
		}
		if m.count("superfile2") != parts {
			t.Errorf("%s: 秒传仍然上传了分片", cfg["login_mode"])
		}
		if e.Size != int64(len(data)) || e.Path != "/b/two.bin" || progress != int64(len(data)) {
			t.Errorf("rapid entry %+v progress %d", e, progress)
		}
		// 给出的 MD5 与数据不符时拒绝上传。
		_, err = s.Put(ctx, "/c.bin", strings.NewReader("x"), vfs.PutOptions{Size: 1, Hashes: map[string]string{"md5": "00"}})
		if !errors.Is(err, vfs.ErrConflict) {
			t.Errorf("md5 mismatch: %v", err)
		}
		if m.exists("/c.bin") {
			t.Errorf("md5 mismatch left a file")
		}
	}
}

func TestTrashShareSearchQuota(t *testing.T) {
	m := newMockServer(t)
	st := openStorage(t, webConfig(), nil)
	ctx := context.Background()
	w := st.(*webStorage)
	if _, err := st.Put(ctx, "/docs/report-2026.txt", strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put(ctx, "/docs/sub/Report-old.txt", strings.NewReader("old"), vfs.PutOptions{Size: 3}); err != nil {
		t.Fatal(err)
	}

	// 搜索
	pg, err := w.Search(ctx, vfs.SearchQuery{Dir: "/docs", Name: "report", Recursive: true, Limit: 1})
	if err != nil || len(pg.Entries) != 1 || pg.Next == "" {
		t.Fatalf("search page 1: %+v %v", pg, err)
	}
	pg2, err := w.Search(ctx, vfs.SearchQuery{Dir: "/docs", Name: "report", Recursive: true, Limit: 1, Cursor: pg.Next})
	if err != nil || len(pg2.Entries) != 1 || pg2.Next != "" || pg2.Entries[0].Path == pg.Entries[0].Path {
		t.Fatalf("search page 2: %+v %v", pg2, err)
	}
	if _, err := w.Search(ctx, vfs.SearchQuery{Dir: "/"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("empty search: %v", err)
	}

	// 容量
	q, err := w.Quota(ctx)
	if err != nil || q.Total != 1<<40 || q.Used != 8 || q.Free != 1<<40-8 {
		t.Fatalf("quota %+v %v", q, err)
	}

	// 分享
	sh, err := w.CreateShare(ctx, []string{"/docs/report-2026.txt"}, vfs.ShareOptions{Expires: 3 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(sh.Password) != 4 || !strings.Contains(sh.URL, "pwd="+sh.Password) || sh.Expires.Sub(sh.Created) != 7*24*time.Hour {
		t.Errorf("share %+v", sh)
	}
	if _, err := w.CreateShare(ctx, []string{"/docs/report-2026.txt"}, vfs.ShareOptions{Password: "toolong"}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("bad pwd: %v", err)
	}
	list, err := w.ListShares(ctx)
	if err != nil || len(list) != 1 || list[0].ID != sh.ID || list[0].Paths[0] != "/docs/report-2026.txt" {
		t.Fatalf("list shares %+v %v", list, err)
	}
	if err := w.CancelShare(ctx, sh.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := w.ListShares(ctx); len(list) != 0 {
		t.Errorf("share not cancelled")
	}

	// 回收站：删除 → 恢复 → 再删除 → 彻底删除
	id, err := w.Trash(ctx, "/docs/sub")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Stat(ctx, "/docs/sub/Report-old.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("after trash: %v", err)
	}
	if err := w.Restore(ctx, id); err != nil {
		t.Fatal(err)
	}
	rc, err := w.Open(ctx, "/docs/sub/Report-old.txt", vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "old" {
		t.Fatalf("restored content %q", b)
	}
	id, _ = w.Trash(ctx, "/docs/sub")
	if err := w.Purge(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := w.Restore(ctx, id); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("restore purged: %v", err)
	}
	if err := w.Restore(ctx, "abc"); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("restore bad id: %v", err)
	}

	// 永久删除会顺带清掉网盘回收站里的条目。
	if err := w.Remove(ctx, "/docs/report-2026.txt"); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	n := len(m.recycle)
	m.mu.Unlock()
	if n != 0 {
		t.Errorf("Remove 后回收站里还有 %d 项", n)
	}
}

func TestOpenAPIHasNoWebFeatures(t *testing.T) {
	newMockServer(t)
	s := openStorage(t, openConfig(), nil)
	if _, ok := s.(vfs.Trasher); ok {
		t.Error("开放平台模式不应实现 Trasher")
	}
	if _, ok := s.(vfs.Sharer); ok {
		t.Error("开放平台模式不应实现 Sharer")
	}
}

func TestLinkHasNoCredentials(t *testing.T) {
	for _, cfg := range []vfs.Config{webConfig(), openConfig()} {
		newMockServer(t)
		s := openStorage(t, cfg, nil)
		ctx := context.Background()
		if _, err := s.Put(ctx, "/l.txt", strings.NewReader("link"), vfs.PutOptions{Size: 4}); err != nil {
			t.Fatal(err)
		}
		lk, err := s.(vfs.Linker).Link(ctx, "/l.txt", vfs.LinkOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(lk.URL, "access") || strings.Contains(lk.URL, "BDUSS") || lk.Header.Get("Cookie") != "" {
			t.Errorf("link leaks credentials: %+v", lk)
		}
		req, _ := http.NewRequest(http.MethodGet, lk.URL, nil)
		for k, v := range lk.Header {
			req.Header[k] = v
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(b) != "link" {
			t.Errorf("link content %q", b)
		}
	}
}

func TestTokenRefresh(t *testing.T) {
	m := newMockServer(t)
	ctx := context.Background()
	// 1. 快过期：主动刷新，先写盘再使用。
	sv := &saved{}
	cfg := openConfig()
	cfg["expires_at"] = float64(time.Now().Add(time.Hour).Unix())
	s := openStorage(t, cfg, sv)
	if _, err := s.List(ctx, "/", vfs.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	if sv.n != 1 || sv.data["access_token"] != "access-2" || sv.data["refresh_token"] != "refresh-2" {
		t.Fatalf("saved %+v", sv.data)
	}
	// 2. 服务端令牌失效（-6 / 111）：强制刷新一次后重试成功。
	m.mu.Lock()
	m.access = "access-revoked"
	m.mu.Unlock()
	if _, err := s.Put(ctx, "/t.txt", strings.NewReader("tok"), vfs.PutOptions{Size: 3}); err != nil {
		t.Fatalf("Put after revoke: %v", err)
	}
	if sv.n != 2 || sv.data["access_token"] != "access-3" {
		t.Fatalf("saved after force refresh %+v", sv.data)
	}
	// 3. refresh_token 也失效：ErrAuthExpired。
	m.mu.Lock()
	m.access, m.refresh = "x", "y"
	m.mu.Unlock()
	if _, err := s.Stat(ctx, "/t.txt"); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("want ErrAuthExpired, got %v", err)
	}
}

func TestQRLogin(t *testing.T) {
	m := newMockServer(t)
	ctx := context.Background()
	m.qrScript = []string{"wait", "scanned", "cancel", "scanned", "confirm"}
	sess, err := driver{}.StartAuth(ctx, vfs.Config{}, testDeps(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	st := sess.Current()
	if st.Kind != "qrcode" || !strings.HasPrefix(st.QRImage, "data:image/png;base64,") || st.Status != "waiting_scan" {
		t.Fatalf("first step %+v", st)
	}
	want := []string{"waiting_scan", "scanned", "waiting_scan", "scanned"}
	for i, w := range want {
		st, err = sess.Poll(ctx, nil)
		if err != nil || st.Kind != "qrcode" || st.Status != w {
			t.Fatalf("poll %d: %+v %v", i, st, err)
		}
	}
	st, err = sess.Poll(ctx, nil)
	if err != nil || st.Kind != "done" {
		t.Fatalf("confirm: %+v %v", st, err)
	}
	res := sess.Result()
	cookie, _ := res["cookie"].(string)
	if !cookieHas(cookie, "BDUSS") || !strings.Contains(cookie, "STOKEN=st-netdisk") || res["username"] != "tester" || res["login_mode"] != modeWeb {
		t.Fatalf("result %+v", res)
	}
	// 结果可以直接用来打开存储。
	cfg := vfs.Config{}
	for k, v := range res {
		cfg[k] = v
	}
	s := openStorage(t, cfg, nil)
	if err := s.(vfs.Tester).Test(ctx); err != nil {
		t.Fatalf("Test with QR cookie: %v", err)
	}

	// 百度侧报二维码失效。
	m.qrScript = []string{"expired"}
	sess, _ = driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeWeb}, testDeps(t, nil))
	if st, _ := sess.Poll(ctx, nil); st.Kind != "expired" {
		t.Fatalf("want expired, got %+v", st)
	}
	// 本地有效期到了。
	sess, _ = driver{}.StartAuth(ctx, vfs.Config{}, testDeps(t, nil))
	sess.(*qrSession).now = func() time.Time { return time.Now().Add(qrTTL + time.Second) }
	if st, _ := sess.Poll(ctx, nil); st.Kind != "expired" {
		t.Fatalf("want local expired, got %+v", st)
	}
}

func TestDeviceAuth(t *testing.T) {
	m := newMockServer(t)
	ctx := context.Background()
	if _, err := (driver{}).StartAuth(ctx, vfs.Config{"login_mode": modeOpenAPI}, testDeps(t, nil)); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("missing keys: %v", err)
	}
	m.devState = []string{"authorization_pending", "slow_down", "ok"}
	cfg := vfs.Config{"login_mode": modeOpenAPI, "app_key": mockAppKey, "secret_key": mockSecret}
	sess, err := driver{}.StartAuth(ctx, cfg, testDeps(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	st := sess.Current()
	if st.Kind != "qrcode" || st.UserCode != "ABCD1234" || st.URL == "" || st.PollAfter != 5*time.Second {
		t.Fatalf("first step %+v", st)
	}
	if st, _ = sess.Poll(ctx, nil); st.Kind != "qrcode" {
		t.Fatalf("pending %+v", st)
	}
	if st, _ = sess.Poll(ctx, nil); st.PollAfter != 10*time.Second {
		t.Fatalf("slow_down %+v", st)
	}
	if st, _ = sess.Poll(ctx, nil); st.Kind != "done" {
		t.Fatalf("done %+v", st)
	}
	res := sess.Result()
	if res["access_token"] != "access-dev" || res["refresh_token"] != "refresh-dev" || res["username"] != "tester" {
		t.Fatalf("result %+v", res)
	}
	m.devState = []string{"expired_token"}
	sess, _ = driver{}.StartAuth(ctx, cfg, testDeps(t, nil))
	if st, _ = sess.Poll(ctx, nil); st.Kind != "expired" {
		t.Fatalf("expired %+v", st)
	}
	if _, err := (driver{}).StartAuth(ctx, vfs.Config{"login_mode": modeOpenAPI, "app_key": "bad", "secret_key": "x"}, testDeps(t, nil)); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("bad app key: %v", err)
	}
}

func TestLooseJSON(t *testing.T) {
	in := `cb({'a':'it\'s "q"','b':"x\&y",'c':1})`
	got := string(looseJSON([]byte(in)))
	want := `{"a":"it's \"q\"","b":"x&y","c":1}`
	if got != want {
		t.Fatalf("looseJSON = %s", got)
	}
	if st := netdiskStoken(`[&quot;tb#1&quot;,&quot;netdisk#abc&quot;]`); st != "abc" {
		t.Fatalf("stoken %q", st)
	}
}

func TestErrorClassification(t *testing.T) {
	cases := map[int64]error{-9: vfs.ErrNotExist, -6: vfs.ErrAuthExpired, 31034: vfs.ErrRateLimited, 20012: vfs.ErrRateLimited,
		-8: vfs.ErrExist, -10: vfs.ErrQuotaExceeded, -7: vfs.ErrInvalidPath, 31365: vfs.ErrTooLarge, -62: vfs.ErrRateLimited}
	for code, k := range cases {
		if err := wrapErr("x", "/p", &apiError{Code: code}); !errors.Is(err, k) {
			t.Errorf("errno %d: got %v", code, err)
		}
	}
	if err := wrapErr("x", "/p", &apiError{Code: 111, PCS: true}); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Errorf("pcs 111: %v", err)
	}
	if err := wrapErr("x", "/p", &apiError{Code: 111}); !errors.Is(err, vfs.ErrUnavailable) {
		t.Errorf("errno 111: %v", err)
	}
}
