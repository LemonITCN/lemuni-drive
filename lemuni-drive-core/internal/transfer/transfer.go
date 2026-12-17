// Package transfer 是传输引擎（spec §8.2）：持久化任务队列（store.tasks）、守护进程重启后续跑、
// 按存储与任务内的并发控制、分片续传（vfs.MultipartPutter）、区间下载续传、哈希 / 大小校验、冲突策略、
// 进度事件、取消与重试。
//
// 任务类型：copy、move（复制成功后删源）、upload（本机 → 存储）、download（存储 → 本机）、
// fetch_url（URL → 存储）、delete（递归删除，进回收站）、sync（单向同步，可镜像删除目标多出的文件）、
// share_save（分享转存，share.go；只能经 internal/sharelink 创建）。
//
// 权限：创建时按身份检查（源 read、目标 write、移动源 write、镜像目标 delete、本机路径按 host 授权），
// 运行时每个文件经 engine.Target 再走同一套检查；身份快照写在任务断点里，重启后用它（可经 Revalidate 重新核对）续跑。
package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/netsafe"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 默认值。
const (
	DefaultStorageConcurrency = 4
	DefaultFileConcurrency    = 4
	DefaultMaxActivePerUser   = 16
	// DefaultPartThreshold 大于等于这个大小且目标支持分片上传时按分片续传。
	DefaultPartThreshold = 32 << 20
	// PartConcurrency 是一个任务里同时上传的分片数（驱动支持并发分片时）。
	PartConcurrency = 8
	// BufferedPartConcurrency 用于源不是本机文件的任务：分片要先读进内存，少开一些以控制内存占用。
	BufferedPartConcurrency = 4
	// MaxWait 是 Wait 最长等待（spec §13.2 wait_task 最多 10 分钟）。
	MaxWait = 10 * time.Minute
	// MaxItems 是单个任务最多处理的条目数。
	MaxItems = 1000000
	// FinishedRetention 已结束任务保留多久。
	FinishedRetention = 30 * 24 * time.Hour

	saveInterval  = time.Second
	fileRetries   = 3
	partRetries   = 3
	maxFailures   = 200
	waitPollEvery = 300 * time.Millisecond
)

// 任务状态。
const (
	StateQueued   = "queued"
	StateRunning  = "running"
	StateDone     = "done"
	StateFailed   = "failed"
	StateCanceled = "canceled"
)

// Options 是传输引擎的依赖与参数。
type Options struct {
	Engine             *engine.Engine
	Log                *slog.Logger
	StorageConcurrency int
	FileConcurrency    int
	MaxActivePerUser   int
	PartThreshold      int64
	// Revalidate 在守护进程重启后续跑任务前重新核对身份（账号是否停用、令牌是否吊销），返回最新身份。
	// 为 nil 时直接使用任务里的身份快照。
	Revalidate func(ctx context.Context, snap *engine.Principal) (*engine.Principal, error)
	// HTTPClient 用于 fetch_url；为 nil 时用 netsafe 公网客户端（拒绝内网、回环与云元数据地址）。
	HTTPClient *http.Client
	// Shares 分享链接服务（spec §8.4）；为 nil 时按默认参数创建。传输引擎负责执行它创建的 share_save 任务。
	Shares *sharelink.Service
}

// Manager 是传输引擎，实现 engine.Tasks。
type Manager struct {
	opt    Options
	eng    *engine.Engine
	st     *store.Store
	log    *slog.Logger
	shares *sharelink.Service

	mu     sync.Mutex
	runs   map[string]*run
	sems   map[string]chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

var _ engine.Tasks = (*Manager)(nil)

// New 创建传输引擎并注入到存储引擎（engine.SetTasks）。调用 Start 后开始执行任务。
func New(opt Options) *Manager {
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	if opt.StorageConcurrency <= 0 {
		opt.StorageConcurrency = DefaultStorageConcurrency
	}
	if opt.FileConcurrency <= 0 {
		opt.FileConcurrency = DefaultFileConcurrency
	}
	if opt.MaxActivePerUser <= 0 {
		opt.MaxActivePerUser = DefaultMaxActivePerUser
	}
	if opt.PartThreshold <= 0 {
		opt.PartThreshold = DefaultPartThreshold
	}
	if opt.HTTPClient == nil {
		opt.HTTPClient = netsafe.PublicClient(0)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{opt: opt, eng: opt.Engine, st: opt.Engine.Store(), log: opt.Log,
		runs: map[string]*run{}, sems: map[string]chan struct{}{}, ctx: ctx, cancel: cancel}
	m.shares = opt.Shares
	if m.shares == nil {
		m.shares = sharelink.New(sharelink.Options{Engine: opt.Engine, Log: opt.Log.With("mod", "sharelink")})
	}
	m.shares.SetTasks(m)
	opt.Engine.SetTasks(m)
	return m
}

// Start 恢复数据库里排队中与运行中的任务（守护进程重启后续跑），并开始定期清理已结束的旧任务。
func (m *Manager) Start(ctx context.Context) error {
	before := ""
	for {
		list, err := m.st.ListTasks(ctx, store.TaskFilter{States: []string{StateQueued, StateRunning}, Before: before, Limit: 1000})
		if err != nil {
			return err
		}
		for _, t := range list {
			if t.State == StateRunning {
				_ = m.st.SetTaskState(ctx, t.ID, StateQueued, "")
				t.State = StateQueued
			}
			m.launch(t)
		}
		if len(list) < 1000 {
			break
		}
		before = list[len(list)-1].ID
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		for {
			_ = m.st.DeleteFinishedTasks(m.ctx, time.Now().Add(-FinishedRetention))
			m.purgeSharePasswords(m.ctx)
			select {
			case <-m.ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return nil
}

// Close 停止全部任务（状态保持为运行中，下次启动续跑）并等待退出。
func (m *Manager) Close() {
	m.cancel()
	m.wg.Wait()
}

// ---------- engine.Tasks ----------

// errShareViaShares 是直接用任务接口创建 share_save 时的错误。
func errShareViaShares() error {
	return vfs.Errorf("task", "", vfs.ErrInvalidConfig, "分享转存请用分享接口（POST /api/v1/shares/save 或 MCP save_share）")
}

// Create 实现 engine.Tasks。
func (m *Manager) Create(ctx context.Context, p *engine.Principal, spec engine.TaskSpec) (engine.Task, error) {
	if spec.Kind == "share_save" || spec.Share != nil {
		return engine.Task{}, errShareViaShares()
	}
	return m.create(ctx, p, spec, 0)
}

// CreateForJob 为定时任务创建传输任务（记录 job_id）。
func (m *Manager) CreateForJob(ctx context.Context, p *engine.Principal, spec engine.TaskSpec, jobID int64) (engine.Task, error) {
	if spec.Kind == "share_save" || spec.Share != nil {
		return engine.Task{}, errShareViaShares()
	}
	return m.create(ctx, p, spec, jobID)
}

func (m *Manager) create(ctx context.Context, p *engine.Principal, spec engine.TaskSpec, jobID int64) (engine.Task, error) {
	return m.createWith(ctx, p, spec, jobID, "")
}

// createWith 创建任务；sharePassword 非空时加密保存在断点里（share_save）。
func (m *Manager) createWith(ctx context.Context, p *engine.Principal, spec engine.TaskSpec, jobID int64, sharePassword string) (engine.Task, error) {
	if p == nil {
		return engine.Task{}, vfs.Errorf("task", "", vfs.ErrPermission, "缺少身份")
	}
	var t *store.Task
	err := func() error {
		if err := m.validate(ctx, p, &spec); err != nil {
			return err
		}
		n, err := m.st.CountActiveTasks(ctx, p.UserID)
		if err != nil {
			return err
		}
		if n >= m.opt.MaxActivePerUser {
			return vfs.Errorf("task", "", vfs.ErrRateLimited, "同时进行的传输任务已达上限 %d 个，请等待已有任务完成", m.opt.MaxActivePerUser)
		}
		specJSON, err := json.Marshal(spec)
		if err != nil {
			return err
		}
		id := ulid.Make().String()
		c := checkpoint{Principal: snapOf(p)}
		if sharePassword != "" {
			c.SharePwd = m.st.Box().Seal(sharePassword, shareAAD(id))
		}
		cp, _ := json.Marshal(c)
		t = &store.Task{ID: id, UserID: p.UserID, TokenID: p.TokenID, Source: string(p.Source), JobID: jobID,
			Kind: spec.Kind, Spec: specJSON, State: StateQueued, Checkpoint: cp}
		if t.Source == "" {
			t.Source = string(engine.SourceLocal)
		}
		return m.st.CreateTask(ctx, t)
	}()
	detail := map[string]any{"kind": spec.Kind}
	if spec.Share != nil {
		detail["provider"], detail["share_id"] = spec.Share.Provider, spec.Share.ID
	}
	if t != nil {
		detail["task_id"] = t.ID
	}
	m.eng.Audit(ctx, p, audit.ActTaskCreate, spec.Src, spec.Dst, 0, err, detail)
	if err != nil {
		return engine.Task{}, err
	}
	// 先取快照再启动：启动后运行协程会并发改 t
	out := m.toTask(t)
	m.launch(t)
	return out, nil
}

// Validate 校验任务定义并按身份检查权限（不创建任务）。定时任务在保存时用它提前发现问题。
func (m *Manager) Validate(ctx context.Context, p *engine.Principal, spec engine.TaskSpec) error {
	if spec.Kind == "share_save" || spec.Share != nil {
		return errShareViaShares()
	}
	return m.validate(ctx, p, &spec)
}

// validate 校验任务定义并按身份检查权限。
func (m *Manager) validate(ctx context.Context, p *engine.Principal, spec *engine.TaskSpec) error {
	switch spec.Conflict {
	case "":
		spec.Conflict = engine.ConflictError
	case engine.ConflictError, engine.ConflictOverwrite, engine.ConflictSkip, engine.ConflictRename, engine.ConflictUpdate:
	default:
		return vfs.Errorf("task", "", vfs.ErrInvalidConfig, "冲突策略只能是 error / overwrite / skip / rename / update")
	}
	if _, err := newFilter(*spec); err != nil {
		return err
	}
	switch spec.Kind {
	case "copy", "sync":
		if _, err := m.eng.Locate(ctx, p, spec.Src, engine.PermRead); err != nil {
			return err
		}
		need := engine.PermWrite
		if spec.Kind == "sync" && spec.Mirror {
			need = engine.PermDelete
		}
		if _, err := m.eng.Locate(ctx, p, spec.Dst, need); err != nil {
			return err
		}
		if spec.Kind == "sync" && spec.Conflict == engine.ConflictError {
			spec.Conflict = engine.ConflictUpdate
		}
	case "move":
		src, err := m.eng.Locate(ctx, p, spec.Src, engine.PermWrite)
		if err != nil {
			return err
		}
		if src.Inner() == "/" {
			return vfs.Errorf("task", spec.Src, vfs.ErrInvalidPath, "不能移动存储根目录")
		}
		dst, err := m.eng.Locate(ctx, p, spec.Dst, engine.PermWrite)
		if err != nil {
			return err
		}
		if src.SameStorage(dst) && vfs.IsUnder(dst.Inner(), src.Inner()) {
			return vfs.Errorf("task", spec.Dst, vfs.ErrInvalidPath, "不能把目录移动到它自己里面")
		}
	case "upload":
		need := engine.PermRead
		if spec.DeleteSource {
			need = engine.PermWrite
		}
		if _, err := checkHost(p, spec.Src, need); err != nil {
			return err
		}
		if _, err := m.eng.Locate(ctx, p, spec.Dst, engine.PermWrite); err != nil {
			return err
		}
	case "download":
		if _, err := m.eng.Locate(ctx, p, spec.Src, engine.PermRead); err != nil {
			return err
		}
		if _, err := checkHost(p, spec.Dst, engine.PermWrite); err != nil {
			return err
		}
	case "fetch_url":
		if _, err := parseFetchURL(spec.Src); err != nil {
			return err
		}
		if _, err := m.eng.Locate(ctx, p, spec.Dst, engine.PermWrite); err != nil {
			return err
		}
	case "share_save":
		if spec.Share == nil || spec.Share.Provider == "" || spec.Share.Opener == "" {
			return vfs.Errorf("task", "", vfs.ErrInvalidConfig, "分享转存任务缺少分享参数")
		}
		if spec.Conflict == engine.ConflictUpdate {
			return vfs.Errorf("task", "", vfs.ErrInvalidConfig, "分享转存的冲突策略只能是 rename / skip / overwrite / error")
		}
		if _, err := m.eng.Locate(ctx, p, spec.Dst, engine.PermWrite); err != nil {
			return err
		}
		need := engine.PermRead // 同网盘：只用它的身份打开分享
		if spec.Share.Staged {
			need = engine.PermWrite // 跨网盘：要写中转目录
		}
		if _, err := m.eng.Locate(ctx, p, "/"+spec.Share.Opener, need); err != nil {
			return err
		}
	case "delete":
		t, err := m.eng.Locate(ctx, p, spec.Src, engine.PermDelete)
		if err != nil {
			return err
		}
		if t.Inner() == "/" {
			return vfs.Errorf("task", spec.Src, vfs.ErrInvalidPath, "不能删除存储根目录")
		}
		if spec.Permanent && p.Token != nil && !p.Token.Purge {
			return vfs.Errorf("task", spec.Src, vfs.ErrPermission, "没有永久删除（purge）权限")
		}
	default:
		return vfs.Errorf("task", "", vfs.ErrInvalidConfig, "不支持的任务类型 %q", spec.Kind)
	}
	return nil
}

// visibleTask 判断身份能否看见任务：本机所有者与管理员看全部；其余只看自己账号的任务。
func visibleTask(p *engine.Principal, t *store.Task) bool {
	if p == nil {
		return false
	}
	if p.LocalOwner || p.IsAdmin {
		return true
	}
	return p.UserID != 0 && t.UserID == p.UserID
}

func (m *Manager) load(ctx context.Context, p *engine.Principal, id string) (*store.Task, error) {
	t, err := m.st.TaskByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, vfs.Errorf("task", id, vfs.ErrNotExist, "任务不存在")
		}
		return nil, err
	}
	if !visibleTask(p, t) {
		return nil, vfs.Errorf("task", id, vfs.ErrNotExist, "任务不存在")
	}
	return t, nil
}

// List 实现 engine.Tasks。state 为空列出全部；cursor 为上一页最后一个任务 ID。
func (m *Manager) List(ctx context.Context, p *engine.Principal, state string, limit int, cursor string) ([]engine.Task, string, error) {
	if p == nil {
		return nil, "", vfs.Errorf("task", "", vfs.ErrPermission, "缺少身份")
	}
	f := store.TaskFilter{Before: cursor, Limit: limit}
	if limit <= 0 || limit > 1000 {
		f.Limit = 100
	}
	if state != "" {
		f.States = []string{state}
	}
	if !(p.LocalOwner || p.IsAdmin) {
		if p.UserID == 0 {
			return []engine.Task{}, "", nil
		}
		uid := p.UserID
		f.UserID = &uid
	}
	list, err := m.st.ListTasks(ctx, f)
	if err != nil {
		return nil, "", err
	}
	out := make([]engine.Task, 0, len(list))
	for _, t := range list {
		out = append(out, m.toTask(t))
	}
	next := ""
	if len(list) == f.Limit {
		next = list[len(list)-1].ID
	}
	return out, next, nil
}

// Get 实现 engine.Tasks。
func (m *Manager) Get(ctx context.Context, p *engine.Principal, id string) (engine.Task, error) {
	t, err := m.load(ctx, p, id)
	if err != nil {
		return engine.Task{}, err
	}
	return m.toTask(t), nil
}

// Wait 实现 engine.Tasks：等任务结束或超时（最长 10 分钟），返回当时的状态。
func (m *Manager) Wait(ctx context.Context, p *engine.Principal, id string, timeout time.Duration) (engine.Task, error) {
	if timeout <= 0 || timeout > MaxWait {
		timeout = MaxWait
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(waitPollEvery)
	defer tick.Stop()
	for {
		t, err := m.load(ctx, p, id)
		if err != nil {
			return engine.Task{}, err
		}
		if terminal(t.State) {
			return m.toTask(t), nil
		}
		m.mu.Lock()
		r := m.runs[id]
		m.mu.Unlock()
		var done <-chan struct{}
		if r != nil {
			done = r.done
		}
		select {
		case <-ctx.Done():
			return m.toTask(t), nil
		case <-deadline.C:
			return m.toTask(t), nil
		case <-done:
		case <-tick.C:
		}
	}
}

func terminal(state string) bool {
	return state == StateDone || state == StateFailed || state == StateCanceled
}

// Cancel 实现 engine.Tasks。
func (m *Manager) Cancel(ctx context.Context, p *engine.Principal, id string) error {
	t, err := m.load(ctx, p, id)
	if err != nil {
		return err
	}
	if terminal(t.State) {
		return vfs.Errorf("task", id, vfs.ErrConflict, "任务已经结束")
	}
	m.mu.Lock()
	r := m.runs[id]
	m.mu.Unlock()
	if r != nil {
		r.cancelByUser()
		<-r.done
		return nil
	}
	return m.st.SetTaskState(ctx, id, StateCanceled, "已取消")
}

// Retry 实现 engine.Tasks：失败或取消的任务重新排队（已完成的文件不再重传）。
func (m *Manager) Retry(ctx context.Context, p *engine.Principal, id string) (engine.Task, error) {
	t, err := m.load(ctx, p, id)
	if err != nil {
		return engine.Task{}, err
	}
	if t.State != StateFailed && t.State != StateCanceled {
		return engine.Task{}, vfs.Errorf("task", id, vfs.ErrConflict, "只有失败或已取消的任务可以重试")
	}
	if p.Token != nil && t.TokenID != p.TokenID && !(p.LocalOwner || p.IsAdmin) {
		return engine.Task{}, vfs.Errorf("task", id, vfs.ErrPermission, "只能重试本令牌创建的任务")
	}
	n, err := m.st.CountActiveTasks(ctx, t.UserID)
	if err != nil {
		return engine.Task{}, err
	}
	if n >= m.opt.MaxActivePerUser {
		return engine.Task{}, vfs.Errorf("task", id, vfs.ErrRateLimited, "同时进行的传输任务已达上限")
	}
	t.State, t.Error, t.Failures, t.FilesFailed = StateQueued, "", nil, 0
	t.Finished = time.Time{}
	if err := m.st.SaveTask(ctx, t); err != nil {
		return engine.Task{}, err
	}
	// 先取快照再启动：启动后运行协程会并发改 t
	out := m.toTask(t)
	m.launch(t)
	return out, nil
}

// ---------- 转换 ----------

func (m *Manager) toTask(t *store.Task) engine.Task {
	out := engine.Task{ID: t.ID, State: t.State, Error: t.Error, FilesTotal: t.FilesTotal, FilesDone: t.FilesDone,
		FilesSkip: t.FilesSkipped, FilesFail: t.FilesFailed, BytesTotal: t.BytesTotal, BytesDone: t.BytesDone,
		Created: t.Created, UserID: t.UserID, Source: engine.Source(t.Source), JobID: t.JobID}
	_ = json.Unmarshal(t.Spec, &out.Spec)
	out.Share = shareResultOf(t, out.Spec)
	for _, f := range t.Failures {
		out.Failures = append(out.Failures, engine.Failure{Path: f.Path, Error: f.Error})
	}
	if !t.Started.IsZero() {
		s := t.Started
		out.Started = &s
	}
	if !t.Finished.IsZero() {
		f := t.Finished
		out.Finished = &f
	}
	m.mu.Lock()
	r := m.runs[t.ID]
	m.mu.Unlock()
	if r != nil {
		r.overlay(&out)
	}
	return out
}

// ---------- 身份快照 ----------

type principalSnap struct {
	UserID     int64              `json:"user_id"`
	Username   string             `json:"username,omitempty"`
	IsAdmin    bool               `json:"is_admin,omitempty"`
	LocalOwner bool               `json:"local_owner,omitempty"`
	Token      *engine.TokenScope `json:"token,omitempty"`
	TokenID    int64              `json:"token_id,omitempty"`
	Source     engine.Source      `json:"source"`
	IP         string             `json:"ip,omitempty"`
}

func snapOf(p *engine.Principal) *principalSnap {
	return &principalSnap{UserID: p.UserID, Username: p.Username, IsAdmin: p.IsAdmin, LocalOwner: p.LocalOwner, Token: p.Token,
		TokenID: p.TokenID, Source: p.Source, IP: p.IP}
}

func (s *principalSnap) principal() *engine.Principal {
	return &engine.Principal{UserID: s.UserID, Username: s.Username, IsAdmin: s.IsAdmin, LocalOwner: s.LocalOwner, Token: s.Token,
		TokenID: s.TokenID, Source: s.Source, IP: s.IP}
}

// checkpoint 是任务断点（store.tasks.checkpoint）。
type checkpoint struct {
	Principal *principalSnap       `json:"p"`
	Done      map[string]bool      `json:"done,omitempty"`  // 已完成（或跳过）的文件相对路径
	Parts     map[string]partState `json:"parts,omitempty"` // 进行中的分片上传
	Root      string               `json:"root,omitempty"`  // 冲突改名后的目标根名字
	// share_save：提取码（字段加密，任务结束 7 天后清除）与转存进度 / 结果
	SharePwd        string      `json:"share_pwd,omitempty"`
	SharePwdCleared bool        `json:"share_pwd_cleared,omitempty"`
	Share           *shareState `json:"share,omitempty"`
}

type partState struct {
	ID   string `json:"id"`
	Size int64  `json:"size"`
}

// ---------- 存储级并发 ----------

func (m *Manager) sem(key string, n int) chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sems[key]
	if s == nil {
		if n <= 0 {
			n = m.opt.StorageConcurrency
		}
		s = make(chan struct{}, n)
		m.sems[key] = s
	}
	return s
}

// acquire 按固定顺序占用各存储的并发名额（避免互相等待）。
func (m *Manager) acquire(ctx context.Context, keys map[string]int) (func(), error) {
	names := make([]string, 0, len(keys))
	for k := range keys {
		if k != "" {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	var held []chan struct{}
	release := func() {
		for _, s := range held {
			<-s
		}
	}
	for _, k := range names {
		s := m.sem(k, keys[k])
		select {
		case s <- struct{}{}:
			held = append(held, s)
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		}
	}
	return release, nil
}
