package remote_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/lemuni"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/remote"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/transfer"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

const pw = "Correct-Horse-Battery-9"

// server 是进程内的一台真实 LemuniDrive 服务器（internal/api + 引擎 + memtest/memplain 存储）。
type server struct {
	env    *enginetest.Env
	au     *auth.Service
	ts     *httptest.Server
	user   *store.User
	secret string

	mu  sync.Mutex
	now time.Time // 服务器两步验证的时钟（每次登录前进 30 秒，避开「同一码不能重复使用」）
}

func newServer(t *testing.T) *server {
	t.Helper()
	ctx := context.Background()
	env := enginetest.New(t)
	dir := datadir.Dir{Root: env.Dir}
	if err := dir.Ensure(); err != nil {
		t.Fatal(err)
	}
	s := &server{env: env, now: time.Now()}
	au := auth.New(env.Store)
	au.SetClock(func() time.Time {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.now
	})
	s.au = au
	tm := transfer.New(transfer.Options{Engine: env.Engine})
	if err := tm.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tm.Close)
	srv := api.New(api.Options{Dir: dir, Store: env.Store, Engine: env.Engine, Auth: au, Tokens: tokens.New(env.Store), Audit: env.Audit,
		Tasks: tm, Home: env.Dir})
	s.ts = httptest.NewServer(srv.PublicHandler())
	t.Cleanup(s.ts.Close)

	u, err := au.CreateUser(ctx, "alice", pw, true)
	if err != nil {
		t.Fatal(err)
	}
	secret, _, err := au.BeginTOTP(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	s.user, s.secret = u, secret
	if _, err := au.ConfirmTOTP(ctx, u, nil, s.nextCode(), "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	env.Add(t, "data", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "plain", "memplain", map[string]any{"bucket": enginetest.UniqueBucket()})
	return s
}

// nextCode 把服务器时钟前进 30 秒并返回新时间步的两步验证码（避开「同一码不能重复使用」）。
func (s *server) nextCode() string {
	s.mu.Lock()
	s.now = s.now.Add(30 * time.Second)
	c := auth.CodeAt(s.secret, s.now)
	s.mu.Unlock()
	return c
}

// client 是本机一侧：独立的元数据库 + 引擎（注入 remote.Manager）。
type client struct {
	st  *store.Store
	eng *engine.Engine
	mgr *remote.Manager
}

func newClient(t *testing.T) *client {
	t.Helper()
	dir := t.TempDir()
	box, err := crypt.New(bytes.Repeat([]byte{9}, crypt.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), filepath.Join(dir, "client.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	c := &client{st: st}
	c.mgr = remote.New(remote.Options{Store: st, Engine: func() *engine.Engine { return c.eng }, StorageTTL: time.Second})
	eng, err := engine.New(engine.Options{Store: st, Audit: audit.New(st), SpoolDir: filepath.Join(dir, "spool"),
		CacheDir: filepath.Join(dir, "cache"), Remote: c.mgr})
	if err != nil {
		t.Fatal(err)
	}
	c.eng = eng
	t.Cleanup(func() {
		eng.Close()
		st.Close()
	})
	return c
}

func (c *client) add(t *testing.T, s *server) *store.Remote {
	t.Helper()
	rem, err := c.mgr.Add(context.Background(), api.RemoteInput{Name: "srv", URL: s.ts.URL + "/", Username: "alice", Password: pw,
		Code: s.nextCode(), ConfirmPlainHTTP: true})
	if err != nil {
		t.Fatalf("添加服务器：%v", err)
	}
	return rem
}

func codeOf(err error) string {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func TestAddRemoteValidation(t *testing.T) {
	s := newServer(t)
	c := newClient(t)
	ctx := context.Background()

	// 明文 http 不确认
	_, err := c.mgr.Add(ctx, api.RemoteInput{Name: "srv", URL: s.ts.URL, Username: "alice", Password: pw, Code: s.nextCode()})
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Detail["confirm_plain_http"] != true {
		t.Fatalf("明文 http 未确认应要求确认，得到 %v", err)
	}
	// 密码错误
	_, err = c.mgr.Add(ctx, api.RemoteInput{Name: "srv", URL: s.ts.URL, Username: "alice", Password: "wrong-password-123", Code: s.nextCode(), ConfirmPlainHTTP: true})
	if codeOf(err) != apierr.CodeBadCredentials {
		t.Fatalf("密码错误应为 bad_credentials，得到 %v", err)
	}
	// 验证码错误
	_, err = c.mgr.Add(ctx, api.RemoteInput{Name: "srv", URL: s.ts.URL, Username: "alice", Password: pw, Code: "000000", ConfirmPlainHTTP: true})
	if codeOf(err) != apierr.CodeBadCode {
		t.Fatalf("验证码错误应为 bad_code，得到 %v", err)
	}
	// 非法名字
	_, err = c.mgr.Add(ctx, api.RemoteInput{Name: "a/b", URL: s.ts.URL, Username: "alice", Password: pw, Code: s.nextCode(), ConfirmPlainHTTP: true})
	if err == nil {
		t.Fatal("非法名字应被拒绝")
	}
	rem := c.add(t, s)
	if rem.Status != "ok" || !rem.IsAdmin || rem.DeviceToken == "" || strings.HasSuffix(rem.URL, "/") {
		t.Fatalf("保存的服务器记录不对：%+v", rem)
	}
	// 设备令牌加密保存：JSON 不输出
	b, _ := json.Marshal(rem)
	if strings.Contains(string(b), "lmdv_") {
		t.Fatal("服务器记录的 JSON 里出现了设备令牌")
	}
	// 重名
	_, err = c.mgr.Add(ctx, api.RemoteInput{Name: "SRV", URL: s.ts.URL, Username: "alice", Password: pw, Code: s.nextCode(), ConfirmPlainHTTP: true})
	if codeOf(err) != apierr.CodeExists {
		t.Fatalf("重名应为 already_exists，得到 %v", err)
	}
	// 服务器的「登录设备」里应只有一个设备（重名失败前没有登录；失败的登录不留设备）
	devs, err := s.au.ListDeviceTokens(ctx, s.user.ID)
	if err != nil || len(devs) != 1 {
		t.Fatalf("服务器上的设备数 = %d（%v），want 1", len(devs), err)
	}
}

func TestConformance(t *testing.T) {
	s := newServer(t)
	c := newClient(t)
	ctx := context.Background()
	rem := c.add(t, s)
	list, err := c.mgr.Storages(ctx, rem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("服务器存储 = %+v", list)
	}
	for _, name := range []string{"data", "plain"} {
		t.Run(name, func(t *testing.T) {
			st, _, err := c.mgr.Open(ctx, rem.ID, strings.ToUpper(name))
			if err != nil {
				t.Fatal(err)
			}
			vfstest.Run(t, st, vfstest.Options{BigSize: 9 << 20})
		})
	}
}

func TestMultipartResume(t *testing.T) {
	s := newServer(t)
	c := newClient(t)
	ctx := context.Background()
	rem := c.add(t, s)
	st, _, err := c.mgr.Open(ctx, rem.ID, "data")
	if err != nil {
		t.Fatal(err)
	}
	mp := st.(vfs.MultipartPutter)
	data := make([]byte, 20<<20+123)
	_, _ = rand.Read(data)
	up, err := mp.CreateUpload(ctx, "/mp/big.bin", vfs.PutOptions{Size: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	ps := up.PartSize()
	if err := up.PutPart(ctx, 1, bytes.NewReader(data[:ps]), ps); err != nil {
		t.Fatal(err)
	}
	// 合并前看不到
	if _, err := st.Stat(ctx, "/mp/big.bin"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("合并前应看不到文件：%v", err)
	}
	// 模拟本机重启：按 ID 恢复
	up2, err := mp.ResumeUpload(ctx, "/mp/big.bin", up.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := up2.Completed(); len(got) != 1 || got[0] != 1 {
		t.Fatalf("已完成分片 = %v", got)
	}
	// 重复传第 1 片应直接跳过
	if err := up2.PutPart(ctx, 1, bytes.NewReader(data[:ps]), ps); err != nil {
		t.Fatal(err)
	}
	n := int((int64(len(data)) + ps - 1) / ps)
	for i := 2; i <= n; i++ {
		off := int64(i-1) * ps
		end := min(off+ps, int64(len(data)))
		if err := up2.PutPart(ctx, i, bytes.NewReader(data[off:end]), end-off); err != nil {
			t.Fatal(err)
		}
	}
	e, err := up2.Complete(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if e.Path != "/mp/big.bin" || e.Size != int64(len(data)) {
		t.Fatalf("合并后的条目 %+v", e)
	}
	rc, err := st.Open(ctx, "/mp/big.bin", vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, data) {
		t.Fatal("分片上传后内容不一致")
	}
	// 放弃的会话
	up3, err := mp.CreateUpload(ctx, "/mp/aborted.bin", vfs.PutOptions{Size: 10})
	if err != nil {
		t.Fatal(err)
	}
	if err := up3.Abort(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := mp.ResumeUpload(ctx, "/mp/aborted.bin", up3.ID()); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("放弃后的会话应不存在：%v", err)
	}
}

func TestNamespaceAndEngine(t *testing.T) {
	s := newServer(t)
	c := newClient(t)
	ctx := context.Background()
	c.add(t, s)
	owner := &engine.Principal{LocalOwner: true, Username: "owner", Source: engine.SourceLocal}

	root, err := c.eng.List(ctx, owner, "/", vfs.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(root.Items) != 1 || root.Items[0].Name != "srv" || root.Items[0].Kind != "remote" {
		t.Fatalf("根目录 = %+v", root.Items)
	}
	srv, err := c.eng.List(ctx, owner, "/srv", vfs.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(srv.Items) != 2 {
		t.Fatalf("/srv = %+v", srv.Items)
	}
	if _, err := c.eng.Write(ctx, owner, "/srv/data/docs/hello.txt", strings.NewReader("hello"), engine.WriteOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}
	// 服务器上确实写进了 data 存储
	if got := s.env.Get(t, "/data/docs/hello.txt"); got != "hello" {
		t.Fatalf("服务器上的内容 %q", got)
	}
	rc, _, err := c.eng.Open(ctx, owner, "/srv/data/docs/hello.txt", vfs.ReadOptions{Offset: 1, Length: 3})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "ell" {
		t.Fatalf("区间读 %q", b)
	}
	// 跨存储复制（本机引擎转为传输任务前，同一服务器存储内的复制走服务端 Copy）
	if _, _, err := c.eng.Copy(ctx, owner, "/srv/data/docs/hello.txt", "/srv/data/docs/copy.txt", engine.ConflictError); err != nil {
		t.Fatal(err)
	}
	if got := s.env.Get(t, "/data/docs/copy.txt"); got != "hello" {
		t.Fatalf("复制后服务器上的内容 %q", got)
	}
	h, err := c.eng.Hash(ctx, owner, "/srv/data/docs/hello.txt", vfs.HashSHA256)
	if err != nil || h != "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" {
		t.Fatalf("哈希 %q %v", h, err)
	}
	// 删除进服务器的回收站
	if err := c.eng.Delete(ctx, owner, "/srv/data/docs/copy.txt", false); err != nil {
		t.Fatal(err)
	}
	items, _, err := s.env.Engine.Trash().List(ctx, enginetest.Owner, "data", 100, "")
	if err != nil || len(items) != 1 || items[0].Path != "/data/docs/copy.txt" {
		t.Fatalf("服务器回收站 = %+v %v", items, err)
	}
	// 服务器上的存储变化（新增）在缓存过期后出现
	s.env.Add(t, "extra", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	time.Sleep(1100 * time.Millisecond)
	srv, err = c.eng.List(ctx, owner, "/srv", vfs.ListOptions{})
	if err != nil || len(srv.Items) != 3 {
		t.Fatalf("新增存储后 /srv = %+v %v", srv.Items, err)
	}
}

func TestRevokeAndRelogin(t *testing.T) {
	s := newServer(t)
	c := newClient(t)
	ctx := context.Background()
	rem := c.add(t, s)
	st, _, err := c.mgr.Open(ctx, rem.ID, "data")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.(vfs.Tester).Test(ctx); err != nil {
		t.Fatal(err)
	}
	// 服务器上吊销该账号的全部设备令牌
	if err := s.au.RevokeAll(ctx, s.user.ID); err != nil {
		t.Fatal(err)
	}
	_, err = st.Stat(ctx, "/")
	if !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("令牌吊销后应报 auth_expired，得到 %v", err)
	}
	if strings.Contains(err.Error(), "lmdv_") {
		t.Fatal("错误里出现了设备令牌")
	}
	got, _ := c.st.RemoteByID(ctx, rem.ID)
	if got.Status != "auth_expired" {
		t.Fatalf("服务器状态 = %q，want auth_expired", got.Status)
	}
	if _, err := c.mgr.Storages(ctx, rem.ID); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("失效后列存储应报 auth_expired：%v", err)
	}
	// 管理代理也给出 auth_expired（不能是会让本机界面跳回登录页的 401）
	w := httptest.NewRecorder()
	c.mgr.Proxy(w, httptest.NewRequest(http.MethodGet, "/api/v1/remotes/1/proxy/storages", nil), rem.ID, "/storages")
	if w.Code != http.StatusFailedDependency || !strings.Contains(w.Body.String(), "auth_expired") {
		t.Fatalf("代理 = %d %s", w.Code, w.Body.String())
	}

	// 重新登录
	if _, err := c.mgr.Login(ctx, rem.ID, pw, "000000"); codeOf(err) != apierr.CodeBadCode {
		t.Fatalf("错误验证码应为 bad_code：%v", err)
	}
	rem2, err := c.mgr.Login(ctx, rem.ID, pw, s.nextCode())
	if err != nil {
		t.Fatal(err)
	}
	if rem2.Status != "ok" || rem2.DeviceToken == rem.DeviceToken {
		t.Fatalf("重新登录后 %+v", rem2)
	}
	st2, _, err := c.mgr.Open(ctx, rem.ID, "data")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st2.Stat(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	// 删除服务器：服务器上的设备令牌被吊销
	if err := c.mgr.Remove(ctx, rem.ID); err != nil {
		t.Fatal(err)
	}
	if devs, _ := s.au.ListDeviceTokens(ctx, s.user.ID); len(devs) != 0 {
		t.Fatalf("删除服务器后设备令牌仍有效：%d 个", len(devs))
	}
	if _, err := c.st.RemoteByID(ctx, rem.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("记录应已删除：%v", err)
	}
}

func TestProxy(t *testing.T) {
	s := newServer(t)
	c := newClient(t)
	rem := c.add(t, s)
	s.env.Put(t, "/data/page.html", "<script>alert(1)</script>")

	// JSON 接口
	req := httptest.NewRequest(http.MethodGet, "/api/v1/remotes/1/proxy/storages", nil)
	req.Header.Set("Cookie", "lemuni_session=local-secret")
	req.Header.Set("X-Lemuni-CSRF", "local-csrf")
	w := httptest.NewRecorder()
	c.mgr.Proxy(w, req, rem.ID, "/storages")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"data"`) {
		t.Fatalf("代理 /storages = %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Set-Cookie") != "" || w.Header().Get("X-Lemuni-CSRF") != "" {
		t.Fatal("代理回传了服务器的会话头")
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("代理响应缺少隔离 CSP：%q", w.Header().Get("Content-Security-Policy"))
	}
	// HTML 文件不能以 HTML 在本机源里渲染
	w = httptest.NewRecorder()
	c.mgr.Proxy(w, httptest.NewRequest(http.MethodGet, "/api/v1/remotes/1/proxy/fs/content?path=/data/page.html", nil), rem.ID, "/fs/content")
	if w.Code != 200 || strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("预览 = %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Header().Get("Content-Security-Policy"))
	}
	// 写操作（带请求体）与错误透传
	w = httptest.NewRecorder()
	body := strings.NewReader(`{"path":"/data/newdir"}`)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/remotes/1/proxy/fs/mkdir", body)
	req.Header.Set("Content-Type", "application/json")
	c.mgr.Proxy(w, req, rem.ID, "/fs/mkdir")
	if w.Code != 200 {
		t.Fatalf("代理 mkdir = %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	c.mgr.Proxy(w, httptest.NewRequest(http.MethodGet, "/api/v1/remotes/1/proxy/fs/stat?path=/data/missing", nil), rem.ID, "/fs/stat")
	if w.Code != 404 || !strings.Contains(w.Body.String(), "not_found") {
		t.Fatalf("代理 404 = %d %s", w.Code, w.Body.String())
	}
	// 路径穿越被拒绝
	w = httptest.NewRecorder()
	c.mgr.Proxy(w, httptest.NewRequest(http.MethodGet, "/x", nil), rem.ID, "/../../etc")
	if w.Code != 400 {
		t.Fatalf("穿越路径 = %d", w.Code)
	}
}

func TestParseServerURL(t *testing.T) {
	ctx := context.Background()
	ok := []struct{ in, want string }{
		{"https://Drive.Example.com/", "https://drive.example.com"},
		{"https://drive.example.com:8443/lemuni/api/v1/", "https://drive.example.com:8443/lemuni"},
		{"https://[2001:db8::1]/", "https://[2001:db8::1]"},
	}
	for _, c := range ok {
		u, plain, err := remote.ParseServerURL(ctx, c.in, false)
		if err != nil || plain || u.String() != c.want {
			t.Errorf("%s => %v %v %v", c.in, u, plain, err)
		}
	}
	if u, plain, err := remote.ParseServerURL(ctx, "http://192.168.1.10:7800", true); err != nil || !plain || u.String() != "http://192.168.1.10:7800" {
		t.Errorf("私有网段明文 = %v %v %v", u, plain, err)
	}
	if _, _, err := remote.ParseServerURL(ctx, "http://100.101.102.103", true); err != nil {
		t.Errorf("Tailscale 网段明文应允许：%v", err)
	}
	bad := []string{
		"", "drive.example.com", "ftp://drive.example.com", "https://user:pass@drive.example.com",
		"https://drive.example.com/?a=1", "https://drive.example.com/#x", "http://8.8.8.8", "http://169.254.169.254",
		"https://169.254.169.254", "https://0x7f.1", "https://drive.example.com/a/../b",
	}
	for _, in := range bad {
		if _, _, err := remote.ParseServerURL(ctx, in, true); err == nil {
			t.Errorf("%q 应被拒绝", in)
		}
	}
}

func TestAPIErrorKinds(t *testing.T) {
	cases := map[string]error{
		"not_found": vfs.ErrNotExist, "already_exists": vfs.ErrExist, "unauthorized": vfs.ErrAuthExpired,
		"auth_expired": vfs.ErrAuthExpired, "rate_limited": vfs.ErrRateLimited, "size_mismatch": vfs.ErrSizeMismatch,
		"permission_denied": vfs.ErrPermission, "is_a_directory": vfs.ErrIsDir,
	}
	for code, want := range cases {
		e := remote.WrapError("op", "/p", &remote.APIError{Status: 400, Code: code, Message: "m"})
		if !errors.Is(e, want) || vfs.KindOf(e) != want {
			t.Errorf("%s => %v", code, e)
		}
	}
	if e := remote.WrapError("op", "/p", &remote.APIError{Status: 502, Code: "x"}); !errors.Is(e, vfs.ErrUnavailable) {
		t.Errorf("502 => %v", e)
	}
	ae := apierr.From(remote.WrapError("op", "/p", &remote.APIError{Status: 429, Code: "rate_limited", Message: "慢点", Retry: 7 * time.Second}))
	if ae.Code != apierr.CodeRateLimited || ae.RetryAfter != 7*time.Second {
		t.Errorf("限流 => %+v", ae)
	}
}

func TestPutLongerThanSize(t *testing.T) {
	s := newServer(t)
	c := newClient(t)
	ctx := context.Background()
	rem := c.add(t, s)
	st, _, err := c.mgr.Open(ctx, rem.ID, "data")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int64{0, 10, 3 << 20} {
		_, err := st.Put(ctx, "/long.bin", bytes.NewReader(make([]byte, n+5)), vfs.PutOptions{Size: n, Overwrite: true})
		if !errors.Is(err, vfs.ErrSizeMismatch) {
			t.Fatalf("size=%d 数据更长：want ErrSizeMismatch，得到 %v", n, err)
		}
		if _, err := st.Stat(ctx, "/long.bin"); !errors.Is(err, vfs.ErrNotExist) {
			t.Fatalf("size=%d 长度不符后留下了文件：%v", n, err)
		}
	}
	var last int64
	e, err := st.Put(ctx, "/ok.bin", bytes.NewReader(make([]byte, 1000)), vfs.PutOptions{Size: 1000, Progress: func(n int64) { last = n }})
	if err != nil || e.Size != 1000 || last != 1000 {
		t.Fatalf("正常写入 %+v %v progress=%d", e, err, last)
	}
}
