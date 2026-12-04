package aliyundrive

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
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
	fail bool
	hook func(changed map[string]any)
}

func (c *savedCfg) save(_ context.Context, changed map[string]any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail {
		return errors.New("磁盘已满")
	}
	if c.hook != nil {
		c.hook(changed)
	}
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

func openTest(t *testing.T, f *fakeDrive, extra vfs.Config) (*storage, *savedCfg) {
	t.Helper()
	cfg := vfs.Config{"refresh_token": f.refreshToken}
	if !f.web {
		cfg["login_mode"] = modeOpen
		cfg["client_id"] = "cid"
		cfg["client_secret"] = "csecret"
	}
	for k, v := range extra {
		cfg[k] = v
	}
	sc := &savedCfg{vals: map[string]any{}}
	st, err := driver{}.Open(context.Background(), cfg, vfs.Deps{
		HTTPClient: f.srv.Client(),
		SaveConfig: sc.save,
		SpoolDir:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st.(*storage), sc
}

func TestConformanceWeb(t *testing.T) {
	f := newFake(t, true)
	s, _ := openTest(t, f, nil)
	vfstest.Run(t, s, vfstest.Options{Features: driver{}.Features(nil), BigSize: 25 << 20})
	if f.sessionCreates == 0 {
		t.Errorf("网页端没有建立设备会话")
	}
}

func TestConformanceOpen(t *testing.T) {
	f := newFake(t, false)
	s, _ := openTest(t, f, nil)
	vfstest.Run(t, s, vfstest.Options{Features: driver{}.Features(nil)})
}

// 根目录指向某个子文件夹时也必须通过（开放平台不能再用 get_by_path）。
func TestConformanceOpenSubRoot(t *testing.T) {
	f := newFake(t, false)
	f.mu.Lock()
	f.files["sub"] = &ffile{id: "sub", parent: "root", name: "挂载点", typ: "folder", updated: time.Now()}
	f.mu.Unlock()
	s, _ := openTest(t, f, vfs.Config{"root_folder_id": "sub"})
	vfstest.Run(t, s, vfstest.Options{Features: driver{}.Features(nil), BigSize: 1 << 20})
}

func TestRapidUpload(t *testing.T) {
	for _, web := range []bool{true, false} {
		f := newFake(t, web)
		s, _ := openTest(t, f, nil)
		ctx := context.Background()
		data := bytes.Repeat([]byte("lemuni-rapid-"), 100_000)
		if _, err := s.Put(ctx, "/a/one.bin", bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		before := f.partPuts
		sum := sha1.Sum(data)
		e, err := s.Put(ctx, "/b/two.bin", bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data)),
			Hashes: map[string]string{vfs.HashSHA1: hex.EncodeToString(sum[:])}})
		if err != nil {
			t.Fatal(err)
		}
		if f.rapidHits != 1 || f.partPuts != before {
			t.Errorf("web=%v 秒传未生效：rapid=%d parts=%d→%d", web, f.rapidHits, before, f.partPuts)
		}
		if e.Size != int64(len(data)) || e.Hashes[vfs.HashSHA1] != hex.EncodeToString(sum[:]) {
			t.Errorf("秒传返回条目 %+v", e)
		}
		// 未知大小：驱动自己暂存并算 SHA1，也走秒传。
		if _, err := s.Put(ctx, "/c/three.bin", io.MultiReader(bytes.NewReader(data)), vfs.PutOptions{Size: -1}); err != nil {
			t.Fatal(err)
		}
		if f.rapidHits != 2 {
			t.Errorf("web=%v 未知大小写入没有走秒传", web)
		}
	}
}

func TestProofCode(t *testing.T) {
	data := []byte("0123456789abcdefghij")
	tok := "token-xyz"
	got, err := proofCode(tok, bytes.NewReader(data), 0, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	sum := md5.Sum([]byte(tok))
	v, _ := new(big.Int).SetString(hex.EncodeToString(sum[:])[:16], 16)
	off := new(big.Int).Mod(v, big.NewInt(int64(len(data)))).Int64()
	want := base64.StdEncoding.EncodeToString(data[off:min(off+8, int64(len(data)))])
	if got != want {
		t.Errorf("proofCode = %q, want %q", got, want)
	}
	// 带起始偏移的 ReaderAt
	pre := append([]byte("XXXX"), data...)
	got2, _ := proofCode(tok, bytes.NewReader(pre), 4, int64(len(data)))
	if got2 != want {
		t.Errorf("带偏移 proofCode = %q, want %q", got2, want)
	}
	if pc, _ := proofCode(tok, bytes.NewReader(nil), 0, 0); pc != "" {
		t.Errorf("空文件 proofCode = %q", pc)
	}
}

func TestTokenRotationSavedBeforeUse(t *testing.T) {
	f := newFake(t, true)
	s, sc := openTest(t, f, nil)
	sc.hook = func(changed map[string]any) {
		if rt, ok := changed["refresh_token"]; ok {
			f.mu.Lock()
			used := f.usedTokens[f.accessToken]
			cur := f.refreshToken
			f.mu.Unlock()
			if used != 0 {
				t.Errorf("新 access_token 在保存 refresh_token 之前就被使用了")
			}
			if rt != cur {
				t.Errorf("保存的 refresh_token = %v，服务端当前为 %v", rt, cur)
			}
		}
	}
	ctx := context.Background()
	if _, err := s.List(ctx, "/", vfs.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	if sc.get("refresh_token") != f.refreshToken {
		t.Errorf("轮换后的 refresh_token 没有保存")
	}
	if sc.get("device_key") == nil || sc.get("device_id") == nil || sc.get("user_id") != fakeUser {
		t.Errorf("设备信息没有保存：%v", sc.vals)
	}
	// 服务端让 access_token 失效：驱动应刷新并重试。
	f.mu.Lock()
	f.accessToken = "revoked"
	f.mu.Unlock()
	if _, err := s.List(ctx, "/", vfs.ListOptions{}); err != nil {
		t.Fatalf("access_token 失效后没有自动刷新：%v", err)
	}
	if f.tokenRefreshes != 2 {
		t.Errorf("刷新次数 = %d, want 2", f.tokenRefreshes)
	}
}

func TestSaveFailureHoldsToken(t *testing.T) {
	f := newFake(t, false)
	s, sc := openTest(t, f, nil)
	sc.fail = true
	ctx := context.Background()
	if _, err := s.List(ctx, "/", vfs.ListOptions{}); err == nil {
		t.Fatalf("保存失败时不应使用新令牌")
	}
	sc.mu.Lock()
	sc.fail = false
	sc.mu.Unlock()
	if _, err := s.List(ctx, "/", vfs.ListOptions{}); err != nil {
		t.Fatalf("保存恢复后应能继续：%v", err)
	}
	if sc.get("refresh_token") != f.refreshToken {
		t.Errorf("暂存的 refresh_token 没有补存")
	}
}

func TestSessionRenew(t *testing.T) {
	f := newFake(t, true)
	s, _ := openTest(t, f, nil)
	ctx := context.Background()
	if err := s.Mkdir(ctx, "/x"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.sessions = map[string]string{}
	f.mu.Unlock()
	if _, err := s.Stat(ctx, "/x"); err != nil {
		t.Fatalf("设备会话失效后没有重建：%v", err)
	}
	if f.sessionCreates != 2 {
		t.Errorf("会话建立次数 = %d, want 2", f.sessionCreates)
	}
}

func TestAuthExpired(t *testing.T) {
	f := newFake(t, true)
	s, _ := openTest(t, f, vfs.Config{"refresh_token": "wrong"})
	_, err := s.List(context.Background(), "/", vfs.ListOptions{})
	if !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("want ErrAuthExpired, got %v", err)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Errorf("错误信息里出现了凭据：%v", err)
	}
}

func TestOpenRequiresConfig(t *testing.T) {
	deps := vfs.Deps{HTTPClient: nil}
	if _, err := (driver{}).Open(context.Background(), vfs.Config{"refresh_token": "x"}, deps); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("缺 HTTP 客户端：%v", err)
	}
	f := newFake(t, false)
	deps.HTTPClient = f.srv.Client()
	if _, err := (driver{}).Open(context.Background(), vfs.Config{}, deps); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("缺 refresh_token：%v", err)
	}
	if _, err := (driver{}).Open(context.Background(), vfs.Config{"login_mode": modeOpen, "refresh_token": "x"}, deps); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("开放平台缺 client_id：%v", err)
	}
}

func TestTrashRestorePurge(t *testing.T) {
	f := newFake(t, true)
	s, _ := openTest(t, f, nil)
	ctx := context.Background()
	if _, err := s.Put(ctx, "/t/a.txt", strings.NewReader("abc"), vfs.PutOptions{Size: 3}); err != nil {
		t.Fatal(err)
	}
	id, err := s.Trash(ctx, "/t/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(ctx, "/t/a.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("进回收站后仍可见：%v", err)
	}
	if err := s.Restore(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(ctx, "/t/a.txt"); err != nil {
		t.Fatalf("恢复后不可见：%v", err)
	}
	id, _ = s.Trash(ctx, "/t/a.txt")
	if err := s.Purge(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(ctx, id); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("彻底删除后恢复：want ErrNotExist, got %v", err)
	}
}

func TestSearchShareQuotaLink(t *testing.T) {
	f := newFake(t, true)
	s, _ := openTest(t, f, nil)
	ctx := context.Background()
	for _, p := range []string{"/docs/report-2026.txt", "/docs/sub/report-old.txt", "/other/report.txt", "/docs/readme.md"} {
		if _, err := s.Put(ctx, p, strings.NewReader(p), vfs.PutOptions{Size: int64(len(p))}); err != nil {
			t.Fatal(err)
		}
	}
	s.cache = newPathCache() // 模拟重启后缓存为空，搜索结果要靠 parent 链推出路径
	pg, err := s.Search(ctx, vfs.SearchQuery{Dir: "/docs", Name: "report", Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range pg.Entries {
		got = append(got, e.Path)
	}
	if strings.Join(got, ",") != "/docs/report-2026.txt,/docs/sub/report-old.txt" && strings.Join(got, ",") != "/docs/sub/report-old.txt,/docs/report-2026.txt" {
		t.Errorf("递归搜索 = %v", got)
	}
	pg, _ = s.Search(ctx, vfs.SearchQuery{Dir: "/docs", Name: "report"})
	if len(pg.Entries) != 1 || pg.Entries[0].Path != "/docs/report-2026.txt" {
		t.Errorf("非递归搜索 = %+v", pg.Entries)
	}

	sh, err := s.CreateShare(ctx, []string{"/docs/readme.md"}, vfs.ShareOptions{Password: "ab12", Expires: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if sh.ID == "" || sh.URL == "" || len(sh.Paths) != 1 || sh.Paths[0] != "/docs/readme.md" {
		t.Errorf("分享 = %+v", sh)
	}
	if _, err := s.CreateShare(ctx, []string{"/docs/readme.md"}, vfs.ShareOptions{Password: "toolong"}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("非法提取码：%v", err)
	}
	list, err := s.ListShares(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListShares = %v %v", list, err)
	}
	if err := s.CancelShare(ctx, sh.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListShares(ctx); len(list) != 0 {
		t.Errorf("取消后仍有分享 %v", list)
	}

	q, err := s.Quota(ctx)
	if err != nil || q.Total != 1000 || q.Used != 100 || q.Free != 900 {
		t.Errorf("Quota = %+v %v", q, err)
	}
	l, err := s.Link(ctx, "/docs/readme.md", vfs.LinkOptions{})
	if err != nil || l.URL == "" || l.Header.Get("Referer") == "" || l.Expires.IsZero() {
		t.Errorf("Link = %+v %v", l, err)
	}
	if _, err := s.Link(ctx, "/docs", vfs.LinkOptions{}); !errors.Is(err, vfs.ErrIsDir) {
		t.Errorf("目录直链：%v", err)
	}
}

func TestOpenModeShareUnsupported(t *testing.T) {
	f := newFake(t, false)
	s, _ := openTest(t, f, nil)
	if _, err := s.CreateShare(context.Background(), []string{"/x"}, vfs.ShareOptions{}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("开放平台分享：%v", err)
	}
	q, err := s.Quota(context.Background())
	if err != nil || q.Total != 1000 {
		t.Errorf("开放平台容量 = %+v %v", q, err)
	}
}

func TestResourceDrive(t *testing.T) {
	f := newFake(t, true)
	s, _ := openTest(t, f, vfs.Config{"drive": driveResource})
	if d, err := s.drive(context.Background()); err != nil || d != fakeDrive2 {
		t.Errorf("资源库 drive = %q %v", d, err)
	}
}

func TestPartRetryAndExternalRename(t *testing.T) {
	f := newFake(t, false)
	s, _ := openTest(t, f, nil)
	ctx := context.Background()
	f.mu.Lock()
	f.failNextPut = 2
	f.mu.Unlock()
	if _, err := s.Put(ctx, "/r/a.txt", strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatalf("分片 503 后没有重试成功：%v", err)
	}
	// 别的客户端把文件改名：缓存里的旧路径必须失效。
	f.mu.Lock()
	for _, x := range f.files {
		if x.name == "a.txt" {
			x.name = "b.txt"
		}
	}
	f.mu.Unlock()
	if _, err := s.Stat(ctx, "/r/a.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("外部改名后旧路径仍可见：%v", err)
	}
	if e, err := s.Stat(ctx, "/r/b.txt"); err != nil || e.Size != 5 {
		t.Errorf("外部改名后新路径：%+v %v", e, err)
	}
}

// ---------- 扫码登录状态机 ----------

func TestWebQRAuthFlow(t *testing.T) {
	f := newFake(t, true)
	ctx := context.Background()
	sess, err := driver{}.StartAuth(ctx, vfs.Config{}, vfs.Deps{HTTPClient: f.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	cur := sess.Current()
	if cur.Kind != "qrcode" || cur.QRContent == "" || cur.Status != "waiting_scan" || cur.PollAfter <= 0 {
		t.Fatalf("初始步骤 %+v", cur)
	}
	f.mu.Lock()
	f.qrStatus = "NEW"
	f.mu.Unlock()
	if st, err := sess.Poll(ctx, nil); err != nil || st.Kind != "qrcode" || st.Status != "waiting_scan" {
		t.Fatalf("NEW: %+v %v", st, err)
	}
	f.mu.Lock()
	f.qrStatus = "SCANED"
	f.mu.Unlock()
	if st, _ := sess.Poll(ctx, nil); st.Kind != "qrcode" || st.Status != "scanned" {
		t.Fatalf("SCANED: %+v", st)
	}
	biz, _ := json.Marshal(map[string]any{"pds_login_result": map[string]any{"refreshToken": "rt-from-qr", "userId": "u9", "nickName": "柠檬"}})
	f.mu.Lock()
	f.qrStatus = "CONFIRMED"
	f.qrBizExt = base64.StdEncoding.EncodeToString(biz)
	f.mu.Unlock()
	st, _ := sess.Poll(ctx, nil)
	if st.Kind != "done" {
		t.Fatalf("CONFIRMED: %+v", st)
	}
	res := sess.Result()
	if res["refresh_token"] != "rt-from-qr" || res["user_id"] != "u9" || res["nickname"] != "柠檬" {
		t.Errorf("Result = %v", res)
	}
	// 结束后再 Poll 保持 done
	if st, _ := sess.Poll(ctx, nil); st.Kind != "done" {
		t.Errorf("done 之后 Poll = %+v", st)
	}

	for status, kind := range map[string]string{"EXPIRED": "expired", "CANCELED": "failed"} {
		sess, err := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeWeb}, vfs.Deps{HTTPClient: f.srv.Client()})
		if err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		f.qrStatus = status
		f.mu.Unlock()
		if st, _ := sess.Poll(ctx, nil); st.Kind != kind {
			t.Errorf("%s: kind=%s want %s", status, st.Kind, kind)
		}
		if sess.Result() != nil {
			t.Errorf("%s: 不应有结果", status)
		}
	}

	// 本地兜底过期
	sess2, _ := driver{}.StartAuth(ctx, vfs.Config{}, vfs.Deps{HTTPClient: f.srv.Client()})
	wa := sess2.(*webAuth)
	wa.step.ExpiresAt = time.Now().Add(-time.Second)
	if st, _ := sess2.Poll(ctx, nil); st.Kind != "expired" {
		t.Errorf("本地过期：%+v", st)
	}
}

func TestOpenQRAuthFlow(t *testing.T) {
	f := newFake(t, false)
	ctx := context.Background()
	if _, err := (driver{}).StartAuth(ctx, vfs.Config{"login_mode": modeOpen, "client_id": "cid", "client_secret": "bad"}, vfs.Deps{HTTPClient: f.srv.Client()}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("错误的 client_secret：%v", err)
	}
	if _, err := (driver{}).StartAuth(ctx, vfs.Config{"login_mode": modeOpen}, vfs.Deps{HTTPClient: f.srv.Client()}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("缺 client_id：%v", err)
	}
	sess, err := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeOpen, "client_id": "cid", "client_secret": "csecret"}, vfs.Deps{HTTPClient: f.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if c := sess.Current(); c.Kind != "qrcode" || !strings.HasSuffix(c.QRContent, "sid-1") {
		t.Fatalf("初始步骤 %+v", c)
	}
	steps := []struct{ status, kind, sub string }{
		{"WaitLogin", "qrcode", "waiting_scan"},
		{"ScanSuccess", "qrcode", "scanned"},
		{"LoginSuccess", "done", "confirmed"},
	}
	for _, s := range steps {
		f.mu.Lock()
		f.openStatus = s.status
		f.mu.Unlock()
		st, err := sess.Poll(ctx, nil)
		if err != nil || st.Kind != s.kind || st.Status != s.sub {
			t.Fatalf("%s: %+v %v", s.status, st, err)
		}
	}
	res := sess.Result()
	if res["refresh_token"] != f.refreshToken || res["user_id"] != fakeUser {
		t.Errorf("Result = %v", res)
	}
	sess2, _ := driver{}.StartAuth(ctx, vfs.Config{"login_mode": modeOpen, "client_id": "cid", "client_secret": "csecret"}, vfs.Deps{HTTPClient: f.srv.Client()})
	f.mu.Lock()
	f.openStatus = "QRCodeExpired"
	f.mu.Unlock()
	if st, _ := sess2.Poll(ctx, nil); st.Kind != "expired" {
		t.Errorf("过期：%+v", st)
	}
}

// ---------- secp256k1 ----------

func TestSecp256k1(t *testing.T) {
	one := strings.Repeat("0", 63) + "1"
	k, err := parseDeviceKey(one)
	if err != nil {
		t.Fatal(err)
	}
	if k.pubHex() != strings.ToLower("79BE667EF9DCBBAC55A06295CE870B07029BFCDB2DCE28D959F2815B16F81798483ADA7726A3C4655DA4FBFC0E1108A8FD17B448A68554199C47D08FFB10D4B8") {
		t.Errorf("私钥 1 的公钥不是基点：%s", k.pubHex())
	}
	// 私钥 3 的公钥（公开测试向量）
	three, _ := parseDeviceKey(strings.Repeat("0", 63) + "3")
	if !strings.HasPrefix(three.pubHex(), "f9308a019258c31049344f85f89d5229b531c845836f99b08601f113bce036f9") {
		t.Errorf("私钥 3 的公钥 X 不对：%s", three.pubHex())
	}
	h, err := newDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	k, _ = parseDeviceKey(h)
	msg := webSignAppID + ":dev:user:0"
	sig, err := k.sign(msg)
	if err != nil {
		t.Fatal(err)
	}
	if len(sig) != 130 {
		t.Fatalf("签名长度 %d", len(sig))
	}
	if !verifySig(k.pubHex(), msg, sig) {
		t.Errorf("签名校验失败")
	}
	if verifySig(k.pubHex(), msg+"x", sig) {
		t.Errorf("篡改消息后签名仍然通过")
	}
	sb, _ := hex.DecodeString(sig)
	if new(big.Int).SetBytes(sb[32:64]).Cmp(secpHalfN) > 0 {
		t.Errorf("s 不在低半区")
	}
	if _, err := parseDeviceKey("zz"); err == nil {
		t.Errorf("非法私钥应报错")
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]error{
		"NotFound.File":                 vfs.ErrNotExist,
		"AlreadyExist.File":             vfs.ErrExist,
		"QuotaExhausted.Drive":          vfs.ErrQuotaExceeded,
		"TooManyRequests":               vfs.ErrRateLimited,
		"ForbiddenNoPermission.File":    vfs.ErrPermission,
		"InvalidParameter.RefreshToken": vfs.ErrAuthExpired,
	}
	for code, want := range cases {
		if err := classify("x", "/p", &apiError{Status: 400, Code: code}); !errors.Is(err, want) {
			t.Errorf("%s → %v, want %v", code, err, want)
		}
	}
	if err := classify("x", "/p", &apiError{Status: 502}); !errors.Is(err, vfs.ErrUnavailable) {
		t.Errorf("502 → %v", err)
	}
	if m := sanitizeMsg("签名过期 https://bucket.example/obj?Signature=abc"); strings.Contains(m, "Signature") {
		t.Errorf("说明里带出了地址：%s", m)
	}
}

func TestRegistered(t *testing.T) {
	d, ok := vfs.Lookup("aliyundrive")
	if !ok {
		t.Fatal("未注册")
	}
	info := d.Info()
	secrets := strings.Join(info.SecretKeys(), ",")
	for _, k := range []string{"refresh_token", "client_secret", "device_key"} {
		if !strings.Contains(secrets, k) {
			t.Errorf("%s 不是 Secret 字段", k)
		}
	}
	if info.Auth == nil || info.Auth.ModeField != "login_mode" {
		t.Errorf("Auth = %+v", info.Auth)
	}
}
