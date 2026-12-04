package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

// 会话阶段。
const (
	StageMFA       = "mfa"        // 密码正确，等待两步验证码
	StageTOTPSetup = "totp_setup" // 密码正确，但必须先绑定两步验证（spec §12.1：所有账号强制绑定）
	StageDone      = "done"
)

// 登录结果状态（POST /api/v1/auth/login 的 state）。
const (
	StateOK                = "ok"
	StateTOTPRequired      = "totp_required"
	StateTOTPSetupRequired = "totp_setup_required"
)

// 有效期与限额（spec §11、§12.1）。
const (
	SessionIdle       = 12 * time.Hour
	SessionMax        = 7 * 24 * time.Hour
	PendingIdle       = 15 * time.Minute // 未完成两步验证的半登录会话
	DeviceIdle        = 30 * 24 * time.Hour
	ReauthWindow      = 10 * time.Minute
	IPLimitPerMinute  = 10
	AccountFailLimit  = 5
	AccountLockBase   = 15 * time.Minute
	AccountLockMax    = 24 * time.Hour
	failureResetAfter = 24 * time.Hour // 距上次失败超过它，连续失败计数重新开始

	// DeviceTokenPrefix 是远程客户端设备令牌的前缀（MCP 令牌是 lmd_）。
	DeviceTokenPrefix = "lmdv_"
)

// 错误（可直接给调用方看）。
var (
	// ErrBadCredentials 用户名或密码错误。账号不存在、已停用、被锁定时也返回它（不暴露账号是否存在与状态，spec §12.1）。
	ErrBadCredentials = apierr.New(apierr.CodeBadCredentials, "用户名或密码错误")
	ErrBadCode        = apierr.New(apierr.CodeBadCode, "验证码不正确")
	ErrSessionInvalid = apierr.New(apierr.CodeUnauthorized, "登录已失效，请重新登录")
	ErrNoPendingTOTP  = apierr.New(apierr.CodeBadRequest, "请先生成两步验证密钥")
	ErrTOTPNotEnabled = apierr.New(apierr.CodeBadRequest, "该账号尚未绑定两步验证")
)

// tooMany 返回 IP 限速错误。
func tooMany(wait time.Duration) error {
	return apierr.New(apierr.CodeRateLimited, "尝试次数过多，请稍后再试").WithRetry(wait)
}

// Event 是安全事件（账号被锁定等），由审计 / 通知模块订阅。
type Event struct {
	Kind     string // locked
	UserID   int64
	Username string
	IP       string
	Until    time.Time
}

// Service 是认证服务。
type Service struct {
	st  *store.Store
	ip  *RateLimiter
	now func() time.Time
	// OnEvent 安全事件回调（可为 nil）。
	OnEvent func(ctx context.Context, e Event)
}

// New 创建认证服务。
func New(st *store.Store) *Service {
	return &Service{st: st, ip: NewRateLimiter(IPLimitPerMinute, time.Minute), now: st.Now}
}

// SetClock 替换时钟（测试用）。
func (s *Service) SetClock(now func() time.Time) { s.now = now; s.ip.SetClock(now) }

// HashToken 令牌的 SHA-256（十六进制）。会话、设备令牌、MCP 令牌都只存哈希。
func HashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// RandomToken 生成 n 字节随机数的 base64url（无填充）。
func RandomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// ---------- 限速与锁定 ----------

// checkIP 记一次来自 ip 的尝试；超限返回限速错误。
func (s *Service) checkIP(ip string) error {
	if ok, wait := s.ip.Allow(IPKey(ip)); !ok {
		return tooMany(wait)
	}
	return nil
}

func (s *Service) locked(u *store.User) bool {
	return !u.LockedUntil.IsZero() && u.LockedUntil.After(s.now())
}

// recordFailure 记一次账号失败；连续 5 次锁定 15 分钟，再次触发翻倍，最长 24 小时。
func (s *Service) recordFailure(ctx context.Context, u *store.User, ip string) {
	now := s.now()
	failed := u.FailedCount
	if !u.LastFailedAt.IsZero() && now.Sub(u.LastFailedAt) > failureResetAfter {
		failed = 0
	}
	failed++
	locks := u.LockCount
	until := u.LockedUntil
	if failed >= AccountFailLimit {
		d := AccountLockBase << uint(min(locks, 10))
		if d > AccountLockMax || d <= 0 {
			d = AccountLockMax
		}
		until = now.Add(d)
		locks++
		failed = 0
		if s.OnEvent != nil {
			s.OnEvent(ctx, Event{Kind: "locked", UserID: u.ID, Username: u.Username, IP: ip, Until: until})
		}
	}
	u.FailedCount, u.LockCount, u.LockedUntil, u.LastFailedAt = failed, locks, until, now
	_ = s.st.SetUserLockState(context.WithoutCancel(ctx), u.ID, failed, locks, until, now)
}

// Unlock 解除账号锁定（管理员 / 命令行 user unlock），同时清除该账号相关的进程内计数无需处理（IP 计数按分钟自然过期）。
func (s *Service) Unlock(ctx context.Context, userID int64) error {
	return s.st.UnlockUser(ctx, userID)
}

// ---------- 登录 ----------

// CheckPassword 校验用户名与密码（带 IP 限速与账号锁定）。成功返回账号；
// 账号不存在、已停用、被锁定、密码错误一律返回 ErrBadCredentials。
func (s *Service) CheckPassword(ctx context.Context, username, password, ip string) (*store.User, error) {
	if err := s.checkIP(ip); err != nil {
		return nil, err
	}
	if len(password) > 1024 {
		return nil, ErrBadCredentials
	}
	u, err := s.st.UserByName(ctx, username)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		DummyVerify(password)
		return nil, ErrBadCredentials
	}
	if s.locked(u) {
		// 锁定期间不验证密码（否则锁定期间仍能当作「密码对不对」的判断依据），但耗时保持一致
		DummyVerify(password)
		return nil, ErrBadCredentials
	}
	if !VerifyPassword(password, u.PasswordHash) {
		s.recordFailure(ctx, u, ip)
		return nil, ErrBadCredentials
	}
	if u.Disabled {
		return nil, ErrBadCredentials
	}
	return u, nil
}

// CheckCode 校验两步验证码或恢复码（带 IP 限速与账号锁定，失败计入账号的连续失败次数）。
// 验证码按时间步防重放；恢复码用一次即作废。
func (s *Service) CheckCode(ctx context.Context, u *store.User, code, ip string) error {
	if err := s.checkIP(ip); err != nil {
		return err
	}
	// 重新读一次账号：锁定状态与 last_step 以数据库为准
	fresh, err := s.st.UserByID(ctx, u.ID)
	if err != nil {
		return ErrSessionInvalid
	}
	*u = *fresh
	if u.Disabled {
		return ErrSessionInvalid
	}
	if s.locked(u) {
		return ErrBadCode
	}
	if !u.TOTPEnabled {
		return ErrTOTPNotEnabled
	}
	code = strings.TrimSpace(code)
	if len(code) > 64 {
		s.recordFailure(ctx, u, ip)
		return ErrBadCode
	}
	if step, ok := MatchTOTP(u.TOTPSecret, code, u.TOTPLastStep, s.now()); ok {
		adv, err := s.st.AdvanceTOTPStep(ctx, u.ID, step)
		if err != nil {
			return err
		}
		if adv {
			u.TOTPLastStep = step
			return nil
		}
	} else if looksLikeRecovery(code) {
		ok, err := s.st.ConsumeRecoveryHash(ctx, u.ID, HashRecoveryCode(code))
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	s.recordFailure(ctx, u, ip)
	return ErrBadCode
}

// LoginResult 是密码校验通过后的结果：建立了一个半登录会话。
type LoginResult struct {
	State   string         // totp_required / totp_setup_required
	Token   string         // 会话令牌明文（放进 Cookie，只此一次）
	Session *store.Session //
	User    *store.User
}

// Login 校验用户名密码，成功后建立一个等待两步验证（或等待绑定两步验证）的会话。
// 所有账号强制两步验证，因此这里不会直接返回 ok。
func (s *Service) Login(ctx context.Context, username, password, ip, ua string) (*LoginResult, error) {
	u, err := s.CheckPassword(ctx, username, password, ip)
	if err != nil {
		return nil, err
	}
	stage, state := StageMFA, StateTOTPRequired
	if !u.TOTPEnabled {
		stage, state = StageTOTPSetup, StateTOTPSetupRequired
	}
	tok, sess, err := s.CreateSession(ctx, u, stage, ip, ua)
	if err != nil {
		return nil, err
	}
	return &LoginResult{State: state, Token: tok, Session: sess, User: u}, nil
}

// CompleteMFA 在 mfa 阶段的会话上提交两步验证码 / 恢复码，成功后会话完成登录。
func (s *Service) CompleteMFA(ctx context.Context, sess *store.Session, u *store.User, code, ip string) error {
	if sess.Stage != StageMFA {
		return ErrSessionInvalid
	}
	if err := s.CheckCode(ctx, u, code, ip); err != nil {
		return err
	}
	return s.finishLogin(ctx, sess, u, ip)
}

func (s *Service) finishLogin(ctx context.Context, sess *store.Session, u *store.User, ip string) error {
	now := s.now()
	if err := s.st.SetSessionStage(ctx, sess.ID, StageDone, now); err != nil {
		return err
	}
	sess.Stage, sess.ReauthAt = StageDone, now
	return s.st.MarkLogin(ctx, u.ID, ip)
}

// ---------- 两步验证绑定 ----------

// BeginTOTP 生成新的两步验证密钥，暂存为「待确认」（已启用的密钥在确认前继续有效），返回明文密钥与 otpauth 链接。
// 调用方必须确认：会话处于 totp_setup 阶段（首次绑定），或已在 10 分钟内重新验证身份（更换验证器）。
func (s *Service) BeginTOTP(ctx context.Context, u *store.User) (secret, otpauthURL string, err error) {
	secret = NewTOTPSecret()
	if err := s.st.SetUserTOTPPending(ctx, u.ID, secret); err != nil {
		return "", "", err
	}
	u.TOTPPending = secret
	return secret, TOTPURL(u.Username, secret), nil
}

// ConfirmTOTP 用新密钥的第一个验证码确认绑定，生成 10 个恢复码（明文只返回这一次）。
// sess 非 nil 且处于 totp_setup 阶段时，会话随之完成登录。更换验证器（原来已启用）时吊销该账号其他会话与设备令牌。
func (s *Service) ConfirmTOTP(ctx context.Context, u *store.User, sess *store.Session, code, ip string) ([]string, error) {
	if err := s.checkIP(ip); err != nil {
		return nil, err
	}
	fresh, err := s.st.UserByID(ctx, u.ID)
	if err != nil {
		return nil, ErrSessionInvalid
	}
	*u = *fresh
	if u.Disabled {
		return nil, ErrSessionInvalid
	}
	if s.locked(u) {
		return nil, ErrBadCode
	}
	if u.TOTPPending == "" {
		return nil, ErrNoPendingTOTP
	}
	step, ok := MatchTOTP(u.TOTPPending, code, 0, s.now())
	if !ok {
		s.recordFailure(ctx, u, ip)
		return nil, ErrBadCode
	}
	rebind := u.TOTPEnabled
	plain, hashes := NewRecoveryCodes()
	if err := s.st.ActivateUserTOTP(ctx, u.ID, u.TOTPPending, step, hashes); err != nil {
		return nil, err
	}
	u.TOTPSecret, u.TOTPPending, u.TOTPEnabled, u.TOTPLastStep, u.RecoveryHashes = u.TOTPPending, "", true, step, hashes
	keepSess := ""
	if sess != nil {
		keepSess = sess.ID
		if sess.Stage == StageTOTPSetup {
			if err := s.finishLogin(ctx, sess, u, ip); err != nil {
				return nil, err
			}
		}
	}
	if rebind {
		_ = s.st.DeleteUserSessions(ctx, u.ID, keepSess)
		_ = s.st.RevokeUserDeviceTokens(ctx, u.ID, 0)
	}
	return plain, nil
}

// ResetTOTP 清除账号的两步验证（管理员重置 / 命令行 user reset-totp），并吊销该账号全部会话与设备令牌。
// 之后该账号下次登录必须重新绑定。
func (s *Service) ResetTOTP(ctx context.Context, userID int64) error {
	if err := s.st.SetUserTOTP(ctx, userID, "", false, 0, nil); err != nil {
		return err
	}
	if err := s.st.DeleteUserSessions(ctx, userID, ""); err != nil {
		return err
	}
	return s.st.RevokeUserDeviceTokens(ctx, userID, 0)
}

// RegenerateRecovery 重新生成恢复码（旧的全部作废），明文只返回这一次。
func (s *Service) RegenerateRecovery(ctx context.Context, u *store.User) ([]string, error) {
	if !u.TOTPEnabled {
		return nil, ErrTOTPNotEnabled
	}
	plain, hashes := NewRecoveryCodes()
	if err := s.st.SetRecoveryHashes(ctx, u.ID, hashes); err != nil {
		return nil, err
	}
	u.RecoveryHashes = hashes
	return plain, nil
}

// ---------- 账号与密码 ----------

// CreateUser 新建账号（校验用户名与密码强度）。两步验证在首次登录时强制绑定。
func (s *Service) CreateUser(ctx context.Context, username, password string, isAdmin bool) (*store.User, error) {
	username = store.NormalizeUsername(username)
	if err := CheckUsername(username); err != nil {
		return nil, err
	}
	if err := CheckPasswordPolicy(password, username); err != nil {
		return nil, err
	}
	h, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	u := &store.User{Username: username, PasswordHash: h, IsAdmin: isAdmin, CanAddStorage: true}
	if err := s.st.CreateUser(ctx, u); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			return nil, apierr.New(apierr.CodeExists, "用户名已存在")
		}
		return nil, err
	}
	return u, nil
}

// ChangePassword 本人修改密码：校验新密码强度后写入，并吊销该账号其他会话、其他设备令牌与全部 MCP 令牌
// （spec §12.1、§13.3）。keepSession / keepDevice 是当前正在使用的会话 / 设备令牌（不吊销）。
// 调用方必须先确认 10 分钟内重新验证过身份（或校验了旧密码）。
func (s *Service) ChangePassword(ctx context.Context, u *store.User, newPassword, keepSession string, keepDevice int64) error {
	if err := CheckPasswordPolicy(newPassword, u.Username); err != nil {
		return err
	}
	if VerifyPassword(newPassword, u.PasswordHash) {
		return apierr.New(apierr.CodeBadRequest, "新密码不能与当前密码相同")
	}
	h, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	if err := s.st.SetUserPassword(ctx, u.ID, h, false); err != nil {
		return err
	}
	u.PasswordHash, u.MustChangePassword = h, false
	return s.revokeAll(ctx, u.ID, keepSession, keepDevice)
}

// ResetPassword 管理员重置密码：吊销该账号全部会话、设备令牌与 MCP 令牌，mustChange 为真时下次登录须改密码。
func (s *Service) ResetPassword(ctx context.Context, userID int64, newPassword string, mustChange bool) error {
	u, err := s.st.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if err := CheckPasswordPolicy(newPassword, u.Username); err != nil {
		return err
	}
	h, err := HashPassword(newPassword)
	if err != nil {
		return err
	}
	if err := s.st.SetUserPassword(ctx, userID, h, mustChange); err != nil {
		return err
	}
	return s.revokeAll(ctx, userID, "", 0)
}

// RevokeAll 吊销账号全部会话、设备令牌与 MCP 令牌（停用账号时调用）。
func (s *Service) RevokeAll(ctx context.Context, userID int64) error {
	return s.revokeAll(ctx, userID, "", 0)
}

func (s *Service) revokeAll(ctx context.Context, userID int64, keepSession string, keepDevice int64) error {
	if err := s.st.DeleteUserSessions(ctx, userID, keepSession); err != nil {
		return err
	}
	if err := s.st.RevokeUserDeviceTokens(ctx, userID, keepDevice); err != nil {
		return err
	}
	return s.st.RevokeUserMCPTokens(ctx, userID)
}

// ---------- 重新验证身份 ----------

// Reauth 用密码或两步验证码重新验证身份（敏感操作前）。成功后调用 MarkSessionReauth / MarkDeviceReauth。
func (s *Service) Reauth(ctx context.Context, u *store.User, password, code, ip string) error {
	if code != "" {
		return s.CheckCode(ctx, u, code, ip)
	}
	if err := s.checkIP(ip); err != nil {
		return err
	}
	fresh, err := s.st.UserByID(ctx, u.ID)
	if err != nil {
		return ErrSessionInvalid
	}
	*u = *fresh
	if u.Disabled {
		return ErrSessionInvalid
	}
	if s.locked(u) {
		DummyVerify(password)
		return ErrBadCredentials
	}
	if !VerifyPassword(password, u.PasswordHash) {
		s.recordFailure(ctx, u, ip)
		return ErrBadCredentials
	}
	return nil
}

// Reauthed 判断 at 是否在重新验证窗口（10 分钟）内。
func (s *Service) Reauthed(at time.Time) bool {
	return !at.IsZero() && s.now().Sub(at) < ReauthWindow && !at.After(s.now().Add(time.Minute))
}

// MarkSessionReauth 记录会话重新验证身份的时间。
func (s *Service) MarkSessionReauth(ctx context.Context, sess *store.Session) error {
	now := s.now()
	if err := s.st.SetSessionReauth(ctx, sess.ID, now); err != nil {
		return err
	}
	sess.ReauthAt = now
	return nil
}

// MarkDeviceReauth 记录设备令牌重新验证身份的时间。
func (s *Service) MarkDeviceReauth(ctx context.Context, d *store.DeviceToken) error {
	now := s.now()
	if err := s.st.SetDeviceReauth(ctx, d.ID, now); err != nil {
		return err
	}
	d.ReauthAt = now
	return nil
}

// ---------- 浏览器会话 ----------

// CreateSession 新建浏览器会话，返回放进 Cookie 的令牌明文（32 字节随机）。
func (s *Service) CreateSession(ctx context.Context, u *store.User, stage, ip, ua string) (string, *store.Session, error) {
	tok := RandomToken(32)
	now := s.now()
	sess := &store.Session{ID: HashToken(tok), UserID: u.ID, CSRF: RandomToken(32), Stage: stage,
		Created: now, LastSeen: now, Expires: now.Add(SessionMax), IP: clean(ip, 64), UA: clean(ua, 300)}
	if stage == StageDone {
		sess.ReauthAt = now
	}
	if err := s.st.CreateSession(ctx, sess); err != nil {
		return "", nil, err
	}
	return tok, sess, nil
}

// LookupSession 通过 Cookie 里的令牌找会话与账号；过期、闲置超时（已登录 12 小时 / 半登录 15 分钟）、
// 账号停用都视为失效。返回的会话可能处于 mfa / totp_setup 阶段，调用方按阶段限制可访问的接口。
func (s *Service) LookupSession(ctx context.Context, tok string) (*store.Session, *store.User, error) {
	if len(tok) < 32 || len(tok) > 128 {
		return nil, nil, ErrSessionInvalid
	}
	sess, err := s.st.SessionByID(ctx, HashToken(tok))
	if err != nil {
		return nil, nil, ErrSessionInvalid
	}
	now := s.now()
	idle := SessionIdle
	if sess.Stage != StageDone {
		idle = PendingIdle
	}
	if now.After(sess.Expires) || now.Sub(sess.LastSeen) > idle {
		_ = s.st.DeleteSession(ctx, sess.ID)
		return nil, nil, ErrSessionInvalid
	}
	u, err := s.st.UserByID(ctx, sess.UserID)
	if err != nil || u.Disabled {
		return nil, nil, ErrSessionInvalid
	}
	if now.Sub(sess.LastSeen) > time.Minute {
		_ = s.st.TouchSession(ctx, sess.ID, now)
		sess.LastSeen = now
	}
	return sess, u, nil
}

// CheckCSRF 常量时间比较请求头里的 CSRF 令牌。
func CheckCSRF(sess *store.Session, header string) bool {
	return sess != nil && sess.CSRF != "" && len(header) == len(sess.CSRF) &&
		subtle.ConstantTimeCompare([]byte(header), []byte(sess.CSRF)) == 1
}

// Logout 删除会话。
func (s *Service) Logout(ctx context.Context, sess *store.Session) error {
	return s.st.DeleteSession(ctx, sess.ID)
}

// SessionKey 给界面标识会话用的短 ID（令牌哈希前 16 位，不能反推令牌）。
func SessionKey(sess *store.Session) string { return sess.ID[:16] }

// ListSessions 账号的全部会话。
func (s *Service) ListSessions(ctx context.Context, userID int64) ([]*store.Session, error) {
	return s.st.ListSessions(ctx, userID)
}

// RevokeSession 按短 ID 删除账号的某个会话。
func (s *Service) RevokeSession(ctx context.Context, userID int64, key string) error {
	return s.st.DeleteUserSessionByPrefix(ctx, userID, key)
}

// ---------- 设备令牌 ----------

// DeviceInfo 是远程客户端自报的设备信息（只用于登录设备列表显示，不参与授权判断）。
type DeviceInfo struct {
	Name     string `json:"name"`
	Platform string `json:"platform"` // macos / windows / linux / android / ios / harmony / headless
	Version  string `json:"version"`
}

var platforms = map[string]bool{"macos": true, "windows": true, "linux": true, "android": true, "ios": true, "harmony": true, "headless": true}

// CreateDeviceToken 为已完成登录（密码 + 两步验证）的账号签发设备令牌，返回明文（lmdv_ + 32 字节随机，只此一次）。
// 调用方必须确保会话处于 done 阶段。
func (s *Service) CreateDeviceToken(ctx context.Context, u *store.User, info DeviceInfo, ip, ua string) (string, *store.DeviceToken, error) {
	if u.Disabled || !u.TOTPEnabled {
		return "", nil, ErrSessionInvalid
	}
	plat := strings.ToLower(info.Platform)
	if !platforms[plat] {
		plat = ""
	}
	tok := DeviceTokenPrefix + RandomToken(32)
	now := s.now()
	d := &store.DeviceToken{UserID: u.ID, TokenHash: HashToken(tok), Name: clean(info.Name, 64), Platform: plat,
		Version: clean(info.Version, 32), Created: now, LastUsed: now, LastIP: clean(ip, 64), UA: clean(ua, 300), ReauthAt: now}
	if err := s.st.CreateDeviceToken(ctx, d); err != nil {
		return "", nil, err
	}
	return tok, d, nil
}

// LookupDeviceToken 校验 Authorization: Bearer 里的设备令牌；吊销、闲置 30 天、账号停用都视为失效。
func (s *Service) LookupDeviceToken(ctx context.Context, tok, ip string) (*store.DeviceToken, *store.User, error) {
	if !strings.HasPrefix(tok, DeviceTokenPrefix) || len(tok) > 128 {
		return nil, nil, ErrSessionInvalid
	}
	d, err := s.st.DeviceTokenByHash(ctx, HashToken(tok))
	if err != nil || !d.Revoked.IsZero() {
		return nil, nil, ErrSessionInvalid
	}
	now := s.now()
	if now.Sub(d.LastUsed) > DeviceIdle {
		_ = s.st.RevokeDeviceToken(ctx, d.UserID, d.ID)
		return nil, nil, ErrSessionInvalid
	}
	u, err := s.st.UserByID(ctx, d.UserID)
	if err != nil || u.Disabled || !u.TOTPEnabled {
		return nil, nil, ErrSessionInvalid
	}
	if now.Sub(d.LastUsed) > time.Minute || d.LastIP != ip {
		_ = s.st.TouchDeviceToken(ctx, d.ID, now, clean(ip, 64))
		d.LastUsed, d.LastIP = now, ip
	}
	return d, u, nil
}

// ListDeviceTokens 账号的登录设备。
func (s *Service) ListDeviceTokens(ctx context.Context, userID int64) ([]*store.DeviceToken, error) {
	return s.st.ListDeviceTokens(ctx, userID)
}

// RevokeDeviceToken 踢掉某个登录设备。
func (s *Service) RevokeDeviceToken(ctx context.Context, userID, id int64) error {
	return s.st.RevokeDeviceToken(ctx, userID, id)
}

// ---------- 清理 ----------

// Cleanup 清理过期会话、闲置设备令牌、过期 OAuth 授权码与交互授权记录。守护进程每小时调用一次。
func (s *Service) Cleanup(ctx context.Context) error {
	now := s.now()
	return errors.Join(
		s.st.DeleteExpiredSessions(ctx, now, SessionIdle, PendingIdle),
		s.st.DeleteStaleDeviceTokens(ctx, now, DeviceIdle),
		s.st.CleanupOAuth(ctx, now),
		s.st.DeleteExpiredPendingAuth(ctx, now),
	)
}

// clean 去掉控制字符与首尾空白，按字节截断（保持 UTF-8 完整）。
func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == ' ' || r == ' ' {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) > max {
		s = s[:max]
		for !utf8.ValidString(s) && len(s) > 0 {
			s = s[:len(s)-1]
		}
	}
	return s
}
