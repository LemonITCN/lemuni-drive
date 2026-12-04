package cloud115

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 开放平台的令牌错误码（access_token 失效 / 过期、refresh_token 失效）。
var tokenCodes = map[int]bool{40140123: true, 40140124: true, 40140125: true, 40140126: true}
var refreshDeadCodes = map[int]bool{40140116: true, 40140117: true, 40140119: true, 40140120: true}

type client struct {
	ep   endpoints
	hc   *http.Client
	deps vfs.Deps

	mu      sync.Mutex
	access  string
	refresh string
	expiry  time.Time
}

func newClient(ep endpoints, deps vfs.Deps, cfg vfs.Config) *client {
	c := &client{ep: ep, hc: deps.HTTPClient, deps: deps, access: cfg.Raw("access_token"), refresh: cfg.Raw("refresh_token")}
	if t, err := time.Parse(time.RFC3339, cfg.String("token_expiry")); err == nil {
		c.expiry = t
	}
	return c
}

// envelope 是开放平台统一的返回结构（state 有的接口是布尔，有的是数字）。
type envelope struct {
	State   json.RawMessage `json:"state"`
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`
	// raw 是整个响应体（列表接口的 count、cid 在顶层）。
	raw []byte
}

func (e envelope) ok() bool {
	s := strings.TrimSpace(string(e.State))
	return s == "true" || s == "1"
}

func (e envelope) msg() string {
	if e.Message != "" {
		return e.Message
	}
	return e.Error
}

func classify(code, status int, msg string) error {
	var kind error
	switch {
	case tokenCodes[code] || refreshDeadCodes[code] || status == http.StatusUnauthorized:
		kind = vfs.ErrAuthExpired
	case strings.Contains(msg, "频繁") || status == http.StatusTooManyRequests:
		kind = vfs.ErrRateLimited
	case strings.Contains(msg, "已存在") || strings.Contains(msg, "重名") || strings.Contains(msg, "同名"):
		kind = vfs.ErrExist
	case strings.Contains(msg, "不存在") || strings.Contains(msg, "已删除") || strings.Contains(msg, "找不到"):
		kind = vfs.ErrNotExist
	case strings.Contains(msg, "空间不足") || strings.Contains(msg, "容量"):
		kind = vfs.ErrQuotaExceeded
	case strings.Contains(msg, "过大") || strings.Contains(msg, "超过"):
		kind = vfs.ErrTooLarge
	case status >= 500:
		kind = vfs.ErrUnavailable
	default:
		kind = vfs.ErrConflict
	}
	return netdisk.APIError(name, kind, code, msg)
}

// call 调用文件接口：GET 用 query，POST 用表单。out 接收 data。
func (c *client) call(ctx context.Context, method, path string, params url.Values, out any, idempotent bool) error {
	_, err := c.callRaw(ctx, method, path, params, out, idempotent)
	return err
}

func (c *client) callRaw(ctx context.Context, method, path string, params url.Values, out any, idempotent bool) (*envelope, error) {
	return c.callWith(ctx, method, path, params, "", out, idempotent)
}

// callUA 用指定的 User-Agent 发 POST（取下载地址：地址与 User-Agent 绑定）。
func (c *client) callUA(ctx context.Context, path string, params url.Values, ua string, out any) error {
	_, err := c.callWith(ctx, http.MethodPost, path, params, ua, out, true)
	return err
}

func (c *client) callWith(ctx context.Context, method, path string, params url.Values, ua string, out any, idempotent bool) (*envelope, error) {
	u := c.ep.API + path
	var form string
	if method == http.MethodGet {
		if len(params) > 0 {
			u += "?" + params.Encode()
		}
	} else {
		form = params.Encode()
	}
	for attempt := 0; ; attempt++ {
		tok, err := c.token(ctx, false)
		if err != nil {
			return nil, err
		}
		resp, err := netdisk.Do(ctx, c.hc, "api", name, idempotent, func() (*http.Request, error) {
			var req *http.Request
			var err error
			if method == http.MethodGet {
				req, err = http.NewRequest(method, u, nil)
			} else {
				req, err = http.NewRequest(method, u, strings.NewReader(form))
				if req != nil {
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				}
			}
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+tok)
			if ua != "" {
				req.Header.Set("User-Agent", ua)
			}
			return req, nil
		})
		if err != nil {
			return nil, err
		}
		var env envelope
		if json.Unmarshal(resp.Body, &env) != nil {
			return nil, vfs.Errorf("api", "", vfs.ErrUnavailable, "%s返回了无法识别的内容（HTTP %d）", name, resp.Status)
		}
		env.raw = resp.Body
		if env.ok() && resp.Status < 400 {
			if out != nil && len(env.Data) > 0 && string(env.Data) != "null" && string(env.Data) != "[]" {
				if err := json.Unmarshal(env.Data, out); err != nil {
					return nil, vfs.Errorf("api", "", vfs.ErrUnavailable, "%s返回的数据格式不正确", name)
				}
			}
			return &env, nil
		}
		if (tokenCodes[env.Code] || resp.Status == http.StatusUnauthorized) && attempt == 0 && c.canRefresh() {
			if _, err := c.token(ctx, true); err != nil {
				return nil, err
			}
			continue
		}
		if strings.Contains(env.msg(), "频繁") && attempt < netdisk.MaxAttempts-1 {
			if netdisk.Backoff(ctx, attempt, time.Second) != nil {
				return nil, netdisk.NetErr("api", "", ctx.Err())
			}
			continue
		}
		return nil, classify(env.Code, resp.Status, env.msg())
	}
}

func (c *client) canRefresh() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refresh != ""
}

// token 返回可用的 access_token；快过期或 force 时用 refresh_token 换新（新的 refresh_token 先保存成功再使用）。
func (c *client) token(ctx context.Context, force bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force && c.access != "" && (c.expiry.IsZero() || time.Until(c.expiry) > 5*time.Minute) {
		return c.access, nil
	}
	if c.refresh == "" {
		if c.access != "" && !force {
			return c.access, nil
		}
		return "", vfs.Errorf("auth", "", vfs.ErrAuthExpired, "115 网盘的授权已失效，请重新登录")
	}
	t, err := refreshToken(ctx, c.ep, c.hc, c.refresh)
	if err != nil {
		return "", err
	}
	changed := t.result()
	if c.deps.SaveConfig != nil {
		if err := c.deps.SaveConfig(ctx, changed); err != nil {
			return "", vfs.Errorf("auth", "", vfs.ErrUnavailable, "保存新的授权令牌失败")
		}
	}
	c.access, c.refresh = t.AccessToken, t.RefreshToken
	c.expiry, _ = time.Parse(time.RFC3339, changed["token_expiry"].(string))
	return c.access, nil
}

// tokenResp 是换令牌接口的 data。
type tokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
}

func (t tokenResp) result() map[string]any {
	exp := time.Now().Add(time.Duration(t.ExpiresIn) * time.Second)
	if t.ExpiresIn <= 0 {
		exp = time.Now().Add(time.Hour)
	}
	return map[string]any{"access_token": t.AccessToken, "refresh_token": t.RefreshToken, "token_expiry": exp.UTC().Format(time.RFC3339)}
}

// passportPost 调授权接口（表单，不带令牌）。
func passportPost(ctx context.Context, hc *http.Client, u string, form url.Values, out any) error {
	raw := form.Encode()
	resp, err := netdisk.Do(ctx, hc, "auth", name, true, func() (*http.Request, error) {
		req, err := http.NewRequest(http.MethodPost, u, bytes.NewReader([]byte(raw)))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req, nil
	})
	if err != nil {
		return err
	}
	var env envelope
	if json.Unmarshal(resp.Body, &env) != nil {
		return vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s返回了无法识别的内容（HTTP %d）", name, resp.Status)
	}
	if !env.ok() {
		if refreshDeadCodes[env.Code] || tokenCodes[env.Code] || env.Code != 0 && !strings.Contains(env.msg(), "频繁") {
			return vfs.Errorf("auth", "", vfs.ErrAuthExpired, "115 网盘拒绝了授权：%s", netdisk.SanitizeMsg(env.msg()))
		}
		return classify(env.Code, resp.Status, env.msg())
	}
	if out != nil {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return vfs.Errorf("auth", "", vfs.ErrUnavailable, "%s返回的授权数据格式不正确", name)
		}
	}
	return nil
}

func refreshToken(ctx context.Context, ep endpoints, hc *http.Client, rt string) (tokenResp, error) {
	var t tokenResp
	if err := passportPost(ctx, hc, ep.Passport+"/open/refreshToken", url.Values{"refresh_token": {rt}}, &t); err != nil {
		return t, err
	}
	if t.AccessToken == "" || t.RefreshToken == "" {
		return t, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "115 网盘没有返回新的令牌，请重新登录")
	}
	return t, nil
}

// flexInt 接受数字或数字字符串。
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		if fl, err2 := strconv.ParseFloat(s, 64); err2 == nil {
			*f = flexInt(fl)
			return nil
		}
		return err
	}
	*f = flexInt(n)
	return nil
}

// flexStr 接受字符串或数字。
type flexStr string

func (f *flexStr) UnmarshalJSON(b []byte) error {
	s := string(b)
	if s == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*f = flexStr(v)
		return nil
	}
	*f = flexStr(s)
	return nil
}
