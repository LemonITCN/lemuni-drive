package onedrive

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func init() {
	oauthflow.RetryBaseDelay = time.Millisecond
	oauthflow.RetryMaxDelay = 5 * time.Millisecond
	smallMax = 1 << 20
	chunkSize = 2 * 320 << 10
}

type saver struct {
	mu    sync.Mutex
	saved map[string]any
}

func (s *saver) save(ctx context.Context, m map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saved == nil {
		s.saved = map[string]any{}
	}
	for k, v := range m {
		s.saved[k] = v
	}
	return nil
}

func setup(t *testing.T) (*fakeGraph, vfs.Config) {
	f := newFakeGraph(t)
	regMu.Lock()
	regions["test"] = region{Login: f.srv.URL, Graph: f.srv.URL}
	regMu.Unlock()
	cfg := vfs.Config{"region": "test", "client_id": "cid", oauthflow.KeyAccessToken: "at-0", oauthflow.KeyRefreshToken: "rt-0",
		oauthflow.KeyExpiresAt: float64(time.Now().Add(time.Hour).Unix())}
	return f, cfg
}

func openT(t *testing.T, cfg vfs.Config, sv *saver) *Storage {
	t.Helper()
	if sv == nil {
		sv = &saver{}
	}
	st, err := driver{}.Open(context.Background(), cfg, vfs.Deps{HTTPClient: &http.Client{}, SaveConfig: sv.save, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return st.(*Storage)
}

func TestConformance(t *testing.T) {
	f, cfg := setup(t)
	cfg["root_path"] = "/应用/Lemuni 测试"
	st := openT(t, cfg, nil)
	vfstest.Run(t, st, vfstest.Options{BigSize: 3<<20 + 7, SkipUnknownSize: true, Features: driver{}.Features(cfg)})
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sessions) != 0 {
		t.Errorf("残留 %d 个上传会话", len(f.sessions))
	}
	if f.resolve("/应用/Lemuni 测试") == nil {
		t.Error("根目录应被自动创建")
	}
}

func TestTokenRefreshOn401(t *testing.T) {
	f, cfg := setup(t)
	sv := &saver{}
	st := openT(t, cfg, sv)
	ctx := context.Background()
	f.mu.Lock()
	f.token = "rotated-elsewhere" // 让当前令牌失效
	f.refresh = "rt-0"
	f.mu.Unlock()
	if _, err := st.Stat(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	if sv.saved[oauthflow.KeyRefreshToken] != "rt-1" || sv.saved[oauthflow.KeyAccessToken] != "at-1" {
		t.Fatalf("刷新后的令牌应先保存：%v", sv.saved)
	}
	// refresh_token 也失效
	f.mu.Lock()
	f.token, f.refresh = "x", "y"
	f.mu.Unlock()
	if _, err := st.Stat(ctx, "/"); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("应报 ErrAuthExpired：%v", err)
	}
}

func TestTrashRestorePurge(t *testing.T) {
	f, cfg := setup(t)
	st := openT(t, cfg, nil)
	ctx := context.Background()
	if _, err := st.Put(ctx, "/d/a.txt", strings.NewReader("abc"), vfs.PutOptions{Size: 3}); err != nil {
		t.Fatal(err)
	}
	id, err := st.Trash(ctx, "/d/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Stat(ctx, "/d/a.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("进回收站后应不存在：%v", err)
	}
	if err := st.Restore(ctx, id); err != nil {
		t.Fatal(err)
	}
	if e, err := st.Stat(ctx, "/d/a.txt"); err != nil || e.Size != 3 {
		t.Fatalf("恢复后：%+v %v", e, err)
	}
	id, _ = st.Trash(ctx, "/d/a.txt")
	if err := st.Purge(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := st.Purge(ctx, id); err != nil {
		t.Fatalf("已经清除的条目再清除应视为成功：%v", err)
	}
	// 工作学校账户：不用原生回收站
	f.mu.Lock()
	f.driveType = "business"
	f.mu.Unlock()
	st2 := openT(t, cfg, nil)
	if _, err := st2.Trash(ctx, "/d"); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("工作学校账户应返回 ErrNotSupported：%v", err)
	}
}

func TestRemoveFallback(t *testing.T) {
	f, cfg := setup(t)
	f.noPermDel = true
	st := openT(t, cfg, nil)
	ctx := context.Background()
	if _, err := st.Put(ctx, "/x.txt", strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.Remove(ctx, "/x.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Stat(ctx, "/x.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatal("删除后仍然存在")
	}
}

func TestShareSearchQuotaLink(t *testing.T) {
	_, cfg := setup(t)
	st := openT(t, cfg, nil)
	ctx := context.Background()
	for _, p := range []string{"/docs/年度 报告.txt", "/docs/sub/报告'2.txt", "/other.txt"} {
		if _, err := st.Put(ctx, p, strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
			t.Fatal(err)
		}
	}
	sh, err := st.CreateShare(ctx, []string{"/docs"}, vfs.ShareOptions{Expires: time.Hour})
	if err != nil || sh.URL == "" {
		t.Fatalf("%+v %v", sh, err)
	}
	list, err := st.ListShares(ctx)
	if err != nil || len(list) != 1 || list[0].ID != sh.ID {
		t.Fatalf("%+v %v", list, err)
	}
	if err := st.CancelShare(ctx, sh.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListShares(ctx); len(list) != 0 {
		t.Fatalf("取消后仍有 %d 个分享", len(list))
	}
	pg, err := st.Search(ctx, vfs.SearchQuery{Dir: "/docs", Name: "报告", Recursive: true})
	if err != nil || len(pg.Entries) != 2 {
		t.Fatalf("搜索：%+v %v", pg, err)
	}
	pg, _ = st.Search(ctx, vfs.SearchQuery{Dir: "/docs", Name: "报告'2", Recursive: true})
	if len(pg.Entries) != 1 || pg.Entries[0].Path != "/docs/sub/报告'2.txt" {
		t.Fatalf("带引号的搜索：%+v", pg)
	}
	q, err := st.Quota(ctx)
	if err != nil || q.Total != 1<<40 {
		t.Fatalf("%+v %v", q, err)
	}
	lk, err := st.Link(ctx, "/other.txt", vfs.LinkOptions{})
	if err != nil || !strings.Contains(lk.URL, "/download/") {
		t.Fatalf("%+v %v", lk, err)
	}
	if err := st.Test(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestAuthCodeStep(t *testing.T) {
	_, cfg := setup(t)
	cfg["login_mode"] = modeCode
	cfg["tenant"] = "consumers"
	s, err := driver{}.StartAuth(context.Background(), cfg, vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatal(err)
	}
	st := s.Current()
	u, err := url.Parse(st.URL)
	if st.Kind != "input" || err != nil || !strings.Contains(u.Path, "/consumers/oauth2/v2.0/authorize") ||
		!strings.Contains(u.Query().Get("scope"), "offline_access") || u.Query().Get("redirect_uri") != defaultRedirect {
		t.Fatalf("%+v", st)
	}
	delete(cfg, "client_id")
	if _, err := (driver{}).StartAuth(context.Background(), cfg, vfs.Deps{HTTPClient: &http.Client{}}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("没有 client_id 应报 ErrInvalidConfig：%v", err)
	}
	cfg["client_id"] = "cid"
	cfg["tenant"] = "bad/tenant"
	if _, err := (driver{}).StartAuth(context.Background(), cfg, vfs.Deps{HTTPClient: &http.Client{}}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("租户不正确应报 ErrInvalidConfig：%v", err)
	}
}
