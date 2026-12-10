package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/web"
)

// 转发给服务器的请求头（白名单）。本机的 Cookie、CSRF、Authorization、Origin、Referer、X-Forwarded-* 一律不转发。
// X-Lemuni-Client-Caps 是本机客户端的能力声明（如 webview：能内嵌官方登录页），服务器据此决定能否下发内嵌登录页步骤。
var proxyReqHeaders = []string{
	"Accept", "Accept-Language", "Content-Type", "Range", "If-Range", "If-Match", "If-None-Match",
	"If-Modified-Since", "If-Unmodified-Since", "Last-Event-ID", vfs.ClientCapsHeader,
}

// 回给本机界面的响应头（白名单）。Set-Cookie、X-Lemuni-CSRF 等服务器会话相关的头不回传，
// 安全头由本函数按「隔离预览」重新设置。
var proxyRespHeaders = []string{
	"Content-Type", "Content-Length", "Content-Range", "Content-Disposition", "Accept-Ranges", "Last-Modified",
	"ETag", "Retry-After", "Cache-Control",
}

// 服务器回这些错误码时不能原样交给本机界面：本机界面会当成自己的会话失效而跳回登录页。
var globalAuthCodes = map[string]bool{"unauthorized": true, "totp_required": true, "totp_setup_required": true, "setup_required": true}

// Proxy 实现 api.RemoteManager：把 /api/v1/remotes/{id}/proxy/<rest> 转发为服务器上的 /api/v1/<rest>，
// 带本机保存的设备令牌（spec §11「管理服务器」）。
//
// 安全：
//   - 只转发到该服务器的固定地址（rest 只作为路径拼在 /api/v1 之后），不跟随重定向；
//   - 请求头按白名单转发，不带本机 Cookie / CSRF / 来源信息；
//   - 响应头按白名单回传；所有响应都按隔离预览处理（Content-Type 经 SafeInlineType，CSP sandbox），
//     服务器即使被攻破也不能借本机的源执行脚本；
//   - 服务器的 401（设备令牌失效）改写成 auth_expired，并把服务器标为「需要重新登录」。
func (m *Manager) Proxy(w http.ResponseWriter, r *http.Request, id int64, rest string) {
	ctx := r.Context()
	if !strings.HasPrefix(rest, "/") || strings.Contains(rest, "..") || strings.Contains(rest, "\\") || strings.ContainsAny(rest, "?#") {
		writeProxyErr(w, apierr.BadRequest("转发路径不正确"))
		return
	}
	c, _, err := m.client(ctx, id)
	if err != nil {
		if errors.Is(err, vfs.ErrNotExist) {
			writeProxyErr(w, apierr.NotFound("远程服务器"))
			return
		}
		writeProxyErr(w, apierr.From(err))
		return
	}
	target := c.URL(rest, nil)
	// /play/<令牌>/…（在线播放地址，spec §15.6）不在 /api/v1 下，令牌即授权，不带设备令牌；
	// 网页端管理远程服务器时只能经本机转发播放（页面 CSP 只放行本站）。
	play := strings.HasPrefix(rest, "/play/")
	if play {
		target.Path = c.base.Path + rest
	}
	target.RawQuery = r.URL.RawQuery
	tok := c.token
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL = target
			pr.Out.Host = target.Host
			h := http.Header{}
			for _, k := range proxyReqHeaders {
				if v := pr.In.Header.Values(k); len(v) > 0 {
					h[k] = append([]string(nil), v...)
				}
			}
			if !play {
				h.Set("Authorization", "Bearer "+tok)
			}
			h.Set("User-Agent", c.ua)
			pr.Out.Header = h
		},
		Transport:     c.hc.Transport,
		FlushInterval: -1, // 事件流（SSE）与大文件逐块回传
		ModifyResponse: func(resp *http.Response) error {
			return m.filterResponse(resp, id, tok)
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if ctx.Err() != nil {
				return
			}
			ae := netError(err)
			writeProxyErr(w, apierr.New(apierr.CodeUnavailable, ae.Message))
		},
	}
	// 本机接口层已经写了应用页面的 CSP；转发的响应改用隔离预览的安全头（在 filterResponse 里设置）
	w.Header().Del("Content-Security-Policy")
	w.Header().Del("X-Frame-Options")
	rp.ServeHTTP(w, r)
}

func (m *Manager) filterResponse(resp *http.Response, id int64, tok string) error {
	in := resp.Header
	out := http.Header{}
	for _, k := range proxyRespHeaders {
		if v := in.Values(k); len(v) > 0 {
			out[k] = v
		}
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		// 不把服务器的重定向交给浏览器（会把本机界面带去别的地址）
		return replaceBody(resp, apierr.New(apierr.CodeUnavailable, "服务器返回了重定向，已忽略"))
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		_ = resp.Body.Close()
		var body struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(b, &body)
		code := body.Error.Code
		if resp.StatusCode == http.StatusUnauthorized && (code == "" || code == "unauthorized") {
			m.markAuthExpired(id, tok)
			return replaceBody(resp, apierr.New(apierr.CodeAuthExpired, "服务器的登录已失效，请重新登录该服务器"))
		}
		if globalAuthCodes[code] {
			return replaceBody(resp, apierr.New(apierr.CodeAuthExpired, "服务器要求重新登录（"+code+"）"))
		}
		resp.Body = io.NopCloser(bytes.NewReader(b))
	}
	ct := web.SafeInlineType(in.Get("Content-Type"))
	out.Set("Content-Type", ct)
	out.Set("X-Content-Type-Options", "nosniff")
	web.SetPreviewHeaders(out, ct)
	resp.Header = out
	return nil
}

// replaceBody 用一个本机错误替换服务器的响应。
func replaceBody(resp *http.Response, e *apierr.Error) error {
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	b, _ := json.Marshal(apierr.Body{Error: e})
	h := http.Header{}
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	web.SetPreviewHeaders(h, "application/json")
	resp.Header = h
	resp.StatusCode = e.Status
	resp.Status = strconv.Itoa(e.Status) + " " + http.StatusText(e.Status)
	resp.ContentLength = int64(len(b))
	resp.Body = io.NopCloser(bytes.NewReader(b))
	return nil
}

func writeProxyErr(w http.ResponseWriter, e *apierr.Error) {
	h := w.Header()
	h.Del("Content-Security-Policy")
	h.Del("X-Frame-Options")
	web.SetPreviewHeaders(h, "application/json")
	apierr.Write(w, e)
}
