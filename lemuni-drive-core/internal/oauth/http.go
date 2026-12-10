package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
)

// ServeHTTP 处理 /oauth/* 与 /.well-known/*（由 internal/api 挂在 Web 端上，已经过 Host 校验与每 IP 限速）。
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

func (s *Service) routes() *http.ServeMux {
	m := http.NewServeMux()
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		m.HandleFunc(p, cors(http.MethodGet, s.resourceMeta))
	}
	for _, p := range []string{"/.well-known/oauth-authorization-server", "/.well-known/oauth-authorization-server/mcp", "/.well-known/openid-configuration"} {
		m.HandleFunc(p, cors(http.MethodGet, s.serverMeta))
	}
	m.HandleFunc("/oauth/register", cors(http.MethodPost, s.register))
	m.HandleFunc("/oauth/token", cors(http.MethodPost, s.tokenEndpoint))
	m.HandleFunc("/oauth/revoke", cors(http.MethodPost, s.revoke))
	// 授权要登录并由用户确认：跳到 Web 授权页，查询参数原样带过去
	m.HandleFunc("/oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			oauthErr(w, http.StatusMethodNotAllowed, "invalid_request", "只支持 GET")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, ConsentPath+"?"+r.URL.RawQuery, http.StatusFound)
	})
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		oauthErr(w, http.StatusNotFound, "invalid_request", "接口不存在")
	})
	return m
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// oauthErr 按 RFC 6749 的格式回错误。
func oauthErr(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]any{"error": code, "error_description": desc})
}

// cors 元数据、注册、换令牌、撤销不依赖 Cookie，允许任意来源（浏览器里的 MCP 客户端也能用）。
func cors(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, MCP-Protocol-Version")
		w.Header().Set("Access-Control-Allow-Methods", method+", OPTIONS")
		w.Header().Set("Access-Control-Max-Age", "600")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != method {
			oauthErr(w, http.StatusMethodNotAllowed, "invalid_request", "不支持的请求方法")
			return
		}
		next(w, r)
	}
}

func (s *Service) resourceMeta(w http.ResponseWriter, r *http.Request) {
	base := api.RequestBaseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"resource": base + "/mcp", "authorization_servers": []string{base}, "bearer_methods_supported": []string{"header"},
		"scopes_supported": []string{ScopeMCP}, "resource_name": "LemuniDrive",
	})
}

func (s *Service) serverMeta(w http.ResponseWriter, r *http.Request) {
	base := api.RequestBaseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer": base, "authorization_endpoint": base + "/oauth/authorize", "token_endpoint": base + "/oauth/token",
		"registration_endpoint": base + "/oauth/register", "revocation_endpoint": base + "/oauth/revoke",
		"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"},
		"revocation_endpoint_auth_methods_supported": []string{"none"}, "scopes_supported": []string{ScopeMCP},
		"authorization_response_iss_parameter_supported": true,
	})
}

// register 动态注册公开客户端（RFC 7591）。
func (s *Service) register(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if ok, _ := s.regLimit.Allow("reg:" + auth.IPKey(api.RequestIP(r))); !ok {
		oauthErr(w, http.StatusTooManyRequests, "slow_down", "注册过于频繁")
		return
	}
	var in struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		ClientURI    string   `json:"client_uri"`
		Software     string   `json:"software_id"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
		GrantTypes   []string `json:"grant_types"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_client_metadata", "请求体不是合法的 JSON")
		return
	}
	if len(in.RedirectURIs) == 0 || len(in.RedirectURIs) > 10 {
		oauthErr(w, http.StatusBadRequest, "invalid_redirect_uri", "需要 1 到 10 个 redirect_uris")
		return
	}
	for _, u := range in.RedirectURIs {
		if err := validRedirect(u); err != nil {
			oauthErr(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
			return
		}
	}
	if in.AuthMethod != "" && in.AuthMethod != "none" {
		oauthErr(w, http.StatusBadRequest, "invalid_client_metadata", "只支持公开客户端（token_endpoint_auth_method=none）")
		return
	}
	for _, g := range in.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			oauthErr(w, http.StatusBadRequest, "invalid_client_metadata", "只支持 authorization_code 与 refresh_token")
			return
		}
	}
	if n, err := s.st.CountOAuthClients(ctx); err != nil || n >= MaxClients {
		oauthErr(w, http.StatusServiceUnavailable, "temporarily_unavailable", "已注册的客户端过多，请稍后再试")
		return
	}
	name := cleanName(in.ClientName)
	if name == "" {
		name = "MCP 客户端"
	}
	data, _ := json.Marshal(map[string]any{"client_uri": trimTo(in.ClientURI, 300), "software_id": trimTo(in.Software, 100)})
	uris, _ := json.Marshal(in.RedirectURIs)
	c := &store.OAuthClient{ID: ClientPrefix + auth.RandomToken(18), Name: name, RedirectURIs: string(uris), Data: string(data), Created: s.now()}
	if err := s.st.CreateOAuthClient(ctx, c); err != nil {
		oauthErr(w, http.StatusInternalServerError, "server_error", "保存失败")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id": c.ID, "client_id_issued_at": c.Created.Unix(), "client_name": name, "redirect_uris": in.RedirectURIs,
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
	})
}

// cleanName 去掉控制字符并截到 64 个字符（授权名称上限，与 MCP 令牌名称相同）。
func cleanName(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x202e || r == 0x202d {
			continue
		}
		b.WriteRune(r)
	}
	return trimTo(strings.TrimSpace(b.String()), 64)
}

func trimTo(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// ---------- 换令牌 ----------

func (s *Service) tokenEndpoint(w http.ResponseWriter, r *http.Request) {
	if ok, _ := s.tokLimit.Allow("tok:" + auth.IPKey(api.RequestIP(r))); !ok {
		oauthErr(w, http.StatusTooManyRequests, "slow_down", "请求过于频繁")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		oauthErr(w, http.StatusBadRequest, "invalid_request", "请求格式不对")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		s.exchangeCode(w, r)
	case "refresh_token":
		s.refresh(w, r)
	default:
		oauthErr(w, http.StatusBadRequest, "unsupported_grant_type", "只支持 authorization_code 与 refresh_token")
	}
}

func pkceOK(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

func (s *Service) exchangeCode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	f := r.PostForm
	raw := f.Get("code")
	if raw == "" || len(raw) > 200 {
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "授权码无效或已使用")
		return
	}
	id := auth.HashToken(raw)
	c, err := s.st.TakeOAuthCode(ctx, id) // 一次性：取出即删除
	if err != nil {
		// 授权码可能已经用过：按 RFC 6749 §4.1.2，把用它换出的令牌全部作废
		_ = s.st.RevokeOAuthByCode(context.WithoutCancel(ctx), id)
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "授权码无效或已使用")
		return
	}
	var d codeData
	_ = json.Unmarshal([]byte(c.Data), &d)
	if !c.Expires.After(s.now()) || c.ClientID != f.Get("client_id") || d.RedirectURI != f.Get("redirect_uri") || !pkceOK(f.Get("code_verifier"), d.Challenge) {
		// 授权码已被取出作废；这次授权建出的 mcp_tokens 行也一并吊销，免得令牌列表里留下没用的授权
		_ = s.tok.Revoke(context.WithoutCancel(ctx), -1, d.GrantID)
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "授权码、回调地址或 code_verifier 不匹配")
		return
	}
	if res := f.Get("resource"); res != "" && !resourceOK(api.RequestBaseURL(r), res) {
		oauthErr(w, http.StatusBadRequest, "invalid_target", "resource 不是本服务")
		return
	}
	s.issue(w, r, c.ClientID, c.UserID, d.GrantID, auth.RandomToken(16), c.ID)
}

func (s *Service) refresh(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	raw := r.PostForm.Get("refresh_token")
	if !strings.HasPrefix(raw, RefreshPrefix) || len(raw) > 128 {
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "刷新令牌无效")
		return
	}
	t, err := s.st.OAuthTokenByID(ctx, auth.HashToken(raw))
	if err != nil || t.Kind != "refresh" {
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "刷新令牌无效")
		return
	}
	if !t.Revoked.IsZero() {
		_ = s.st.RevokeOAuthFamily(context.WithoutCancel(ctx), t.Family) // 用过的刷新令牌又被拿来用：可能泄露，整条链作废
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "刷新令牌已失效")
		return
	}
	if !t.Expires.After(s.now()) || t.ClientID != r.PostForm.Get("client_id") {
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "刷新令牌无效")
		return
	}
	// 原子地作废旧刷新令牌：并发的两次刷新只有一次成功
	if err := s.st.RevokeOAuthToken(ctx, t.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			_ = s.st.RevokeOAuthFamily(context.WithoutCancel(ctx), t.Family)
		}
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "刷新令牌已失效")
		return
	}
	s.issue(w, r, t.ClientID, t.UserID, t.GrantID, t.Family, t.CodeID)
}

func (s *Service) issue(w http.ResponseWriter, r *http.Request, clientID string, userID, grantID int64, family, codeID string) {
	ctx := r.Context()
	g, err := s.tok.Grant(ctx, grantID, api.RequestIP(r))
	if err != nil || g.Kind != tokens.KindOAuth || g.UserID != userID || g.ClientID != clientID {
		oauthErr(w, http.StatusBadRequest, "invalid_grant", "授权已吊销、已过期或账号不可用")
		return
	}
	now := s.now()
	accessExp, refreshExp := now.Add(AccessTTL), now.Add(RefreshTTL)
	if !g.Expires.IsZero() {
		if g.Expires.Before(accessExp) {
			accessExp = g.Expires
		}
		if g.Expires.Before(refreshExp) {
			refreshExp = g.Expires
		}
	}
	access, refresh := AccessPrefix+auth.RandomToken(32), RefreshPrefix+auth.RandomToken(32)
	for _, t := range []*store.OAuthToken{
		{ID: auth.HashToken(access), Kind: "access", ClientID: clientID, UserID: userID, GrantID: grantID, Family: family, CodeID: codeID, Expires: accessExp, Created: now},
		{ID: auth.HashToken(refresh), Kind: "refresh", ClientID: clientID, UserID: userID, GrantID: grantID, Family: family, CodeID: codeID, Expires: refreshExp, Created: now},
	} {
		if err := s.st.CreateOAuthToken(ctx, t); err != nil {
			s.log.Warn("签发 OAuth 令牌失败", "err", err.Error())
			oauthErr(w, http.StatusInternalServerError, "server_error", "签发令牌失败")
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{"access_token": access, "token_type": "Bearer",
		"expires_in": int(accessExp.Sub(now) / time.Second), "refresh_token": refresh, "scope": ScopeMCP})
}

// revoke 撤销令牌（RFC 7009）：不管令牌存不存在都回 200。撤销刷新令牌时整条链作废。
func (s *Service) revoke(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	_ = r.ParseForm()
	raw := r.PostForm.Get("token")
	if (strings.HasPrefix(raw, AccessPrefix) || strings.HasPrefix(raw, RefreshPrefix)) && len(raw) <= 128 {
		ctx := r.Context()
		if t, err := s.st.OAuthTokenByID(ctx, auth.HashToken(raw)); err == nil {
			if cid := r.PostForm.Get("client_id"); cid == "" || cid == t.ClientID {
				if t.Kind == "refresh" {
					_ = s.st.RevokeOAuthFamily(ctx, t.Family)
				} else {
					_ = s.st.RevokeOAuthToken(ctx, t.ID)
				}
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}
