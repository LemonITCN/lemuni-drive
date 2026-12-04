package store

import (
	"context"
	"time"
)

// Session 是浏览器会话。ID 是会话令牌的 SHA-256（令牌明文只在 Cookie 里）。
type Session struct {
	ID       string    `json:"-"`
	UserID   int64     `json:"user_id"`
	CSRF     string    `json:"-"`
	Stage    string    `json:"stage"`
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"last_seen"`
	Expires  time.Time `json:"expires"`
	ReauthAt time.Time `json:"-"`
	IP       string    `json:"ip"`
	UA       string    `json:"ua"`
}

const sessionCols = `id, user_id, csrf, stage, created_at, last_seen_at, expires_at, reauth_at, ip, ua`

func scanSession(sc scanner) (*Session, error) {
	var x Session
	var c, l, e, r int64
	if err := sc.Scan(&x.ID, &x.UserID, &x.CSRF, &x.Stage, &c, &l, &e, &r, &x.IP, &x.UA); err != nil {
		return nil, mapErr(err)
	}
	x.Created, x.LastSeen, x.Expires, x.ReauthAt = tm(c), tm(l), tm(e), tm(r)
	return &x, nil
}

// CreateSession 新建会话。
func (s *Store) CreateSession(ctx context.Context, x *Session) error {
	_, err := s.Exec(ctx, `INSERT INTO sessions (`+sessionCols+`) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		x.ID, x.UserID, x.CSRF, x.Stage, ms(x.Created), ms(x.LastSeen), ms(x.Expires), ms(x.ReauthAt), x.IP, x.UA)
	return err
}

// SessionByID 按令牌哈希读会话。
func (s *Store) SessionByID(ctx context.Context, id string) (*Session, error) {
	return scanSession(s.W.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE id = ?`, id))
}

// ListSessions 列出账号的全部会话（最近活跃在前）。
func (s *Store) ListSessions(ctx context.Context, userID int64) ([]*Session, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE user_id = ? ORDER BY last_seen_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// TouchSession 更新最后活跃时间。
func (s *Store) TouchSession(ctx context.Context, id string, at time.Time) error {
	_, err := s.Exec(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id = ?`, ms(at), id)
	return err
}

// SetSessionStage 更新会话阶段与重新验证时间。
func (s *Store) SetSessionStage(ctx context.Context, id, stage string, reauthAt time.Time) error {
	return s.execAffected(ctx, `UPDATE sessions SET stage = ?, reauth_at = ? WHERE id = ?`, stage, ms(reauthAt), id)
}

// SetSessionReauth 记录重新验证身份的时间。
func (s *Store) SetSessionReauth(ctx context.Context, id string, at time.Time) error {
	return s.execAffected(ctx, `UPDATE sessions SET reauth_at = ? WHERE id = ?`, ms(at), id)
}

// DeleteSession 删除会话。
func (s *Store) DeleteSession(ctx context.Context, id string) error {
	_, err := s.Exec(ctx, `DELETE FROM sessions WHERE id = ?`, id)
	return err
}

// DeleteUserSessionByPrefix 按会话短标识（令牌哈希前 16 位）删除账号的某个会话。
func (s *Store) DeleteUserSessionByPrefix(ctx context.Context, userID int64, prefix string) error {
	if len(prefix) != 16 {
		return ErrNotFound
	}
	return s.execAffected(ctx, `DELETE FROM sessions WHERE user_id = ? AND substr(id, 1, 16) = ?`, userID, prefix)
}

// DeleteUserSessions 删除账号除 keepID 以外的全部会话（keepID 为空则全部删除）。
func (s *Store) DeleteUserSessions(ctx context.Context, userID int64, keepID string) error {
	_, err := s.Exec(ctx, `DELETE FROM sessions WHERE user_id = ? AND id <> ?`, userID, keepID)
	return err
}

// DeleteExpiredSessions 删除已过期或闲置超时的会话。
func (s *Store) DeleteExpiredSessions(ctx context.Context, now time.Time, idle, pendingIdle time.Duration) error {
	n := ms(now)
	_, err := s.Exec(ctx, `DELETE FROM sessions WHERE expires_at < ? OR (stage = 'done' AND last_seen_at < ?) OR (stage <> 'done' AND last_seen_at < ?)`,
		n, n-idle.Milliseconds(), n-pendingIdle.Milliseconds())
	return err
}

// DeviceToken 是远程客户端的设备令牌（令牌明文只在客户端，服务器存哈希）。
type DeviceToken struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"user_id"`
	TokenHash string    `json:"-"`
	Name      string    `json:"name"`
	Platform  string    `json:"platform"`
	Version   string    `json:"version"`
	Created   time.Time `json:"created"`
	LastUsed  time.Time `json:"last_used"`
	LastIP    string    `json:"last_ip"`
	UA        string    `json:"ua"`
	ReauthAt  time.Time `json:"-"`
	Revoked   time.Time `json:"revoked,omitzero"`
}

const deviceCols = `id, user_id, token_hash, name, platform, version, created_at, last_used_at, last_ip, ua, reauth_at, revoked_at`

func scanDevice(sc scanner) (*DeviceToken, error) {
	var d DeviceToken
	var c, l, r, rv int64
	if err := sc.Scan(&d.ID, &d.UserID, &d.TokenHash, &d.Name, &d.Platform, &d.Version, &c, &l, &d.LastIP, &d.UA, &r, &rv); err != nil {
		return nil, mapErr(err)
	}
	d.Created, d.LastUsed, d.ReauthAt, d.Revoked = tm(c), tm(l), tm(r), tm(rv)
	return &d, nil
}

// CreateDeviceToken 新建设备令牌记录。
func (s *Store) CreateDeviceToken(ctx context.Context, d *DeviceToken) error {
	res, err := s.Exec(ctx, `INSERT INTO device_tokens (user_id, token_hash, name, platform, version, created_at, last_used_at, last_ip, ua, reauth_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, d.UserID, d.TokenHash, d.Name, d.Platform, d.Version, ms(d.Created), ms(d.LastUsed), d.LastIP, d.UA, ms(d.ReauthAt))
	if err != nil {
		return err
	}
	d.ID, _ = res.LastInsertId()
	return nil
}

// DeviceTokenByHash 按令牌哈希读设备令牌。
func (s *Store) DeviceTokenByHash(ctx context.Context, hash string) (*DeviceToken, error) {
	return scanDevice(s.W.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM device_tokens WHERE token_hash = ?`, hash))
}

// ListDeviceTokens 列出账号未吊销的设备令牌。
func (s *Store) ListDeviceTokens(ctx context.Context, userID int64) ([]*DeviceToken, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+deviceCols+` FROM device_tokens WHERE user_id = ? AND revoked_at = 0 ORDER BY last_used_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*DeviceToken
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// TouchDeviceToken 更新最后使用时间与地址。
func (s *Store) TouchDeviceToken(ctx context.Context, id int64, at time.Time, ip string) error {
	_, err := s.Exec(ctx, `UPDATE device_tokens SET last_used_at = ?, last_ip = ? WHERE id = ?`, ms(at), ip, id)
	return err
}

// SetDeviceReauth 记录设备令牌重新验证身份的时间。
func (s *Store) SetDeviceReauth(ctx context.Context, id int64, at time.Time) error {
	return s.execAffected(ctx, `UPDATE device_tokens SET reauth_at = ? WHERE id = ?`, ms(at), id)
}

// RevokeDeviceToken 吊销账号的某个设备令牌。
func (s *Store) RevokeDeviceToken(ctx context.Context, userID, id int64) error {
	return s.execAffected(ctx, `UPDATE device_tokens SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at = 0`, ms(s.now()), id, userID)
}

// RevokeUserDeviceTokens 吊销账号除 keepID 以外的全部设备令牌（keepID 为 0 则全部吊销）。
func (s *Store) RevokeUserDeviceTokens(ctx context.Context, userID, keepID int64) error {
	_, err := s.Exec(ctx, `UPDATE device_tokens SET revoked_at = ? WHERE user_id = ? AND id <> ? AND revoked_at = 0`, ms(s.now()), userID, keepID)
	return err
}

// DeleteStaleDeviceTokens 删除已吊销或闲置超过 idle 的设备令牌记录。
func (s *Store) DeleteStaleDeviceTokens(ctx context.Context, now time.Time, idle time.Duration) error {
	_, err := s.Exec(ctx, `DELETE FROM device_tokens WHERE (revoked_at > 0 AND revoked_at < ?) OR last_used_at < ?`,
		ms(now)-int64(7*24*time.Hour/time.Millisecond), ms(now)-idle.Milliseconds())
	return err
}
