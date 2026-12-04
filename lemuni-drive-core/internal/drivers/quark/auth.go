package quark

// 交互登录：扫码（web_qrcode，夸克）、内嵌官方登录页（web_login）、粘贴 Cookie（paste_cookie）。
//
// 扫码流程（夸克网页版 2026-12 的行为，非官方文档，见 docs/drivers/quark.md）：
//  1. GET uop.quark.cn/cas/ajax/getTokenForQrcodeLogin?client_id=532&v=1.2&request_id=… 得到 token；
//  2. 二维码内容是 su.quark.cn 的扫码页地址（带 token 与 client_id），用夸克 App 扫码确认；
//  3. 轮询 getServiceTicketByQrcodeToken，status=2000000 时拿到 service_ticket；
//  4. GET pan.quark.cn/account/info?st=<service_ticket> 的 Set-Cookie 就是登录 Cookie。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	qrPage    = "https://su.quark.cn/4_eMHBJ"
	qrBizStr  = "S:custom|OPT:SAREA@0|OPT:IMMERSIVE@1|OPT:BACK_BTN_STYLE@0"
	qrTimeout = 5 * time.Minute
)

func (d Driver) StartAuth(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.AuthSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	mode := cfg.String("login_mode")
	if mode == "" {
		mode = d.modes()[0]
	}
	switch mode {
	case ModeQR:
		if !d.v.QR {
			return nil, vfs.Errorf("auth", "", vfs.ErrNotSupported, "%s不支持扫码登录", d.v.Name)
		}
		return d.startQR(ctx, deps.HTTPClient)
	case ModeLogin:
		return d.startWebView(deps.HTTPClient), nil
	case ModeCookie:
		return d.startPaste(deps.HTTPClient), nil
	}
	return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "未知的登录方式")
}

// verifyCookie 用会员信息接口确认 Cookie 有效，返回要写进配置的字段（Cookie 可能被网盘当场刷新）。
func (d Driver) verifyCookie(ctx context.Context, hc *http.Client, cookie, mode string) (map[string]any, error) {
	cookie = normalizeCookie(cookie)
	if cookie == "" || len(cookie) > 16384 {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "Cookie 格式不正确")
	}
	c := &client{v: d.v, hc: hc, cookie: cookie}
	b := &backend{c: c, root: "0"}
	if _, _, err := b.member(ctx); err != nil {
		if vfs.KindOf(err) == vfs.ErrAuthExpired || vfs.KindOf(err) == vfs.ErrPermission {
			return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "%s没有接受这个 Cookie，请确认已登录且复制完整", d.v.Name)
		}
		return nil, err
	}
	res := map[string]any{"cookie": c.currentCookie(), "login_mode": mode}
	if nick := d.nickname(ctx, hc, c.currentCookie()); nick != "" {
		res["nickname"] = nick
	}
	return res, nil
}

// nickname 尽力取昵称（失败不影响登录）。
func (d Driver) nickname(ctx context.Context, hc *http.Client, cookie string) string {
	if d.v.Pan == "" {
		return ""
	}
	resp, err := netdisk.Do(ctx, hc, "auth", d.v.Name, true, func() (*http.Request, error) {
		req, err := http.NewRequest(http.MethodGet, d.v.Pan+"/account/info?fr=pc&platform=pc", nil)
		if err != nil {
			return nil, err
		}
		d.v.webHeaders(req.Header)
		req.Header.Set("Cookie", cookie)
		return req, nil
	})
	if err != nil {
		return ""
	}
	var r struct {
		Data struct {
			Nickname string `json:"nickname"`
		} `json:"data"`
	}
	if json.Unmarshal(resp.Body, &r) != nil || len(r.Data.Nickname) > 256 {
		return ""
	}
	return r.Data.Nickname
}

// ---------- 粘贴 Cookie ----------

func (d Driver) startPaste(hc *http.Client) vfs.AuthSession {
	f := vfs.Field{Key: "cookie", Label: "Cookie", LabelEN: "Cookie", Type: "textarea", Secret: true, Required: true,
		Help: "在已登录" + d.v.Name + "网页版（" + d.v.Referer + "）的浏览器里打开开发者工具，在「网络」里任选一个发往 " +
			strings.TrimPrefix(d.v.API, "https://") + " 的请求，复制请求头里完整的 Cookie。",
		HelpEN: "Open developer tools in a browser signed in to " + d.v.Referer + ", pick any request to the drive API and copy the whole Cookie request header."}
	return vfs.NewInputSession([]vfs.Field{f}, "粘贴"+d.v.Name+"网页版的 Cookie", func(ctx context.Context, in map[string]string) (map[string]any, error) {
		return d.verifyCookie(ctx, hc, in["cookie"], ModeCookie)
	})
}

// ---------- 内嵌官方登录页 ----------

func (d Driver) webViewSpec() vfs.WebViewSpec {
	return vfs.WebViewSpec{
		URL:            d.v.LoginURL,
		SuccessCookies: []vfs.WebViewCookieRule{{Domain: d.v.CookieDomain, Name: "__pus"}},
		CookieDomains:  []string{d.v.CookieDomain},
		CookieURLs:     d.v.CookieURLs,
		TimeoutSec:     900,
	}
}

func (d Driver) startWebView(hc *http.Client) vfs.AuthSession {
	return vfs.NewWebViewSession(d.webViewSpec(), "请在打开的"+d.v.Name+"页面里登录（扫码或手机验证码等），安全验证请按页面提示完成",
		func(ctx context.Context, r vfs.WebViewResult) (map[string]any, error) {
			cookie := cookieHeader(r.CookiesFor(d.v.CookieDomain))
			if cookieValue(cookie, "__pus") == "" {
				return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "没有取到%s的登录 Cookie，请确认已在登录页里登录成功后再试", d.v.Name)
			}
			return d.verifyCookie(ctx, hc, cookie, ModeLogin)
		})
}

// cookieHeader 把 Cookie 拼成请求头（同名只取第一条，优先更具体的域名）。
func cookieHeader(cs []vfs.WebCookie) string {
	best := map[string]vfs.WebCookie{}
	var order []string
	for _, c := range cs {
		old, ok := best[c.Name]
		if !ok {
			order = append(order, c.Name)
			best[c.Name] = c
			continue
		}
		if len(strings.TrimPrefix(c.Domain, ".")) > len(strings.TrimPrefix(old.Domain, ".")) {
			best[c.Name] = c
		}
	}
	var parts []string
	for _, n := range order {
		if best[n].Value != "" {
			parts = append(parts, n+"="+best[n].Value)
		}
	}
	return strings.Join(parts, "; ")
}

// ---------- 扫码 ----------

type qrSession struct {
	d   Driver
	hc  *http.Client
	rid string

	mu     sync.Mutex
	token  string
	jar    map[string]string // 扫码接口设置的 Cookie（后续请求要带上）
	step   vfs.AuthStep
	result map[string]any
}

func (d Driver) uopGet(ctx context.Context, hc *http.Client, path string, q url.Values, jar map[string]string) (map[string]any, error) {
	u := d.v.UOP + path + "?" + q.Encode()
	resp, err := netdisk.Do(ctx, hc, "auth", d.v.Name, true, func() (*http.Request, error) {
		req, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		d.v.webHeaders(req.Header)
		if c := jarHeader(jar); c != "" {
			req.Header.Set("Cookie", c)
		}
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	for _, c := range resp.Cookies {
		if c.Value != "" && validCookieValue(c.Value) {
			jar[c.Name] = c.Value
		}
	}
	var m map[string]any
	if json.Unmarshal(resp.Body, &m) != nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s登录接口返回了无法识别的内容（HTTP %d）", d.v.Name, resp.Status)
	}
	return m, nil
}

func jarHeader(jar map[string]string) string {
	var parts []string
	for k, v := range jar {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}

// member 取 data.members 下的字段。
func member(m map[string]any, key string) string {
	data, _ := m["data"].(map[string]any)
	mem, _ := data["members"].(map[string]any)
	s, _ := mem[key].(string)
	return s
}

func numField(m map[string]any, key string) int64 {
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case string:
		var n int64
		for _, c := range v {
			if c < '0' || c > '9' {
				return -1
			}
			n = n*10 + int64(c-'0')
		}
		return n
	}
	return -1
}

func (d Driver) startQR(ctx context.Context, hc *http.Client) (vfs.AuthSession, error) {
	s := &qrSession{d: d, hc: hc, rid: netdisk.UUID(), jar: map[string]string{}}
	m, err := d.uopGet(ctx, hc, "/cas/ajax/getTokenForQrcodeLogin", url.Values{"client_id": {d.v.QRClientID}, "v": {"1.2"}, "request_id": {s.rid}}, s.jar)
	if err != nil {
		return nil, err
	}
	s.token = member(m, "token")
	if s.token == "" || len(s.token) > 512 {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s没有返回扫码令牌", d.v.Name)
	}
	q := url.Values{"token": {s.token}, "client_id": {d.v.QRClientID}, "ssb": {"weblogin"}, "uc_param_str": {""}, "uc_biz_str": {qrBizStr}}
	s.step = vfs.AuthStep{Kind: "qrcode", QRContent: qrPage + "?" + q.Encode(), Status: "waiting_scan",
		Message: "请用" + d.v.Name + " App 扫码并确认登录", ExpiresAt: time.Now().Add(qrTimeout), PollAfter: 2 * time.Second}
	return s, nil
}

func (s *qrSession) Current() vfs.AuthStep {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.step
}

func (s *qrSession) Result() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

func (s *qrSession) Close() {}

func (s *qrSession) Poll(ctx context.Context, _ map[string]string) (vfs.AuthStep, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.step.Kind {
	case "done", "failed", "expired":
		return s.step, nil
	}
	if time.Now().After(s.step.ExpiresAt) {
		s.step = vfs.AuthStep{Kind: "expired", Message: "二维码已过期，请刷新"}
		return s.step, nil
	}
	d := s.d
	m, err := d.uopGet(ctx, s.hc, "/cas/ajax/getServiceTicketByQrcodeToken",
		url.Values{"client_id": {d.v.QRClientID}, "v": {"1.2"}, "token": {s.token}, "request_id": {s.rid}}, s.jar)
	if err != nil {
		return s.step, err
	}
	status := numField(m, "status")
	msg, _ := m["message"].(string)
	switch {
	case status == 2000000:
		st := member(m, "service_ticket")
		if st == "" || len(st) > 1024 {
			s.step = vfs.AuthStep{Kind: "failed", Message: d.v.Name + "没有返回登录凭据，请重试"}
			return s.step, nil
		}
		cookie, err := d.ticketCookie(ctx, s.hc, st)
		if err != nil {
			return s.step, err
		}
		res, err := d.verifyCookie(ctx, s.hc, cookie, ModeQR)
		if err != nil {
			if vfs.KindOf(err) == vfs.ErrUnavailable || vfs.KindOf(err) == vfs.ErrRateLimited {
				return s.step, err
			}
			s.step = vfs.AuthStep{Kind: "failed", Message: errMessage(err)}
			return s.step, nil
		}
		s.result = res
		s.step = vfs.AuthStep{Kind: "done", Status: "confirmed", Message: "登录成功"}
	case status == 50004002 || strings.Contains(strings.ToLower(msg), "expire") || strings.Contains(msg, "过期") || strings.Contains(msg, "失效"):
		s.step = vfs.AuthStep{Kind: "expired", Message: "二维码已过期，请刷新"}
	case status == 50004003 || strings.Contains(msg, "已扫码") || strings.Contains(strings.ToLower(msg), "scanned"):
		s.step.Status = "scanned"
		s.step.Message = "已扫码，请在手机上确认"
	}
	return s.step, nil
}

func errMessage(err error) string {
	var ve *vfs.Error
	if e, ok := err.(*vfs.Error); ok {
		ve = e
	}
	if ve != nil && ve.Message != "" {
		return ve.Message
	}
	return err.Error()
}

// ticketCookie 用 service_ticket 换登录 Cookie（取响应里的全部 Set-Cookie）。
func (d Driver) ticketCookie(ctx context.Context, hc *http.Client, ticket string) (string, error) {
	u := d.v.Pan + "/account/info?" + url.Values{"st": {ticket}, "lw": {"scan"}}.Encode()
	resp, err := netdisk.Do(ctx, hc, "auth", d.v.Name, true, func() (*http.Request, error) {
		req, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		d.v.webHeaders(req.Header)
		return req, nil
	})
	if err != nil {
		return "", err
	}
	var parts []string
	seen := map[string]bool{}
	for _, c := range resp.Cookies {
		if c.Value == "" || c.MaxAge < 0 || seen[c.Name] || !validCookieValue(c.Value) {
			continue
		}
		seen[c.Name] = true
		parts = append(parts, c.Name+"="+c.Value)
	}
	if !seen["__pus"] {
		return "", vfs.Errorf("auth", "", vfs.ErrAuthExpired, "%s没有返回登录 Cookie，请重新扫码", d.v.Name)
	}
	return strings.Join(parts, "; "), nil
}
