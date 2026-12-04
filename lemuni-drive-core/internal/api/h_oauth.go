package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
)

// 本文件是 MCP OAuth 2.1（spec §13.1）在接口层的部分：Web 授权页用的两个接口（需要已完成两步验证的浏览器会话），
// 以及给 internal/oauth 用的请求信息导出函数。授权服务器本身（元数据、动态注册、换令牌、撤销）在 internal/oauth，
// 经 Options.OAuth 挂在对外服务的 /oauth/* 与 /.well-known/* 上。
//
// Options.OAuth 同时实现 OAuthConsent 时才开放授权页接口（守护进程钩子返回的就是 *oauth.Service）。

// OAuthRequest 是授权请求参数（/oauth/authorize 的查询参数，由授权页原样转交）。
type OAuthRequest struct {
	ResponseType  string `json:"response_type"`
	ClientID      string `json:"client_id"`
	RedirectURI   string `json:"redirect_uri"`
	State         string `json:"state"`
	Scope         string `json:"scope"`
	Challenge     string `json:"code_challenge"`
	ChallengeMeth string `json:"code_challenge_method"`
	Resource      string `json:"resource"`
}

// OAuthCheck 是授权请求的校验结果。
type OAuthCheck struct {
	ClientID   string
	ClientName string
	// RedirectOK 表示客户端存在且回调地址与注册的一致：只有这时才能把错误带回回调地址。
	RedirectOK bool
	// Error / Description 为空表示请求合法（RFC 6749 §4.1.2.1 的错误码）。
	Error       string
	Description string
}

// OAuthConsent 由 internal/oauth 实现。
type OAuthConsent interface {
	// CheckAuthorize 校验授权请求（客户端、回调地址、PKCE、resource）。base 为本服务对外地址（不带结尾斜杠）。
	CheckAuthorize(ctx context.Context, base string, q OAuthRequest) OAuthCheck
	// IssueCode 为已经建好的授权（mcp_tokens 里 kind=oauth 的一行）签发授权码，返回带 code、state、iss 的回调地址。
	IssueCode(ctx context.Context, base string, userID int64, q OAuthRequest, grantID int64) (string, error)
}

type baseKey struct{}

// RequestBaseURL 返回请求所在的对外地址（配置了 public_url 时用它，否则按经核对的 Host 与是否 HTTPS 推断），不带结尾斜杠。
// 只对经过本包路由的请求有意义（internal/oauth 的处理器挂在本包路由下，路由会先放好这个值）。
func RequestBaseURL(r *http.Request) string {
	if b, ok := r.Context().Value(baseKey{}).(string); ok && b != "" {
		return b
	}
	id := ident(r)
	scheme := "http"
	if id.https {
		scheme = "https"
	}
	h := id.host
	if h == "" {
		h = "localhost"
	}
	return scheme + "://" + h
}

// RequestIP 返回请求的客户端真实 IP（受信任反向代理之后的地址）。
func RequestIP(r *http.Request) string { return ident(r).ip }

func (s *Server) baseURL(r *http.Request) string {
	if pu := s.exp().PublicURL; pu != nil && !ident(r).local {
		return strings.TrimRight(pu.Scheme+"://"+pu.Host+pu.Path, "/")
	}
	return RequestBaseURL(r)
}

// withBase 把对外地址放进请求上下文，再交给 internal/oauth。
func (s *Server) withBase(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), baseKey{}, s.baseURL(r))))
	})
}

func (s *Server) consent() OAuthConsent {
	c, _ := s.opt.OAuth.(OAuthConsent)
	return c
}

// oauthGuard 授权页接口只给对外服务上的浏览器会话（设备令牌与本机控制通道不行）。
func (s *Server) oauthGuard(r *http.Request) (OAuthConsent, error) {
	id := ident(r)
	c := s.consent()
	if c == nil || id.local {
		return nil, apierr.New(apierr.CodeNotSupported, "OAuth 授权只在对外服务上提供")
	}
	if id.sess == nil || id.user == nil {
		return nil, apierr.Forbidden("请在浏览器里登录后授权")
	}
	return c, nil
}

// hOAuthInfo 授权页加载时调用：校验请求并返回客户端信息。
func (s *Server) hOAuthInfo(w http.ResponseWriter, r *http.Request) {
	c, err := s.oauthGuard(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var q OAuthRequest
	if err := decode(r, &q); err != nil {
		s.fail(w, r, err)
		return
	}
	id := ident(r)
	chk := c.CheckAuthorize(r.Context(), s.baseURL(r), q)
	out := map[string]any{"ok": chk.Error == "", "error": chk.Error, "error_description": chk.Description,
		"client_id": chk.ClientID, "client_name": chk.ClientName, "username": id.user.Username, "can_host": canUseHost(id),
		"default_expires_days": int(tokens.DefaultTTL / (24 * time.Hour))}
	if chk.RedirectOK {
		if u, err := url.Parse(q.RedirectURI); err == nil {
			out["redirect_host"] = u.Scheme + "://" + u.Host
		}
		if chk.Error != "" {
			out["redirect"] = withQuery(q.RedirectURI, map[string]string{"error": chk.Error, "error_description": chk.Description, "state": q.State})
		}
	}
	ok(w, out)
}

// hOAuthConsent 用户在授权页点「授权」或「拒绝」。授权需要 10 分钟内验证过身份（与新建 MCP 令牌相同，spec §12.1）。
func (s *Server) hOAuthConsent(w http.ResponseWriter, r *http.Request) {
	c, err := s.oauthGuard(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		OAuthRequest
		Approve     bool              `json:"approve"`
		// Grant 是用户勾选的授权范围（与 MCP 令牌相同）；请求里的 scope 是 OAuth 的 scope 参数（只能是 mcp）。
		Grant       engine.TokenScope `json:"grant"`
		ExpiresAt   *time.Time        `json:"expires_at,omitempty"`
		NeverExpire bool              `json:"never_expire,omitempty"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	ctx := r.Context()
	id := ident(r)
	base := s.baseURL(r)
	chk := c.CheckAuthorize(ctx, base, in.OAuthRequest)
	if !chk.RedirectOK {
		s.fail(w, r, apierr.BadRequest("%s", chk.Description))
		return
	}
	if chk.Error != "" {
		ok(w, map[string]any{"redirect": withQuery(in.RedirectURI, map[string]string{"error": chk.Error, "error_description": chk.Description, "state": in.State})})
		return
	}
	if !in.Approve {
		s.record(ctx, r, audit.Entry{Action: "oauth.deny", OK: true, Detail: map[string]any{"client_id": chk.ClientID, "client": chk.ClientName}})
		ok(w, map[string]any{"redirect": withQuery(in.RedirectURI, map[string]string{"error": "access_denied", "state": in.State})})
		return
	}
	if err := s.requireReauth(r); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(in.Grant.HostPaths) > 0 && !canUseHost(id) {
		s.fail(w, r, apierr.Forbidden("只有管理员能授予本机路径"))
		return
	}
	if len(in.Grant.Storages) == 0 && len(in.Grant.HostPaths) == 0 {
		s.fail(w, r, apierr.BadRequest("请至少授予一个存储路径"))
		return
	}
	if in.Grant.HostPaths == nil {
		in.Grant.HostPaths = []engine.PathGrant{}
	}
	g, err := s.tok.CreateOAuthGrant(ctx, id.user.ID, chk.ClientID, tokens.CreateInput{Name: chk.ClientName, Scope: in.Grant,
		ExpiresAt: in.ExpiresAt, NeverExpire: in.NeverExpire})
	if err != nil {
		s.record(ctx, r, audit.Entry{Action: audit.ActTokenCreate, OK: false, Error: apierr.From(err).Message})
		s.fail(w, r, err)
		return
	}
	redirect, err := c.IssueCode(ctx, base, id.user.ID, in.OAuthRequest, g.ID)
	if err != nil {
		_ = s.tok.Revoke(context.WithoutCancel(ctx), -1, g.ID)
		s.fail(w, r, err)
		return
	}
	s.record(ctx, r, audit.Entry{Action: audit.ActTokenCreate, OK: true, Detail: map[string]any{"token_id": g.ID, "kind": tokens.KindOAuth,
		"client_id": chk.ClientID, "name": g.Name, "manage": g.Scope.Manage, "purge": g.Scope.Purge, "host_paths": len(g.Scope.HostPaths)}})
	ok(w, map[string]any{"redirect": redirect})
}

// withQuery 在 raw 地址上追加查询参数（值为空的跳过）。
func withQuery(raw string, kv map[string]string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	for k, v := range kv {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// mcpAuthenticate 是 /mcp 回 401 时的 WWW-Authenticate：开启 OAuth 时带上受保护资源元数据地址（RFC 9728），
// 让只支持 OAuth 的 MCP 客户端能自动发现授权服务器。
func (s *Server) mcpAuthenticate(r *http.Request, local bool) string {
	v := `Bearer realm="lemuni-drive"`
	if s.opt.OAuth != nil && !local {
		v += `, resource_metadata="` + s.baseURL(r) + `/.well-known/oauth-protected-resource"`
	}
	return v
}
