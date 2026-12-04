package pan123

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// qps 是开放平台文档给出的各接口每秒请求上限（2026-12 查证；没列出的按 1 次 / 秒）。
var qps = map[string]int{
	"/api/v1/user/info":                  1,
	"/api/v2/file/list":                  3,
	"/api/v1/file/detail":                5,
	"/api/v1/file/download_info":         5,
	"/upload/v1/file/mkdir":              2,
	"/api/v1/file/move":                  1,
	"/api/v1/file/name":                  1,
	"/api/v1/file/trash":                 2,
	"/api/v1/file/recover":               2,
	"/api/v1/file/delete":                1,
	"/api/v1/file/copy":                  1,
	"/api/v1/file/async/copy":            1,
	"/api/v1/file/async/copy/process":    5,
	"/upload/v2/file/create":             2,
	"/upload/v2/file/upload_complete":    10,
	"/api/v1/share/create":               1,
	"/api/v1/share/list":                 1,
	"/api/v1/access_token":               1,
	"/api/v1/oauth2/access_token":        1,
}

// noThrottle 只供测试关闭限速。
var noThrottle = false

// client 是开放平台接口客户端：管理令牌、按接口限速、解析统一的返回结构。
type client struct {
	ep   endpoints
	hc   *http.Client
	deps vfs.Deps
	mode string

	clientID     string
	clientSecret string
	redirectURI  string

	tokMu   sync.Mutex
	access  string
	refresh string
	expiry  time.Time

	thrMu sync.Mutex
	next  map[string]time.Time
}

func newClient(ep endpoints, deps vfs.Deps, cfg vfs.Config, mode string) *client {
	c := &client{ep: ep, hc: deps.HTTPClient, deps: deps, mode: mode,
		clientID: cfg.String("client_id"), clientSecret: cfg.Raw("client_secret"), redirectURI: cfg.String("redirect_uri"),
		access: cfg.Raw("access_token"), refresh: cfg.Raw("refresh_token"), next: map[string]time.Time{}}
	if t, err := time.Parse(time.RFC3339, cfg.String("token_expiry")); err == nil {
		c.expiry = t
	}
	return c
}

// throttle 按接口的 QPS 上限排队。
func (c *client) throttle(ctx context.Context, path string) error {
	if noThrottle {
		return nil
	}
	n := qps[path]
	if n <= 0 {
		n = 1
	}
	gap := time.Second / time.Duration(n)
	c.thrMu.Lock()
	now := time.Now()
	at := c.next[path]
	if at.Before(now) {
		at = now
	}
	c.next[path] = at.Add(gap)
	c.thrMu.Unlock()
	if d := time.Until(at); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}

// envelope 是开放平台统一的返回结构。
type envelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// classify 把开放平台错误码归类。
func classify(code int, status int, msg string) error {
	var kind error
	switch {
	case code == 401 || status == http.StatusUnauthorized:
		kind = vfs.ErrAuthExpired
	case code == 429:
		kind = vfs.ErrRateLimited
	case code == 403 || status == http.StatusForbidden:
		kind = vfs.ErrPermission
	case strings.Contains(msg, "不存在") || strings.Contains(msg, "已删除") || strings.Contains(msg, "not found"):
		kind = vfs.ErrNotExist
	case strings.Contains(msg, "已存在") || strings.Contains(msg, "同名") || strings.Contains(msg, "重名"):
		kind = vfs.ErrExist
	case strings.Contains(msg, "空间不足") || strings.Contains(msg, "容量不足"):
		kind = vfs.ErrQuotaExceeded
	case strings.Contains(msg, "过大") || strings.Contains(msg, "超过"):
		kind = vfs.ErrTooLarge
	case code >= 500:
		kind = vfs.ErrUnavailable
	default:
		kind = vfs.ErrConflict
	}
	return netdisk.APIError(name, kind, code, msg)
}

// call 调用开放平台接口。query 用于 GET，body 用于 POST / PUT（JSON）。out 接收 data 字段。
func (c *client) call(ctx context.Context, method, path string, query url.Values, body any, out any, idempotent bool) error {
	return c.callURL(ctx, method, c.ep.API, path, query, body, out, idempotent)
}

func (c *client) callURL(ctx context.Context, method, base, path string, query url.Values, body any, out any, idempotent bool) error {
	var raw []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return vfs.Wrap("api", "", vfs.ErrInvalidConfig, err)
		}
		raw = b
	}
	u := base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	for attempt := 0; ; attempt++ {
		tok, err := c.token(ctx, false)
		if err != nil {
			return err
		}
		if err := c.throttle(ctx, path); err != nil {
			return netdisk.NetErr("api", "", err)
		}
		resp, err := netdisk.Do(ctx, c.hc, "api", name, idempotent, func() (*http.Request, error) {
			var rd *bytes.Reader
			if raw != nil {
				rd = bytes.NewReader(raw)
			}
			var req *http.Request
			var err error
			if rd != nil {
				req, err = http.NewRequest(method, u, rd)
			} else {
				req, err = http.NewRequest(method, u, nil)
			}
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Platform", "open_platform")
			if raw != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			return req, nil
		})
		if err != nil {
			return err
		}
		var env envelope
		if json.Unmarshal(resp.Body, &env) != nil {
			if resp.Status == http.StatusUnauthorized {
				env.Code = 401
			} else {
				return vfs.Errorf("api", "", vfs.ErrUnavailable, "%s返回了无法识别的内容（HTTP %d）", name, resp.Status)
			}
		}
		if resp.Status == http.StatusUnauthorized {
			env.Code = 401
		}
		switch {
		case env.Code == 0 && resp.Status < 400:
			if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
				if err := json.Unmarshal(env.Data, out); err != nil {
					return vfs.Errorf("api", "", vfs.ErrUnavailable, "%s返回的数据格式不正确", name)
				}
			}
			return nil
		case env.Code == 401 && attempt == 0 && c.canRenew():
			if _, err := c.token(ctx, true); err != nil {
				return err
			}
			continue
		case env.Code == 429 && attempt < netdisk.MaxAttempts-1:
			if netdisk.Backoff(ctx, attempt, time.Second) != nil {
				return netdisk.NetErr("api", "", ctx.Err())
			}
			continue
		}
		if env.Code == 0 {
			env.Code = resp.Status
		}
		return classify(env.Code, resp.Status, env.Message)
	}
}

// canRenew 判断令牌失效后能否自动换新。
func (c *client) canRenew() bool {
	switch c.mode {
	case modeOpenAPI:
		return true
	default:
		c.tokMu.Lock()
		defer c.tokMu.Unlock()
		return c.refresh != "" && c.clientID != "" && c.clientSecret != ""
	}
}

// token 返回可用的 access_token；快过期或 force 时换新（换到的新令牌先保存成功再使用）。
func (c *client) token(ctx context.Context, force bool) (string, error) {
	c.tokMu.Lock()
	defer c.tokMu.Unlock()
	valid := c.access != "" && (c.expiry.IsZero() || time.Until(c.expiry) > 5*time.Minute)
	if valid && !force {
		return c.access, nil
	}
	var (
		changed map[string]any
		err     error
	)
	switch {
	case c.mode == modeOpenAPI:
		changed, err = c.clientCredentials(ctx)
	case c.refresh != "" && c.clientID != "" && c.clientSecret != "":
		changed, err = c.refreshOAuth(ctx)
	default:
		if c.access != "" && !force {
			return c.access, nil
		}
		return "", vfs.Errorf("auth", "", vfs.ErrAuthExpired, "123 云盘的访问令牌已失效，请重新登录")
	}
	if err != nil {
		return "", err
	}
	if c.deps.SaveConfig != nil {
		if err := c.deps.SaveConfig(ctx, changed); err != nil {
			return "", vfs.Errorf("auth", "", vfs.ErrUnavailable, "保存新的访问令牌失败")
		}
	}
	c.access, _ = changed["access_token"].(string)
	if rt, _ := changed["refresh_token"].(string); rt != "" {
		c.refresh = rt
	}
	c.expiry, _ = time.Parse(time.RFC3339, changed["token_expiry"].(string))
	return c.access, nil
}

// plainPost 发送不带令牌的 JSON 请求（换令牌用）。
func plainPost(ctx context.Context, hc *http.Client, u string, body any, out any) error {
	raw, _ := json.Marshal(body)
	resp, err := netdisk.Do(ctx, hc, "auth", name, true, func() (*http.Request, error) {
		req, err := http.NewRequest(http.MethodPost, u, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Platform", "open_platform")
		return req, nil
	})
	if err != nil {
		return err
	}
	var env envelope
	if json.Unmarshal(resp.Body, &env) != nil {
		return vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s返回了无法识别的内容（HTTP %d）", name, resp.Status)
	}
	if env.Code != 0 || resp.Status >= 400 {
		err := classify(env.Code, resp.Status, env.Message)
		if k := vfs.KindOf(err); k == vfs.ErrConflict || k == vfs.ErrPermission || k == vfs.ErrNotExist {
			return vfs.Errorf("auth", "", vfs.ErrAuthExpired, "123 云盘拒绝了授权：%s", netdisk.SanitizeMsg(env.Message))
		}
		return err
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s返回的令牌格式不正确", name)
		}
	}
	return nil
}

// clientCredentials 用开发者密钥换 access_token。
func (c *client) clientCredentials(ctx context.Context) (map[string]any, error) {
	if err := c.throttle(ctx, "/api/v1/access_token"); err != nil {
		return nil, netdisk.NetErr("auth", "", err)
	}
	var r struct {
		AccessToken string `json:"accessToken"`
		ExpiredAt   string `json:"expiredAt"`
	}
	if err := plainPost(ctx, c.hc, c.ep.API+"/api/v1/access_token", map[string]any{"clientID": c.clientID, "clientSecret": c.clientSecret}, &r); err != nil {
		return nil, err
	}
	if r.AccessToken == "" {
		return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "123 云盘没有返回访问令牌，请检查 client_id 与 client_secret")
	}
	exp, err := time.Parse(time.RFC3339, r.ExpiredAt)
	if err != nil {
		exp = time.Now().Add(24 * time.Hour)
	}
	return map[string]any{"access_token": r.AccessToken, "token_expiry": exp.UTC().Format(time.RFC3339)}, nil
}

// oauthToken 是 OAuth 换令牌接口的返回（字段在 data 里）。
type oauthToken struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
}

func (t oauthToken) result() map[string]any {
	exp := time.Now().Add(time.Duration(t.ExpiresIn) * time.Second)
	if t.ExpiresIn <= 0 {
		exp = time.Now().Add(24 * time.Hour)
	}
	m := map[string]any{"access_token": t.AccessToken, "token_expiry": exp.UTC().Format(time.RFC3339)}
	if t.RefreshToken != "" {
		m["refresh_token"] = t.RefreshToken
	}
	return m
}

// oauthExchange 调 /api/v1/oauth2/access_token（授权码或 refresh_token）。
func oauthExchange(ctx context.Context, ep endpoints, hc *http.Client, form url.Values) (oauthToken, error) {
	var t oauthToken
	u := ep.API + "/api/v1/oauth2/access_token?" + form.Encode()
	resp, err := netdisk.Do(ctx, hc, "auth", name, true, func() (*http.Request, error) {
		req, err := http.NewRequest(http.MethodPost, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Platform", "open_platform")
		return req, nil
	})
	if err != nil {
		return t, err
	}
	// 兼容两种返回：令牌字段直接在顶层，或在统一结构的 data 里。
	var env struct {
		envelope
		oauthToken
	}
	if json.Unmarshal(resp.Body, &env) != nil {
		return t, vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s返回了无法识别的内容（HTTP %d）", name, resp.Status)
	}
	t = env.oauthToken
	if t.AccessToken == "" && len(env.Data) > 0 {
		_ = json.Unmarshal(env.Data, &t)
	}
	if t.AccessToken == "" {
		msg := netdisk.SanitizeMsg(env.Message)
		if msg == "" {
			msg = "授权无效或已过期"
		}
		return t, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "123 云盘拒绝了授权：%s", msg)
	}
	return t, nil
}

func (c *client) refreshOAuth(ctx context.Context) (map[string]any, error) {
	t, err := oauthExchange(ctx, c.ep, c.hc, url.Values{"client_id": {c.clientID}, "client_secret": {c.clientSecret},
		"grant_type": {"refresh_token"}, "refresh_token": {c.refresh}})
	if err != nil {
		if errors.Is(err, vfs.ErrAuthExpired) {
			return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "123 云盘的授权已失效，请重新登录")
		}
		return nil, err
	}
	return t.result(), nil
}
