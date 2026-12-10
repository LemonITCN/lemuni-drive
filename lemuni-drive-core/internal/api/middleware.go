package api

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/web"
)

// CookieName 是浏览器会话 Cookie（spec §12.1）。
const CookieName = "lemuni_session"

// CSRFHeader 是 CSRF 令牌请求头（spec §12.2）。
const CSRFHeader = "X-Lemuni-CSRF"

// identity 是一个请求的身份与连接信息。
type identity struct {
	local    bool
	ip       string // 客户端真实 IP（受信任反向代理之后的地址）
	peer     netip.Addr
	https    bool
	viaProxy bool
	host     string // 生效的 Host（受信任反向代理传来的 X-Forwarded-Host 优先）

	user    *store.User
	sess    *store.Session
	sessTok string
	dev     *store.DeviceToken
	p       *engine.Principal // 完成登录（或本机所有者）时非 nil
}

type ctxKey struct{}

func ident(r *http.Request) *identity {
	if id, ok := r.Context().Value(ctxKey{}).(*identity); ok {
		return id
	}
	return &identity{}
}

func withIdent(r *http.Request, id *identity) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), ctxKey{}, id))
}

// principal 返回当前请求的身份（needAuth 之后一定非 nil）。
func principal(r *http.Request) *engine.Principal { return ident(r).p }

// localPrincipal 是本机控制通道的身份：本机所有者（spec §10.3：本机控制通道免登录即以管理员身份行事）。
func localPrincipal() *engine.Principal {
	return &engine.Principal{UserID: 0, Username: "local", IsAdmin: true, LocalOwner: true, Source: engine.SourceLocal, IP: "local"}
}

func userPrincipal(u *store.User, src engine.Source, ip string) *engine.Principal {
	return &engine.Principal{UserID: u.ID, Username: u.Username, IsAdmin: u.IsAdmin, Source: src, IP: ip}
}

// ---------- 通用中间件 ----------

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.Error("处理请求时发生异常", "method", r.Method, "path", r.URL.Path, "panic", v)
				apierr.Write(w, apierr.New(apierr.CodeInternal, ""))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	n      int64
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.n += int64(n)
	return n, err
}

// Flush 让事件流（SSE）能逐条推送。
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap 让 http.NewResponseController 能找到底层连接（设置写超时等）。
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		p := r.URL.Path
		if !strings.HasPrefix(p, "/api/") && !strings.HasPrefix(p, "/mcp") && !strings.HasPrefix(p, "/oauth") {
			return
		}
		st := sw.status
		if st == 0 {
			st = http.StatusOK
		}
		lvl := slog.LevelDebug
		if st >= 500 {
			lvl = slog.LevelError
		}
		// 只记方法、路径（不含查询参数，避免路径里的文件名之外的东西进日志）、状态、耗时与来源 IP
		s.log.Log(r.Context(), lvl, "http", "method", r.Method, "path", p, "status", st,
			"ms", time.Since(start).Milliseconds(), "ip", ident(r).ip)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		web.SetSecurityHeaders(w.Header(), ident(r).https)
		next.ServeHTTP(w, r)
	})
}

// localIdentity 给本机控制通道上的每个请求设置本机所有者身份。
func (s *Server) localIdentity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := &identity{local: true, ip: "local", host: r.Host, p: localPrincipal()}
		next.ServeHTTP(w, withIdent(r, id))
	})
}

// clientInfo 解析客户端真实 IP、是否经 HTTPS、生效的 Host。只信任 trusted_proxies 传来的转发头（spec §10.2）。
func (s *Server) clientInfo(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exp := s.exp()
		id := &identity{https: r.TLS != nil, host: r.Host}
		if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
			id.peer = ap.Addr().Unmap()
		} else if a, err := netip.ParseAddr(hostOnly(r.RemoteAddr)); err == nil {
			id.peer = a.Unmap()
		}
		ip := id.peer
		if id.peer.IsValid() && exp.trusted(id.peer) {
			id.viaProxy = true
			ip = realIPFromXFF(r.Header.Values("X-Forwarded-For"), exp, id.peer)
			proto := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("X-Forwarded-Proto"), ",", 2)[0]))
			id.https = proto == "https"
			if xfh := strings.TrimSpace(strings.SplitN(r.Header.Get("X-Forwarded-Host"), ",", 2)[0]); xfh != "" {
				id.host = xfh
			}
		}
		if ip.IsValid() {
			id.ip = ip.String()
		}
		next.ServeHTTP(w, withIdent(r, id))
	})
}

// realIPFromXFF 从右往左取第一个不是受信任代理的地址；全部受信任时取最左边的。
func realIPFromXFF(vals []string, exp *Exposure, peer netip.Addr) netip.Addr {
	var hops []netip.Addr
	for _, v := range vals {
		for _, part := range strings.Split(v, ",") {
			a, err := netip.ParseAddr(hostOnly(strings.TrimSpace(part)))
			if err != nil {
				// 无法解析的条目之前的内容都不可信，到此为止
				hops = nil
				continue
			}
			hops = append(hops, a.Unmap())
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		if !exp.trusted(hops[i]) {
			return hops[i]
		}
	}
	if len(hops) > 0 {
		return hops[0]
	}
	return peer
}

// publicGuard 实施明文访问规则与 Host 校验（spec §10.2、§12.2）。不符合时直接断开连接，不回任何内容。
func (s *Server) publicGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exp := s.exp()
		id := ident(r)
		if !id.https {
			switch {
			case id.viaProxy:
				// 经反向代理但不是 HTTPS：允许浏览，登录与初始化会被拒绝（见 plainLoginAllowed）。
			case isLoopback(id.peer):
			case !exp.AllowPlainHTTP:
				panic(http.ErrAbortHandler)
			}
			if exp.AllowPlainHTTP && exp.PrivateOnly {
				real, err := netip.ParseAddr(id.ip)
				if err != nil || !isPrivate(real) {
					panic(http.ErrAbortHandler)
				}
			}
		}
		if !s.hostAllowed(id, exp) {
			s.fail(w, r, apierr.New(apierr.CodeForbidden, "请求的主机名不被接受：经反向代理访问时请配置对外地址（public_url）与受信任的反向代理（trusted_proxies）"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hostAllowed 防 DNS 重绑定：配置了 public_url 时 Host 必须与它一致（或回环）；
// 没有配置且是本机回环直连时，Host 只能是回环地址或 localhost。
func (s *Server) hostAllowed(id *identity, exp *Exposure) bool {
	h := strings.ToLower(hostOnly(id.host))
	if h == "" {
		return false
	}
	loopName := h == "localhost" || strings.HasSuffix(h, ".localhost")
	if a, err := netip.ParseAddr(h); err == nil && a.Unmap().IsLoopback() {
		loopName = true
	}
	if exp.PublicURL != nil {
		return loopName || strings.EqualFold(h, exp.PublicURL.Hostname())
	}
	if isLoopback(id.peer) && !id.viaProxy {
		if loopName {
			return true
		}
		_, err := netip.ParseAddr(h)
		return err == nil
	}
	return true
}

func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := ident(r)
		if ok, wait := s.ipLimit.Allow("ip:" + auth.IPKey(id.ip)); !ok {
			s.fail(w, r, apierr.New(apierr.CodeRateLimited, "").WithRetry(wait))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---------- 身份 ----------

func unsafeMethod(m string) bool {
	return m != http.MethodGet && m != http.MethodHead && m != http.MethodOptions
}

// bearer 取 Authorization: Bearer 里的令牌。
func bearer(h string) (string, bool) {
	const p = "bearer "
	if len(h) <= len(p) || !strings.EqualFold(h[:len(p)], p) {
		return "", false
	}
	t := strings.TrimSpace(h[len(p):])
	return t, t != "" && len(t) <= 512
}

// originAllowed 校验浏览器请求的来源（spec §12.2）：Origin（或没有 Origin 时的 Referer）必须是本站。
// 两者都没有时（非浏览器客户端）放行，CSRF 头仍然是必需的。
func (s *Server) originAllowed(r *http.Request, id *identity) bool {
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	src := r.Header.Get("Origin")
	if src == "" {
		src = r.Header.Get("Referer")
	}
	if src == "" {
		return true
	}
	if src == "null" {
		return false
	}
	u, err := url.Parse(src)
	if err != nil || u.Host == "" {
		return false
	}
	scheme := "http"
	if id.https {
		scheme = "https"
	}
	if strings.EqualFold(u.Scheme, scheme) && strings.EqualFold(u.Host, id.host) {
		return true
	}
	if pu := s.exp().PublicURL; pu != nil && strings.EqualFold(u.Scheme, pu.Scheme) && strings.EqualFold(u.Host, pu.Host) {
		return true
	}
	return false
}

// publicIdentity 解析 Web 端上 /api/v1 请求的身份：设备令牌或 Cookie 会话；会话的非 GET 请求必须带 CSRF 头。
func (s *Server) publicIdentity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := ident(r)
		ctx := r.Context()
		if h := r.Header.Get("Authorization"); h != "" {
			tok, okb := bearer(h)
			switch {
			case !okb:
				s.fail(w, r, apierr.New(apierr.CodeUnauthorized, "Authorization 头格式不正确"))
				return
			case strings.HasPrefix(tok, auth.DeviceTokenPrefix):
				d, u, err := s.au.LookupDeviceToken(ctx, tok, id.ip)
				if err != nil {
					s.fail(w, r, apierr.New(apierr.CodeUnauthorized, "设备令牌无效或已失效，请重新登录"))
					return
				}
				id.dev, id.user = d, u
				id.p = userPrincipal(u, engine.SourceClient, id.ip)
			case strings.HasPrefix(tok, tokens.Prefix):
				s.fail(w, r, apierr.New(apierr.CodeUnauthorized, "MCP 令牌只能用于 /mcp，不能调用管理接口"))
				return
			default:
				s.fail(w, r, apierr.New(apierr.CodeUnauthorized, "令牌无效"))
				return
			}
		} else if c, err := r.Cookie(CookieName); err == nil && c.Value != "" {
			sess, u, err := s.au.LookupSession(ctx, c.Value)
			if err != nil {
				clearCookie(w, id.https)
			} else {
				id.sess, id.user, id.sessTok = sess, u, c.Value
				if sess.Stage == auth.StageDone {
					id.p = userPrincipal(u, engine.SourceWeb, id.ip)
				}
			}
		}
		if unsafeMethod(r.Method) && id.dev == nil {
			if !s.originAllowed(r, id) {
				s.fail(w, r, apierr.New(apierr.CodeCSRF, "请求来源不是本站"))
				return
			}
			// 登录与初始化会替换会话，不要求旧会话的 CSRF；其余带会话的写请求一律校验
			if id.sess != nil && !csrfExempt(r.URL.Path) && !auth.CheckCSRF(id.sess, r.Header.Get(CSRFHeader)) {
				s.fail(w, r, apierr.New(apierr.CodeCSRF, ""))
				return
			}
		}
		if id.p == nil {
			if ok, wait := s.anonLimit.Allow("anon:" + auth.IPKey(id.ip)); !ok {
				s.fail(w, r, apierr.New(apierr.CodeRateLimited, "").WithRetry(wait))
				return
			}
		}
		if id.sess != nil {
			// 每个响应都带上当前 CSRF 令牌，前端据此更新
			w.Header().Set(CSRFHeader, id.sess.CSRF)
		}
		next.ServeHTTP(w, r)
	})
}

func csrfExempt(p string) bool {
	return strings.HasSuffix(p, "/api/v1/auth/login") || strings.HasSuffix(p, "/api/v1/setup") || strings.HasSuffix(p, "/api/v1/auth/device")
}

// setupGate：Web 端尚未初始化时只开放 /info 与 /setup（spec §10.3）。
func (s *Server) setupGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasSuffix(p, "/api/v1/info") || strings.HasSuffix(p, "/api/v1/setup") {
			next.ServeHTTP(w, r)
			return
		}
		if s.NeedsSetup(r.Context()) {
			s.fail(w, r, apierr.New(apierr.CodeSetupRequired, ""))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// needAuth 要求已完成登录（含两步验证）的身份。
func (s *Server) needAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := ident(r)
		if id.p != nil {
			if !id.local && id.user != nil && id.user.MustChangePassword && !passwordChangeExempt(r) {
				s.fail(w, r, apierr.New(apierr.CodePasswordChange, ""))
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		switch {
		case id.sess != nil && id.sess.Stage == auth.StageMFA:
			s.fail(w, r, apierr.New(apierr.CodeTOTPRequired, ""))
		case id.sess != nil && id.sess.Stage == auth.StageTOTPSetup:
			s.fail(w, r, apierr.New(apierr.CodeTOTPSetupRequired, ""))
		default:
			s.fail(w, r, apierr.New(apierr.CodeUnauthorized, ""))
		}
	})
}

// needAdmin 要求管理员或本机所有者。
func (s *Server) needAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := principal(r)
		if p == nil || !(p.IsAdmin || p.LocalOwner) {
			s.fail(w, r, apierr.Forbidden("需要管理员权限"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// needLocal 要求经本机控制通道（本机所有者）。
func (s *Server) needLocal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ident(r).local {
			s.fail(w, r, apierr.Forbidden("只能在本机操作（本机控制通道）"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireReauth 敏感操作要求 10 分钟内重新验证过身份（spec §12.1）。本机所有者免验证。
func (s *Server) requireReauth(r *http.Request) error {
	id := ident(r)
	if id.local {
		return nil
	}
	if id.sess != nil && id.sess.Stage == auth.StageDone && s.au.Reauthed(id.sess.ReauthAt) {
		return nil
	}
	if id.dev != nil && s.au.Reauthed(id.dev.ReauthAt) {
		return nil
	}
	return apierr.New(apierr.CodeReauthRequired, "")
}

// setSessionCookie 写会话 Cookie：HttpOnly、SameSite=Strict、经 HTTPS 时 Secure（spec §12.1）。
func setSessionCookie(w http.ResponseWriter, tok string, https bool) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: tok, Path: "/", HttpOnly: true, Secure: https,
		SameSite: http.SameSiteStrictMode, MaxAge: int(auth.SessionMax / time.Second)})
}

func clearCookie(w http.ResponseWriter, https bool) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", HttpOnly: true, Secure: https,
		SameSite: http.SameSiteStrictMode, MaxAge: -1})
}

// plainLoginAllowed：经反向代理到达但不是 HTTPS 时拒绝登录（回环直连与显式允许明文时除外，spec §10.2）。
func (s *Server) plainLoginAllowed(id *identity) bool {
	if id.local || id.https {
		return true
	}
	if isLoopback(id.peer) && !id.viaProxy {
		return true
	}
	return s.exp().AllowPlainHTTP
}

// passwordChangeExempt 是「必须先改密码」的账号仍可访问的接口：查看自己、改密码、登录相关与基本信息。
// 其余接口（文件、存储、令牌、设备令牌换取的一切操作）在改密码前一律拒绝，服务端强制，不靠界面提示。
func passwordChangeExempt(r *http.Request) bool {
	p := r.URL.Path
	return p == "/api/v1/me" || p == "/api/v1/info" || strings.HasPrefix(p, "/api/v1/auth/")
}
