package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
)

func (s *Server) hMe(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	if id.local {
		ok(w, localUserView())
		return
	}
	ok(w, viewUser(id.user))
}

type mePatch struct {
	DisplayName     *string `json:"display_name,omitempty"`
	CurrentPassword string  `json:"current_password,omitempty"`
	NewPassword     string  `json:"new_password,omitempty"`
}

func (s *Server) hMePatch(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	ctx := r.Context()
	if id.local || id.user == nil {
		s.fail(w, r, apierr.BadRequest("本机所有者没有账号资料；网络账号请在「账号」里管理"))
		return
	}
	var in mePatch
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	u := id.user
	if in.NewPassword != "" {
		// 改密码：校验当前密码（带限速与锁定），或 10 分钟内重新验证过身份
		if in.CurrentPassword != "" {
			if err := s.au.Reauth(ctx, u, in.CurrentPassword, "", id.ip); err != nil {
				s.fail(w, r, err)
				return
			}
		} else if err := s.requireReauth(r); err != nil {
			s.fail(w, r, err)
			return
		}
		keepSess, keepDev := "", int64(0)
		if id.sess != nil {
			keepSess = id.sess.ID
		}
		if id.dev != nil {
			keepDev = id.dev.ID
		}
		if err := s.au.ChangePassword(ctx, u, in.NewPassword, keepSess, keepDev); err != nil {
			s.record(ctx, r, audit.Entry{Action: audit.ActPasswordChange, OK: false, Error: apierr.From(err).Message})
			s.fail(w, r, err)
			return
		}
		s.record(ctx, r, audit.Entry{Action: audit.ActPasswordChange, OK: true})
	}
	if in.DisplayName != nil {
		name := strings.TrimSpace(*in.DisplayName)
		if utf8.RuneCountInString(name) > 64 || strings.ContainsFunc(name, isCtl) {
			s.fail(w, r, apierr.BadRequest("显示名不超过 64 个字符且不能有控制字符"))
			return
		}
		if err := s.st.UpdateUser(ctx, u.ID, store.UserPatch{DisplayName: &name}); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	fresh, err := s.st.UserByID(ctx, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, viewUser(fresh))
}

func isCtl(r rune) bool { return r < 0x20 || r == 0x7f }

// hRecoveryCodes 重新生成恢复码（需要重新验证身份）。
func (s *Server) hRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	if id.local || id.user == nil {
		s.fail(w, r, apierr.BadRequest("本机所有者没有两步验证"))
		return
	}
	if err := s.requireReauth(r); err != nil {
		s.fail(w, r, err)
		return
	}
	codes, err := s.au.RegenerateRecovery(r.Context(), id.user)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, map[string]any{"recovery_codes": codes})
}

// sessionView 是「登录设备」里的一项：浏览器会话（id 以 s- 开头）或远程客户端设备令牌（d- 开头）。
type sessionView struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"` // web / device
	Client    string    `json:"client,omitempty"`
	Platform  string    `json:"platform,omitempty"`
	Version   string    `json:"version,omitempty"`
	IP        string    `json:"ip,omitempty"`
	UserAgent string    `json:"user_agent,omitempty"`
	Created   time.Time `json:"created"`
	LastSeen  time.Time `json:"last_seen"`
	Current   bool      `json:"current"`
	Stage     string    `json:"stage,omitempty"`
}

func (s *Server) hSessions(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	ctx := r.Context()
	if id.local || id.user == nil {
		ok(w, items([]sessionView{}, ""))
		return
	}
	var out []sessionView
	ss, err := s.au.ListSessions(ctx, id.user.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, x := range ss {
		out = append(out, sessionView{ID: "s-" + auth.SessionKey(x), Kind: "web", IP: x.IP, UserAgent: x.UA, Created: x.Created,
			LastSeen: x.LastSeen, Current: id.sess != nil && id.sess.ID == x.ID, Stage: x.Stage})
	}
	ds, err := s.au.ListDeviceTokens(ctx, id.user.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, d := range ds {
		if !d.Revoked.IsZero() {
			continue
		}
		out = append(out, sessionView{ID: "d-" + strconv.FormatInt(d.ID, 10), Kind: "device", Client: d.Name, Platform: d.Platform,
			Version: d.Version, IP: d.LastIP, UserAgent: d.UA, Created: d.Created, LastSeen: d.LastUsed, Current: id.dev != nil && id.dev.ID == d.ID})
	}
	ok(w, items(out, ""))
}

func (s *Server) hSessionRevoke(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	ctx := r.Context()
	if id.local || id.user == nil {
		s.fail(w, r, apierr.NotFound("会话"))
		return
	}
	key := urlParam(r, "id")
	var err error
	action := audit.ActSessionRevoke
	switch {
	case strings.HasPrefix(key, "s-") && len(key) == 18:
		err = s.au.RevokeSession(ctx, id.user.ID, key[2:])
	case strings.HasPrefix(key, "d-"):
		action = audit.ActDeviceRevoke
		n, perr := strconv.ParseInt(key[2:], 10, 64)
		if perr != nil {
			err = apierr.NotFound("设备")
		} else {
			err = s.au.RevokeDeviceToken(ctx, id.user.ID, n)
		}
	default:
		err = apierr.NotFound("会话")
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.record(ctx, r, audit.Entry{Action: action, OK: true, Detail: map[string]any{"id": key}})
	noContent(w)
}

// ---------- MCP 令牌 ----------

// tokenView 是令牌的对外信息（不含哈希；明文只在创建时返回一次）。
type tokenView struct {
	*store.MCPToken
	Scope   engine.TokenScope `json:"scope"`
	Expired bool              `json:"expired"`
}

func viewToken(t *tokens.Token) tokenView {
	return tokenView{MCPToken: t.MCPToken, Scope: t.Scope, Expired: !t.Expires.IsZero() && !t.Expires.After(time.Now())}
}

// ownerID 是当前身份的账号 ID（本机所有者为 0）。
func ownerID(id *identity) int64 {
	if id.local || id.user == nil {
		return 0
	}
	return id.user.ID
}

// canUseHost 判断账号能否给令牌授予本机路径（本机文件桥只给本机所有者与管理员，spec §13.2）。
func canUseHost(id *identity) bool {
	return id.local || (id.p != nil && id.p.IsAdmin)
}

func (s *Server) hTokens(w http.ResponseWriter, r *http.Request) {
	ts, err := s.tok.List(r.Context(), ownerID(ident(r)), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]tokenView, 0, len(ts))
	for _, t := range ts {
		if t.Kind != tokens.KindPAT && t.Kind != tokens.KindOAuth {
			continue
		}
		out = append(out, viewToken(t))
	}
	ok(w, items(out, ""))
}

func (s *Server) hTokenCreate(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	ctx := r.Context()
	if err := s.requireReauth(r); err != nil {
		s.fail(w, r, err)
		return
	}
	var in tokens.CreateInput
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(in.Scope.HostPaths) > 0 && !canUseHost(id) {
		s.fail(w, r, apierr.Forbidden("只有管理员能给令牌授予本机路径"))
		return
	}
	plain, t, err := s.tok.Create(ctx, ownerID(id), in)
	if err != nil {
		s.record(ctx, r, audit.Entry{Action: audit.ActTokenCreate, OK: false, Error: apierr.From(err).Message})
		s.fail(w, r, err)
		return
	}
	s.record(ctx, r, audit.Entry{Action: audit.ActTokenCreate, OK: true, Detail: map[string]any{"token_id": t.ID, "name": t.Name,
		"manage": t.Scope.Manage, "purge": t.Scope.Purge, "host_paths": len(t.Scope.HostPaths)}})
	writeJSON(w, http.StatusCreated, map[string]any{"token": plain, "item": viewToken(t)})
}

func (s *Server) hTokenUpdate(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	ctx := r.Context()
	tid, err := pathID(urlParam(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		Name  *string            `json:"name,omitempty"`
		Note  *string            `json:"note,omitempty"`
		Scope *engine.TokenScope `json:"scope,omitempty"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Scope != nil {
		if err := s.requireReauth(r); err != nil {
			s.fail(w, r, err)
			return
		}
		if len(in.Scope.HostPaths) > 0 && !canUseHost(id) {
			s.fail(w, r, apierr.Forbidden("只有管理员能给令牌授予本机路径"))
			return
		}
	}
	if in.Note != nil && utf8.RuneCountInString(*in.Note) > 500 {
		s.fail(w, r, apierr.BadRequest("备注不超过 500 个字符"))
		return
	}
	if err := s.tok.UpdateScope(ctx, ownerID(id), tid, in.Name, in.Note, in.Scope); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Scope != nil {
		s.stopTokenMounts(ctx, tid)
	}
	t, err := s.tok.Get(ctx, ownerID(id), tid)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.record(ctx, r, audit.Entry{Action: "token.edit", OK: true, Detail: map[string]any{"token_id": tid, "scope_changed": in.Scope != nil}})
	ok(w, viewToken(t))
}

func (s *Server) hTokenRevoke(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tid, err := pathID(urlParam(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.tok.Revoke(ctx, ownerID(ident(r)), tid); err != nil {
		s.fail(w, r, err)
		return
	}
	s.stopTokenMounts(ctx, tid)
	s.record(ctx, r, audit.Entry{Action: audit.ActTokenRevoke, OK: true, Detail: map[string]any{"token_id": tid}})
	noContent(w)
}

// hAdminTokens 管理员查看全部账号的令牌。
func (s *Server) hAdminTokens(w http.ResponseWriter, r *http.Request) {
	ts, err := s.tok.List(r.Context(), 0, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]tokenView, 0, len(ts))
	for _, t := range ts {
		out = append(out, viewToken(t))
	}
	ok(w, items(out, ""))
}

func (s *Server) hAdminTokenRevoke(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tid, err := pathID(urlParam(r, "id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.tok.Revoke(ctx, -1, tid); err != nil {
		s.fail(w, r, err)
		return
	}
	s.stopTokenMounts(ctx, tid)
	s.record(ctx, r, audit.Entry{Action: audit.ActTokenRevoke, OK: true, Detail: map[string]any{"token_id": tid, "by_admin": true}})
	noContent(w)
}
