package aliyundrive

// 内嵌阿里云盘官方登录页（web_login）与粘贴 refresh_token（paste_token）两种登录方式（docs/drivers/aliyundrive.md §1）。
//
// web_login：客户端在内嵌浏览器里打开 www.alipan.com/sign/in，用户用任意方式登录（账号密码、短信、扫码、第三方），
// 安全验证由用户自己在页面里完成。阿里云盘网页版登录成功后把令牌 JSON 存在 www.alipan.com 源的
// sessionStorage 或 localStorage 的 token 键里（勾选「记住登录」时在 localStorage），其中有 refresh_token。
// 客户端在主框架里执行 webLoginJS（只读），拿到非空结果即判定成功并提交；驱动用它走网页模式的换令牌接口确认有效，
// 保存换回来的新 refresh_token。之后的设备会话、文件操作与扫码登录完全相同。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	// webLoginURL 是阿里云盘网页版登录页（2026-12-04 查证；页面脚本 g.alicdn.com/aliyun-drive-fe/h5-sign/1.1.4）。
	webLoginURL = "https://www.alipan.com/sign/in"
	// webLoginJS 在页面主框架里执行：读网页版保存的令牌，只返回 refresh_token 与用户信息（不返回 access_token）。
	// 不在 www.alipan.com 源上（例如还停在登录框所在的 passport 页面）时读不到，返回空串。
	webLoginJS = `(function(){try{var s=sessionStorage.getItem('token')||localStorage.getItem('token');` +
		`if(!s)return '';var t=JSON.parse(s);if(!t||typeof t.refresh_token!=='string'||!t.refresh_token)return '';` +
		`return JSON.stringify({refresh_token:t.refresh_token,user_id:t.user_id||'',nick_name:t.nick_name||''});}catch(e){return ''}})()`
	webLoginTimeout = 900
)

func webLoginSpec() vfs.WebViewSpec {
	return vfs.WebViewSpec{URL: webLoginURL, SuccessJS: webLoginJS, TimeoutSec: webLoginTimeout}
}

func startWebViewAuth(ep endpoints, hc *http.Client) vfs.AuthSession {
	return vfs.NewWebViewSession(webLoginSpec(), "请在打开的阿里云盘登录页里登录（账号密码、短信、扫码或第三方账号均可），安全验证请按页面提示完成",
		func(ctx context.Context, r vfs.WebViewResult) (map[string]any, error) {
			rt, uid, nick := parseWebLoginResult(r.Result)
			if rt == "" {
				return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "没有取到阿里云盘的登录令牌，请确认已在登录页里登录成功后再试")
			}
			res, err := exchangeWebToken(ctx, ep, hc, rt)
			if err != nil {
				return nil, err
			}
			fillIfEmpty(res, "user_id", uid)
			fillIfEmpty(res, "nickname", nick)
			res["login_mode"] = modeWebLogin
			return res, nil
		})
}

func startTokenAuth(ep endpoints, hc *http.Client) vfs.AuthSession {
	f := vfs.Field{Key: "refresh_token", Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, Required: true,
		Help: "在已登录阿里云盘网页版（www.alipan.com）的浏览器里打开开发者工具，在控制台执行 " +
			"JSON.parse(localStorage.token || sessionStorage.token).refresh_token ，复制结果（不含引号）。" +
			"开放平台工具得到的令牌不能用在这里。",
		HelpEN: "In a browser signed in to www.alipan.com, run JSON.parse(localStorage.token || sessionStorage.token).refresh_token in the developer console and paste the value (without quotes)."}
	return vfs.NewInputSession([]vfs.Field{f}, "粘贴阿里云盘网页版的 refresh_token", func(ctx context.Context, in map[string]string) (map[string]any, error) {
		rt := strings.Trim(strings.TrimSpace(in["refresh_token"]), `"'`)
		if !validToken(rt) {
			return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "refresh_token 格式不正确")
		}
		res, err := exchangeWebToken(ctx, ep, hc, rt)
		if err != nil {
			return nil, err
		}
		res["login_mode"] = modeToken
		return res, nil
	})
}

// parseWebLoginResult 解析脚本返回值：JSON {refresh_token, user_id, nick_name}，也接受单独的令牌字符串。
func parseWebLoginResult(s string) (rt, uid, nick string) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") {
		var v struct {
			RefreshToken string `json:"refresh_token"`
			UserID       string `json:"user_id"`
			NickName     string `json:"nick_name"`
		}
		if json.Unmarshal([]byte(s), &v) != nil {
			return "", "", ""
		}
		s, uid, nick = v.RefreshToken, v.UserID, v.NickName
	}
	s = strings.Trim(s, `"'`)
	if !validToken(s) {
		return "", "", ""
	}
	if len(uid) > 128 {
		uid = ""
	}
	if len(nick) > 256 {
		nick = ""
	}
	return s, uid, nick
}

// validToken 判断 refresh_token 的形状（只允许字母、数字与 . _ -，长度 16～4096）。
func validToken(s string) bool {
	if len(s) < 16 || len(s) > 4096 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// exchangeWebToken 用网页模式的换令牌接口确认 refresh_token 有效，返回要写进配置的字段（换回来的新 refresh_token）。
func exchangeWebToken(ctx context.Context, ep endpoints, hc *http.Client, rt string) (map[string]any, error) {
	if hc == nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	var tr tokenResp
	if err := postPlain(ctx, hc, ep.Auth+"/v2/account/token", map[string]any{"grant_type": "refresh_token", "refresh_token": rt}, &tr); err != nil {
		if errors.Is(err, vfs.ErrAuthExpired) {
			return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "阿里云盘没有接受这个令牌，请确认是网页版的 refresh_token，或重新登录")
		}
		return nil, err
	}
	if tr.AccessToken == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "阿里云盘没有接受这个令牌，请重新登录")
	}
	res := map[string]any{"refresh_token": rt}
	if tr.RefreshToken != "" {
		res["refresh_token"] = tr.RefreshToken
	}
	fillIfEmpty(res, "user_id", tr.UserID)
	fillIfEmpty(res, "nickname", tr.NickName)
	return res, nil
}

func fillIfEmpty(m map[string]any, k, v string) {
	if v == "" {
		return
	}
	if cur, _ := m[k].(string); cur == "" {
		m[k] = v
	}
}
