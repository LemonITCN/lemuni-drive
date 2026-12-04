package mcpserver

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/jobs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

// 回收站：list_trash、restore_trash、purge_trash。
// 定时任务：list_jobs、create_job、update_job、delete_job、run_job、list_job_runs。

func trashTools() []*tool {
	return []*tool{
		{
			name: "list_trash", title: "列出回收站", readOnly: true,
			zh:     "列出回收站里的条目（原路径、删除者、删除时间、自动清空时间），可按存储过滤。",
			en:     "List trash items (original path, deleted by, deleted at, expiry), optionally for one storage.",
			schema: obj(props{"storage": str(d("只看这个存储（存储名）", "only this storage (name)")), "limit": pLimit(100, 1000), "cursor": pCursor}),
			run:    listTrash,
		},
		{
			name: "restore_trash", title: "从回收站恢复", write: true,
			zh:     "把回收站条目恢复到原路径；原路径已被占用时按 conflict 处理（默认 error，可用 rename）。",
			en:     "Restore a trash item to its original path; when that path is taken, conflict applies (default error, rename is useful).",
			schema: obj(props{"id": str(d("回收站条目 ID（list_trash 的 id）", "trash item ID from list_trash")), "conflict": pConflict}, "id"),
			run:    restoreTrash,
		},
		{
			name: "purge_trash", title: "彻底删除", write: true, destructive: true,
			zh:     "从回收站彻底删除一个条目（不可恢复）。需要令牌带 purge 权限。执行前请向用户确认。",
			en:     "Permanently delete one trash item (irreversible). Requires the purge permission. Confirm with the user first.",
			schema: obj(props{"id": str(d("回收站条目 ID", "trash item ID"))}, "id"),
			run:    purgeTrash,
		},
	}
}

func listTrash(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Storage string `json:"storage"`
		Limit   int    `json:"limit"`
		Cursor  string `json:"cursor"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	hidden := c.hiddenNames()
	st := strings.Trim(in.Storage, "/")
	if hidden[strings.ToLower(st)] {
		return nil, apierr.NotFound("存储 " + st)
	}
	list, next, err := c.cfg.Engine.Trash().List(c.ctx, c.p, st, clampLimit(in.Limit, 100, 1000), in.Cursor)
	if err != nil {
		return nil, err
	}
	out := list[:0:0]
	for _, it := range list {
		if !hidden[firstSeg(it.Path)] {
			out = append(out, it)
		}
	}
	return ok(newPage(out, next))
}

func restoreTrash(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		ID       string `json:"id"`
		Conflict string `json:"conflict"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	cf, err := parseConflict(in.Conflict, engine.ConflictError)
	if err != nil {
		return nil, err
	}
	ent, err := c.cfg.Engine.Trash().Restore(c.ctx, c.p, in.ID, cf)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"entry": ent})
}

func purgeTrash(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if !c.p.Token.Purge {
		return nil, apierr.New(apierr.CodePermission, "令牌没有 purge 权限，不能彻底删除")
	}
	if err := c.cfg.Engine.Trash().Purge(c.ctx, c.p, in.ID); err != nil {
		return nil, err
	}
	return ok(map[string]any{"purged": in.ID})
}

// ---------- 定时任务 ----------

func jobProps(create bool) props {
	p := props{
		"name": strMax(d("名字", "name"), 128),
		"kind": enum(d("类型：copy 复制（相同跳过）、sync 单向同步、backup 按时间戳目录归档并保留最近 N 份 / N 天、upload 本机目录 → 存储",
			"kind: copy (skip identical), sync (one-way), backup (timestamped folders, keep newest N copies / N days), upload (host folder -> storage)"),
			"copy", "sync", "backup", "upload"),
		"src": str(d("源：统一路径；upload 为守护进程所在机器的本机绝对路径（如 /var/log/app）", "source: unified path; for upload an absolute host path (e.g. /var/log/app)")),
		"dst": pPath("目标"),
		"schedule": str(d("计划：5 段 cron（分 时 日 月 周，如 \"0 2 * * *\" 每天 02:00）或 @every 1h（最短 1 分钟）、@daily 等",
			"schedule: 5-field cron (min hour dom month dow, e.g. \"0 2 * * *\" daily at 02:00) or @every 1h (min 1 minute), @daily...")),
		"timezone":        str(d("时区（IANA 名，如 Asia/Shanghai；默认守护进程设置）", "time zone (IANA name such as Asia/Shanghai; defaults to the daemon setting)")),
		"enabled":         boolean(d("启用（默认 true）", "enabled (default true)")),
		"include":         pInclude,
		"exclude":         pExclude,
		"min_size":        pMinSize,
		"max_size":        pMaxSize,
		"modified_within": str(d("只处理最近这段时间内修改过的文件，如 24h、7d", "only files modified within this period, e.g. 24h, 7d")),
		"keep_extra":      boolean(d("sync：保留目标里多出的文件（默认删除进回收站）", "sync: keep extra files in the target (default: trash them)")),
		"keep":            integer(d("backup：保留最近 N 份（0 表示不按份数清理）", "backup: keep the newest N copies (0 = no count limit)"), 0, 10000),
		"keep_days":       integer(d("backup：保留最近 N 天（0 表示不按天数清理）", "backup: keep copies of the last N days (0 = no age limit)"), 0, 36500),
		"delete_source":   boolean(d("upload：上传成功后删除本机源文件", "upload: delete local source files after upload")),
		"conflict":        enum(d("copy / upload 的冲突策略（默认 update：相同跳过、不同覆盖）", "conflict policy for copy / upload (default update: skip identical, overwrite changed)"), "update", "overwrite", "skip", "rename", "error"),
	}
	if !create {
		p["id"] = integer(d("定时任务 ID", "job ID"), 1, 0)
	}
	return p
}

type jobArgs struct {
	ID             int64    `json:"id"`
	Name           *string  `json:"name"`
	Kind           string   `json:"kind"`
	Src            *string  `json:"src"`
	Dst            *string  `json:"dst"`
	Schedule       *string  `json:"schedule"`
	Timezone       *string  `json:"timezone"`
	Enabled        *bool    `json:"enabled"`
	Include        []string `json:"include"`
	Exclude        []string `json:"exclude"`
	MinSize        *int64   `json:"min_size"`
	MaxSize        *int64   `json:"max_size"`
	ModifiedWithin *string  `json:"modified_within"`
	KeepExtra      *bool    `json:"keep_extra"`
	Keep           *int     `json:"keep"`
	KeepDays       *int     `json:"keep_days"`
	DeleteSource   *bool    `json:"delete_source"`
	Conflict       *string  `json:"conflict"`
}

// specChanged 判断是否传了任务定义里的任一字段。
func (a *jobArgs) specChanged() bool {
	return a.Src != nil || a.Dst != nil || a.Include != nil || a.Exclude != nil || a.MinSize != nil || a.MaxSize != nil ||
		a.ModifiedWithin != nil || a.KeepExtra != nil || a.Keep != nil || a.KeepDays != nil || a.DeleteSource != nil || a.Conflict != nil
}

// applySpec 把传入的字段合并进已有定义。
func (a *jobArgs) applySpec(sp *jobs.Spec) {
	if a.Src != nil {
		sp.Src = *a.Src
	}
	if a.Dst != nil {
		sp.Dst = *a.Dst
	}
	if a.Include != nil {
		sp.Include = a.Include
	}
	if a.Exclude != nil {
		sp.Exclude = a.Exclude
	}
	if a.MinSize != nil {
		sp.MinSize = *a.MinSize
	}
	if a.MaxSize != nil {
		sp.MaxSize = *a.MaxSize
	}
	if a.ModifiedWithin != nil {
		sp.ModifiedWithin = *a.ModifiedWithin
	}
	if a.KeepExtra != nil {
		sp.KeepExtra = *a.KeepExtra
	}
	if a.Keep != nil {
		sp.Keep = *a.Keep
	}
	if a.KeepDays != nil {
		sp.KeepDays = *a.KeepDays
	}
	if a.DeleteSource != nil {
		sp.DeleteSource = *a.DeleteSource
	}
	if a.Conflict != nil {
		sp.Conflict = engine.Conflict(*a.Conflict)
	}
}

func jobTools() []*tool {
	pID := integer(d("定时任务 ID", "job ID"), 1, 0)
	return []*tool{
		{
			name: "list_jobs", title: "列出定时任务", readOnly: true,
			zh:     "列出定时任务：类型、源、目标、计划、时区、是否启用、上次运行时间与结果、下次运行时间。",
			en:     "List scheduled jobs: kind, source, target, schedule, time zone, enabled, last run and result, next run.",
			schema: obj(nil),
			run:    listJobs,
		},
		{
			name: "create_job", title: "新建定时任务", write: true, manage: true,
			zh: "新建定时任务，按计划自动执行复制 / 同步 / 备份 / 上传。例如每天 02:00 把本机 /var/log/app 下的 *.log 上传到 /百度网盘/备份/日志：" +
				"kind=upload, src=/var/log/app, dst=/百度网盘/备份/日志, schedule=\"0 2 * * *\", include=[\"*.log\"]。保存前按你的权限校验源与目标。",
			en: "Create a scheduled job (copy / sync / backup / upload). E.g. upload *.log from /var/log/app to /baidu/backup/logs every day at 02:00: " +
				"kind=upload, src=/var/log/app, dst=/baidu/backup/logs, schedule=\"0 2 * * *\", include=[\"*.log\"]. Source and target are validated against your permissions.",
			schema: obj(jobProps(true), "kind", "src", "dst", "schedule"),
			run:    createJob,
		},
		{
			name: "update_job", title: "修改定时任务", write: true, manage: true, idempotent: true,
			zh:     "修改定时任务：只传要改的字段（任务定义里的字段会合并进原定义）；enabled=false 暂停。",
			en:     "Update a job: pass only the fields to change (definition fields are merged into the existing one); enabled=false pauses it.",
			schema: obj(jobProps(false), "id"),
			run:    updateJob,
		},
		{
			name: "delete_job", title: "删除定时任务", write: true, manage: true, destructive: true,
			zh:     "删除定时任务及其运行记录（已经产生的文件不受影响）。",
			en:     "Delete a job and its run history (files already produced are kept).",
			schema: obj(props{"id": pID}, "id"),
			run:    deleteJob,
		},
		{
			name: "run_job", title: "立即运行定时任务", write: true, manage: true,
			zh:     "立即运行一次定时任务（不等结束），返回运行记录与对应的传输任务 ID（可用 wait_task 等待）。上一次还没结束时本次记为 skipped。",
			en:     "Run a job now (does not wait). Returns the run record and its transfer task ID (use wait_task). If the previous run is still going, this run is recorded as skipped.",
			schema: obj(props{"id": pID}, "id"),
			run:    runJob,
		},
		{
			name: "list_job_runs", title: "定时任务运行记录", readOnly: true,
			zh:     "列出定时任务的运行记录（新的在前）：开始结束时间、状态、文件数、字节数、失败列表。",
			en:     "List a job's runs (newest first): start / end, state, files, bytes, failures.",
			schema: obj(props{"id": pID, "limit": pLimit(50, 1000), "cursor": pCursor}, "id"),
			run:    listJobRuns,
		},
	}
}

func (c *call) jobs() (*jobs.Service, error) {
	if c.cfg.Jobs == nil {
		return nil, notSupported("定时任务")
	}
	return c.cfg.Jobs, nil
}

func (c *call) jobVisible(j jobs.Job, hidden map[string]bool) bool {
	if j.Kind != "upload" && hidden[firstSeg(j.Spec.Src)] {
		return false
	}
	return !hidden[firstSeg(j.Spec.Dst)]
}

func listJobs(c *call, args json.RawMessage) (*result, error) {
	if err := decode(args, &struct{}{}); err != nil {
		return nil, err
	}
	js, err := c.jobs()
	if err != nil {
		return nil, err
	}
	list, err := js.List(c.ctx, c.p)
	if err != nil {
		return nil, err
	}
	hidden := c.hiddenNames()
	out := list[:0:0]
	for _, j := range list {
		if c.jobVisible(j, hidden) {
			out = append(out, j)
		}
	}
	return ok(newPage(out, ""))
}

func (c *call) getJob(id int64) (jobs.Job, error) {
	js, err := c.jobs()
	if err != nil {
		return jobs.Job{}, err
	}
	j, err := js.Get(c.ctx, c.p, id)
	if err != nil {
		return jobs.Job{}, err
	}
	if !c.jobVisible(j, c.hiddenNames()) {
		return jobs.Job{}, apierr.NotFound("定时任务")
	}
	return j, nil
}

func createJob(c *call, args json.RawMessage) (*result, error) {
	var in jobArgs
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	js, err := c.jobs()
	if err != nil {
		return nil, err
	}
	if in.ID != 0 {
		return nil, apierr.BadRequest("新建时不能传 id")
	}
	var sp jobs.Spec
	in.applySpec(&sp)
	j, err := js.Create(c.ctx, c.p, jobs.Input{Name: in.Name, Kind: in.Kind, Spec: &sp, Schedule: in.Schedule, Timezone: in.Timezone, Enabled: in.Enabled})
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"job": j})
}

func updateJob(c *call, args json.RawMessage) (*result, error) {
	var in jobArgs
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	js, err := c.jobs()
	if err != nil {
		return nil, err
	}
	cur, err := c.getJob(in.ID)
	if err != nil {
		return nil, err
	}
	upd := jobs.Input{Name: in.Name, Kind: in.Kind, Schedule: in.Schedule, Timezone: in.Timezone, Enabled: in.Enabled}
	if in.specChanged() {
		sp := cur.Spec
		in.applySpec(&sp)
		upd.Spec = &sp
	}
	j, err := js.Update(c.ctx, c.p, in.ID, upd)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"job": j})
}

type jobID struct {
	ID int64 `json:"id"`
}

func deleteJob(c *call, args json.RawMessage) (*result, error) {
	var in jobID
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if _, err := c.getJob(in.ID); err != nil {
		return nil, err
	}
	if err := c.cfg.Jobs.Delete(c.ctx, c.p, in.ID); err != nil {
		return nil, err
	}
	return ok(map[string]any{"deleted": in.ID})
}

func runJob(c *call, args json.RawMessage) (*result, error) {
	var in jobID
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if _, err := c.getJob(in.ID); err != nil {
		return nil, err
	}
	run, err := c.cfg.Jobs.Run(c.ctx, c.p, in.ID)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"run": run})
}

func listJobRuns(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		ID     int64  `json:"id"`
		Limit  int    `json:"limit"`
		Cursor string `json:"cursor"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if _, err := c.getJob(in.ID); err != nil {
		return nil, err
	}
	var cur int64
	if in.Cursor != "" {
		n, err := strconv.ParseInt(in.Cursor, 10, 64)
		if err != nil || n < 0 {
			return nil, apierr.BadRequest("cursor 不正确")
		}
		cur = n
	}
	list, next, err := c.cfg.Jobs.Runs(c.ctx, c.p, in.ID, clampLimit(in.Limit, 50, 1000), cur)
	if err != nil {
		return nil, err
	}
	nc := ""
	if next > 0 {
		nc = strconv.FormatInt(next, 10)
	}
	return ok(newPage[*store.JobRun](list, nc))
}
