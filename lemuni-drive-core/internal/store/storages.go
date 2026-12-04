package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
)

// Storage 是一个存储实例。Config 是非密钥字段（明文保存）；Secrets 是密钥字段的明文（数据库里逐个加密）。
// 哪些字段是密钥由驱动的 vfs.Field.Secret 决定，由引擎拆分后传入。
type Storage struct {
	ID        int64             `json:"id"`
	Name      string            `json:"name"`
	Driver    string            `json:"driver"`
	Config    map[string]any    `json:"config"`
	Secrets   map[string]string `json:"-"`
	OwnerID   int64             `json:"owner_id"`  // 0 = 本机所有者
	RemoteID  int64             `json:"remote_id"` // 0 = 本机存储
	ReadOnly  bool              `json:"read_only"`
	HiddenAI  bool              `json:"hidden_from_ai"`
	Disabled  bool              `json:"disabled"`
	Status    string            `json:"status"`
	StatusMsg string            `json:"status_message,omitempty"`
	Options   map[string]any    `json:"options,omitempty"`
	Sort      int               `json:"sort"`
	Created   time.Time         `json:"created"`
	Updated   time.Time         `json:"updated"`
}

func secretAAD(id int64, key string) string { return crypt.AADInt("storages", id, "secrets:"+key) }

const storageCols = `id, name, driver, config, secrets, owner_id, remote_id, read_only, hidden_ai, disabled, status, status_msg, options, sort, created_at, updated_at`

func (s *Store) scanStorage(sc scanner) (*Storage, error) {
	var x Storage
	var cfg, sec, opt string
	var owner, remote sql.NullInt64
	var c, u int64
	if err := sc.Scan(&x.ID, &x.Name, &x.Driver, &cfg, &sec, &owner, &remote, &x.ReadOnly, &x.HiddenAI, &x.Disabled,
		&x.Status, &x.StatusMsg, &opt, &x.Sort, &c, &u); err != nil {
		return nil, mapErr(err)
	}
	x.OwnerID, x.RemoteID, x.Created, x.Updated = idOf(owner), idOf(remote), tm(c), tm(u)
	x.Config = map[string]any{}
	_ = json.Unmarshal([]byte(cfg), &x.Config)
	x.Options = map[string]any{}
	_ = json.Unmarshal([]byte(opt), &x.Options)
	sealed := map[string]string{}
	_ = json.Unmarshal([]byte(sec), &sealed)
	x.Secrets = make(map[string]string, len(sealed))
	for k, v := range sealed {
		p, err := s.box.Open(v, secretAAD(x.ID, k))
		if err != nil {
			return nil, fmt.Errorf("存储 %s 的密钥字段 %s：%w", x.Name, k, err)
		}
		x.Secrets[k] = p
	}
	return &x, nil
}

func (s *Store) sealSecrets(id int64, secrets map[string]string) string {
	out := make(map[string]string, len(secrets))
	for k, v := range secrets {
		if v == "" {
			continue
		}
		out[k] = s.box.Seal(v, secretAAD(id, k))
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func jsonOf(v any) string {
	if v == nil {
		return "{}"
	}
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return "{}"
	}
	return string(b)
}

// CreateStorage 新建存储；名字冲突（含与远程服务器重名）返回 ErrDuplicate。
func (s *Store) CreateStorage(ctx context.Context, x *Storage) error {
	now := s.now()
	x.Created, x.Updated = now, now
	if x.Status == "" {
		x.Status = "ok"
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO storages (name, driver, config, owner_id, remote_id, read_only, hidden_ai, disabled, status, status_msg, options, sort, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, x.Name, x.Driver, jsonOf(x.Config), nullID(x.OwnerID), nullID(x.RemoteID),
			x.ReadOnly, x.HiddenAI, x.Disabled, x.Status, x.StatusMsg, jsonOf(x.Options), x.Sort, ms(now), ms(now))
		if err != nil {
			return err
		}
		x.ID, _ = res.LastInsertId()
		_, err = tx.ExecContext(ctx, `UPDATE storages SET secrets = ? WHERE id = ?`, s.sealSecrets(x.ID, x.Secrets), x.ID)
		return err
	})
}

// StorageByID 按 ID 读存储（含解密后的密钥字段）。
func (s *Store) StorageByID(ctx context.Context, id int64) (*Storage, error) {
	return s.scanStorage(s.W.QueryRowContext(ctx, `SELECT `+storageCols+` FROM storages WHERE id = ?`, id))
}

// StorageByName 按名字读本机存储（不区分大小写）。
func (s *Store) StorageByName(ctx context.Context, name string) (*Storage, error) {
	return s.scanStorage(s.W.QueryRowContext(ctx, `SELECT `+storageCols+` FROM storages WHERE remote_id IS NULL AND name = ? COLLATE NOCASE`, name))
}

// StorageFilter 是存储列表条件。
type StorageFilter struct {
	// OwnerID 非 nil 时只列出该账号的存储（0 = 本机所有者）。
	OwnerID *int64
	// RemoteID 非 nil 时只列出该远程服务器的存储（0 = 只列本机存储）。
	RemoteID *int64
}

// ListStorages 列出存储（按 sort、名字）。
func (s *Store) ListStorages(ctx context.Context, f StorageFilter) ([]*Storage, error) {
	var conds []string
	var args []any
	if f.OwnerID != nil {
		c, a := whereUser("owner_id", *f.OwnerID)
		conds, args = append(conds, c), append(args, a...)
	}
	if f.RemoteID != nil {
		if *f.RemoteID == 0 {
			conds = append(conds, "remote_id IS NULL")
		} else {
			conds, args = append(conds, "remote_id = ?"), append(args, *f.RemoteID)
		}
	}
	q := `SELECT ` + storageCols + ` FROM storages`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	rows, err := s.R.QueryContext(ctx, q+` ORDER BY sort, name COLLATE NOCASE`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Storage
	for rows.Next() {
		x, err := s.scanStorage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// UpdateStorage 整体覆盖存储的可变字段（名字、配置、密钥、开关、状态、选项、排序）。驱动、归属、远程来源不可改。
func (s *Store) UpdateStorage(ctx context.Context, x *Storage) error {
	x.Updated = s.now()
	return s.execAffected(ctx, `UPDATE storages SET name = ?, config = ?, secrets = ?, read_only = ?, hidden_ai = ?, disabled = ?,
		status = ?, status_msg = ?, options = ?, sort = ?, updated_at = ? WHERE id = ?`,
		x.Name, jsonOf(x.Config), s.sealSecrets(x.ID, x.Secrets), x.ReadOnly, x.HiddenAI, x.Disabled, x.Status, x.StatusMsg,
		jsonOf(x.Options), x.Sort, ms(x.Updated), x.ID)
}

// MergeStorageConfig 在一个事务里把 changed 合并进存储配置：secretKeys 里的键写进加密字段，其余写进明文配置。
// 用于驱动刷新令牌 / Cookie 后回写（vfs.Deps.SaveConfig），避免与界面上的修改互相覆盖。
func (s *Store) MergeStorageConfig(ctx context.Context, id int64, changed map[string]any, secretKeys map[string]bool) error {
	return s.Tx(ctx, func(tx *sql.Tx) error {
		x, err := s.scanStorage(tx.QueryRowContext(ctx, `SELECT `+storageCols+` FROM storages WHERE id = ?`, id))
		if err != nil {
			return err
		}
		for k, v := range changed {
			if secretKeys[k] {
				str, _ := v.(string)
				if str == "" {
					delete(x.Secrets, k)
				} else {
					x.Secrets[k] = str
				}
				delete(x.Config, k)
				continue
			}
			if v == nil {
				delete(x.Config, k)
			} else {
				x.Config[k] = v
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE storages SET config = ?, secrets = ?, updated_at = ? WHERE id = ?`,
			jsonOf(x.Config), s.sealSecrets(id, x.Secrets), ms(s.now()), id)
		return err
	})
}

// SetStorageStatus 更新存储状态（ok / auth_expired / error / disabled）。
func (s *Store) SetStorageStatus(ctx context.Context, id int64, status, msg string) error {
	return s.execAffected(ctx, `UPDATE storages SET status = ?, status_msg = ?, updated_at = ? WHERE id = ?`, status, msg, ms(s.now()), id)
}

// DeleteStorage 删除存储（授权、回收站记录、进行中的交互授权级联删除）。
func (s *Store) DeleteStorage(ctx context.Context, id int64) error {
	return s.execAffected(ctx, `DELETE FROM storages WHERE id = ?`, id)
}

// NameTaken 判断名字在根命名空间是否已被本机存储或远程服务器占用（不区分大小写）。
func (s *Store) NameTaken(ctx context.Context, name string) (bool, error) {
	var n int
	err := s.W.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM storages WHERE remote_id IS NULL AND name = ?1 COLLATE NOCASE)
		+ (SELECT count(*) FROM remotes WHERE name = ?1 COLLATE NOCASE)`, name).Scan(&n)
	return n > 0, err
}

// ---------- 授权 ----------

// Grant 是账号对某个存储（可限定子目录）的授权。Path 相对存储根，"/" 表示整个存储；Perm 为 read/write/delete/manage。
type Grant struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"user_id"`
	StorageID int64     `json:"storage_id"`
	Path      string    `json:"path"`
	Perm      string    `json:"perm"`
	Created   time.Time `json:"created"`
}

// ListGrants 列出账号的全部授权。
func (s *Store) ListGrants(ctx context.Context, userID int64) ([]Grant, error) {
	return s.queryGrants(ctx, `WHERE user_id = ?`, userID)
}

// ListStorageGrants 列出某存储上的全部授权。
func (s *Store) ListStorageGrants(ctx context.Context, storageID int64) ([]Grant, error) {
	return s.queryGrants(ctx, `WHERE storage_id = ?`, storageID)
}

func (s *Store) queryGrants(ctx context.Context, where string, arg any) ([]Grant, error) {
	rows, err := s.W.QueryContext(ctx, `SELECT id, user_id, storage_id, path, perm, created_at FROM grants `+where+` ORDER BY storage_id, path`, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		var g Grant
		var c int64
		if err := rows.Scan(&g.ID, &g.UserID, &g.StorageID, &g.Path, &g.Perm, &c); err != nil {
			return nil, err
		}
		g.Created = tm(c)
		out = append(out, g)
	}
	return out, rows.Err()
}

// ReplaceGrants 用 grants 整体替换账号的授权（PUT /admin/users/{id}/grants）。
func (s *Store) ReplaceGrants(ctx context.Context, userID int64, grants []Grant) error {
	now := ms(s.now())
	return s.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM grants WHERE user_id = ?`, userID); err != nil {
			return err
		}
		for _, g := range grants {
			p := g.Path
			if p == "" {
				p = "/"
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO grants (user_id, storage_id, path, perm, created_at) VALUES (?,?,?,?,?)
				ON CONFLICT(user_id, storage_id, path) DO UPDATE SET perm = excluded.perm`, userID, g.StorageID, p, g.Perm, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---------- 远程服务器 ----------

// Remote 是一个远程 LemuniDrive 服务器。DeviceToken 为明文（数据库里加密）。
type Remote struct {
	ID            int64     `json:"id"`
	Name          string    `json:"name"`
	URL           string    `json:"url"`
	Username      string    `json:"username"`
	DeviceToken   string    `json:"-"`
	Status        string    `json:"status"`
	StatusMsg     string    `json:"status_message,omitempty"`
	ServerVersion string    `json:"server_version,omitempty"`
	IsAdmin       bool      `json:"is_admin"`
	LastSync      time.Time `json:"last_sync,omitzero"`
	Created       time.Time `json:"created"`
	Updated       time.Time `json:"updated"`
}

const remoteCols = `id, name, url, username, device_token, status, status_msg, server_version, is_admin, last_sync_at, created_at, updated_at`

func (s *Store) scanRemote(sc scanner) (*Remote, error) {
	var r Remote
	var tok string
	var l, c, u int64
	if err := sc.Scan(&r.ID, &r.Name, &r.URL, &r.Username, &tok, &r.Status, &r.StatusMsg, &r.ServerVersion, &r.IsAdmin, &l, &c, &u); err != nil {
		return nil, mapErr(err)
	}
	p, err := s.box.Open(tok, crypt.AADInt("remotes", r.ID, "device_token"))
	if err != nil {
		return nil, err
	}
	r.DeviceToken, r.LastSync, r.Created, r.Updated = p, tm(l), tm(c), tm(u)
	return &r, nil
}

// CreateRemote 新建远程服务器；名字与本机存储或其他服务器重名时返回 ErrDuplicate。
func (s *Store) CreateRemote(ctx context.Context, r *Remote) error {
	now := s.now()
	r.Created, r.Updated = now, now
	if r.Status == "" {
		r.Status = "ok"
	}
	return s.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO remotes (name, url, username, status, status_msg, server_version, is_admin, last_sync_at, created_at, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?)`, r.Name, r.URL, r.Username, r.Status, r.StatusMsg, r.ServerVersion, r.IsAdmin, ms(r.LastSync), ms(now), ms(now))
		if err != nil {
			return err
		}
		r.ID, _ = res.LastInsertId()
		_, err = tx.ExecContext(ctx, `UPDATE remotes SET device_token = ? WHERE id = ?`,
			s.box.Seal(r.DeviceToken, crypt.AADInt("remotes", r.ID, "device_token")), r.ID)
		return err
	})
}

// RemoteByID 按 ID 读远程服务器。
func (s *Store) RemoteByID(ctx context.Context, id int64) (*Remote, error) {
	return s.scanRemote(s.W.QueryRowContext(ctx, `SELECT `+remoteCols+` FROM remotes WHERE id = ?`, id))
}

// RemoteByName 按名字读远程服务器。
func (s *Store) RemoteByName(ctx context.Context, name string) (*Remote, error) {
	return s.scanRemote(s.W.QueryRowContext(ctx, `SELECT `+remoteCols+` FROM remotes WHERE name = ? COLLATE NOCASE`, name))
}

// ListRemotes 列出全部远程服务器。
func (s *Store) ListRemotes(ctx context.Context) ([]*Remote, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+remoteCols+` FROM remotes ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Remote
	for rows.Next() {
		r, err := s.scanRemote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateRemote 覆盖远程服务器的可变字段。
func (s *Store) UpdateRemote(ctx context.Context, r *Remote) error {
	r.Updated = s.now()
	return s.execAffected(ctx, `UPDATE remotes SET name = ?, url = ?, username = ?, device_token = ?, status = ?, status_msg = ?,
		server_version = ?, is_admin = ?, last_sync_at = ?, updated_at = ? WHERE id = ?`,
		r.Name, r.URL, r.Username, s.box.Seal(r.DeviceToken, crypt.AADInt("remotes", r.ID, "device_token")), r.Status, r.StatusMsg,
		r.ServerVersion, r.IsAdmin, ms(r.LastSync), ms(r.Updated), r.ID)
}

// DeleteRemote 删除远程服务器（其下的存储记录级联删除）。
func (s *Store) DeleteRemote(ctx context.Context, id int64) error {
	return s.execAffected(ctx, `DELETE FROM remotes WHERE id = ?`, id)
}
