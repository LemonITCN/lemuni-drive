package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// share_save：把别人分享里的条目转存到自己的存储（spec §8.4「转存」）。
//
//   - 同网盘（spec.Share.Staged=false）：Opener 就是目标存储，网盘服务端转存到目标目录，不经本机流量；
//   - 跨网盘（Staged=true）：先转存到 Opener（中转存储）的 /.lemuni-staging/<任务 ID>/，再用普通跨存储复制（copyLike）
//     搬到目标，全部成功后直接删除中转目录（不进回收站）；失败、取消时保留中转目录并在结果里写明，重试从断点继续。
//
// 断点：已转存的分享条目（按分享内路径）、转存阶段是否完成、复制阶段已完成的文件（与 copy 任务同一份 Done）。
// 提取码用字段加密存在断点里（AAD = tasks + 任务 ID + share_password），任务结束 7 天后清除。

// SharePasswordRetention 是任务结束后提取码保留多久（之后清除，重试需要重新发起转存）。
const SharePasswordRetention = 7 * 24 * time.Hour

// 阶段。
const (
	phaseSaving  = "saving"
	phaseCopying = "copying"
	phaseCleanup = "cleanup"
	phaseDone    = "done"
)

// shareState 是 share_save 的断点与结果。
type shareState struct {
	Phase       string          `json:"phase,omitempty"`
	SavedDone   bool            `json:"saved_done,omitempty"` // 网盘服务端转存阶段已完成
	DoneEntries map[string]bool `json:"done_entries,omitempty"`
	Saved       []string        `json:"saved,omitempty"`
	Skipped     []string        `json:"skipped,omitempty"`
	Notes       []string        `json:"notes,omitempty"`
	StagingDir  string          `json:"staging_dir,omitempty"`
	Kept        bool            `json:"kept,omitempty"`
	// SaveFailures 是转存阶段的失败（复制阶段会重置失败列表，结束时再并回去）。
	SaveFailures []store.Failure `json:"save_failures,omitempty"`
}

func (st *shareState) result(staged bool) *engine.ShareTaskResult {
	if st == nil {
		return &engine.ShareTaskResult{Staged: staged}
	}
	return &engine.ShareTaskResult{Phase: st.Phase, Saved: append([]string(nil), st.Saved...), Skipped: append([]string(nil), st.Skipped...),
		Staged: staged, StagingDir: st.StagingDir, StagingKept: st.Kept, Notes: append([]string(nil), st.Notes...)}
}

func shareAAD(id string) string { return crypt.AAD("tasks", id, "share_password") }

// Shares 返回分享链接服务（接口层与 MCP 用）。
func (m *Manager) Shares() *sharelink.Service { return m.shares }

// CreateShareSave 实现 sharelink.TaskCreator：创建 share_save 任务，提取码加密保存在断点里。
func (m *Manager) CreateShareSave(ctx context.Context, p *engine.Principal, spec engine.TaskSpec, password string) (engine.Task, error) {
	if spec.Kind != "share_save" || spec.Share == nil {
		return engine.Task{}, vfs.Errorf("task", "", vfs.ErrInvalidConfig, "不是分享转存任务")
	}
	return m.createWith(ctx, p, spec, 0, password)
}

// shareResultOf 从断点里取 share_save 的结果（不含提取码）。
func shareResultOf(t *store.Task, spec engine.TaskSpec) *engine.ShareTaskResult {
	if t.Kind != "share_save" {
		return nil
	}
	var cp checkpoint
	_ = json.Unmarshal(t.Checkpoint, &cp)
	staged := spec.Share != nil && spec.Share.Staged
	return cp.Share.result(staged)
}

// purgeSharePasswords 清除结束超过 7 天的 share_save 任务里保存的提取码。
func (m *Manager) purgeSharePasswords(ctx context.Context) {
	cut := m.st.Now().Add(-SharePasswordRetention)
	before := ""
	for {
		list, err := m.st.ListTasks(ctx, store.TaskFilter{States: []string{StateDone, StateFailed, StateCanceled}, Before: before, Limit: 500})
		if err != nil {
			return
		}
		for _, t := range list {
			if t.Kind != "share_save" || t.Finished.IsZero() || t.Finished.After(cut) {
				continue
			}
			var cp checkpoint
			if json.Unmarshal(t.Checkpoint, &cp) != nil || cp.SharePwd == "" {
				continue
			}
			m.mu.Lock()
			_, running := m.runs[t.ID]
			m.mu.Unlock()
			if running {
				continue
			}
			cp.SharePwd, cp.SharePwdCleared = "", true
			b, _ := json.Marshal(cp)
			t.Checkpoint = b
			if err := m.st.SaveTask(ctx, t); err != nil {
				m.log.Warn("清除任务提取码失败", "task", t.ID, "error", err)
			}
		}
		if len(list) < 500 {
			return
		}
		before = list[len(list)-1].ID
	}
}

// ---------- 执行 ----------

func (r *run) shareStateLocked() *shareState {
	if r.cp.Share == nil {
		r.cp.Share = &shareState{}
	}
	return r.cp.Share
}

func (r *run) setPhase(ph string) {
	r.mu.Lock()
	r.shareStateLocked().Phase = ph
	r.dirty = true
	r.mu.Unlock()
	r.save(true)
}

func (r *run) shareNote(n string) {
	r.mu.Lock()
	st := r.shareStateLocked()
	for _, x := range st.Notes {
		if x == n {
			r.mu.Unlock()
			return
		}
	}
	if len(st.Notes) < 50 {
		st.Notes = append(st.Notes, n)
	}
	r.dirty = true
	r.mu.Unlock()
}

// sharePassword 解出断点里的提取码。
func (r *run) sharePassword() (string, bool, error) {
	r.mu.Lock()
	sealed, cleared := r.cp.SharePwd, r.cp.SharePwdCleared
	r.mu.Unlock()
	if sealed == "" {
		return "", cleared, nil
	}
	pwd, err := r.m.st.Box().Open(sealed, shareAAD(r.id))
	if err != nil {
		return "", false, vfs.Errorf("task", "", vfs.ErrInvalidConfig, "任务里保存的提取码无法解密")
	}
	return pwd, false, nil
}

// execShare 执行 share_save 任务。
func (r *run) execShare(f *filter) error {
	ctx, p, spec := r.ctx, r.p, r.spec
	sh := spec.Share
	if sh == nil || r.m.shares == nil {
		return vfs.Errorf("task", "", vfs.ErrInvalidConfig, "任务定义损坏")
	}
	pwd, cleared, err := r.sharePassword()
	if err != nil {
		return err
	}
	link := sharelink.TaskLink(spec, pwd)
	// 同网盘时只用 Opener 的身份打开分享（要求 read），写入的是目标目录；跨网盘时要往中转目录写（要求 write）
	needOpener := engine.PermRead
	if sh.Staged {
		needOpener = engine.PermWrite
	}
	opener, err := r.m.eng.Locate(ctx, p, "/"+sh.Opener, needOpener)
	if err != nil {
		return err
	}
	dst, err := r.m.eng.Locate(ctx, p, spec.Dst, engine.PermWrite)
	if err != nil {
		return err
	}
	keys := map[string]int{opener.StorageKey(): opener.Concurrency(), dst.StorageKey(): dst.Concurrency()}
	if err := r.waitSlot(keys); err != nil {
		return err
	}
	saveRoot := dst
	var staging *engine.Target
	if sh.Staged {
		staging, err = opener.Child(strings.TrimPrefix(sharelink.StagingRoot, "/") + "/" + r.id)
		if err != nil {
			return err
		}
		r.mu.Lock()
		r.shareStateLocked().StagingDir = staging.Path()
		r.mu.Unlock()
		saveRoot = staging
	}
	r.mu.Lock()
	savedDone := r.shareStateLocked().SavedDone
	r.mu.Unlock()

	if !savedDone {
		r.setPhase(phaseSaving)
		if err := saveRoot.Mkdir(ctx); err != nil {
			return r.keepStaging(staging, err)
		}
		err := r.shareSavePhase(link, opener, saveRoot, f)
		if err != nil && cleared && errors.Is(err, vfs.ErrSharePassword) {
			err = vfs.Errorf("share", "", vfs.ErrSharePassword, "提取码已在任务结束 7 天后按规定清除，请重新发起转存")
		}
		if err != nil {
			return r.keepStaging(staging, err)
		}
		r.mu.Lock()
		failed := r.t.FilesFailed
		r.mu.Unlock()
		if failed > 0 {
			// 有条目没转存成功：不进入复制阶段，保留已转存的部分，重试时只补失败的
			return r.keepStaging(staging, nil)
		}
		r.mu.Lock()
		r.shareStateLocked().SavedDone = true
		r.dirty = true
		r.mu.Unlock()
		r.save(true)
	}
	if !sh.Staged {
		r.setPhase(phaseDone)
		return nil
	}
	return r.shareCopyPhase(staging, dst)
}

// keepStaging 失败或取消时保留中转目录并写明位置。
func (r *run) keepStaging(staging *engine.Target, err error) error {
	if staging != nil {
		if _, serr := staging.Stat(context.WithoutCancel(r.ctx)); serr == nil {
			r.mu.Lock()
			st := r.shareStateLocked()
			st.Kept = true
			r.dirty = true
			r.mu.Unlock()
			r.shareNote("中转目录已保留：" + staging.Path() + "（重试会从这里继续；不再需要时可以手动删除）")
		}
	}
	return err
}

// shareSavePhase 网盘服务端转存：按目标子目录分组调用 SaveShare。
func (r *run) shareSavePhase(link sharelink.Link, opener, saveRoot *engine.Target, f *filter) error {
	ctx, p, spec := r.ctx, r.p, r.spec
	sh := spec.Share
	svc := r.m.shares
	st, err := opener.Storage(ctx)
	if err != nil {
		return err
	}
	saver, ok := st.(vfs.ShareSaver)
	if !ok {
		return vfs.Errorf("share", opener.Path(), vfs.ErrNotSupported, "存储 %s 不能转存分享", sh.Opener)
	}
	var sess vfs.ShareSession
	open := func() error {
		s, err := svc.OpenFor(ctx, p, link, sh.Opener)
		if err != nil {
			return opener.Note(err)
		}
		sess = s
		return nil
	}
	if err := open(); err != nil {
		return err
	}
	sel, err := svc.Select(ctx, sess, link, sh.Paths, sh.All)
	if err != nil {
		return err
	}
	type group struct {
		dir     string
		entries []vfs.ShareEntry
	}
	var groups []*group
	if len(spec.Include) > 0 || len(spec.Exclude) > 0 {
		items, err := svc.Expand(ctx, sess, sel, func(rel string, e vfs.ShareEntry) bool {
			return f.file(item{Rel: rel, Size: e.Size, Mod: e.ModTime, Hashes: e.Hashes})
		})
		if err != nil {
			return err
		}
		byDir := map[string]*group{}
		for _, it := range items {
			g := byDir[it.Dir]
			if g == nil {
				g = &group{dir: it.Dir}
				byDir[it.Dir] = g
				groups = append(groups, g)
			}
			g.entries = append(g.entries, it.Entry)
		}
		sort.Slice(groups, func(i, j int) bool { return groups[i].dir < groups[j].dir })
	} else {
		groups = []*group{{entries: sel}}
	}
	var total, bytes int64
	for _, g := range groups {
		for _, e := range g.entries {
			total++
			if !e.IsDir && e.Size > 0 {
				bytes += e.Size
			}
		}
	}
	if total == 0 {
		r.shareNote("没有符合条件的文件（include / exclude 过滤后为空）")
	}
	if bytes > 0 {
		if err := svc.QuotaCheck(ctx, p, saveRoot.Path(), bytes); err != nil {
			return err
		}
	}
	r.mu.Lock()
	r.t.FilesTotal, r.t.BytesTotal = total, bytes
	r.t.FilesDone, r.t.FilesSkipped, r.t.FilesFailed, r.t.BytesDone = 0, 0, 0, 0
	r.t.Failures = nil
	st0 := r.shareStateLocked()
	st0.SaveFailures = nil
	r.dirty = true
	r.mu.Unlock()
	r.save(true)

	prefix := opener.Path()
	conflict := string(spec.Conflict)
	if sh.Staged {
		// 中转目录是本任务独占的空目录：冲突策略留给复制阶段，这里一律让网盘自动改名（重试时也不会覆盖已转存的）
		conflict = string(engine.ConflictRename)
	}
	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		var todo []vfs.ShareEntry
		r.mu.Lock()
		done := r.shareStateLocked().DoneEntries
		for _, e := range g.entries {
			if done[e.Path] {
				r.t.FilesDone++
				if !e.IsDir && e.Size > 0 {
					r.t.BytesDone += e.Size
				}
				continue
			}
			todo = append(todo, e)
		}
		r.dirty = true
		r.mu.Unlock()
		if len(todo) == 0 {
			continue
		}
		dir, err := saveRoot.Child(g.dir)
		if err != nil {
			return err
		}
		if err := dir.Mkdir(ctx); err != nil {
			return err
		}
		r.mu.Lock()
		base := r.t.FilesDone
		r.mu.Unlock()
		opt := vfs.ShareSaveOptions{Entries: todo, DstDir: dir.Inner(), Conflict: conflict, Progress: func(d, _ int) {
			r.mu.Lock()
			if n := base + int64(d); n > r.t.FilesDone {
				r.t.FilesDone = n
				r.dirty = true
			}
			r.mu.Unlock()
			r.save(false)
		}}
		var res vfs.ShareSaveResult
		for attempt := 0; ; attempt++ {
			res, err = saver.SaveShare(ctx, sess, opt)
			if err == nil {
				break
			}
			if errors.Is(err, vfs.ErrNotSupported) && opt.Conflict != string(engine.ConflictRename) {
				r.shareNote(fmt.Sprintf("网盘不支持冲突策略 %s，已改为由网盘自动改名", opt.Conflict))
				opt.Conflict = string(engine.ConflictRename)
				continue
			}
			if errors.Is(err, vfs.ErrAuthExpired) {
				opener.Note(err)
				return err
			}
			if errors.Is(err, vfs.ErrSharePassword) && attempt == 0 {
				// 会话里的分享令牌可能过期：丢掉缓存重新打开一次
				svc.Forget(p, link, sh.Opener)
				if oerr := open(); oerr != nil {
					return oerr
				}
				continue
			}
			if attempt >= fileRetries-1 || !(errors.Is(err, vfs.ErrUnavailable) || errors.Is(err, vfs.ErrRateLimited)) {
				return err
			}
			wait := time.Duration(1<<(2*attempt)) * time.Second
			var ve *vfs.Error
			if errors.As(err, &ve) && ve.Retry > 0 {
				wait = min(ve.Retry, time.Minute)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		dir.ContentsChanged()
		r.recordSave(todo, res, base, prefix)
		r.save(true)
	}
	return nil
}

// recordSave 记录一组转存的结果。
func (r *run) recordSave(todo []vfs.ShareEntry, res vfs.ShareSaveResult, base int64, prefix string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.shareStateLocked()
	if st.DoneEntries == nil {
		st.DoneEntries = map[string]bool{}
	}
	skipped := map[string]bool{}
	for _, s := range res.Skipped {
		skipped[s] = true
	}
	var ok, skip int64
	for _, e := range todo {
		if msg, bad := res.Failed[e.Path]; bad {
			r.t.FilesFailed++
			f := store.Failure{Path: e.Path, Error: msg}
			if f.Error == "" {
				f.Error = "转存失败"
			}
			if len(r.t.Failures) < maxFailures {
				r.t.Failures = append(r.t.Failures, f)
			}
			if len(st.SaveFailures) < maxFailures {
				st.SaveFailures = append(st.SaveFailures, f)
			}
			continue
		}
		st.DoneEntries[e.Path] = true
		if skipped[e.Path] {
			skip++
			if len(st.Skipped) < 1000 {
				st.Skipped = append(st.Skipped, e.Path)
			}
		} else {
			ok++
		}
		if !e.IsDir && e.Size > 0 {
			r.t.BytesDone += e.Size
		}
	}
	r.t.FilesDone = base + ok
	r.t.FilesSkipped += skip
	if !r.spec.Share.Staged {
		for _, s := range res.Saved {
			if len(st.Saved) >= 1000 {
				break
			}
			if !strings.HasPrefix(s, "/") {
				s = "/" + s
			}
			st.Saved = append(st.Saved, strings.TrimSuffix(prefix, "/")+s)
		}
	}
	if res.Note != "" && len(st.Notes) < 50 {
		st.Notes = append(st.Notes, res.Note)
	}
	r.dirty = true
}

// shareCopyPhase 跨网盘：把中转目录复制到目标，成功后直接删除中转目录。
func (r *run) shareCopyPhase(staging, dst *engine.Target) error {
	r.setPhase(phaseCopying)
	src := &storageEnd{root: staging}
	d := &storageDst{storageEnd{root: dst}}
	// 过滤在转存阶段已经做过了，复制阶段复制中转目录里的全部内容
	f, _ := newFilter(engine.TaskSpec{})
	r.mu.Lock()
	r.copying = true
	saveFails := append([]store.Failure(nil), r.shareStateLocked().SaveFailures...)
	r.mu.Unlock()
	// 先记下中转目录第一层（结果里给出目标路径）
	top, _ := staging.ListAll(r.ctx, 1000)
	err := r.copyLike(src, d, f)
	r.mu.Lock()
	r.copying = false
	for _, sf := range saveFails {
		r.t.FilesFailed++
		if len(r.t.Failures) < maxFailures {
			r.t.Failures = append(r.t.Failures, sf)
		}
	}
	failed := r.t.FilesFailed
	r.mu.Unlock()
	if err != nil || failed > 0 {
		return r.keepStaging(staging, err)
	}
	r.mu.Lock()
	st := r.shareStateLocked()
	st.Saved = st.Saved[:0]
	for _, e := range top {
		if len(st.Saved) >= 1000 {
			break
		}
		st.Saved = append(st.Saved, strings.TrimSuffix(dst.Path(), "/")+"/"+vfs.Base(e.Path))
	}
	r.dirty = true
	r.mu.Unlock()
	r.setPhase(phaseCleanup)
	// 中转目录直接删除（不进回收站）：数据已经复制到目标
	if err := staging.Remove(context.WithoutCancel(r.ctx)); err != nil && !errors.Is(err, vfs.ErrNotExist) {
		r.mu.Lock()
		r.shareStateLocked().Kept = true
		r.mu.Unlock()
		r.shareNote("文件已全部复制到目标，但删除中转目录失败：" + staging.Path() + "（可以手动删除）")
	} else {
		r.mu.Lock()
		r.shareStateLocked().Kept = false
		r.mu.Unlock()
		// 中转根目录空了也删掉
		r.removeEmptyStagingRoot(staging)
	}
	r.setPhase(phaseDone)
	return nil
}

// removeEmptyStagingRoot 删除空的 /.lemuni-staging（其他任务还在用时不动）。
func (r *run) removeEmptyStagingRoot(staging *engine.Target) {
	ctx := context.WithoutCancel(r.ctx)
	st, err := staging.Storage(ctx)
	if err != nil {
		return
	}
	page, err := st.List(ctx, sharelink.StagingRoot, vfs.ListOptions{Limit: 1})
	if err != nil || len(page.Entries) > 0 {
		return
	}
	_ = st.Remove(ctx, sharelink.StagingRoot)
}
