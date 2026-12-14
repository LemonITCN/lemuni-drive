package cloud115

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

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

func openTest(t *testing.T, f *fake) (vfs.Storage, *savedCfg) {
	t.Helper()
	f.mu.Lock()
	a, rt := f.issue()
	f.mu.Unlock()
	sc := &savedCfg{vals: map[string]any{}}
	st, err := driver{}.Open(context.Background(), vfs.Config{"access_token": a, "refresh_token": rt},
		vfs.Deps{HTTPClient: f.srv.Client(), SaveConfig: sc.save, SpoolDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st, sc
}

func TestConformance(t *testing.T) {
	f := newFake(t)
	s, _ := openTest(t, f)
	if _, ok := s.(vfs.Copier); !ok {
		t.Fatal("115 支持复制，应实现 Copier")
	}
	vfstest.Run(t, s, vfstest.Options{Features: driver{}.Features(nil), BigSize: 5 << 20})
	if f.parts < 5 {
		t.Errorf("大文件应分片上传，只有 %d 片", f.parts)
	}
}

func TestRefreshRotation(t *testing.T) {
	f := newFake(t)
	s, sc := openTest(t, f)
	ctx := context.Background()
	f.expireAccess()
	if err := s.Mkdir(ctx, "/a"); err != nil {
		t.Fatalf("access_token 过期后应自动续期：%v", err)
	}
	if f.refreshes != 1 || sc.get("refresh_token") == "" || sc.get("access_token") == "" {
		t.Errorf("续期 %d 次，保存的配置 %v", f.refreshes, sc.vals)
	}
	f.expireAccess()
	if err := s.Mkdir(ctx, "/b"); err != nil {
		t.Fatalf("第二次续期应使用新的 refresh_token：%v", err)
	}
	// refresh_token 也失效：报登录失效
	f.mu.Lock()
	f.refresh = map[string]bool{}
	f.mu.Unlock()
	f.expireAccess()
	if _, err := s.List(ctx, "/", vfs.ListOptions{Refresh: true}); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Errorf("应报 ErrAuthExpired：%v", err)
	}
}

func TestRapidUploadSecondCheck(t *testing.T) {
	f := newFake(t)
	s, _ := openTest(t, f)
	ctx := context.Background()
	data := bytes.Repeat([]byte("115-"), 100000)
	if _, err := s.Put(ctx, "/x/1.bin", bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	n := f.parts
	if _, err := s.Put(ctx, "/y/2.bin", bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data))}); err != nil {
		t.Fatalf("秒传（含二次校验）：%v", err)
	}
	if f.parts != n {
		t.Errorf("相同内容应秒传")
	}
	h, err := s.(vfs.Hasher).Hash(ctx, "/y/2.bin", vfs.HashSHA1)
	if err != nil || len(h) != 40 || h != strings.ToLower(h) {
		t.Errorf("Hash = %q %v", h, err)
	}
	// 搜索、容量、直链
	pg, err := s.(vfs.Searcher).Search(ctx, vfs.SearchQuery{Dir: "/", Name: ".bin", Recursive: true})
	if err != nil || len(pg.Entries) != 2 {
		t.Errorf("Search = %+v %v", pg.Entries, err)
	}
	if q, err := s.(vfs.Quotaer).Quota(ctx); err != nil || q.Total != 5<<40 || q.Used <= 0 {
		t.Errorf("Quota = %+v %v", q, err)
	}
	lk, err := s.(vfs.Linker).Link(ctx, "/x/1.bin", vfs.LinkOptions{})
	if err != nil || lk.Header.Get("User-Agent") != downloadUA {
		t.Errorf("Link = %+v %v", lk, err)
	}
	if _, err := s.(vfs.Sharer).CreateShare(ctx, []string{"/x"}, vfs.ShareOptions{}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("没填网页 Cookie 时不能创建分享，应为 ErrNotSupported：%v", err)
	}
	if _, err := s.(vfs.Trasher).Trash(ctx, "/x"); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("原生回收站未实现，应为 ErrNotSupported（引擎改用自己的回收站）：%v", err)
	}
}

func TestMissingDirFallback(t *testing.T) {
	f := newFake(t)
	s, _ := openTest(t, f)
	ctx := context.Background()
	if err := s.Mkdir(ctx, "/gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.List(ctx, "/gone", vfs.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	// 别的客户端删掉了目录：115 会回退到根目录列表，驱动必须识别成不存在
	it, _ := f.disk.Child("0", "gone")
	_ = f.disk.Delete(it.ID)
	if _, err := s.List(ctx, "/gone", vfs.ListOptions{Refresh: true}); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("已删除的目录应报 ErrNotExist：%v", err)
	}
}

func TestQRLogin(t *testing.T) {
	f := newFake(t)
	ctx := context.Background()
	if _, err := (driver{}).StartAuth(ctx, vfs.Config{"login_mode": modeQR}, vfs.Deps{HTTPClient: f.srv.Client()}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("没有 AppID 应报配置错误：%v", err)
	}
	if _, err := (driver{}).StartAuth(ctx, vfs.Config{"login_mode": modeQR, "app_id": "999"}, vfs.Deps{HTTPClient: f.srv.Client()}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("错误的 AppID 应报配置错误：%v", err)
	}
	sess, err := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeQR, "app_id": testAppID}, vfs.Deps{HTTPClient: f.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	st := sess.Current()
	if st.Kind != "qrcode" || !strings.Contains(st.QRContent, "dg-uid1") {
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
		t.Fatalf("扫码过程 %v", seen)
	}
	r := sess.Result()
	if r["refresh_token"] == "" || r["user_name"] != "测试用户" || r["user_id"] != "30000001" {
		t.Errorf("Result = %v", r)
	}
}

func TestPasteRefreshToken(t *testing.T) {
	f := newFake(t)
	ctx := context.Background()
	sess, _ := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeToken}, vfs.Deps{HTTPClient: f.srv.Client()})
	st, _ := sess.Poll(ctx, map[string]string{"refresh_token": "rt-unknown-abcdefghijklmnop"})
	if st.Kind != "input" || !strings.Contains(st.Message, "拒绝") {
		t.Errorf("无效令牌：%+v", st)
	}
	f.mu.Lock()
	_, rt := f.issue()
	f.mu.Unlock()
	st, _ = sess.Poll(ctx, map[string]string{"refresh_token": rt})
	if st.Kind != "done" || sess.Result()["refresh_token"] == rt {
		t.Errorf("粘贴后应续期并保存新令牌：%+v %v", st, sess.Result())
	}
}
