package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
)

// MaxMCPBody 是 /mcp 请求体上限：write_file 允许 10 MiB 二进制（base64 后约 13.4 MiB）再加 JSON 包装。
const MaxMCPBody = 16 << 20

// SettingAIDefaultScope 是「本机默认 AI 权限」的设置键（值为 engine.TokenScope，spec §13.1）。
const SettingAIDefaultScope = "ai.default_scope"

// MCPIdentity 是 /mcp 请求经核对后的身份，由 internal/mcpserver 用 MCPFrom 取出。
type MCPIdentity struct {
	// Principal 的 Source 一定是 mcp，Token 一定非 nil（令牌授权范围或本机默认 AI 权限）。
	Principal *engine.Principal
	// Token 是所用的 MCP 令牌；本机 stdio 桥使用本机默认 AI 权限时为 nil。
	Token *tokens.Token
	// Local 表示经本机控制通道（stdio 桥）。
	Local bool
}

type mcpKey struct{}

// MCPFrom 取 /mcp 请求的身份。每个 HTTP 请求都会重新核对令牌（spec §13.1）。
func MCPFrom(ctx context.Context) *MCPIdentity {
	m, _ := ctx.Value(mcpKey{}).(*MCPIdentity)
	return m
}

// MCPPrincipal 取 /mcp 请求的身份（没有时返回 nil）。
func MCPPrincipal(ctx context.Context) *engine.Principal {
	if m := MCPFrom(ctx); m != nil {
		return m.Principal
	}
	return nil
}

// WithMCPIdentity 把身份放进 ctx（给进程内调用与测试用）。
func WithMCPIdentity(ctx context.Context, m *MCPIdentity) context.Context {
	return context.WithValue(ctx, mcpKey{}, m)
}

// LocalAIScope 返回「本机默认 AI 权限」：设置里保存的值，没有时为出厂默认（spec §13.1）。
func (s *Server) LocalAIScope(ctx context.Context) engine.TokenScope {
	var sc engine.TokenScope
	if err := s.st.GetSetting(ctx, SettingAIDefaultScope, &sc); err == nil {
		if tokens.NormalizeScope(&sc) == nil {
			return sc
		}
	}
	return tokens.DefaultLocalAIScope(s.opt.Home)
}

// mcpHandler 核对 /mcp 的身份后交给 Options.MCP：
//   - 本机控制通道：带 Authorization: Bearer lmd_… 时以该令牌行事，否则为本机所有者 + 本机默认 AI 权限；
//   - Web 端：必须带 MCP 令牌（lmd_）或 OAuth 访问令牌；设备令牌与浏览器会话一律拒绝。
func (s *Server) mcpHandler(local bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hp := s.mcp.Load()
		if hp == nil {
			s.fail(w, r, apierr.New(apierr.CodeNotSupported, "MCP 服务未启用"))
			return
		}
		id := ident(r)
		ctx := r.Context()
		if !local {
			if s.NeedsSetup(ctx) {
				s.fail(w, r, apierr.New(apierr.CodeSetupRequired, ""))
				return
			}
			// 浏览器发起的跨站请求一律拒绝（防 DNS 重绑定之外的网页调用本机 MCP）
			if r.Header.Get("Origin") != "" && !s.originAllowed(r, id) {
				s.fail(w, r, apierr.New(apierr.CodeForbidden, "请求来源不允许访问 MCP"))
				return
			}
		}
		m, err := s.mcpIdentity(r, local)
		if err != nil {
			if e := apierr.From(err); e.Code == apierr.CodeUnauthorized {
				w.Header().Set("WWW-Authenticate", s.mcpAuthenticate(r, local))
			}
			s.fail(w, r, err)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, MaxMCPBody)
		(*hp).ServeHTTP(w, r.WithContext(WithMCPIdentity(ctx, m)))
	})
}

func (s *Server) mcpIdentity(r *http.Request, local bool) (*MCPIdentity, error) {
	ctx := r.Context()
	id := ident(r)
	raw := ""
	if h := r.Header.Get("Authorization"); h != "" {
		t, ok := bearer(h)
		if !ok {
			return nil, apierr.New(apierr.CodeUnauthorized, "Authorization 头格式不正确")
		}
		raw = t
	}
	if raw == "" {
		if !local {
			return nil, apierr.New(apierr.CodeUnauthorized, "需要 MCP 令牌（Authorization: Bearer lmd_…）或 OAuth 访问令牌")
		}
		if err := s.tok.Allow(0); err != nil {
			return nil, err
		}
		sc := s.LocalAIScope(ctx)
		p := localPrincipal()
		p.Source, p.Token = engine.SourceMCP, &sc
		return &MCPIdentity{Principal: p, Local: true}, nil
	}
	var t *tokens.Token
	var err error
	switch {
	case strings.HasPrefix(raw, tokens.Prefix):
		t, err = s.tok.Lookup(ctx, raw, id.ip)
	case s.opt.OAuthBearer != nil && !local:
		t, err = s.opt.OAuthBearer(ctx, raw, id.ip)
	default:
		return nil, apierr.New(apierr.CodeUnauthorized, "MCP 只接受 MCP 令牌")
	}
	if err != nil {
		return nil, err
	}
	p, err := s.tokenPrincipal(ctx, t, id.ip)
	if err != nil {
		return nil, err
	}
	return &MCPIdentity{Principal: p, Token: t, Local: local}, nil
}

// tokenPrincipal 用令牌构造 MCP 身份：本机所有者的令牌（user_id 为 0）以本机所有者行事，其余按账号。
func (s *Server) tokenPrincipal(ctx context.Context, t *tokens.Token, ip string) (*engine.Principal, error) {
	if t.UserID == 0 {
		p := t.Principal("local", true, true, ip)
		return p, nil
	}
	u, err := s.st.UserByID(ctx, t.UserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, tokens.ErrInvalidToken
		}
		return nil, err
	}
	if u.Disabled {
		return nil, tokens.ErrInvalidToken
	}
	p := t.Principal(u.Username, u.IsAdmin, false, ip)
	if !u.IsAdmin && p.Token != nil && len(p.Token.HostPaths) > 0 {
		// 本机文件桥只给本机所有者与管理员：普通账号（或已被取消管理员）的令牌即使带了本机路径也不生效
		sc := *p.Token
		sc.HostPaths = []engine.PathGrant{}
		p.Token = &sc
	}
	return p, nil
}
