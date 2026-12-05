// Package jobs 是定时任务（spec §17）：copy（复制，已存在且相同的跳过）、sync（单向同步，目标多出的文件进回收站，可选保留）、
// backup（按时间戳目录归档，保留最近 N 份 / N 天）、upload（本机目录 → 存储，可选上传后删除本地）。
//
// 计划用 5 段 cron 表达式或 @every 间隔，按任务时区（默认取设置的时区）计算。每次运行创建一个传输任务（transfer），
// 等它结束后写运行记录（文件数、字节数、失败列表）。同一个定时任务上一次还没结束时，本次跳过并记一条 skipped。
//
// 身份：定时任务以创建者的身份运行（来源 job）。由 MCP 令牌创建的，运行时重新核对令牌（吊销或过期则运行失败），
// 有效权限仍是 min(账号, 令牌)；本机 AI（stdio 桥）创建的，保存创建时的授权范围快照，不会因为没有令牌 ID 而变成本机所有者。
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/transfer"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 定时任务类型。
const (
	KindCopy   = "copy"
	KindSync   = "sync"
	KindBackup = "backup"
	KindUpload = "upload"
)

// 上限。
const (
	MaxJobsPerUser  = 100
	MinInterval     = time.Minute
	KeepRuns        = 200
	backupLayout    = "20060102-150405"
	maxNameLen      = 128
	runWaitInterval = transfer.MaxWait
)

var backupDirRe = regexp.MustCompile(`^\d{8}-\d{6}$`)

// Spec 是定时任务定义。
type Spec struct {
	Src     string   `json:"src"` // 统一路径；upload 为本机路径
	Dst     string   `json:"dst"` // 统一路径
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
	MinSize int64    `json:"min_size,omitempty"`
	MaxSize int64    `json:"max_size,omitempty"`
	// ModifiedWithin 只处理最近这段时间内修改过的文件，如 "24h"、"7d"。
	ModifiedWithin string `json:"modified_within,omitempty"`
	// KeepExtra sync：保留目标多出的文件（默认删除进回收站）。
	KeepExtra bool `json:"keep_extra,omitempty"`
	// Keep / KeepDays backup：保留最近 N 份 / N 天（都为 0 表示全部保留）。
	Keep     int `json:"keep,omitempty"`
	KeepDays int `json:"keep_days,omitempty"`
	// DeleteSource upload：上传成功后删除本机源文件。
	DeleteSource bool `json:"delete_source,omitempty"`
	// Conflict copy / upload 的冲突策略，默认 update（相同跳过、不同覆盖）。
	Conflict engine.Conflict `json:"conflict,omitempty"`
}

// Job 是对外的定时任务。
type Job struct {
	ID        int64         `json:"id"`
	Name      string        `json:"name"`
	Kind      string        `json:"kind"`
	Spec      Spec          `json:"spec"`
	Schedule  string        `json:"schedule"`
	Timezone  string        `json:"timezone,omitempty"`
	Enabled   bool          `json:"enabled"`
	Source    engine.Source `json:"source"`
	UserID    int64         `json:"user_id"`
	TokenID   int64         `json:"token_id,omitempty"`
	LastRun   *time.Time    `json:"last_run,omitempty"`
	NextRun   *time.Time    `json:"next_run,omitempty"`
	LastState string        `json:"last_state,omitempty"`
	Running   bool          `json:"running"`
	Created   time.Time     `json:"created"`
	Updated   time.Time     `json:"updated"`
}

// Input 是新建 / 修改定时任务的输入（修改时只传要改的字段）。
type Input struct {
	Name     *string `json:"name,omitempty"`
	Kind     string  `json:"kind,omitempty"`
	Spec     *Spec   `json:"spec,omitempty"`
	Schedule *string `json:"schedule,omitempty"`
	Timezone *string `json:"timezone,omitempty"`
	Enabled  *bool   `json:"enabled,omitempty"`
}

// stored 是 jobs.spec 列里的 JSON：任务定义 + 创建者授权范围快照。
type stored struct {
	Def   Spec               `json:"def"`
	Scope *engine.TokenScope `json:"scope,omitempty"`
	Admin bool               `json:"admin,omitempty"`
	Local bool               `json:"local,omitempty"`
	Name  string             `json:"username,omitempty"`
}

// Options 是定时任务服务的依赖。
type Options struct {
	Engine   *engine.Engine
	Transfer *transfer.Manager
	// Tokens 用于运行时重新核对创建定时任务的 MCP 令牌（为 nil 时令牌创建的任务不能运行）。
	Tokens *tokens.Service
	// Location 默认时区（LEMUNI_TZ）；为 nil 时用系统时区。
	Location *time.Location
	Log      *slog.Logger
}

// Service 是定时任务服务。
type Service struct {
	opt  Options
	eng  *engine.Engine
	tr   *transfer.Manager
	st   *store.Store
	log  *slog.Logger
	loc  *time.Location
	cron *cron.Cron

	mu      sync.Mutex
	entries map[int64]cron.EntryID
	running map[int64]bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// New 创建定时任务服务。调用 Start 后开始按计划运行。
func New(opt Options) *Service {
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	if opt.Location == nil {
		opt.Location = time.Local
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{opt: opt, eng: opt.Engine, tr: opt.Transfer, st: opt.Engine.Store(), log: opt.Log, loc: opt.Location,
		cron: cron.New(cron.WithParser(parser), cron.WithLocation(opt.Location)), entries: map[int64]cron.EntryID{},
		running: map[int64]bool{}, ctx: ctx, cancel: cancel}
}

// Start 载入全部启用的定时任务并开始调度；上次守护进程退出时还在运行的记录接着等它的传输任务结束。
func (s *Service) Start(ctx context.Context) error {
	list, err := s.st.ListJobs(ctx, nil)
	if err != nil {
		return err
	}
	for _, j := range list {
		if j.Enabled {
			if err := s.schedule(j); err != nil {
				s.log.Warn("定时任务计划无效，已跳过", "job", j.ID, "error", err)
			}
		}
		runs, err := s.st.ListJobRuns(ctx, j.ID, 0, 5)
		if err != nil {
			continue
		}
		for _, r := range runs {
			if r.State != "running" {
				continue
			}
			if r.TaskID == "" {
				r.State, r.Error = transfer.StateFailed, "守护进程重启，运行中断"
				_ = s.st.FinishJobRun(ctx, r)
				continue
			}
			s.mu.Lock()
			s.running[j.ID] = true
			s.mu.Unlock()
			s.wg.Add(1)
			go func(j *store.Job, r *store.JobRun) {
				defer s.wg.Done()
				if !s.finishRun(s.ctx, j, r, nil) {
					s.clearRunning(j.ID)
				}
			}(j, r)
		}
	}
	s.cron.Start()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			_ = s.st.PruneJobRuns(s.ctx, KeepRuns)
			select {
			case <-s.ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return nil
}

// Close 停止调度并等待进行中的等待协程退出（传输任务本身由 transfer 管理）。
func (s *Service) Close() {
	<-s.cron.Stop().Done()
	s.cancel()
	s.wg.Wait()
}

func (s *Service) clearRunning(id int64) {
	s.mu.Lock()
	delete(s.running, id)
	s.mu.Unlock()
}

// ---------- 计划 ----------

func (s *Service) tzOf(name string) (*time.Location, error) {
	if name == "" {
		return s.loc, nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, vfs.Errorf("job", "", vfs.ErrInvalidConfig, "时区 %q 不正确", name)
	}
	return loc, nil
}

// parseSchedule 解析计划（5 段 cron 或 @every / @daily 等），按时区计算。
func (s *Service) parseSchedule(expr, tz string) (cron.Schedule, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" || strings.Contains(expr, "TZ=") || len(expr) > 128 {
		return nil, vfs.Errorf("job", "", vfs.ErrInvalidConfig, "计划不正确")
	}
	loc, err := s.tzOf(tz)
	if err != nil {
		return nil, err
	}
	sched, err := parser.Parse("CRON_TZ=" + loc.String() + " " + expr)
	if err != nil {
		return nil, vfs.Errorf("job", "", vfs.ErrInvalidConfig, "计划 %q 不正确：需要 5 段 cron 表达式或 @every 1h 这样的间隔", expr)
	}
	now := time.Now()
	n1 := sched.Next(now)
	if n1.IsZero() {
		return nil, vfs.Errorf("job", "", vfs.ErrInvalidConfig, "计划 %q 永远不会触发", expr)
	}
	if n2 := sched.Next(n1); !n2.IsZero() && n2.Sub(n1) < MinInterval {
		return nil, vfs.Errorf("job", "", vfs.ErrInvalidConfig, "运行间隔不能小于 1 分钟")
	}
	return sched, nil
}

func (s *Service) schedule(j *store.Job) error {
	s.unschedule(j.ID)
	sched, err := s.parseSchedule(j.Schedule, j.Timezone)
	if err != nil {
		return err
	}
	id := j.ID
	eid := s.cron.Schedule(sched, cron.FuncJob(func() { s.trigger(id, "schedule") }))
	s.mu.Lock()
	s.entries[id] = eid
	s.mu.Unlock()
	next := sched.Next(time.Now())
	_ = s.st.SetJobRunInfo(s.ctx, id, j.LastRun, next, j.LastState)
	return nil
}

func (s *Service) unschedule(id int64) {
	s.mu.Lock()
	eid, ok := s.entries[id]
	delete(s.entries, id)
	s.mu.Unlock()
	if ok {
		s.cron.Remove(eid)
	}
}

func (s *Service) nextRun(id int64) time.Time {
	s.mu.Lock()
	eid, ok := s.entries[id]
	s.mu.Unlock()
	if !ok {
		return time.Time{}
	}
	return s.cron.Entry(eid).Next
}

// ---------- 身份与权限 ----------

func owner(p *engine.Principal) bool { return p != nil && (p.LocalOwner || p.IsAdmin) }

func canManage(p *engine.Principal) bool {
	return p != nil && (p.Token == nil || p.Token.Manage) && (owner(p) || p.UserID != 0)
}

func visible(p *engine.Principal, j *store.Job) bool {
	if owner(p) {
		return true
	}
	return p != nil && p.UserID != 0 && j.UserID == p.UserID
}

func (s *Service) load(ctx context.Context, p *engine.Principal, id int64) (*store.Job, *stored, error) {
	j, err := s.st.JobByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, vfs.Errorf("job", strconv.FormatInt(id, 10), vfs.ErrNotExist, "定时任务不存在")
		}
		return nil, nil, err
	}
	if !visible(p, j) {
		return nil, nil, vfs.Errorf("job", strconv.FormatInt(id, 10), vfs.ErrNotExist, "定时任务不存在")
	}
	var sd stored
	if err := json.Unmarshal(j.Spec, &sd); err != nil {
		return nil, nil, vfs.Errorf("job", "", vfs.ErrInvalidConfig, "定时任务定义损坏")
	}
	return j, &sd, nil
}

// principalFor 构造定时任务运行时的身份。
func (s *Service) principalFor(ctx context.Context, j *store.Job, sd *stored) (*engine.Principal, error) {
	p := &engine.Principal{UserID: j.UserID, Username: sd.Name, Source: engine.SourceJob}
	if j.UserID == 0 {
		p.LocalOwner = true
	} else {
		u, err := s.st.UserByID(ctx, j.UserID)
		if err != nil {
			return nil, vfs.Errorf("job", "", vfs.ErrPermission, "创建定时任务的账号已不存在")
		}
		if u.Disabled {
			return nil, vfs.Errorf("job", "", vfs.ErrPermission, "创建定时任务的账号已停用")
		}
		p.IsAdmin, p.Username = u.IsAdmin, u.Username
	}
	if j.TokenID > 0 {
		if s.opt.Tokens == nil {
			return nil, vfs.Errorf("job", "", vfs.ErrPermission, "无法核对创建定时任务的令牌")
		}
		t, err := s.opt.Tokens.Grant(ctx, j.TokenID, "")
		if err != nil {
			return nil, vfs.Errorf("job", "", vfs.ErrPermission, "创建定时任务的令牌已失效")
		}
		// 令牌当前的授权与创建时实际生效的授权（可能已被收窄）取交集：令牌之后被收窄或吊销都会生效，
		// 创建时的收窄也不会因为改看令牌原始授权而被放宽。
		sc := t.Scope
		if sd.Scope != nil {
			sc = tokens.IntersectScope(sc, *sd.Scope)
		}
		p.Token, p.TokenID = &sc, j.TokenID
	} else if sd.Scope != nil {
		sc := *sd.Scope
		p.Token = &sc
	}
	return p, nil
}

// ---------- 定义校验 ----------

// ParseWithin 解析 "24h"、"90m"、"7d" 这样的时长。
func ParseWithin(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || n <= 0 || n > 36500 {
			return 0, vfs.Errorf("job", "", vfs.ErrInvalidConfig, "时长 %q 不正确", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, vfs.Errorf("job", "", vfs.ErrInvalidConfig, "时长 %q 不正确", s)
	}
	return d, nil
}

// taskSpec 把定时任务定义换成一次运行的传输任务定义。now 用于备份目录名与「最近修改」过滤。
func (s *Service) taskSpec(kind string, d Spec, loc *time.Location, now time.Time) (engine.TaskSpec, error) {
	ts := engine.TaskSpec{Src: d.Src, Dst: d.Dst, Include: d.Include, Exclude: d.Exclude, MinSize: d.MinSize, MaxSize: d.MaxSize,
		Conflict: d.Conflict}
	if w, err := ParseWithin(d.ModifiedWithin); err != nil {
		return ts, err
	} else if w > 0 {
		after := now.Add(-w)
		ts.ModifiedAfter = &after
	}
	if ts.Conflict == "" {
		ts.Conflict = engine.ConflictUpdate
	}
	switch kind {
	case KindCopy:
		ts.Kind = "copy"
	case KindSync:
		ts.Kind, ts.Mirror, ts.Conflict = "sync", !d.KeepExtra, engine.ConflictUpdate
	case KindBackup:
		ts.Kind, ts.Conflict = "copy", engine.ConflictError
		ts.Dst = strings.TrimRight(d.Dst, "/") + "/" + now.In(loc).Format(backupLayout)
	case KindUpload:
		ts.Kind, ts.DeleteSource = "upload", d.DeleteSource
	default:
		return ts, vfs.Errorf("job", "", vfs.ErrInvalidConfig, "定时任务类型只能是 copy / sync / backup / upload")
	}
	return ts, nil
}

func (s *Service) validate(ctx context.Context, p *engine.Principal, kind string, d Spec, schedule, tz string) error {
	if strings.TrimSpace(d.Src) == "" || strings.TrimSpace(d.Dst) == "" {
		return vfs.Errorf("job", "", vfs.ErrInvalidConfig, "请填写源与目标")
	}
	if d.Keep < 0 || d.KeepDays < 0 || d.MinSize < 0 || d.MaxSize < 0 {
		return vfs.Errorf("job", "", vfs.ErrInvalidConfig, "数值不能为负")
	}
	if _, err := s.parseSchedule(schedule, tz); err != nil {
		return err
	}
	loc, _ := s.tzOf(tz)
	ts, err := s.taskSpec(kind, d, loc, time.Now())
	if err != nil {
		return err
	}
	if kind == KindBackup {
		// 备份目录还不存在，按备份根目录检查写权限
		ts.Dst = d.Dst
	}
	return s.tr.Validate(ctx, p, ts)
}

// ---------- 接口 ----------

func (s *Service) toJob(j *store.Job, sd *stored) Job {
	out := Job{ID: j.ID, Name: j.Name, Kind: j.Kind, Spec: sd.Def, Schedule: j.Schedule, Timezone: j.Timezone, Enabled: j.Enabled,
		Source: engine.Source(j.Source), UserID: j.UserID, TokenID: j.TokenID, LastState: j.LastState, Created: j.Created, Updated: j.Updated}
	if !j.LastRun.IsZero() {
		t := j.LastRun
		out.LastRun = &t
	}
	next := j.NextRun
	if n := s.nextRun(j.ID); !n.IsZero() {
		next = n
	}
	if j.Enabled && !next.IsZero() {
		out.NextRun = &next
	}
	s.mu.Lock()
	out.Running = s.running[j.ID]
	s.mu.Unlock()
	return out
}

// List 列出身份可见的定时任务。
func (s *Service) List(ctx context.Context, p *engine.Principal) ([]Job, error) {
	var uid *int64
	if !owner(p) {
		if p == nil || p.UserID == 0 {
			return []Job{}, nil
		}
		id := p.UserID
		uid = &id
	}
	list, err := s.st.ListJobs(ctx, uid)
	if err != nil {
		return nil, err
	}
	out := []Job{}
	for _, j := range list {
		var sd stored
		_ = json.Unmarshal(j.Spec, &sd)
		out = append(out, s.toJob(j, &sd))
	}
	return out, nil
}

// Get 读一个定时任务。
func (s *Service) Get(ctx context.Context, p *engine.Principal, id int64) (Job, error) {
	j, sd, err := s.load(ctx, p, id)
	if err != nil {
		return Job{}, err
	}
	return s.toJob(j, sd), nil
}

// Create 新建定时任务（令牌需要 manage 权限）。
func (s *Service) Create(ctx context.Context, p *engine.Principal, in Input) (Job, error) {
	var out Job
	err := func() error {
		if !canManage(p) {
			return vfs.Errorf("job", "", vfs.ErrPermission, "没有管理定时任务的权限（令牌需要 manage）")
		}
		if in.Spec == nil || in.Schedule == nil {
			return vfs.Errorf("job", "", vfs.ErrInvalidConfig, "请填写任务定义与计划")
		}
		name := ""
		if in.Name != nil {
			name = strings.TrimSpace(*in.Name)
		}
		if len(name) > maxNameLen {
			return vfs.Errorf("job", "", vfs.ErrInvalidConfig, "名字过长")
		}
		tz := ""
		if in.Timezone != nil {
			tz = strings.TrimSpace(*in.Timezone)
		}
		if err := s.validate(ctx, p, in.Kind, *in.Spec, *in.Schedule, tz); err != nil {
			return err
		}
		uid := p.UserID
		existing, err := s.st.ListJobs(ctx, &uid)
		if err != nil {
			return err
		}
		if len(existing) >= MaxJobsPerUser {
			return vfs.Errorf("job", "", vfs.ErrQuotaExceeded, "定时任务最多 %d 个", MaxJobsPerUser)
		}
		sd := stored{Def: *in.Spec, Admin: p.IsAdmin, Local: p.LocalOwner, Name: p.Username}
		if p.Token != nil {
			sc := *p.Token
			sd.Scope = &sc
		}
		raw, _ := json.Marshal(sd)
		enabled := true
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		src := string(p.Source)
		if src == "" {
			src = string(engine.SourceLocal)
		}
		j := &store.Job{UserID: p.UserID, TokenID: p.TokenID, Name: name, Kind: in.Kind, Spec: raw, Schedule: strings.TrimSpace(*in.Schedule),
			Timezone: tz, Enabled: enabled, Source: src}
		if err := s.st.CreateJob(ctx, j); err != nil {
			return err
		}
		if j.Enabled {
			if err := s.schedule(j); err != nil {
				return err
			}
		}
		out = s.toJob(j, &sd)
		return nil
	}()
	s.eng.Audit(ctx, p, audit.ActJobCreate, specPath(in.Spec, true), specPath(in.Spec, false), 0, err, map[string]any{"job_id": out.ID, "kind": in.Kind})
	return out, err
}

func specPath(sp *Spec, src bool) string {
	if sp == nil {
		return ""
	}
	if src {
		return sp.Src
	}
	return sp.Dst
}

// Update 修改定时任务。
func (s *Service) Update(ctx context.Context, p *engine.Principal, id int64, in Input) (Job, error) {
	var out Job
	var j *store.Job
	err := func() error {
		if !canManage(p) {
			return vfs.Errorf("job", "", vfs.ErrPermission, "没有管理定时任务的权限（令牌需要 manage）")
		}
		var sd *stored
		var err error
		j, sd, err = s.load(ctx, p, id)
		if err != nil {
			return err
		}
		if p.Token != nil && j.TokenID != p.TokenID && !owner(p) {
			return vfs.Errorf("job", "", vfs.ErrPermission, "只能修改本令牌创建的定时任务")
		}
		if in.Name != nil {
			name := strings.TrimSpace(*in.Name)
			if len(name) > maxNameLen {
				return vfs.Errorf("job", "", vfs.ErrInvalidConfig, "名字过长")
			}
			j.Name = name
		}
		if in.Kind != "" {
			j.Kind = in.Kind
		}
		if in.Spec != nil {
			sd.Def = *in.Spec
		}
		if in.Schedule != nil {
			j.Schedule = strings.TrimSpace(*in.Schedule)
		}
		if in.Timezone != nil {
			j.Timezone = strings.TrimSpace(*in.Timezone)
		}
		if in.Enabled != nil {
			j.Enabled = *in.Enabled
		}
		// 以修改者的身份重新检查（不能借修改扩大别人创建的任务的范围）
		if err := s.validate(ctx, p, j.Kind, sd.Def, j.Schedule, j.Timezone); err != nil {
			return err
		}
		raw, _ := json.Marshal(sd)
		j.Spec = raw
		if err := s.st.UpdateJob(ctx, j); err != nil {
			return err
		}
		if j.Enabled {
			if err := s.schedule(j); err != nil {
				return err
			}
		} else {
			s.unschedule(j.ID)
		}
		out = s.toJob(j, sd)
		return nil
	}()
	s.eng.Audit(ctx, p, audit.ActJobEdit, "", "", 0, err, map[string]any{"job_id": id})
	return out, err
}

// Delete 删除定时任务（运行记录一并删除；正在运行的传输任务不受影响）。
func (s *Service) Delete(ctx context.Context, p *engine.Principal, id int64) error {
	err := func() error {
		if !canManage(p) {
			return vfs.Errorf("job", "", vfs.ErrPermission, "没有管理定时任务的权限（令牌需要 manage）")
		}
		j, _, err := s.load(ctx, p, id)
		if err != nil {
			return err
		}
		if p.Token != nil && j.TokenID != p.TokenID && !owner(p) {
			return vfs.Errorf("job", "", vfs.ErrPermission, "只能删除本令牌创建的定时任务")
		}
		s.unschedule(id)
		return s.st.DeleteJob(ctx, id)
	}()
	s.eng.Audit(ctx, p, audit.ActJobRemove, "", "", 0, err, map[string]any{"job_id": id})
	return err
}

// Run 立即运行一次（不等结束）。返回这次运行的记录（state=running 或 skipped）。
func (s *Service) Run(ctx context.Context, p *engine.Principal, id int64) (store.JobRun, error) {
	var run store.JobRun
	err := func() error {
		if !canManage(p) {
			return vfs.Errorf("job", "", vfs.ErrPermission, "没有管理定时任务的权限（令牌需要 manage）")
		}
		if _, _, err := s.load(ctx, p, id); err != nil {
			return err
		}
		r, err := s.start(id, "manual")
		if err != nil {
			return err
		}
		run = *r
		return nil
	}()
	s.eng.Audit(ctx, p, audit.ActJobRun, "", "", 0, err, map[string]any{"job_id": id, "task_id": run.TaskID})
	return run, err
}

// Runs 列出运行记录（新的在前）；cursor 为上一页最后一条的 ID。
func (s *Service) Runs(ctx context.Context, p *engine.Principal, id int64, limit int, cursor int64) ([]*store.JobRun, int64, error) {
	if _, _, err := s.load(ctx, p, id); err != nil {
		return nil, 0, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	list, err := s.st.ListJobRuns(ctx, id, cursor, limit)
	if err != nil {
		return nil, 0, err
	}
	var next int64
	if len(list) == limit {
		next = list[len(list)-1].ID
	}
	if list == nil {
		list = []*store.JobRun{}
	}
	return list, next, nil
}

// ---------- 运行 ----------

func (s *Service) trigger(id int64, trig string) {
	if _, err := s.start(id, trig); err != nil {
		s.log.Warn("定时任务启动失败", "job", id, "error", err)
	}
}

// start 开始一次运行：创建运行记录与传输任务，后台等待结束。上一次还没结束时记一条 skipped。
func (s *Service) start(id int64, trig string) (*store.JobRun, error) {
	ctx := s.ctx
	j, err := s.st.JobByID(ctx, id)
	if err != nil {
		return nil, err
	}
	var sd stored
	if err := json.Unmarshal(j.Spec, &sd); err != nil {
		return nil, vfs.Errorf("job", "", vfs.ErrInvalidConfig, "定时任务定义损坏")
	}
	run := &store.JobRun{JobID: id, Trigger: trig, State: "running", Started: time.Now()}
	s.mu.Lock()
	busy := s.running[id]
	if !busy {
		s.running[id] = true
	}
	s.mu.Unlock()
	if !busy {
		if active, err := s.st.ListTasks(ctx, store.TaskFilter{JobID: id, States: []string{transfer.StateQueued, transfer.StateRunning}, Limit: 1}); err == nil && len(active) > 0 {
			busy = true
			s.clearRunning(id)
		}
	}
	if busy {
		run.State, run.Error, run.Finished = "skipped", "上一次运行尚未结束", time.Now()
		if err := s.st.CreateJobRun(ctx, run); err != nil {
			return nil, err
		}
		return run, nil
	}
	if err := s.st.CreateJobRun(ctx, run); err != nil {
		s.clearRunning(id)
		return nil, err
	}
	fail := func(err error) (*store.JobRun, error) {
		run.State, run.Error = transfer.StateFailed, errText(err)
		_ = s.st.FinishJobRun(ctx, run)
		_ = s.st.SetJobRunInfo(ctx, id, run.Started, s.nextRun(id), run.State)
		s.clearRunning(id)
		return run, nil
	}
	p, err := s.principalFor(ctx, j, &sd)
	if err != nil {
		return fail(err)
	}
	loc, err := s.tzOf(j.Timezone)
	if err != nil {
		return fail(err)
	}
	ts, err := s.taskSpec(j.Kind, sd.Def, loc, run.Started)
	if err != nil {
		return fail(err)
	}
	if j.Kind == KindBackup {
		// 源是单个文件时放进时间戳目录里
		if t, err := s.eng.Locate(ctx, p, ts.Src, engine.PermRead); err == nil {
			if ve, err := t.Stat(ctx); err == nil && !ve.IsDir {
				ts.Dst += "/" + t.Name()
			}
		}
	}
	task, err := s.tr.CreateForJob(ctx, p, ts, id)
	if err != nil {
		return fail(err)
	}
	run.TaskID = task.ID
	if _, err := s.st.Exec(ctx, `UPDATE job_runs SET task_id = ? WHERE id = ?`, task.ID, run.ID); err != nil {
		s.log.Warn("记录定时任务的传输任务失败", "job", id, "error", err)
	}
	_ = s.st.SetJobRunInfo(ctx, id, run.Started, s.nextRun(id), "running")
	// 先取快照再启动：finishRun 在后台协程里会改 run（状态、计数、失败列表），
	// 返回给调用方的必须是独立副本，不能与等待协程共享同一个 *store.JobRun
	out := *run
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		// finishRun 在写结果之前自己清标记；这里兜底处理提前返回的情况
		if !s.finishRun(s.ctx, j, run, &sd) {
			s.clearRunning(id)
		}
	}()
	return &out, nil
}

// finishRun 等传输任务结束后写运行结果；backup 成功后按保留策略清理旧备份。
// 返回 true 表示已清除运行中标记并写入结果。
func (s *Service) finishRun(ctx context.Context, j *store.Job, run *store.JobRun, sd *stored) bool {
	sys := &engine.Principal{LocalOwner: true, Source: engine.SourceSystem}
	var task engine.Task
	for {
		t, err := s.tr.Wait(ctx, sys, run.TaskID, runWaitInterval)
		if err != nil {
			if ctx.Err() != nil {
				return false
			}
			run.State, run.Error = transfer.StateFailed, errText(err)
			break
		}
		if t.State == transfer.StateDone || t.State == transfer.StateFailed || t.State == transfer.StateCanceled {
			task = t
			run.State, run.Error = t.State, t.Error
			break
		}
		if ctx.Err() != nil {
			return false // 守护进程退出：记录保持 running，下次启动接着等
		}
	}
	run.Files, run.Bytes, run.FilesFailed = task.FilesDone, task.BytesDone, task.FilesFail
	for _, f := range task.Failures {
		run.Failures = append(run.Failures, store.Failure{Path: f.Path, Error: f.Error})
	}
	if sd == nil {
		var x stored
		if err := json.Unmarshal(j.Spec, &x); err == nil {
			sd = &x
		}
	}
	if run.State == transfer.StateDone && j.Kind == KindBackup && sd != nil && (sd.Def.Keep > 0 || sd.Def.KeepDays > 0) {
		if p, err := s.principalFor(ctx, j, sd); err == nil {
			for _, f := range s.pruneBackups(ctx, p, j, sd.Def) {
				run.Failures = append(run.Failures, f)
			}
		}
	}
	run.Finished = time.Now()
	// 先清运行中标记再写结果：调用方看到「已结束」时必须已经可以开始下一次运行
	s.clearRunning(j.ID)
	if err := s.st.FinishJobRun(context.WithoutCancel(ctx), run); err != nil {
		s.log.Warn("写定时任务运行记录失败", "job", j.ID, "error", err)
	}
	_ = s.st.SetJobRunInfo(context.WithoutCancel(ctx), j.ID, run.Started, s.nextRun(j.ID), run.State)
	return true
}

// pruneBackups 按保留策略删除旧的时间戳备份目录（进回收站），返回失败列表。
func (s *Service) pruneBackups(ctx context.Context, p *engine.Principal, j *store.Job, d Spec) []store.Failure {
	root, err := s.eng.Locate(ctx, p, d.Dst, engine.PermRead)
	if err != nil {
		return []store.Failure{{Path: d.Dst, Error: errText(err)}}
	}
	kids, err := root.ListAll(ctx, 0)
	if err != nil {
		return []store.Failure{{Path: d.Dst, Error: errText(err)}}
	}
	loc, _ := s.tzOf(j.Timezone)
	type bk struct {
		name string
		at   time.Time
	}
	var list []bk
	for _, k := range kids {
		name := vfs.Base(k.Path)
		if !k.IsDir || !backupDirRe.MatchString(name) {
			continue
		}
		at, err := time.ParseInLocation(backupLayout, name, loc)
		if err != nil {
			continue
		}
		list = append(list, bk{name, at})
	}
	sort.Slice(list, func(i, k int) bool { return list[i].at.After(list[k].at) })
	now := time.Now()
	var out []store.Failure
	for i, b := range list {
		keep := true
		if d.Keep > 0 && i >= d.Keep {
			keep = false
		}
		if d.KeepDays > 0 && now.Sub(b.at) > time.Duration(d.KeepDays)*24*time.Hour {
			keep = false
		}
		if d.Keep > 0 && d.KeepDays > 0 {
			// 两个条件都给了：超出份数或超出天数都删，但至少保留最新一份
			keep = i == 0 || keep
		}
		if keep {
			continue
		}
		t, err := root.Child(b.name)
		if err == nil {
			err = t.Delete(ctx, p, false)
		}
		if err != nil {
			out = append(out, store.Failure{Path: strings.TrimRight(d.Dst, "/") + "/" + b.name, Error: errText(err)})
		}
	}
	return out
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	var ve *vfs.Error
	if errors.As(err, &ve) && ve.Message != "" {
		return ve.Message
	}
	if k := vfs.KindOf(err); k != nil {
		return k.Error()
	}
	return "运行失败"
}
