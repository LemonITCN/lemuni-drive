package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
)

// User 是一个账号。TOTPSecret 为明文（数据库里加密）。
type User struct {
	ID                 int64     `json:"id"`
	Username           string    `json:"username"`
	DisplayName        string    `json:"display_name"`
	PasswordHash       string    `json:"-"`
	IsAdmin            bool      `json:"is_admin"`
	Disabled           bool      `json:"disabled"`
	CanAddStorage      bool      `json:"can_add_storage"`
	MustChangePassword bool      `json:"must_change_password"`
	TOTPSecret         string    `json:"-"`
	TOTPPending        string    `json:"-"`
	TOTPEnabled        bool      `json:"totp_enabled"`
	TOTPLastStep       int64     `json:"-"`
	RecoveryHashes     []string  `json:"-"`
	FailedCount        int       `json:"-"`
	LockCount          int       `json:"-"`
	LockedUntil        time.Time `json:"locked_until,omitzero"`
	LastFailedAt       time.Time `json:"-"`
	PasswordChangedAt  time.Time `json:"password_changed_at,omitzero"`
	LastLoginAt        time.Time `json:"last_login_at,omitzero"`
	LastLoginIP        string    `json:"last_login_ip,omitempty"`
	Created            time.Time `json:"created"`
	Updated            time.Time `json:"updated"`
}

// RecoveryLeft 剩余恢复码数量。
func (u *User) RecoveryLeft() int { return len(u.RecoveryHashes) }

// NormalizeUsername 规范用户名（去空白、转小写）。用户名在数据库里不区分大小写唯一。
func NormalizeUsername(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

const userCols = `id, username, display_name, password_hash, is_admin, disabled, can_add_storage, must_change_password,
	totp_secret, totp_pending, totp_enabled, totp_last_step, recovery_codes, failed_count, lock_count, locked_until, last_failed_at,
	password_changed_at, last_login_at, last_login_ip, created_at, updated_at`

func (s *Store) scanUser(sc scanner) (*User, error) {
	var u User
	var sealed, pending, rec string
	var lockedUntil, lastFailed, pwChanged, lastLogin, created, updated int64
	if err := sc.Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.IsAdmin, &u.Disabled, &u.CanAddStorage,
		&u.MustChangePassword, &sealed, &pending, &u.TOTPEnabled, &u.TOTPLastStep, &rec, &u.FailedCount, &u.LockCount,
		&lockedUntil, &lastFailed, &pwChanged, &lastLogin, &u.LastLoginIP, &created, &updated); err != nil {
		return nil, mapErr(err)
	}
	secret, err := s.box.Open(sealed, crypt.AADInt("users", u.ID, "totp_secret"))
	if err != nil {
		return nil, err
	}
	u.TOTPSecret = secret
	if u.TOTPPending, err = s.box.Open(pending, crypt.AADInt("users", u.ID, "totp_pending")); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(rec), &u.RecoveryHashes)
	u.LockedUntil, u.LastFailedAt, u.PasswordChangedAt, u.LastLoginAt = tm(lockedUntil), tm(lastFailed), tm(pwChanged), tm(lastLogin)
	u.Created, u.Updated = tm(created), tm(updated)
	return &u, nil
}

// CreateUser 新建账号。u.PasswordHash 必须已是 argon2id 哈希；返回带 ID 的账号。
func (s *Store) CreateUser(ctx context.Context, u *User) error {
	now := s.now()
	u.Username = NormalizeUsername(u.Username)
	u.Created, u.Updated = now, now
	if u.PasswordChangedAt.IsZero() {
		u.PasswordChangedAt = now
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO users (username, display_name, password_hash, is_admin, disabled, can_add_storage,
			must_change_password, password_changed_at, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			u.Username, u.DisplayName, u.PasswordHash, u.IsAdmin, u.Disabled, u.CanAddStorage, u.MustChangePassword,
			ms(u.PasswordChangedAt), ms(now), ms(now))
		if err != nil {
			return err
		}
		u.ID, _ = res.LastInsertId()
		if u.TOTPSecret != "" {
			_, err = tx.ExecContext(ctx, `UPDATE users SET totp_secret = ?, totp_enabled = ? WHERE id = ?`,
				s.box.Seal(u.TOTPSecret, crypt.AADInt("users", u.ID, "totp_secret")), u.TOTPEnabled, u.ID)
		}
		return err
	})
}

// UserByID 按 ID 读账号（读写连接，保证读到刚写入的数据）。
func (s *Store) UserByID(ctx context.Context, id int64) (*User, error) {
	return s.scanUser(s.W.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
}

// UserByName 按用户名读账号（不区分大小写）。
func (s *Store) UserByName(ctx context.Context, username string) (*User, error) {
	return s.scanUser(s.W.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE username = ?`, NormalizeUsername(username)))
}

// ListUsers 列出全部账号（按 ID）。
func (s *Store) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := s.scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CountUsers 账号数量（判断是否需要初始化）。
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.W.QueryRowContext(ctx, `SELECT count(*) FROM users`).Scan(&n)
	return n, err
}

// HasAdmin 是否已有管理员（Web 端是否已初始化）。
func (s *Store) HasAdmin(ctx context.Context) (bool, error) {
	var n int
	err := s.W.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE is_admin = 1`).Scan(&n)
	return n > 0, err
}

// UserPatch 是账号资料的部分修改；nil 表示不改。
type UserPatch struct {
	DisplayName   *string
	IsAdmin       *bool
	Disabled      *bool
	CanAddStorage *bool
}

// UpdateUser 修改账号资料。
func (s *Store) UpdateUser(ctx context.Context, id int64, p UserPatch) error {
	var sets []string
	var args []any
	if p.DisplayName != nil {
		sets, args = append(sets, "display_name = ?"), append(args, *p.DisplayName)
	}
	if p.IsAdmin != nil {
		sets, args = append(sets, "is_admin = ?"), append(args, *p.IsAdmin)
	}
	if p.Disabled != nil {
		sets, args = append(sets, "disabled = ?"), append(args, *p.Disabled)
	}
	if p.CanAddStorage != nil {
		sets, args = append(sets, "can_add_storage = ?"), append(args, *p.CanAddStorage)
	}
	if len(sets) == 0 {
		return nil
	}
	sets, args = append(sets, "updated_at = ?"), append(args, ms(s.now()), id)
	return s.execAffected(ctx, `UPDATE users SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
}

// SetUserPassword 写入新口令哈希。
func (s *Store) SetUserPassword(ctx context.Context, id int64, hash string, mustChange bool) error {
	now := ms(s.now())
	return s.execAffected(ctx, `UPDATE users SET password_hash = ?, must_change_password = ?, password_changed_at = ?, updated_at = ? WHERE id = ?`,
		hash, mustChange, now, now, id)
}

// SetUserTOTP 写入两步验证密钥（明文，本函数加密）与启用状态。secret 为空表示清除两步验证。
func (s *Store) SetUserTOTP(ctx context.Context, id int64, secret string, enabled bool, lastStep int64, recovery []string) error {
	if recovery == nil {
		recovery = []string{}
	}
	b, _ := json.Marshal(recovery)
	return s.execAffected(ctx, `UPDATE users SET totp_secret = ?, totp_pending = '', totp_enabled = ?, totp_last_step = ?, recovery_codes = ?, updated_at = ? WHERE id = ?`,
		s.box.Seal(secret, crypt.AADInt("users", id, "totp_secret")), enabled, lastStep, string(b), ms(s.now()), id)
}

// SetUserTOTPPending 保存正在绑定的新密钥（明文，本函数加密）；空串表示清除。已启用的密钥不受影响。
func (s *Store) SetUserTOTPPending(ctx context.Context, id int64, secret string) error {
	return s.execAffected(ctx, `UPDATE users SET totp_pending = ?, updated_at = ? WHERE id = ?`,
		s.box.Seal(secret, crypt.AADInt("users", id, "totp_pending")), ms(s.now()), id)
}

// ActivateUserTOTP 把待确认密钥设为已启用的密钥，记录时间步并写入恢复码哈希。
func (s *Store) ActivateUserTOTP(ctx context.Context, id int64, secret string, step int64, recovery []string) error {
	if recovery == nil {
		recovery = []string{}
	}
	b, _ := json.Marshal(recovery)
	return s.execAffected(ctx, `UPDATE users SET totp_secret = ?, totp_pending = '', totp_enabled = 1, totp_last_step = ?, recovery_codes = ?, updated_at = ? WHERE id = ?`,
		s.box.Seal(secret, crypt.AADInt("users", id, "totp_secret")), step, string(b), ms(s.now()), id)
}

// AdvanceTOTPStep 原子地把 totp_last_step 推进到 step；step 不大于已用过的时间步时返回 false（重放）。
func (s *Store) AdvanceTOTPStep(ctx context.Context, id, step int64) (bool, error) {
	res, err := s.Exec(ctx, `UPDATE users SET totp_last_step = ? WHERE id = ? AND totp_last_step < ?`, step, id, step)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// SetRecoveryHashes 替换恢复码哈希。
func (s *Store) SetRecoveryHashes(ctx context.Context, id int64, hashes []string) error {
	if hashes == nil {
		hashes = []string{}
	}
	b, _ := json.Marshal(hashes)
	return s.execAffected(ctx, `UPDATE users SET recovery_codes = ?, updated_at = ? WHERE id = ?`, string(b), ms(s.now()), id)
}

// ConsumeRecoveryHash 原子地消耗一个恢复码；不存在返回 false。
func (s *Store) ConsumeRecoveryHash(ctx context.Context, id int64, hash string) (bool, error) {
	ok := false
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRowContext(ctx, `SELECT recovery_codes FROM users WHERE id = ?`, id).Scan(&raw); err != nil {
			return err
		}
		var hashes []string
		_ = json.Unmarshal([]byte(raw), &hashes)
		for i, h := range hashes {
			if h == hash {
				hashes = append(hashes[:i], hashes[i+1:]...)
				b, _ := json.Marshal(hashes)
				ok = true
				_, err := tx.ExecContext(ctx, `UPDATE users SET recovery_codes = ? WHERE id = ?`, string(b), id)
				return err
			}
		}
		return nil
	})
	return ok, err
}

// SetUserLockState 写入失败计数与锁定状态。
func (s *Store) SetUserLockState(ctx context.Context, id int64, failed, locks int, lockedUntil, lastFailed time.Time) error {
	_, err := s.Exec(ctx, `UPDATE users SET failed_count = ?, lock_count = ?, locked_until = ?, last_failed_at = ? WHERE id = ?`,
		failed, locks, ms(lockedUntil), ms(lastFailed), id)
	return err
}

// MarkLogin 记录登录成功：清零失败计数（锁定次数保留，下一次锁定仍按翻倍计算，直到管理员解锁）。
func (s *Store) MarkLogin(ctx context.Context, id int64, ip string) error {
	_, err := s.Exec(ctx, `UPDATE users SET failed_count = 0, last_login_at = ?, last_login_ip = ? WHERE id = ?`, ms(s.now()), ip, id)
	return err
}

// UnlockUser 解除锁定并清零全部计数（管理员操作）。
func (s *Store) UnlockUser(ctx context.Context, id int64) error {
	return s.execAffected(ctx, `UPDATE users SET failed_count = 0, lock_count = 0, locked_until = 0 WHERE id = ?`, id)
}

// DeleteUser 删除账号（会话、设备令牌、MCP 令牌、授权、任务级联删除）。账号名下还有存储时返回 ErrInUse。
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	return s.execAffected(ctx, `DELETE FROM users WHERE id = ?`, id)
}
