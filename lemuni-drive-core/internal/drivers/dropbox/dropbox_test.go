package dropbox

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func init() {
	oauthflow.RetryBaseDelay = time.Millisecond
	oauthflow.RetryMaxDelay = 5 * time.Millisecond
	singleMax = 512 << 10
	chunkSize = 1 << 20
}

func setup(t *testing.T) (*fakeDropbox, vfs.Config) {
	f := newFakeDropbox(t)
	epMu.Lock()
	eps = endpoints{Auth: "https://www.dropbox.com/oauth2/authorize", API: f.srv.URL, Content: f.srv.URL}
	epMu.Unlock()
	cfg := vfs.Config{"app_key": "key", oauthflow.KeyAccessToken: "at-0", oauthflow.KeyRefreshToken: "rt-0",
		oauthflow.KeyExpiresAt: float64(time.Now().Add(time.Hour).Unix())}
	return f, cfg
}

func openT(t *testing.T, cfg vfs.Config, save func(context.Context, map[string]any) error) *Storage {
	t.Helper()
	if save == nil {
		save = func(context.Context, map[string]any) error { return nil }
	}
	st, err := driver{}.Open(context.Background(), cfg, vfs.Deps{HTTPClient: &http.Client{}, SaveConfig: save})
	if err != nil {
		t.Fatal(err)
	}
	return st.(*Storage)
}

func TestConformance(t *testing.T) {
	f, cfg := setup(t)
	cfg["root_path"] = "/应用/Lemuni 测试"
	st := openT(t, cfg, nil)
	vfstest.Run(t, st, vfstest.Options{BigSize: 3<<20 + 7, Features: driver{}.Features(cfg)})
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.nodes {
		if k != "/应用" && !strings.HasPrefix(k, "/应用/lemuni 测试") {
			t.Errorf("根目录之外出现了 %s", k)
		}
	}
}

func TestPermanentDeleteAvailable(t *testing.T) {
	f, cfg := setup(t)
	f.noPermDel = false
	st := openT(t, cfg, nil)
	ctx := context.Background()
	if _, err := st.Put(ctx, "/a.txt", strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.Remove(ctx, "/a.txt"); err != nil {
		t.Fatal(err)
	}
	if len(f.deleted) != 0 {
		t.Fatal("团队账户应永久删除，不进「已删除的文件」")
	}
}

func TestTrashRestorePurge(t *testing.T) {
	f, cfg := setup(t)
	st := openT(t, cfg, nil)
	ctx := context.Background()
	if _, err := st.Put(ctx, "/d/报告.txt", strings.NewReader("abc"), vfs.PutOptions{Size: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Trash(ctx, "/d"); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("文件夹应返回 ErrNotSupported：%v", err)
	}
	id, err := st.Trash(ctx, "/d/报告.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Stat(ctx, "/d/报告.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatal("进回收站后应不存在")
	}
	if err := st.Restore(ctx, id); err != nil {
		t.Fatal(err)
	}
	if e, err := st.Stat(ctx, "/d/报告.txt"); err != nil || e.Size != 3 {
		t.Fatalf("%+v %v", e, err)
	}
	id, _ = st.Trash(ctx, "/d/报告.txt")
	// 原位置又有了新文件：清除时不能删掉它
	if _, err := st.Put(ctx, "/d/报告.txt", strings.NewReader("new"), vfs.PutOptions{Size: 3}); err != nil {
		t.Fatal(err)
	}
	f.noPermDel = false
	if err := st.Purge(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Stat(ctx, "/d/报告.txt"); err != nil {
		t.Fatalf("清除旧版本时删掉了新文件：%v", err)
	}
	if err := st.Restore(ctx, id); !errors.Is(err, vfs.ErrExist) {
		t.Fatalf("原位置有文件时恢复应报 ErrExist：%v", err)
	}
}

func TestRefreshAndAuthExpired(t *testing.T) {
	f, cfg := setup(t)
	var saved map[string]any
	st := openT(t, cfg, func(_ context.Context, m map[string]any) error { saved = m; return nil })
	f.mu.Lock()
	f.token = "other"
	f.mu.Unlock()
	if _, err := st.Stat(ctx(), "/"); err != nil {
		t.Fatal(err)
	}
	if err := st.Test(ctx()); err != nil {
		t.Fatal(err)
	}
	if saved[oauthflow.KeyAccessToken] != "at-new" {
		t.Fatalf("刷新后应保存新令牌：%v", saved)
	}
	if _, ok := saved[oauthflow.KeyRefreshToken]; ok {
		t.Fatal("Dropbox 不轮换 refresh_token，不应写回")
	}
	f.mu.Lock()
	f.token, f.refresh = "x", "y"
	f.mu.Unlock()
	if _, err := st.List(ctx(), "/", vfs.ListOptions{}); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("应报 ErrAuthExpired：%v", err)
	}
}

func ctx() context.Context { return context.Background() }

func TestExtras(t *testing.T) {
	_, cfg := setup(t)
	st := openT(t, cfg, nil)
	for _, p := range []string{"/docs/年度 报告.txt", "/docs/sub/报告 2.txt", "/other.txt"} {
		if _, err := st.Put(ctx(), p, strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
			t.Fatal(err)
		}
	}
	pg, err := st.Search(ctx(), vfs.SearchQuery{Dir: "/docs", Name: "报告", Recursive: true})
	if err != nil || len(pg.Entries) != 2 {
		t.Fatalf("%+v %v", pg, err)
	}
	pg, _ = st.Search(ctx(), vfs.SearchQuery{Dir: "/docs", Name: "报告"})
	if len(pg.Entries) != 1 {
		t.Fatalf("不递归时只应有一项：%+v", pg)
	}
	sh, err := st.CreateShare(ctx(), []string{"/docs"}, vfs.ShareOptions{})
	if err != nil || sh.URL == "" {
		t.Fatalf("%+v %v", sh, err)
	}
	sh2, err := st.CreateShare(ctx(), []string{"/docs"}, vfs.ShareOptions{})
	if err != nil || sh2.URL != sh.URL {
		t.Fatalf("已有链接时应返回现有链接：%+v %v", sh2, err)
	}
	list, err := st.ListShares(ctx())
	if err != nil || len(list) != 1 || list[0].Paths[0] != "/docs" {
		t.Fatalf("%+v %v", list, err)
	}
	if err := st.CancelShare(ctx(), sh.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.CancelShare(ctx(), sh.ID); err != nil {
		t.Fatalf("重复取消应视为成功：%v", err)
	}
	q, err := st.Quota(ctx())
	if err != nil || q.Total != 2<<30 || q.Used != 123 {
		t.Fatalf("%+v %v", q, err)
	}
	lk, err := st.Link(ctx(), "/other.txt", vfs.LinkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(lk.URL)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "hello" {
		t.Fatalf("临时链接内容 %q", b)
	}
}

func TestHeaderJSON(t *testing.T) {
	s, err := headerJSON(map[string]any{"path": "/中文 😀"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x7f {
			t.Fatalf("含非 ASCII 字节：%s", s)
		}
	}
	if s != `{"path":"/\u4e2d\u6587 \ud83d\ude00"}` {
		t.Fatalf("%s", s)
	}
}

func TestAuthStep(t *testing.T) {
	_, cfg := setup(t)
	s, err := driver{}.StartAuth(ctx(), cfg, vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatal(err)
	}
	st := s.Current()
	u, _ := url.Parse(st.URL)
	if st.Kind != "input" || u.Query().Get("token_access_type") != "offline" || u.Query().Get("redirect_uri") != "" ||
		u.Query().Get("code_challenge_method") != "S256" || u.Query().Get("client_id") != "key" {
		t.Fatalf("%+v", st)
	}
}
