package baidu

// 开放平台设备码授权与令牌刷新。改写自同作者 MIT 仓库 Lemi 的 lemi-service/internal/backup/target/baidu.go。
// access_token 30 天；refresh_token 10 年且只能用一次，刷新成功或失败旧值都作废，所以新令牌必须先经
// Deps.SaveConfig 写盘成功才使用；同一实例的刷新串行，同进程的多个实例共享刚换到的新令牌。

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 令牌剩余有效期少于这个时长时主动刷新。
const refreshBefore = 24 * time.Hour

type oauthResp struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	ExpiresIn        bdInt  `json:"expires_in"`
	Scope            string `json:"scope"`
	DeviceCode       string `json:"device_code"`
	UserCode         string `json:"user_code"`
	VerificationURL  string `json:"verification_url"`
	QRCodeURL        string `json:"qrcode_url"`
	Interval         bdInt  `json:"interval"`
}

type token struct {
	Access, Refresh string
	ExpiresAt       int64 // Unix 秒
}

var (
	errAuthPending = errors.New("等待用户在百度网盘完成授权")
	errSlowDown    = fmt.Errorf("轮询过于频繁：%w", errAuthPending)
	errExpiredCode = errors.New("授权码已过期，请重新发起授权")
)

func oauthGet(ctx context.Context, hc *http.Client, endpoint string, q url.Values) (*oauthResp, error) {
	resp, err := doHTTP(ctx, hc, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+q.Encode(), nil)
		if err != nil {
			return nil, errors.New("百度网盘授权服务地址不正确") // 不带原始错误：URL 里有密钥
		}
		req.Header.Set("User-Agent", openAPIUserAgent)
		return req, nil
	})
	if err != nil {
		return nil, fmt.Errorf("连接百度网盘授权服务失败：%s", netErrText(err))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("连接百度网盘授权服务失败：%s", netErrText(err))
	}
	var r oauthResp
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("百度网盘授权服务返回了无法识别的内容（HTTP %d）", resp.StatusCode)
	}
	return &r, nil
}

func oauthErr(r *oauthResp) error {
	switch r.Error {
	case "authorization_pending":
		return errAuthPending
	case "slow_down":
		return errSlowDown
	case "authorization_declined":
		return errors.New("用户拒绝了百度网盘授权")
	case "expired_token":
		return errExpiredCode
	case "invalid_grant":
		return errors.New("授权码或 refresh_token 已失效，请重新授权")
	case "invalid_client", "unauthorized_client":
		return errors.New("AppKey 或 SecretKey 不正确")
	}
	if r.ErrorDescription != "" {
		return fmt.Errorf("百度网盘授权失败：%s（%s）", r.ErrorDescription, r.Error)
	}
	return fmt.Errorf("百度网盘授权失败：%s", r.Error)
}

func tokenFrom(r *oauthResp, now time.Time) (*token, error) {
	if r.Error != "" {
		return nil, oauthErr(r)
	}
	if r.AccessToken == "" || r.RefreshToken == "" {
		return nil, errors.New("百度网盘没有返回完整的令牌")
	}
	if r.Scope != "" && !strings.Contains(r.Scope, "netdisk") {
		return nil, errors.New("授权范围里没有网盘权限（netdisk），请确认开放平台应用已开通网盘能力")
	}
	exp := int64(r.ExpiresIn)
	if exp <= 0 {
		exp = 30 * 24 * 3600
	}
	return &token{Access: r.AccessToken, Refresh: r.RefreshToken, ExpiresAt: now.Unix() + exp}, nil
}

// tokenSource 管理开放平台的 access_token。
type tokenSource struct {
	appKey, secretKey string
	oauthBase         string
	hc                *http.Client
	save              func(ctx context.Context, changed map[string]any) error
	now               func() time.Time

	mu              sync.Mutex
	access, refresh string
	expires         int64
	refreshFailedAt time.Time
}

func authExpired(msg string) error {
	return &vfs.Error{Op: "auth", Kind: vfs.ErrAuthExpired, Message: msg}
}

// token 返回可用的 access_token，快过期时先刷新。
func (t *tokenSource) token(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if t.access != "" && (t.expires == 0 || now.Unix() < t.expires-int64(refreshBefore/time.Second)) {
		return t.access, nil
	}
	stillValid := t.access != "" && now.Unix() < t.expires
	if t.refresh == "" || t.save == nil {
		if stillValid {
			return t.access, nil
		}
		return "", authExpired("百度网盘授权已过期，请重新授权")
	}
	// 刚刷新失败过、旧令牌还能用时，不要每个请求都去刷新。
	if stillValid && !t.refreshFailedAt.IsZero() && now.Sub(t.refreshFailedAt) < 10*time.Minute {
		return t.access, nil
	}
	if err := t.refreshLocked(ctx); err != nil {
		var se *saveError
		if stillValid && !errors.As(err, &se) {
			t.refreshFailedAt = now
			return t.access, nil // 旧令牌还能用，先完成这次操作
		}
		return "", err
	}
	return t.access, nil
}

// forceRefresh 在接口报令牌失效时刷新；used 是失败请求用的令牌，别的协程已经刷新过就直接用新的。
func (t *tokenSource) forceRefresh(ctx context.Context, used string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.access != used && t.access != "" {
		return t.access, nil
	}
	if t.refresh == "" || t.save == nil {
		return "", authExpired("百度网盘授权已失效，请重新授权")
	}
	if err := t.refreshLocked(ctx); err != nil {
		return "", err
	}
	return t.access, nil
}

// 已用掉的 refresh_token（哈希）→ 换来的新令牌。同一配置可能同时打开多个实例，refresh_token 只能用一次，
// 后到的实例直接沿用新令牌。
var (
	rotateMu sync.Mutex
	rotated  = map[string]*token{}
)

// saveError 表示令牌已经刷新（旧的已作废），但回写配置失败。
type saveError struct{ err error }

func (e *saveError) Error() string {
	return "百度网盘令牌已刷新，但保存新令牌失败（重启后需要重新授权）"
}

func (e *saveError) Unwrap() error { return e.err }

func rotateKey(appKey, refresh string) string {
	h := sha256.Sum256([]byte(appKey + "\x00" + refresh))
	return hex.EncodeToString(h[:])
}

func (t *tokenSource) refreshLocked(ctx context.Context) error {
	rotateMu.Lock()
	key := rotateKey(t.appKey, t.refresh)
	tok, ok := rotated[key]
	if !ok {
		q := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {t.refresh},
			"client_id": {t.appKey}, "client_secret": {t.secretKey}}
		r, err := oauthGet(ctx, t.hc, t.oauthBase+"/oauth/2.0/token", q)
		if err != nil {
			rotateMu.Unlock()
			return &vfs.Error{Op: "auth", Kind: vfs.ErrUnavailable, Message: err.Error()}
		}
		tok, err = tokenFrom(r, t.now())
		if err != nil {
			rotateMu.Unlock()
			if r.Error != "" {
				return authExpired("刷新百度网盘令牌失败，请重新授权：" + err.Error())
			}
			return &vfs.Error{Op: "auth", Kind: vfs.ErrUnavailable, Message: err.Error()}
		}
		rotated[key] = tok
	}
	rotateMu.Unlock()
	// 旧 refresh_token 已经作废：先写盘，再在内存里换成新令牌。写盘失败时内存里仍换成新令牌，本进程后续操作还能继续。
	err := t.save(ctx, map[string]any{"access_token": tok.Access, "refresh_token": tok.Refresh, "expires_at": tok.ExpiresAt})
	t.access, t.refresh, t.expires = tok.Access, tok.Refresh, tok.ExpiresAt
	t.refreshFailedAt = time.Time{}
	if err != nil {
		return &saveError{err}
	}
	return nil
}

// ---------------- 设备码授权会话 ----------------

type deviceSession struct {
	hc                *http.Client
	ep                endpoints
	appKey, secretKey string
	deviceCode        string
	interval          time.Duration
	step              vfs.AuthStep
	result            map[string]any
	now               func() time.Time
	mu                sync.Mutex
}

func startDeviceAuth(ctx context.Context, cfg vfs.Config, deps vfs.Deps, ep endpoints) (vfs.AuthSession, error) {
	appKey, secretKey := cfg.String("app_key"), cfg.String("secret_key")
	if appKey == "" || secretKey == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "请先填写开放平台应用的 AppKey 与 SecretKey")
	}
	q := url.Values{"response_type": {"device_code"}, "client_id": {appKey}, "scope": {"basic,netdisk"}}
	r, err := oauthGet(ctx, deps.HTTPClient, ep.OAuth+"/oauth/2.0/device/code", q)
	if err != nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s", err.Error())
	}
	if r.Error != "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "%s", oauthErr(r).Error())
	}
	if r.DeviceCode == "" || r.UserCode == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrUnavailable, "百度网盘没有返回设备码")
	}
	s := &deviceSession{hc: deps.HTTPClient, ep: ep, appKey: appKey, secretKey: secretKey,
		deviceCode: r.DeviceCode, interval: time.Duration(r.Interval) * time.Second, now: time.Now}
	if s.interval < 5*time.Second {
		s.interval = 5 * time.Second
	}
	exp := time.Duration(r.ExpiresIn) * time.Second
	if exp <= 0 {
		exp = 5 * time.Minute
	}
	c := &client{ep: ep, hc: deps.HTTPClient}
	step := vfs.AuthStep{Kind: "url", URL: r.VerificationURL, UserCode: r.UserCode, Status: "waiting_scan",
		ExpiresAt: s.now().Add(exp), PollAfter: s.interval,
		Message: "用百度网盘 App 扫码，或在浏览器打开链接并输入授权码，然后在页面上确认授权"}
	if r.QRCodeURL != "" && c.trusted(r.QRCodeURL) {
		if img, err := fetchImage(ctx, deps.HTTPClient, r.QRCodeURL); err == nil {
			step.Kind, step.QRImage = "qrcode", img
		}
	}
	s.step = step
	return s, nil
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
	if !s.step.ExpiresAt.IsZero() && s.now().After(s.step.ExpiresAt) {
		s.step = vfs.AuthStep{Kind: "expired", Message: "授权码已过期，请刷新后重新扫码"}
		return s.step, nil
	}
	q := url.Values{"grant_type": {"device_token"}, "code": {s.deviceCode}, "client_id": {s.appKey}, "client_secret": {s.secretKey}}
	r, err := oauthGet(ctx, s.hc, s.ep.OAuth+"/oauth/2.0/token", q)
	if err != nil {
		return s.step, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s", err.Error())
	}
	tok, err := tokenFrom(r, s.now())
	switch {
	case err == nil:
		s.result = map[string]any{"login_mode": modeOpenAPI, "access_token": tok.Access, "refresh_token": tok.Refresh, "expires_at": tok.ExpiresAt,
			"username": openAPIAccountName(ctx, s.hc, s.ep, tok.Access)}
		s.step = vfs.AuthStep{Kind: "done", Status: "confirmed", Message: "授权成功"}
	case errors.Is(err, errSlowDown):
		s.interval += 5 * time.Second
		s.step.PollAfter = s.interval
	case errors.Is(err, errAuthPending):
		// 继续等待
	case errors.Is(err, errExpiredCode):
		s.step = vfs.AuthStep{Kind: "expired", Message: "授权码已过期，请刷新后重新扫码"}
	default:
		s.step = vfs.AuthStep{Kind: "failed", Message: err.Error()}
	}
	return s.step, nil
}

// fetchImage 下载二维码图片并转成 data URL（只接受 image/*，最大 1 MiB）。
func fetchImage(ctx context.Context, hc *http.Client, raw string) (string, error) {
	resp, err := doHTTP(ctx, hc, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", webAPIUserAgent)
		return req, nil
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	ct := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(ct, "image/") || strings.Contains(ct, "svg") {
		return "", errors.New("二维码图片不可用")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(data) > 1<<20 || len(data) == 0 {
		return "", errors.New("二维码图片不可用")
	}
	return "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// openAPIAccountName 用开放平台「获取用户信息」接口（xpan/nas?method=uinfo）取百度账号名，
// 没有时退回网盘昵称；接口失败返回空串（只影响显示，不阻断授权）。
// 2026-12-04 用真实账号确认返回 baidu_name 与 netdisk_name。
func openAPIAccountName(ctx context.Context, hc *http.Client, ep endpoints, access string) string {
	c := &client{ep: ep, hc: hc}
	var res struct {
		BaiduName   string `json:"baidu_name"`
		NetdiskName string `json:"netdisk_name"`
	}
	if err := c.callOnce(ctx, http.MethodGet, ep.Pan+"/rest/2.0/xpan/nas", url.Values{"method": {"uinfo"}}, nil, access, &res); err != nil {
		return ""
	}
	if res.BaiduName != "" {
		return res.BaiduName
	}
	return res.NetdiskName
}
