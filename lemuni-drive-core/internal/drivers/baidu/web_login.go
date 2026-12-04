package baidu

// 内嵌百度官方登录页（web_login）与粘贴 Cookie（paste_cookie）两种登录方式（docs/drivers/baidu.md §1.2、§1.3）。
//
// web_login：客户端在内嵌浏览器里打开百度账号的登录页，用户用任意方式登录（账号密码、短信、扫码、QQ / 微信 / 微博等），
// 安全验证（滑块等）由用户自己在页面里完成；客户端看到 .baidu.com 域下出现 BDUSS 后，再打开一次
// passport 的 auth 地址让百度把网盘的 STOKEN 写到 pan.baidu.com 域，然后把 baidu.com 及子域名下的 Cookie 提交回来。
// 驱动只取 BDUSS、STOKEN（优先 pan.baidu.com 域）、PTOKEN（passport.baidu.com 域），丢弃其他域名的 Cookie，
// 调网盘接口确认有效后拼成与扫码登录相同的 cookie 配置，之后的文件操作完全复用网页模式。

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	// webLoginURL 是百度账号的网页登录页（tpl=netdisk 表示登录百度网盘，登录后回到网盘首页）。2026-12-04 查证。
	webLoginURL = "https://passport.baidu.com/v2/?login&tpl=netdisk&u=https%3A%2F%2Fpan.baidu.com%2Fdisk%2Fmain"
	// stokenURL：已登录时打开它，passport 会带着 netdisk 的 STOKEN 重定向回 pan.baidu.com（STOKEN 写在 pan.baidu.com 域）。
	stokenURL = "https://passport.baidu.com/v3/login/api/auth/?return_type=5&tpl=netdisk&u=https%3A%2F%2Fpan.baidu.com%2Fdisk%2Fhome"
	// webLoginTimeout 是内嵌登录页的建议超时（秒）。
	webLoginTimeout = 900
)

// webLoginSpec 是下发给客户端的内嵌登录页描述。
func webLoginSpec() vfs.WebViewSpec {
	return vfs.WebViewSpec{
		URL:            webLoginURL,
		SuccessCookies: []vfs.WebViewCookieRule{{Domain: "baidu.com", Name: "BDUSS"}},
		AfterURLs:      []string{stokenURL},
		CookieDomains:  []string{"baidu.com"},
		// 只能按地址读 Cookie 的平台：网盘（STOKEN 在这里）、账号中心（PTOKEN）、主站（BDUSS 在 .baidu.com）。
		CookieURLs: []string{"https://pan.baidu.com/", "https://passport.baidu.com/", "https://www.baidu.com/"},
		TimeoutSec: webLoginTimeout,
	}
}

func startWebViewAuth(deps vfs.Deps, ep endpoints) vfs.AuthSession {
	return vfs.NewWebViewSession(webLoginSpec(), "请在打开的百度登录页里登录（账号密码、短信、扫码或第三方账号均可），安全验证请按页面提示完成",
		func(ctx context.Context, r vfs.WebViewResult) (map[string]any, error) {
			cookie, err := cookieFromWebView(r)
			if err != nil {
				return nil, err
			}
			name, err := verifyCookie(ctx, deps.HTTPClient, ep, cookie)
			if err != nil {
				return nil, err
			}
			return map[string]any{"login_mode": modeWebLogin, "cookie": cookie, "username": name}, nil
		})
}

// cookieFromWebView 从提交的 Cookie 里取百度网盘需要的几项，拼成配置里的 cookie 字符串。
// 只接受 baidu.com 及其子域名的 Cookie，其他域名的一律丢弃。
func cookieFromWebView(r vfs.WebViewResult) (string, error) {
	cs := r.CookiesFor("baidu.com")
	anyCookie := func(vfs.WebCookie) bool { return true }
	bduss := vfs.PickCookie(cs, "BDUSS", []string{"baidu.com", "pan.baidu.com", "passport.baidu.com"}, anyCookie)
	if bduss == "" {
		return "", vfs.Errorf("auth", "", vfs.ErrAuthExpired, "没有取到百度登录凭据（BDUSS），请确认已在登录页里登录成功后再试")
	}
	// passport.baidu.com 域下的 STOKEN 属于账号中心，不能用于网盘，不取。
	stoken := vfs.PickCookie(cs, "STOKEN", []string{"pan.baidu.com"}, func(c vfs.WebCookie) bool {
		return !vfs.CookieDomainMatch(c.Domain, "passport.baidu.com")
	})
	ptoken := vfs.PickCookie(cs, "PTOKEN", []string{"passport.baidu.com", "baidu.com"}, anyCookie)
	parts := []string{"BDUSS=" + bduss}
	if stoken != "" {
		parts = append(parts, "STOKEN="+stoken)
	}
	if ptoken != "" {
		parts = append(parts, "PTOKEN="+ptoken)
	}
	return strings.Join(parts, "; "), nil
}

func startCookieAuth(deps vfs.Deps, ep endpoints) vfs.AuthSession {
	f := vfs.Field{Key: "cookie", Label: "百度网盘 Cookie", LabelEN: "Baidu Netdisk cookie", Type: "textarea", Secret: true, Required: true,
		Placeholder: "BDUSS=...; STOKEN=...",
		Help:        "在已登录 pan.baidu.com 的浏览器里打开开发者工具（网络面板），复制任一网盘请求的请求头 Cookie 整段粘贴（至少包含 BDUSS；分享功能还需要 STOKEN）。",
		HelpEN:      "Paste the whole Cookie request header from a browser signed in to pan.baidu.com (at least BDUSS; STOKEN is needed for sharing)."}
	return vfs.NewInputSession([]vfs.Field{f}, "粘贴已登录百度网盘的浏览器 Cookie", func(ctx context.Context, in map[string]string) (map[string]any, error) {
		cookie := normalizeCookie(in["cookie"])
		if !cookieHas(cookie, "BDUSS") {
			return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "Cookie 里没有 BDUSS")
		}
		if len(cookie) > 16<<10 || strings.ContainsAny(cookie, "\r\n") {
			return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "Cookie 格式不正确")
		}
		name, err := verifyCookie(ctx, deps.HTTPClient, ep, cookie)
		if err != nil {
			return nil, err
		}
		return map[string]any{"login_mode": modeCookie, "cookie": cookie, "username": name}, nil
	})
}

// verifyCookie 用 Cookie 调一次网盘接口（gettemplatevariable）确认登录有效，返回百度账号名（可能为空）。
// 2026-12-04 用真实账号确认 fields 里可以要 username。
func verifyCookie(ctx context.Context, hc *http.Client, ep endpoints, cookie string) (string, error) {
	if hc == nil {
		return "", vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "缺少网络客户端")
	}
	c := &client{web: true, ep: ep, hc: hc, cookie: cookie}
	var res struct {
		Result struct {
			Bdstoken string `json:"bdstoken"`
			Username string `json:"username"`
		} `json:"result"`
	}
	q := url.Values{"fields": {`["bdstoken","token","uk","username"]`}}
	err := c.callOnce(ctx, http.MethodGet, ep.Pan+"/api/gettemplatevariable", q, nil, "", &res)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.authInvalid() {
			return "", vfs.Errorf("auth", "", vfs.ErrAuthExpired, "百度网盘没有接受这组登录凭据，请重新登录")
		}
		if errors.As(err, &ae) {
			return "", wrapErr("auth", "", err)
		}
		return "", vfs.Errorf("auth", "", vfs.ErrUnavailable, "确认登录状态失败：%s", netErrText(err))
	}
	if res.Result.Bdstoken == "" {
		return "", vfs.Errorf("auth", "", vfs.ErrAuthExpired, "百度网盘没有接受这组登录凭据，请重新登录")
	}
	return res.Result.Username, nil
}
