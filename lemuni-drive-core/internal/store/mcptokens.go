package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// MCPToken 是一个 MCP 令牌（个人访问令牌 kind=pat）或一次 OAuth 授权（kind=oauth）。
// Scope 为 engine.TokenScope 的 JSON（由 tokens 包解析校验，本包不解释）。
type MCPToken struct {
	ID         int64     `json:"id"`
	UserID     int64     `json:"user_id"` // 0 = 本机所有者
	Kind       string    `json:"kind"`
	ClientID   string    `json:"client_id,omitempty"`
	Name       string    `json:"name"`
	Note       string    `json:"note,omitempty"`
	TokenHash  string    `json:"-"`
	TokenHint  string    `json:"token_hint,omitempty"`
	Scope      string    `json:"-"`
	Expires    time.Time `json:"expires,omitzero"` // 零值 = 永不过期
	Created    time.Time `json:"created"`
	LastUsed   time.Time `json:"last_used,omitzero"`
	LastUsedIP string    `json:"last_used_ip,omitempty"`
	Revoked    time.Time `json:"revoked,omitzero"`
}

const mcpCols = `id, user_id, kind, client_id, name, note, token_hash, token_hint, scope, expires_at, created_at, last_used_at, last_used_ip, revoked_at`

func scanMCP(sc scanner) (*MCPToken, error) {
	var t MCPToken
	var uid sql.NullInt64
	var e, c, l, r int64
	if err := sc.Scan(&t.ID, &uid, &t.Kind, &t.ClientID, &t.Name, &t.Note, &t.TokenHash, &t.TokenHint, &t.Scope, &e, &c, &l, &t.LastUsedIP, &r); err != nil {
		return nil, mapErr(err)
	}
	t.UserID = idOf(uid)
	t.Expires, t.Created, t.LastUsed, t.Revoked = tm(e), tm(c), tm(l), tm(r)
	return &t, nil
}

// CreateMCPToken 新建令牌记录。
func (s *Store) CreateMCPToken(ctx context.Context, t *MCPToken) error {
	if t.Kind == "" {
		t.Kind = "pat"
	}
	if t.Scope == "" {
		t.Scope = "{}"
	}
	if t.Created.IsZero() {
		t.Created = s.now()
	}
	res, err := s.Exec(ctx, `INSERT INTO mcp_tokens (user_id, kind, client_id, name, note, token_hash, token_hint, scope, expires_at, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, nullID(t.UserID), t.Kind, t.ClientID, t.Name, t.Note, t.TokenHash, t.TokenHint, t.Scope, ms(t.Expires), ms(t.Created))
	if err != nil {
		return err
	}
	t.ID, _ = res.LastInsertId()
	return nil
}

// MCPTokenByID 按 ID 读令牌。
func (s *Store) MCPTokenByID(ctx context.Context, id int64) (*MCPToken, error) {
	return scanMCP(s.W.QueryRowContext(ctx, `SELECT `+mcpCols+` FROM mcp_tokens WHERE id = ?`, id))
}

// MCPTokenByHash 按令牌哈希读个人访问令牌。
func (s *Store) MCPTokenByHash(ctx context.Context, hash string) (*MCPToken, error) {
	if hash == "" {
		return nil, ErrNotFound
	}
	return scanMCP(s.W.QueryRowContext(ctx, `SELECT `+mcpCols+` FROM mcp_tokens WHERE token_hash = ?`, hash))
}

// ListMCPTokens 列出账号未吊销的令牌（userID 为 0 表示本机所有者）；all 为真时列出全部账号的。
func (s *Store) ListMCPTokens(ctx context.Context, userID int64, all bool) ([]*MCPToken, error) {
	q := `SELECT ` + mcpCols + ` FROM mcp_tokens WHERE revoked_at = 0`
	var args []any
	if !all {
		c, a := whereUser("user_id", userID)
		q += " AND " + c
		args = a
	}
	rows, err := s.R.QueryContext(ctx, q+` ORDER BY id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*MCPToken
	for rows.Next() {
		t, err := scanMCP(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// TouchMCPToken 更新最后使用时间与地址。
func (s *Store) TouchMCPToken(ctx context.Context, id int64, at time.Time, ip string) error {
	_, err := s.Exec(ctx, `UPDATE mcp_tokens SET last_used_at = ?, last_used_ip = ? WHERE id = ?`, ms(at), ip, id)
	return err
}

// UpdateMCPToken 修改名称、备注与授权范围（scope 为空表示不改）。
func (s *Store) UpdateMCPToken(ctx context.Context, id int64, name, note *string, scope string) error {
	var sets []string
	var args []any
	if name != nil {
		sets, args = append(sets, "name = ?"), append(args, *name)
	}
	if note != nil {
		sets, args = append(sets, "note = ?"), append(args, *note)
	}
	if scope != "" {
		sets, args = append(sets, "scope = ?"), append(args, scope)
	}
	if len(sets) == 0 {
		return nil
	}
	args = append(args, id)
	return s.execAffected(ctx, `UPDATE mcp_tokens SET `+strings.Join(sets, ", ")+` WHERE id = ? AND revoked_at = 0`, args...)
}

// RevokeMCPToken 吊销令牌（同时吊销由它衍生的 OAuth 令牌）。userID 为 -1 时不检查归属（管理员操作）。
func (s *Store) RevokeMCPToken(ctx context.Context, userID, id int64) error {
	now := ms(s.now())
	return s.Tx(ctx, func(tx *sql.Tx) error {
		q := `UPDATE mcp_tokens SET revoked_at = ? WHERE id = ? AND revoked_at = 0`
		args := []any{now, id}
		if userID >= 0 {
			c, a := whereUser("user_id", userID)
			q += " AND " + c
			args = append(args, a...)
		}
		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `UPDATE oauth_tokens SET revoked_at = ? WHERE grant_id = ? AND revoked_at = 0`, now, id)
		return err
	})
}

// RevokeUserMCPTokens 吊销账号的全部令牌（停用账号、改密码时）。userID 为 0 表示本机所有者。
func (s *Store) RevokeUserMCPTokens(ctx context.Context, userID int64) error {
	now := ms(s.now())
	c, a := whereUser("user_id", userID)
	return s.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE oauth_tokens SET revoked_at = ? WHERE revoked_at = 0 AND grant_id IN (SELECT id FROM mcp_tokens WHERE `+c+`)`,
			append([]any{now}, a...)...); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE mcp_tokens SET revoked_at = ? WHERE revoked_at = 0 AND `+c, append([]any{now}, a...)...)
		return err
	})
}

// ---------- OAuth ----------

// OAuthClient 是动态注册的 OAuth 客户端。
type OAuthClient struct {
	ID           string    `json:"client_id"`
	Name         string    `json:"client_name"`
	RedirectURIs string    `json:"-"` // JSON 数组
	Data         string    `json:"-"` // JSON
	Created      time.Time `json:"created"`
}

// CreateOAuthClient 新建客户端。
func (s *Store) CreateOAuthClient(ctx context.Context, c *OAuthClient) error {
	if c.Created.IsZero() {
		c.Created = s.now()
	}
	_, err := s.Exec(ctx, `INSERT INTO oauth_clients (id, name, redirect_uris, data, created_at) VALUES (?,?,?,?,?)`,
		c.ID, c.Name, c.RedirectURIs, c.Data, ms(c.Created))
	return err
}

// CountOAuthClients 返回已注册的客户端数量（注册接口据此限制总数）。
func (s *Store) CountOAuthClients(ctx context.Context) (int, error) {
	var n int
	err := s.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_clients`).Scan(&n)
	return n, err
}

// OAuthClientByID 读客户端。
func (s *Store) OAuthClientByID(ctx context.Context, id string) (*OAuthClient, error) {
	var c OAuthClient
	var cr int64
	err := s.W.QueryRowContext(ctx, `SELECT id, name, redirect_uris, data, created_at FROM oauth_clients WHERE id = ?`, id).
		Scan(&c.ID, &c.Name, &c.RedirectURIs, &c.Data, &cr)
	if err != nil {
		return nil, mapErr(err)
	}
	c.Created = tm(cr)
	return &c, nil
}

// OAuthCode 是授权码（ID 为授权码的 SHA-256）。
type OAuthCode struct {
	ID       string
	ClientID string
	UserID   int64
	Data     string
	Expires  time.Time
}

// CreateOAuthCode 保存授权码。
func (s *Store) CreateOAuthCode(ctx context.Context, c *OAuthCode) error {
	_, err := s.Exec(ctx, `INSERT INTO oauth_codes (id, client_id, user_id, data, expires_at) VALUES (?,?,?,?,?)`,
		c.ID, c.ClientID, nullID(c.UserID), c.Data, ms(c.Expires))
	return err
}

// TakeOAuthCode 原子地取出并删除授权码（只能用一次）；不存在或已被用过返回 ErrNotFound。
func (s *Store) TakeOAuthCode(ctx context.Context, id string) (*OAuthCode, error) {
	var c OAuthCode
	err := s.Tx(ctx, func(tx *sql.Tx) error {
		var uid sql.NullInt64
		var e int64
		if err := tx.QueryRowContext(ctx, `SELECT id, client_id, user_id, data, expires_at FROM oauth_codes WHERE id = ?`, id).
			Scan(&c.ID, &c.ClientID, &uid, &c.Data, &e); err != nil {
			return err
		}
		c.UserID, c.Expires = idOf(uid), tm(e)
		_, err := tx.ExecContext(ctx, `DELETE FROM oauth_codes WHERE id = ?`, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// OAuthToken 是 OAuth 访问令牌或刷新令牌（ID 为令牌的 SHA-256）。GrantID 指向 mcp_tokens（kind=oauth）。
type OAuthToken struct {
	ID       string
	Kind     string // access | refresh
	ClientID string
	UserID   int64
	GrantID  int64
	Family   string
	CodeID   string
	Expires  time.Time
	Created  time.Time
	Revoked  time.Time
}

// CreateOAuthToken 保存令牌。
func (s *Store) CreateOAuthToken(ctx context.Context, t *OAuthToken) error {
	if t.Created.IsZero() {
		t.Created = s.now()
	}
	_, err := s.Exec(ctx, `INSERT INTO oauth_tokens (id, kind, client_id, user_id, grant_id, family, code_id, expires_at, created_at)
		VALUES (?,?,?,?,?,?,?,?,?)`, t.ID, t.Kind, t.ClientID, nullID(t.UserID), t.GrantID, t.Family, t.CodeID, ms(t.Expires), ms(t.Created))
	return err
}

// OAuthTokenByID 按令牌哈希读令牌。
func (s *Store) OAuthTokenByID(ctx context.Context, id string) (*OAuthToken, error) {
	var t OAuthToken
	var uid sql.NullInt64
	var e, c, r int64
	err := s.W.QueryRowContext(ctx, `SELECT id, kind, client_id, user_id, grant_id, family, code_id, expires_at, created_at, revoked_at
		FROM oauth_tokens WHERE id = ?`, id).Scan(&t.ID, &t.Kind, &t.ClientID, &uid, &t.GrantID, &t.Family, &t.CodeID, &e, &c, &r)
	if err != nil {
		return nil, mapErr(err)
	}
	t.UserID, t.Expires, t.Created, t.Revoked = idOf(uid), tm(e), tm(c), tm(r)
	return &t, nil
}

// RevokeOAuthToken 吊销单个令牌；已吊销时返回 ErrNotFound（刷新令牌只能用一次）。
func (s *Store) RevokeOAuthToken(ctx context.Context, id string) error {
	return s.execAffected(ctx, `UPDATE oauth_tokens SET revoked_at = ? WHERE id = ? AND revoked_at = 0`, ms(s.now()), id)
}

// RevokeOAuthFamily 吊销同一授权链的全部令牌（刷新令牌重放时）。
func (s *Store) RevokeOAuthFamily(ctx context.Context, family string) error {
	_, err := s.Exec(ctx, `UPDATE oauth_tokens SET revoked_at = ? WHERE family = ? AND revoked_at = 0`, ms(s.now()), family)
	return err
}

// RevokeOAuthByCode 吊销由某授权码衍生的全部令牌链（授权码重放时）。
func (s *Store) RevokeOAuthByCode(ctx context.Context, codeID string) error {
	_, err := s.Exec(ctx, `UPDATE oauth_tokens SET revoked_at = ? WHERE revoked_at = 0 AND family IN (SELECT DISTINCT family FROM oauth_tokens WHERE code_id = ?)`,
		ms(s.now()), codeID)
	return err
}

// UnusedOAuthClientTTL 是动态注册后从没完成过授权的客户端的保留时间（注册接口公开，防止垃圾注册堆积）。
const UnusedOAuthClientTTL = 7 * 24 * time.Hour

// CleanupOAuth 清理过期授权码、过期一天以上的令牌，以及注册 7 天仍没有任何授权的客户端。
func (s *Store) CleanupOAuth(ctx context.Context, now time.Time) error {
	n := ms(now)
	if _, err := s.Exec(ctx, `DELETE FROM oauth_codes WHERE expires_at < ?`, n); err != nil {
		return err
	}
	if _, err := s.Exec(ctx, `DELETE FROM oauth_tokens WHERE expires_at < ?`, n-int64(24*time.Hour/time.Millisecond)); err != nil {
		return err
	}
	_, err := s.Exec(ctx, `DELETE FROM oauth_clients WHERE created_at < ?
		AND id NOT IN (SELECT client_id FROM mcp_tokens WHERE kind = 'oauth')
		AND id NOT IN (SELECT client_id FROM oauth_codes)`, n-int64(UnusedOAuthClientTTL/time.Millisecond))
	return err
}
