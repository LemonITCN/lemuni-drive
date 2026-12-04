package tianyi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

type client struct {
	ep   endpoints
	hc   *http.Client
	deps vfs.Deps

	mu     sync.Mutex
	cookie string

	// 上传用的会话密钥与 RSA 公钥（按需获取并缓存）
	upMu       sync.Mutex
	sessionKey string
	rsaKey     *rsaPub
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

func cookieValue(cookie, n string) string {
	for _, p := range strings.Split(cookie, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if ok && k == n {
			return v
		}
	}
	return ""
}

func (c *client) currentCookie() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cookie
}

// codeString 把 res_code（数字或字符串）转成字符串。
func codeString(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if strings.HasPrefix(s, `"`) {
		var v string
		_ = json.Unmarshal(raw, &v)
		return v
	}
	return s
}

// classify 把网页版接口的错误归类。
func classify(code, msg string, status int) error {
	lc := strings.ToLower(code)
	var kind error
	switch {
	case strings.Contains(lc, "session") || strings.Contains(lc, "login") || strings.Contains(lc, "token") || status == http.StatusUnauthorized ||
		strings.Contains(msg, "未登录") || strings.Contains(msg, "登录"):
		kind = vfs.ErrAuthExpired
	case strings.Contains(lc, "notfound") || strings.Contains(lc, "notexist") || strings.Contains(msg, "不存在") || strings.Contains(msg, "已删除"):
		kind = vfs.ErrNotExist
	case strings.Contains(lc, "exist") || strings.Contains(lc, "conflict") || strings.Contains(msg, "已存在") || strings.Contains(msg, "同名"):
		kind = vfs.ErrExist
	case strings.Contains(lc, "space") || strings.Contains(lc, "capacity") || strings.Contains(msg, "空间不足"):
		kind = vfs.ErrQuotaExceeded
	case strings.Contains(lc, "toomany") || strings.Contains(lc, "frequen") || strings.Contains(msg, "频繁") || status == http.StatusTooManyRequests:
		kind = vfs.ErrRateLimited
	case strings.Contains(lc, "toolarge") || strings.Contains(lc, "exceed"):
		kind = vfs.ErrTooLarge
	case strings.Contains(lc, "permission") || strings.Contains(lc, "forbidden") || status == http.StatusForbidden:
		kind = vfs.ErrPermission
	case status >= 500:
		kind = vfs.ErrUnavailable
	default:
		kind = vfs.ErrConflict
	}
	if msg == "" {
		msg = code
	}
	return netdisk.APIError(name, kind, code, msg)
}

// web 调用 cloud.189.cn 的网页接口：GET 用 query，POST 用表单；out 接收整个响应。
func (c *client) web(ctx context.Context, method, path string, params url.Values, out any, idempotent bool) error {
	u := path
	if !strings.HasPrefix(u, "http") {
		u = c.ep.Web + path
	}
	if params == nil {
		params = url.Values{}
	}
	var form string
	if method == http.MethodGet {
		params.Set("noCache", noCache())
		u += "?" + params.Encode()
	} else {
		form = params.Encode()
	}
	cookie := c.currentCookie()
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
		req.Header.Set("Accept", "application/json;charset=UTF-8")
		req.Header.Set("Referer", c.ep.Web+"/web/main/")
		req.Header.Set("User-Agent", webUA)
		req.Header.Set("Cookie", cookie)
		return req, nil
	})
	if err != nil {
		return err
	}
	return decode(resp, out)
}

// noCache 生成网页版请求里的 noCache 参数（与网页一致的 0.xxxx 随机数形式）。
func noCache() string {
	n, _ := strconv.ParseUint(netdisk.RandHex(6), 16, 64)
	return "0." + strconv.FormatUint(n, 10)
}

// decode 检查网页接口的错误字段并解析响应。
func decode(resp *netdisk.Response, out any) error {
	var e struct {
		ResCode    json.RawMessage `json:"res_code"`
		ResMessage string          `json:"res_message"`
		ErrorCode  string          `json:"errorCode"`
		ErrorMsg   string          `json:"errorMsg"`
		Code       string          `json:"code"`
		Msg        string          `json:"msg"`
	}
	if json.Unmarshal(resp.Body, &e) != nil {
		if resp.Status == http.StatusUnauthorized || resp.Status == http.StatusFound {
			return classify("InvalidSessionKey", "登录已失效", http.StatusUnauthorized)
		}
		return vfs.Errorf("api", "", vfs.ErrUnavailable, "%s返回了无法识别的内容（HTTP %d）", name, resp.Status)
	}
	code := codeString(e.ResCode)
	switch {
	case e.ErrorCode != "":
		return classify(e.ErrorCode, e.ErrorMsg, resp.Status)
	case code != "" && code != "0":
		return classify(code, e.ResMessage, resp.Status)
	case e.Code != "" && e.Code != "SUCCESS":
		return classify(e.Code, e.Msg, resp.Status)
	case resp.Status >= 400:
		return classify(strconv.Itoa(resp.Status), "", resp.Status)
	}
	if out != nil {
		if err := json.Unmarshal(resp.Body, out); err != nil {
			return vfs.Errorf("api", "", vfs.ErrUnavailable, "%s返回的数据格式不正确", name)
		}
	}
	return nil
}
