package pan123

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

type savedCfg struct {
	mu   sync.Mutex
	vals map[string]any
}

func (c *savedCfg) save(_ context.Context, changed map[string]any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range changed {
		c.vals[k] = v
	}
	return nil
}

func (c *savedCfg) get(k string) any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.vals[k]
}

func openTest(t *testing.T, f *fake, cfg vfs.Config) (vfs.Storage, *savedCfg) {
	t.Helper()
	if cfg == nil {
		cfg = vfs.Config{"client_id": testClientID, "client_secret": testClientSecret}
	}
	sc := &savedCfg{vals: map[string]any{}}
	st, err := driver{}.Open(context.Background(), cfg, vfs.Deps{HTTPClient: f.srv.Client(), SaveConfig: sc.save, SpoolDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st, sc
}

func TestConformance(t *testing.T) {
	f := newFake(t)
	s, sc := openTest(t, f, nil)
	if _, ok := s.(vfs.Copier); !ok {
		t.Fatalf("123 云盘支持复制，存储应实现 Copier")
	}
	vfstest.Run(t, s, vfstest.Options{Features: driver{}.Features(nil), BigSize: 10 << 20})
	if sc.get("access_token") == nil {
		t.Errorf("换到的 access_token 没有保存")
	}
	if f.sliceN < 3 {
		t.Errorf("大文件应分片上传，只收到 %d 个分片", f.sliceN)
	}
}

func TestTokenRenewOn401(t *testing.T) {
	f := newFake(t)
	s, sc := openTest(t, f, nil)
	ctx := context.Background()
	if _, err := s.List(ctx, "/", vfs.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	first := sc.get("access_token")
	f.revokeAll()
	if _, err := s.List(ctx, "/", vfs.ListOptions{Refresh: true}); err != nil {
		t.Fatalf("令牌失效后应自动换新：%v", err)
	}
	if sc.get("access_token") == first || f.tokenReqs != 2 {
		t.Errorf("没有换新令牌（请求 %d 次）", f.tokenReqs)
	}
}

func TestPasteTokenExpired(t *testing.T) {
	f := newFake(t)
	f.mu.Lock()
	tok := f.newToken()
	f.mu.Unlock()
	s, _ := openTest(t, f, vfs.Config{"login_mode": modeToken, "access_token": tok})
	ctx := context.Background()
	if err := s.Mkdir(ctx, "/a"); err != nil {
		t.Fatal(err)
	}
	f.revokeAll()
	if _, err := s.List(ctx, "/", vfs.ListOptions{Refresh: true}); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Errorf("粘贴的令牌失效后应报 ErrAuthExpired，得到 %v", err)
	}
}

func TestRateLimitRetry(t *testing.T) {
	f := newFake(t)
	s, _ := openTest(t, f, nil)
	f.mu.Lock()
	f.fail429 = 2
	f.mu.Unlock()
	if err := s.Mkdir(context.Background(), "/rl"); err != nil {
		t.Fatalf("限流后应自动重试：%v", err)
	}
}

func TestRapidUpload(t *testing.T) {
	f := newFake(t)
	s, _ := openTest(t, f, nil)
	ctx := context.Background()
	data := bytes.Repeat([]byte("lemuni"), 100000)
	if _, err := s.Put(ctx, "/x/a.bin", bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	n := f.sliceN
	if _, err := s.Put(ctx, "/y/b.bin", bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if f.sliceN != n {
		t.Errorf("相同内容应秒传，不应再上传分片")
	}
	h, err := s.(vfs.Hasher).Hash(ctx, "/y/b.bin", vfs.HashMD5)
	if err != nil || len(h) != 32 {
		t.Errorf("Hash = %q %v", h, err)
	}
}

func TestOptional(t *testing.T) {
	f := newFake(t)
	s, _ := openTest(t, f, nil)
	ctx := context.Background()
	for _, p := range []string{"/docs/report-2026.txt", "/docs/sub/report-old.txt", "/other.txt"} {
		if _, err := s.Put(ctx, p, strings.NewReader(p), vfs.PutOptions{Size: int64(len(p))}); err != nil {
			t.Fatal(err)
		}
	}
	// 搜索
	pg, err := s.(vfs.Searcher).Search(ctx, vfs.SearchQuery{Dir: "/docs", Name: "report", Recursive: true})
	if err != nil || len(pg.Entries) != 2 {
		t.Fatalf("Search = %+v %v", pg, err)
	}
	pg, _ = s.(vfs.Searcher).Search(ctx, vfs.SearchQuery{Dir: "/docs", Name: "report"})
	if len(pg.Entries) != 1 || pg.Entries[0].Path != "/docs/report-2026.txt" {
		t.Errorf("非递归搜索 = %+v", pg.Entries)
	}
	// 容量
	q, err := s.(vfs.Quotaer).Quota(ctx)
	if err != nil || q.Total != 2<<40 || q.Used <= 0 || q.Free != q.Total-q.Used {
		t.Errorf("Quota = %+v %v", q, err)
	}
	// 回收站
	tr := s.(vfs.Trasher)
	tid, err := tr.Trash(ctx, "/other.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(ctx, "/other.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("进回收站后仍可见：%v", err)
	}
	if err := tr.Restore(ctx, tid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(ctx, "/other.txt"); err != nil {
		t.Errorf("恢复后不可见：%v", err)
	}
	tid, _ = tr.Trash(ctx, "/other.txt")
	if err := tr.Purge(ctx, tid); err != nil {
		t.Fatal(err)
	}
	// 分享
	sh, err := s.(vfs.Sharer).CreateShare(ctx, []string{"/docs"}, vfs.ShareOptions{Password: "abcd", Expires: 7 * 24 * time.Hour})
	if err != nil || !strings.Contains(sh.URL, "/s/") || sh.Password != "abcd" {
		t.Fatalf("CreateShare = %+v %v", sh, err)
	}
	list, err := s.(vfs.Sharer).ListShares(ctx)
	if err != nil || len(list) != 1 || list[0].ID != sh.ID {
		t.Errorf("ListShares = %+v %v", list, err)
	}
	if err := s.(vfs.Sharer).CancelShare(ctx, sh.ID); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("CancelShare 应为 ErrNotSupported：%v", err)
	}
	// 直链：签名地址可以交给别人
	lk, err := s.(vfs.Linker).Link(ctx, "/docs/report-2026.txt", vfs.LinkOptions{})
	if err != nil || lk.URL == "" || len(lk.Header) != 0 {
		t.Errorf("Link = %+v %v", lk, err)
	}
	// 目录复制（异步任务）
	if _, err := s.(vfs.Copier).Copy(ctx, "/docs", "/docs-copy", false); err != nil {
		t.Fatalf("复制目录：%v", err)
	}
	if _, err := s.Stat(ctx, "/docs-copy/sub/report-old.txt"); err != nil {
		t.Errorf("复制后的目录内容不完整：%v", err)
	}
	if err := s.(vfs.Tester).Test(ctx); err != nil {
		t.Error(err)
	}
}

func TestOAuthWebView(t *testing.T) {
	f := newFake(t)
	ctx := context.Background()
	cfg := vfs.Config{"login_mode": modeOAuth, "client_id": testClientID, "client_secret": testClientSecret, "redirect_uri": "https://app.example.com/cb"}
	sess, err := driver{}.StartAuth(ctx, cfg, vfs.Deps{HTTPClient: f.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	st := sess.Current()
	if st.Kind != "webview" || st.WebView == nil || !strings.HasPrefix(st.WebView.URL, f.srv.URL+"/auth?") || st.WebView.SuccessJS == "" {
		t.Fatalf("步骤 = %+v", st)
	}
	u, _ := url.Parse(st.WebView.URL)
	state := u.Query().Get("state")
	if u.Query().Get("client_id") != testClientID || u.Query().Get("redirect_uri") != "https://app.example.com/cb" || len(state) < 16 {
		t.Fatalf("授权页参数不对：%s", u.RawQuery)
	}
	// state 不对：失败
	bad, _ := json.Marshal(map[string]string{"code": "good-code", "state": "x"})
	sess2, _ := driver{}.StartAuth(ctx, cfg, vfs.Deps{HTTPClient: f.srv.Client()})
	if st2, _ := sess2.Poll(ctx, map[string]string{vfs.InputWebViewResult: string(bad)}); st2.Kind != "failed" {
		t.Errorf("state 不匹配应失败：%+v", st2)
	}
	// 没有提交时原样返回
	if st, _ := sess.Poll(ctx, nil); st.Kind != "webview" {
		t.Errorf("没提交时应停在 webview：%+v", st)
	}
	res, _ := json.Marshal(map[string]string{"code": "good-code", "state": state})
	st, err = sess.Poll(ctx, map[string]string{vfs.InputWebViewResult: string(res)})
	if err != nil || st.Kind != "done" {
		t.Fatalf("Poll = %+v %v", st, err)
	}
	r := sess.Result()
	if r["refresh_token"] == "" || r["access_token"] == "" || r["login_mode"] != modeOAuth || r["nickname"] != "测试用户" {
		t.Fatalf("Result = %v", r)
	}
	// 用授权结果打开存储，并在令牌失效后用 refresh_token 续期
	for k, v := range r {
		cfg[k] = v
	}
	s, sc := openTest(t, f, cfg)
	f.revokeAll()
	if err := s.Mkdir(ctx, "/oauth"); err != nil {
		t.Fatalf("续期后应能操作：%v", err)
	}
	if sc.get("refresh_token") == nil || sc.get("refresh_token") == r["refresh_token"] {
		t.Errorf("新的 refresh_token 没有保存")
	}
}

func TestOAuthResultFromURL(t *testing.T) {
	f := newFake(t)
	ctx := context.Background()
	cfg := vfs.Config{"login_mode": modeOAuth, "client_id": testClientID, "client_secret": testClientSecret, "redirect_uri": "https://app.example.com/cb"}
	sess, _ := driver{}.StartAuth(ctx, cfg, vfs.Deps{HTTPClient: f.srv.Client()})
	u, _ := url.Parse(sess.Current().WebView.URL)
	st, _ := sess.Poll(ctx, map[string]string{vfs.InputWebViewResult: "", vfs.InputWebViewURL: "https://app.example.com/cb?code=good-code&state=" + u.Query().Get("state")})
	if st.Kind != "done" {
		t.Errorf("从回调地址取授权码失败：%+v", st)
	}
}

func TestPasteTokenAuth(t *testing.T) {
	f := newFake(t)
	ctx := context.Background()
	sess, err := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeToken}, vfs.Deps{HTTPClient: f.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if st := sess.Current(); st.Kind != "input" || len(st.Fields) != 1 {
		t.Fatalf("步骤 = %+v", st)
	}
	st, _ := sess.Poll(ctx, map[string]string{"access_token": "not-a-valid-token-xxxxxxxx"})
	if st.Kind != "input" || !strings.Contains(st.Message, "没有接受") {
		t.Errorf("无效令牌应停在 input：%+v", st)
	}
	f.mu.Lock()
	tok := f.newToken()
	f.mu.Unlock()
	st, _ = sess.Poll(ctx, map[string]string{"access_token": "Bearer " + tok})
	if st.Kind != "done" || sess.Result()["access_token"] != tok || sess.Result()["uid"] != "1800000001" {
		t.Errorf("Poll = %+v %v", st, sess.Result())
	}
}

func TestOpenValidation(t *testing.T) {
	for _, cfg := range []vfs.Config{
		{},
		{"login_mode": modeToken},
		{"client_id": "a", "client_secret": "b", "root_folder_id": "../x"},
	} {
		if _, err := (driver{}).Open(context.Background(), cfg, vfs.Deps{HTTPClient: newFake(t).srv.Client()}); !errors.Is(err, vfs.ErrInvalidConfig) {
			t.Errorf("Open(%v) 应报 ErrInvalidConfig：%v", cfg, err)
		}
	}
	if _, err := (driver{}).StartAuth(context.Background(), vfs.Config{"login_mode": modeOAuth, "client_id": "a", "client_secret": "b", "redirect_uri": "http://evil.example/cb"},
		vfs.Deps{HTTPClient: newFake(t).srv.Client()}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("非 https 回调地址应拒绝：%v", err)
	}
}
