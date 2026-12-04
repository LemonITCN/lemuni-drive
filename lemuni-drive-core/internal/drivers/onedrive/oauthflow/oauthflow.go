// Package oauthflow 是 OneDrive、Google Drive、Dropbox 三个驱动共用的 OAuth 2 客户端部分（放在 onedrive 目录下，
// 与 s3/objfs 被 oss、cos 共用的做法一样）：
//
//   - 设备码流程（RFC 8628）：AuthStep Kind=url，界面显示链接与用户码，按 PollAfter 轮询；
//   - 授权码 + PKCE（RFC 7636，S256）：AuthStep Kind=input，URL 字段是授权页地址（Message 里也写一遍，
//     还没支持 input 步骤链接按钮的界面也能复制），用户授权后把页面上的授权码或浏览器跳转到的完整地址粘贴回来；
//   - 令牌刷新：access_token 快过期时刷新；服务端返回新的 refresh_token（轮换）时，先经 Deps.SaveConfig 写盘成功才使用；
//     写盘失败时这次操作报错，新令牌留在内存里，下次重试写盘（不再用旧 refresh_token 重复刷新）；
//   - 带重试的 HTTP：网络错误、408 / 429 / 5xx 指数退避（最多 5 次，遵守 Retry-After），401 时强制刷新一次再试。
//
// 凭据（client_secret、令牌、授权码）不进日志与错误说明。
package oauthflow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 配置里保存令牌的键（三个驱动一致）。
const (
	KeyAccessToken  = "access_token"
	KeyRefreshToken = "refresh_token"
	KeyExpiresAt    = "expires_at"
)

// InputCode 是授权码流程里用户粘贴授权码（或跳转后的完整地址）的字段。
const InputCode = "auth_code"

// Provider 描述一个 OAuth 2 服务。
type Provider struct {
	Name         string // 给人看的名字（「OneDrive」）
	AuthURL      string // 授权页
	TokenURL     string // 令牌端点
	DeviceURL    string // 设备码端点；空表示不支持设备码流程
	ClientID     string
	ClientSecret string // 公开客户端为空
	Scopes       []string
	RedirectURI  string     // 授权码流程的回调地址；空表示服务方在页面上直接显示授权码（Dropbox）
	AuthParams   url.Values // 授权页附加参数（access_type=offline、token_access_type=offline 等）
	// BasicAuth 为真时 client_id / client_secret 用 HTTP Basic 认证发送，否则放在表单里。
	BasicAuth bool
	// RefreshScope 为真时刷新令牌也带上 scope（微软身份平台要求）。
	RefreshScope bool
}

// Token 是一组令牌。
type Token struct {
	Access  string
	Refresh string
	Expiry  time.Time // 零值表示未知
}

// Fields 返回要写进配置的字段。
func (t *Token) Fields() map[string]any {
	m := map[string]any{KeyAccessToken: t.Access, KeyRefreshToken: t.Refresh}
	if !t.Expiry.IsZero() {
		m[KeyExpiresAt] = float64(t.Expiry.Unix())
	}
	return m
}

// TokenFromConfig 从配置读出令牌。
func TokenFromConfig(cfg vfs.Config) Token {
	t := Token{Access: cfg.Raw(KeyAccessToken), Refresh: cfg.Raw(KeyRefreshToken)}
	if n := cfg.Int(KeyExpiresAt, 0); n > 0 {
		t.Expiry = time.Unix(n, 0)
	}
	return t
}

type tokenResp struct {
	AccessToken     string          `json:"access_token"`
	RefreshToken    string          `json:"refresh_token"`
	ExpiresIn       json.Number     `json:"expires_in"`
	Error           string          `json:"error"`
	ErrorDesc       string          `json:"error_description"`
	DeviceCode      string          `json:"device_code"`
	UserCode        string          `json:"user_code"`
	VerificationURI string          `json:"verification_uri"`
	VerificationURL string          `json:"verification_url"` // Google 的拼法
	Interval        json.Number     `json:"interval"`
	Raw             json.RawMessage `json:"-"`
}

// 设备码轮询的状态。
var (
	ErrPending  = errors.New("authorization_pending")
	ErrSlowDown = errors.New("slow_down")
	ErrExpired  = errors.New("expired_token")
	ErrDeclined = errors.New("access_denied")
)

// postForm 向令牌 / 设备码端点发表单请求，返回解析后的 JSON（HTTP 4xx 也解析 error 字段）。
func (p *Provider) postForm(ctx context.Context, hc *http.Client, endpoint string, form url.Values) (*tokenResp, error) {
	if !p.BasicAuth {
		form.Set("client_id", p.ClientID)
		if p.ClientSecret != "" {
			form.Set("client_secret", p.ClientSecret)
		}
	}
	body := form.Encode()
	resp, err := Do(ctx, hc, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
		if err != nil {
			return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "%s 授权服务地址不正确", p.Name)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		if p.BasicAuth {
			req.SetBasicAuth(url.QueryEscape(p.ClientID), url.QueryEscape(p.ClientSecret))
		}
		return req, nil
	})
	if err != nil {
		return nil, NetError("auth", p.Name+" 授权服务", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, NetError("auth", p.Name+" 授权服务", err)
	}
	var r tokenResp
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s 授权服务返回了无法识别的内容（HTTP %d）", p.Name, resp.StatusCode)
	}
	if r.Error == "" && resp.StatusCode >= 400 {
		r.Error = "http_" + strconv.Itoa(resp.StatusCode)
	}
	return &r, nil
}

func (p *Provider) tokenErr(r *tokenResp) error {
	desc := r.ErrorDesc
	if i := strings.IndexAny(desc, "\r\n"); i >= 0 {
		desc = desc[:i] // 微软的说明后面跟着跟踪 ID 与时间
	}
	if len(desc) > 200 {
		desc = desc[:200]
	}
	switch r.Error {
	case "authorization_pending":
		return ErrPending
	case "slow_down":
		return ErrSlowDown
	case "expired_token", "code_expired":
		return ErrExpired
	case "access_denied", "authorization_declined":
		return ErrDeclined
	case "invalid_grant":
		return vfs.Errorf("auth", "", vfs.ErrAuthExpired, "%s 授权已失效或授权码无效，请重新登录（%s）", p.Name, desc)
	case "invalid_client", "unauthorized_client":
		return vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "%s 拒绝了应用的 client_id / client_secret（%s）", p.Name, desc)
	case "invalid_scope":
		return vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "%s 应用没有申请所需的权限范围（%s）", p.Name, desc)
	}
	return vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s 授权失败：%s %s", p.Name, r.Error, desc)
}

func (p *Provider) tokenFrom(r *tokenResp, oldRefresh string, now time.Time) (*Token, error) {
	if r.Error != "" {
		return nil, p.tokenErr(r)
	}
	if r.AccessToken == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s 没有返回访问令牌", p.Name)
	}
	t := &Token{Access: r.AccessToken, Refresh: r.RefreshToken}
	if t.Refresh == "" {
		t.Refresh = oldRefresh
	}
	if n, err := r.ExpiresIn.Int64(); err == nil && n > 0 {
		t.Expiry = now.Add(time.Duration(n) * time.Second)
	}
	return t, nil
}

// ---------------- 授权码 + PKCE ----------------

func randString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// AuthCodeURL 返回授权页地址。
func (p *Provider) AuthCodeURL(state, verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {p.ClientID}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	if len(p.Scopes) > 0 {
		q.Set("scope", strings.Join(p.Scopes, " "))
	}
	if p.RedirectURI != "" {
		q.Set("redirect_uri", p.RedirectURI)
	}
	for k, vs := range p.AuthParams {
		q[k] = vs
	}
	sep := "?"
	if strings.Contains(p.AuthURL, "?") {
		sep = "&"
	}
	return p.AuthURL + sep + q.Encode()
}

// Exchange 用授权码换令牌。
func (p *Provider) Exchange(ctx context.Context, hc *http.Client, code, verifier string) (*Token, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier}}
	if p.RedirectURI != "" {
		form.Set("redirect_uri", p.RedirectURI)
	}
	r, err := p.postForm(ctx, hc, p.TokenURL, form)
	if err != nil {
		return nil, err
	}
	t, err := p.tokenFrom(r, "", time.Now())
	if err != nil {
		return nil, err
	}
	if t.Refresh == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "%s 没有返回 refresh_token（应用需要申请离线访问权限）", p.Name)
	}
	return t, nil
}

// Refresh 用 refresh_token 换新令牌。
func (p *Provider) Refresh(ctx context.Context, hc *http.Client, refresh string) (*Token, error) {
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}
	if len(p.Scopes) > 0 && p.RefreshScope {
		form.Set("scope", strings.Join(p.Scopes, " "))
	}
	r, err := p.postForm(ctx, hc, p.TokenURL, form)
	if err != nil {
		return nil, err
	}
	return p.tokenFrom(r, refresh, time.Now())
}

// parseCodeInput 从用户粘贴的内容里取授权码：可以是授权码本身，也可以是浏览器跳转到的完整地址（核对 state）。
func parseCodeInput(in, state string) (string, error) {
	in = strings.TrimSpace(in)
	if in == "" {
		return "", vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "请粘贴授权码或跳转后的地址")
	}
	if strings.Contains(in, "code=") || strings.Contains(in, "error=") {
		raw := in
		if i := strings.IndexByte(raw, '?'); i >= 0 {
			raw = raw[i+1:]
		}
		if i := strings.IndexByte(raw, '#'); i >= 0 {
			raw = raw[:i]
		}
		q, err := url.ParseQuery(raw)
		if err != nil {
			return "", vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "粘贴的地址无法识别")
		}
		if e := q.Get("error"); e != "" {
			return "", vfs.Errorf("auth", "", vfs.ErrPermission, "授权被拒绝或失败（%s）", clip(e, 64))
		}
		if s := q.Get("state"); s != "" && s != state {
			return "", vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "粘贴的地址不属于这次登录（state 不一致），请重新开始")
		}
		in = q.Get("code")
	}
	if in == "" || len(in) > 4096 || strings.ContainsAny(in, " \t\r\n") {
		return "", vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "授权码格式不正确")
	}
	return in, nil
}

// Finish 在拿到令牌后确认账号并给出要写进配置的字段（通常调一次「当前用户」接口，补上账号名等）。
type Finish func(ctx context.Context, tok *Token) (map[string]any, error)

// NewCodeSession 返回授权码 + PKCE 的交互授权会话。message 说明用户要做什么（不含地址，地址由这里补上）。
func NewCodeSession(p *Provider, hc *http.Client, message string, finish Finish) vfs.AuthSession {
	state, verifier := randString(18), randString(48)
	u := p.AuthCodeURL(state, verifier)
	field := vfs.Field{Key: InputCode, Label: "授权码或跳转后的地址", LabelEN: "Code or redirected URL", Type: "textarea", Required: true,
		Help:   "在授权页面登录并同意后，粘贴页面上显示的授权码；页面跳转到无法打开的地址时，复制浏览器地址栏里的完整地址粘贴到这里。",
		HelpEN: "After approving, paste the code shown on the page, or the full address the browser was redirected to."}
	msg := message + "\n授权页地址：" + u
	var used bool
	verify := func(ctx context.Context, inputs map[string]string) (map[string]any, error) {
		code, err := parseCodeInput(inputs[InputCode], state)
		if err != nil {
			return nil, err
		}
		if used {
			return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "授权码已经用过，请重新开始登录")
		}
		tok, err := p.Exchange(ctx, hc, code, verifier)
		if err != nil {
			if !retryable(err) {
				used = true
			}
			return nil, err
		}
		used = true
		return finish(ctx, tok)
	}
	s := vfs.NewInputSession([]vfs.Field{field}, msg, verify)
	return &codeSession{AuthSession: s, url: u}
}

// codeSession 给 input 步骤补上授权页地址（AuthStep.URL）。
type codeSession struct {
	vfs.AuthSession
	url string
}

func (c *codeSession) withURL(st vfs.AuthStep) vfs.AuthStep {
	if st.Kind == "input" {
		st.URL = c.url
	}
	return st
}

func (c *codeSession) Current() vfs.AuthStep { return c.withURL(c.AuthSession.Current()) }

func (c *codeSession) Poll(ctx context.Context, inputs map[string]string) (vfs.AuthStep, error) {
	st, err := c.AuthSession.Poll(ctx, inputs)
	return c.withURL(st), err
}

func retryable(err error) bool {
	k := vfs.KindOf(err)
	return k == vfs.ErrUnavailable || k == vfs.ErrRateLimited
}

// ---------------- 设备码 ----------------

type deviceSession struct {
	p        *Provider
	hc       *http.Client
	finish   Finish
	code     string
	interval time.Duration

	mu     sync.Mutex
	step   vfs.AuthStep
	result map[string]any
}

// NewDeviceSession 请求设备码并返回会话（Kind=url，显示链接与用户码）。
func NewDeviceSession(ctx context.Context, p *Provider, hc *http.Client, message string, finish Finish) (vfs.AuthSession, error) {
	if p.DeviceURL == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrNotSupported, "%s 不支持设备码登录", p.Name)
	}
	form := url.Values{}
	if len(p.Scopes) > 0 {
		form.Set("scope", strings.Join(p.Scopes, " "))
	}
	r, err := p.postForm(ctx, hc, p.DeviceURL, form)
	if err != nil {
		return nil, err
	}
	if r.Error != "" {
		err := p.tokenErr(r)
		if vfs.KindOf(err) == nil {
			return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "%s 拒绝了设备码请求：%s", p.Name, r.Error)
		}
		return nil, err
	}
	verif := r.VerificationURI
	if verif == "" {
		verif = r.VerificationURL
	}
	if r.DeviceCode == "" || r.UserCode == "" || !strings.HasPrefix(verif, "https://") {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s 没有返回有效的设备码", p.Name)
	}
	interval := 5 * time.Second
	if n, err := r.Interval.Int64(); err == nil && n > 0 {
		interval = time.Duration(n) * time.Second
	}
	exp := 15 * time.Minute
	if n, err := r.ExpiresIn.Int64(); err == nil && n > 0 {
		exp = time.Duration(n) * time.Second
	}
	return &deviceSession{p: p, hc: hc, finish: finish, code: r.DeviceCode, interval: interval,
		step: vfs.AuthStep{Kind: "url", URL: verif, UserCode: r.UserCode, Status: "waiting_scan", Message: message,
			ExpiresAt: time.Now().Add(exp), PollAfter: interval}}, nil
}

func (s *deviceSession) Current() vfs.AuthStep {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.step
}

func (s *deviceSession) Result() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

func (s *deviceSession) Close() {}

func (s *deviceSession) Poll(ctx context.Context, _ map[string]string) (vfs.AuthStep, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.step.Kind {
	case "done", "failed", "expired":
		return s.step, nil
	}
	if time.Now().After(s.step.ExpiresAt) {
		s.step = vfs.AuthStep{Kind: "expired", Message: "设备码已过期，请重新开始"}
		return s.step, nil
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "device_code": {s.code}}
	r, err := s.p.postForm(ctx, s.hc, s.p.TokenURL, form)
	if err != nil {
		return s.step, err
	}
	tok, err := s.p.tokenFrom(r, "", time.Now())
	switch {
	case err == nil && tok.Refresh == "":
		s.step = vfs.AuthStep{Kind: "failed", Message: s.p.Name + " 没有返回 refresh_token（应用需要申请离线访问权限 offline_access）"}
	case err == nil:
		res, ferr := s.finish(ctx, tok)
		if ferr != nil {
			if retryable(ferr) {
				return s.step, ferr
			}
			s.step = vfs.AuthStep{Kind: "failed", Message: authText(ferr)}
			return s.step, nil
		}
		s.result = res
		s.step = vfs.AuthStep{Kind: "done", Status: "confirmed", Message: "授权成功"}
	case errors.Is(err, ErrSlowDown):
		s.interval += 5 * time.Second
		s.step.PollAfter = s.interval
	case errors.Is(err, ErrPending):
	case errors.Is(err, ErrExpired):
		s.step = vfs.AuthStep{Kind: "expired", Message: "设备码已过期，请重新开始"}
	case errors.Is(err, ErrDeclined):
		s.step = vfs.AuthStep{Kind: "failed", Message: "授权被拒绝"}
	default:
		if retryable(err) {
			return s.step, err
		}
		s.step = vfs.AuthStep{Kind: "failed", Message: authText(err)}
	}
	return s.step, nil
}

func authText(err error) string {
	var ve *vfs.Error
	if errors.As(err, &ve) && ve.Message != "" {
		return ve.Message
	}
	return "授权失败"
}

// ---------------- 令牌来源 ----------------

// refreshBefore 是剩余有效期少于这个时长时主动刷新。
const refreshBefore = 5 * time.Minute

// Source 管理 access_token：快过期时刷新，轮换的 refresh_token 先写盘再使用。并发安全。
type Source struct {
	p    *Provider
	hc   *http.Client
	save func(ctx context.Context, changed map[string]any) error
	now  func() time.Time

	mu      sync.Mutex
	tok     Token
	pending *Token // 已刷新但还没写盘成功的令牌
}

// NewSource 创建令牌来源。
func NewSource(p *Provider, hc *http.Client, tok Token, save func(ctx context.Context, changed map[string]any) error) *Source {
	return &Source{p: p, hc: hc, save: save, now: time.Now, tok: tok}
}

// Token 返回可用的 access_token。
func (s *Source) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil && s.tok.Access != "" && !s.tok.Expiry.IsZero() && s.now().Before(s.tok.Expiry.Add(-refreshBefore)) {
		return s.tok.Access, nil
	}
	if err := s.refreshLocked(ctx); err != nil {
		return "", err
	}
	return s.tok.Access, nil
}

// Invalidate 在接口报 401 时调用：used 是失败请求用的令牌，别的协程已经刷新过就不再刷新。
func (s *Source) Invalidate(used string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tok.Access == used {
		s.tok.Expiry = time.Unix(1, 0)
	}
}

func (s *Source) refreshLocked(ctx context.Context) error {
	t := s.pending
	if t == nil {
		if s.tok.Refresh == "" {
			return vfs.Errorf("auth", "", vfs.ErrAuthExpired, "%s 尚未登录或登录已失效，请重新登录", s.p.Name)
		}
		nt, err := s.p.Refresh(ctx, s.hc, s.tok.Refresh)
		if err != nil {
			if errors.Is(err, ErrDeclined) || errors.Is(err, ErrExpired) {
				return vfs.Errorf("auth", "", vfs.ErrAuthExpired, "%s 登录已失效，请重新登录", s.p.Name)
			}
			return err
		}
		t = nt
	}
	// 新令牌先写盘成功才使用（refresh_token 可能已轮换，旧的随时作废）
	if s.save != nil {
		changed := t.Fields()
		if t.Refresh == s.tok.Refresh {
			delete(changed, KeyRefreshToken)
		}
		if err := s.save(ctx, changed); err != nil {
			s.pending = t
			return &vfs.Error{Op: "auth", Kind: vfs.ErrUnavailable, Message: s.p.Name + " 令牌已刷新，但保存新令牌失败，稍后重试", Err: err}
		}
	}
	s.pending = nil
	s.tok = *t
	if s.tok.Expiry.IsZero() {
		s.tok.Expiry = s.now().Add(time.Hour)
	}
	return nil
}

// ---------------- HTTP ----------------

// 重试参数（包级变量，测试里改短）。
var (
	RetryBaseDelay  = time.Second
	RetryMaxDelay   = 30 * time.Second
	RetryMaxRetries = 5
	RetryAfterCap   = 2 * time.Minute
)

func retryableStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	case http.StatusNotImplemented, http.StatusHTTPVersionNotSupported, http.StatusInsufficientStorage:
		return false
	}
	return code >= 500 && code <= 599
}

func retryableNetErr(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var ve *vfs.Error
	if errors.As(err, &ve) {
		return false // 出站防护拒绝等
	}
	var cve *tls.CertificateVerificationError
	var uae x509.UnknownAuthorityError
	var hne x509.HostnameError
	if errors.As(err, &cve) || errors.As(err, &uae) || errors.As(err, &hne) {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return dnsErr.IsTimeout || dnsErr.IsTemporary
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		var se *os.SyscallError
		var errno syscall.Errno
		return opErr.Timeout() || errors.As(opErr.Err, &se) || errors.As(opErr.Err, &errno)
	}
	return true
}

// RetryAfter 解析 Retry-After 头（秒数或 HTTP 日期）。
func RetryAfter(h http.Header) (time.Duration, bool) {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(time.Until(t), 0), true
	}
	return 0, false
}

func retryDelay(attempt int, resp *http.Response) time.Duration {
	d := RetryBaseDelay
	for i := 0; i < attempt && d < RetryMaxDelay; i++ {
		d *= 2
	}
	d = min(d, RetryMaxDelay)
	if half := d / 2; half > 0 {
		d = half + time.Duration(mrand.Int64N(int64(half)+1))
	}
	if resp != nil {
		if ra, ok := RetryAfter(resp.Header); ok {
			d = max(d, min(ra, RetryAfterCap))
		}
	}
	return d
}

// Sleep 等待 d 或 ctx 结束。
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Do 发送请求，可重试的网络错误或状态码按指数退避重试。newReq 每次生成新请求（请求体必须可重放）。
// 返回最后一次的响应（状态码由调用方判断）或错误。
func Do(ctx context.Context, hc *http.Client, newReq func() (*http.Request, error)) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		req, err := newReq()
		if err != nil {
			return nil, err
		}
		resp, err := hc.Do(req)
		if err == nil && !retryableStatus(resp.StatusCode) {
			return resp, nil
		}
		if ctx.Err() != nil {
			if resp != nil {
				resp.Body.Close()
			}
			return nil, ctx.Err()
		}
		if attempt >= RetryMaxRetries || (err != nil && !retryableNetErr(err)) {
			return resp, err
		}
		d := retryDelay(attempt, resp)
		if resp != nil {
			if ra, ok := RetryAfter(resp.Header); ok && ra > RetryAfterCap {
				return resp, nil // 要求等太久：交给调用方报限流
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
		}
		if err := Sleep(ctx, d); err != nil {
			return nil, err
		}
	}
}

// DoAuth 带访问令牌发送请求：newReq 收到令牌后生成请求；401 时强制刷新令牌再试一次。
func DoAuth(ctx context.Context, hc *http.Client, src *Source, newReq func(token string) (*http.Request, error)) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		tok, err := src.Token(ctx)
		if err != nil {
			return nil, err
		}
		resp, err := Do(ctx, hc, func() (*http.Request, error) { return newReq(tok) })
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			src.Invalidate(tok)
			continue
		}
		return resp, nil
	}
}

// NetError 把网络错误转成 vfs 错误（不含请求地址，地址里可能有令牌）。
func NetError(op, what string, err error) error {
	var ve *vfs.Error
	if errors.As(err, &ve) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &vfs.Error{Op: op, Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: err}
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := "连接" + what + "失败"
	var dnsErr *net.DNSError
	var ne net.Error
	switch {
	case errors.As(err, &dnsErr):
		msg += "：域名解析失败"
	case errors.As(err, &ne) && ne.Timeout():
		msg += "：网络超时"
	}
	return &vfs.Error{Op: op, Kind: vfs.ErrUnavailable, Message: msg, Err: err}
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// Clip 截短给人看的服务端说明。
func Clip(s string) string { return clip(strings.TrimSpace(s), 300) }

// ReadJSON 读取并解析 JSON 响应体（最多 limit 字节），关闭响应体。
func ReadJSON(resp *http.Response, limit int64, v any) error {
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return err
	}
	if v == nil {
		return nil
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("响应无法解析：%w", err)
	}
	return nil
}

// RateLimited 构造限流错误。
func RateLimited(op, p string, resp *http.Response) error {
	d := 30 * time.Second
	if ra, ok := RetryAfter(resp.Header); ok {
		d = max(ra, time.Second)
	}
	return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrRateLimited, Message: "请求太频繁，被服务端限流", Retry: d}
}
