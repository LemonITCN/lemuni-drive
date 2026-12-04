// Package oauth 是 /mcp 的 OAuth 2.1 授权服务器（spec §13.1），从 Lemi 的 lemi-service/internal/oauth 改造而来：
// 动态注册（RFC 7591）、授权码 + PKCE（只支持 S256）、刷新令牌轮换与重用检测、撤销（RFC 7009）、
// 受保护资源元数据（RFC 9728）与授权服务器元数据（RFC 8414）。
//
// 与 Lemi 的不同：
//   - 一次授权就是 mcp_tokens 里 kind=oauth 的一行，授权范围与 MCP 令牌完全相同（engine.TokenScope），
//     有效权限按同一套规则计算（min(账号授权, 授权范围)，「对 AI 隐藏」的存储不可见）；令牌列表里能看到并吊销。
//   - 授权页是 Web 界面的 /connect/authorize，需要已完成两步验证的浏览器会话，并在 10 分钟内验证过身份；
//     授权页调用的接口在 internal/api（h_oauth.go），本包只提供校验与签发授权码（实现 api.OAuthConsent）。
//
// 只支持公开客户端（没有客户端密钥）。授权码 10 分钟、一次性；访问令牌 1 小时；刷新令牌 60 天（不超过授权有效期），
// 每用一次换新，旧的再被拿来用视为泄露，整条链作废。数据库里只存令牌与授权码的 SHA-256。
package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
)

// 有效期与令牌前缀。前缀与 MCP 令牌的 lmd_ 不重叠（接口层按前缀分流）。
const (
	CodeTTL    = 10 * time.Minute
	AccessTTL  = time.Hour
	RefreshTTL = 60 * 24 * time.Hour

	AccessPrefix  = "lmdo_"
	RefreshPrefix = "lmdr_"
	ClientPrefix  = "lmdc_"

	// ScopeMCP 是唯一的 OAuth scope；实际授权范围由用户在授权页勾选。
	ScopeMCP = "mcp"

	// ConsentPath 是 Web 界面的授权页。/oauth/authorize 带着原样的查询参数跳过去。
	ConsentPath = "/connect/authorize"

	// MaxClients 是动态注册客户端的总数上限（防止公网上被刷爆数据库；没被用过的客户端 7 天后清理）。
	MaxClients = 5000
)

// Options 是服务的依赖。
type Options struct {
	Store  *store.Store
	Tokens *tokens.Service
	Log    *slog.Logger
}

// Service 是 OAuth 授权服务器。它实现 http.Handler（/oauth/*、/.well-known/*）与 api.OAuthConsent。
type Service struct {
	st  *store.Store
	tok *tokens.Service
	log *slog.Logger
	now func() time.Time
	mux *http.ServeMux

	regLimit *auth.RateLimiter // 每 IP 每小时注册 20 次
	tokLimit *auth.RateLimiter // 每 IP 每分钟换令牌 60 次
}

var _ api.OAuthConsent = (*Service)(nil)

// New 创建服务。
func New(opt Options) *Service {
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	s := &Service{st: opt.Store, tok: opt.Tokens, log: opt.Log, now: opt.Store.Now,
		regLimit: auth.NewRateLimiter(20, time.Hour), tokLimit: auth.NewRateLimiter(60, time.Minute)}
	s.mux = s.routes()
	return s
}

// SetClock 替换时钟（测试用）。
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// ErrInvalidToken 访问令牌无效、过期或已吊销。
var ErrInvalidToken = tokens.ErrInvalidToken

// Bearer 校验 /mcp 上的 OAuth 访问令牌，返回所属授权（与 MCP 令牌同样做吊销、过期、账号状态检查与每分钟 300 次限速）。
// 每次请求都重新校验（spec §13.1）。
func (s *Service) Bearer(ctx context.Context, raw, ip string) (*tokens.Token, error) {
	if !strings.HasPrefix(raw, AccessPrefix) || len(raw) < len(AccessPrefix)+32 || len(raw) > 128 {
		return nil, ErrInvalidToken
	}
	t, err := s.st.OAuthTokenByID(ctx, auth.HashToken(raw))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}
	if t.Kind != "access" || !t.Revoked.IsZero() || !t.Expires.After(s.now()) {
		return nil, ErrInvalidToken
	}
	g, err := s.tok.Grant(ctx, t.GrantID, ip)
	if err != nil {
		return nil, err
	}
	if g.Kind != tokens.KindOAuth || g.UserID != t.UserID || g.ClientID != t.ClientID {
		return nil, ErrInvalidToken
	}
	return g, nil
}

// ---------- 授权请求校验与授权码（api.OAuthConsent） ----------

type codeData struct {
	RedirectURI string `json:"redirect_uri"`
	Challenge   string `json:"code_challenge"`
	GrantID     int64  `json:"grant_id"`
	Resource    string `json:"resource,omitempty"`
}

func (s *Service) client(ctx context.Context, id string) (*store.OAuthClient, error) {
	if !strings.HasPrefix(id, ClientPrefix) || len(id) > 100 {
		return nil, errors.New("client_id 不存在")
	}
	c, err := s.st.OAuthClientByID(ctx, id)
	if err != nil {
		return nil, errors.New("client_id 不存在")
	}
	return c, nil
}

func clientURIs(c *store.OAuthClient) []string {
	var out []string
	_ = json.Unmarshal([]byte(c.RedirectURIs), &out)
	return out
}

// CheckAuthorize 校验授权请求。
func (s *Service) CheckAuthorize(ctx context.Context, base string, q api.OAuthRequest) api.OAuthCheck {
	c, err := s.client(ctx, q.ClientID)
	if err != nil {
		return api.OAuthCheck{Error: "invalid_client", Description: err.Error()}
	}
	out := api.OAuthCheck{ClientID: c.ID, ClientName: c.Name}
	if q.RedirectURI == "" || !redirectMatches(clientURIs(c), q.RedirectURI) {
		out.Error, out.Description = "invalid_request", "回调地址与注册的不一致"
		return out
	}
	out.RedirectOK = true
	switch {
	case q.ResponseType != "code":
		out.Error, out.Description = "unsupported_response_type", "只支持 response_type=code"
	case q.ChallengeMeth != "S256" || len(q.Challenge) < 43 || len(q.Challenge) > 128:
		out.Error, out.Description = "invalid_request", "必须使用 PKCE（code_challenge_method=S256）"
	case len(q.State) > 1024:
		out.Error, out.Description = "invalid_request", "state 太长"
	case q.Scope != "" && !scopeOK(q.Scope):
		out.Error, out.Description = "invalid_scope", "只支持 scope=mcp"
	case q.Resource != "" && !resourceOK(base, q.Resource):
		out.Error, out.Description = "invalid_target", "resource 不是本服务"
	}
	return out
}

// scopeOK 允许空、mcp，以及部分客户端会带上的 offline_access。
func scopeOK(sc string) bool {
	for _, p := range strings.Fields(sc) {
		if p != ScopeMCP && p != "offline_access" {
			return false
		}
	}
	return true
}

// resourceOK 按 RFC 8707：resource 必须是本服务（基址或 /mcp），精确比较（不做前缀匹配，防 a.com.evil）。
func resourceOK(base, res string) bool {
	r := strings.TrimRight(res, "/")
	return strings.EqualFold(r, base) || strings.EqualFold(r, base+"/mcp")
}

// IssueCode 为授权签发一次性授权码。
func (s *Service) IssueCode(ctx context.Context, base string, userID int64, q api.OAuthRequest, grantID int64) (string, error) {
	raw := auth.RandomToken(32)
	d := codeData{RedirectURI: q.RedirectURI, Challenge: q.Challenge, GrantID: grantID, Resource: q.Resource}
	b, _ := json.Marshal(d)
	if err := s.st.CreateOAuthCode(ctx, &store.OAuthCode{ID: auth.HashToken(raw), ClientID: q.ClientID, UserID: userID, Data: string(b),
		Expires: s.now().Add(CodeTTL)}); err != nil {
		return "", err
	}
	return withQuery(q.RedirectURI, map[string]string{"code": raw, "state": q.State, "iss": base}), nil
}

// ---------- 回调地址 ----------

var errBadRedirect = errors.New("回调地址不合法")

// validRedirect 允许：https；本机回环地址的 http（任意端口）；自定义协议（桌面应用回调，如 cursor://）。
func validRedirect(raw string) error {
	if len(raw) > 2000 {
		return errBadRedirect
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Fragment != "" || u.User != nil {
		return errBadRedirect
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		if u.Host == "" {
			return errBadRedirect
		}
	case "http":
		if !isLoopback(u.Hostname()) {
			return errors.New("http 回调只允许本机地址（localhost / 127.0.0.1 / [::1]）")
		}
	case "javascript", "data", "file", "vbscript", "about", "blob", "ws", "wss", "ftp":
		return errBadRedirect
	}
	return nil
}

func isLoopback(h string) bool { return h == "localhost" || h == "127.0.0.1" || h == "::1" }

// redirectMatches 按 RFC 8252：回环地址忽略端口，其余必须完全一致。
func redirectMatches(registered []string, got string) bool {
	gu, err := url.Parse(got)
	if err != nil {
		return false
	}
	for _, r := range registered {
		if r == got {
			return true
		}
		ru, err := url.Parse(r)
		if err != nil {
			continue
		}
		if strings.EqualFold(ru.Scheme, "http") && strings.EqualFold(gu.Scheme, "http") && isLoopback(ru.Hostname()) &&
			ru.Hostname() == gu.Hostname() && ru.Path == gu.Path && ru.RawQuery == gu.RawQuery && gu.User == nil {
			return true
		}
	}
	return false
}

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
