package googledrive

import (
	"bytes"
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
	smallMax = 512 << 10
	chunkSize = 4 * 256 << 10
}

var bg = context.Background()

func setup(t *testing.T) (*fakeDrive, vfs.Config) {
	f := newFakeDrive(t)
	epMu.Lock()
	eps = endpoints{Auth: "https://accounts.google.com/o/oauth2/v2/auth", Token: f.srv.URL + "/token",
		API: f.srv.URL + "/drive/v3", Upload: f.srv.URL + "/upload/drive/v3"}
	epMu.Unlock()
	cfg := vfs.Config{"client_id": "cid", "client_secret": "secret", oauthflow.KeyAccessToken: "at-0", oauthflow.KeyRefreshToken: "rt-0",
		oauthflow.KeyExpiresAt: float64(time.Now().Add(time.Hour).Unix())}
	return f, cfg
}

func openT(t *testing.T, cfg vfs.Config, save func(context.Context, map[string]any) error) *Storage {
	t.Helper()
	if save == nil {
		save = func(context.Context, map[string]any) error { return nil }
	}
	st, err := driver{}.Open(bg, cfg, vfs.Deps{HTTPClient: &http.Client{}, SaveConfig: save})
	if err != nil {
		t.Fatal(err)
	}
	return st.(*Storage)
}

func TestConformance(t *testing.T) {
	f, cfg := setup(t)
	st := openT(t, cfg, nil)
	vfstest.Run(t, st, vfstest.Options{BigSize: 3<<20 + 7, Features: driver{}.Features(cfg)})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.uploads == 0 {
		t.Error("大文件应走可续传上传")
	}
	if len(f.sessions) != 0 {
		t.Errorf("残留 %d 个上传会话", len(f.sessions))
	}
}

func TestRootFolderAndDuplicates(t *testing.T) {
	f, cfg := setup(t)
	f.mu.Lock()
	sub := f.create("备份", mimeFolder, []string{rootID}, nil, nil)
	// 同一文件夹里两个同名文件（Google 允许）：取最早创建的
	f.create("dup.txt", "", []string{sub.id}, []byte("first"), nil)
	f.create("dup.txt", "", []string{sub.id}, []byte("second"), nil)
	f.create("文档", "application/vnd.google-apps.document", []string{sub.id}, nil, nil)
	f.mu.Unlock()
	cfg["root_folder_id"] = sub.id
	st := openT(t, cfg, nil)
	rc, err := st.Open(bg, "/dup.txt", vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "first" {
		t.Fatalf("同名时应取最早创建的：%q", b)
	}
	pg, err := st.List(bg, "/", vfs.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range pg.Entries {
		if e.Name == "文档" {
			t.Fatal("在线文档不应出现在列表里")
		}
	}
	// 覆盖写入更新原文件（保留 ID）
	e, err := st.Put(bg, "/dup.txt", strings.NewReader("third"), vfs.PutOptions{Size: 5, Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	if h, err := st.Hash(bg, "/dup.txt", vfs.HashMD5); err != nil || h == "" || e.ID == "" {
		t.Fatalf("%s %v", h, err)
	}
}

func TestStaleCache(t *testing.T) {
	f, cfg := setup(t)
	st := openT(t, cfg, nil)
	if _, err := st.Put(bg, "/a/x.txt", strings.NewReader("1"), vfs.PutOptions{Size: 1}); err != nil {
		t.Fatal(err)
	}
	// 别的客户端删除后重建：缓存里的 ID 失效，应自动重查
	f.mu.Lock()
	for id, d := range f.files {
		if d.name == "x.txt" {
			delete(f.files, id)
			f.create("x.txt", "", d.parents, []byte("22"), nil)
		}
	}
	f.mu.Unlock()
	rc, err := st.Open(bg, "/a/x.txt", vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "22" {
		t.Fatalf("%q", b)
	}
}

func TestTrashShareSearchQuota(t *testing.T) {
	_, cfg := setup(t)
	st := openT(t, cfg, nil)
	for _, p := range []string{"/docs/年度 报告.txt", "/docs/sub/报告'2.txt", "/other.txt"} {
		if _, err := st.Put(bg, p, strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
			t.Fatal(err)
		}
	}
	id, err := st.Trash(bg, "/docs/sub")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Stat(bg, "/docs/sub/报告'2.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("进回收站后应不存在：%v", err)
	}
	if err := st.Restore(bg, id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Stat(bg, "/docs/sub/报告'2.txt"); err != nil {
		t.Fatal(err)
	}
	pg, err := st.Search(bg, vfs.SearchQuery{Dir: "/docs", Name: "报告", Recursive: true})
	if err != nil || len(pg.Entries) != 2 {
		t.Fatalf("%+v %v", pg, err)
	}
	pg, _ = st.Search(bg, vfs.SearchQuery{Dir: "/docs", Name: "报告'2", Recursive: true})
	if len(pg.Entries) != 1 || pg.Entries[0].Path != "/docs/sub/报告'2.txt" {
		t.Fatalf("%+v", pg)
	}
	id2, _ := st.Trash(bg, "/other.txt")
	if err := st.Purge(bg, id2); err != nil {
		t.Fatal(err)
	}
	if err := st.Purge(bg, id2); err != nil {
		t.Fatalf("重复清除应视为成功：%v", err)
	}
	sh, err := st.CreateShare(bg, []string{"/docs"}, vfs.ShareOptions{})
	if err != nil || !strings.Contains(sh.URL, "drive.google.com") {
		t.Fatalf("%+v %v", sh, err)
	}
	if _, err := st.CreateShare(bg, []string{"/docs"}, vfs.ShareOptions{Password: "1234"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("提取码应报 ErrNotSupported：%v", err)
	}
	list, err := st.ListShares(bg)
	if err != nil || len(list) != 1 || list[0].Paths[0] != "/docs" {
		t.Fatalf("%+v %v", list, err)
	}
	if err := st.CancelShare(bg, sh.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListShares(bg); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
	q, err := st.Quota(bg)
	if err != nil || q.Total != 16106127360 || q.Free <= 0 {
		t.Fatalf("%+v %v", q, err)
	}
	if _, err := st.Copy(bg, "/docs", "/docs2", false); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("复制文件夹应报 ErrNotSupported：%v", err)
	}
}

func TestUnknownSizeResumable(t *testing.T) {
	f, cfg := setup(t)
	st := openT(t, cfg, nil)
	data := bytes.Repeat([]byte("0123456789"), 300_000) // 3 MB，正好不是分片的整数倍
	if _, err := st.Put(bg, "/u.bin", io.MultiReader(bytes.NewReader(data)), vfs.PutOptions{Size: -1}); err != nil {
		t.Fatal(err)
	}
	// 正好是分片整数倍的未知大小：最后用 bytes */总长 收尾
	exact := bytes.Repeat([]byte("x"), int(chunkSize*2))
	if _, err := st.Put(bg, "/e.bin", bytes.NewReader(exact), vfs.PutOptions{Size: -1}); err != nil {
		t.Fatal(err)
	}
	if e, err := st.Stat(bg, "/e.bin"); err != nil || e.Size != int64(len(exact)) {
		t.Fatalf("%+v %v", e, err)
	}
	if f.uploads != 2 {
		t.Fatalf("可续传上传 %d 次", f.uploads)
	}
}

func TestRefreshAndAuth(t *testing.T) {
	f, cfg := setup(t)
	var saved map[string]any
	st := openT(t, cfg, func(_ context.Context, m map[string]any) error { saved = m; return nil })
	f.mu.Lock()
	f.token = "other"
	f.mu.Unlock()
	if err := st.Test(bg); err != nil {
		t.Fatal(err)
	}
	if saved[oauthflow.KeyAccessToken] != "at-new" {
		t.Fatalf("%v", saved)
	}
	f.mu.Lock()
	f.token, f.refresh = "x", "y"
	f.mu.Unlock()
	if _, err := st.List(bg, "/", vfs.ListOptions{Refresh: true}); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("应报 ErrAuthExpired：%v", err)
	}
	s, err := driver{}.StartAuth(bg, cfg, vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(s.Current().URL)
	qv := u.Query()
	if qv.Get("access_type") != "offline" || qv.Get("prompt") != "consent" || qv.Get("scope") != scopeDrive || qv.Get("redirect_uri") != defaultRedirect {
		t.Fatalf("授权页参数不对：%s", u)
	}
	delete(cfg, "client_secret")
	if _, err := (driver{}).StartAuth(bg, cfg, vfs.Deps{HTTPClient: &http.Client{}}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("没有 client_secret 应报 ErrInvalidConfig：%v", err)
	}
}
