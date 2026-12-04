package pan123

// 交互登录：第三方应用授权（oauth_web，内嵌官方授权页）与粘贴 access_token（paste_token）。
//
// oauth_web：客户端在内嵌浏览器里打开 123 云盘的授权页（地址见 endpoints.Authorize），用户在官方页面里登录
// （账号密码、短信、扫码由用户自己完成）并同意授权；123 云盘跳到应用登记的回调地址并带上 code 与 state。
// 客户端在主框架里执行 successJS（只读），读到 code 即判定成功并提交；驱动用 code 换 access_token / refresh_token。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const oauthScope = "user:base,file:all:read,file:all:write"

func (driver) StartAuth(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.AuthSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	ep := currentEndpoints()
	switch loginMode(cfg) {
	case modeOAuth:
		return startOAuth(ep, deps, cfg)
	case modeToken:
		return startPaste(ep, deps), nil
	}
	return nil, vfs.Errorf("auth", "", vfs.ErrNotSupported, "开发者密钥方式不需要交互登录，填写 client_id 与 client_secret 即可")
}

// successJS 生成判定脚本：当前地址以回调地址开头且带 code 时返回 {code, state}。
func successJS(redirect string) string {
	r, _ := json.Marshal(redirect)
	return `(function(){try{var r=` + string(r) + `;var h=location.href;if(h.indexOf(r)!==0)return '';` +
		`var u=new URL(h);var c=u.searchParams.get('code');if(!c)return '';` +
		`return JSON.stringify({code:c,state:u.searchParams.get('state')||''});}catch(e){return ''}})()`
}

func startOAuth(ep endpoints, deps vfs.Deps, cfg vfs.Config) (vfs.AuthSession, error) {
	if err := cfg.Require("client_id", "client_secret", "redirect_uri"); err != nil {
		return nil, err
	}
	redirect := cfg.String("redirect_uri")
	if !validRedirect(redirect) {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "回调地址必须是 https 地址")
	}
	clientID, secret := cfg.String("client_id"), cfg.Raw("client_secret")
	state := netdisk.RandHex(16)
	q := url.Values{"client_id": {clientID}, "redirect_uri": {redirect}, "scope": {oauthScope}, "state": {state}, "response_type": {"code"}}
	spec := vfs.WebViewSpec{URL: ep.Authorize + "?" + q.Encode(), SuccessJS: successJS(redirect), TimeoutSec: 900}
	return vfs.NewWebViewSession(spec, "请在打开的 123 云盘页面里登录并同意授权（账号密码、短信或扫码均可），安全验证请按页面提示完成",
		func(ctx context.Context, r vfs.WebViewResult) (map[string]any, error) {
			code, st := parseCodeResult(r.Result)
			if code == "" {
				// 有的平台在回调页加载失败时读不到页面脚本结果：退而从最后的地址里取
				if strings.HasPrefix(r.URL, redirect) {
					if u, err := url.Parse(r.URL); err == nil {
						code, st = u.Query().Get("code"), u.Query().Get("state")
					}
				}
			}
			if code == "" || len(code) > 512 {
				return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "没有取到授权码，请确认已在页面里同意授权")
			}
			if st != state {
				return nil, vfs.Errorf("auth", "", vfs.ErrPermission, "授权回调的 state 不匹配，请重新登录")
			}
			t, err := oauthExchange(ctx, ep, deps.HTTPClient, url.Values{"client_id": {clientID}, "client_secret": {secret},
				"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect}})
			if err != nil {
				return nil, err
			}
			res := t.result()
			res["login_mode"] = modeOAuth
			fillUser(ctx, ep, deps, t.AccessToken, res)
			return res, nil
		}), nil
}

func parseCodeResult(s string) (code, state string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	var v struct {
		Code  string `json:"code"`
		State string `json:"state"`
	}
	if json.Unmarshal([]byte(s), &v) != nil {
		return "", ""
	}
	return v.Code, v.State
}

func startPaste(ep endpoints, deps vfs.Deps) vfs.AuthSession {
	f := vfs.Field{Key: "access_token", Label: "Access Token", LabelEN: "Access token", Type: "password", Secret: true, Required: true,
		Help:   "123 云盘开放平台签发的 access_token（开发者密钥换得的，或第三方应用授权得到的）。令牌到期后需要重新粘贴。",
		HelpEN: "An access token issued by the 123Pan open platform. Paste a new one when it expires."}
	return vfs.NewInputSession([]vfs.Field{f}, "粘贴 123 云盘开放平台的 access_token", func(ctx context.Context, in map[string]string) (map[string]any, error) {
		tok := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(in["access_token"]), "Bearer "))
		if !validToken(tok) {
			return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "access_token 格式不正确")
		}
		res := map[string]any{"access_token": tok, "login_mode": modeToken, "token_expiry": ""}
		if err := fillUser(ctx, ep, deps, tok, res); err != nil {
			if vfs.KindOf(err) == vfs.ErrAuthExpired {
				return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "123 云盘没有接受这个令牌，请确认它有效且未过期")
			}
			return nil, err
		}
		return res, nil
	})
}

// validToken 判断令牌形状（JWT 等：字母数字与 . _ - + / =，长度 16～8192）。
func validToken(s string) bool {
	if len(s) < 16 || len(s) > 8192 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-+/=", r)) {
			return false
		}
	}
	return true
}

// fillUser 用令牌查询用户信息，把 uid、昵称写进结果；令牌无效时返回 ErrAuthExpired。
func fillUser(ctx context.Context, ep endpoints, deps vfs.Deps, tok string, res map[string]any) error {
	c := newClient(ep, vfs.Deps{HTTPClient: deps.HTTPClient}, vfs.Config{"access_token": tok}, modeToken)
	var u userInfo
	if err := c.call(ctx, http.MethodGet, "/api/v1/user/info", nil, nil, &u, true); err != nil {
		return err
	}
	if u.UID != 0 {
		res["uid"] = strconv.FormatInt(u.UID, 10)
	}
	if u.Nickname != "" && len(u.Nickname) < 256 {
		res["nickname"] = u.Nickname
	}
	return nil
}
