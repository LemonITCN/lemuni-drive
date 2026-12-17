package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var errUserCanceled = errors.New("已取消")

// run 是一个正在执行（或等待并发名额）的任务。
type run struct {
	m    *Manager
	id   string
	done chan struct{}

	ctx    context.Context
	cancel context.CancelCauseFunc

	mu       sync.Mutex
	t        *store.Task
	spec     engine.TaskSpec
	cp       checkpoint
	p        *engine.Principal
	dirty    bool
	copying  bool // share_save 的跨网盘复制阶段（失败列表显示目标路径）
	samples  []sample
	lastPush time.Time

	// pubMu 让进度事件与 task.done 按顺序发出；ended 之后不再发进度
	// （否则最后一次进度可能晚于 task.done 到达客户端，界面留下一条不动的进行中任务）。
	pubMu sync.Mutex
	ended bool

	// partSem 限制整个任务（所有文件合计）同时上传的分片数。
	partOnce sync.Once
	partSem  chan struct{}
}

type sample struct {
	at    time.Time
	bytes int64
}

func (m *Manager) launch(t *store.Task) {
	m.mu.Lock()
	if _, ok := m.runs[t.ID]; ok {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancelCause(m.ctx)
	r := &run{m: m, id: t.ID, done: make(chan struct{}), ctx: ctx, cancel: cancel, t: t}
	m.runs[t.ID] = r
	m.mu.Unlock()
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			if v := recover(); v != nil {
				m.log.Error("传输任务异常退出", "task", t.ID, "panic", fmt.Sprint(v))
				r.finish(vfs.Errorf("task", "", vfs.ErrUnavailable, "任务内部错误"))
			}
			cancel(nil)
			m.mu.Lock()
			delete(m.runs, t.ID)
			m.mu.Unlock()
			close(r.done)
		}()
		r.exec()
	}()
}

func (r *run) cancelByUser() { r.cancel(errUserCanceled) }

func (r *run) userCanceled() bool { return errors.Is(context.Cause(r.ctx), errUserCanceled) }

// shuttingDown 表示守护进程正在停止：任务保持原状态，下次启动续跑。
func (r *run) shuttingDown() bool { return r.m.ctx.Err() != nil && !r.userCanceled() }

// overlay 把内存里的实时进度叠加到对外状态上。
func (r *run) overlay(t *engine.Task) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t.State = r.t.State
	t.FilesTotal, t.FilesDone, t.FilesSkip, t.FilesFail = r.t.FilesTotal, r.t.FilesDone, r.t.FilesSkipped, r.t.FilesFailed
	t.BytesTotal, t.BytesDone = r.t.BytesTotal, r.t.BytesDone
	t.Speed = r.speedLocked()
	if !r.t.Started.IsZero() {
		s := r.t.Started
		t.Started = &s
	}
	if r.t.Kind == "share_save" && r.cp.Share != nil {
		t.Share = r.cp.Share.result(r.spec.Share != nil && r.spec.Share.Staged)
	}
}

func (r *run) speedLocked() int64 {
	if len(r.samples) < 2 {
		return 0
	}
	a, b := r.samples[0], r.samples[len(r.samples)-1]
	d := b.at.Sub(a.at).Seconds()
	if d <= 0 {
		return 0
	}
	return max(0, int64(float64(b.bytes-a.bytes)/d))
}

func (r *run) addBytes(n int64) {
	r.mu.Lock()
	r.t.BytesDone += n
	r.dirty = true
	r.mu.Unlock()
}

// adjustBytes 修正已完成字节数，但不计入速度：续传时补上以前已传的分片，或失败后退回。
func (r *run) adjustBytes(n int64) {
	r.mu.Lock()
	r.t.BytesDone += n
	for i := range r.samples {
		r.samples[i].bytes += n
	}
	r.dirty = true
	r.mu.Unlock()
}

func (r *run) count(field string, bytes int64) {
	r.mu.Lock()
	switch field {
	case "done":
		r.t.FilesDone++
	case "skip":
		r.t.FilesSkipped++
		r.t.BytesDone += bytes
	}
	r.dirty = true
	r.mu.Unlock()
}

func (r *run) fail(rel string, err error) {
	r.mu.Lock()
	r.t.FilesFailed++
	if len(r.t.Failures) < maxFailures {
		r.t.Failures = append(r.t.Failures, store.Failure{Path: r.displayLocked(rel), Error: errText(err)})
	}
	r.dirty = true
	r.mu.Unlock()
}

// displayLocked 返回失败列表里显示的路径（源路径 + 相对路径）。
func (r *run) displayLocked(rel string) string {
	src := r.spec.Src
	if r.spec.Kind == "fetch_url" {
		return r.spec.Dst
	}
	if r.spec.Kind == "share_save" {
		if r.copying {
			return strings.TrimRight(r.spec.Dst, "/") + "/" + rel
		}
		return rel
	}
	if rel == "" {
		return src
	}
	return strings.TrimRight(src, "/\\") + "/" + rel
}

func (r *run) markDone(rel string) {
	r.mu.Lock()
	if r.cp.Done == nil {
		r.cp.Done = map[string]bool{}
	}
	r.cp.Done[rel] = true
	r.dirty = true
	r.mu.Unlock()
}

func (r *run) isDone(rel string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cp.Done[rel]
}

func (r *run) setPart(rel string, ps *partState) {
	r.mu.Lock()
	if ps == nil {
		delete(r.cp.Parts, rel)
	} else {
		if r.cp.Parts == nil {
			r.cp.Parts = map[string]partState{}
		}
		r.cp.Parts[rel] = *ps
	}
	r.dirty = true
	r.mu.Unlock()
	r.save(false)
}

func (r *run) part(rel string) (partState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ps, ok := r.cp.Parts[rel]
	return ps, ok
}

// save 写回进度与断点（force 为假时最多每秒一次），并推送进度事件。
func (r *run) save(force bool) {
	r.mu.Lock()
	now := time.Now()
	r.samples = append(r.samples, sample{now, r.t.BytesDone})
	for len(r.samples) > 2 && now.Sub(r.samples[0].at) > 5*time.Second {
		r.samples = r.samples[1:]
	}
	if !force && (!r.dirty || now.Sub(r.lastPush) < saveInterval) {
		r.mu.Unlock()
		return
	}
	r.dirty, r.lastPush = false, now
	cp, _ := json.Marshal(r.cp)
	r.t.Checkpoint = cp
	snap := *r.t
	snap.Failures = append([]store.Failure(nil), r.t.Failures...)
	speed := r.speedLocked()
	r.mu.Unlock()
	if err := r.m.st.SaveTask(context.WithoutCancel(r.ctx), &snap); err != nil {
		r.m.log.Warn("保存任务进度失败", "task", r.id, "error", err)
	}
	if !terminal(snap.State) {
		r.pubMu.Lock()
		if !r.ended {
			// 带上 spec：客户端第一次见到这个任务时也能显示类型与源 / 目标
			r.m.eng.Events().Publish(engine.Event{Type: "task.progress", UserID: snap.UserID, Data: map[string]any{
				"id": snap.ID, "state": snap.State, "spec": snap.Spec, "files_total": snap.FilesTotal, "files_done": snap.FilesDone,
				"files_skipped": snap.FilesSkipped, "files_failed": snap.FilesFailed, "bytes_total": snap.BytesTotal,
				"bytes_done": snap.BytesDone, "speed": speed,
			}})
		}
		r.pubMu.Unlock()
	}
}

// finish 写入最终状态。fatal 非 nil 表示整个任务失败。
func (r *run) finish(fatal error) {
	if r.shuttingDown() {
		r.save(true)
		return
	}
	r.mu.Lock()
	switch {
	case r.userCanceled():
		r.t.State, r.t.Error = StateCanceled, "已取消"
	case fatal != nil:
		r.t.State, r.t.Error = StateFailed, errText(fatal)
	case r.t.FilesFailed > 0:
		r.t.State, r.t.Error = StateFailed, fmt.Sprintf("%d 个文件失败", r.t.FilesFailed)
	default:
		r.t.State, r.t.Error = StateDone, ""
		r.cp.Parts = nil
	}
	r.t.Finished = time.Now()
	r.dirty = true
	r.mu.Unlock()
	r.save(true)
	r.mu.Lock()
	t := *r.t
	r.mu.Unlock()
	r.pubMu.Lock()
	r.ended = true
	r.m.eng.Events().Publish(engine.Event{Type: "task.done", UserID: t.UserID, Data: map[string]any{
		"id": t.ID, "state": t.State, "spec": t.Spec, "error": t.Error, "files_done": t.FilesDone, "files_skipped": t.FilesSkipped,
		"files_failed": t.FilesFailed, "bytes_total": t.BytesTotal, "bytes_done": t.BytesDone, "job_id": t.JobID,
	}})
	r.pubMu.Unlock()
}

// errText 是写进任务的错误文字（不含底层细节）。
func errText(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, errUserCanceled) {
		return "已取消"
	}
	var ve *vfs.Error
	if errors.As(err, &ve) && ve.Message != "" {
		return ve.Message
	}
	if k := vfs.KindOf(err); k != nil {
		return k.Error()
	}
	return "传输失败"
}

// exec 执行任务。
func (r *run) exec() {
	r.mu.Lock()
	t := r.t
	r.mu.Unlock()
	if err := json.Unmarshal(t.Spec, &r.spec); err != nil {
		r.finish(vfs.Errorf("task", "", vfs.ErrInvalidConfig, "任务定义损坏"))
		return
	}
	if len(t.Checkpoint) > 0 {
		_ = json.Unmarshal(t.Checkpoint, &r.cp)
	}
	if r.cp.Principal == nil {
		r.finish(vfs.Errorf("task", "", vfs.ErrPermission, "任务缺少身份信息"))
		return
	}
	p := r.cp.Principal.principal()
	if r.m.opt.Revalidate != nil {
		np, err := r.m.opt.Revalidate(r.ctx, p)
		if err != nil {
			r.finish(vfs.Errorf("task", "", vfs.ErrPermission, "发起任务的身份已失效"))
			return
		}
		p = np
	}
	r.p = p
	f, err := newFilter(r.spec)
	if err != nil {
		r.finish(err)
		return
	}
	if r.spec.Kind == "share_save" {
		r.finish(r.execShare(f))
		return
	}
	if r.spec.Kind == "delete" {
		if err := r.waitSlot(map[string]int{}); err != nil {
			r.finish(err)
			return
		}
		err := r.m.eng.Delete(r.ctx, p, r.spec.Src, r.spec.Permanent)
		if err == nil {
			r.mu.Lock()
			r.t.FilesTotal, r.t.FilesDone = 1, 1
			r.mu.Unlock()
		}
		r.finish(err)
		return
	}
	src, dst, err := r.endpoints()
	if err != nil {
		r.finish(err)
		return
	}
	defer src.Close()
	defer dst.Close()
	keys := map[string]int{}
	if k := src.Key(); k != "" {
		keys[k] = concurrencyOf(src)
	}
	if k := dst.Key(); k != "" {
		keys[k] = concurrencyOf(dst)
	}
	if err := r.waitSlot(keys); err != nil {
		r.finish(err)
		return
	}
	r.finish(r.copyLike(src, dst, f))
}

func concurrencyOf(e any) int {
	type targeter interface {
		Target(string) (*engine.Target, error)
	}
	if t, ok := e.(targeter); ok {
		if tt, err := t.Target(""); err == nil && tt != nil {
			return tt.Concurrency()
		}
	}
	return 0
}

// waitSlot 占用存储并发名额后把任务标为运行中。名额在任务结束时释放。
func (r *run) waitSlot(keys map[string]int) error {
	release, err := r.m.acquire(r.ctx, keys)
	if err != nil {
		return err
	}
	go func() {
		<-r.done
		release()
	}()
	r.mu.Lock()
	r.t.State = StateRunning
	if r.t.Started.IsZero() {
		r.t.Started = time.Now()
	}
	r.dirty = true
	r.mu.Unlock()
	r.save(true)
	return nil
}

// endpoints 按任务类型构造源与目标。
func (r *run) endpoints() (srcEnd, dstEnd, error) {
	ctx, p, spec := r.ctx, r.p, r.spec
	var src srcEnd
	var dst dstEnd
	switch spec.Kind {
	case "copy", "sync", "move", "download":
		need := engine.PermRead
		if spec.Kind == "move" {
			need = engine.PermWrite
		}
		t, err := r.m.eng.Locate(ctx, p, spec.Src, need)
		if err != nil {
			return nil, nil, err
		}
		src = &storageEnd{root: t}
	case "upload":
		need := engine.PermRead
		if spec.DeleteSource {
			need = engine.PermWrite
		}
		real, err := checkHost(p, spec.Src, need)
		if err != nil {
			return nil, nil, err
		}
		h, err := openHostSrc(real)
		if err != nil {
			return nil, nil, err
		}
		src = h
	case "fetch_url":
		u, err := parseFetchURL(spec.Src)
		if err != nil {
			return nil, nil, err
		}
		src = &urlSrc{u: u, client: r.m.opt.HTTPClient}
	default:
		return nil, nil, vfs.Errorf("task", "", vfs.ErrInvalidConfig, "不支持的任务类型")
	}
	if spec.Kind == "download" {
		real, err := checkHost(p, spec.Dst, engine.PermWrite)
		if err != nil {
			src.Close()
			return nil, nil, err
		}
		h, err := openHostDst(real)
		if err != nil {
			src.Close()
			return nil, nil, err
		}
		dst = h
	} else {
		need := engine.PermWrite
		if spec.Kind == "sync" && spec.Mirror {
			need = engine.PermDelete
		}
		t, err := r.m.eng.Locate(ctx, p, spec.Dst, need)
		if err != nil {
			src.Close()
			return nil, nil, err
		}
		dst = &storageDst{storageEnd{root: t}}
	}
	return src, dst, nil
}

// copyLike 执行 copy / move / sync / upload / download / fetch_url。
// tick 在传输期间每秒写回并推送一次进度（单个文件与文件夹都要：界面只靠推送刷新），返回停止函数。
func (r *run) tick() (stop func()) {
	done, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		t := time.NewTicker(saveInterval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				r.save(false)
			}
		}
	}()
	return func() {
		close(done)
		<-exited
	}
}

func (r *run) copyLike(src srcEnd, dst dstEnd, f *filter) error {
	ctx := r.ctx
	defer r.tick()()
	root, err := src.Stat(ctx)
	if err != nil {
		return err
	}
	r.mu.Lock()
	cpRoot := r.cp.Root
	r.mu.Unlock()
	if cpRoot != "" {
		if err := dst.Rebase(cpRoot); err != nil {
			return err
		}
	}
	r.mu.Lock()
	r.t.FilesDone, r.t.FilesSkipped, r.t.FilesFailed, r.t.BytesDone = 0, 0, 0, 0
	r.t.Failures = nil
	r.mu.Unlock()
	if !root.IsDir && cpRoot == "" && (r.spec.Kind == "upload" || r.spec.Kind == "download" || r.spec.Kind == "fetch_url") {
		// 单个文件传到已存在的目录：放进目录里，名字取源文件名（本机文件桥与 URL 下载的习惯用法）
		if d, ok, err := dst.Stat(ctx, ""); err != nil {
			return err
		} else if ok && d.IsDir {
			if err := dst.Descend(srcName(src)); err != nil {
				return err
			}
		}
	}
	if !root.IsDir {
		r.mu.Lock()
		r.t.FilesTotal = 1
		if root.Size > 0 {
			r.t.BytesTotal = root.Size
		}
		r.mu.Unlock()
		if !f.file(root) {
			r.count("skip", 0)
			return nil
		}
		r.doFile(src, dst, root)
		return nil
	}

	// 目录：目标根已存在时合并（rename 策略下换一个新名字）
	if d, ok, err := dst.Stat(ctx, ""); err != nil {
		return err
	} else if ok {
		if !d.IsDir {
			return vfs.Errorf("task", r.spec.Dst, vfs.ErrConflict, "目标已存在且是文件")
		}
		// share_save 的目标是「放进去」的目录：合并，不给目录本身改名（冲突按文件处理）
		if r.spec.Conflict == engine.ConflictRename && cpRoot == "" && r.spec.Kind != "share_save" {
			name, err := dst.FreeName(ctx, "")
			if err != nil {
				return err
			}
			if err := dst.Rebase(name); err != nil {
				return err
			}
			r.mu.Lock()
			r.cp.Root = name
			r.dirty = true
			r.mu.Unlock()
		}
	}
	if err := dst.Mkdir(ctx, ""); err != nil {
		return err
	}

	var dirs []string
	var files []item
	srcFiles := map[string]bool{}
	srcDirs := map[string]bool{}
	var total int64
	err = src.Walk(ctx, func(it item) (bool, error) {
		if len(files)+len(dirs) >= MaxItems {
			return false, vfs.Errorf("task", r.spec.Src, vfs.ErrTooLarge, "文件数量超过 %d，请分批处理", MaxItems)
		}
		if it.IsDir {
			if f.dirExcluded(it.Rel) {
				return false, nil
			}
			dirs = append(dirs, it.Rel)
			srcDirs[it.Rel] = true
			return true, nil
		}
		if !f.file(it) {
			return false, nil
		}
		files = append(files, it)
		srcFiles[it.Rel] = true
		if it.Size > 0 {
			total += it.Size
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.t.FilesTotal, r.t.BytesTotal = int64(len(files)), total
	r.dirty = true
	r.mu.Unlock()
	r.save(true)

	sort.Strings(dirs)
	for _, d := range dirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := dst.Mkdir(ctx, d); err != nil {
			r.fail(d, err)
		}
	}

	conc := r.m.opt.FileConcurrency
	jobs := make(chan item)
	var wg sync.WaitGroup
	for i := 0; i < conc; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range jobs {
				r.doFile(src, dst, it)
			}
		}()
	}
feed:
	for _, it := range files {
		select {
		case jobs <- it:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}

	r.mu.Lock()
	failed := r.t.FilesFailed
	r.mu.Unlock()
	if r.spec.Kind == "move" && failed == 0 {
		r.removeEmptyDirs(src, dirs)
	}
	if r.spec.Kind == "sync" && r.spec.Mirror {
		if failed > 0 {
			return vfs.Errorf("task", r.spec.Dst, vfs.ErrConflict, "有文件复制失败，本次没有删除目标多出的文件")
		}
		r.mirror(dst.(*storageDst), f, srcFiles, srcDirs)
	}
	return nil
}

// removeEmptyDirs 移动完成后自下而上删除已经空了的源目录（被跳过或过滤掉的文件留在原处）。
func (r *run) removeEmptyDirs(src srcEnd, dirs []string) {
	se, ok := src.(*storageEnd)
	if !ok {
		return
	}
	all := append([]string(nil), dirs...)
	sort.Slice(all, func(i, j int) bool { return strings.Count(all[i], "/") > strings.Count(all[j], "/") })
	all = append(all, "")
	for _, d := range all {
		t, err := se.root.Child(d)
		if err != nil {
			continue
		}
		kids, err := t.ListAll(r.ctx, 1)
		if err != nil || len(kids) > 0 {
			continue
		}
		if t.Inner() == "/" {
			continue
		}
		if err := t.Remove(r.ctx); err != nil {
			r.fail(d, err)
		}
	}
}

// mirror 删除目标里源没有的文件与目录（进回收站）。被过滤规则排除的文件不动。
func (r *run) mirror(dst *storageDst, f *filter, srcFiles, srcDirs map[string]bool) {
	var extra []string
	_ = dst.Walk(r.ctx, func(it item) (bool, error) {
		if it.IsDir {
			if f.dirExcluded(it.Rel) {
				return false, nil
			}
			if !srcDirs[it.Rel] {
				extra = append(extra, it.Rel)
				return false, nil
			}
			return true, nil
		}
		if !srcFiles[it.Rel] && f.file(it) {
			extra = append(extra, it.Rel)
		}
		return false, nil
	})
	for _, rel := range extra {
		if r.ctx.Err() != nil {
			return
		}
		t, err := dst.root.Child(rel)
		if err != nil {
			continue
		}
		if err := t.Delete(r.ctx, r.p, false); err != nil {
			r.fail(rel, err)
		}
	}
}

// srcName 返回源本身的名字（单个文件放进目录时用）。
func srcName(src srcEnd) string {
	switch s := src.(type) {
	case *urlSrc:
		return s.name
	case *hostSrc:
		return s.base
	case *storageEnd:
		return s.root.Name()
	}
	return "file"
}

// sameContent 判断目标是否与源相同（update 策略）：有同类哈希比哈希，否则比大小与修改时间。
func sameContent(src, dst item) bool {
	if src.Size >= 0 && dst.Size >= 0 && src.Size != dst.Size {
		return false
	}
	for algo, v := range src.Hashes {
		if w := dst.Hashes[algo]; w != "" && v != "" {
			return engine.HashEqual(algo, v, w)
		}
	}
	if src.Size < 0 || dst.Size < 0 {
		return false
	}
	if src.Mod.IsZero() || dst.Mod.IsZero() {
		return false
	}
	// 目标没有保留修改时间（对象存储记录的是上传时间）时，目标不早于源也视为相同
	return !dst.Mod.Before(src.Mod.Add(-2 * time.Second))
}

// doFile 处理一个文件：冲突策略、传输（带重试）、校验、移动删源。失败记进失败列表，不中断任务。
func (r *run) doFile(src srcEnd, dst dstEnd, it item) {
	ctx := r.ctx
	if ctx.Err() != nil {
		return
	}
	if r.isDone(it.Rel) {
		r.count("done", 0)
		if it.Size > 0 {
			r.addBytes(it.Size)
		}
		return
	}
	rel := it.Rel
	overwrite := false
	_, inPart := r.part(rel)
	if d, exists, err := dst.Stat(ctx, rel); err != nil {
		r.fail(it.Rel, err)
		return
	} else if exists && !inPart {
		if d.IsDir {
			r.fail(it.Rel, vfs.Errorf("copy", "", vfs.ErrIsDir, "目标是目录"))
			return
		}
		switch r.spec.Conflict {
		case engine.ConflictSkip:
			r.count("skip", it.Size)
			r.markDone(it.Rel)
			return
		case engine.ConflictOverwrite:
			overwrite = true
		case engine.ConflictUpdate:
			if sameContent(it, d) {
				r.count("skip", it.Size)
				if err := r.removeSource(src, it.Rel); err != nil {
					r.fail(it.Rel, err)
					return
				}
				r.markDone(it.Rel)
				return
			}
			overwrite = true
		case engine.ConflictRename:
			nrel, err := dst.FreeName(ctx, rel)
			if err != nil {
				r.fail(it.Rel, err)
				return
			}
			if rel == "" {
				if err := dst.Rebase(nrel); err != nil {
					r.fail(it.Rel, err)
					return
				}
				r.mu.Lock()
				r.cp.Root = nrel
				r.mu.Unlock()
			} else {
				rel = nrel
			}
		default:
			r.fail(it.Rel, vfs.Errorf("copy", "", vfs.ErrExist, "目标已存在"))
			return
		}
	} else if inPart {
		overwrite = r.spec.Conflict == engine.ConflictOverwrite || r.spec.Conflict == engine.ConflictUpdate
	}

	var err error
	var moved bool
	for attempt := 0; attempt < fileRetries; attempt++ {
		sent := &progress{r: r}
		moved, err = r.transferFile(src, dst, it, rel, overwrite, sent)
		if err == nil {
			break
		}
		sent.rollback()
		if ctx.Err() != nil || !retryable(err) || attempt == fileRetries-1 {
			break
		}
		retryWait(ctx, attempt, err)
	}
	if err != nil {
		if ctx.Err() == nil {
			r.fail(it.Rel, err)
		}
		return
	}
	if !moved {
		if err := r.removeSource(src, it.Rel); err != nil {
			r.fail(it.Rel, err)
			return
		}
	}
	r.count("done", 0)
	r.markDone(it.Rel)
}

// retryWait 等到下一次重试：指数退避，服务端给了建议间隔时按建议（最多一分钟）。
func retryWait(ctx context.Context, attempt int, err error) {
	wait := time.Duration(1<<(2*attempt)) * time.Second
	var ve *vfs.Error
	if errors.As(err, &ve) && ve.Retry > 0 {
		wait = min(ve.Retry, time.Minute)
	}
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}
}

// progress 累计一个文件在本次尝试里已计入任务进度的字节数，失败时可以整体退回。可以并发调用。
type progress struct {
	r    *run
	sent atomic.Int64
}

// add 计入刚传输的字节（失败重发时为负）。
func (p *progress) add(n int64) {
	p.sent.Add(n)
	p.r.addBytes(n)
}

// adjust 计入不是刚刚传输的字节（以前已传的分片），不影响速度。
func (p *progress) adjust(n int64) {
	p.sent.Add(n)
	p.r.adjustBytes(n)
}

func (p *progress) rollback() { p.r.adjustBytes(-p.sent.Swap(0)) }

// removeSource 在 move 与 upload --delete-source 时删除源文件。
func (r *run) removeSource(src srcEnd, rel string) error {
	if r.spec.Kind == "move" || (r.spec.Kind == "upload" && r.spec.DeleteSource) {
		return src.Remove(r.ctx, rel)
	}
	return nil
}

func retryable(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	k := vfs.KindOf(err)
	return k == nil || k == vfs.ErrUnavailable || k == vfs.ErrRateLimited
}

// transferFile 传一个文件到 dst 的 rel。返回 moved=true 表示已经是服务端移动（不需要再删源）。
func (r *run) transferFile(src srcEnd, dst dstEnd, it item, rel string, overwrite bool, sent *progress) (bool, error) {
	ctx, prog := r.ctx, sent.add
	if hd, ok := dst.(*hostDst); ok {
		res, err := hd.write(ctx, rel, func(off int64) (io.ReadCloser, error) { return src.Open(ctx, it.Rel, off, -1) }, it, overwrite, prog)
		if err != nil {
			return false, err
		}
		if it.Size >= 0 && res.Size != it.Size {
			return false, vfs.Errorf("verify", "", vfs.ErrSizeMismatch, "大小校验失败")
		}
		return false, nil
	}
	dt, err := dst.Target(rel)
	if err != nil {
		return false, err
	}
	if st, serr := src.Target(it.Rel); serr == nil && st != nil && st.SameStorage(dt) {
		if r.spec.Kind == "move" {
			ve, err := st.ServerMove(ctx, dt, overwrite)
			if err == nil {
				prog(max(ve.Size, it.Size, 0))
				return true, nil
			}
			if !errors.Is(err, vfs.ErrNotSupported) {
				return false, err
			}
		} else {
			ve, err := st.ServerCopy(ctx, dt, overwrite)
			if err == nil {
				prog(max(ve.Size, it.Size, 0))
				return false, nil
			}
			if !errors.Is(err, vfs.ErrNotSupported) {
				return false, err
			}
		}
	}
	feats := dt.Features()
	var res vfs.Entry
	_, isURL := src.(*urlSrc) // URL 下载不能按区间读取，只能从头到尾写入
	if it.Size >= r.m.opt.PartThreshold && len(feats.NeedHash) == 0 && !isURL {
		if res, err = r.multipart(src, dt, it, rel, overwrite, sent); err == nil || !errors.Is(err, vfs.ErrNotSupported) {
			if err != nil {
				return false, err
			}
			return false, r.verify(dt, it, res)
		}
	}
	rc, err := src.Open(ctx, it.Rel, 0, -1)
	if err != nil {
		return false, err
	}
	defer rc.Close()
	res, err = dt.Put(ctx, rc, vfs.PutOptions{Size: it.Size, ModTime: it.Mod, Hashes: it.Hashes, Overwrite: overwrite, Progress: progressDelta(prog)})
	if err != nil {
		return false, err
	}
	return false, r.verify(dt, it, res)
}

// progressDelta 把驱动报告的累计字节数换成增量。
func progressDelta(prog func(int64)) func(int64) {
	var last int64
	return func(total int64) {
		if d := total - last; d > 0 {
			prog(d)
			last = total
		}
	}
}

// verify 校验目标与源一致：两端都有同类哈希时比哈希，否则比大小。不一致时删掉目标并报错。
func (r *run) verify(dt *engine.Target, it item, res vfs.Entry) error {
	bad := false
	compared := false
	for algo, v := range it.Hashes {
		if w := res.Hashes[algo]; v != "" && w != "" {
			compared = true
			if !engine.HashEqual(algo, v, w) {
				bad = true
			}
			break
		}
	}
	if !compared && it.Size >= 0 && res.Size >= 0 && it.Size != res.Size {
		bad = true
	}
	if !bad {
		return nil
	}
	_ = dt.Remove(context.WithoutCancel(r.ctx))
	return vfs.Errorf("verify", "", vfs.ErrSizeMismatch, "校验失败：目标与源不一致")
}

// multipart 分片续传：断点里记着分片会话 ID，重启或重试时接着传未完成的分片。
func (r *run) multipart(src srcEnd, dt *engine.Target, it item, rel string, overwrite bool, sent *progress) (vfs.Entry, error) {
	ctx := r.ctx
	st, err := dt.Storage(ctx)
	if err != nil {
		return vfs.Entry{}, err
	}
	mp, ok := st.(vfs.MultipartPutter)
	if !ok {
		return vfs.Entry{}, vfs.ErrNotSupported
	}
	if err := dt.PrepareWrite(ctx); err != nil {
		return vfs.Entry{}, err
	}
	var up vfs.MultipartUpload
	if ps, ok := r.part(it.Rel); ok && ps.Size == it.Size {
		up, err = mp.ResumeUpload(ctx, dt.Inner(), ps.ID)
		if err != nil {
			up = nil
		}
	}
	if up == nil {
		up, err = mp.CreateUpload(ctx, dt.Inner(), vfs.PutOptions{Size: it.Size, ModTime: it.Mod, Hashes: it.Hashes, Overwrite: overwrite})
		if err != nil {
			return vfs.Entry{}, dt.Note(err)
		}
		r.setPart(it.Rel, &partState{ID: up.ID(), Size: it.Size})
	}
	ps := up.PartSize()
	if ps <= 0 {
		return vfs.Entry{}, vfs.Errorf("upload", "", vfs.ErrUnavailable, "分片大小不正确")
	}
	n := int((it.Size + ps - 1) / ps)
	completed := map[int]bool{}
	for _, c := range up.Completed() {
		completed[c] = true
	}
	var todo []part
	for i := 1; i <= n; i++ {
		off := int64(i-1) * ps
		pt := part{n: i, off: off, size: min(ps, it.Size-off)}
		if completed[i] {
			sent.adjust(pt.size)
			continue
		}
		todo = append(todo, pt)
	}
	if pu, ok := up.(vfs.PartUploader); ok {
		err = r.putParts(src, dt, it, pu, todo, sent)
	} else {
		err = r.putPartsSerial(src, dt, it, up, todo, sent)
	}
	if err != nil {
		return vfs.Entry{}, err
	}
	ent, err := up.Complete(ctx)
	if err != nil {
		return vfs.Entry{}, dt.Note(err)
	}
	r.setPart(it.Rel, nil)
	return ent, nil
}

type part struct {
	n         int // 从 1 开始
	off, size int64
}

// putPartsSerial 按顺序逐片上传（驱动要求顺序时）。
func (r *run) putPartsSerial(src srcEnd, dt *engine.Target, it item, up vfs.MultipartUpload, parts []part, sent *progress) error {
	for _, pt := range parts {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		rc, err := src.Open(r.ctx, it.Rel, pt.off, pt.size)
		if err != nil {
			return err
		}
		err = up.PutPart(r.ctx, pt.n, &countReader{r: rc, fn: sent.add}, pt.size)
		rc.Close()
		if err != nil {
			return dt.Note(err)
		}
		r.save(false)
	}
	return nil
}

// putParts 并发上传分片。某一片失败时只重传这一片；重试用尽后停掉其余分片并返回最先出现的错误
// （已完成的分片保留在服务端，下次从断点继续）。
func (r *run) putParts(src srcEnd, dt *engine.Target, it item, up vfs.PartUploader, parts []part, sent *progress) error {
	r.partOnce.Do(func() {
		n := BufferedPartConcurrency
		if _, ok := src.(*hostSrc); ok {
			n = PartConcurrency
		}
		r.partSem = make(chan struct{}, n)
	})
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
	)
	fail := func(err error) {
		once.Do(func() {
			first = err
			cancel()
		})
	}
feed:
	for _, pt := range parts {
		select {
		case r.partSem <- struct{}{}:
		case <-ctx.Done():
			break feed
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-r.partSem }()
			defer func() {
				if v := recover(); v != nil {
					r.m.log.Error("上传分片异常", "task", r.id, "panic", fmt.Sprint(v))
					fail(vfs.Errorf("task", "", vfs.ErrUnavailable, "任务内部错误"))
				}
			}()
			if err := r.putPart(ctx, src, dt, it, up, pt, sent); err != nil {
				fail(err)
			}
		}()
	}
	wg.Wait()
	if err := r.ctx.Err(); err != nil {
		return err
	}
	return first
}

func (r *run) putPart(ctx context.Context, src srcEnd, dt *engine.Target, it item, up vfs.PartUploader, pt part, sent *progress) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var done int64 // 这一片已计入的进度；回调不并发，且 UploadPart 返回后不再回调
		rc, err := src.Open(ctx, it.Rel, pt.off, pt.size)
		if err == nil {
			err = up.UploadPart(ctx, pt.n, rc, pt.size, func(d int64) {
				done += d
				sent.add(d)
			})
			rc.Close()
			if err != nil {
				err = dt.Note(err)
			}
		}
		if err == nil {
			if d := pt.size - done; d != 0 {
				sent.add(d)
			}
			return nil
		}
		sent.adjust(-done)
		if ctx.Err() != nil || !retryable(err) || attempt == partRetries-1 {
			return err
		}
		retryWait(ctx, attempt, err)
	}
}

type countReader struct {
	r  io.Reader
	fn func(int64)
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.fn(int64(n))
	}
	return n, err
}
