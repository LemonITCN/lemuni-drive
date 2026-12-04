package aliyundrive

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 扫码二维码在本地的有效期（服务端过期会先告诉我们，这里只是兜底）。
const qrLifetime = 5 * time.Minute

const pollInterval = 2 * time.Second

func (driver) StartAuth(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.AuthSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	ep := currentEndpoints()
	if loginMode(cfg) == modeOpen {
		if err := cfg.Require("client_id", "client_secret"); err != nil {
			return nil, err
		}
		return startOpenAuth(ctx, ep, deps.HTTPClient, cfg.String("client_id"), cfg.Raw("client_secret"))
	}
	switch cfg.String("login_mode") {
	case modeWebLogin:
		return startWebViewAuth(ep, deps.HTTPClient), nil
	case modeToken:
		return startTokenAuth(ep, deps.HTTPClient), nil
	}
	return startWebAuth(ctx, ep, deps.HTTPClient)
}

// ---------- 网页扫码 ----------

type webAuth struct {
	mu     sync.Mutex
	hc     *http.Client
	ep     endpoints
	t, ck  string
	step   vfs.AuthStep
	result map[string]any
}

func passportQuery(extra string) string {
	q := url.Values{}
	q.Set("appName", "aliyun_drive")
	q.Set("fromSite", "52")
	q.Set("appEntrance", "web")
	q.Set("isMobile", "false")
	q.Set("lang", "zh_CN")
	q.Set("_bx-v", "2.0.31")
	s := q.Encode()
	if extra != "" {
		s += "&" + extra
	}
	return s
}

// jsonString 把可能是数字或字符串的 JSON 值转成字符串。
func jsonString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&n) == nil {
		return n.String()
	}
	return ""
}

func doJSON(ctx context.Context, hc *http.Client, req *http.Request, out any) (int, error) {
	resp, err := hc.Do(req)
	if err != nil {
		return 0, netErr("auth", "", err)
	}
	data, err := readBody(resp)
	if err != nil {
		return resp.StatusCode, netErr("auth", "", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, classify("auth", "", parseAPIError(resp.StatusCode, data))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, vfs.Errorf("auth", "", vfs.ErrUnavailable, "登录接口返回了无法解析的响应")
		}
	}
	return resp.StatusCode, nil
}

func startWebAuth(ctx context.Context, ep endpoints, hc *http.Client) (*webAuth, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.Passport+"/newlogin/qrcode/generate.do?"+passportQuery(""), nil)
	if err != nil {
		return nil, vfs.Wrap("auth", "", vfs.ErrInvalidConfig, err)
	}
	webHeaders(req.Header)
	var r struct {
		Content struct {
			Data struct {
				T           json.RawMessage `json:"t"`
				CK          string          `json:"ck"`
				CodeContent string          `json:"codeContent"`
			} `json:"data"`
		} `json:"content"`
	}
	if _, err := doJSON(ctx, hc, req, &r); err != nil {
		return nil, err
	}
	d := r.Content.Data
	if d.CodeContent == "" || d.CK == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "阿里云盘没有返回登录二维码")
	}
	a := &webAuth{hc: hc, ep: ep, t: jsonString(d.T), ck: d.CK}
	a.step = vfs.AuthStep{Kind: "qrcode", QRContent: d.CodeContent, Status: "waiting_scan",
		Message: "请用阿里云盘 App 扫码登录", ExpiresAt: time.Now().Add(qrLifetime), PollAfter: pollInterval}
	return a, nil
}

func (a *webAuth) Current() vfs.AuthStep {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.step
}

func (a *webAuth) Result() map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.result
}

func (a *webAuth) Close() {}

func (a *webAuth) Poll(ctx context.Context, _ map[string]string) (vfs.AuthStep, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch a.step.Kind {
	case "done", "failed", "expired":
		return a.step, nil
	}
	if time.Now().After(a.step.ExpiresAt) {
		a.step = vfs.AuthStep{Kind: "expired", Message: "二维码已过期，请刷新"}
		return a.step, nil
	}
	form := url.Values{}
	form.Set("t", a.t)
	form.Set("ck", a.ck)
	form.Set("appName", "aliyun_drive")
	form.Set("appEntrance", "web")
	form.Set("isMobile", "false")
	form.Set("lang", "zh_CN")
	form.Set("fromSite", "52")
	form.Set("navlanguage", "zh-CN")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.ep.Passport+"/newlogin/qrcode/query.do?"+passportQuery(""), strings.NewReader(form.Encode()))
	if err != nil {
		return a.step, vfs.Wrap("auth", "", vfs.ErrInvalidConfig, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	webHeaders(req.Header)
	var r struct {
		Content struct {
			Data struct {
				Status string `json:"qrCodeStatus"`
				BizExt string `json:"bizExt"`
			} `json:"data"`
		} `json:"content"`
	}
	if _, err := doJSON(ctx, a.hc, req, &r); err != nil {
		return a.step, err
	}
	switch r.Content.Data.Status {
	case "NEW", "":
		a.step.Status = "waiting_scan"
	case "SCANED", "SCANNED":
		a.step.Status = "scanned"
		a.step.Message = "已扫码，请在手机上确认登录"
	case "CONFIRMED":
		res, err := decodeBizExt(r.Content.Data.BizExt)
		if err != nil {
			a.step = vfs.AuthStep{Kind: "failed", Message: err.Error()}
			return a.step, nil
		}
		// 扫码结果里没有昵称时用换令牌接口补上（同时确认令牌有效；失败不影响登录，只是界面显示不出账号名）。
		if res["nickname"] == nil {
			if rt, _ := res["refresh_token"].(string); rt != "" {
				if ex, err := exchangeWebToken(ctx, a.ep, a.hc, rt); err == nil {
					for k, v := range ex {
						res[k] = v
					}
				}
			}
		}
		a.result = res
		a.step = vfs.AuthStep{Kind: "done", Status: "confirmed", Message: "登录成功"}
	case "EXPIRED":
		a.step = vfs.AuthStep{Kind: "expired", Message: "二维码已过期，请刷新"}
	case "CANCELED", "CANCELLED":
		a.step = vfs.AuthStep{Kind: "failed", Message: "已在手机上取消登录"}
	default:
		a.step = vfs.AuthStep{Kind: "failed", Message: "登录失败：" + sanitizeMsg(r.Content.Data.Status)}
	}
	return a.step, nil
}

// decodeBizExt 解出扫码确认后的登录结果（base64 编码的 JSON）。
func decodeBizExt(s string) (map[string]any, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		if raw, err = base64.RawStdEncoding.DecodeString(strings.TrimSpace(s)); err != nil {
			return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "登录结果无法解析")
		}
	}
	var biz struct {
		Result struct {
			RefreshToken string `json:"refreshToken"`
			UserID       string `json:"userId"`
			NickName     string `json:"nickName"`
			UserName     string `json:"userName"`
		} `json:"pds_login_result"`
	}
	if err := json.Unmarshal(raw, &biz); err != nil || biz.Result.RefreshToken == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "登录结果里没有 refresh_token")
	}
	nick := biz.Result.NickName
	if nick == "" {
		nick = biz.Result.UserName
	}
	res := map[string]any{"refresh_token": biz.Result.RefreshToken}
	if biz.Result.UserID != "" {
		res["user_id"] = biz.Result.UserID
	}
	if nick != "" {
		res["nickname"] = nick
	}
	return res, nil
}

// ---------- 开放平台扫码授权 ----------

type openAuth struct {
	mu           sync.Mutex
	hc           *http.Client
	ep           endpoints
	clientID     string
	clientSecret string
	sid          string
	step         vfs.AuthStep
	result       map[string]any
}

func startOpenAuth(ctx context.Context, ep endpoints, hc *http.Client, clientID, secret string) (*openAuth, error) {
	body, _ := json.Marshal(map[string]any{
		"client_id":     clientID,
		"client_secret": secret,
		"scopes":        []string{"user:base", "file:all:read", "file:all:write"},
		"width":         430,
		"height":        430,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.Open+"/oauth/authorize/qrcode", bytes.NewReader(body))
	if err != nil {
		return nil, vfs.Wrap("auth", "", vfs.ErrInvalidConfig, err)
	}
	req.Header.Set("Content-Type", "application/json")
	var r struct {
		QRCodeURL string `json:"qrCodeUrl"`
		SID       string `json:"sid"`
	}
	status, err := doJSON(ctx, hc, req, &r)
	if err != nil {
		if status >= 400 && status < 500 && status != 429 {
			return nil, &vfs.Error{Op: "auth", Kind: vfs.ErrInvalidConfig, Message: "开放平台拒绝了授权请求，请检查 client_id 与 client_secret", Err: err}
		}
		return nil, err
	}
	if r.SID == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "开放平台没有返回二维码")
	}
	a := &openAuth{hc: hc, ep: ep, clientID: clientID, clientSecret: secret, sid: r.SID}
	a.step = vfs.AuthStep{Kind: "qrcode", QRContent: ep.OpenQR + url.QueryEscape(r.SID), Status: "waiting_scan",
		Message: "请用阿里云盘 App 扫码授权", ExpiresAt: time.Now().Add(qrLifetime), PollAfter: pollInterval}
	return a, nil
}

func (a *openAuth) Current() vfs.AuthStep {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.step
}

func (a *openAuth) Result() map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.result
}

func (a *openAuth) Close() {}

func (a *openAuth) Poll(ctx context.Context, _ map[string]string) (vfs.AuthStep, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch a.step.Kind {
	case "done", "failed", "expired":
		return a.step, nil
	}
	if time.Now().After(a.step.ExpiresAt) {
		a.step = vfs.AuthStep{Kind: "expired", Message: "二维码已过期，请刷新"}
		return a.step, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.ep.Open+"/oauth/qrcode/"+url.PathEscape(a.sid)+"/status", nil)
	if err != nil {
		return a.step, vfs.Wrap("auth", "", vfs.ErrInvalidConfig, err)
	}
	var r struct {
		Status   string `json:"status"`
		AuthCode string `json:"authCode"`
	}
	if _, err := doJSON(ctx, a.hc, req, &r); err != nil {
		return a.step, err
	}
	switch r.Status {
	case "WaitLogin", "":
		a.step.Status = "waiting_scan"
	case "ScanSuccess":
		a.step.Status = "scanned"
		a.step.Message = "已扫码，请在手机上确认授权"
	case "LoginSuccess":
		if r.AuthCode == "" {
			a.step = vfs.AuthStep{Kind: "failed", Message: "开放平台没有返回授权码"}
			return a.step, nil
		}
		var tr tokenResp
		err := postPlain(ctx, a.hc, a.ep.Open+"/oauth/access_token", map[string]any{
			"client_id": a.clientID, "client_secret": a.clientSecret,
			"grant_type": "authorization_code", "code": r.AuthCode,
		}, &tr)
		if err != nil {
			a.step = vfs.AuthStep{Kind: "failed", Message: "换取令牌失败，请重试"}
			return a.step, nil
		}
		if tr.RefreshToken == "" {
			a.step = vfs.AuthStep{Kind: "failed", Message: "开放平台没有返回 refresh_token"}
			return a.step, nil
		}
		res := map[string]any{"refresh_token": tr.RefreshToken}
		if tr.AccessToken != "" {
			a.fillUser(ctx, tr.AccessToken, res)
		}
		a.result = res
		a.step = vfs.AuthStep{Kind: "done", Status: "confirmed", Message: "授权成功"}
	case "QRCodeExpired":
		a.step = vfs.AuthStep{Kind: "expired", Message: "二维码已过期，请刷新"}
	default:
		a.step = vfs.AuthStep{Kind: "failed", Message: "授权失败：" + sanitizeMsg(r.Status)}
	}
	return a.step, nil
}

// fillUser 尽量补上用户 ID 与昵称（失败不影响登录）。
func (a *openAuth) fillUser(ctx context.Context, tok string, res map[string]any) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.ep.Open+openPaths[opUser], strings.NewReader("{}"))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	var u struct {
		UserID string `json:"user_id"`
		Name   string `json:"name"`
	}
	if _, err := doJSON(ctx, a.hc, req, &u); err != nil {
		return
	}
	if u.UserID != "" {
		res["user_id"] = u.UserID
	}
	if u.Name != "" {
		res["nickname"] = u.Name
	}
}
