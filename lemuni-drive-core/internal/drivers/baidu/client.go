package baidu

import (
	"bytes"
	"context"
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

// endpoints 是百度各服务的基础地址，测试时替换成 httptest 服务器。
type endpoints struct {
	Pan      string // 网盘接口
	PCS      string // 上传 / PCS 接口
	OAuth    string // 开放平台授权
	Passport string // 账号登录（扫码）
}

var defaultEndpoints = endpoints{
	Pan:      "https://pan.baidu.com",
	PCS:      "https://d.pcs.baidu.com",
	OAuth:    "https://openapi.baidu.com",
	Passport: "https://passport.baidu.com",
}

// 可在测试里缩短的等待时间。
var (
	httpRetryBase   = 500 * time.Millisecond                                               // 网络错误 / 5xx 指数退避的起点
	rateLimitDelays = []time.Duration{3 * time.Second, 10 * time.Second, 30 * time.Second} // 业务限流（31034）退避
)

const (
	// webAppID 是百度网盘网页端与 PCS 接口使用的固定应用号（网页端请求里公开可见；开放平台 locateupload 文档也规定用它）。
	webAppID = "250528"
	// 网页模式调用网盘接口时的 User-Agent（与普通浏览器一致）。
	webAPIUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	// 开放平台文档要求的 User-Agent。
	openAPIUserAgent = "pan.baidu.com"
	// 网页模式下载 dlink 默认使用的 User-Agent（百度对下载请求校验 UA；可在高级设置里改）。
	webDownloadUserAgent = "netdisk"
	maxJSONBody          = 32 << 20
)

// client 封装两种登录方式下的认证与请求细节。
type client struct {
	web bool
	ep  endpoints
	hc  *http.Client
	log vfs.Logger

	// 网页扫码模式
	cookie   string
	bdMu     sync.Mutex
	bdstoken string

	// 开放平台模式
	tok *tokenSource
}

// trusted 判断地址能不能带凭据访问：只允许百度自己的 https 域名（或测试时配置的基础地址）。
func (c *client) trusted(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if u.Scheme == "https" && (h == "baidu.com" || strings.HasSuffix(h, ".baidu.com") || strings.HasSuffix(h, ".baidupcs.com")) {
		return true
	}
	for _, b := range []string{c.ep.Pan, c.ep.PCS, c.ep.OAuth, c.ep.Passport} {
		if bu, err := url.Parse(b); err == nil && bu.Scheme == u.Scheme && strings.EqualFold(bu.Host, u.Host) {
			return true
		}
	}
	return false
}

// doHTTP 发送请求：网络错误、408 / 429 / 5xx 指数退避重试，最多 5 次。build 每次重新生成请求（请求体可重放）。
func doHTTP(ctx context.Context, hc *http.Client, build func() (*http.Request, error)) (*http.Response, error) {
	var lastErr error
	for attempt := 0; attempt <= 5; attempt++ {
		if attempt > 0 {
			d := httpRetryBase << (attempt - 1)
			if err := sleepCtx(ctx, d); err != nil {
				return nil, err
			}
		}
		req, err := build()
		if err != nil {
			return nil, err
		}
		resp, err := hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = err
			continue
		}
		switch {
		case resp.StatusCode == http.StatusRequestTimeout, resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode >= 500:
			// 百度部分接口在 5xx 时也会带 JSON 业务错误；最后一次就把响应交给调用方解析。
			if attempt == 5 {
				return resp, nil
			}
			io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		return resp, nil
	}
	return nil, lastErr
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// status 是百度接口通用的错误字段。网盘接口用 errno / errmsg，PCS 接口用 error_code / error_msg。
type status struct {
	Errno     bdInt  `json:"errno"`
	Errmsg    string `json:"errmsg"`
	ShowMsg   string `json:"show_msg"`
	ErrorCode bdInt  `json:"error_code"`
	ErrorMsg  string `json:"error_msg"`
}

func (s status) err() *apiError {
	if s.Errno != 0 {
		msg := s.Errmsg
		if msg == "" {
			msg = s.ShowMsg
		}
		return &apiError{Code: int64(s.Errno), Msg: msg}
	}
	if s.ErrorCode != 0 {
		return &apiError{Code: int64(s.ErrorCode), Msg: s.ErrorMsg, PCS: true}
	}
	return nil
}

// body 描述请求体；每次重试都重新生成，保证可以重放。
type body struct {
	form      url.Values
	multipart func() (io.Reader, string) // 返回请求体和 Content-Type
}

// call 调用一个网盘 / PCS 接口：按登录方式带上凭据；开放平台令牌失效时刷新一次；限流时退避重试；最后把 JSON 解到 out。
// needToken 为 true 时网页模式会自动带上 bdstoken（写操作需要）。
func (c *client) call(ctx context.Context, method, endpoint string, q url.Values, b *body, needToken bool, out any) error {
	var tok string
	if !c.web {
		var err error
		if tok, err = c.tok.token(ctx); err != nil {
			return err
		}
	} else if needToken {
		bt, err := c.bdToken(ctx)
		if err != nil {
			return err
		}
		q = cloneValues(q)
		q.Set("bdstoken", bt)
	}
	refreshed := false
	retries := 0
	for {
		err := c.callOnce(ctx, method, endpoint, q, b, tok, out)
		var ae *apiError
		if err == nil || !errors.As(err, &ae) {
			return err
		}
		if ae.authInvalid() && !c.web && !refreshed {
			refreshed = true
			if tok, err = c.tok.forceRefresh(ctx, tok); err != nil {
				return err
			}
			continue
		}
		if ae.Code == 31034 && retries < len(rateLimitDelays) {
			if err := sleepCtx(ctx, rateLimitDelays[retries]); err != nil {
				return err
			}
			retries++
			continue
		}
		return ae
	}
}

func cloneValues(q url.Values) url.Values {
	out := url.Values{}
	for k, v := range q {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// authorize 给请求加上凭据与公共参数。
func (c *client) authorize(req *http.Request, q url.Values, tok string) {
	if c.web {
		q.Set("app_id", webAppID)
		q.Set("web", "1")
		q.Set("clienttype", "0")
		q.Set("channel", "chunlei")
		req.Header.Set("User-Agent", webAPIUserAgent)
		ref := "https://pan.baidu.com/disk/main"
		ck := c.cookie
		// 分享接口：请求级的附加 Cookie（BDCLND，提取码校验结果）与 Referer（见 share.go）。
		if x, ok := req.Context().Value(shareReqKey{}).(shareReq); ok {
			if x.cookie != "" {
				if ck != "" {
					ck += "; "
				}
				ck += x.cookie
			}
			if x.referer != "" {
				ref = x.referer
			}
		}
		req.Header.Set("Referer", ref)
		if ck != "" && c.trusted(req.URL.String()) {
			req.Header.Set("Cookie", ck)
		}
	} else {
		q.Set("access_token", tok)
		req.Header.Set("User-Agent", openAPIUserAgent)
	}
	req.URL.RawQuery = q.Encode()
}

func (c *client) callOnce(ctx context.Context, method, endpoint string, q url.Values, b *body, tok string, out any) error {
	if !c.trusted(endpoint) {
		return errors.New("百度网盘返回的接口地址不可信")
	}
	resp, err := doHTTP(ctx, c.hc, func() (*http.Request, error) {
		var rd io.Reader
		ctype := ""
		if b != nil {
			switch {
			case b.multipart != nil:
				rd, ctype = b.multipart()
			case b.form != nil:
				rd, ctype = strings.NewReader(b.form.Encode()), "application/x-www-form-urlencoded"
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, endpoint, rd)
		if err != nil {
			return nil, errors.New("百度网盘接口地址不正确")
		}
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		c.authorize(req, cloneValues(q), tok)
		return req, nil
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody))
	if err != nil {
		return err
	}
	var st status
	if err := json.Unmarshal(data, &st); err != nil {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return &apiError{Code: -6}
		}
		return fmt.Errorf("百度网盘返回了无法识别的内容（HTTP %d）", resp.StatusCode)
	}
	if ae := st.err(); ae != nil {
		// 批量操作（errno 12）的细节在 info 里：尽量把响应解出来给调用方看。
		if out != nil {
			_ = json.Unmarshal(bytes.TrimSpace(data), out)
		}
		return ae
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("百度网盘返回 HTTP %d", resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(bytes.TrimSpace(data), out); err != nil {
			return errors.New("百度网盘返回了无法识别的内容")
		}
	}
	return nil
}

// bdToken 取网页端写操作需要的 bdstoken（登录后固定，进程内缓存）。
func (c *client) bdToken(ctx context.Context) (string, error) {
	c.bdMu.Lock()
	defer c.bdMu.Unlock()
	if c.bdstoken != "" {
		return c.bdstoken, nil
	}
	var res struct {
		Result struct {
			Bdstoken string `json:"bdstoken"`
			UK       bdInt  `json:"uk"`
		} `json:"result"`
	}
	q := url.Values{"fields": {`["bdstoken","token","uk","isdocuser","servertime"]`}}
	if err := c.callOnce(ctx, http.MethodGet, c.ep.Pan+"/api/gettemplatevariable", q, nil, "", &res); err != nil {
		return "", err
	}
	if res.Result.Bdstoken == "" {
		// 没有 bdstoken 基本等于未登录。
		return "", &apiError{Code: -6}
	}
	c.bdstoken = res.Result.Bdstoken
	return c.bdstoken, nil
}

// cookieHas 判断 Cookie 字符串里有没有某个键。
func cookieHas(cookie, key string) bool {
	for _, part := range strings.Split(cookie, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.TrimSpace(k) == key && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// normalizeCookie 把用户粘贴的 Cookie（可能带换行、「Cookie:」前缀）整理成一行。
func normalizeCookie(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 7 && strings.EqualFold(s[:7], "cookie:") {
		s = s[7:]
	}
	var parts []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == '\n' || r == '\r' }) {
		p = strings.TrimSpace(p)
		if k, v, ok := strings.Cut(p, "="); ok && strings.TrimSpace(k) != "" {
			parts = append(parts, strings.TrimSpace(k)+"="+strings.TrimSpace(v))
		}
	}
	return strings.Join(parts, "; ")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
