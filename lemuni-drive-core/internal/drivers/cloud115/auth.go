package cloud115

// 交互登录：开放平台设备码扫码授权（open_qrcode，PKCE）与粘贴 refresh_token（paste_token）。
//
// 扫码授权流程（115 开放平台文档，2026-12 查证）：
//  1. POST passportapi.115.com/open/authDeviceCode（client_id = AppID、code_challenge = base64(sha256(code_verifier))、
//     code_challenge_method = sha256）得到 uid、time、sign 与二维码内容 qrcode；
//  2. 用 115 App 扫码确认；轮询 qrcodeapi.115.com/get/status/?uid&time&sign，status：0 等待、1 已扫码、2 已确认、-1 过期、-2 取消；
//  3. POST passportapi.115.com/open/deviceCodeToToken（uid、code_verifier）换 access_token / refresh_token。

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const qrTimeout = 5 * time.Minute

func (driver) StartAuth(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.AuthSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	ep := currentEndpoints()
	switch cfg.String("login_mode") {
	case modeToken:
		return startPaste(ep, deps.HTTPClient), nil
	case modeQR, "":
		appID := cfg.String("app_id")
		if appID == "" || len(appID) > 64 || strings.ContainsAny(appID, " /?&#") {
			return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "请先填写 115 开放平台应用的 AppID")
		}
		return startQR(ctx, ep, deps.HTTPClient, appID)
	}
	return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "未知的登录方式")
}

// finishTokens 把令牌整理成配置字段，并查询用户信息确认可用。
func finishTokens(ctx context.Context, ep endpoints, hc *http.Client, t tokenResp, mode string) (map[string]any, error) {
	res := t.result()
	res["login_mode"] = mode
	c := &client{ep: ep, hc: hc, access: t.AccessToken}
	c.expiry, _ = time.Parse(time.RFC3339, res["token_expiry"].(string))
	b := &backend{c: c, root: "0"}
	u, err := b.user(ctx)
	if err != nil {
		return nil, err
	}
	if u.UserID != "" {
		res["user_id"] = string(u.UserID)
	}
	if u.UserName != "" && len(u.UserName) < 256 {
		res["user_name"] = u.UserName
	}
	return res, nil
}

// ---------- 粘贴 refresh_token ----------

func startPaste(ep endpoints, hc *http.Client) vfs.AuthSession {
	f := vfs.Field{Key: "refresh_token", Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, Required: true,
		Help:   "115 开放平台授权得到的 refresh_token。粘贴后驱动会立即续期一次，原来的 refresh_token 随即失效（这是 115 的规则）。",
		HelpEN: "A 115 open platform refresh token. It is renewed immediately, which invalidates the pasted one."}
	return vfs.NewInputSession([]vfs.Field{f}, "粘贴 115 开放平台的 refresh_token", func(ctx context.Context, in map[string]string) (map[string]any, error) {
		rt := strings.Trim(strings.TrimSpace(in["refresh_token"]), `"'`)
		if len(rt) < 16 || len(rt) > 4096 || strings.ContainsAny(rt, " \t;") {
			return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "refresh_token 格式不正确")
		}
		t, err := refreshToken(ctx, ep, hc, rt)
		if err != nil {
			return nil, err
		}
		return finishTokens(ctx, ep, hc, t, modeToken)
	})
}

// ---------- 扫码 ----------

type qrSession struct {
	ep       endpoints
	hc       *http.Client
	verifier string
	uid      string
	time     string
	sign     string

	mu     sync.Mutex
	step   vfs.AuthStep
	result map[string]any
}

func pkce() (verifier, challenge string) {
	verifier = netdisk.RandHex(32)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.StdEncoding.EncodeToString(sum[:])
}

func startQR(ctx context.Context, ep endpoints, hc *http.Client, appID string) (vfs.AuthSession, error) {
	v, ch := pkce()
	var r struct {
		UID    string  `json:"uid"`
		Time   flexStr `json:"time"`
		QRCode string  `json:"qrcode"`
		Sign   string  `json:"sign"`
	}
	if err := passportPost(ctx, hc, ep.Passport+"/open/authDeviceCode",
		url.Values{"client_id": {appID}, "code_challenge": {ch}, "code_challenge_method": {"sha256"}}, &r); err != nil {
		if vfs.KindOf(err) == vfs.ErrAuthExpired {
			return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "115 开放平台拒绝了这个 AppID，请确认应用已通过审核")
		}
		return nil, err
	}
	if r.UID == "" || r.QRCode == "" || r.Sign == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s没有返回二维码", name)
	}
	s := &qrSession{ep: ep, hc: hc, verifier: v, uid: r.UID, time: string(r.Time), sign: r.Sign}
	s.step = vfs.AuthStep{Kind: "qrcode", QRContent: r.QRCode, Status: "waiting_scan", Message: "请用 115 App 扫码并确认授权",
		ExpiresAt: time.Now().Add(qrTimeout), PollAfter: 2 * time.Second}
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
	u := s.ep.QRCode + "/get/status/?" + url.Values{"uid": {s.uid}, "time": {s.time}, "sign": {s.sign}}.Encode()
	resp, err := netdisk.Do(ctx, s.hc, "auth", name, true, func() (*http.Request, error) { return http.NewRequest(http.MethodGet, u, nil) })
	if err != nil {
		return s.step, err
	}
	var r struct {
		Data struct {
			Status flexInt `json:"status"`
			Msg    string  `json:"msg"`
		} `json:"data"`
	}
	if json.Unmarshal(resp.Body, &r) != nil {
		return s.step, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s扫码状态接口返回了无法识别的内容", name)
	}
	switch r.Data.Status {
	case 1:
		s.step.Status = "scanned"
		s.step.Message = "已扫码，请在手机上确认授权"
	case 2:
		var t tokenResp
		if err := passportPost(ctx, s.hc, s.ep.Passport+"/open/deviceCodeToToken", url.Values{"uid": {s.uid}, "code_verifier": {s.verifier}}, &t); err != nil {
			if vfs.KindOf(err) == vfs.ErrAuthExpired {
				s.step = vfs.AuthStep{Kind: "failed", Message: "115 网盘没有发放令牌，请重新扫码"}
				return s.step, nil
			}
			return s.step, err
		}
		if t.AccessToken == "" || t.RefreshToken == "" {
			s.step = vfs.AuthStep{Kind: "failed", Message: "115 网盘没有返回令牌，请重新扫码"}
			return s.step, nil
		}
		res, err := finishTokens(ctx, s.ep, s.hc, t, modeQR)
		if err != nil {
			return s.step, err
		}
		s.result = res
		s.step = vfs.AuthStep{Kind: "done", Status: "confirmed", Message: "登录成功"}
	case -1:
		s.step = vfs.AuthStep{Kind: "expired", Message: "二维码已过期，请刷新"}
	case -2:
		s.step = vfs.AuthStep{Kind: "failed", Message: "已在手机上取消授权"}
	}
	return s.step, nil
}
