// Package store 是 LemuniDrive 的元数据库：数据目录里的一个 SQLite 文件（modernc.org/sqlite，纯 Go，WAL 模式）。
//
// 迁移脚本放在 migrations/ 下，文件名以版本号开头（0001_xxx.sql），按版本号升序执行，已执行的记在 schema_migrations。
// 发布后的迁移脚本不再修改，改表结构只能追加新版本。
//
// 本包提供各表的类型化存取函数，给引擎、接口层与各模块使用；加密列（标注「加密」）由本包用 crypt.Box 统一加解密，
// 结构体里拿到的都是明文，数据库里永远是密文（附加数据 = 表名 + 记录 ID + 列名）。
// 时间列存 Unix 毫秒，结构体里是 time.Time（零值表示没有）。
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Store 是元数据库。
type Store struct {
	// W 是写连接（只有一条，写操作在连接层面串行）。事务里不要再调用 Store 的其他写方法（会等同一条连接而死锁），
	// 用传入的 *sql.Tx。
	W *sql.DB
	// R 是只读连接池。
	R    *sql.DB
	box  *crypt.Box
	path string
	now  func() time.Time
}

// 通用错误。
var (
	// ErrNotFound 记录不存在。
	ErrNotFound = errors.New("记录不存在")
	// ErrDuplicate 违反唯一约束（重名等）。
	ErrDuplicate = errors.New("已存在同名记录")
	// ErrInUse 记录仍被引用，不能删除（例如账号名下还有存储）。
	ErrInUse = errors.New("记录仍被引用，不能删除")
)

func dsn(path string, readOnly bool) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(15000)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "temp_store(memory)")
	if readOnly {
		q.Add("_pragma", "query_only(1)")
	} else {
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)")
		q.Add("_txlock", "immediate")
	}
	return "file:" + filepath.ToSlash(path) + "?" + q.Encode()
}

// Open 打开（不存在则创建）元数据库并执行迁移。box 用于加密列，不能为 nil。
func Open(ctx context.Context, path string, box *crypt.Box) (*Store, error) {
	if box == nil {
		return nil, errors.New("store: 需要 crypt.Box")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	w, err := sql.Open("sqlite", dsn(path, false))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	w.SetConnMaxIdleTime(0)
	w.SetConnMaxLifetime(0)
	if err := w.PingContext(ctx); err != nil {
		w.Close()
		return nil, fmt.Errorf("打开元数据库失败：%w", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Chmod(path+suffix, 0o600)
	}
	r, err := sql.Open("sqlite", dsn(path, true))
	if err != nil {
		w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(8)
	s := &Store{W: w, R: r, box: box, path: path, now: time.Now}
	if err := s.migrate(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭。
func (s *Store) Close() error {
	var e1, e2 error
	if s.R != nil {
		e1 = s.R.Close()
	}
	if s.W != nil {
		e2 = s.W.Close()
	}
	return errors.Join(e1, e2)
}

// Path 返回数据库文件路径。
func (s *Store) Path() string { return s.path }

// Box 返回字段加密器（其他模块加密自己的数据时使用同一个主密钥）。
func (s *Store) Box() *crypt.Box { return s.box }

// SetClock 替换时钟（测试用）。
func (s *Store) SetClock(now func() time.Time) { s.now = now }

// Now 返回当前时间（受 SetClock 影响）。
func (s *Store) Now() time.Time { return s.now() }

type migration struct {
	version int
	name    string
}

func migrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, err
	}
	var out []migration
	seen := map[int]string{}
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".sql") {
			continue
		}
		i := strings.IndexByte(n, '_')
		if i <= 0 {
			return nil, fmt.Errorf("迁移文件名 %s 必须以版本号开头", n)
		}
		v, err := strconv.Atoi(n[:i])
		if err != nil || v <= 0 {
			return nil, fmt.Errorf("迁移文件名 %s 的版本号不正确", n)
		}
		if prev, dup := seen[v]; dup {
			return nil, fmt.Errorf("迁移版本号重复：%s 与 %s", prev, n)
		}
		seen[v] = n
		out = append(out, migration{version: v, name: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// LatestVersion 返回内置迁移的最新版本号。
func LatestVersion() int {
	ms, err := migrations()
	if err != nil || len(ms) == 0 {
		return 0
	}
	return ms[len(ms)-1].version
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.W.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL)`); err != nil {
		return err
	}
	ms, err := migrations()
	if err != nil {
		return err
	}
	var cur int
	if err := s.W.QueryRowContext(ctx, `SELECT ifnull(max(version), 0) FROM schema_migrations`).Scan(&cur); err != nil {
		return err
	}
	if len(ms) > 0 && cur > ms[len(ms)-1].version {
		return fmt.Errorf("元数据库版本 %d 比本程序支持的 %d 新：请升级 LemuniDrive，不要用旧版本打开新数据", cur, ms[len(ms)-1].version)
	}
	for _, m := range ms {
		if m.version <= cur {
			continue
		}
		b, err := migrationFS.ReadFile("migrations/" + m.name)
		if err != nil {
			return err
		}
		tx, err := s.W.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(b)); err != nil {
			tx.Rollback()
			return fmt.Errorf("执行迁移 %s 失败：%w", m.name, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			m.version, m.name, s.now().UnixMilli()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Version 返回当前数据库已执行到的迁移版本。
func (s *Store) Version(ctx context.Context) (int, error) {
	var v int
	err := s.R.QueryRowContext(ctx, `SELECT ifnull(max(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

// Tx 在写事务里执行 fn；fn 返回错误时回滚。
func (s *Store) Tx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.W.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return mapErr(err)
	}
	return mapErr(tx.Commit())
}

// Exec 执行一条写语句。
func (s *Store) Exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	res, err := s.W.ExecContext(ctx, q, args...)
	return res, mapErr(err)
}

// execAffected 执行写语句并要求至少影响一行，否则返回 ErrNotFound。
func (s *Store) execAffected(ctx context.Context, q string, args ...any) error {
	res, err := s.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// mapErr 把 SQLite 约束错误映射成 ErrDuplicate / ErrInUse。
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "UNIQUE constraint failed"):
		return fmt.Errorf("%w（%v）", ErrDuplicate, err)
	case strings.Contains(msg, "FOREIGN KEY constraint failed"):
		return fmt.Errorf("%w（%v）", ErrInUse, err)
	}
	return err
}

// ---------- 时间与空值的转换 ----------

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func tm(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}

// nullID 把 0 转成 NULL（本机所有者 / 无关联）。
func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func idOf(n sql.NullInt64) int64 {
	if n.Valid {
		return n.Int64
	}
	return 0
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// scanner 是 *sql.Row 与 *sql.Rows 的共同接口。
type scanner interface {
	Scan(dest ...any) error
}

// clampLimit 规范分页大小：默认 100，最大 1000（spec §12.2）。
func clampLimit(n int) int {
	if n <= 0 {
		return 100
	}
	if n > 1000 {
		return 1000
	}
	return n
}

// whereUser 生成按用户筛选的条件：userID 为 0 表示本机所有者（user_id IS NULL）。
func whereUser(col string, userID int64) (string, []any) {
	if userID == 0 {
		return col + " IS NULL", nil
	}
	return col + " = ?", []any{userID}
}
