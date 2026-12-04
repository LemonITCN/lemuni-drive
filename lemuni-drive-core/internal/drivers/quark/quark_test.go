package quark_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark/quarkfake"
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

func (c *savedCfg) get(k string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, _ := c.vals[k].(string)
	return s
}

func open(t *testing.T, f *quarkfake.Fake, d quark.Driver, cookie string) (vfs.Storage, *savedCfg) {
	t.Helper()
	sc := &savedCfg{vals: map[string]any{}}
	st, err := d.Open(context.Background(), vfs.Config{"cookie": cookie}, vfs.Deps{HTTPClient: f.Srv.Client(), SaveConfig: sc.save, SpoolDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st, sc
}

func TestConformance(t *testing.T) {
	f, v := quarkfake.New(t, quark.Quark())
	f.RefreshEvery = 50
	d := quark.NewDriver(v)
	s, sc := open(t, f, d, f.NewSession())
	if _, ok := s.(vfs.Copier); ok {
		t.Fatalf("夸克网页端没有复制接口，不应实现 Copier")
	}
	vfstest.Run(t, s, vfstest.Options{Features: d.Features(nil), BigSize: 10 << 20})
	if !strings.Contains(sc.get("cookie"), "__puus=puus-") || !strings.Contains(sc.get("cookie"), "__pus=") {
		t.Errorf("网盘刷新的 __puus 没有保存：%q", sc.get("cookie"))
	}
	if f.PartPuts < 3 {
		t.Errorf("大文件应分片上传，只有 %d 片", f.PartPuts)
	}
}

func TestAuthExpired(t *testing.T) {
	f, v := quarkfake.New(t, quark.Quark())
	s, _ := open(t, f, quark.NewDriver(v), f.NewSession())
	f.Revoke()
	if _, err := s.List(context.Background(), "/", vfs.ListOptions{}); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Errorf("Cookie 失效应报 ErrAuthExpired：%v", err)
	}
}

func TestRapidUploadAndOptional(t *testing.T) {
	f, v := quarkfake.New(t, quark.Quark())
	d := quark.NewDriver(v)
	s, _ := open(t, f, d, f.NewSession())
	ctx := context.Background()
	data := bytes.Repeat([]byte("quark"), 300000)
	if _, err := s.Put(ctx, "/a/1.bin", bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	n := f.PartPuts
	if _, err := s.Put(ctx, "/b/2.bin", bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if f.PartPuts != n {
		t.Errorf("相同内容应秒传")
	}
	// 文件名里的 & < > 经过网页端转义后能还原
	if _, err := s.Put(ctx, "/a/R&D <v1>.txt", strings.NewReader("x"), vfs.PutOptions{Size: 1}); err == nil {
		// < > 属于禁用字符时引擎会提前拦截；这里驱动本身不拦截，能写进去就要能原样列出
		if _, err := s.Stat(ctx, "/a/R&D <v1>.txt"); err != nil {
			t.Errorf("转义的文件名没有还原：%v", err)
		}
	}
	// 搜索
	pg, err := s.(vfs.Searcher).Search(ctx, vfs.SearchQuery{Dir: "/", Name: ".bin", Recursive: true})
	if err != nil || len(pg.Entries) != 2 {
		t.Errorf("Search = %+v %v", pg.Entries, err)
	}
	// 容量
	if q, err := s.(vfs.Quotaer).Quota(ctx); err != nil || q.Total != 1<<40 || q.Used < int64(2*len(data)) {
		t.Errorf("Quota = %+v %v", q, err)
	}
	// 直链：下载地址需要 Cookie，不提供
	if _, err := s.(vfs.Linker).Link(ctx, "/a/1.bin", vfs.LinkOptions{}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("Link 应为 ErrNotSupported：%v", err)
	}
	// 回收站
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
	// 永久删除会从回收站清掉
	if err := s.Remove(ctx, "/b"); err != nil {
		t.Fatal(err)
	}
	if len(f.Disk.Trashed()) != 0 {
		t.Errorf("永久删除后回收站里还有 %d 条", len(f.Disk.Trashed()))
	}
	// 分享
	sh, err := s.(vfs.Sharer).CreateShare(ctx, []string{"/a/1.bin"}, vfs.ShareOptions{Password: "ab12", Expires: 24 * time.Hour})
	if err != nil || sh.ID == "" || sh.Password != "ab12" || !strings.Contains(sh.URL, "/s/") {
		t.Fatalf("CreateShare = %+v %v", sh, err)
	}
	list, err := s.(vfs.Sharer).ListShares(ctx)
	if err != nil || len(list) != 1 || len(list[0].Paths) != 1 || list[0].Paths[0] != "/a/1.bin" {
		t.Errorf("ListShares = %+v %v", list, err)
	}
	if err := s.(vfs.Sharer).CancelShare(ctx, sh.ID); err != nil || f.ShareCount() != 0 {
		t.Errorf("CancelShare: %v", err)
	}
	if err := s.(vfs.Tester).Test(ctx); err != nil {
		t.Error(err)
	}
}

func TestQRLogin(t *testing.T) {
	f, v := quarkfake.New(t, quark.Quark())
	d := quark.NewDriver(v)
	ctx := context.Background()
	sess, err := d.StartAuth(ctx, vfs.Config{"login_mode": quark.ModeQR}, vfs.Deps{HTTPClient: f.Srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	st := sess.Current()
	if st.Kind != "qrcode" || !strings.HasPrefix(st.QRContent, "https://su.quark.cn/") || !strings.Contains(st.QRContent, "token=qr-token-1") {
		t.Fatalf("步骤 = %+v", st)
	}
	var statuses []string
	for i := 0; i < 5 && st.Kind == "qrcode"; i++ {
		st, err = sess.Poll(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		statuses = append(statuses, st.Kind+"/"+st.Status)
	}
	if st.Kind != "done" {
		t.Fatalf("扫码没有完成：%v", statuses)
	}
	if statuses[1] != "qrcode/scanned" {
		t.Errorf("扫码后应显示已扫码：%v", statuses)
	}
	res := sess.Result()
	ck, _ := res["cookie"].(string)
	if !strings.Contains(ck, "__pus=") || res["nickname"] != "测试用户" || res["login_mode"] != quark.ModeQR {
		t.Fatalf("Result = %v", res)
	}
	s, _ := open(t, f, d, ck)
	if err := s.Mkdir(ctx, "/qr"); err != nil {
		t.Errorf("扫码得到的 Cookie 不能用：%v", err)
	}
}

func TestWebViewAndPaste(t *testing.T) {
	f, v := quarkfake.New(t, quark.Quark())
	d := quark.NewDriver(v)
	ctx := context.Background()
	if !d.Info().Auth.IsWebViewMode(quark.ModeLogin) {
		t.Fatalf("web_login 应列入 WebViewModes")
	}
	sess, err := d.StartAuth(ctx, vfs.Config{"login_mode": quark.ModeLogin}, vfs.Deps{HTTPClient: f.Srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	st := sess.Current()
	if st.Kind != "webview" || st.WebView.URL != v.LoginURL || len(st.WebView.SuccessCookies) != 1 || st.WebView.CookieDomains[0] != "quark.cn" {
		t.Fatalf("步骤 = %+v", st.WebView)
	}
	ck := f.NewSession()
	pus := strings.TrimPrefix(strings.Split(ck, ";")[0], "__pus=")
	cookies, _ := json.Marshal([]map[string]any{
		{"name": "__pus", "value": pus, "domain": ".quark.cn", "httpOnly": true},
		{"name": "__puus", "value": "x", "domain": ".quark.cn"},
		{"name": "evil", "value": "1", "domain": ".example.com"},
	})
	st, err = sess.Poll(ctx, map[string]string{vfs.InputWebViewCookies: string(cookies)})
	if err != nil || st.Kind != "done" {
		t.Fatalf("Poll = %+v %v", st, err)
	}
	got, _ := sess.Result()["cookie"].(string)
	if !strings.Contains(got, "__pus="+pus) || strings.Contains(got, "evil") {
		t.Errorf("Cookie = %q", got)
	}
	// 粘贴 Cookie：无效时停在 input，有效时完成
	ps, _ := d.StartAuth(ctx, vfs.Config{"login_mode": quark.ModeCookie}, vfs.Deps{HTTPClient: f.Srv.Client()})
	st, _ = ps.Poll(ctx, map[string]string{"cookie": "__pus=bad; __puus=x"})
	if st.Kind != "input" || !strings.Contains(st.Message, "没有接受") {
		t.Errorf("无效 Cookie：%+v", st)
	}
	st, _ = ps.Poll(ctx, map[string]string{"cookie": "Cookie: " + f.NewSession()})
	if st.Kind != "done" {
		t.Errorf("有效 Cookie：%+v", st)
	}
}

func TestOpenValidation(t *testing.T) {
	d := quark.NewDriver(quark.Quark())
	f, _ := quarkfake.New(t, quark.Quark())
	for _, cfg := range []vfs.Config{{}, {"cookie": "a=b", "root_folder_id": "../x"}} {
		if _, err := d.Open(context.Background(), cfg, vfs.Deps{HTTPClient: f.Srv.Client()}); !errors.Is(err, vfs.ErrInvalidConfig) {
			t.Errorf("Open(%v): %v", cfg, err)
		}
	}
}
