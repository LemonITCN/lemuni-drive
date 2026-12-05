package quark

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

// refreshCookies 是网盘会在响应里刷新的会话 Cookie（拿到新值后先保存再使用）。
var refreshCookies = map[string]bool{"__puus": true, "__pus": true}

type client struct {
	v    Variant
	hc   *http.Client
	deps vfs.Deps

	mu     sync.Mutex
	cookie string
}

// envelope 是网页端统一的返回结构。
type envelope struct {
	Status   int             `json:"status"`
	Code     int             `json:"code"`
	Message  string          `json:"message"`
	Data     json.RawMessage `json:"data"`
	Metadata json.RawMessage `json:"metadata"`
}

// normalizeCookie 整理用户粘贴的 Cookie：去掉「Cookie:」前缀、换行与多余空白。
func normalizeCookie(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 7 && strings.EqualFold(s[:7], "cookie:") {
		s = strings.TrimSpace(s[7:])
	}
	var parts []string
	for _, p := range strings.Split(strings.NewReplacer("\r", "", "\n", ";").Replace(s), ";") {
		p = strings.TrimSpace(p)
		if p == "" || !strings.Contains(p, "=") {
			continue
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "; ")
}

// cookieValue 取 Cookie 串里名为 name 的值。
func cookieValue(cookie, name string) string {
	for _, p := range strings.Split(cookie, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if ok && k == name {
			return v
		}
	}
	return ""
}

// setCookieValue 在 Cookie 串里设置 name 的值（没有则追加）。
func setCookieValue(cookie, name, value string) string {
	var parts []string
	found := false
	for _, p := range strings.Split(cookie, ";") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		k, _, _ := strings.Cut(p, "=")
		if k == name {
			if !found {
				parts = append(parts, name+"="+value)
				found = true
			}
			continue
		}
		parts = append(parts, p)
	}
	if !found {
		parts = append(parts, name+"="+value)
	}
	return strings.Join(parts, "; ")
}

func (c *client) currentCookie() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cookie
}

// absorbCookies 处理响应里的 Set-Cookie：会话 Cookie 有新值时先保存配置，成功后再换用。
func (c *client) absorbCookies(ctx context.Context, cs []*http.Cookie) {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.cookie
	for _, ck := range cs {
		if !refreshCookies[ck.Name] || ck.Value == "" || ck.MaxAge < 0 || !validCookieValue(ck.Value) {
			continue
		}
		if cookieValue(next, ck.Name) != ck.Value {
			next = setCookieValue(next, ck.Name, ck.Value)
		}
	}
	if next == c.cookie {
		return
	}
	if c.deps.SaveConfig != nil {
		if err := c.deps.SaveConfig(context.WithoutCancel(ctx), map[string]any{"cookie": next}); err != nil {
			if c.deps.Log != nil {
				c.deps.Log.Warn(c.v.Name + "：保存刷新后的 Cookie 失败，继续使用原 Cookie")
			}
			return
		}
	}
	c.cookie = next
}

func validCookieValue(s string) bool {
	if len(s) > 8192 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch < 0x21 || ch == 0x7f || ch == ';' || ch == ',' || ch == '"' || ch == '\\' {
			return false
		}
	}
	return true
}

// classify 把接口错误归类。
func (c *client) classify(status, code int, msg string) error {
	low := strings.ToLower(msg)
	var kind error
	switch {
	case status == http.StatusUnauthorized || code == 31001 || strings.Contains(low, "require login") || strings.Contains(low, "login") && strings.Contains(low, "guest") || strings.Contains(msg, "未登录"):
		kind = vfs.ErrAuthExpired
	case status == http.StatusTooManyRequests || strings.Contains(msg, "频繁") || strings.Contains(low, "too many"):
		kind = vfs.ErrRateLimited
	case strings.Contains(msg, "同名") || strings.Contains(low, "conflict") || strings.Contains(low, "exist") && !strings.Contains(low, "not exist"):
		kind = vfs.ErrExist
	case strings.Contains(msg, "不存在") || strings.Contains(msg, "已删除") || strings.Contains(low, "not exist") || strings.Contains(low, "not found"):
		kind = vfs.ErrNotExist
	case strings.Contains(msg, "容量") || strings.Contains(msg, "空间不足") || strings.Contains(low, "capacity"):
		kind = vfs.ErrQuotaExceeded
	case status == http.StatusForbidden || strings.Contains(msg, "无权限") || strings.Contains(low, "forbidden"):
		kind = vfs.ErrPermission
	case status >= 500:
		kind = vfs.ErrUnavailable
	default:
		kind = vfs.ErrConflict
	}
	return netdisk.APIError(c.v.Name, kind, code, msg)
}

// call 调用网页端接口（path 相对 Variant.API，也可以是完整地址）。out 接收 data，meta 接收 metadata（都可为 nil）。
func (c *client) call(ctx context.Context, method, path string, q url.Values, body any, out, meta any, idempotent bool) error {
	return c.callAs(ctx, method, path, q, body, out, meta, idempotent, c.classify)
}

// callAs 与 call 相同，但用 cls 归类接口错误（分享接口有自己的错误语义）。
func (c *client) callAs(ctx context.Context, method, path string, q url.Values, body any, out, meta any, idempotent bool,
	cls func(status, code int, msg string) error) error {
	u := path
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		u = c.v.API + path
	}
	if q == nil {
		q = url.Values{}
	}
	q.Set("pr", c.v.PR)
	q.Set("fr", "pc")
	u += "?" + q.Encode()
	var raw []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return vfs.Wrap("api", "", vfs.ErrInvalidConfig, err)
		}
		raw = b
	}
	cookie := c.currentCookie()
	resp, err := netdisk.Do(ctx, c.hc, "api", c.v.Name, idempotent, func() (*http.Request, error) {
		var req *http.Request
		var err error
		if raw != nil {
			req, err = http.NewRequest(method, u, bytes.NewReader(raw))
		} else {
			req, err = http.NewRequest(method, u, nil)
		}
		if err != nil {
			return nil, err
		}
		c.v.webHeaders(req.Header)
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		if raw != nil {
			req.Header.Set("Content-Type", "application/json;charset=UTF-8")
		}
		return req, nil
	})
	if err != nil {
		return err
	}
	if cookie != "" {
		c.absorbCookies(ctx, resp.Cookies)
	}
	var env envelope
	if json.Unmarshal(resp.Body, &env) != nil {
		if resp.Status == http.StatusUnauthorized {
			return cls(resp.Status, 0, "未登录")
		}
		return vfs.Errorf("api", "", vfs.ErrUnavailable, "%s返回了无法识别的内容（HTTP %d）", c.v.Name, resp.Status)
	}
	if env.Code != 0 || resp.Status >= 400 || (env.Status != 0 && env.Status >= 400) {
		st := resp.Status
		if st < 400 && env.Status >= 400 {
			st = env.Status
		}
		return cls(st, env.Code, env.Message)
	}
	if out != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return vfs.Errorf("api", "", vfs.ErrUnavailable, "%s返回的数据格式不正确", c.v.Name)
		}
	}
	if meta != nil && len(env.Metadata) > 0 {
		_ = json.Unmarshal(env.Metadata, meta)
	}
	return nil
}

// waitTask 轮询异步任务（移动、删除、分享等）直到完成。
func (c *client) waitTask(ctx context.Context, taskID string) (json.RawMessage, error) {
	if taskID == "" {
		return nil, nil
	}
	for i := 0; i < 120; i++ {
		var r struct {
			Status int `json:"status"`
		}
		var raw json.RawMessage
		if err := c.call(ctx, http.MethodGet, "/task", url.Values{"task_id": {taskID}, "retry_index": {itoa(i)}}, nil, &raw, nil, true); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &r)
		if r.Status == 2 {
			return raw, nil
		}
		d := 300 * time.Millisecond
		if i > 10 {
			d = time.Second
		}
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, netdisk.NetErr("task", "", ctx.Err())
		case <-t.C:
		}
	}
	return nil, vfs.Errorf("task", "", vfs.ErrUnavailable, "%s：后台任务超时", c.v.Name)
}

func itoa(i int) string { return strconv.Itoa(i) }
