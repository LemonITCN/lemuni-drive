package api

import (
	"context"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/web"
)

// userView 是返回给界面的账号信息（不含任何密钥、哈希）。
type userView struct {
	*store.User
	RecoveryLeft int  `json:"recovery_left"`
	Locked       bool `json:"locked"`
	LocalOwner   bool `json:"local_owner,omitempty"`
}

func viewUser(u *store.User) *userView {
	if u == nil {
		return nil
	}
	return &userView{User: u, RecoveryLeft: u.RecoveryLeft(), Locked: !u.LockedUntil.IsZero() && u.LockedUntil.After(time.Now())}
}

// localUserView 是本机所有者在界面上的「账号」。
func localUserView() *userView {
	return &userView{User: &store.User{ID: 0, Username: "local", DisplayName: "本机所有者", IsAdmin: true, TOTPEnabled: true}, LocalOwner: true}
}

// infoResp 是 GET /api/v1/info。
type infoResp struct {
	Product      string    `json:"product"`
	Version      string    `json:"version"`
	Commit       string    `json:"commit,omitempty"`
	OS           string    `json:"os"`
	Arch         string    `json:"arch"`
	NeedsSetup   bool      `json:"needs_setup"`
	LocalOwner   bool      `json:"local_owner"`
	User         *userView `json:"user"`
	AuthState    string    `json:"auth_state"`
	CSRF         string    `json:"csrf,omitempty"`
	PlainHTTP    bool      `json:"plain_http"`
	PublicURL    string    `json:"public_url,omitempty"`
	Capabilities []string  `json:"capabilities"`
	Time         time.Time `json:"time"`
}

func (s *Server) capabilities() []string {
	c := []string{"remotes"}
	if s.opt.Mounts != nil {
		c = append(c, "mounts")
	}
	if s.mcp.Load() != nil {
		c = append(c, "mcp")
	}
	if s.opt.Updater != nil {
		c = append(c, "update")
	}
	if s.opt.Jobs != nil {
		c = append(c, "jobs")
	}
	if web.HasUI() {
		c = append(c, "ui")
	}
	return c
}

func (s *Server) hInfo(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	resp := infoResp{Product: version.Product, Version: version.Version, Commit: version.Commit, OS: runtime.GOOS, Arch: runtime.GOARCH,
		LocalOwner: id.local, Capabilities: s.capabilities(), Time: time.Now().UTC()}
	if pu := s.exp().PublicURL; pu != nil && !id.local {
		resp.PublicURL = pu.String()
	}
	switch {
	case id.local:
		resp.User, resp.AuthState = localUserView(), auth.StateOK
		resp.NeedsSetup = s.NeedsSetup(r.Context())
	case id.p != nil:
		resp.User, resp.AuthState = viewUser(id.user), auth.StateOK
	case id.sess != nil && id.sess.Stage == auth.StageMFA:
		resp.AuthState = auth.StateTOTPRequired
	case id.sess != nil && id.sess.Stage == auth.StageTOTPSetup:
		resp.AuthState = auth.StateTOTPSetupRequired
		resp.User = viewUser(id.user)
	default:
		resp.NeedsSetup = s.NeedsSetup(r.Context())
	}
	if id.sess != nil {
		resp.CSRF = id.sess.CSRF
	}
	resp.PlainHTTP = !id.local && !id.https && !isLoopback(id.peer)
	ok(w, resp)
}

// ---------- 初始化 ----------

var setupMu sync.Mutex

type setupReq struct {
	Token    string `json:"token"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// hSetup 首次初始化：创建管理员（spec §10.3）。Web 端上必须带一次性初始化令牌；本机控制通道不需要。
// Web 端上成功后建立一个「待绑定两步验证」的会话；本机控制通道直接返回两步验证密钥（终端里显示二维码），
// 再用 /setup/confirm 确认。
func (s *Server) hSetup(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	ctx := r.Context()
	var in setupReq
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if !id.local && !s.plainLoginAllowed(id) {
		s.fail(w, r, apierr.Forbidden("请通过 HTTPS 访问后再初始化"))
		return
	}
	setupMu.Lock()
	defer setupMu.Unlock()
	if !s.NeedsSetup(ctx) {
		s.fail(w, r, apierr.Conflict("Web 端已经初始化过了"))
		return
	}
	if !id.local {
		if ok, wait := s.ipLimit.Allow("setup:" + auth.IPKey(id.ip)); !ok {
			s.fail(w, r, apierr.New(apierr.CodeRateLimited, "").WithRetry(wait))
			return
		}
		if !auth.CheckSetupToken(s.opt.Dir.SetupTokenPath(), in.Token) {
			s.record(ctx, r, audit.Entry{Action: audit.ActServerSetup, OK: false, Error: "初始化令牌不正确"})
			s.fail(w, r, apierr.Forbidden("初始化令牌不正确（见服务器数据目录里的 setup-token，或运行 lemuni-drive server status）"))
			return
		}
	}
	u, err := s.au.CreateUser(ctx, in.Username, in.Password, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.hasAdmin.Store(true)
	_ = auth.RemoveSetupToken(s.opt.Dir.SetupTokenPath())
	s.record(ctx, r, audit.Entry{UserID: u.ID, Username: u.Username, Action: audit.ActServerSetup, OK: true})
	if id.local {
		secret, uri, err := s.au.BeginTOTP(ctx, u)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		ok(w, map[string]any{"state": auth.StateTOTPSetupRequired, "user": viewUser(u), "user_id": u.ID, "secret": secret, "otpauth_uri": uri})
		return
	}
	tok, sess, err := s.au.CreateSession(ctx, u, auth.StageTOTPSetup, id.ip, r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	setSessionCookie(w, tok, id.https)
	w.Header().Set(CSRFHeader, sess.CSRF)
	ok(w, map[string]any{"state": auth.StateTOTPSetupRequired, "csrf": sess.CSRF, "user": viewUser(u)})
}

// hSetupConfirm 本机控制通道上确认管理员的两步验证绑定，返回恢复码。也用于本机为任意账号完成绑定。
func (s *Server) hSetupConfirm(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	if !id.local {
		s.fail(w, r, apierr.Forbidden("只能在本机操作（本机控制通道）"))
		return
	}
	var in struct {
		UserID int64  `json:"user_id"`
		Code   string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.st.UserByID(r.Context(), in.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	codes, err := s.au.ConfirmTOTP(r.Context(), u, nil, in.Code, "local")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.record(r.Context(), r, audit.Entry{UserID: u.ID, Username: u.Username, Action: audit.ActTOTPBind, OK: true})
	ok(w, map[string]any{"recovery_codes": codes, "state": auth.StateOK})
}

// ---------- 登录 ----------

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Client   any    `json:"client,omitempty"`
}

func (s *Server) hLogin(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	ctx := r.Context()
	if id.local {
		s.fail(w, r, apierr.BadRequest("本机控制通道不需要登录"))
		return
	}
	if !s.plainLoginAllowed(id) {
		s.fail(w, r, apierr.Forbidden("当前连接不是 HTTPS，已拒绝登录（请通过 HTTPS 反向代理访问）"))
		return
	}
	var in loginReq
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if id.sess != nil {
		_ = s.au.Logout(ctx, id.sess)
		id.sess, id.p = nil, nil
	}
	res, err := s.au.Login(ctx, in.Username, in.Password, id.ip, r.UserAgent())
	if err != nil {
		if e := apierr.From(err); e.Code == apierr.CodeBadCredentials {
			s.record(ctx, r, audit.Entry{Username: store.NormalizeUsername(clip(in.Username, 64)), Action: audit.ActLoginFailed, OK: false, Error: "用户名或密码错误"})
		}
		s.fail(w, r, err)
		return
	}
	setSessionCookie(w, res.Token, id.https)
	w.Header().Set(CSRFHeader, res.Session.CSRF)
	ok(w, map[string]any{"state": res.State, "csrf": res.Session.CSRF})
}

// hDeviceLogin 远程客户端登录（spec §11）：用户名 + 密码 + 两步验证码一次提交，成功后签发设备令牌（只返回这一次）。
// 账号尚未绑定两步验证时必须先在网页上登录绑定。
func (s *Server) hDeviceLogin(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	ctx := r.Context()
	if id.local {
		s.fail(w, r, apierr.BadRequest("本机控制通道不需要登录"))
		return
	}
	if !s.plainLoginAllowed(id) {
		s.fail(w, r, apierr.Forbidden("当前连接不是 HTTPS，已拒绝登录（请通过 HTTPS 反向代理访问）"))
		return
	}
	var in struct {
		Username string          `json:"username"`
		Password string          `json:"password"`
		Code     string          `json:"code"`
		Device   auth.DeviceInfo `json:"device"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.au.CheckPassword(ctx, in.Username, in.Password, id.ip)
	if err != nil {
		if e := apierr.From(err); e.Code == apierr.CodeBadCredentials {
			s.record(ctx, r, audit.Entry{Username: store.NormalizeUsername(clip(in.Username, 64)), Action: audit.ActLoginFailed, OK: false, Error: "用户名或密码错误", Detail: map[string]any{"client": "device"}})
		}
		s.fail(w, r, err)
		return
	}
	if !u.TOTPEnabled {
		s.fail(w, r, apierr.New(apierr.CodeTOTPSetupRequired, "该账号还没有绑定两步验证，请先在网页上登录并完成绑定"))
		return
	}
	if err := s.au.CheckCode(ctx, u, in.Code, id.ip); err != nil {
		s.fail(w, r, err)
		return
	}
	tok, d, err := s.au.CreateDeviceToken(ctx, u, in.Device, id.ip, r.UserAgent())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.st.MarkLogin(ctx, u.ID, id.ip)
	s.record(ctx, r, audit.Entry{UserID: u.ID, Username: u.Username, Action: audit.ActDeviceCreate, OK: true,
		Detail: map[string]any{"device": d.Name, "platform": d.Platform}})
	ok(w, map[string]any{"token": tok, "device_id": d.ID, "user": viewUser(u)})
}

func (s *Server) hTOTP(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	ctx := r.Context()
	if id.sess == nil || id.sess.Stage != auth.StageMFA {
		s.fail(w, r, apierr.New(apierr.CodeUnauthorized, "请先输入用户名和密码"))
		return
	}
	var in struct {
		Code         string `json:"code"`
		RecoveryCode string `json:"recovery_code"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	code := in.Code
	if code == "" {
		code = in.RecoveryCode
	}
	if err := s.au.CompleteMFA(ctx, id.sess, id.user, code, id.ip); err != nil {
		s.fail(w, r, err)
		return
	}
	s.record(ctx, r, audit.Entry{UserID: id.user.ID, Username: id.user.Username, Action: audit.ActLogin, OK: true,
		Detail: map[string]any{"recovery_code": in.Code == ""}})
	ok(w, map[string]any{"state": auth.StateOK, "csrf": id.sess.CSRF, "user": viewUser(id.user)})
}

// totpAccount 返回可以绑定 / 更换两步验证的账号与会话：处于 totp_setup 阶段的会话（首次绑定），
// 或已登录且 10 分钟内重新验证过身份（更换验证器）。
func (s *Server) totpAccount(r *http.Request) (*store.User, *store.Session, error) {
	id := ident(r)
	if id.local {
		return nil, nil, apierr.BadRequest("本机所有者没有账号；请为具体账号在「账号」里操作")
	}
	if id.sess != nil && id.sess.Stage == auth.StageTOTPSetup {
		return id.user, id.sess, nil
	}
	if id.p == nil || id.user == nil {
		if id.sess != nil && id.sess.Stage == auth.StageMFA {
			return nil, nil, apierr.New(apierr.CodeTOTPRequired, "")
		}
		return nil, nil, apierr.New(apierr.CodeUnauthorized, "")
	}
	if err := s.requireReauth(r); err != nil {
		return nil, nil, err
	}
	return id.user, id.sess, nil
}

func (s *Server) hTOTPSetup(w http.ResponseWriter, r *http.Request) {
	u, _, err := s.totpAccount(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	secret, uri, err := s.au.BeginTOTP(r.Context(), u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, map[string]any{"secret": secret, "otpauth_uri": uri})
}

func (s *Server) hTOTPConfirm(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	u, sess, err := s.totpAccount(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	first := sess != nil && sess.Stage == auth.StageTOTPSetup
	codes, err := s.au.ConfirmTOTP(r.Context(), u, sess, in.Code, id.ip)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.record(r.Context(), r, audit.Entry{UserID: u.ID, Username: u.Username, Action: audit.ActTOTPBind, OK: true})
	if first {
		s.record(r.Context(), r, audit.Entry{UserID: u.ID, Username: u.Username, Action: audit.ActLogin, OK: true})
	}
	resp := map[string]any{"recovery_codes": codes, "state": auth.StateOK}
	if sess != nil {
		resp["csrf"] = sess.CSRF
	}
	ok(w, resp)
}

func (s *Server) hReauth(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	ctx := r.Context()
	if id.local {
		ok(w, map[string]any{"ok": true})
		return
	}
	if id.p == nil || id.user == nil {
		s.fail(w, r, apierr.New(apierr.CodeUnauthorized, ""))
		return
	}
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Password == "" && in.Code == "" {
		s.fail(w, r, apierr.BadRequest("请输入密码或两步验证码"))
		return
	}
	if err := s.au.Reauth(ctx, id.user, in.Password, in.Code, id.ip); err != nil {
		s.record(ctx, r, audit.Entry{Action: audit.ActReauth, OK: false, Error: apierr.From(err).Message})
		s.fail(w, r, err)
		return
	}
	var err error
	switch {
	case id.sess != nil:
		err = s.au.MarkSessionReauth(ctx, id.sess)
	case id.dev != nil:
		err = s.au.MarkDeviceReauth(ctx, id.dev)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.record(ctx, r, audit.Entry{Action: audit.ActReauth, OK: true})
	ok(w, map[string]any{"ok": true, "valid_until": time.Now().Add(auth.ReauthWindow).UTC()})
}

func (s *Server) hLogout(w http.ResponseWriter, r *http.Request) {
	id := ident(r)
	ctx := r.Context()
	switch {
	case id.sess != nil:
		_ = s.au.Logout(ctx, id.sess)
		clearCookie(w, id.https)
		s.record(ctx, r, audit.Entry{UserID: id.user.ID, Username: id.user.Username, Action: audit.ActLogout, OK: true})
	case id.dev != nil:
		_ = s.au.RevokeDeviceToken(ctx, id.dev.UserID, id.dev.ID)
		s.record(ctx, r, audit.Entry{UserID: id.user.ID, Username: id.user.Username, Action: audit.ActDeviceRevoke, OK: true})
	default:
		clearCookie(w, id.https)
	}
	noContent(w)
}

// record 写一条审计（补全来源、账号、IP）。
func (s *Server) record(ctx context.Context, r *http.Request, e audit.Entry) int64 {
	if s.opt.Audit == nil {
		return 0
	}
	id := ident(r)
	if e.Source == "" {
		e.Source = string(sourceOf(id))
	}
	if e.UserID == 0 && e.Username == "" {
		switch {
		case id.user != nil:
			e.UserID, e.Username = id.user.ID, id.user.Username
		case id.local:
			e.Username = "local"
		}
	}
	if e.IP == "" {
		e.IP = id.ip
	}
	n, err := s.opt.Audit.Record(context.WithoutCancel(ctx), e)
	if err != nil {
		s.log.Warn("写审计失败", "action", e.Action, "err", errString(err))
	}
	return n
}

func sourceOf(id *identity) engine.Source {
	switch {
	case id.local:
		return engine.SourceLocal
	case id.dev != nil:
		return engine.SourceClient
	}
	return engine.SourceWeb
}

// clip 去掉首尾空白并按字节截断（保持 UTF-8 完整）。
func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
