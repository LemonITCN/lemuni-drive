package mcpserver

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 本机文件桥：host_list_dir、upload_from_host、download_to_host、upload_from_url。
// 传输任务：transfer、list_tasks、get_task、wait_task、cancel_task、retry_task。

const maxWait = 10 * time.Minute

func hostTools() []*tool {
	hostPath := func(what string) map[string]any {
		return str(d(what+"：守护进程所在机器上的绝对路径（令牌必须授予该目录）", what+": absolute path on the daemon's machine (must be granted to the token)"))
	}
	return []*tool{
		{
			name: "host_list_dir", title: "列本机目录", readOnly: true,
			zh:     "列出守护进程所在机器上的本机目录（只能访问令牌授予的本机路径；不传 path 时为主目录）。用于找到要上传的本机文件或下载的落地位置。",
			en:     "List a folder on the daemon's machine (only host paths granted to the token; defaults to the home folder). Use it to find local files to upload or where to download.",
			schema: obj(props{"path": hostPath("本机目录"), "limit": pLimit(500, 1000), "cursor": pCursor}),
			run:    hostListDir,
		},
		{
			name: "upload_from_host", title: "从本机上传", write: true, openWorld: false,
			zh: "把守护进程所在机器上的文件或目录（递归）上传到存储，作为传输任务执行（大文件分片、断点续传、哈希校验）。dst 为目标完整路径；src 是目录时 dst 为目标目录。" +
				"可用 include / exclude 通配、大小与修改时间过滤；delete_source=true 上传成功后删除本机源文件（需要本机路径的写权限）。例如把打包好的程序上传到 OSS 的发布目录。",
			en: "Upload a file or folder (recursively) from the daemon's machine to a storage as a transfer task (multipart, resumable, verified). dst is the full target path (the target folder when src is a folder). " +
				"Filter with include / exclude globs, size and time; delete_source=true removes local files after a successful upload (needs host write permission).",
			schema: obj(props{
				"src": hostPath("本机源路径"), "dst": pPath("目标"), "conflict": pConflict,
				"include": pInclude, "exclude": pExclude, "min_size": pMinSize, "max_size": pMaxSize,
				"modified_after": pModAfter, "modified_before": pModBefore,
				"delete_source": boolean(d("上传成功后删除本机源文件", "delete local source files after a successful upload")),
				"wait_seconds":  pWait,
			}, "src", "dst"),
			run: uploadFromHost,
		},
		{
			name: "download_to_host", title: "下载到本机", write: true,
			zh: "把存储里的文件或目录（递归）下载到守护进程所在机器（只能写到令牌授予写权限的本机路径），作为传输任务执行，支持断点续传。",
			en: "Download a file or folder (recursively) from a storage to the daemon's machine (only into host paths granted for writing), as a resumable transfer task.",
			schema: obj(props{
				"src": pPath("源"), "dst": hostPath("本机目标路径"), "conflict": pConflict,
				"include": pInclude, "exclude": pExclude, "wait_seconds": pWait,
			}, "src", "dst"),
			run: downloadToHost,
		},
		{
			name: "upload_from_url", title: "从网址上传", write: true, openWorld: true,
			zh: "下载一个 http / https 网址的内容并保存到存储（传输任务）。只允许公网地址（内网、回环、云元数据地址会被拒绝），网址里不能带用户名密码。dst 是目标文件完整路径，或已存在的目录（文件名取自网址）。",
			en: "Fetch an http / https URL into a storage (transfer task). Only public addresses are allowed (private, loopback and cloud metadata addresses are refused); no credentials in the URL. dst is the full target file path or an existing folder.",
			schema: obj(props{
				"url": str(d("http 或 https 网址", "http or https URL")), "dst": pPath("目标"), "conflict": pConflict, "wait_seconds": pWait,
			}, "url", "dst"),
			run: uploadFromURL,
		},
	}
}

func taskTools() []*tool {
	pID := str(d("任务 ID", "task ID"))
	return []*tool{
		{
			name: "transfer", title: "传输", write: true, destructive: true,
			zh: "在任意两处之间创建传输任务：copy 复制、move 移动（复制成功后删除源）、sync 单向同步（目标与源一致；mirror=true 时目标多出的文件删除进回收站）。递归处理目录，可跨存储、跨远程服务器。" +
				"src、dst 都是统一路径，dst 为目标完整路径。冲突策略默认 error（sync 默认跳过相同、覆盖不同）。返回任务；带 wait_seconds 可等待完成。",
			en: "Create a transfer between any two places: copy, move (source deleted after a successful copy) or sync (one-way; mirror=true trashes extra files in the target). Directories are recursive, across storages and remote servers. " +
				"src and dst are unified paths, dst is the full target path. Conflict defaults to error (sync skips identical and overwrites changed files). Returns the task; wait_seconds waits for it.",
			schema: obj(props{
				"kind":     enum(d("任务类型", "task kind"), "copy", "move", "sync"),
				"src":      pPath("源"),
				"dst":      pPath("目标（完整路径）"),
				"conflict": enum(d("目标已存在时：error（默认）、overwrite、skip、rename，或 update（相同跳过、不同覆盖）", "when the target exists: error (default), overwrite, skip, rename, or update (skip identical, overwrite changed)"), "error", "overwrite", "skip", "rename", "update"),
				"include":  pInclude, "exclude": pExclude, "min_size": pMinSize, "max_size": pMaxSize,
				"modified_after": pModAfter, "modified_before": pModBefore,
				"mirror":       boolean(d("sync：删除目标里源没有的文件（进回收站）", "sync: trash files in the target that are not in the source")),
				"wait_seconds": pWait,
			}, "kind", "src", "dst"),
			run: transferTool,
		},
		{
			name: "list_tasks", title: "列出传输任务", readOnly: true,
			zh:     "列出传输任务（最新在前），可按状态过滤：queued / running / done / failed / canceled。",
			en:     "List transfer tasks (newest first), optionally by state: queued / running / done / failed / canceled.",
			schema: obj(props{"state": enum(d("状态", "state"), "queued", "running", "done", "failed", "canceled"), "limit": pLimit(50, 200), "cursor": pCursor}),
			run:    listTasks,
		},
		{
			name: "get_task", title: "查看任务", readOnly: true,
			zh:     "查看传输任务的进度：文件数、字节数、速度、失败明细。",
			en:     "Show a transfer task's progress: files, bytes, speed and failures.",
			schema: obj(props{"id": pID}, "id"),
			run:    getTask,
		},
		{
			name: "wait_task", title: "等待任务", readOnly: true,
			zh:     "等待传输任务结束（done / failed / canceled），最多等 timeout_seconds 秒（默认并且最多 600）。超时返回当前进度与 finished=false，可以再次调用继续等。",
			en:     "Wait until a task ends (done / failed / canceled), at most timeout_seconds (default and max 600). On timeout returns the progress with finished=false; call again to keep waiting.",
			schema: obj(props{"id": pID, "timeout_seconds": integer(d("最长等待秒数（1–600）", "max seconds to wait (1-600)"), 1, 600)}, "id"),
			run:    waitTask,
		},
		{
			name: "cancel_task", title: "取消任务", write: true, destructive: true,
			zh:     "取消排队中或进行中的传输任务（已完成的文件保留）。",
			en:     "Cancel a queued or running task (files already transferred are kept).",
			schema: obj(props{"id": pID}, "id"),
			run:    cancelTask,
		},
		{
			name: "retry_task", title: "重试任务", write: true,
			zh:     "重试失败或已取消的传输任务（已完成的文件与分片不会重传）。",
			en:     "Retry a failed or canceled task (finished files and parts are not re-sent).",
			schema: obj(props{"id": pID}, "id"),
			run:    retryTask,
		},
	}
}

func (c *call) tasks() (engine.Tasks, error) {
	if c.cfg.Tasks == nil {
		return nil, notSupported("传输任务")
	}
	return c.cfg.Tasks, nil
}

// maybeWait 按 wait_seconds 等待任务结束；不等或超时都返回任务当前状态。
func (c *call) maybeWait(t engine.Task, secs int) (engine.Task, error) {
	if secs <= 0 || terminal(t.State) {
		return t, nil
	}
	ts, err := c.tasks()
	if err != nil {
		return t, nil
	}
	w := time.Duration(secs) * time.Second
	if w > maxWait {
		w = maxWait
	}
	nt, err := ts.Wait(c.ctx, c.p, t.ID, w)
	if err != nil {
		if errors.Is(err, c.ctx.Err()) && c.ctx.Err() != nil {
			return t, err
		}
		return t, nil
	}
	return nt, nil
}

func terminal(state string) bool { return state == "done" || state == "failed" || state == "canceled" }

// ---------- 本机文件桥 ----------

type hostEntry struct {
	Path    string    `json:"path"`
	Name    string    `json:"name"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	Symlink bool      `json:"symlink,omitempty"`
}

// hostCheck 解析本机路径（解开符号链接）并检查令牌对它的本机权限。
func (c *call) hostCheck(raw string, need engine.Perm) (string, error) {
	if !c.p.HostAllowed() {
		return "", apierr.New(apierr.CodePermission, "令牌没有本机文件权限（需要在令牌里授予本机目录）")
	}
	if raw == "" || !filepath.IsAbs(raw) {
		return "", apierr.New(apierr.CodeInvalidPath, "本机路径必须是绝对路径")
	}
	real, err := tokens.ResolveHostPath(raw)
	if err != nil {
		return "", apierr.New(apierr.CodeInvalidPath, "本机路径不正确")
	}
	if tokens.HostPerm(c.p.Token, real) < need {
		if need >= engine.PermWrite {
			return "", apierr.New(apierr.CodePermission, "令牌没有这个本机路径的写权限")
		}
		return "", apierr.New(apierr.CodePermission, "令牌没有这个本机路径的权限")
	}
	return real, nil
}

func hostListDir(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path   string `json:"path"`
		Limit  int    `json:"limit"`
		Cursor string `json:"cursor"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if in.Path == "" {
		in.Path = c.cfg.Home
		if in.Path == "" {
			in.Path, _ = os.UserHomeDir()
		}
	}
	real, err := c.hostCheck(in.Path, engine.PermRead)
	if err != nil {
		return nil, err
	}
	off, err := offsetCursor(in.Cursor, "h:")
	if err != nil {
		return nil, err
	}
	limit := clampLimit(in.Limit, 500, 1000)
	des, err := os.ReadDir(real)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			return nil, apierr.NotFound("本机目录")
		case errors.Is(err, os.ErrPermission):
			return nil, apierr.New(apierr.CodePermission, "守护进程没有读取这个目录的权限")
		default:
			return nil, apierr.New(apierr.CodeNotDir, "不是可读取的目录")
		}
	}
	sort.Slice(des, func(i, j int) bool { return des[i].Name() < des[j].Name() })
	var all []hostEntry
	for _, de := range des {
		e := hostEntry{Path: filepath.Join(real, de.Name()), Name: de.Name(), IsDir: de.IsDir(), Symlink: de.Type()&os.ModeSymlink != 0}
		all = append(all, e)
	}
	items, next := pageSlice(all, off, limit, "h:")
	for i := range items {
		if fi, err := os.Lstat(items[i].Path); err == nil {
			items[i].ModTime = fi.ModTime()
			if !items[i].IsDir {
				items[i].Size = fi.Size()
			}
		}
	}
	return ok(map[string]any{"path": real, "items": nonNil(items), "next_cursor": next})
}

type filterArgs struct {
	Include        []string `json:"include"`
	Exclude        []string `json:"exclude"`
	MinSize        int64    `json:"min_size"`
	MaxSize        int64    `json:"max_size"`
	ModifiedAfter  string   `json:"modified_after"`
	ModifiedBefore string   `json:"modified_before"`
}

func (f filterArgs) apply(spec *engine.TaskSpec) error {
	if f.MinSize < 0 || f.MaxSize < 0 {
		return apierr.BadRequest("min_size / max_size 不能为负数")
	}
	a, err := parseTime("modified_after", f.ModifiedAfter)
	if err != nil {
		return err
	}
	b, err := parseTime("modified_before", f.ModifiedBefore)
	if err != nil {
		return err
	}
	spec.Include, spec.Exclude, spec.MinSize, spec.MaxSize, spec.ModifiedAfter, spec.ModifiedBefore = f.Include, f.Exclude, f.MinSize, f.MaxSize, a, b
	return nil
}

// createTask 建任务并按需等待。
func (c *call) createTask(spec engine.TaskSpec, wait int) (*result, error) {
	ts, err := c.tasks()
	if err != nil {
		return nil, err
	}
	t, err := ts.Create(c.ctx, c.p, spec)
	if err != nil {
		return nil, err
	}
	t, err = c.maybeWait(t, wait)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"task": t, "finished": terminal(t.State)})
}

func uploadFromHost(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Src          string `json:"src"`
		Dst          string `json:"dst"`
		Conflict     string `json:"conflict"`
		DeleteSource bool   `json:"delete_source"`
		WaitSeconds  int    `json:"wait_seconds"`
		filterArgs
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	need := engine.PermRead
	if in.DeleteSource {
		need = engine.PermWrite
	}
	if _, err := c.hostCheck(in.Src, need); err != nil {
		return nil, err
	}
	cf, err := parseConflict(in.Conflict, engine.ConflictError)
	if err != nil {
		return nil, err
	}
	spec := engine.TaskSpec{Kind: "upload", Src: in.Src, Dst: in.Dst, Conflict: cf, DeleteSource: in.DeleteSource}
	if err := in.filterArgs.apply(&spec); err != nil {
		return nil, err
	}
	return c.createTask(spec, in.WaitSeconds)
}

func downloadToHost(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Src         string   `json:"src"`
		Dst         string   `json:"dst"`
		Conflict    string   `json:"conflict"`
		Include     []string `json:"include"`
		Exclude     []string `json:"exclude"`
		WaitSeconds int      `json:"wait_seconds"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if _, err := c.hostCheck(in.Dst, engine.PermWrite); err != nil {
		return nil, err
	}
	cf, err := parseConflict(in.Conflict, engine.ConflictError)
	if err != nil {
		return nil, err
	}
	return c.createTask(engine.TaskSpec{Kind: "download", Src: in.Src, Dst: in.Dst, Conflict: cf, Include: in.Include, Exclude: in.Exclude}, in.WaitSeconds)
}

func uploadFromURL(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		URL         string `json:"url"`
		Dst         string `json:"dst"`
		Conflict    string `json:"conflict"`
		WaitSeconds int    `json:"wait_seconds"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, apierr.BadRequest("url 必须是 http 或 https 网址")
	}
	if u.User != nil {
		return nil, apierr.BadRequest("网址里不能带用户名或密码")
	}
	cf, err := parseConflict(in.Conflict, engine.ConflictError)
	if err != nil {
		return nil, err
	}
	// 出站地址的防 SSRF 检查（只允许公网、DNS 解析后按实际 IP 校验）由传输引擎经 netsafe 完成
	return c.createTask(engine.TaskSpec{Kind: "fetch_url", Src: u.String(), Dst: in.Dst, Conflict: cf}, in.WaitSeconds)
}

// ---------- 传输任务 ----------

func transferTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Kind        string `json:"kind"`
		Src         string `json:"src"`
		Dst         string `json:"dst"`
		Conflict    string `json:"conflict"`
		Mirror      bool   `json:"mirror"`
		WaitSeconds int    `json:"wait_seconds"`
		filterArgs
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	switch in.Kind {
	case "copy", "move", "sync":
	default:
		return nil, apierr.BadRequest("kind 只能是 copy、move 或 sync（本机上传下载用 upload_from_host / download_to_host）")
	}
	if !strings.HasPrefix(in.Src, "/") || !strings.HasPrefix(in.Dst, "/") {
		return nil, apierr.New(apierr.CodeInvalidPath, "src 与 dst 必须是统一路径（以 / 开头）")
	}
	cf := engine.Conflict(in.Conflict)
	switch cf {
	case "", engine.ConflictError, engine.ConflictOverwrite, engine.ConflictSkip, engine.ConflictRename, engine.ConflictUpdate:
	default:
		return nil, apierr.BadRequest("conflict 只能是 error、overwrite、skip、rename 或 update")
	}
	if in.Mirror && in.Kind != "sync" {
		return nil, apierr.BadRequest("mirror 只用于 sync")
	}
	spec := engine.TaskSpec{Kind: in.Kind, Src: in.Src, Dst: in.Dst, Conflict: cf, Mirror: in.Mirror}
	if err := in.filterArgs.apply(&spec); err != nil {
		return nil, err
	}
	return c.createTask(spec, in.WaitSeconds)
}

// taskVisible 对 AI 隐藏涉及「对 AI 隐藏」的存储、或令牌授权范围之外路径的任务（任务列表本身按账号可见，这里再按令牌收窄）。
func (c *call) taskVisible(t engine.Task, hidden map[string]bool) bool {
	check := func(p string) bool {
		if hidden[firstSeg(p)] {
			return false
		}
		return tokens.PermAt(c.p.Token.Storages, p) >= engine.PermRead || tokens.CanTraverse(c.p.Token.Storages, p)
	}
	switch t.Spec.Kind {
	case "upload":
		return check(t.Spec.Dst)
	case "download":
		return check(t.Spec.Src)
	case "fetch_url":
		return check(t.Spec.Dst)
	case "delete":
		return check(t.Spec.Src)
	}
	return check(t.Spec.Src) && check(t.Spec.Dst)
}

func firstSeg(p string) string {
	p = strings.TrimPrefix(p, "/")
	if i := strings.IndexByte(p, '/'); i >= 0 {
		p = p[:i]
	}
	return strings.ToLower(p)
}

// hiddenNames 返回「对 AI 隐藏」的本机存储名（小写）。
func (c *call) hiddenNames() map[string]bool {
	out := map[string]bool{}
	if c.cfg.Store == nil {
		return out
	}
	zero := int64(0)
	list, err := c.cfg.Store.ListStorages(c.ctx, store.StorageFilter{RemoteID: &zero})
	if err != nil {
		return out
	}
	for _, s := range list {
		if s.HiddenAI {
			out[strings.ToLower(s.Name)] = true
		}
	}
	return out
}

func listTasks(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		State  string `json:"state"`
		Limit  int    `json:"limit"`
		Cursor string `json:"cursor"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	ts, err := c.tasks()
	if err != nil {
		return nil, err
	}
	limit := clampLimit(in.Limit, 50, 200)
	hidden := c.hiddenNames()
	var out []engine.Task
	cur, nextOut := in.Cursor, ""
	// 被过滤掉的任务不占页：最多多翻几页凑满
	for range 10 {
		list, next, err := ts.List(c.ctx, c.p, in.State, limit, cur)
		if err != nil {
			return nil, err
		}
		full := false
		for _, t := range list {
			if len(out) >= limit {
				full = true
				break
			}
			if c.taskVisible(t, hidden) {
				out = append(out, t)
			}
			nextOut = t.ID
		}
		if full {
			break
		}
		if next == "" {
			nextOut = ""
			break
		}
		cur, nextOut = next, next
		if len(out) >= limit {
			break
		}
	}
	return ok(newPage(out, nextOut))
}

func (c *call) loadTask(id string) (engine.Task, error) {
	ts, err := c.tasks()
	if err != nil {
		return engine.Task{}, err
	}
	t, err := ts.Get(c.ctx, c.p, id)
	if err != nil {
		return engine.Task{}, err
	}
	if !c.taskVisible(t, c.hiddenNames()) {
		return engine.Task{}, vfs.Errorf("task", id, vfs.ErrNotExist, "任务不存在")
	}
	return t, nil
}

type taskID struct {
	ID string `json:"id"`
}

func getTask(c *call, args json.RawMessage) (*result, error) {
	var in taskID
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	t, err := c.loadTask(in.ID)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"task": t, "finished": terminal(t.State)})
}

func waitTask(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		ID             string `json:"id"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if _, err := c.loadTask(in.ID); err != nil {
		return nil, err
	}
	w := time.Duration(in.TimeoutSeconds) * time.Second
	if w <= 0 || w > maxWait {
		w = maxWait
	}
	t, err := c.cfg.Tasks.Wait(c.ctx, c.p, in.ID, w)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"task": t, "finished": terminal(t.State)})
}

func cancelTask(c *call, args json.RawMessage) (*result, error) {
	var in taskID
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if _, err := c.loadTask(in.ID); err != nil {
		return nil, err
	}
	if err := c.cfg.Tasks.Cancel(c.ctx, c.p, in.ID); err != nil {
		return nil, err
	}
	c.cfg.Engine.Audit(c.ctx, c.p, "task.cancel", "", "", 0, nil, map[string]any{"task_id": in.ID})
	t, err := c.cfg.Tasks.Get(c.ctx, c.p, in.ID)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"task": t})
}

func retryTask(c *call, args json.RawMessage) (*result, error) {
	var in taskID
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	if _, err := c.loadTask(in.ID); err != nil {
		return nil, err
	}
	t, err := c.cfg.Tasks.Retry(c.ctx, c.p, in.ID)
	if err != nil {
		return nil, err
	}
	c.cfg.Engine.Audit(c.ctx, c.p, "task.retry", "", "", 0, nil, map[string]any{"task_id": in.ID})
	return ok(map[string]any{"task": t})
}
