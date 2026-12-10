package oauth_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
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

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/mcpserver"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/oauth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/transfer"
)

const strongPW = "Correct-Horse-Battery-9"

type fx struct {
	t    *testing.T
	env  *enginetest.Env
	au   *auth.Service
	tok  *tokens.Service
	svc  *oauth.Service
	pub  *httptest.Server
	base string
}

func setup(t *testing.T) *fx {
	t.Helper()
	env := enginetest.New(t)
	dir := datadir.Dir{Root: env.Dir}
	if err := dir.Ensure(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	au := auth.New(env.Store)
	tok := tokens.New(env.Store)
	tm := transfer.New(transfer.Options{Engine: env.Engine})
	if err := tm.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tm.Close)
	svc := oauth.New(oauth.Options{Store: env.Store, Tokens: tok})
	h := mcpserver.Handler(mcpserver.Config{Engine: env.Engine, Tasks: tm, Store: env.Store, Home: env.Dir})
	srv := api.New(api.Options{Dir: dir, Store: env.Store, Engine: env.Engine, Auth: au, Tokens: tok, Audit: env.Audit, Tasks: tm,
		MCP: h, OAuth: svc, OAuthBearer: svc.Bearer, Home: env.Dir})
	x := &fx{t: t, env: env, au: au, tok: tok, svc: svc}
	x.pub = httptest.NewServer(srv.PublicHandler())
	t.Cleanup(x.pub.Close)
	x.base = x.pub.URL
	env.User(t, "admin", true) // 已有管理员：Web 端不再处于初始化状态
	env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "s2", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	return x
}

// ---------- 浏览器（会话 + CSRF） ----------

type browser struct {
	t    *testing.T
	base string
	hc   *http.Client
	csrf string
}

type resp struct {
	status int
	header http.Header
	body   []byte
}

func (r resp) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.body, &m); err != nil {
		t.Fatalf("解析响应失败：%v（%s）", err, r.body)
	}
	return m
}

func (b *browser) post(path string, body any) resp {
	b.t.Helper()
	j, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, b.base+path, bytes.NewReader(j))
	req.Header.Set("Content-Type", "application/json")
	if b.csrf != "" {
		req.Header.Set(api.CSRFHeader, b.csrf)
	}
	return b.send(req)
}

func (b *browser) do(method, path string) resp {
	b.t.Helper()
	req, _ := http.NewRequest(method, b.base+path, nil)
	if b.csrf != "" && method != http.MethodGet {
		req.Header.Set(api.CSRFHeader, b.csrf)
	}
	return b.send(req)
}

func (b *browser) send(req *http.Request) resp {
	b.t.Helper()
	res, err := b.hc.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if v := res.Header.Get(api.CSRFHeader); v != "" {
		b.csrf = v
	}
	return resp{status: res.StatusCode, header: res.Header, body: body}
}

// login 新建账号、绑定两步验证，再用密码 + 两步验证码真实登录（会话阶段 done，且刚验证过身份）。
func (x *fx) login(name string, admin bool) (*browser, *store.User) {
	x.t.Helper()
	ctx := context.Background()
	u, err := x.au.CreateUser(ctx, name, strongPW, admin)
	if err != nil {
		x.t.Fatal(err)
	}
	secret, _, err := x.au.BeginTOTP(ctx, u)
	if err != nil {
		x.t.Fatal(err)
	}
	if _, err := x.au.ConfirmTOTP(ctx, u, nil, auth.CodeAt(secret, time.Now().Add(-30*time.Second)), "127.0.0.1"); err != nil {
		x.t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	b := &browser{t: x.t, base: x.base, hc: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	r := b.post("/api/v1/auth/login", map[string]any{"username": name, "password": strongPW})
	if r.status != 200 {
		x.t.Fatalf("登录失败：%d %s", r.status, r.body)
	}
	r = b.post("/api/v1/auth/totp", map[string]any{"code": auth.CodeAt(secret, time.Now())})
	if r.status != 200 {
		x.t.Fatalf("两步验证失败：%d %s", r.status, r.body)
	}
	return b, u
}

// ---------- OAuth 客户端（手写流程） ----------

type client struct {
	id, redirect string
}

func (x *fx) register(redirect string) client {
	x.t.Helper()
	body, _ := json.Marshal(map[string]any{"client_name": "Test AI‮", "redirect_uris": []string{redirect}, "token_endpoint_auth_method": "none"})
	res, err := http.Post(x.base+"/oauth/register", "application/json", bytes.NewReader(body))
	if err != nil {
		x.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode != 201 || out["client_id"] == "" {
		x.t.Fatalf("注册失败：%d %v", res.StatusCode, out)
	}
	if out["client_name"] != "Test AI" {
		x.t.Fatalf("客户端名称里的控制字符应被去掉：%v", out["client_name"])
	}
	return client{id: out["client_id"].(string), redirect: redirect}
}

func pkce() (verifier, challenge string) {
	verifier = auth.RandomToken(40)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func (c client) request(challenge, state string) map[string]any {
	return map[string]any{"response_type": "code", "client_id": c.id, "redirect_uri": c.redirect, "state": state,
		"code_challenge": challenge, "code_challenge_method": "S256", "scope": "mcp"}
}

// consent 在授权页点「授权」，返回回调地址里的授权码。
func (x *fx) consent(b *browser, c client, challenge string, scope map[string]any) string {
	x.t.Helper()
	q := c.request(challenge, "st-1")
	q["approve"] = true
	q["grant"] = scope
	r := b.post("/api/v1/oauth/consent", q)
	if r.status != 200 {
		x.t.Fatalf("授权失败：%d %s", r.status, r.body)
	}
	u, err := url.Parse(r.json(x.t)["redirect"].(string))
	if err != nil {
		x.t.Fatal(err)
	}
	if u.Query().Get("state") != "st-1" || u.Query().Get("iss") != x.base || !strings.HasPrefix(u.String(), c.redirect) {
		x.t.Fatalf("回调地址不对：%s", u)
	}
	return u.Query().Get("code")
}

func (x *fx) token(form url.Values) (int, map[string]any) {
	x.t.Helper()
	res, err := http.PostForm(x.base+"/oauth/token", form)
	if err != nil {
		x.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.Header.Get("Cache-Control") != "no-store" {
		x.t.Fatal("令牌响应必须 no-store")
	}
	return res.StatusCode, out
}

func (x *fx) exchange(c client, code, verifier string) (int, map[string]any) {
	return x.token(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {c.id}, "redirect_uri": {c.redirect}, "code_verifier": {verifier}})
}

func (x *fx) mcpStatus(bearer string) int {
	x.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, x.base+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		x.t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

type hdrTransport struct{ token string }

func (a hdrTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+a.token)
	return http.DefaultTransport.RoundTrip(r)
}

func (x *fx) connect(access string) *mcp.ClientSession {
	x.t.Helper()
	cl := mcp.NewClient(&mcp.Implementation{Name: "oauth-test", Version: "1"}, nil)
	s, err := cl.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: x.base + "/mcp", HTTPClient: &http.Client{Transport: hdrTransport{access}}}, nil)
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { _ = s.Close() })
	return s
}

func call(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (bool, map[string]any) {
	t.Helper()
	r, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s：%v", name, err)
	}
	var m map[string]any
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			_ = json.Unmarshal([]byte(tc.Text), &m)
			break
		}
	}
	return r.IsError, m
}

// ---------- 测试 ----------

func TestDiscoveryAndRegister(t *testing.T) {
	x := setup(t)
	// 没带令牌访问 /mcp：401 + 受保护资源元数据地址
	req, _ := http.NewRequest(http.MethodPost, x.base+"/mcp", strings.NewReader(`{}`))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != 401 || !strings.Contains(res.Header.Get("WWW-Authenticate"), `resource_metadata="`+x.base+`/.well-known/oauth-protected-resource"`) {
		t.Fatalf("401 应带 resource_metadata：%d %q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}
	get := func(p string) map[string]any {
		res, err := http.Get(x.base + p)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(res.Body).Decode(&m)
		if res.StatusCode != 200 || res.Header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s：%d", p, res.StatusCode)
		}
		return m
	}
	rm := get("/.well-known/oauth-protected-resource")
	if rm["resource"] != x.base+"/mcp" || rm["authorization_servers"].([]any)[0] != x.base {
		t.Fatalf("受保护资源元数据不对：%v", rm)
	}
	sm := get("/.well-known/oauth-authorization-server")
	if sm["token_endpoint"] != x.base+"/oauth/token" || sm["registration_endpoint"] != x.base+"/oauth/register" ||
		sm["code_challenge_methods_supported"].([]any)[0] != "S256" {
		t.Fatalf("授权服务器元数据不对：%v", sm)
	}

	// 注册：拒绝不安全的回调地址与机密客户端
	for _, body := range []string{
		`{"redirect_uris":["http://evil.example.com/cb"]}`,
		`{"redirect_uris":["javascript:alert(1)"]}`,
		`{"redirect_uris":["https://a.example.com/cb#frag"]}`,
		`{"redirect_uris":[]}`,
		`{"redirect_uris":["https://a.example.com/cb"],"token_endpoint_auth_method":"client_secret_basic"}`,
		`not json`,
	} {
		res, err := http.Post(x.base+"/oauth/register", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 400 {
			t.Fatalf("%s 应被拒绝，实际 %d", body, res.StatusCode)
		}
	}
	c := x.register("http://127.0.0.1:33418/callback")

	// /oauth/authorize 跳到 Web 授权页，查询参数原样带过去
	nr := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err = nr.Get(x.base + "/oauth/authorize?client_id=" + c.id + "&state=abc")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != 302 || res.Header.Get("Location") != oauth.ConsentPath+"?client_id="+c.id+"&state=abc" {
		t.Fatalf("授权入口应跳到授权页：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
}

func TestAuthorizeInfoValidation(t *testing.T) {
	x := setup(t)
	b, _ := x.login("alice", false)
	c := x.register("http://localhost:9999/cb")
	_, ch := pkce()

	// 未登录的浏览器不能用授权页接口
	jar, _ := cookiejar.New(nil)
	anon := &browser{t: t, base: x.base, hc: &http.Client{Jar: jar}}
	if r := anon.post("/api/v1/oauth/authorize-info", c.request(ch, "s")); r.status != 401 {
		t.Fatalf("未登录应 401：%d %s", r.status, r.body)
	}

	r := b.post("/api/v1/oauth/authorize-info", c.request(ch, "s"))
	m := r.json(t)
	if r.status != 200 || m["ok"] != true || m["client_name"] != "Test AI" || m["username"] != "alice" || m["can_host"] != false {
		t.Fatalf("授权信息不对：%s", r.body)
	}
	// 回环地址忽略端口（RFC 8252）
	q := c.request(ch, "s")
	q["redirect_uri"] = "http://localhost:12345/cb"
	if m := b.post("/api/v1/oauth/authorize-info", q).json(t); m["ok"] != true {
		t.Fatalf("回环回调应忽略端口：%v", m)
	}
	// 回调地址不一致：不能带错误跳回去
	q["redirect_uri"] = "http://localhost:12345/other"
	if m := b.post("/api/v1/oauth/authorize-info", q).json(t); m["ok"] != false || m["redirect"] != nil {
		t.Fatalf("回调地址不一致应报错且不跳回：%v", m)
	}
	// 没有 PKCE：带错误跳回客户端
	q = c.request("", "s")
	if m := b.post("/api/v1/oauth/authorize-info", q).json(t); m["ok"] != false || !strings.Contains(m["redirect"].(string), "error=invalid_request") {
		t.Fatalf("缺 PKCE 应报错：%v", m)
	}
	// resource 只能是本服务（精确比较）
	q = c.request(ch, "s")
	q["resource"] = x.base + ".evil.example/mcp"
	if m := b.post("/api/v1/oauth/authorize-info", q).json(t); m["error"] != "invalid_target" {
		t.Fatalf("resource 不是本服务应报错：%v", m)
	}
	q["resource"] = x.base + "/mcp"
	if m := b.post("/api/v1/oauth/authorize-info", q).json(t); m["ok"] != true {
		t.Fatalf("resource 是本服务应通过：%v", m)
	}
	// 拒绝：跳回 access_denied
	q = c.request(ch, "s9")
	q["approve"] = false
	if m := b.post("/api/v1/oauth/consent", q).json(t); !strings.Contains(m["redirect"].(string), "error=access_denied") || !strings.Contains(m["redirect"].(string), "state=s9") {
		t.Fatalf("拒绝应跳回 access_denied：%v", m)
	}
	// 普通账号不能授予本机路径；必须至少授予一个路径
	q = c.request(ch, "s")
	q["approve"] = true
	q["grant"] = map[string]any{"storages": []any{map[string]any{"path": "/s1", "perm": "read"}}, "host_paths": []any{map[string]any{"path": x.env.Dir, "perm": "read"}}}
	if r := b.post("/api/v1/oauth/consent", q); r.status != 403 {
		t.Fatalf("普通账号授予本机路径应 403：%d %s", r.status, r.body)
	}
	q["grant"] = map[string]any{"storages": []any{}}
	if r := b.post("/api/v1/oauth/consent", q); r.status != 400 {
		t.Fatalf("空授权应 400：%d %s", r.status, r.body)
	}
	// 没有 CSRF 头的写请求被拒绝
	saved := b.csrf
	b.csrf = ""
	if r := b.post("/api/v1/oauth/consent", q); r.status != 403 {
		t.Fatalf("缺 CSRF 应 403：%d", r.status)
	}
	b.csrf = saved
}

func TestFullFlowWithMCP(t *testing.T) {
	x := setup(t)
	b, u := x.login("alice", false)
	// 账号授权：s1 可写；s2 没有授权
	x.env.Grant(t, u.ID, "s1", "/", "delete")
	x.env.Put(t, "/s2/secret.txt", "s2")
	c := x.register("http://127.0.0.1:41000/cb")

	// 错误的 code_verifier：授权码作废，这次建出的授权也被吊销
	_, ch := pkce()
	code := x.consent(b, c, ch, map[string]any{"storages": []any{map[string]any{"path": "/", "perm": "write"}}})
	if st, out := x.exchange(c, code, strings.Repeat("a", 43)); st != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("错误的 verifier 应失败：%d %v", st, out)
	}
	if ts, _ := x.tok.List(context.Background(), u.ID, false); len(ts) != 0 {
		t.Fatalf("换令牌失败后授权应被吊销：%d", len(ts))
	}

	// 正常流程：授权 / 写（令牌比账号权限小：账号能删，令牌只能写）
	ver, ch := pkce()
	code = x.consent(b, c, ch, map[string]any{"storages": []any{map[string]any{"path": "/", "perm": "write"}}})
	st, out := x.exchange(c, code, ver)
	if st != 200 || out["token_type"] != "Bearer" || out["scope"] != "mcp" {
		t.Fatalf("换令牌失败：%d %v", st, out)
	}
	access, refresh := out["access_token"].(string), out["refresh_token"].(string)
	if !strings.HasPrefix(access, oauth.AccessPrefix) || !strings.HasPrefix(refresh, oauth.RefreshPrefix) || out["expires_in"].(float64) > 3600 {
		t.Fatalf("令牌格式不对：%v", out)
	}
	// 授权码只能用一次；重放时把它换出的令牌全部作废（RFC 6749 §4.1.2）
	if st, _ := x.exchange(c, code, ver); st != 400 {
		t.Fatalf("授权码重放应失败：%d", st)
	}
	if st := x.mcpStatus(access); st != 401 {
		t.Fatalf("授权码重放后令牌应作废：%d", st)
	}

	ver, ch = pkce()
	code = x.consent(b, c, ch, map[string]any{"storages": []any{map[string]any{"path": "/", "perm": "write"}}})
	st, out = x.exchange(c, code, ver)
	if st != 200 {
		t.Fatalf("换令牌失败：%d %v", st, out)
	}
	access, refresh = out["access_token"].(string), out["refresh_token"].(string)

	// OAuth 访问令牌不能调用管理接口
	req, _ := http.NewRequest(http.MethodGet, x.base+"/api/v1/storages", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 401 {
		t.Fatalf("OAuth 令牌调管理接口应 401")
	} else {
		_ = res.Body.Close()
	}

	s := x.connect(access)
	isErr, m := call(t, s, "list_storages", map[string]any{})
	if isErr {
		t.Fatalf("list_storages 失败：%v", m)
	}
	raw, _ := json.Marshal(m)
	if !strings.Contains(string(raw), `"s1"`) || strings.Contains(string(raw), `"s2"`) {
		t.Fatalf("有效权限应为 min(账号, 授权)：只看见 s1：%s", raw)
	}
	if isErr, m := call(t, s, "write_file", map[string]any{"path": "/s1/a.txt", "content": "hello"}); isErr {
		t.Fatalf("write_file 应成功：%v", m)
	}
	if isErr, _ := call(t, s, "delete", map[string]any{"paths": []any{"/s1/a.txt"}}); !isErr {
		t.Fatal("授权只有 write，delete 应被拒绝")
	}
	if isErr, _ := call(t, s, "read_file", map[string]any{"path": "/s2/secret.txt"}); !isErr {
		t.Fatal("账号没有 s2 的授权，令牌也不能读")
	}

	// 刷新：轮换；旧刷新令牌重放 → 整条链作废
	st, out = x.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.id}})
	if st != 200 {
		t.Fatalf("刷新失败：%d %v", st, out)
	}
	access2, refresh2 := out["access_token"].(string), out["refresh_token"].(string)
	if x.mcpStatus(access2) == 401 {
		t.Fatal("刷新后的访问令牌应可用")
	}
	if st, _ := x.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh2}, "client_id": {"lmdc_other"}}); st != 400 {
		t.Fatal("别的客户端不能用这个刷新令牌")
	}
	if st, _ := x.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.id}}); st != 400 {
		t.Fatal("旧刷新令牌重放应失败")
	}
	if x.mcpStatus(access2) != 401 {
		t.Fatal("刷新令牌重放后整条链应作废")
	}
	if st, _ := x.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh2}, "client_id": {c.id}}); st != 400 {
		t.Fatal("链作废后新刷新令牌也不能用")
	}

	// 令牌列表里能看到 OAuth 授权并吊销
	ver, ch = pkce()
	code = x.consent(b, c, ch, map[string]any{"storages": []any{map[string]any{"path": "/s1", "perm": "read"}}})
	_, out = x.exchange(c, code, ver)
	access3, refresh3 := out["access_token"].(string), out["refresh_token"].(string)
	if x.mcpStatus(access3) == 401 {
		t.Fatal("新授权的访问令牌应可用")
	}
	lr := b.do(http.MethodGet, "/api/v1/me/tokens")
	var list struct {
		Items []struct {
			ID       int64  `json:"id"`
			Kind     string `json:"kind"`
			ClientID string `json:"client_id"`
			Name     string `json:"name"`
		} `json:"items"`
	}
	_ = json.Unmarshal(lr.body, &list)
	var gid int64
	for _, it := range list.Items {
		if it.Kind == tokens.KindOAuth && it.ClientID == c.id && it.Name == "Test AI" && it.ID > gid {
			gid = it.ID
		}
	}
	if gid == 0 {
		t.Fatalf("令牌列表里应有 OAuth 授权：%s", lr.body)
	}
	if r := b.do(http.MethodDelete, "/api/v1/me/tokens/"+strconv.FormatInt(gid, 10)); r.status != 204 {
		t.Fatalf("吊销失败：%d %s", r.status, r.body)
	}
	if x.mcpStatus(access3) != 401 {
		t.Fatal("吊销授权后访问令牌应失效")
	}
	if st, _ := x.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh3}, "client_id": {c.id}}); st != 400 {
		t.Fatal("吊销授权后刷新令牌应失效")
	}
}

func TestExpiryRevokeAndPasswordChange(t *testing.T) {
	x := setup(t)
	b, u := x.login("bob", true)
	c := x.register("https://app.example.com/cb")
	now := time.Now()
	x.svc.SetClock(func() time.Time { return now })

	ver, ch := pkce()
	code := x.consent(b, c, ch, map[string]any{"storages": []any{map[string]any{"path": "/", "perm": "read"}}, "host_paths": []any{map[string]any{"path": x.env.Dir, "perm": "read"}}})
	// 授权码过期
	x.svc.SetClock(func() time.Time { return now.Add(oauth.CodeTTL + time.Second) })
	if st, _ := x.exchange(c, code, ver); st != 400 {
		t.Fatal("过期的授权码应失败")
	}
	x.svc.SetClock(func() time.Time { return now })

	ver, ch = pkce()
	code = x.consent(b, c, ch, map[string]any{"storages": []any{map[string]any{"path": "/", "perm": "read"}}})
	_, out := x.exchange(c, code, ver)
	access, refresh := out["access_token"].(string), out["refresh_token"].(string)
	if x.mcpStatus(access) == 401 {
		t.Fatal("访问令牌应可用")
	}
	// 访问令牌一小时过期
	x.svc.SetClock(func() time.Time { return now.Add(oauth.AccessTTL + time.Second) })
	if x.mcpStatus(access) != 401 {
		t.Fatal("访问令牌过期后应 401")
	}
	x.svc.SetClock(func() time.Time { return now })
	// RFC 7009 撤销访问令牌
	res, err := http.PostForm(x.base+"/oauth/revoke", url.Values{"token": {access}})
	if err != nil || res.StatusCode != 200 {
		t.Fatal("撤销应返回 200")
	}
	_ = res.Body.Close()
	if x.mcpStatus(access) != 401 {
		t.Fatal("撤销后的访问令牌应 401")
	}
	// 改密码：账号的全部授权失效
	if err := x.env.Store.RevokeUserMCPTokens(context.Background(), u.ID); err != nil {
		t.Fatal(err)
	}
	if st, _ := x.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.id}}); st != 400 {
		t.Fatal("账号令牌全部吊销后刷新应失败")
	}
}

func TestCleanupUnusedClients(t *testing.T) {
	x := setup(t)
	c := x.register("https://app.example.com/cb")
	ctx := context.Background()
	if err := x.env.Store.CleanupOAuth(ctx, time.Now().Add(store.UnusedOAuthClientTTL+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := x.env.Store.OAuthClientByID(ctx, c.id); err == nil {
		t.Fatal("没有任何授权的旧客户端应被清理")
	}
}
