package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// ---------- 挂载 ----------

// Mount 是一个挂载配置。
type Mount struct {
	ID         int64          `json:"id"`
	Name       string         `json:"name"`
	Kind       string         `json:"kind"` // disk / placeholder / webdav
	Source     string         `json:"source"`
	Mountpoint string         `json:"mountpoint"`
	CacheMode  string         `json:"cache_mode"` // off / writes / full
	ReadOnly   bool           `json:"read_only"`
	Enabled    bool           `json:"enabled"`
	Options    map[string]any `json:"options,omitempty"`
	Status     string         `json:"status"`
	StatusMsg  string         `json:"status_message,omitempty"`
	CreatedBy  int64          `json:"created_by"`
	Created    time.Time      `json:"created"`
	Updated    time.Time      `json:"updated"`
}

const mountCols = `id, name, kind, source, mountpoint, cache_mode, read_only, enabled, options, status, status_msg, created_by, created_at, updated_at`

func scanMount(sc scanner) (*Mount, error) {
	var m Mount
	var opt string
	var by sql.NullInt64
	var c, u int64
	if err := sc.Scan(&m.ID, &m.Name, &m.Kind, &m.Source, &m.Mountpoint, &m.CacheMode, &m.ReadOnly, &m.Enabled, &opt,
		&m.Status, &m.StatusMsg, &by, &c, &u); err != nil {
		return nil, mapErr(err)
	}
	m.Options = map[string]any{}
	_ = json.Unmarshal([]byte(opt), &m.Options)
	m.CreatedBy, m.Created, m.Updated = idOf(by), tm(c), tm(u)
	return &m, nil
}

// CreateMount 新建挂载；挂载点重复返回 ErrDuplicate。
func (s *Store) CreateMount(ctx context.Context, m *Mount) error {
	now := s.now()
	m.Created, m.Updated = now, now
	if m.Kind == "" {
		m.Kind = "disk"
	}
	if m.CacheMode == "" {
		m.CacheMode = "full"
	}
	if m.Status == "" {
		m.Status = "stopped"
	}
	res, err := s.Exec(ctx, `INSERT INTO mounts (name, kind, source, mountpoint, cache_mode, read_only, enabled, options, status, status_msg, created_by, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, m.Name, m.Kind, m.Source, m.Mountpoint, m.CacheMode, m.ReadOnly, m.Enabled, jsonOf(m.Options),
		m.Status, m.StatusMsg, nullID(m.CreatedBy), ms(now), ms(now))
	if err != nil {
		return err
	}
	m.ID, _ = res.LastInsertId()
	return nil
}

// MountByID 读挂载。
func (s *Store) MountByID(ctx context.Context, id int64) (*Mount, error) {
	return scanMount(s.W.QueryRowContext(ctx, `SELECT `+mountCols+` FROM mounts WHERE id = ?`, id))
}

// ListMounts 列出全部挂载。
func (s *Store) ListMounts(ctx context.Context) ([]*Mount, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT `+mountCols+` FROM mounts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Mount
	for rows.Next() {
		m, err := scanMount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UpdateMount 覆盖挂载的可变字段。
func (s *Store) UpdateMount(ctx context.Context, m *Mount) error {
	m.Updated = s.now()
	return s.execAffected(ctx, `UPDATE mounts SET name = ?, kind = ?, source = ?, mountpoint = ?, cache_mode = ?, read_only = ?, enabled = ?,
		options = ?, status = ?, status_msg = ?, updated_at = ? WHERE id = ?`, m.Name, m.Kind, m.Source, m.Mountpoint, m.CacheMode, m.ReadOnly,
		m.Enabled, jsonOf(m.Options), m.Status, m.StatusMsg, ms(m.Updated), m.ID)
}

// SetMountStatus 更新挂载状态。
func (s *Store) SetMountStatus(ctx context.Context, id int64, status, msg string) error {
	return s.execAffected(ctx, `UPDATE mounts SET status = ?, status_msg = ?, updated_at = ? WHERE id = ?`, status, msg, ms(s.now()), id)
}

// DeleteMount 删除挂载配置。
func (s *Store) DeleteMount(ctx context.Context, id int64) error {
	return s.execAffected(ctx, `DELETE FROM mounts WHERE id = ?`, id)
}

// ---------- 定时任务 ----------

// Job 是定时任务（spec §17）。Spec 为任务定义 JSON（由 jobs 包解释）。
type Job struct {
	ID        int64           `json:"id"`
	UserID    int64           `json:"user_id"`
	TokenID   int64           `json:"token_id,omitempty"`
	Name      string          `json:"name"`
	Kind      string          `json:"kind"`
	Spec      json.RawMessage `json:"spec"`
	Schedule  string          `json:"schedule"`
	Timezone  string          `json:"timezone,omitempty"`
	Enabled   bool            `json:"enabled"`
	Source    string          `json:"source"`
	LastRun   time.Time       `json:"last_run,omitzero"`
	NextRun   time.Time       `json:"next_run,omitzero"`
	LastState string          `json:"last_state,omitempty"`
	Created   time.Time       `json:"created"`
	Updated   time.Time       `json:"updated"`
}

const jobCols = `id, user_id, token_id, name, kind, spec, schedule, timezone, enabled, source, last_run_at, next_run_at, last_state, created_at, updated_at`

func scanJob(sc scanner) (*Job, error) {
	var j Job
	var uid, tid sql.NullInt64
	var spec string
	var l, n, c, u int64
	if err := sc.Scan(&j.ID, &uid, &tid, &j.Name, &j.Kind, &spec, &j.Schedule, &j.Timezone, &j.Enabled, &j.Source, &l, &n, &j.LastState, &c, &u); err != nil {
		return nil, mapErr(err)
	}
	j.UserID, j.TokenID = idOf(uid), idOf(tid)
	j.Spec = json.RawMessage(spec)
	j.LastRun, j.NextRun, j.Created, j.Updated = tm(l), tm(n), tm(c), tm(u)
	return &j, nil
}

func rawOr(r json.RawMessage, def string) string {
	if len(r) == 0 {
		return def
	}
	return string(r)
}

// CreateJob 新建定时任务。
func (s *Store) CreateJob(ctx context.Context, j *Job) error {
	now := s.now()
	j.Created, j.Updated = now, now
	if j.Source == "" {
		j.Source = "local"
	}
	res, err := s.Exec(ctx, `INSERT INTO jobs (user_id, token_id, name, kind, spec, schedule, timezone, enabled, source, next_run_at, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, nullID(j.UserID), nullID(j.TokenID), j.Name, j.Kind, rawOr(j.Spec, "{}"), j.Schedule, j.Timezone,
		j.Enabled, j.Source, ms(j.NextRun), ms(now), ms(now))
	if err != nil {
		return err
	}
	j.ID, _ = res.LastInsertId()
	return nil
}

// JobByID 读定时任务。
func (s *Store) JobByID(ctx context.Context, id int64) (*Job, error) {
	return scanJob(s.W.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
}

// ListJobs 列出定时任务；userID 为 nil 时列出全部。
func (s *Store) ListJobs(ctx context.Context, userID *int64) ([]*Job, error) {
	q := `SELECT ` + jobCols + ` FROM jobs`
	var args []any
	if userID != nil {
		c, a := whereUser("user_id", *userID)
		q += " WHERE " + c
		args = a
	}
	rows, err := s.R.QueryContext(ctx, q+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// UpdateJob 覆盖定时任务的可变字段。
func (s *Store) UpdateJob(ctx context.Context, j *Job) error {
	j.Updated = s.now()
	return s.execAffected(ctx, `UPDATE jobs SET name = ?, kind = ?, spec = ?, schedule = ?, timezone = ?, enabled = ?, next_run_at = ?, updated_at = ? WHERE id = ?`,
		j.Name, j.Kind, rawOr(j.Spec, "{}"), j.Schedule, j.Timezone, j.Enabled, ms(j.NextRun), ms(j.Updated), j.ID)
}

// SetJobRunInfo 记录上次运行、下次运行与结果。
func (s *Store) SetJobRunInfo(ctx context.Context, id int64, last, next time.Time, state string) error {
	return s.execAffected(ctx, `UPDATE jobs SET last_run_at = ?, next_run_at = ?, last_state = ? WHERE id = ?`, ms(last), ms(next), state, id)
}

// DeleteJob 删除定时任务（运行记录级联删除）。
func (s *Store) DeleteJob(ctx context.Context, id int64) error {
	return s.execAffected(ctx, `DELETE FROM jobs WHERE id = ?`, id)
}

// JobRun 是定时任务的一次运行。
type JobRun struct {
	ID          int64     `json:"id"`
	JobID       int64     `json:"job_id"`
	TaskID      string    `json:"task_id,omitempty"`
	Trigger     string    `json:"trigger"`
	State       string    `json:"state"`
	Files       int64     `json:"files"`
	Bytes       int64     `json:"bytes"`
	FilesFailed int64     `json:"files_failed"`
	Failures    []Failure `json:"failures,omitempty"`
	Error       string    `json:"error,omitempty"`
	Started     time.Time `json:"started"`
	Finished    time.Time `json:"finished,omitzero"`
}

// Failure 是单个文件的失败（与 engine.Failure 同结构）。
type Failure struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

func failuresJSON(f []Failure) string {
	if f == nil {
		f = []Failure{}
	}
	b, _ := json.Marshal(f)
	return string(b)
}

// CreateJobRun 记录一次运行开始。
func (s *Store) CreateJobRun(ctx context.Context, r *JobRun) error {
	if r.Started.IsZero() {
		r.Started = s.now()
	}
	if r.State == "" {
		r.State = "running"
	}
	if r.Trigger == "" {
		r.Trigger = "schedule"
	}
	res, err := s.Exec(ctx, `INSERT INTO job_runs (job_id, task_id, trigger_kind, state, files, bytes, files_failed, failures, error, started_at, finished_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`, r.JobID, r.TaskID, r.Trigger, r.State, r.Files, r.Bytes, r.FilesFailed, failuresJSON(r.Failures),
		r.Error, ms(r.Started), ms(r.Finished))
	if err != nil {
		return err
	}
	r.ID, _ = res.LastInsertId()
	return nil
}

// FinishJobRun 写入运行结果。
func (s *Store) FinishJobRun(ctx context.Context, r *JobRun) error {
	if r.Finished.IsZero() {
		r.Finished = s.now()
	}
	return s.execAffected(ctx, `UPDATE job_runs SET task_id = ?, state = ?, files = ?, bytes = ?, files_failed = ?, failures = ?, error = ?, finished_at = ? WHERE id = ?`,
		r.TaskID, r.State, r.Files, r.Bytes, r.FilesFailed, failuresJSON(r.Failures), r.Error, ms(r.Finished), r.ID)
}

// ListJobRuns 列出某定时任务的运行记录（新的在前）；before 为游标（运行 ID，0 表示从最新开始）。
func (s *Store) ListJobRuns(ctx context.Context, jobID int64, before int64, limit int) ([]*JobRun, error) {
	q := `SELECT id, job_id, task_id, trigger_kind, state, files, bytes, files_failed, failures, error, started_at, finished_at FROM job_runs WHERE job_id = ?`
	args := []any{jobID}
	if before > 0 {
		q, args = q+` AND id < ?`, append(args, before)
	}
	rows, err := s.R.QueryContext(ctx, q+` ORDER BY id DESC LIMIT ?`, append(args, clampLimit(limit))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*JobRun
	for rows.Next() {
		var r JobRun
		var f string
		var st, fi int64
		if err := rows.Scan(&r.ID, &r.JobID, &r.TaskID, &r.Trigger, &r.State, &r.Files, &r.Bytes, &r.FilesFailed, &f, &r.Error, &st, &fi); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(f), &r.Failures)
		r.Started, r.Finished = tm(st), tm(fi)
		out = append(out, &r)
	}
	return out, rows.Err()
}

// PruneJobRuns 每个定时任务只保留最近 keep 条运行记录。
func (s *Store) PruneJobRuns(ctx context.Context, keep int) error {
	_, err := s.Exec(ctx, `DELETE FROM job_runs WHERE id IN (
		SELECT id FROM (SELECT id, row_number() OVER (PARTITION BY job_id ORDER BY id DESC) AS rn FROM job_runs) WHERE rn > ?)`, keep)
	return err
}

// ---------- 设置 ----------

// GetSetting 读设置并解析到 dst；不存在返回 ErrNotFound。
func (s *Store) GetSetting(ctx context.Context, key string, dst any) error {
	var v string
	if err := s.W.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v); err != nil {
		return mapErr(err)
	}
	return json.Unmarshal([]byte(v), dst)
}

// SetSetting 写设置（值序列化为 JSON）。
func (s *Store) SetSetting(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.Exec(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?,?,?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, string(b), ms(s.now()))
	return err
}

// DeleteSetting 删除设置。
func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	_, err := s.Exec(ctx, `DELETE FROM settings WHERE key = ?`, key)
	return err
}

// ListSettings 列出键以 prefix 开头的全部设置（原始 JSON）。
func (s *Store) ListSettings(ctx context.Context, prefix string) (map[string]json.RawMessage, error) {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
	rows, err := s.R.QueryContext(ctx, `SELECT key, value FROM settings WHERE key LIKE ? ESCAPE '\' ORDER BY key`, esc+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = json.RawMessage(v)
	}
	return out, rows.Err()
}
