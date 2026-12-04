package tianyi

// 交互登录：扫码（web_qrcode）、内嵌官方登录页（web_login）、粘贴 Cookie（paste_cookie）。
//
// 扫码流程（天翼账号统一认证网页版的行为，非官方文档，见 docs/drivers/tianyi.md）：
//  1. GET cloud.189.cn/api/portal/loginUrl.action?redirectURL=… ，跟随重定向到 open.e.189.cn 的登录页，地址里带 lt、reqId；
//  2. POST open.e.189.cn/api/logbox/oauth2/appConf.do（请求头 lt、reqId）得到 returnUrl、paramId；
//  3. POST getUUID.do 得到 uuid / encryuuid / encodeuuid，二维码图片由 image.do?uuid=<encodeuuid> 给出；
//  4. 轮询 qrcodeLoginState.do：-106 等待扫码、-11002 已扫码待确认、-11001 过期、0 成功并给出 redirectUrl；
//  5. 依次打开 redirectUrl 的重定向链，cloud.189.cn 设置的 Cookie（COOKIE_LOGIN_USER 等）就是登录凭据。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	loginCookie = "COOKIE_LOGIN_USER"
	qrTimeout   = 5 * time.Minute
)

func (driver) StartAuth(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.AuthSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	ep := currentEndpoints()
	switch cfg.String("login_mode") {
	case modeQR, "":
		return startQR(ctx, ep, deps.HTTPClient)
	case modeLogin:
		return startWebView(ep, deps.HTTPClient), nil
	case modeCookie:
		return startPaste(ep, deps.HTTPClient), nil
	}
	return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "未知的登录方式")
}

// verifyCookie 确认 Cookie 有效，返回要写进配置的字段。
func verifyCookie(ctx context.Context, ep endpoints, hc *http.Client, cookie, mode string) (map[string]any, error) {
	cookie = normalizeCookie(cookie)
	if cookie == "" || len(cookie) > 16384 {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "Cookie 格式不正确")
	}
	if cookieValue(cookie, loginCookie) == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "Cookie 里没有 %s，请确认复制的是已登录网页版的完整 Cookie", loginCookie)
	}
	c := &client{ep: ep, hc: hc, cookie: cookie}
	var r struct {
		UserAccount string `json:"userAccount"`
		Nickname    string `json:"nickname"`
		SessionKey  string `json:"sessionKey"`
	}
	if err := c.web(ctx, http.MethodGet, "/v2/getUserBriefInfo.action", nil, &r, true); err != nil {
		if vfs.KindOf(err) == vfs.ErrAuthExpired || vfs.KindOf(err) == vfs.ErrPermission {
			return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "天翼云盘没有接受这个 Cookie，请确认已登录且复制完整")
		}
		return nil, err
	}
	if r.SessionKey == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "天翼云盘没有接受这个 Cookie，请重新登录")
	}
	res := map[string]any{"cookie": cookie, "login_mode": mode}
	acct := r.UserAccount
	if acct == "" {
		acct = r.Nickname
	}
	if acct != "" && len(acct) < 128 {
		res["account"] = acct
	}
	return res, nil
}

// ---------- 粘贴 Cookie ----------

func startPaste(ep endpoints, hc *http.Client) vfs.AuthSession {
	f := vfs.Field{Key: "cookie", Label: "Cookie", LabelEN: "Cookie", Type: "textarea", Secret: true, Required: true,
		Help: "在已登录天翼云盘网页版（cloud.189.cn）的浏览器里打开开发者工具，在「网络」里任选一个发往 cloud.189.cn 的请求，" +
			"复制请求头里完整的 Cookie（必须包含 COOKIE_LOGIN_USER）。",
		HelpEN: "Copy the whole Cookie request header (including COOKIE_LOGIN_USER) from a browser signed in to cloud.189.cn."}
	return vfs.NewInputSession([]vfs.Field{f}, "粘贴天翼云盘网页版的 Cookie", func(ctx context.Context, in map[string]string) (map[string]any, error) {
		return verifyCookie(ctx, ep, hc, in["cookie"], modeCookie)
	})
}

// ---------- 内嵌官方登录页 ----------

func webViewSpec(ep endpoints) vfs.WebViewSpec {
	host := hostOf(ep.Web)
	return vfs.WebViewSpec{
		URL:            ep.Web + "/web/login.html",
		SuccessCookies: []vfs.WebViewCookieRule{{Domain: host, Name: loginCookie}},
		CookieDomains:  []string{host},
		CookieURLs:     []string{ep.Web + "/"},
		TimeoutSec:     900,
	}
}

func hostOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Hostname()
}

func startWebView(ep endpoints, hc *http.Client) vfs.AuthSession {
	host := hostOf(ep.Web)
	return vfs.NewWebViewSession(webViewSpec(ep), "请在打开的天翼云盘页面里登录（账号密码、短信或扫码），安全验证请按页面提示完成",
		func(ctx context.Context, r vfs.WebViewResult) (map[string]any, error) {
			var parts []string
			seen := map[string]bool{}
			for _, c := range r.CookiesFor(host) {
				if !seen[c.Name] && c.Value != "" {
					seen[c.Name] = true
					parts = append(parts, c.Name+"="+c.Value)
				}
			}
			if !seen[loginCookie] {
				return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "没有取到天翼云盘的登录 Cookie，请确认已在登录页里登录成功后再试")
			}
			return verifyCookie(ctx, ep, hc, strings.Join(parts, "; "), modeLogin)
		})
}

// ---------- 扫码 ----------

type qrSession struct {
	ep  endpoints
	hc  *http.Client
	nr  *http.Client
	jar map[string]string

	loginPage string
	lt        string
	reqID     string
	returnURL string
	paramID   string
	uuid      string
	encryuuid string

	mu     sync.Mutex
	step   vfs.AuthStep
	result map[string]any
}

func jarHeader(jar map[string]string) string {
	var parts []string
	for k, v := range jar {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}

// send 发一个请求（不自动跟随重定向），把响应的 Set-Cookie 收进 jar。
func (s *qrSession) send(ctx context.Context, method, u string, form url.Values, hdr map[string]string) (*netdisk.Response, error) {
	body := ""
	if form != nil {
		body = form.Encode()
	}
	resp, err := netdisk.Do(ctx, s.nr, "auth", name, true, func() (*http.Request, error) {
		var req *http.Request
		var err error
		if method == http.MethodPost {
			req, err = http.NewRequest(method, u, strings.NewReader(body))
			if req != nil {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
		} else {
			req, err = http.NewRequest(method, u, nil)
		}
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", webUA)
		req.Header.Set("Accept", "application/json;charset=UTF-8")
		if c := jarHeader(s.jar); c != "" {
			req.Header.Set("Cookie", c)
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	for _, c := range resp.Cookies {
		if c.Value != "" && c.MaxAge >= 0 && validCookieValue(c.Value) {
			s.jar[c.Name] = c.Value
		}
	}
	return resp, nil
}

func validCookieValue(v string) bool {
	if len(v) > 8192 {
		return false
	}
	for i := 0; i < len(v); i++ {
		ch := v[i]
		if ch < 0x21 || ch == 0x7f || ch == ';' || ch == ',' || ch == '"' || ch == '\\' {
			return false
		}
	}
	return true
}

// follow 依次打开重定向链（最多 10 跳），返回最后的地址。
func (s *qrSession) follow(ctx context.Context, u string, collect func(host string, cs []*http.Cookie)) (string, error) {
	for i := 0; i < 10; i++ {
		resp, err := s.send(ctx, http.MethodGet, u, nil, nil)
		if err != nil {
			return "", err
		}
		if collect != nil {
			collect(hostOf(u), resp.Cookies)
		}
		if resp.Status < 300 || resp.Status >= 400 {
			return u, nil
		}
		loc := resp.Header.Get("Location")
		base, err := url.Parse(u)
		if err != nil || loc == "" {
			return u, nil
		}
		next, err := base.Parse(loc)
		if err != nil || (next.Scheme != "https" && next.Scheme != "http") {
			return "", vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s登录跳转地址不正确", name)
		}
		u = next.String()
	}
	return "", vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s登录跳转次数过多", name)
}

func startQR(ctx context.Context, ep endpoints, hc *http.Client) (vfs.AuthSession, error) {
	s := &qrSession{ep: ep, hc: hc, nr: noRedirect(hc), jar: map[string]string{}}
	page, err := s.follow(ctx, ep.Web+"/api/portal/loginUrl.action?"+url.Values{"redirectURL": {ep.Web + "/web/redirect.html"}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	pu, _ := url.Parse(page)
	s.loginPage, s.lt, s.reqID = page, pu.Query().Get("lt"), pu.Query().Get("reqId")
	if s.lt == "" || s.reqID == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s登录页没有返回登录参数", name)
	}
	hdr := map[string]string{"lt": s.lt, "reqId": s.reqID, "Referer": page, "Origin": ep.Auth}
	resp, err := s.send(ctx, http.MethodPost, ep.Auth+"/api/logbox/oauth2/appConf.do", url.Values{"version": {"2.0"}, "appKey": {"cloud"}}, hdr)
	if err != nil {
		return nil, err
	}
	var conf struct {
		Result json.RawMessage `json:"result"`
		Data   struct {
			ReturnURL string `json:"returnUrl"`
			ParamID   string `json:"paramId"`
		} `json:"data"`
	}
	if json.Unmarshal(resp.Body, &conf) != nil || conf.Data.ParamID == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s没有返回登录配置", name)
	}
	s.returnURL, s.paramID = conf.Data.ReturnURL, conf.Data.ParamID
	resp, err = s.send(ctx, http.MethodPost, ep.Auth+"/api/logbox/oauth2/getUUID.do", url.Values{"appId": {"cloud"}}, hdr)
	if err != nil {
		return nil, err
	}
	var uu struct {
		UUID       string `json:"uuid"`
		EncryUUID  string `json:"encryuuid"`
		EncodeUUID string `json:"encodeuuid"`
	}
	if json.Unmarshal(resp.Body, &uu) != nil || uu.UUID == "" || uu.EncryUUID == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s没有返回二维码", name)
	}
	s.uuid, s.encryuuid = uu.UUID, uu.EncryUUID
	s.step = vfs.AuthStep{Kind: "qrcode", Status: "waiting_scan", Message: "请用天翼云盘 App 扫码并确认登录",
		ExpiresAt: time.Now().Add(qrTimeout), PollAfter: 2 * time.Second}
	// 二维码图片由登录服务生成；取不到时退回到直接编码 uuid。
	if img := s.qrImage(ctx, uu.EncodeUUID); img != "" {
		s.step.QRImage = img
	} else {
		s.step.QRContent = uu.UUID
	}
	return s, nil
}

func (s *qrSession) qrImage(ctx context.Context, encodeUUID string) string {
	if encodeUUID == "" {
		return ""
	}
	u := s.ep.Auth + "/api/logbox/oauth2/image.do?" + url.Values{"uuid": {encodeUUID}, "REQID": {s.reqID}}.Encode()
	resp, err := s.send(ctx, http.MethodGet, u, nil, map[string]string{"Referer": s.loginPage})
	if err != nil || resp.Status != http.StatusOK || len(resp.Body) < 8 || len(resp.Body) > 512<<10 {
		return ""
	}
	ct := http.DetectContentType(resp.Body)
	if !strings.HasPrefix(ct, "image/") {
		return ""
	}
	return "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(resp.Body)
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
	now := time.Now().In(shanghai)
	form := url.Values{"appId": {"cloud"}, "clientType": {"1"}, "returnUrl": {s.returnURL}, "paramId": {s.paramID}, "uuid": {s.uuid},
		"encryuuid": {s.encryuuid}, "date": {now.Format("2006-01-0215:04:05") + strconv.Itoa(now.Nanosecond()/1e6)},
		"timeStamp": {strconv.FormatInt(now.UnixMilli(), 10)}, "cb_SaveName": {"3"}, "isOauth2": {"false"}, "state": {""}}
	resp, err := s.send(ctx, http.MethodPost, s.ep.Auth+"/api/logbox/oauth2/qrcodeLoginState.do", form,
		map[string]string{"Referer": s.loginPage, "Reqid": s.reqID, "lt": s.lt})
	if err != nil {
		return s.step, err
	}
	var r struct {
		Status      int    `json:"status"`
		RedirectURL string `json:"redirectUrl"`
		Msg         string `json:"msg"`
	}
	if json.Unmarshal(resp.Body, &r) != nil {
		return s.step, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s扫码状态接口返回了无法识别的内容", name)
	}
	switch r.Status {
	case 0:
		res, err := s.finish(ctx, r.RedirectURL)
		if err != nil {
			if vfs.KindOf(err) == vfs.ErrUnavailable || vfs.KindOf(err) == vfs.ErrRateLimited {
				return s.step, err
			}
			s.step = vfs.AuthStep{Kind: "failed", Message: errText(err)}
			return s.step, nil
		}
		s.result = res
		s.step = vfs.AuthStep{Kind: "done", Status: "confirmed", Message: "登录成功"}
	case -11002:
		s.step.Status = "scanned"
		s.step.Message = "已扫码，请在手机上确认登录"
	case -11001:
		s.step = vfs.AuthStep{Kind: "expired", Message: "二维码已过期，请刷新"}
	case -106:
	default:
		msg := netdisk.SanitizeMsg(r.Msg)
		if msg == "" {
			msg = "扫码登录失败（状态 " + strconv.Itoa(r.Status) + "）"
		}
		s.step = vfs.AuthStep{Kind: "failed", Message: msg}
	}
	return s.step, nil
}

func errText(err error) string {
	if e, ok := err.(*vfs.Error); ok && e.Message != "" {
		return e.Message
	}
	return err.Error()
}

// finish 打开登录成功后的跳转链，收集 cloud.189.cn 设置的 Cookie。
func (s *qrSession) finish(ctx context.Context, redirect string) (map[string]any, error) {
	ru, err := url.Parse(redirect)
	if err != nil || (ru.Scheme != "https" && ru.Scheme != "http") || ru.Host == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "%s没有返回登录跳转地址，请重新扫码", name)
	}
	webHost := hostOf(s.ep.Web)
	got := map[string]string{}
	var order []string
	if _, err := s.follow(ctx, redirect, func(host string, cs []*http.Cookie) {
		if host != webHost {
			return
		}
		for _, c := range cs {
			if c.Value == "" || c.MaxAge < 0 || !validCookieValue(c.Value) {
				continue
			}
			if _, ok := got[c.Name]; !ok {
				order = append(order, c.Name)
			}
			got[c.Name] = c.Value
		}
	}); err != nil {
		return nil, err
	}
	if got[loginCookie] == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "%s没有返回登录 Cookie，请重新扫码", name)
	}
	var parts []string
	for _, n := range order {
		parts = append(parts, n+"="+got[n])
	}
	return verifyCookie(ctx, s.ep, s.hc, strings.Join(parts, "; "), modeQR)
}

var _ = io.EOF
