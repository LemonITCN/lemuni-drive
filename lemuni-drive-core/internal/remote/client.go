// Package remote 是远程 LemuniDrive 服务器的客户端（spec §11）：
//
//   - Client：到一台服务器的 HTTP 接口客户端（设备令牌鉴权、错误码映射回 vfs.Err*、幂等请求重试），
//     也是 lemuni 驱动（internal/drivers/lemuni）的传输层；
//   - Manager：添加 / 登录 / 删除服务器（api.RemoteManager）、把服务器上的存储接进本机统一命名空间
//     （engine.RemoteProvider）、把「管理服务器」的请求转发给服务器（/api/v1/remotes/{id}/proxy/...）。
//
// 安全要点：设备令牌只放在发往该服务器的 Authorization 头里，不进日志、错误与审计；不跟随重定向
// （防止把令牌带去别处）；TLS 按系统信任链校验，不提供忽略证书错误；明文 http 只允许回环与私有网段，
// 并在每次拨号时按实际连接的 IP 再检查一次（防 DNS 重绑定到公网）。
package remote

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/netsafe"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// APIPrefix 是服务器接口前缀。
const APIPrefix = "/api/v1"

// 响应体大小上限（JSON）。列表单页最多 1000 条，16 MiB 足够。
const maxJSONResponse = 16 << 20

// ErrPlainPublic 表示明文 http 地址实际连到了公网地址。
var ErrPlainPublic = errors.New("明文 http 只允许连接回环或私有网段地址")

// Client 是到一台 LemuniDrive 服务器的接口客户端。并发安全。
type Client struct {
	base  *url.URL // scheme://host[:port][/前缀]，不带结尾 /
	hc    *http.Client
	token string
	ua    string
	// onUnauthorized 在服务器回 401（设备令牌失效 / 被吊销）时调用，参数为本次使用的令牌。
	onUnauthorized func(token string)
	// sleep 用于重试退避（测试可替换）。
	sleep func(ctx context.Context, d time.Duration) error
}

// NewClient 创建客户端。token 为空时只能调用不需要登录的接口。hc 为 nil 时按地址协议创建（见 NewHTTPClient）。
func NewClient(base *url.URL, token string, hc *http.Client) *Client {
	b := *base
	b.Path = strings.TrimRight(b.Path, "/")
	b.RawPath, b.RawQuery, b.Fragment, b.User = "", "", "", nil
	if hc == nil {
		hc = NewHTTPClient(b.Scheme == "http")
	}
	return &Client{base: &b, hc: hc, token: token, ua: version.Product + "/" + version.Version, sleep: sleepCtx}
}

// Base 返回服务器地址（副本）。
func (c *Client) Base() *url.URL {
	b := *c.base
	return &b
}

// HTTPClient 返回底层 HTTP 客户端（代理转发使用其 Transport）。
func (c *Client) HTTPClient() *http.Client { return c.hc }

// AuthHeader 返回直接请求本服务器接口地址（如 URL("/fs/thumb", …)）时要带的请求头：User-Agent 与设备令牌。
// 只能用于发往本服务器（Base 同源）的请求，不能交给别的地址。
func (c *Client) AuthHeader() http.Header {
	h := http.Header{}
	h.Set("User-Agent", c.ua)
	if c.token != "" {
		h.Set("Authorization", "Bearer "+c.token)
	}
	return h
}

// URL 返回接口地址：<base>/api/v1<apiPath>?<q>。
func (c *Client) URL(apiPath string, q url.Values) *url.URL {
	u := *c.base
	u.Path = c.base.Path + APIPrefix + apiPath
	u.RawPath = ""
	if len(q) > 0 {
		u.RawQuery = q.Encode()
	}
	return &u
}

// NewHTTPClient 创建连接服务器用的 HTTP 客户端：
//   - 出站走 netsafe（本机所有者添加，允许内网；云元数据地址始终拒绝），不走环境代理；
//   - plain 为 true（明文 http）时，拨号后核对实际连接的地址必须是回环或私有网段；
//   - 不跟随重定向（3xx 当错误处理），防止设备令牌被带去别的地址；
//   - TLS 按系统信任链校验，最低 TLS 1.2。
func NewHTTPClient(plain bool) *http.Client {
	tr := netsafe.ForOwner(true).Transport()
	// 服务器收完请求体后可能还要把数据写进后端存储（例如需要先算哈希的网盘），给足等待响应头的时间，整体由 ctx 控制
	tr.ResponseHeaderTimeout = 30 * time.Minute
	if plain {
		dial := tr.DialContext
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if !privateAddr(conn.RemoteAddr()) {
				_ = conn.Close()
				return nil, ErrPlainPublic
			}
			return conn, nil
		}
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func privateAddr(a net.Addr) bool {
	ta, ok := a.(*net.TCPAddr)
	if !ok {
		return false
	}
	ip, ok := netip.AddrFromSlice(ta.IP)
	return ok && PrivateIP(ip)
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// PrivateIP 判断地址是否属于允许明文 http 的范围：回环、私有网段（含 IPv6 ULA）、链路本地、
// 运营商级 NAT 段 100.64.0.0/10（Tailscale 等组网常用）。云元数据地址由 netsafe 另行拒绝。
func PrivateIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip)
}

// Request 是一次接口请求。
type Request struct {
	Method string
	Path   string // 以 / 开头，不含 /api/v1 前缀
	Query  url.Values
	// JSON 非 nil 时序列化为请求体（Content-Type: application/json）。
	JSON any
	// Body 原始请求体；Size 为长度（< 0 表示未知，分块传输）。
	Body   io.Reader
	Size   int64
	Header http.Header
	// NoAuth 不带设备令牌（登录接口）。
	NoAuth bool
}

// idempotent 判断请求能否在网络错误后安全重试。
func (r *Request) idempotent() bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.Body == nil && r.JSON == nil
}

// Do 发送请求。2xx 返回响应（调用方负责关闭 Body）；其他状态读取错误体并返回 *APIError。
// 网络错误返回 *APIError（Code 为 unavailable 等，Status 为 0）。
func (c *Client) Do(ctx context.Context, req Request) (*http.Response, error) {
	const maxRetry = 4
	delay := 500 * time.Millisecond
	for attempt := 0; ; attempt++ {
		resp, err := c.once(ctx, &req)
		if err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp, nil
		}
		var aerr *APIError
		if err != nil {
			aerr = netError(err)
		} else {
			aerr = readError(resp)
			if aerr.Status == http.StatusUnauthorized && aerr.Code == "unauthorized" && !req.NoAuth && c.onUnauthorized != nil {
				c.onUnauthorized(c.token)
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if attempt >= maxRetry || !req.idempotent() || !aerr.retryable() {
			return nil, aerr
		}
		d := delay
		if aerr.Retry > 0 && aerr.Retry <= 30*time.Second {
			d = aerr.Retry
		}
		if err := c.sleep(ctx, d); err != nil {
			return nil, err
		}
		delay = min(delay*2, 8*time.Second)
	}
}

func (c *Client) once(ctx context.Context, req *Request) (*http.Response, error) {
	var body io.Reader
	size := int64(0)
	ctype := ""
	switch {
	case req.JSON != nil:
		b, err := json.Marshal(req.JSON)
		if err != nil {
			return nil, err
		}
		body, size, ctype = bytes.NewReader(b), int64(len(b)), "application/json"
	case req.Body != nil:
		body, size = req.Body, req.Size
	}
	hr, err := http.NewRequestWithContext(ctx, req.Method, c.URL(req.Path, req.Query).String(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		hr.ContentLength = size
		if size == 0 {
			hr.Body = http.NoBody
		}
	}
	for k, v := range req.Header {
		hr.Header[k] = v
	}
	if ctype != "" {
		hr.Header.Set("Content-Type", ctype)
	}
	hr.Header.Set("Accept", "application/json")
	hr.Header.Set("User-Agent", c.ua)
	if !req.NoAuth && c.token != "" {
		hr.Header.Set("Authorization", "Bearer "+c.token)
	}
	return c.hc.Do(hr)
}

// JSON 发送请求并把 2xx 响应解析到 out（out 为 nil 时丢弃响应体）。
func (c *Client) JSON(ctx context.Context, req Request, out any) error {
	resp, err := c.Do(ctx, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONResponse)).Decode(out); err != nil {
		return &APIError{Code: "unavailable", Message: "服务器返回的内容无法解析（请确认地址指向 LemuniDrive 服务器）"}
	}
	return nil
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

// ---------- 错误 ----------

// APIError 是服务器返回的错误（或连接失败）。能用 errors.Is 归到 vfs 统一错误。
// Message 来自服务器（服务器保证不含凭据）或本地说明，不含令牌与请求地址。
type APIError struct {
	Status  int // HTTP 状态；0 表示没有拿到响应（网络错误）
	Code    string
	Message string
	Detail  map[string]any
	Retry   time.Duration
	err     error // 底层网络错误（不含令牌；只给本机日志）
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return "服务器：" + e.Message
	}
	return "服务器：" + e.Code
}

func (e *APIError) Unwrap() error { return e.err }

// Is 让 errors.Is(err, vfs.ErrNotExist) 等成立。
func (e *APIError) Is(target error) bool {
	k := e.Kind()
	return k != nil && k == target
}

// Kind 返回对应的 vfs 统一错误；归不了类返回 nil。
func (e *APIError) Kind() error {
	if k, ok := codeKinds[e.Code]; ok {
		return k
	}
	switch {
	case e.Status == http.StatusUnauthorized:
		return vfs.ErrAuthExpired
	case e.Status == http.StatusForbidden:
		return vfs.ErrPermission
	case e.Status == http.StatusNotFound:
		return vfs.ErrNotExist
	case e.Status == http.StatusTooManyRequests:
		return vfs.ErrRateLimited
	case e.Status == 0 || e.Status == http.StatusBadGateway || e.Status == http.StatusServiceUnavailable || e.Status == http.StatusGatewayTimeout:
		return vfs.ErrUnavailable
	}
	return nil
}

// Offset 返回错误 detail 里的 offset（断点续传：服务端已接收的字节数）。
func (e *APIError) Offset() (int64, bool) {
	switch v := e.Detail["offset"].(type) {
	case float64:
		return int64(v), true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	}
	return 0, false
}

func (e *APIError) retryable() bool {
	switch e.Status {
	case 0:
		return e.Code == "unavailable" && !errors.Is(e.err, ErrPlainPublic) && !errors.Is(e.err, netsafe.ErrBlocked) && !isCertErr(e.err)
	case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// codeKinds 是服务器错误码（internal/apierr）到 vfs 统一错误的映射。
var codeKinds = map[string]error{
	"not_found":           vfs.ErrNotExist,
	"already_exists":      vfs.ErrExist,
	"not_a_directory":     vfs.ErrNotDir,
	"is_a_directory":      vfs.ErrIsDir,
	"directory_not_empty": vfs.ErrNotEmpty,
	"permission_denied":   vfs.ErrPermission,
	"forbidden":           vfs.ErrPermission,
	"reauth_required":     vfs.ErrPermission,
	"blocked_address":     vfs.ErrPermission,
	"unauthorized":        vfs.ErrAuthExpired, // 设备令牌失效 / 被吊销
	"totp_required":       vfs.ErrAuthExpired,
	"totp_setup_required": vfs.ErrAuthExpired,
	"auth_expired":        vfs.ErrAuthExpired, // 服务器上该存储自身的登录失效
	"rate_limited":        vfs.ErrRateLimited,
	"quota_exceeded":      vfs.ErrQuotaExceeded,
	"not_supported":       vfs.ErrNotSupported,
	"invalid_path":        vfs.ErrInvalidPath,
	"invalid_config":      vfs.ErrInvalidConfig,
	"too_large":           vfs.ErrTooLarge,
	"size_mismatch":       vfs.ErrSizeMismatch,
	"conflict":            vfs.ErrConflict,
	"unavailable":         vfs.ErrUnavailable,
	"timeout":             vfs.ErrUnavailable,
	"server_disabled":     vfs.ErrUnavailable,
	"setup_required":      vfs.ErrUnavailable,
	"canceled":            vfs.ErrUnavailable,
	"bad_request":         vfs.ErrInvalidArgument, // 参数不对（如访问链接的域名、有效期），原样告诉用户
}

// readError 读取错误响应（并关闭 Body）。
func readError(resp *http.Response) *APIError {
	defer resp.Body.Close()
	e := &APIError{Status: resp.StatusCode}
	if ra := resp.Header.Get("Retry-After"); ra != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(ra)); err == nil && n >= 0 {
			e.Retry = time.Duration(n) * time.Second
		}
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		e.Code, e.Message = "unavailable", "服务器返回了重定向，请检查地址是否正确（例如应使用 https）"
		return e
	}
	var body struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Detail  map[string]any `json:"detail"`
		} `json:"error"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if json.Unmarshal(b, &body) == nil && body.Error.Code != "" {
		e.Code = clip(body.Error.Code, 64)
		e.Message = clip(body.Error.Message, 500)
		e.Detail = body.Error.Detail
		return e
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		e.Code, e.Message = "unauthorized", "服务器拒绝了登录凭据"
	case resp.StatusCode == http.StatusNotFound:
		e.Code, e.Message = "not_found", "服务器上没有这个接口或资源（请确认地址指向 LemuniDrive 服务器）"
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		e.Code, e.Message = "bad_request", "请求的区间超出文件范围"
	case resp.StatusCode >= 500:
		e.Code, e.Message = "unavailable", fmt.Sprintf("服务器暂时不可用（HTTP %d）", resp.StatusCode)
	default:
		e.Code, e.Message = "bad_request", fmt.Sprintf("服务器返回了无法识别的响应（HTTP %d）", resp.StatusCode)
	}
	return e
}

// netError 把连接错误转换成 *APIError（说明里不含请求地址与令牌）。
func netError(err error) *APIError {
	e := &APIError{Code: "unavailable", err: err}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err // url.Error 的文本包含完整地址，不对外
		e.err = err
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		e.Code, e.Message = "canceled", "请求已取消或超时"
	case errors.Is(err, ErrPlainPublic):
		e.Code, e.Message = "blocked_address", "明文 http 地址实际连到了公网地址，已拒绝（请改用 https）"
	case errors.Is(err, netsafe.ErrBlocked):
		e.Code, e.Message = "blocked_address", "服务器地址被出站安全策略拦截（云元数据或保留地址）"
	case isCertErr(err):
		e.Message = "服务器证书没有通过系统信任链校验（不支持忽略证书错误，请为服务器配置受信任的证书）"
	default:
		var de *net.DNSError
		var oe *net.OpError
		switch {
		case errors.As(err, &de):
			e.Message = "无法解析服务器域名"
		case errors.As(err, &oe):
			e.Message = "无法连接服务器（网络不通或服务器未开启 Web 端）"
		default:
			e.Message = "与服务器的连接中断"
		}
	}
	return e
}

func isCertErr(err error) bool {
	if err == nil {
		return false
	}
	var ua x509.UnknownAuthorityError
	var hn x509.HostnameError
	var ci x509.CertificateInvalidError
	return errors.As(err, &ua) || errors.As(err, &hn) || errors.As(err, &ci) || strings.Contains(err.Error(), "tls: failed to verify certificate")
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// WrapError 把 Client 返回的错误包装成 *vfs.Error（带操作与相对存储根的路径），供驱动返回给引擎。
// 说明文字来自服务器（服务器保证不含凭据），限流时带建议的重试间隔。
func WrapError(op, path string, err error) error {
	if err == nil {
		return nil
	}
	var ae *APIError
	if !errors.As(err, &ae) {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return &vfs.Error{Op: op, Path: path, Err: err, Message: "请求服务器失败"}
	}
	msg := ae.Message
	if msg == "" {
		msg = ae.Code
	}
	return &vfs.Error{Op: op, Path: path, Kind: ae.Kind(), Message: "服务器：" + msg, Err: ae, Retry: ae.Retry}
}
