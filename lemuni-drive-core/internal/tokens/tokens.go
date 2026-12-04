// Package tokens 管理 MCP 令牌（spec §13.3）：签发（lmd_ 前缀 + 32 字节随机，只显示一次，库里只存 SHA-256）、
// 校验（吊销、过期、账号停用）、授权范围（engine.TokenScope）的校验与有效权限计算、每令牌每分钟 300 次的限速。
//
// OAuth 授权（kind=oauth）也是 mcp_tokens 里的一行，令牌本身在 oauth_tokens（由 internal/oauth 管理），
// 这里的 Grant 用来按授权 ID 取回授权范围并做同样的有效性检查。
package tokens

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

const (
	// Prefix 是 MCP 个人访问令牌的前缀。
	Prefix = "lmd_"
	// DefaultTTL 是令牌默认有效期。
	DefaultTTL = 90 * 24 * time.Hour
	// MaxTTL 是可设置的最长有效期（另可显式设为永不过期）。
	MaxTTL = 10 * 365 * 24 * time.Hour
	// RatePerMinute 是每个令牌每分钟的请求上限（spec §12.5）。
	RatePerMinute = 300

	KindPAT   = "pat"
	KindOAuth = "oauth"
)

// ErrInvalidToken 令牌无效、已过期或已吊销。
var ErrInvalidToken = apierr.New(apierr.CodeUnauthorized, "令牌无效、已过期或已吊销")

// Token 是一个已校验的令牌（或 OAuth 授权）与解析后的授权范围。
type Token struct {
	*store.MCPToken
	Scope engine.TokenScope `json:"scope"`
}

// Service 是 MCP 令牌服务。
type Service struct {
	st   *store.Store
	rate *auth.RateLimiter
	now  func() time.Time
}

// New 创建令牌服务。
func New(st *store.Store) *Service {
	return &Service{st: st, rate: auth.NewRateLimiter(RatePerMinute, time.Minute), now: st.Now}
}

// SetClock 替换时钟（测试用）。
func (s *Service) SetClock(now func() time.Time) { s.now = now; s.rate.SetClock(now) }

// CreateInput 是新建令牌的输入。
type CreateInput struct {
	Name  string            `json:"name"`
	Note  string            `json:"note,omitempty"`
	Scope engine.TokenScope `json:"scope"`
	// ExpiresAt 为 nil 时默认 90 天；NeverExpire 为真时永不过期。
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	NeverExpire bool       `json:"never_expire,omitempty"`
}

// Create 为账号（0 = 本机所有者）签发个人访问令牌，返回明文（只此一次）。调用方必须先确认 10 分钟内重新验证过身份。
func (s *Service) Create(ctx context.Context, userID int64, in CreateInput) (string, *Token, error) {
	return s.create(ctx, userID, KindPAT, "", in)
}

// CreateOAuthGrant 记录一次 OAuth 授权（没有令牌明文，令牌由 internal/oauth 签发并以 GrantID 关联）。
func (s *Service) CreateOAuthGrant(ctx context.Context, userID int64, clientID string, in CreateInput) (*Token, error) {
	_, t, err := s.create(ctx, userID, KindOAuth, clientID, in)
	return t, err
}

func (s *Service) create(ctx context.Context, userID int64, kind, clientID string, in CreateInput) (string, *Token, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return "", nil, apierr.New(apierr.CodeBadRequest, "令牌名称不能为空且不超过 64 个字符")
	}
	if utf8.RuneCountInString(in.Note) > 500 {
		return "", nil, apierr.New(apierr.CodeBadRequest, "备注不超过 500 个字符")
	}
	sc := in.Scope
	if err := NormalizeScope(&sc); err != nil {
		return "", nil, err
	}
	now := s.now()
	var exp time.Time
	switch {
	case in.NeverExpire:
	case in.ExpiresAt == nil:
		exp = now.Add(DefaultTTL)
	default:
		exp = *in.ExpiresAt
		if !exp.After(now) {
			return "", nil, apierr.New(apierr.CodeBadRequest, "过期时间必须晚于现在")
		}
		if exp.Sub(now) > MaxTTL {
			return "", nil, apierr.New(apierr.CodeBadRequest, "过期时间太远；不需要过期请选择「永不过期」")
		}
	}
	b, err := json.Marshal(sc)
	if err != nil {
		return "", nil, err
	}
	t := &store.MCPToken{UserID: userID, Kind: kind, ClientID: clientID, Name: name, Note: in.Note, Scope: string(b), Expires: exp, Created: now}
	plain := ""
	if kind == KindPAT {
		plain = Prefix + auth.RandomToken(32)
		t.TokenHash = auth.HashToken(plain)
		t.TokenHint = plain[:len(Prefix)+4] + "…"
	}
	if err := s.st.CreateMCPToken(ctx, t); err != nil {
		return "", nil, err
	}
	return plain, &Token{MCPToken: t, Scope: sc}, nil
}

func (s *Service) parse(t *store.MCPToken) (*Token, error) {
	var sc engine.TokenScope
	if err := json.Unmarshal([]byte(t.Scope), &sc); err != nil {
		return nil, err
	}
	if sc.Storages == nil {
		sc.Storages = []engine.PathGrant{}
	}
	if sc.HostPaths == nil {
		sc.HostPaths = []engine.PathGrant{}
	}
	return &Token{MCPToken: t, Scope: sc}, nil
}

// valid 检查吊销、过期与账号状态。
func (s *Service) valid(ctx context.Context, t *store.MCPToken) error {
	now := s.now()
	if !t.Revoked.IsZero() || (!t.Expires.IsZero() && !t.Expires.After(now)) {
		return ErrInvalidToken
	}
	if t.UserID != 0 {
		u, err := s.st.UserByID(ctx, t.UserID)
		if err != nil || u.Disabled {
			return ErrInvalidToken
		}
		// 改密码之后签发前的令牌一律失效（改密码时已吊销，这里再兜一层）
		if !u.PasswordChangedAt.IsZero() && t.Created.Before(u.PasswordChangedAt.Add(-time.Second)) {
			return ErrInvalidToken
		}
	}
	return nil
}

// Lookup 校验 Authorization: Bearer 里的个人访问令牌并计一次限速；成功后更新最后使用时间与地址。
// 每次工具调用都应重新调用（spec §13.1：每次调用都重新确认令牌有效与授权）。
func (s *Service) Lookup(ctx context.Context, raw, ip string) (*Token, error) {
	if !strings.HasPrefix(raw, Prefix) || len(raw) < len(Prefix)+32 || len(raw) > 128 {
		return nil, ErrInvalidToken
	}
	t, err := s.st.MCPTokenByHash(ctx, auth.HashToken(raw))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}
	if t.Kind != KindPAT {
		return nil, ErrInvalidToken
	}
	return s.check(ctx, t, ip)
}

// Grant 按 ID 取回令牌 / OAuth 授权并做同样的有效性检查与限速（OAuth 访问令牌校验通过后用它取授权范围）。
func (s *Service) Grant(ctx context.Context, id int64, ip string) (*Token, error) {
	t, err := s.st.MCPTokenByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrInvalidToken
		}
		return nil, err
	}
	return s.check(ctx, t, ip)
}

func (s *Service) check(ctx context.Context, t *store.MCPToken, ip string) (*Token, error) {
	if err := s.valid(ctx, t); err != nil {
		return nil, err
	}
	if err := s.Allow(t.ID); err != nil {
		return nil, err
	}
	now := s.now()
	if now.Sub(t.LastUsed) > time.Minute || t.LastUsedIP != ip {
		_ = s.st.TouchMCPToken(context.WithoutCancel(ctx), t.ID, now, ip)
		t.LastUsed, t.LastUsedIP = now, ip
	}
	return s.parse(t)
}

// Allow 对令牌计一次请求（每分钟 300 次）；tokenID 为 0 表示本机默认 AI 权限（stdio 桥）。
func (s *Service) Allow(tokenID int64) error {
	key := "t:local"
	if tokenID != 0 {
		key = "t:" + strconv.FormatInt(tokenID, 10)
	}
	if ok, wait := s.rate.Allow(key); !ok {
		return apierr.New(apierr.CodeRateLimited, "该令牌请求过于频繁，请稍后再试").WithRetry(wait)
	}
	return nil
}

// Get 读本人的某个令牌（userID 为 -1 时不检查归属）。
func (s *Service) Get(ctx context.Context, userID, id int64) (*Token, error) {
	t, err := s.st.MCPTokenByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if userID >= 0 && t.UserID != userID {
		return nil, store.ErrNotFound
	}
	return s.parse(t)
}

// List 列出账号（0 = 本机所有者）未吊销的令牌；all 为真时列出全部账号的（管理员）。
func (s *Service) List(ctx context.Context, userID int64, all bool) ([]*Token, error) {
	ts, err := s.st.ListMCPTokens(ctx, userID, all)
	if err != nil {
		return nil, err
	}
	out := make([]*Token, 0, len(ts))
	for _, t := range ts {
		pt, err := s.parse(t)
		if err != nil {
			continue
		}
		out = append(out, pt)
	}
	return out, nil
}

// UpdateScope 修改令牌的名称、备注与授权范围（需重新验证身份，由调用方确认）。scope 为 nil 表示不改。
func (s *Service) UpdateScope(ctx context.Context, userID, id int64, name, note *string, scope *engine.TokenScope) error {
	if _, err := s.Get(ctx, userID, id); err != nil {
		return err
	}
	if name != nil {
		n := strings.TrimSpace(*name)
		if n == "" || utf8.RuneCountInString(n) > 64 {
			return apierr.New(apierr.CodeBadRequest, "令牌名称不能为空且不超过 64 个字符")
		}
		name = &n
	}
	sj := ""
	if scope != nil {
		sc := *scope
		if err := NormalizeScope(&sc); err != nil {
			return err
		}
		b, _ := json.Marshal(sc)
		sj = string(b)
	}
	return s.st.UpdateMCPToken(ctx, id, name, note, sj)
}

// Revoke 吊销本人的令牌（userID 为 -1 时不检查归属，管理员用）。
func (s *Service) Revoke(ctx context.Context, userID, id int64) error {
	return s.st.RevokeMCPToken(ctx, userID, id)
}

// RevokeUser 吊销账号的全部令牌（停用账号、改密码时；auth 已在改密码时调用 store 完成，这里给其他入口用）。
func (s *Service) RevokeUser(ctx context.Context, userID int64) error {
	return s.st.RevokeUserMCPTokens(ctx, userID)
}

// Principal 用令牌构造 MCP 身份（Source = mcp）。账号信息由调用方填（本机所有者令牌 UserID 为 0、LocalOwner 为真）。
func (t *Token) Principal(username string, isAdmin, localOwner bool, ip string) *engine.Principal {
	sc := t.Scope
	return &engine.Principal{UserID: t.UserID, Username: username, IsAdmin: isAdmin, LocalOwner: localOwner,
		Token: &sc, TokenID: t.ID, Source: engine.SourceMCP, IP: ip}
}
