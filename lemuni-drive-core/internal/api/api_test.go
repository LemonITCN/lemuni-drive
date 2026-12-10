package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/transfer"
)

// fixture 是一套接口测试环境：真实元数据库 + 引擎（memtest 驱动）+ 认证 + 令牌 + 传输任务。
type fixture struct {
	t     *testing.T
	env   *enginetest.Env
	au    *auth.Service
	tok   *tokens.Service
	srv   *Server
	pub   *httptest.Server
	local *httptest.Server
	dir   datadir.Dir
}

const strongPW = "Correct-Horse-Battery-9"

func newFixture(t *testing.T) *fixture {
	t.Helper()
	env := enginetest.New(t)
	dir := datadir.Dir{Root: env.Dir}
	if err := dir.Ensure(); err != nil {
		t.Fatal(err)
	}
	au := auth.New(env.Store)
	tok := tokens.New(env.Store)
	tm := transfer.New(transfer.Options{Engine: env.Engine})
	if err := tm.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tm.Close)
	srv := New(Options{Dir: dir, Store: env.Store, Engine: env.Engine, Auth: au, Tokens: tok, Audit: env.Audit, Tasks: tm, Home: env.Dir})
	f := &fixture{t: t, env: env, au: au, tok: tok, srv: srv, dir: dir}
	f.pub = httptest.NewServer(srv.PublicHandler())
	f.local = httptest.NewServer(srv.LocalHandler())
	t.Cleanup(f.pub.Close)
	t.Cleanup(f.local.Close)
	return f
}

// client 是带 Cookie 与 CSRF 的浏览器模拟客户端。
type client struct {
	t    *testing.T
	base string
	hc   *http.Client
	csrf string
	auth string // Authorization 头
}

func (f *fixture) browser() *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: f.t, base: f.pub.URL, hc: &http.Client{Jar: jar}}
}

func (f *fixture) localClient() *client {
	return &client{t: f.t, base: f.local.URL, hc: &http.Client{}}
}

type resp struct {
	status int
	header http.Header
	body   []byte
}

func (r resp) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("解析响应失败：%v（%s）", err, r.body)
	}
}

func (r resp) code() string {
	var b struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(r.body, &b)
	return b.Error.Code
}

func (c *client) do(method, path string, body any, hdr map[string]string) resp {
	c.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	case string:
		rd = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		c.t.Fatal(err)
	}
	if c.csrf != "" && method != http.MethodGet {
		req.Header.Set(CSRFHeader, c.csrf)
	}
	if c.auth != "" {
		req.Header.Set("Authorization", c.auth)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := c.hc.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if v := res.Header.Get(CSRFHeader); v != "" {
		c.csrf = v
	}
	return resp{status: res.StatusCode, header: res.Header, body: b}
}

func (c *client) get(path string) resp            { return c.do(http.MethodGet, path, nil, nil) }
func (c *client) post(path string, body any) resp { return c.do(http.MethodPost, path, body, nil) }

func want(t *testing.T, r resp, status int, code string) {
	t.Helper()
	if r.status != status || (code != "" && r.code() != code) {
		t.Fatalf("期望 %d %s，实际 %d %s：%s", status, code, r.status, r.code(), r.body)
	}
}

// bindUser 新建账号并绑定两步验证，返回账号与密钥。
func (f *fixture) bindUser(name string, admin bool) (*store.User, string) {
	f.t.Helper()
	ctx := context.Background()
	u, err := f.au.CreateUser(ctx, name, strongPW, admin)
	if err != nil {
		f.t.Fatal(err)
	}
	secret, _, err := f.au.BeginTOTP(ctx, u)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.au.ConfirmTOTP(ctx, u, nil, auth.CodeAt(secret, time.Now()), "127.0.0.1"); err != nil {
		f.t.Fatal(err)
	}
	return u, secret
}

// sessionFor 直接为账号建立已完成登录的会话（权限矩阵测试用，跳过登录流程）。
func (f *fixture) sessionFor(u *store.User) *client {
	f.t.Helper()
	tok, sess, err := f.au.CreateSession(context.Background(), u, auth.StageDone, "127.0.0.1", "test")
	if err != nil {
		f.t.Fatal(err)
	}
	c := f.browser()
	pu, _ := url.Parse(f.pub.URL)
	c.hc.Jar.SetCookies(pu, []*http.Cookie{{Name: CookieName, Value: tok, Path: "/"}})
	c.csrf = sess.CSRF
	return c
}

// ---------- 初始化与登录 ----------

func TestSetupLoginTOTPFlow(t *testing.T) {
	f := newFixture(t)
	c := f.browser()

	var info infoResp
	r := c.get("/api/v1/info")
	want(t, r, 200, "")
	r.json(t, &info)
	if !info.NeedsSetup || info.LocalOwner || info.User != nil {
		t.Fatalf("初始化前的 info 不对：%+v", info)
	}
	want(t, c.get("/api/v1/storages"), 403, "setup_required")

	setupTok, err := auth.EnsureSetupToken(f.dir.SetupTokenPath())
	if err != nil {
		t.Fatal(err)
	}
	want(t, c.post("/api/v1/setup", map[string]any{"token": strings.Repeat("x", len(setupTok)), "username": "admin", "password": strongPW}), 403, "forbidden")
	r = c.post("/api/v1/setup", map[string]any{"token": setupTok, "username": "admin", "password": strongPW})
	want(t, r, 200, "")
	var lr struct {
		State string `json:"state"`
		CSRF  string `json:"csrf"`
	}
	r.json(t, &lr)
	if lr.State != auth.StateTOTPSetupRequired || lr.CSRF == "" {
		t.Fatalf("初始化结果不对：%s", r.body)
	}
	if strings.Contains(r.header.Get("Set-Cookie"), "Secure") {
		t.Fatal("回环明文连接不应设置 Secure")
	}
	if sc := r.header.Get("Set-Cookie"); !strings.Contains(sc, "HttpOnly") || !strings.Contains(sc, "SameSite=Strict") {
		t.Fatalf("会话 Cookie 属性不对：%s", sc)
	}
	// 初始化令牌只能用一次
	want(t, c.post("/api/v1/setup", map[string]any{"token": setupTok, "username": "admin2", "password": strongPW}), 409, "conflict")

	// 没绑定两步验证前不能访问其他接口
	want(t, c.get("/api/v1/storages"), 403, "totp_setup_required")
	// 写请求必须带 CSRF
	saved := c.csrf
	c.csrf = ""
	want(t, c.post("/api/v1/auth/totp/setup", nil), 403, "csrf_failed")
	c.csrf = saved
	r = c.post("/api/v1/auth/totp/setup", nil)
	want(t, r, 200, "")
	var ts struct {
		Secret string `json:"secret"`
		URI    string `json:"otpauth_uri"`
	}
	r.json(t, &ts)
	if ts.Secret == "" || !strings.HasPrefix(ts.URI, "otpauth://") {
		t.Fatalf("两步验证密钥不对：%s", r.body)
	}
	want(t, c.post("/api/v1/auth/totp/confirm", map[string]any{"code": "000000"}), 401, "bad_code")
	confirmAt := time.Now()
	r = c.post("/api/v1/auth/totp/confirm", map[string]any{"code": auth.CodeAt(ts.Secret, confirmAt)})
	want(t, r, 200, "")
	var conf struct {
		Codes []string `json:"recovery_codes"`
	}
	r.json(t, &conf)
	if len(conf.Codes) != 10 {
		t.Fatalf("恢复码数量不对：%d", len(conf.Codes))
	}
	want(t, c.get("/api/v1/storages"), 200, "")
	r = c.get("/api/v1/info")
	r.json(t, &info)
	if info.AuthState != "ok" || info.User == nil || info.User.Username != "admin" || info.CSRF == "" {
		t.Fatalf("登录后的 info 不对：%s", r.body)
	}
	// 安全响应头
	h := r.header
	if !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'self'") || h.Get("X-Frame-Options") != "DENY" ||
		h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("安全响应头缺失：%v", h)
	}

	// 登出后会话失效
	want(t, c.post("/api/v1/auth/logout", nil), 204, "")
	want(t, c.get("/api/v1/storages"), 401, "unauthorized")

	// 重新登录：密码错误统一回「用户名或密码错误」
	c2 := f.browser()
	want(t, c2.post("/api/v1/auth/login", map[string]any{"username": "admin", "password": "wrong-password-123"}), 401, "bad_credentials")
	want(t, c2.post("/api/v1/auth/login", map[string]any{"username": "nobody", "password": strongPW}), 401, "bad_credentials")
	r = c2.post("/api/v1/auth/login", map[string]any{"username": "admin", "password": strongPW})
	want(t, r, 200, "")
	r.json(t, &lr)
	if lr.State != auth.StateTOTPRequired {
		t.Fatalf("应要求两步验证：%s", r.body)
	}
	want(t, c2.get("/api/v1/storages"), 401, "totp_required")
	// 同一时间步的验证码不能重复使用（绑定时已用过）
	want(t, c2.post("/api/v1/auth/totp", map[string]any{"code": auth.CodeAt(ts.Secret, confirmAt)}), 401, "bad_code")
	r = c2.post("/api/v1/auth/totp", map[string]any{"recovery_code": conf.Codes[0]})
	want(t, r, 200, "")
	want(t, c2.get("/api/v1/me"), 200, "")
	// 恢复码只能用一次
	c3 := f.browser()
	want(t, c3.post("/api/v1/auth/login", map[string]any{"username": "admin", "password": strongPW}), 200, "")
	want(t, c3.post("/api/v1/auth/totp", map[string]any{"recovery_code": conf.Codes[0]}), 401, "bad_code")
}

func TestLoginRateLimitAndLock(t *testing.T) {
	f := newFixture(t)
	f.bindUser("alice", true)
	c := f.browser()
	for i := 0; i < 5; i++ {
		want(t, c.post("/api/v1/auth/login", map[string]any{"username": "alice", "password": "wrong-password-123"}), 401, "bad_credentials")
	}
	// 锁定后密码正确也只回「用户名或密码错误」
	want(t, c.post("/api/v1/auth/login", map[string]any{"username": "alice", "password": strongPW}), 401, "bad_credentials")
	u, _ := f.env.Store.UserByName(context.Background(), "alice")
	if u.LockedUntil.Before(time.Now()) {
		t.Fatal("连续失败 5 次后账号应被锁定")
	}
	// 每 IP 每分钟 10 次
	var last resp
	for i := 0; i < 6; i++ {
		last = c.post("/api/v1/auth/login", map[string]any{"username": "bob", "password": "wrong-password-123"})
	}
	want(t, last, 429, "rate_limited")
	if last.header.Get("Retry-After") == "" {
		t.Fatal("限速响应缺少 Retry-After")
	}
}

func TestCSRFOriginAndDeviceToken(t *testing.T) {
	f := newFixture(t)
	u, secret := f.bindUser("admin", true)
	c := f.sessionFor(u)
	want(t, c.do(http.MethodPost, "/api/v1/fs/mkdir", map[string]any{"path": "/x"}, map[string]string{"Origin": "https://evil.example"}), 403, "csrf_failed")
	want(t, c.do(http.MethodPost, "/api/v1/fs/mkdir", map[string]any{"path": "/x"}, map[string]string{CSRFHeader: "bad"}), 403, "csrf_failed")

	// 设备令牌登录：一次提交用户名、密码、验证码
	d := &client{t: t, base: f.pub.URL, hc: &http.Client{}}
	want(t, d.post("/api/v1/auth/device", map[string]any{"username": "admin", "password": strongPW, "code": "123456"}), 401, "bad_code")
	r := d.post("/api/v1/auth/device", map[string]any{"username": "admin", "password": strongPW,
		"code": auth.CodeAt(secret, time.Now().Add(30*time.Second)), "device": map[string]any{"name": "笔记本", "platform": "macos"}})
	want(t, r, 200, "")
	var dr struct {
		Token string `json:"token"`
	}
	r.json(t, &dr)
	if !strings.HasPrefix(dr.Token, auth.DeviceTokenPrefix) {
		t.Fatalf("设备令牌格式不对：%s", r.body)
	}
	d.auth = "Bearer " + dr.Token
	// 设备令牌不需要 CSRF
	want(t, d.get("/api/v1/me"), 200, "")
	want(t, d.get("/api/v1/storages"), 200, "")
	// 登录设备列表里有它
	var sl page[sessionView]
	d.get("/api/v1/me/sessions").json(t, &sl)
	found := false
	for _, s := range sl.Items {
		if s.Kind == "device" && s.Current {
			found = true
		}
	}
	if !found {
		t.Fatalf("登录设备里没有当前设备：%+v", sl.Items)
	}
	// MCP 令牌不能调用管理接口
	plain, _, err := f.tok.Create(context.Background(), u.ID, tokens.CreateInput{Name: "ai", Scope: engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermRead}}}})
	if err != nil {
		t.Fatal(err)
	}
	m := &client{t: t, base: f.pub.URL, hc: &http.Client{}, auth: "Bearer " + plain}
	want(t, m.get("/api/v1/storages"), 401, "unauthorized")
	// 登出设备令牌后失效
	want(t, d.post("/api/v1/auth/logout", nil), 204, "")
	want(t, d.get("/api/v1/me"), 401, "unauthorized")
}

// ---------- 权限矩阵 ----------

func TestPermissionMatrix(t *testing.T) {
	f := newFixture(t)
	f.env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Put(t, "/s1/pub/a.txt", "hello")
	f.env.Put(t, "/s1/secret/b.txt", "top")
	admin, _ := f.bindUser("admin", true)
	bob, _ := f.bindUser("bob", false)
	f.env.Grant(t, bob.ID, "s1", "/pub", "read")

	a := f.sessionFor(admin)
	b := f.sessionFor(bob)

	// 普通账号只看到通往授权路径的部分
	var lr page[engine.Entry]
	r := b.get("/api/v1/fs/list?path=/s1")
	want(t, r, 200, "")
	r.json(t, &lr)
	if len(lr.Items) != 1 || lr.Items[0].Name != "pub" {
		t.Fatalf("普通账号看到了不该看到的条目：%s", r.body)
	}
	want(t, b.get("/api/v1/fs/content?path=/s1/pub/a.txt"), 200, "")
	want(t, b.get("/api/v1/fs/content?path=/s1/secret/b.txt"), 404, "not_found")
	want(t, b.do(http.MethodPut, "/api/v1/fs/content?path=/s1/pub/new.txt", "x", nil), 403, "permission_denied")
	want(t, b.post("/api/v1/fs/delete", map[string]any{"path": "/s1/pub/a.txt"}), 403, "permission_denied")
	// 管理员接口
	for _, p := range []string{"/api/v1/admin/users", "/api/v1/admin/audit", "/api/v1/settings", "/api/v1/mounts", "/api/v1/remotes"} {
		want(t, b.get(p), 403, "forbidden")
	}
	want(t, a.get("/api/v1/admin/users"), 200, "")
	// 本机所有者专用
	want(t, a.post("/api/v1/daemon/stop", nil), 403, "forbidden")

	// 敏感操作需要重新验证身份：会话建立 10 分钟内视为已验证，过期后要求重新验证
	want(t, a.do(http.MethodPut, "/api/v1/admin/users/"+strconv.FormatInt(bob.ID, 10)+"/grants",
		map[string]any{"items": []map[string]any{{"path": "/s1/pub", "perm": "write"}}}, nil), 200, "")
	want(t, b.do(http.MethodPut, "/api/v1/fs/content?path=/s1/pub/new.txt", "x", nil), 200, "")
	// 回到过去：把会话的重新验证时间设为 1 小时前
	sessKey := ""
	var sl page[sessionView]
	a.get("/api/v1/me/sessions").json(t, &sl)
	for _, s := range sl.Items {
		if s.Current {
			sessKey = s.ID
		}
	}
	if sessKey == "" {
		t.Fatal("找不到当前会话")
	}
	if _, err := f.env.Store.Exec(context.Background(), `UPDATE sessions SET reauth_at = ?`, time.Now().Add(-time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	want(t, a.post("/api/v1/me/tokens", map[string]any{"name": "t", "scope": map[string]any{"storages": []any{}}}), 403, "reauth_required")
	want(t, a.post("/api/v1/auth/reauth", map[string]any{"password": "bad-password-123"}), 401, "bad_credentials")
	want(t, a.post("/api/v1/auth/reauth", map[string]any{"password": strongPW}), 200, "")
	r = a.post("/api/v1/me/tokens", map[string]any{"name": "t", "scope": map[string]any{"storages": []any{map[string]any{"path": "/s1", "perm": "read"}}}})
	want(t, r, 201, "")
	var created struct {
		Token string    `json:"token"`
		Item  tokenView `json:"item"`
	}
	r.json(t, &created)
	if !strings.HasPrefix(created.Token, tokens.Prefix) || created.Item.Scope.Storages[0].Perm != engine.PermRead {
		t.Fatalf("创建令牌结果不对：%s", r.body)
	}
	if !strings.Contains(string(r.body), `"perm":"read"`) {
		t.Fatalf("权限应以名字序列化：%s", r.body)
	}
	// 普通账号不能给令牌授予本机路径
	if _, err := f.env.Store.Exec(context.Background(), `UPDATE sessions SET reauth_at = ?`, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	want(t, b.post("/api/v1/me/tokens", map[string]any{"name": "h", "scope": map[string]any{"storages": []any{}, "host_paths": []any{map[string]any{"path": f.env.Dir, "perm": "read"}}}}), 403, "forbidden")
	want(t, b.get("/api/v1/host/list?path="+url.QueryEscape(f.env.Dir)), 403, "forbidden")
	want(t, a.get("/api/v1/host/list?path="+url.QueryEscape(f.env.Dir)), 200, "")

	// 踢掉自己的另一个登录会话
	other := f.sessionFor(admin)
	a.get("/api/v1/me/sessions").json(t, &sl)
	kick := ""
	for _, s := range sl.Items {
		if !s.Current && s.Kind == "web" {
			kick = s.ID
		}
	}
	want(t, a.do(http.MethodDelete, "/api/v1/me/sessions/"+url.PathEscape(kick), nil, nil), 204, "")
	want(t, other.get("/api/v1/me"), 401, "unauthorized")

	// 不能删光管理员
	want(t, a.do(http.MethodDelete, "/api/v1/admin/users/"+strconv.FormatInt(admin.ID, 10), nil, nil), 403, "forbidden")
}

// ---------- 文件内容 ----------

func TestContentRangeAndPreview(t *testing.T) {
	f := newFixture(t)
	f.env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	c := f.localClient()
	want(t, c.do(http.MethodPut, "/api/v1/fs/content?path=/s1/a.txt", "0123456789", nil), 200, "")
	want(t, c.do(http.MethodPut, "/api/v1/fs/content?path=/s1/a.txt", "x", nil), 409, "already_exists")
	want(t, c.do(http.MethodPut, "/api/v1/fs/content?path=/s1/a.txt&conflict=overwrite", "0123456789", nil), 200, "")

	r := c.get("/api/v1/fs/content?path=/s1/a.txt")
	want(t, r, 200, "")
	if string(r.body) != "0123456789" || r.header.Get("Accept-Ranges") != "bytes" {
		t.Fatalf("下载内容不对：%q", r.body)
	}
	if !strings.Contains(r.header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("预览应带 sandbox：%v", r.header)
	}
	r = c.do(http.MethodGet, "/api/v1/fs/content?path=/s1/a.txt", nil, map[string]string{"Range": "bytes=2-5"})
	want(t, r, 206, "")
	if string(r.body) != "2345" || r.header.Get("Content-Range") != "bytes 2-5/10" {
		t.Fatalf("区间读取不对：%q %s", r.body, r.header.Get("Content-Range"))
	}
	r = c.do(http.MethodGet, "/api/v1/fs/content?path=/s1/a.txt", nil, map[string]string{"Range": "bytes=-3"})
	want(t, r, 206, "")
	if string(r.body) != "789" {
		t.Fatalf("后缀区间不对：%q", r.body)
	}
	want(t, c.do(http.MethodGet, "/api/v1/fs/content?path=/s1/a.txt", nil, map[string]string{"Range": "bytes=20-"}), 416, "")

	r = c.get("/api/v1/fs/content?path=/s1/a.txt&download=1")
	if !strings.HasPrefix(r.header.Get("Content-Disposition"), "attachment") || r.header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("附件下载头不对：%v", r.header)
	}

	// HTML 永远不以文档方式内联渲染
	want(t, c.do(http.MethodPut, "/api/v1/fs/content?path=/s1/x.html", "<script>alert(1)</script>", nil), 200, "")
	r = c.get("/api/v1/fs/content?path=/s1/x.html")
	if !strings.HasPrefix(r.header.Get("Content-Type"), "text/plain") || !strings.Contains(r.header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("HTML 预览的响应头不安全：%v", r.header)
	}
	// 非 ASCII 文件名的附件头
	want(t, c.do(http.MethodPut, "/api/v1/fs/content?path=/s1/"+url.PathEscape("报告 1.txt"), "x", nil), 200, "")
	r = c.get("/api/v1/fs/content?path=" + url.QueryEscape("/s1/报告 1.txt") + "&download=1")
	if cd := r.header.Get("Content-Disposition"); !strings.Contains(cd, "filename*=utf-8''") {
		t.Fatalf("非 ASCII 文件名编码不对：%s", cd)
	}

	// 其他文件操作
	want(t, c.post("/api/v1/fs/mkdir", map[string]any{"path": "/s1/d"}), 200, "")
	want(t, c.post("/api/v1/fs/edit", map[string]any{"path": "/s1/a.txt", "old_text": "345", "new_text": "-"}), 200, "")
	want(t, c.post("/api/v1/fs/append", map[string]any{"path": "/s1/a.txt", "text": "!"}), 200, "")
	if got := f.env.Get(t, "/s1/a.txt"); got != "012-6789!" {
		t.Fatalf("编辑 / 追加结果不对：%q", got)
	}
	r = c.post("/api/v1/fs/copy", map[string]any{"src": "/s1/a.txt", "dst": "/s1/d/a.txt"})
	want(t, r, 200, "")
	var hr struct {
		Hash string `json:"hash"`
	}
	c.get("/api/v1/fs/hash?path=/s1/d/a.txt&algo=sha256").json(t, &hr)
	if len(hr.Hash) != 64 {
		t.Fatalf("哈希不对：%+v", hr)
	}
	want(t, c.post("/api/v1/fs/delete", map[string]any{"path": "/s1/d/a.txt"}), 204, "")
	var tr page[engine.TrashItem]
	c.get("/api/v1/trash").json(t, &tr)
	if len(tr.Items) != 1 {
		t.Fatalf("删除应进回收站：%+v", tr.Items)
	}
	want(t, c.post("/api/v1/trash/"+tr.Items[0].ID+"/restore", nil), 200, "")
	var fr page[engine.Entry]
	c.get("/api/v1/fs/find?path=/s1&name=*.txt").json(t, &fr)
	if len(fr.Items) < 3 {
		t.Fatalf("查找结果不对：%+v", fr.Items)
	}
}

func TestResumableUpload(t *testing.T) {
	f := newFixture(t)
	f.env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	c := f.localClient()
	data := bytes.Repeat([]byte("abcdefghij"), 1000) // 10000 字节
	r := c.post("/api/v1/uploads", map[string]any{"path": "/s1/big.bin", "size": len(data)})
	want(t, r, 201, "")
	var up uploadView
	r.json(t, &up)
	if up.ID == "" || up.Offset != 0 {
		t.Fatalf("上传会话不对：%s", r.body)
	}
	want(t, c.do(http.MethodPut, "/api/v1/uploads/"+up.ID+"?offset=0", data[:4000], nil), 200, "")
	// 偏移不对时返回服务端当前偏移
	r = c.do(http.MethodPut, "/api/v1/uploads/"+up.ID+"?offset=0", data[:10], nil)
	want(t, r, 409, "conflict")
	var eb struct {
		Error struct {
			Detail map[string]any `json:"detail"`
		} `json:"error"`
	}
	r.json(t, &eb)
	if eb.Error.Detail["offset"] != float64(4000) {
		t.Fatalf("偏移提示不对：%s", r.body)
	}
	// 未传完不能完成
	want(t, c.post("/api/v1/uploads/"+up.ID+"/complete", nil), 409, "conflict")
	// 超出声明大小
	want(t, c.do(http.MethodPut, "/api/v1/uploads/"+up.ID+"?offset=4000", append(append([]byte{}, data[4000:]...), 'x'), nil), 400, "size_mismatch")
	want(t, c.do(http.MethodPut, "/api/v1/uploads/"+up.ID+"?offset=4000", data[4000:], nil), 200, "")
	c.get("/api/v1/uploads/"+up.ID).json(t, &up)
	if up.Offset != int64(len(data)) {
		t.Fatalf("已接收字节数不对：%+v", up)
	}
	r = c.post("/api/v1/uploads/"+up.ID+"/complete", nil)
	want(t, r, 200, "")
	if got := f.env.Get(t, "/s1/big.bin"); got != string(data) {
		t.Fatal("续传上传的内容不一致")
	}
	want(t, c.get("/api/v1/uploads/"+up.ID), 404, "not_found")

	// 别人的上传会话看不到
	r = c.post("/api/v1/uploads", map[string]any{"path": "/s1/x.bin", "size": 3})
	r.json(t, &up)
	u, _ := f.bindUser("admin", true)
	a := f.sessionFor(u)
	want(t, a.get("/api/v1/uploads/"+up.ID), 404, "not_found")
}

func TestEventsSSE(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, f.local.URL+"/api/v1/events", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("事件流类型不对：%s", ct)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		f.env.Engine.Events().Publish(engine.Event{Type: "task.progress", Data: map[string]any{"id": "t1"}})
	}()
	sc := bufio.NewScanner(res.Body)
	var gotEvent, gotData bool
	for sc.Scan() {
		line := sc.Text()
		if line == "event: task.progress" {
			gotEvent = true
		}
		if gotEvent && strings.HasPrefix(line, "data: ") && strings.Contains(line, `"t1"`) {
			gotData = true
			break
		}
	}
	if !gotData {
		t.Fatal("没有收到事件")
	}
}

// ---------- Web 端的网络规则 ----------

func serve(h http.Handler, method, target, remote string, hdr map[string]string) (rec *httptest.ResponseRecorder, aborted bool) {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = remote
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	rec = httptest.NewRecorder()
	defer func() {
		if v := recover(); v != nil {
			if v != http.ErrAbortHandler {
				panic(v)
			}
			aborted = true
		}
	}()
	h.ServeHTTP(rec, req)
	return rec, false
}

func TestExposureRules(t *testing.T) {
	f := newFixture(t)
	h := f.srv.PublicHandler()

	// 默认：非回环来源的明文请求直接断开
	if _, ab := serve(h, "GET", "http://1.2.3.4:7800/healthz", "203.0.113.9:5555", nil); !ab {
		t.Fatal("公网明文请求应被断开")
	}
	// 回环直连可以
	if rec, ab := serve(h, "GET", "http://127.0.0.1:7800/healthz", "127.0.0.1:5555", nil); ab || rec.Body.String() != "ok" {
		t.Fatal("回环请求应该可以访问")
	}
	// 回环直连但 Host 是外部域名（DNS 重绑定）被拒绝
	if rec, _ := serve(h, "GET", "http://evil.example/api/v1/info", "127.0.0.1:5555", map[string]string{"Host": "evil.example"}); rec.Code != 403 {
		t.Fatalf("DNS 重绑定应被拒绝：%d", rec.Code)
	}

	// 允许明文 + 只允许私有网段
	f.srv.SetExposure(Exposure{AllowPlainHTTP: true, PrivateOnly: true})
	if _, ab := serve(h, "GET", "http://nas:7800/healthz", "192.168.1.20:5555", map[string]string{"Host": "nas:7800"}); ab {
		t.Fatal("私有网段应可以访问")
	}
	if _, ab := serve(h, "GET", "http://nas:7800/healthz", "203.0.113.9:5555", map[string]string{"Host": "nas:7800"}); !ab {
		t.Fatal("公网来源应被断开")
	}

	// 反向代理：只信任受信任代理传来的转发头
	pu, _ := url.Parse("https://drive.example.com")
	f.srv.SetExposure(Exposure{PublicURL: pu, TrustedProxies: mustPrefixes(t, "10.0.0.1")})
	rec, ab := serve(h, "GET", "http://x/api/v1/info", "10.0.0.1:443", map[string]string{"Host": "drive.example.com",
		"X-Forwarded-For": "198.51.100.7", "X-Forwarded-Proto": "https"})
	if ab || rec.Code != 200 {
		t.Fatalf("经受信任代理的 HTTPS 请求应可以访问：%d", rec.Code)
	}
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Fatal("经 HTTPS 时应带 HSTS")
	}
	// Host 与对外地址不一致
	if rec, _ := serve(h, "GET", "http://x/api/v1/info", "10.0.0.1:443", map[string]string{"Host": "other.example.com", "X-Forwarded-Proto": "https"}); rec.Code != 403 {
		t.Fatalf("Host 不一致应被拒绝：%d", rec.Code)
	}
	// 经代理但不是 HTTPS：拒绝登录
	rec, _ = serve(h, "POST", "http://x/api/v1/auth/login", "10.0.0.1:443", map[string]string{"Host": "drive.example.com", "X-Forwarded-Proto": "http"})
	if rec.Code != 403 {
		t.Fatalf("非 HTTPS 登录应被拒绝：%d %s", rec.Code, rec.Body)
	}
	// 非代理来源伪造转发头无效
	if _, ab := serve(h, "GET", "http://x/healthz", "203.0.113.9:5555", map[string]string{"Host": "drive.example.com", "X-Forwarded-Proto": "https"}); !ab {
		t.Fatal("非代理来源伪造 X-Forwarded-Proto 不应被信任")
	}
}

func TestRealIPFromXFF(t *testing.T) {
	exp := &Exposure{TrustedProxies: mustPrefixes(t, "10.0.0.0/8")}
	peer := mustAddr(t, "10.0.0.1")
	got := realIPFromXFF([]string{"1.1.1.1, 2.2.2.2, 10.0.0.5"}, exp, peer)
	if got.String() != "2.2.2.2" {
		t.Fatalf("应取最右边的非代理地址，实际 %s", got)
	}
	got = realIPFromXFF(nil, exp, peer)
	if got != peer {
		t.Fatal("没有转发头时应取对端地址")
	}
}

// ---------- MCP ----------

func TestMCPIdentity(t *testing.T) {
	f := newFixture(t)
	f.srv.SetMCP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := MCPFrom(r.Context())
		_ = json.NewEncoder(w).Encode(map[string]any{"source": m.Principal.Source, "local": m.Local, "token": m.Token != nil,
			"owner": m.Principal.LocalOwner, "host": len(m.Principal.Token.HostPaths)})
	}))
	// Web 端（未初始化）先要求初始化
	pc := &client{t: t, base: f.pub.URL, hc: &http.Client{}}
	want(t, pc.post("/mcp", "{}"), 403, "setup_required")
	f.bindUser("admin", true)
	u, _ := f.bindUser("bob", false)
	want(t, pc.post("/mcp", "{}"), 401, "unauthorized")
	// 设备令牌、浏览器会话都不行
	pc.auth = "Bearer " + auth.DeviceTokenPrefix + strings.Repeat("a", 43)
	want(t, pc.post("/mcp", "{}"), 401, "unauthorized")
	// 普通账号的令牌即使带了本机路径也不生效
	plain, _, err := f.tok.Create(context.Background(), u.ID, tokens.CreateInput{Name: "ai", Scope: engine.TokenScope{
		Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermRead}}, HostPaths: []engine.PathGrant{{Path: f.env.Dir, Perm: engine.PermRead}}}})
	if err != nil {
		t.Fatal(err)
	}
	pc.auth = "Bearer " + plain
	r := pc.post("/mcp", "{}")
	want(t, r, 200, "")
	var m map[string]any
	r.json(t, &m)
	if m["source"] != "mcp" || m["token"] != true || m["owner"] != false || m["host"] != float64(0) {
		t.Fatalf("MCP 身份不对：%s", r.body)
	}
	// 跨站浏览器请求
	want(t, pc.do(http.MethodPost, "/mcp", "{}", map[string]string{"Origin": "https://evil.example"}), 403, "forbidden")
	// 吊销后立即失效
	list, _ := f.tok.List(context.Background(), u.ID, false)
	_ = f.tok.Revoke(context.Background(), u.ID, list[0].ID)
	want(t, pc.post("/mcp", "{}"), 401, "unauthorized")

	// 本机通道：没有令牌时为本机所有者 + 本机默认 AI 权限
	lc := f.localClient()
	r = lc.post("/mcp", "{}")
	want(t, r, 200, "")
	r.json(t, &m)
	if m["source"] != "mcp" || m["local"] != true || m["owner"] != true || m["token"] != false {
		t.Fatalf("本机 MCP 身份不对：%s", r.body)
	}
}

// ---------- 本机控制通道 ----------

func TestLocalOwnerAndSetupViaLocal(t *testing.T) {
	f := newFixture(t)
	c := f.localClient()
	var info infoResp
	c.get("/api/v1/info").json(t, &info)
	if !info.LocalOwner || info.AuthState != "ok" || !info.NeedsSetup {
		t.Fatalf("本机 info 不对：%+v", info)
	}
	// 本机初始化不需要令牌，直接返回两步验证密钥
	r := c.post("/api/v1/setup", map[string]any{"username": "admin", "password": strongPW})
	want(t, r, 200, "")
	var sr struct {
		UserID int64  `json:"user_id"`
		Secret string `json:"secret"`
	}
	r.json(t, &sr)
	r = c.post("/api/v1/setup/confirm", map[string]any{"user_id": sr.UserID, "code": auth.CodeAt(sr.Secret, time.Now())})
	want(t, r, 200, "")
	// Web 端上不能调用 setup/confirm
	b := f.browser()
	want(t, b.post("/api/v1/setup/confirm", map[string]any{"user_id": sr.UserID, "code": "123456"}), 403, "")
	// 本机所有者可以调用管理员接口与本机专用接口
	want(t, c.get("/api/v1/admin/users"), 200, "")
	want(t, c.get("/api/v1/settings"), 200, "")
	r = c.do(http.MethodPatch, "/api/v1/settings", map[string]any{"trash_retention_days": 7, "local_allowed_roots": []string{"relative"}}, nil)
	want(t, r, 400, "bad_request")
	r = c.do(http.MethodPatch, "/api/v1/settings", map[string]any{"trash_retention_days": 7}, nil)
	want(t, r, 200, "")
	var st Settings
	r.json(t, &st)
	if st.TrashRetentionDays == nil || *st.TrashRetentionDays != 7 {
		t.Fatalf("设置没有保存：%s", r.body)
	}
	want(t, c.get("/api/v1/server"), 501, "not_supported")
	want(t, c.get("/api/v1/nope"), 404, "not_found")
}

// 管理员要求「先改密码」的账号：改密码前除查看自己、改密码、登录相关外一律拒绝（服务端强制）。
func TestMustChangePasswordEnforced(t *testing.T) {
	f := newFixture(t)
	f.env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.bindUser("admin", true)
	bob, _ := f.bindUser("bob", false)
	f.env.Grant(t, bob.ID, "s1", "/", "read")
	b := f.sessionFor(bob)
	if _, err := f.env.Store.Exec(context.Background(), `UPDATE users SET must_change_password = 1 WHERE id = ?`, bob.ID); err != nil {
		t.Fatal(err)
	}
	want(t, b.get("/api/v1/fs/list?path=/s1"), 403, "password_change_required")
	want(t, b.post("/api/v1/me/tokens", map[string]any{"name": "t", "scope": map[string]any{"storages": []any{}}}), 403, "password_change_required")
	want(t, b.get("/api/v1/me"), 200, "")
	want(t, b.get("/api/v1/info"), 200, "")
	const newPW = "Another-Strong-Pass-2026!"
	want(t, b.do(http.MethodPatch, "/api/v1/me", map[string]any{"current_password": strongPW, "new_password": newPW}, nil), 200, "")
	want(t, b.get("/api/v1/fs/list?path=/s1"), 200, "")
}
