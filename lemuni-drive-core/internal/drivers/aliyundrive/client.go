package aliyundrive

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 网页端签名用的应用 ID（网页端公开常量）。
const webSignAppID = "5dde4e1bdf9e4966b387ba58f4b3fdc3"

const maxAttempts = 5

type cachedLink struct {
	url     string
	expires time.Time
}

// storage 是一个阿里云盘存储实例。
type storage struct {
	mode string
	ep   endpoints
	hc   *http.Client
	deps vfs.Deps

	clientID     string
	clientSecret string

	tokMu        sync.Mutex
	refreshToken string
	accessToken  string
	tokenExpiry  time.Time
	pendingSave  map[string]any // SaveConfig 失败时暂存，下次使用令牌前重试

	sessMu       sync.Mutex
	userID       string
	deviceID     string
	deviceKeyHex string
	signature    string // 当前设备会话签名；空表示需要建立会话

	driveMu  sync.Mutex
	driveSel string
	driveID  string
	rootID   string

	cache *pathCache

	linkMu sync.Mutex
	links  map[string]cachedLink
}

func (s *storage) isWeb() bool { return s.mode == modeWeb }

func (s *storage) logWarn(msg string, args ...any) {
	if s.deps.Log != nil {
		s.deps.Log.Warn(msg, args...)
	}
}

// apiError 是阿里云盘接口返回的错误。
type apiError struct {
	Status  int
	Code    string
	Message string
}

func (e *apiError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("HTTP %d", e.Status)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// classify 把接口错误归到统一错误。
func classify(op, p string, e *apiError) error {
	code := e.Code
	var kind error
	switch {
	case code == "TooManyRequests" || e.Status == http.StatusTooManyRequests:
		kind = vfs.ErrRateLimited
	case strings.HasPrefix(code, "NotFound") || code == "NotFound.File" || code == "NotFound.FileId":
		kind = vfs.ErrNotExist
	case strings.HasPrefix(code, "AlreadyExist"):
		kind = vfs.ErrExist
	case strings.HasPrefix(code, "QuotaExhausted") || strings.Contains(code, "SpaceNotEnough"):
		kind = vfs.ErrQuotaExceeded
	case strings.Contains(code, "FileSizeExceed") || strings.Contains(code, "TooLarge"):
		kind = vfs.ErrTooLarge
	case code == "AccessTokenInvalid" || code == "AccessTokenExpired" || code == "I400JD" ||
		strings.Contains(code, "RefreshToken") || code == "UserNotLogin" || e.Status == http.StatusUnauthorized:
		kind = vfs.ErrAuthExpired
	case strings.HasPrefix(code, "Forbidden") || e.Status == http.StatusForbidden:
		kind = vfs.ErrPermission
	case code == "InvalidParameter.ShareId" || code == "ShareLink.Cancelled":
		kind = vfs.ErrNotExist
	case e.Status >= 500:
		kind = vfs.ErrUnavailable
	default:
		kind = vfs.ErrConflict
	}
	msg := e.Message
	if msg == "" {
		msg = e.Code
	}
	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", e.Status)
	}
	return &vfs.Error{Op: op, Path: p, Kind: kind, Message: "阿里云盘：" + sanitizeMsg(msg), Err: e}
}

// sanitizeMsg 截断过长的服务端说明，避免把大段响应（可能含地址）带进错误。
func sanitizeMsg(s string) string {
	if i := strings.Index(s, "http"); i >= 0 {
		s = s[:i] + "…"
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// netErr 把网络错误包装成不含地址（地址可能带签名）的错误。
func netErr(op, p string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: err}
	}
	return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "网络错误：" + sanitizeMsg(err.Error()), Err: err}
}

func backoff(ctx context.Context, attempt int, hint time.Duration) error {
	d := time.Duration(500<<attempt) * time.Millisecond
	if hint > 0 && hint < 60*time.Second {
		d = hint
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func retryAfter(h http.Header) time.Duration {
	if v := h.Get("Retry-After"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 0
}

func readBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
}

func parseAPIError(status int, body []byte) *apiError {
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		// 开放平台换令牌接口的错误字段
		Error     string `json:"error"`
		ErrorDesc string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &e)
	ae := &apiError{Status: status, Code: e.Code, Message: e.Message}
	if ae.Code == "" && e.Error != "" {
		ae.Code, ae.Message = e.Error, e.ErrorDesc
	}
	return ae
}

func requestID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---------- 令牌 ----------

// token 返回可用的 access_token，必要时刷新。
func (s *storage) token(ctx context.Context) (string, error) {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	if err := s.flushPendingLocked(ctx); err != nil {
		return "", err
	}
	if s.accessToken != "" && time.Now().Add(2*time.Minute).Before(s.tokenExpiry) {
		return s.accessToken, nil
	}
	return s.refreshLocked(ctx)
}

// forceRefresh 在接口报令牌失效时刷新；若别的请求已经刷新过则直接返回新令牌。
func (s *storage) forceRefresh(ctx context.Context, old string) (string, error) {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	if s.accessToken != "" && s.accessToken != old {
		return s.accessToken, nil
	}
	return s.refreshLocked(ctx)
}

func (s *storage) flushPendingLocked(ctx context.Context) error {
	if len(s.pendingSave) == 0 {
		return nil
	}
	if s.deps.SaveConfig != nil {
		if err := s.deps.SaveConfig(ctx, s.pendingSave); err != nil {
			return vfs.Errorf("auth", "", vfs.ErrUnavailable, "保存新令牌失败，暂不使用：%v", err)
		}
	}
	s.pendingSave = nil
	return nil
}

type tokenResp struct {
	AccessToken    string `json:"access_token"`
	RefreshToken   string `json:"refresh_token"`
	ExpiresIn      int64  `json:"expires_in"`
	UserID         string `json:"user_id"`
	NickName       string `json:"nick_name"`
	DefaultDriveID string `json:"default_drive_id"`
}

func (s *storage) refreshLocked(ctx context.Context) (string, error) {
	var (
		u    string
		body map[string]any
	)
	if s.isWeb() {
		u = s.ep.Auth + "/v2/account/token"
		body = map[string]any{"grant_type": "refresh_token", "refresh_token": s.refreshToken}
	} else {
		u = s.ep.Open + "/oauth/access_token"
		body = map[string]any{"grant_type": "refresh_token", "refresh_token": s.refreshToken,
			"client_id": s.clientID, "client_secret": s.clientSecret}
	}
	var tr tokenResp
	if err := postPlain(ctx, s.hc, u, body, &tr); err != nil {
		return "", err
	}
	if tr.AccessToken == "" || tr.RefreshToken == "" {
		return "", vfs.Errorf("auth", "", vfs.ErrAuthExpired, "阿里云盘没有返回令牌，请重新扫码登录")
	}
	changed := map[string]any{}
	if tr.RefreshToken != s.refreshToken {
		changed["refresh_token"] = tr.RefreshToken
	}
	if tr.UserID != "" && tr.UserID != s.userID {
		changed["user_id"] = tr.UserID
		s.sessMu.Lock()
		s.userID = tr.UserID
		s.signature = ""
		s.sessMu.Unlock()
	}
	s.refreshToken = tr.RefreshToken
	if len(changed) > 0 && s.deps.SaveConfig != nil {
		if err := s.deps.SaveConfig(ctx, changed); err != nil {
			// 旧 refresh_token 可能已失效，新令牌只留在内存里，保存成功前不使用。
			s.pendingSave = changed
			s.accessToken = ""
			return "", vfs.Errorf("auth", "", vfs.ErrUnavailable, "保存新令牌失败，暂不使用：%v", err)
		}
	}
	s.accessToken = tr.AccessToken
	exp := tr.ExpiresIn
	if exp <= 0 {
		exp = 7200
	}
	s.tokenExpiry = time.Now().Add(time.Duration(exp) * time.Second)
	return s.accessToken, nil
}

// postPlain 发送不带业务鉴权头的 JSON 请求（换令牌、扫码登录）。令牌接口的 4xx 一律视为登录失效。
func postPlain(ctx context.Context, hc *http.Client, u string, body any, out any) error {
	b, _ := json.Marshal(body)
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
		if err != nil {
			return vfs.Wrap("auth", "", vfs.ErrInvalidConfig, err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			if attempt < maxAttempts-1 && ctx.Err() == nil {
				if berr := backoff(ctx, attempt, 0); berr == nil {
					continue
				}
			}
			return netErr("auth", "", err)
		}
		data, rerr := readBody(resp)
		if rerr != nil {
			return netErr("auth", "", rerr)
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil {
				if err := json.Unmarshal(data, out); err != nil {
					return vfs.Errorf("auth", "", vfs.ErrUnavailable, "阿里云盘返回了无法解析的响应")
				}
			}
			return nil
		}
		ae := parseAPIError(resp.StatusCode, data)
		if (resp.StatusCode == 429 || resp.StatusCode >= 500) && attempt < maxAttempts-1 {
			if berr := backoff(ctx, attempt, retryAfter(resp.Header)); berr == nil {
				continue
			}
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 429 {
			return &vfs.Error{Op: "auth", Kind: vfs.ErrAuthExpired, Message: "阿里云盘登录已失效，请重新扫码登录（" + sanitizeMsg(ae.Code) + "）", Err: ae}
		}
		return classify("auth", "", ae)
	}
}

// ---------- 网页端设备会话 ----------

// ensureSession 返回当前设备签名，没有会话时建立会话。
func (s *storage) ensureSession(ctx context.Context, tok string) (string, string, error) {
	s.sessMu.Lock()
	if s.signature != "" {
		defer s.sessMu.Unlock()
		return s.deviceID, s.signature, nil
	}
	s.sessMu.Unlock()
	// 锁顺序固定为 tokMu → sessMu，这里先在 sessMu 之外读取 refresh_token。
	rt := s.refreshTokenSnapshot()
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	if s.signature != "" {
		return s.deviceID, s.signature, nil
	}
	return s.createSessionLocked(ctx, tok, rt)
}

func (s *storage) resetSession(oldSig string) {
	s.sessMu.Lock()
	if s.signature == oldSig {
		s.signature = ""
	}
	s.sessMu.Unlock()
}

func (s *storage) createSessionLocked(ctx context.Context, tok, rt string) (string, string, error) {
	if s.userID == "" {
		return "", "", vfs.Errorf("auth", "", vfs.ErrAuthExpired, "缺少用户 ID，请重新扫码登录")
	}
	changed := map[string]any{}
	if s.deviceID == "" {
		s.deviceID = newDeviceID()
		changed["device_id"] = s.deviceID
	}
	key, err := parseDeviceKey(s.deviceKeyHex)
	if err != nil {
		h, gerr := newDeviceKey()
		if gerr != nil {
			return "", "", vfs.Wrap("auth", "", vfs.ErrUnavailable, gerr)
		}
		s.deviceKeyHex = h
		changed["device_key"] = h
		key, _ = parseDeviceKey(h)
	}
	if len(changed) > 0 && s.deps.SaveConfig != nil {
		if err := s.deps.SaveConfig(ctx, changed); err != nil {
			return "", "", vfs.Errorf("auth", "", vfs.ErrUnavailable, "保存设备信息失败：%v", err)
		}
	}
	sig, err := key.sign(fmt.Sprintf("%s:%s:%s:%d", webSignAppID, s.deviceID, s.userID, 0))
	if err != nil {
		return "", "", vfs.Wrap("auth", "", vfs.ErrUnavailable, err)
	}
	body := map[string]any{
		"deviceName":   "LemuniDrive",
		"modelName":    "Web",
		"nonce":        0,
		"pubKey":       key.pubHex(),
		"refreshToken": rt,
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.ep.API+"/users/v1/users/device/create_session", bytes.NewReader(b))
	if err != nil {
		return "", "", vfs.Wrap("auth", "", vfs.ErrInvalidConfig, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("X-Device-Id", s.deviceID)
	req.Header.Set("X-Signature", sig)
	req.Header.Set("X-Request-Id", requestID())
	webHeaders(req.Header)
	resp, err := s.hc.Do(req)
	if err != nil {
		return "", "", netErr("auth", "", err)
	}
	data, err := readBody(resp)
	if err != nil {
		return "", "", netErr("auth", "", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", classify("auth", "", parseAPIError(resp.StatusCode, data))
	}
	var r struct {
		Success bool `json:"success"`
		Result  bool `json:"result"`
	}
	_ = json.Unmarshal(data, &r)
	if !r.Success && !r.Result {
		return "", "", vfs.Errorf("auth", "", vfs.ErrUnavailable, "阿里云盘建立设备会话失败")
	}
	s.signature = sig
	return s.deviceID, sig, nil
}

func (s *storage) refreshTokenSnapshot() string {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	return s.refreshToken
}

func newDeviceID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---------- 业务请求 ----------

// bodyFunc 让请求体可以依赖当前 access_token（秒传的 proof_code 用）。
type bodyFunc func(token string) (any, error)

// call 发送业务接口请求。idempotent 为 false 时网络错误（请求可能已送达）不重试。
func (s *storage) call(ctx context.Context, op, p, path string, body any, out any, idempotent bool) error {
	return s.callH(ctx, op, p, path, body, out, idempotent, nil)
}

// callH 与 call 相同，另外附加请求头 extra（分享转存要带 X-Share-Token）。
// extra 是函数时每次发送前取值（分享令牌可能在重试之间被重新换取）。
func (s *storage) callH(ctx context.Context, op, p, path string, body any, out any, idempotent bool, extra func() http.Header) error {
	base := s.ep.Open
	if s.isWeb() {
		base = s.ep.API
	}
	refreshed, resessioned := false, false
	for attempt := 0; ; attempt++ {
		tok, err := s.token(ctx)
		if err != nil {
			return err
		}
		var payload any = body
		if f, ok := body.(bodyFunc); ok {
			if payload, err = f(tok); err != nil {
				return err
			}
		}
		if payload == nil {
			payload = map[string]any{}
		}
		b, err := json.Marshal(payload)
		if err != nil {
			return vfs.Wrap(op, p, vfs.ErrInvalidPath, err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(b))
		if err != nil {
			return vfs.Wrap(op, p, vfs.ErrInvalidConfig, err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		if extra != nil {
			for k, vs := range extra() {
				for _, v := range vs {
					req.Header.Add(k, v)
				}
			}
		}
		var sig string
		if s.isWeb() {
			dev, sg, err := s.ensureSession(ctx, tok)
			if err != nil {
				return err
			}
			sig = sg
			req.Header.Set("X-Device-Id", dev)
			req.Header.Set("X-Signature", sg)
			req.Header.Set("X-Request-Id", requestID())
			webHeaders(req.Header)
		}
		resp, err := s.hc.Do(req)
		if err != nil {
			if idempotent && attempt < maxAttempts-1 && ctx.Err() == nil {
				if backoff(ctx, attempt, 0) == nil {
					continue
				}
			}
			return netErr(op, p, err)
		}
		data, err := readBody(resp)
		if err != nil {
			if idempotent && attempt < maxAttempts-1 && ctx.Err() == nil {
				continue
			}
			return netErr(op, p, err)
		}
		if looksLikeChallenge(data) {
			// 风控拦截页（滑块 / 验证码），不重试、不绕过。
			return verificationErr(op, p)
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil && len(bytes.TrimSpace(data)) > 0 {
				if err := json.Unmarshal(data, out); err != nil {
					return vfs.Errorf(op, p, vfs.ErrUnavailable, "阿里云盘返回了无法解析的响应")
				}
			}
			return nil
		}
		ae := parseAPIError(resp.StatusCode, data)
		if isVerificationCode(ae.Code) {
			return verificationErr(op, p)
		}
		switch ae.Code {
		case "AccessTokenInvalid", "AccessTokenExpired", "I400JD":
			if !refreshed {
				refreshed = true
				if _, err := s.forceRefresh(ctx, tok); err != nil {
					return err
				}
				attempt--
				continue
			}
		case "DeviceSessionSignatureInvalid", "UserDeviceOffline":
			if s.isWeb() && !resessioned {
				resessioned = true
				s.resetSession(sig)
				attempt--
				continue
			}
		}
		// 5xx 时请求可能已经执行，非幂等请求（复制、转存）不重试；429 表示没有执行，可以重试。
		if (resp.StatusCode == 429 || (resp.StatusCode >= 500 && idempotent) || ae.Code == "TooManyRequests") && attempt < maxAttempts-1 {
			if backoff(ctx, attempt, retryAfter(resp.Header)) == nil {
				continue
			}
		}
		err = classify(op, p, ae)
		if errors.Is(err, vfs.ErrRateLimited) {
			if ra := retryAfter(resp.Header); ra > 0 {
				err.(*vfs.Error).Retry = ra
			} else {
				err.(*vfs.Error).Retry = 10 * time.Second
			}
		}
		return err
	}
}
