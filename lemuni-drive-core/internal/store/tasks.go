package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
)

// ---------- 传输任务 ----------

// Task 是一个传输任务的持久化状态。Spec 为 engine.TaskSpec JSON；Checkpoint 为断点信息 JSON（由 transfer 包解释）。
type Task struct {
	ID           string          `json:"id"`
	UserID       int64           `json:"user_id"`
	TokenID      int64           `json:"token_id,omitempty"`
	Source       string          `json:"source"`
	JobID        int64           `json:"job_id,omitempty"`
	Kind         string          `json:"kind"`
	Spec         json.RawMessage `json:"spec"`
	State        string          `json:"state"`
	Error        string          `json:"error,omitempty"`
	FilesTotal   int64           `json:"files_total"`
	FilesDone    int64           `json:"files_done"`
	FilesSkipped int64           `json:"files_skipped"`
	FilesFailed  int64           `json:"files_failed"`
	BytesTotal   int64           `json:"bytes_total"`
	BytesDone    int64           `json:"bytes_done"`
	Failures     []Failure       `json:"failures,omitempty"`
	Checkpoint   json.RawMessage `json:"-"`
	Created      time.Time       `json:"created"`
	Started      time.Time       `json:"started,omitzero"`
	Finished     time.Time       `json:"finished,omitzero"`
	Updated      time.Time       `json:"updated"`
}

const taskCols = `id, user_id, token_id, source, job_id, kind, spec, state, error, files_total, files_done, files_skipped, files_failed,
	bytes_total, bytes_done, failures, checkpoint, created_at, started_at, finished_at, updated_at`

func scanTask(sc scanner) (*Task, error) {
	var t Task
	var uid, jid sql.NullInt64
	var spec, fail, cp string
	var c, st, fi, u int64
	if err := sc.Scan(&t.ID, &uid, &t.TokenID, &t.Source, &jid, &t.Kind, &spec, &t.State, &t.Error, &t.FilesTotal, &t.FilesDone,
		&t.FilesSkipped, &t.FilesFailed, &t.BytesTotal, &t.BytesDone, &fail, &cp, &c, &st, &fi, &u); err != nil {
		return nil, mapErr(err)
	}
	t.UserID, t.JobID = idOf(uid), idOf(jid)
	t.Spec, t.Checkpoint = json.RawMessage(spec), json.RawMessage(cp)
	_ = json.Unmarshal([]byte(fail), &t.Failures)
	t.Created, t.Started, t.Finished, t.Updated = tm(c), tm(st), tm(fi), tm(u)
	return &t, nil
}

// CreateTask 新建任务（ID 由调用方生成，ULID）。
func (s *Store) CreateTask(ctx context.Context, t *Task) error {
	now := s.now()
	if t.Created.IsZero() {
		t.Created = now
	}
	t.Updated = now
	if t.State == "" {
		t.State = "queued"
	}
	if t.Source == "" {
		t.Source = "local"
	}
	_, err := s.Exec(ctx, `INSERT INTO tasks (id, user_id, token_id, source, job_id, kind, spec, state, error, files_total, files_done, files_skipped,
		files_failed, bytes_total, bytes_done, failures, checkpoint, created_at, started_at, finished_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.ID, nullID(t.UserID), t.TokenID, t.Source, nullID(t.JobID), t.Kind,
		rawOr(t.Spec, "{}"), t.State, t.Error, t.FilesTotal, t.FilesDone, t.FilesSkipped, t.FilesFailed, t.BytesTotal, t.BytesDone,
		failuresJSON(t.Failures), rawOr(t.Checkpoint, "{}"), ms(t.Created), ms(t.Started), ms(t.Finished), ms(now))
	return err
}

// TaskByID 读任务。
func (s *Store) TaskByID(ctx context.Context, id string) (*Task, error) {
	return scanTask(s.W.QueryRowContext(ctx, `SELECT `+taskCols+` FROM tasks WHERE id = ?`, id))
}

// SaveTask 覆盖任务的进度、状态与断点信息。
func (s *Store) SaveTask(ctx context.Context, t *Task) error {
	t.Updated = s.now()
	return s.execAffected(ctx, `UPDATE tasks SET state = ?, error = ?, files_total = ?, files_done = ?, files_skipped = ?, files_failed = ?,
		bytes_total = ?, bytes_done = ?, failures = ?, checkpoint = ?, started_at = ?, finished_at = ?, updated_at = ? WHERE id = ?`,
		t.State, t.Error, t.FilesTotal, t.FilesDone, t.FilesSkipped, t.FilesFailed, t.BytesTotal, t.BytesDone, failuresJSON(t.Failures),
		rawOr(t.Checkpoint, "{}"), ms(t.Started), ms(t.Finished), ms(t.Updated), t.ID)
}

// SetTaskState 只改状态（取消、排队），不覆盖进度。
func (s *Store) SetTaskState(ctx context.Context, id, state, errMsg string) error {
	return s.execAffected(ctx, `UPDATE tasks SET state = ?, error = ?, updated_at = ? WHERE id = ?`, state, errMsg, ms(s.now()), id)
}

// TaskFilter 是任务列表条件。
type TaskFilter struct {
	// UserID 非 nil 时只列出该账号的任务（0 = 本机所有者）。
	UserID *int64
	// States 非空时只列出这些状态。
	States []string
	JobID  int64
	// Before 游标：ID 小于它（ULID 按时间排序）。
	Before string
	Limit  int
}

// ListTasks 列出任务（新的在前）。
func (s *Store) ListTasks(ctx context.Context, f TaskFilter) ([]*Task, error) {
	var conds []string
	var args []any
	if f.UserID != nil {
		c, a := whereUser("user_id", *f.UserID)
		conds, args = append(conds, c), append(args, a...)
	}
	if len(f.States) > 0 {
		conds = append(conds, "state IN (?"+strings.Repeat(",?", len(f.States)-1)+")")
		for _, st := range f.States {
			args = append(args, st)
		}
	}
	if f.JobID > 0 {
		conds, args = append(conds, "job_id = ?"), append(args, f.JobID)
	}
	if f.Before != "" {
		conds, args = append(conds, "id < ?"), append(args, f.Before)
	}
	q := `SELECT ` + taskCols + ` FROM tasks`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	rows, err := s.R.QueryContext(ctx, q+` ORDER BY id DESC LIMIT ?`, append(args, clampLimit(f.Limit))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// CountActiveTasks 账号进行中（排队或运行）的任务数（spec §12.5 每用户 16 个）。
func (s *Store) CountActiveTasks(ctx context.Context, userID int64) (int, error) {
	c, a := whereUser("user_id", userID)
	var n int
	err := s.W.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE state IN ('queued','running') AND `+c, a...).Scan(&n)
	return n, err
}

// DeleteFinishedTasks 删除早于 before 结束的已完成 / 失败 / 取消任务。
func (s *Store) DeleteFinishedTasks(ctx context.Context, before time.Time) error {
	_, err := s.Exec(ctx, `DELETE FROM tasks WHERE state IN ('done','failed','canceled') AND finished_at > 0 AND finished_at < ?`, ms(before))
	return err
}

// ---------- 断点续传上传 ----------

// Upload 是一个断点续传上传会话。State 为分片 / 哈希等断点信息 JSON（由接口层解释）。
type Upload struct {
	ID        string          `json:"id"`
	UserID    int64           `json:"user_id"`
	TokenID   int64           `json:"token_id,omitempty"`
	Source    string          `json:"source"`
	Path      string          `json:"path"`
	Size      int64           `json:"size"`
	Received  int64           `json:"received"`
	Conflict  string          `json:"conflict"`
	MIME      string          `json:"mime,omitempty"`
	ModTime   time.Time       `json:"mod_time,omitzero"`
	SpoolPath string          `json:"-"`
	State     json.RawMessage `json:"-"`
	Created   time.Time       `json:"created"`
	Updated   time.Time       `json:"updated"`
	Expires   time.Time       `json:"expires"`
}

const uploadCols = `id, user_id, token_id, source, path, size, received, conflict, mime, mod_time, spool_path, state, created_at, updated_at, expires_at`

func scanUpload(sc scanner) (*Upload, error) {
	var u Upload
	var uid sql.NullInt64
	var st string
	var mt, c, up, e int64
	if err := sc.Scan(&u.ID, &uid, &u.TokenID, &u.Source, &u.Path, &u.Size, &u.Received, &u.Conflict, &u.MIME, &mt, &u.SpoolPath, &st, &c, &up, &e); err != nil {
		return nil, mapErr(err)
	}
	u.UserID, u.State = idOf(uid), json.RawMessage(st)
	u.ModTime, u.Created, u.Updated, u.Expires = tm(mt), tm(c), tm(up), tm(e)
	return &u, nil
}

// CreateUpload 新建上传会话（ID 由调用方生成）。
func (s *Store) CreateUpload(ctx context.Context, u *Upload) error {
	now := s.now()
	u.Created, u.Updated = now, now
	if u.Conflict == "" {
		u.Conflict = "error"
	}
	if u.Source == "" {
		u.Source = "local"
	}
	_, err := s.Exec(ctx, `INSERT INTO uploads (`+uploadCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, u.ID, nullID(u.UserID), u.TokenID, u.Source,
		u.Path, u.Size, u.Received, u.Conflict, u.MIME, ms(u.ModTime), u.SpoolPath, rawOr(u.State, "{}"), ms(now), ms(now), ms(u.Expires))
	return err
}

// UploadByID 读上传会话。
func (s *Store) UploadByID(ctx context.Context, id string) (*Upload, error) {
	return scanUpload(s.W.QueryRowContext(ctx, `SELECT `+uploadCols+` FROM uploads WHERE id = ?`, id))
}

// SaveUploadProgress 更新已接收字节数、断点信息与过期时间。
func (s *Store) SaveUploadProgress(ctx context.Context, id string, received int64, state json.RawMessage, expires time.Time) error {
	return s.execAffected(ctx, `UPDATE uploads SET received = ?, state = ?, expires_at = ?, updated_at = ? WHERE id = ?`,
		received, rawOr(state, "{}"), ms(expires), ms(s.now()), id)
}

// DeleteUpload 删除上传会话。
func (s *Store) DeleteUpload(ctx context.Context, id string) error {
	return s.execAffected(ctx, `DELETE FROM uploads WHERE id = ?`, id)
}

// UploadUsage 统计账号（0 = 本机所有者）未过期的上传会话个数与声明大小合计（断点续传暂存配额，spec §12.5）。
func (s *Store) UploadUsage(ctx context.Context, userID int64, now time.Time) (count int, bytes int64, err error) {
	c, a := whereUser("user_id", userID)
	err = s.W.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(size), 0) FROM uploads WHERE `+c+` AND expires_at >= ?`,
		append(a, ms(now))...).Scan(&count, &bytes)
	return count, bytes, err
}

// ExpiredUploads 列出已过期的上传会话（调用方清理暂存文件后删除记录）。
func (s *Store) ExpiredUploads(ctx context.Context, now time.Time) ([]*Upload, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+uploadCols+` FROM uploads WHERE expires_at < ? LIMIT 1000`, ms(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Upload
	for rows.Next() {
		u, err := scanUpload(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ---------- 回收站 ----------

// TrashItem 是回收站记录。
type TrashItem struct {
	ID          string    `json:"id"`
	StorageID   int64     `json:"storage_id"`
	Path        string    `json:"path"` // 原路径（相对存储根）
	IsDir       bool      `json:"is_dir"`
	Size        int64     `json:"size"`
	Method      string    `json:"method"` // native / move / copy
	Ref         string    `json:"-"`
	DeletedBy   int64     `json:"deleted_by"`
	DeletedName string    `json:"deleted_by_name"`
	TokenID     int64     `json:"token_id,omitempty"`
	Source      string    `json:"source"`
	Deleted     time.Time `json:"deleted_at"`
	Expires     time.Time `json:"expires_at,omitzero"`
}

const trashCols = `id, storage_id, path, is_dir, size, method, ref, deleted_by, deleted_name, token_id, source, deleted_at, expires_at`

func scanTrash(sc scanner) (*TrashItem, error) {
	var t TrashItem
	var by sql.NullInt64
	var d, e int64
	if err := sc.Scan(&t.ID, &t.StorageID, &t.Path, &t.IsDir, &t.Size, &t.Method, &t.Ref, &by, &t.DeletedName, &t.TokenID, &t.Source, &d, &e); err != nil {
		return nil, mapErr(err)
	}
	t.DeletedBy, t.Deleted, t.Expires = idOf(by), tm(d), tm(e)
	return &t, nil
}

// CreateTrash 记录一条回收站条目。
func (s *Store) CreateTrash(ctx context.Context, t *TrashItem) error {
	if t.Deleted.IsZero() {
		t.Deleted = s.now()
	}
	_, err := s.Exec(ctx, `INSERT INTO trash (`+trashCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, t.ID, t.StorageID, t.Path, t.IsDir, t.Size,
		t.Method, t.Ref, nullID(t.DeletedBy), t.DeletedName, t.TokenID, t.Source, ms(t.Deleted), ms(t.Expires))
	return err
}

// TrashByID 读回收站条目。
func (s *Store) TrashByID(ctx context.Context, id string) (*TrashItem, error) {
	return scanTrash(s.W.QueryRowContext(ctx, `SELECT `+trashCols+` FROM trash WHERE id = ?`, id))
}

// ListTrash 列出回收站（新的在前）。storageIDs 为空表示不限；before 为游标（条目 ID）。
func (s *Store) ListTrash(ctx context.Context, storageIDs []int64, before string, limit int) ([]*TrashItem, error) {
	var conds []string
	var args []any
	if len(storageIDs) > 0 {
		conds = append(conds, "storage_id IN (?"+strings.Repeat(",?", len(storageIDs)-1)+")")
		for _, id := range storageIDs {
			args = append(args, id)
		}
	}
	if before != "" {
		conds, args = append(conds, "id < ?"), append(args, before)
	}
	q := `SELECT ` + trashCols + ` FROM trash`
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	rows, err := s.R.QueryContext(ctx, q+` ORDER BY id DESC LIMIT ?`, append(args, clampLimit(limit))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*TrashItem
	for rows.Next() {
		t, err := scanTrash(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteTrash 删除回收站记录。
func (s *Store) DeleteTrash(ctx context.Context, id string) error {
	return s.execAffected(ctx, `DELETE FROM trash WHERE id = ?`, id)
}

// ExpiredTrash 列出已到期的回收站条目（调用方清空后删除记录）。
func (s *Store) ExpiredTrash(ctx context.Context, now time.Time, limit int) ([]*TrashItem, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+trashCols+` FROM trash WHERE expires_at > 0 AND expires_at < ? ORDER BY expires_at LIMIT ?`, ms(now), clampLimit(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*TrashItem
	for rows.Next() {
		t, err := scanTrash(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ---------- 进行中的交互授权 ----------

// PendingAuth 是一次进行中的交互授权。Data 为明文（数据库里加密），一般是 JSON：用户已填的配置、授权中间结果等。
type PendingAuth struct {
	ID        string          `json:"id"`
	UserID    int64           `json:"user_id"`
	TokenID   int64           `json:"token_id,omitempty"`
	StorageID int64           `json:"storage_id,omitempty"`
	Driver    string          `json:"driver"`
	Data      string          `json:"-"`
	Step      json.RawMessage `json:"step"`
	Created   time.Time       `json:"created"`
	Expires   time.Time       `json:"expires"`
}

// SavePendingAuth 新建或覆盖交互授权记录。
func (s *Store) SavePendingAuth(ctx context.Context, p *PendingAuth) error {
	if p.Created.IsZero() {
		p.Created = s.now()
	}
	_, err := s.Exec(ctx, `INSERT INTO auth_sessions_pending (id, user_id, token_id, storage_id, driver, data, step, created_at, expires_at)
		VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET data = excluded.data, step = excluded.step, expires_at = excluded.expires_at`,
		p.ID, nullID(p.UserID), p.TokenID, nullID(p.StorageID), p.Driver, s.box.Seal(p.Data, crypt.AAD("auth_sessions_pending", p.ID, "data")),
		rawOr(p.Step, "{}"), ms(p.Created), ms(p.Expires))
	return err
}

// PendingAuthByID 读交互授权记录；已过期视为不存在。
func (s *Store) PendingAuthByID(ctx context.Context, id string) (*PendingAuth, error) {
	var p PendingAuth
	var uid, sid sql.NullInt64
	var data, step string
	var c, e int64
	err := s.W.QueryRowContext(ctx, `SELECT id, user_id, token_id, storage_id, driver, data, step, created_at, expires_at FROM auth_sessions_pending WHERE id = ?`, id).
		Scan(&p.ID, &uid, &p.TokenID, &sid, &p.Driver, &data, &step, &c, &e)
	if err != nil {
		return nil, mapErr(err)
	}
	p.UserID, p.StorageID, p.Step, p.Created, p.Expires = idOf(uid), idOf(sid), json.RawMessage(step), tm(c), tm(e)
	if !p.Expires.IsZero() && p.Expires.Before(s.now()) {
		return nil, ErrNotFound
	}
	plain, err := s.box.Open(data, crypt.AAD("auth_sessions_pending", p.ID, "data"))
	if err != nil {
		return nil, err
	}
	p.Data = plain
	return &p, nil
}

// DeletePendingAuth 删除交互授权记录。
func (s *Store) DeletePendingAuth(ctx context.Context, id string) error {
	_, err := s.Exec(ctx, `DELETE FROM auth_sessions_pending WHERE id = ?`, id)
	return err
}

// DeleteExpiredPendingAuth 删除已过期的交互授权记录。
func (s *Store) DeleteExpiredPendingAuth(ctx context.Context, now time.Time) error {
	_, err := s.Exec(ctx, `DELETE FROM auth_sessions_pending WHERE expires_at < ?`, ms(now))
	return err
}
