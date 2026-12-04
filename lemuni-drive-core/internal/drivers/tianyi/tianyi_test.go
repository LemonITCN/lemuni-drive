package tianyi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func netdiskItem(id, n string, dir bool) netdisk.Item {
	return netdisk.Item{ID: id, Name: n, IsDir: dir}
}

func openTest(t *testing.T, f *fake, cookie string) vfs.Storage {
	t.Helper()
	st, err := driver{}.Open(context.Background(), vfs.Config{"cookie": cookie}, vfs.Deps{HTTPClient: f.srv.Client(), SpoolDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestConformance(t *testing.T) {
	f := newFake(t)
	s := openTest(t, f, f.cookie())
	if _, ok := s.(vfs.Copier); !ok {
		t.Fatal("天翼云盘支持复制，应实现 Copier")
	}
	vfstest.Run(t, s, vfstest.Options{Features: driver{}.Features(nil), BigSize: 5 << 20})
	if f.slices < 5 || f.sigFails != 0 {
		t.Errorf("分片 %d 个，签名失败 %d 次", f.slices, f.sigFails)
	}
}

func TestAuthExpired(t *testing.T) {
	f := newFake(t)
	s := openTest(t, f, f.cookie())
	f.mu.Lock()
	f.sessions = map[string]bool{}
	f.mu.Unlock()
	if _, err := s.List(context.Background(), "/", vfs.ListOptions{}); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Errorf("Cookie 失效应报 ErrAuthExpired：%v", err)
	}
}

func TestOptional(t *testing.T) {
	f := newFake(t)
	s := openTest(t, f, f.cookie())
	ctx := context.Background()
	data := bytes.Repeat([]byte("189"), 500000)
	if _, err := s.Put(ctx, "/a/1.bin", bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	n := f.slices
	if _, err := s.Put(ctx, "/b/2.bin", bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if f.slices != n {
		t.Errorf("相同内容应秒传")
	}
	if h, err := s.(vfs.Hasher).Hash(ctx, "/b/2.bin", vfs.HashMD5); err != nil || len(h) != 32 || h != strings.ToLower(h) {
		t.Errorf("Hash = %q %v", h, err)
	}
	pg, err := s.(vfs.Searcher).Search(ctx, vfs.SearchQuery{Dir: "/", Name: ".bin", Recursive: true})
	if err != nil || len(pg.Entries) != 2 {
		t.Errorf("Search = %+v %v", pg.Entries, err)
	}
	if q, err := s.(vfs.Quotaer).Quota(ctx); err != nil || q.Total != 2<<40 || q.Used <= 0 {
		t.Errorf("Quota = %+v %v", q, err)
	}
	lk, err := s.(vfs.Linker).Link(ctx, "/a/1.bin", vfs.LinkOptions{})
	if err != nil || !strings.Contains(lk.URL, "/cdn/") || lk.Header.Get("Cookie") != "" {
		t.Errorf("直链应是不带 Cookie 的 CDN 地址：%+v %v", lk, err)
	}
	tr := s.(vfs.Trasher)
	tid, err := tr.Trash(ctx, "/b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(ctx, "/b/2.bin"); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("进回收站后仍可见")
	}
	if err := tr.Restore(ctx, tid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(ctx, "/b/2.bin"); err != nil {
		t.Errorf("恢复后不可见：%v", err)
	}
	if err := s.Remove(ctx, "/b"); err != nil || len(f.disk.Trashed()) != 0 {
		t.Errorf("永久删除后回收站应为空：%v %d", err, len(f.disk.Trashed()))
	}
	sh, err := s.(vfs.Sharer).CreateShare(ctx, []string{"/a/1.bin"}, vfs.ShareOptions{})
	if err != nil || sh.Password != "ab12" || !strings.Contains(sh.URL, "/t/") {
		t.Fatalf("CreateShare = %+v %v", sh, err)
	}
	list, err := s.(vfs.Sharer).ListShares(ctx)
	if err != nil || len(list) != 1 || list[0].Paths[0] != "/a/1.bin" {
		t.Errorf("ListShares = %+v %v", list, err)
	}
	if err := s.(vfs.Sharer).CancelShare(ctx, sh.ID); err != nil {
		t.Error(err)
	}
	if list, _ := s.(vfs.Sharer).ListShares(ctx); len(list) != 0 {
		t.Errorf("取消后还在：%+v", list)
	}
	if err := s.(vfs.Tester).Test(ctx); err != nil {
		t.Error(err)
	}
}

func TestQRLogin(t *testing.T) {
	f := newFake(t)
	ctx := context.Background()
	sess, err := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeQR}, vfs.Deps{HTTPClient: f.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	st := sess.Current()
	if st.Kind != "qrcode" || !strings.HasPrefix(st.QRImage, "data:image/png;base64,") {
		t.Fatalf("步骤 = %+v", st)
	}
	var seen []string
	for i := 0; i < 5 && st.Kind == "qrcode"; i++ {
		if st, err = sess.Poll(ctx, nil); err != nil {
			t.Fatal(err)
		}
		seen = append(seen, st.Kind+"/"+st.Status)
	}
	if st.Kind != "done" || seen[1] != "qrcode/scanned" {
		t.Fatalf("扫码过程 %v %+v", seen, st)
	}
	ck, _ := sess.Result()["cookie"].(string)
	if !strings.Contains(ck, loginCookie+"=") || sess.Result()["account"] == "" {
		t.Fatalf("Result = %v", sess.Result())
	}
	s := openTest(t, f, ck)
	if err := s.Mkdir(ctx, "/qr"); err != nil {
		t.Errorf("扫码得到的 Cookie 不能用：%v", err)
	}
}

func TestWebViewAndPaste(t *testing.T) {
	f := newFake(t)
	ctx := context.Background()
	sess, err := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeLogin}, vfs.Deps{HTTPClient: f.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if st := sess.Current(); st.Kind != "webview" || st.WebView.SuccessCookies[0].Name != loginCookie {
		t.Fatalf("步骤 = %+v", st)
	}
	val := f.newSession()
	cookies, _ := json.Marshal([]map[string]any{{"name": loginCookie, "value": val, "domain": "127.0.0.1", "httpOnly": true},
		{"name": "other", "value": "x", "domain": "evil.example"}})
	st, err := sess.Poll(ctx, map[string]string{vfs.InputWebViewCookies: string(cookies)})
	if err != nil || st.Kind != "done" {
		t.Fatalf("Poll = %+v %v", st, err)
	}
	if ck := sess.Result()["cookie"].(string); ck != loginCookie+"="+val {
		t.Errorf("Cookie = %q", ck)
	}
	ps, _ := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeCookie}, vfs.Deps{HTTPClient: f.srv.Client()})
	st, _ = ps.Poll(ctx, map[string]string{"cookie": "JSESSIONID=1"})
	if st.Kind != "input" || !strings.Contains(st.Message, loginCookie) {
		t.Errorf("缺少登录 Cookie：%+v", st)
	}
	st, _ = ps.Poll(ctx, map[string]string{"cookie": loginCookie + "=bad"})
	if st.Kind != "input" || !strings.Contains(st.Message, "没有接受") {
		t.Errorf("无效 Cookie：%+v", st)
	}
	st, _ = ps.Poll(ctx, map[string]string{"cookie": "Cookie: " + f.cookie()})
	if st.Kind != "done" {
		t.Errorf("有效 Cookie：%+v", st)
	}
}

func TestTrashID(t *testing.T) {
	for _, n := range []string{"a:b:c.txt", "中文 名字", ""} {
		it, err := parseTrashID(trashID(netdiskItem("123", n, true)))
		if err != nil || it.ID != "123" || it.Name != n || !it.IsDir {
			t.Errorf("%q -> %+v %v", n, it, err)
		}
	}
	for _, bad := range []string{"", "2:1:x", "1:abc:x", "1:1:!!"} {
		if _, err := parseTrashID(bad); err == nil {
			t.Errorf("%q 应报错", bad)
		}
	}
}
