package vfs

// 内嵌官方登录页（AuthStep.Kind = "webview"）的契约与驱动侧公共实现（docs/drivers.md §3.2）。
//
// 流程：
//  1. 驱动的 StartAuth 返回 Kind=webview 的步骤，WebView 描述登录地址、成功判定、要收集的 Cookie 域名；
//  2. 有内嵌浏览器的客户端（Mac / Windows / Linux 图形客户端、安卓 / iOS / 鸿蒙）打开该地址，用户在官方页面里
//     用任意方式登录（账号密码、短信、扫码、第三方），人机验证由用户自己完成，程序不做任何自动操作；
//  3. 客户端按 WebView 里的条件判定登录成功（必要时再依次打开 AfterURLs 取补充 Cookie），
//     然后调用 Poll，inputs 里放 InputWebViewCookies（JSON 数组）、InputWebViewResult（脚本返回值）、InputWebViewURL；
//  4. 驱动用 ParseWebViewInputs 解析，只取自己域名下的 Cookie（WebViewResult.CookiesFor），调接口确认有效后给出结果。
//
// 没有内嵌浏览器的界面（Web 界面、交互菜单、命令行、MCP）看不到这类登录方式（AuthInfo.WebViewModes）。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// WebViewSpec 描述一个内嵌登录页。
type WebViewSpec struct {
	// URL 是登录页地址（https）。
	URL string `json:"url"`
	// UserAgent 是建议的 User-Agent；空表示用内嵌浏览器自己的默认值。
	UserAgent string `json:"user_agent,omitempty"`
	// SuccessCookies：这些 Cookie 全部出现（且值非空）即判定登录成功。空表示不用 Cookie 判定。
	SuccessCookies []WebViewCookieRule `json:"success_cookies,omitempty"`
	// SuccessJS 是一段只读的 JavaScript 表达式，在当前页面的主框架里执行，返回非空字符串即判定登录成功，
	// 返回值原样作为 InputWebViewResult 提交。空表示不用脚本判定。
	// SuccessCookies 与 SuccessJS 任一满足即成功；客户端应每 1 秒左右以及每次页面加载完成后检查一次。
	SuccessJS string `json:"success_js,omitempty"`
	// AfterURLs：判定成功后依次在同一个内嵌浏览器里打开这些地址（等每个地址加载完成、重定向结束），
	// 用来拿补充 Cookie（如百度网盘的 STOKEN），然后再收集 Cookie 提交。
	AfterURLs []string `json:"after_urls,omitempty"`
	// CookieDomains 是要收集的 Cookie 所在域名（含子域名，如 "baidu.com" 包括 .baidu.com、pan.baidu.com）。
	// 客户端只提交这些域名下的 Cookie（包括 HttpOnly 的）；空表示不需要 Cookie。
	CookieDomains []string `json:"cookie_domains,omitempty"`
	// CookieURLs 给只能「按地址读 Cookie」的平台用（Android WebView、ArkWeb 等拿不到 Cookie 的 domain）：
	// 依次读取这些地址可见的 Cookie（包括 HttpOnly），每条的 domain 填该地址的主机名。能枚举全部 Cookie 的平台忽略它。
	CookieURLs []string `json:"cookie_urls,omitempty"`
	// TimeoutSec 是建议的超时（秒）；到时客户端关闭登录页并按失败处理（可重新开始）。
	TimeoutSec int `json:"timeout_sec,omitempty"`
}

// WebViewCookieRule 是一条「某域名下出现某 Cookie」的判定条件。
type WebViewCookieRule struct {
	// Domain 按 CookieDomainMatch 匹配（含子域名）。
	Domain string `json:"domain"`
	Name   string `json:"name"`
}

// 客户端调用 Poll 时 inputs 里的键。inputs 的值都是字符串：Cookie 数组以 JSON 文本提交
// （HTTP 接口 /login/poll 也接受直接放 JSON 数组，接口层会转成文本）。
const (
	InputWebViewCookies = "webview_cookies"
	InputWebViewResult  = "webview_result"
	InputWebViewURL     = "webview_url"
)

// 提交内容的上限，防止客户端塞入过大的数据。
const (
	maxWebViewInputBytes = 1 << 20
	maxWebViewCookies    = 2000
)

// WebCookie 是客户端从内嵌浏览器里取出的一条 Cookie。
type WebCookie struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain"`
	Path     string `json:"path,omitempty"`
	Expires  int64  `json:"-"` // Unix 秒；0 为会话 Cookie
	HTTPOnly bool   `json:"httpOnly,omitempty"`
	Secure   bool   `json:"secure,omitempty"`
}

// UnmarshalJSON 宽松解析：expires 可以是 Unix 秒 / 毫秒数字、数字字符串或 RFC 3339 时间；
// httpOnly 也接受 http_only / httponly 写法。
func (c *WebCookie) UnmarshalJSON(data []byte) error {
	var raw struct {
		Name      string          `json:"name"`
		Value     string          `json:"value"`
		Domain    string          `json:"domain"`
		Path      string          `json:"path"`
		Expires   json.RawMessage `json:"expires"`
		HTTPOnly  *bool           `json:"httpOnly"`
		HTTPOnly2 *bool           `json:"http_only"`
		Secure    bool            `json:"secure"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*c = WebCookie{Name: raw.Name, Value: raw.Value, Domain: raw.Domain, Path: raw.Path, Secure: raw.Secure}
	if raw.HTTPOnly != nil {
		c.HTTPOnly = *raw.HTTPOnly
	} else if raw.HTTPOnly2 != nil {
		c.HTTPOnly = *raw.HTTPOnly2
	}
	c.Expires = parseCookieExpires(raw.Expires)
	return nil
}

// MarshalJSON 输出与客户端提交相同的形状（expires 为 Unix 秒）。
func (c WebCookie) MarshalJSON() ([]byte, error) {
	type out struct {
		Name     string `json:"name"`
		Value    string `json:"value"`
		Domain   string `json:"domain"`
		Path     string `json:"path,omitempty"`
		Expires  int64  `json:"expires,omitempty"`
		HTTPOnly bool   `json:"httpOnly,omitempty"`
		Secure   bool   `json:"secure,omitempty"`
	}
	return json.Marshal(out{c.Name, c.Value, c.Domain, c.Path, c.Expires, c.HTTPOnly, c.Secure})
}

func parseCookieExpires(raw json.RawMessage) int64 {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var f float64
	if json.Unmarshal(raw, &f) != nil {
		var s string
		if json.Unmarshal(raw, &s) != nil || s == "" {
			return 0
		}
		if v, err := strconv.ParseFloat(s, 64); err == nil {
			f = v
		} else if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.Unix()
		} else if t, err := http.ParseTime(s); err == nil {
			return t.Unix()
		} else {
			return 0
		}
	}
	if f <= 0 {
		return 0
	}
	if f > 1e11 { // 毫秒
		f /= 1000
	}
	return int64(f)
}

// WebViewResult 是解析后的客户端提交内容。
type WebViewResult struct {
	Cookies []WebCookie
	Result  string // SuccessJS 的返回值
	URL     string // 内嵌浏览器最后的地址
}

// HasWebViewInputs 判断 inputs 里有没有内嵌登录页的提交（没有时 Poll 应原样返回当前步骤）。
func HasWebViewInputs(inputs map[string]string) bool {
	if inputs == nil {
		return false
	}
	_, a := inputs[InputWebViewCookies]
	_, b := inputs[InputWebViewResult]
	return a || b
}

// ParseWebViewInputs 解析客户端提交的 inputs。Cookie 数组格式不对、数据过大时返回 ErrInvalidConfig。
func ParseWebViewInputs(inputs map[string]string) (WebViewResult, error) {
	var out WebViewResult
	total := 0
	for _, v := range inputs {
		total += len(v)
	}
	if total > maxWebViewInputBytes {
		return out, Errorf("auth", "", ErrInvalidConfig, "登录页提交的数据过大")
	}
	if raw := strings.TrimSpace(inputs[InputWebViewCookies]); raw != "" && raw != "null" {
		if err := json.Unmarshal([]byte(raw), &out.Cookies); err != nil {
			return WebViewResult{}, Errorf("auth", "", ErrInvalidConfig, "登录页提交的 Cookie 格式不正确")
		}
		if len(out.Cookies) > maxWebViewCookies {
			return WebViewResult{}, Errorf("auth", "", ErrInvalidConfig, "登录页提交的 Cookie 过多")
		}
	}
	out.Result = strings.TrimSpace(inputs[InputWebViewResult])
	out.URL = strings.TrimSpace(inputs[InputWebViewURL])
	return out, nil
}

// CookieDomainMatch 判断 Cookie 的 domain（可能带前导点）是否属于 want 或其子域名。
func CookieDomainMatch(cookieDomain, want string) bool {
	d := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(cookieDomain), "."))
	w := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(want), "."))
	if d == "" || w == "" {
		return false
	}
	return d == w || strings.HasSuffix(d, "."+w)
}

// validCookiePart 判断 Cookie 名或值能不能安全地拼进 Cookie 请求头。
func validCookiePart(s string, name bool) bool {
	if s == "" {
		return !name
	}
	if len(s) > 8192 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x21 || c == 0x7f || c == ';' || c == ',' || c == '"' || c == '\\' {
			return false
		}
		if name && (c == '=' || c == ' ') {
			return false
		}
	}
	return true
}

// CookiesFor 只保留属于给定域名（含子域名）、名字与值合法的 Cookie；其他域名的一律丢弃。
func (r WebViewResult) CookiesFor(domains ...string) []WebCookie {
	var out []WebCookie
	for _, c := range r.Cookies {
		if !validCookiePart(c.Name, true) || !validCookiePart(c.Value, false) {
			continue
		}
		for _, d := range domains {
			if CookieDomainMatch(c.Domain, d) {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// PickCookie 在 cookies 里按域名优先级取名为 name 的非空值：依次尝试 prefer 里的域名（精确匹配，忽略前导点），
// 都没有时取第一个满足 fallback（可为 nil）的。
func PickCookie(cookies []WebCookie, name string, prefer []string, fallback func(WebCookie) bool) string {
	for _, p := range prefer {
		p = strings.ToLower(strings.TrimPrefix(p, "."))
		for _, c := range cookies {
			if c.Name == name && c.Value != "" && strings.ToLower(strings.TrimPrefix(c.Domain, ".")) == p {
				return c.Value
			}
		}
	}
	if fallback == nil {
		return ""
	}
	for _, c := range cookies {
		if c.Name == name && c.Value != "" && fallback(c) {
			return c.Value
		}
	}
	return ""
}

// retryable 判断校验失败是不是暂时性的（网络、限流）：这类错误保留会话，客户端可以重新提交。
func retryable(err error) bool {
	return errors.Is(err, ErrUnavailable) || errors.Is(err, ErrRateLimited) || errors.Is(err, context.DeadlineExceeded)
}

// authErrText 取给人看的错误文字。
func authErrText(err error) string {
	var e *Error
	if errors.As(err, &e) && e.Message != "" {
		return e.Message
	}
	return err.Error()
}

// WebViewVerify 校验客户端提交的内容，返回要写进配置的字段（Result）。
type WebViewVerify func(ctx context.Context, r WebViewResult) (map[string]any, error)

// NewWebViewSession 返回一个内嵌登录页的 AuthSession（驱动的 StartAuth 直接用）。
//   - Poll 没有提交内容时原样返回当前步骤（不会过期以外的变化）；
//   - 提交后调 verify：成功为 done；暂时性错误（ErrUnavailable / ErrRateLimited）返回错误并保留会话；其他错误为 failed。
func NewWebViewSession(spec WebViewSpec, message string, verify WebViewVerify) AuthSession {
	if spec.TimeoutSec <= 0 {
		spec.TimeoutSec = 600
	}
	s := &webViewSession{verify: verify}
	s.step = AuthStep{Kind: "webview", WebView: &spec, Message: message,
		ExpiresAt: time.Now().Add(time.Duration(spec.TimeoutSec) * time.Second)}
	return s
}

type webViewSession struct {
	mu     sync.Mutex
	verify WebViewVerify
	step   AuthStep
	result map[string]any
}

func (s *webViewSession) Current() AuthStep {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.step
}

func (s *webViewSession) Result() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

func (s *webViewSession) Close() {}

func (s *webViewSession) Poll(ctx context.Context, inputs map[string]string) (AuthStep, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.step.Kind {
	case "done", "failed", "expired":
		return s.step, nil
	}
	if !s.step.ExpiresAt.IsZero() && time.Now().After(s.step.ExpiresAt) {
		s.step = AuthStep{Kind: "expired", Message: "登录页已超时，请重新开始"}
		return s.step, nil
	}
	if !HasWebViewInputs(inputs) {
		return s.step, nil
	}
	r, err := ParseWebViewInputs(inputs)
	if err == nil {
		var res map[string]any
		res, err = s.verify(ctx, r)
		if err == nil {
			s.result = res
			s.step = AuthStep{Kind: "done", Status: "confirmed", Message: "登录成功"}
			return s.step, nil
		}
	}
	if retryable(err) {
		return s.step, err
	}
	s.step = AuthStep{Kind: "failed", Message: authErrText(err)}
	return s.step, nil
}

// InputVerify 校验用户在 input 步骤里填写的内容，返回要写进配置的字段。
type InputVerify func(ctx context.Context, inputs map[string]string) (map[string]any, error)

// NewInputSession 返回一个「填写后校验」的 AuthSession（粘贴 Cookie / 令牌这类登录方式用）。
//   - Poll 没有提交任何字段时原样返回当前步骤；
//   - 校验失败（非暂时性错误）时仍停在 input 步骤，Message 换成错误说明，用户可以改了再提交；
//   - 暂时性错误返回错误并保留会话。
func NewInputSession(fields []Field, message string, verify InputVerify) AuthSession {
	return &inputSession{verify: verify,
		step: AuthStep{Kind: "input", Fields: fields, Message: message}}
}

type inputSession struct {
	mu     sync.Mutex
	verify InputVerify
	step   AuthStep
	result map[string]any
}

func (s *inputSession) Current() AuthStep {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.step
}

func (s *inputSession) Result() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

func (s *inputSession) Close() {}

func (s *inputSession) Poll(ctx context.Context, inputs map[string]string) (AuthStep, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.step.Kind == "done" {
		return s.step, nil
	}
	submitted := false
	for _, f := range s.step.Fields {
		if strings.TrimSpace(inputs[f.Key]) != "" {
			submitted = true
		}
	}
	if !submitted {
		return s.step, nil
	}
	res, err := s.verify(ctx, inputs)
	if err == nil {
		s.result = res
		s.step = AuthStep{Kind: "done", Status: "confirmed", Message: "登录成功"}
		return s.step, nil
	}
	if retryable(err) {
		return s.step, err
	}
	s.step.Message = authErrText(err)
	return s.step, nil
}

// 客户端能力（请求头 X-Lemuni-Client-Caps，逗号分隔）。
const (
	// ClientCapsHeader 是客户端声明能力的请求头；远程服务器管理代理会原样转发它。
	ClientCapsHeader = "X-Lemuni-Client-Caps"
	// ClientCapWebView 表示客户端能显示 Kind=webview 的步骤（内嵌官方登录页）。
	ClientCapWebView = "webview"
)

type clientCapsKey struct{}

// ParseClientCaps 解析逗号 / 空格分隔的能力列表（小写，去重，忽略非法项）。
func ParseClientCaps(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		f = strings.ToLower(strings.TrimSpace(f))
		if f == "" || len(f) > 32 || seen[f] {
			continue
		}
		ok := true
		for _, r := range f {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
				ok = false
				break
			}
		}
		if ok {
			seen[f] = true
			out = append(out, f)
		}
		if len(out) >= 16 {
			break
		}
	}
	return out
}

// WithClientCaps 把发起请求的客户端能力放进 ctx（接口层设置，引擎与驱动读取）。
func WithClientCaps(ctx context.Context, caps []string) context.Context {
	if len(caps) == 0 {
		return ctx
	}
	return context.WithValue(ctx, clientCapsKey{}, append([]string(nil), caps...))
}

// HasClientCap 判断发起请求的客户端是否声明了能力 c。
func HasClientCap(ctx context.Context, c string) bool {
	caps, _ := ctx.Value(clientCapsKey{}).([]string)
	for _, x := range caps {
		if x == c {
			return true
		}
	}
	return false
}

// ShowIfValues 把 Field.ShowIf 的一个条件值展开成候选列表（标量为单元素；数组为全部元素）。
func ShowIfValues(want any) []any {
	switch v := want.(type) {
	case []any:
		return v
	case []string:
		out := make([]any, len(v))
		for i, s := range v {
			out[i] = s
		}
		return out
	}
	return []any{want}
}
