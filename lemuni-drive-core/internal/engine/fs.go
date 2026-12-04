package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// ---------- 列表与查询 ----------

// List 实现 FS。根目录列出全部可见的存储与远程服务器；远程服务器目录列出其上的存储；
// 只有「通行」权限（某条授权路径的祖先）时只列出通向授权路径的子项。
func (e *Engine) List(ctx context.Context, p *Principal, path string, opt vfs.ListOptions) (ListResult, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return ListResult{}, err
	}
	if opt.Limit <= 0 || opt.Limit > 1000 {
		opt.Limit = 1000
	}
	return e.list(ctx, a, path, opt)
}

func (e *Engine) list(ctx context.Context, a *access, path string, opt vfs.ListOptions) (ListResult, error) {
	r, err := e.resolve(ctx, path)
	if err != nil {
		return ListResult{}, err
	}
	switch {
	case r.root:
		items, err := e.listRoot(ctx, a)
		return ListResult{Items: items}, err
	case r.remote != nil:
		if !a.remoteVisible(r.path) {
			return ListResult{}, vfs.Errorf("list", r.path, vfs.ErrNotExist, "路径不存在")
		}
		items, err := e.listRemote(ctx, a, r.remote)
		return ListResult{Items: items}, err
	}
	l := r.loc
	if vfs.IsInternal(l.inner) {
		return ListResult{}, vfs.Errorf("list", r.path, vfs.ErrNotExist, "路径不存在")
	}
	full := a.perm(l.inst, r.path) >= PermRead
	if !full && !a.traverse(l.inst, r.path) {
		return ListResult{}, vfs.Errorf("list", r.path, vfs.ErrNotExist, "路径不存在")
	}
	st, err := l.storage(ctx)
	if err != nil {
		return ListResult{}, err
	}
	page, err := st.List(ctx, l.inner, opt)
	l.inst.noteErr(err)
	if err != nil {
		return ListResult{}, err
	}
	out := ListResult{Items: make([]Entry, 0, len(page.Entries)), NextCursor: page.Next}
	for _, ve := range page.Entries {
		if vfs.IsInternal(ve.Path) {
			continue
		}
		ent := l.toEntry(ve)
		if !full && !a.traverse(l.inst, ent.Path) {
			continue
		}
		out.Items = append(out.Items, ent)
	}
	return out, nil
}

func (e *Engine) listRoot(ctx context.Context, a *access) ([]Entry, error) {
	recs, err := e.records(ctx)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, rec := range recs {
		in, err := e.instanceFor(rec)
		if err != nil {
			continue
		}
		uni := "/" + rec.Name
		if !a.traverse(in, uni) {
			continue
		}
		status, _ := in.statusOf()
		out = append(out, Entry{
			Entry:   vfs.Entry{Path: uni, Name: rec.Name, IsDir: true, ModTime: rec.Updated},
			Storage: rec.Name, Kind: "storage", Driver: rec.Driver, Status: status,
		})
	}
	if a.p.owner() {
		rems, err := e.st.ListRemotes(ctx)
		if err != nil {
			return nil, err
		}
		for _, rem := range rems {
			uni := "/" + rem.Name
			if !a.remoteVisible(uni) {
				continue
			}
			out = append(out, Entry{
				Entry:   vfs.Entry{Path: uni, Name: rem.Name, IsDir: true, ModTime: rem.Updated},
				Storage: rem.Name, Kind: "remote", Driver: "lemuni", Status: rem.Status,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	if out == nil {
		out = []Entry{}
	}
	return out, nil
}

func (e *Engine) listRemote(ctx context.Context, a *access, rem *store.Remote) ([]Entry, error) {
	if e.opt.Remote == nil {
		return []Entry{}, nil
	}
	list, err := e.opt.Remote.Storages(ctx, rem.ID)
	if err != nil {
		return nil, err
	}
	out := []Entry{}
	for _, rs := range list {
		in, err := e.remoteInstance(ctx, rem, rs)
		if err != nil {
			continue
		}
		uni := "/" + rem.Name + "/" + rs.Name
		if !a.traverse(in, uni) {
			continue
		}
		status, _ := in.statusOf()
		out = append(out, Entry{
			Entry:   vfs.Entry{Path: uni, Name: rs.Name, IsDir: true},
			Storage: rem.Name + "/" + rs.Name, Kind: "storage", Driver: rs.Driver, Status: status,
		})
	}
	return out, nil
}

// Stat 实现 FS。
func (e *Engine) Stat(ctx context.Context, p *Principal, path string) (Entry, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return Entry{}, err
	}
	return e.stat(ctx, a, path)
}

func (e *Engine) stat(ctx context.Context, a *access, path string) (Entry, error) {
	r, err := e.resolve(ctx, path)
	if err != nil {
		return Entry{}, err
	}
	switch {
	case r.root:
		return Entry{Entry: vfs.Entry{Path: "/", Name: "", IsDir: true}}, nil
	case r.remote != nil:
		if !a.remoteVisible(r.path) {
			return Entry{}, vfs.Errorf("stat", r.path, vfs.ErrNotExist, "路径不存在")
		}
		return Entry{Entry: vfs.Entry{Path: r.path, Name: r.remote.Name, IsDir: true, ModTime: r.remote.Updated},
			Storage: r.remote.Name, Kind: "remote", Driver: "lemuni", Status: r.remote.Status}, nil
	}
	l := r.loc
	if vfs.IsInternal(l.inner) || (a.perm(l.inst, r.path) < PermRead && !a.traverse(l.inst, r.path)) {
		return Entry{}, vfs.Errorf("stat", r.path, vfs.ErrNotExist, "路径不存在")
	}
	if l.inner == "/" {
		rec := l.inst.record()
		status, _ := l.inst.statusOf()
		return Entry{Entry: vfs.Entry{Path: r.path, Name: vfs.Base(r.path), IsDir: true, ModTime: rec.Updated},
			Storage: l.name, Kind: "storage", Driver: rec.Driver, Status: status}, nil
	}
	st, err := l.storage(ctx)
	if err != nil {
		return Entry{}, err
	}
	ve, err := st.Stat(ctx, l.inner)
	l.inst.noteErr(err)
	if err != nil {
		return Entry{}, err
	}
	return l.toEntry(ve), nil
}

// ---------- 读 ----------

// Open 实现 FS。
func (e *Engine) Open(ctx context.Context, p *Principal, path string, opt vfs.ReadOptions) (io.ReadCloser, Entry, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return nil, Entry{}, err
	}
	l, err := e.locate(ctx, a, path, PermRead)
	if err != nil {
		return nil, Entry{}, err
	}
	st, err := l.storage(ctx)
	if err != nil {
		return nil, Entry{}, err
	}
	ve, err := st.Stat(ctx, l.inner)
	l.inst.noteErr(err)
	if err != nil {
		return nil, Entry{}, err
	}
	if ve.IsDir {
		return nil, Entry{}, vfs.Errorf("open", l.uni(l.inner), vfs.ErrIsDir, "是目录")
	}
	if opt.Length == 0 && opt.Offset == 0 {
		opt.Length = -1
	}
	rc, err := st.Open(ctx, l.inner, opt)
	l.inst.noteErr(err)
	if opt.Offset == 0 && p.Source != SourceSystem {
		size := ve.Size
		if opt.Length >= 0 && opt.Length < size {
			size = opt.Length
		}
		e.audit(ctx, p, auditRec{action: audit.ActFSDownload, path: l.uni(l.inner), size: size}, err)
	}
	if err != nil {
		return nil, Entry{}, err
	}
	return rc, l.toEntry(ve), nil
}

// ---------- 写 ----------

// Write 实现 FS。
func (e *Engine) Write(ctx context.Context, p *Principal, path string, r io.Reader, opt WriteOptions) (Entry, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return Entry{}, err
	}
	l, err := e.locate(ctx, a, path, PermWrite)
	if err != nil {
		return Entry{}, err
	}
	ent, err := e.write(ctx, l, r, opt)
	size := ent.Size
	if err != nil {
		size = opt.Size
	}
	e.audit(ctx, p, auditRec{action: audit.ActFSWrite, path: l.uni(l.inner), size: size}, err)
	return ent, err
}

func (e *Engine) write(ctx context.Context, l *loc, r io.Reader, opt WriteOptions) (Entry, error) {
	if err := l.checkWritePath(); err != nil {
		return Entry{}, err
	}
	st, err := l.storage(ctx)
	if err != nil {
		return Entry{}, err
	}
	c := opt.Conflict
	if c == "" {
		c = ConflictError
	}
	if opt.IfMatch != "" {
		c = ConflictOverwrite
	}
	target := l
	cur, err := st.Stat(ctx, l.inner)
	l.inst.noteErr(err)
	exists := err == nil
	if err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return Entry{}, err
	}
	if exists && cur.IsDir {
		return Entry{}, vfs.Errorf("write", l.uni(l.inner), vfs.ErrIsDir, "目标是目录")
	}
	if opt.IfAbsent && exists {
		return Entry{}, vfs.Errorf("write", l.uni(l.inner), vfs.ErrExist, "目标已存在")
	}
	if opt.IfMatch != "" {
		if !exists {
			return Entry{}, vfs.Errorf("write", l.uni(l.inner), vfs.ErrConflict, "目标不存在，无法核对哈希")
		}
		h, err := e.hashOf(ctx, l, st, vfs.HashSHA256)
		if err != nil {
			return Entry{}, err
		}
		if !strings.EqualFold(h, strings.TrimSpace(opt.IfMatch)) {
			return Entry{}, vfs.Errorf("write", l.uni(l.inner), vfs.ErrConflict, "文件已被修改（哈希不一致）")
		}
	}
	overwrite := false
	if exists {
		switch c {
		case ConflictSkip:
			return l.toEntry(cur), nil
		case ConflictOverwrite, ConflictUpdate:
			overwrite = true
		case ConflictRename:
			target, err = e.freeName(ctx, l, st)
			if err != nil {
				return Entry{}, err
			}
		default:
			return Entry{}, vfs.Errorf("write", l.uni(l.inner), vfs.ErrExist, "目标已存在")
		}
	}
	ve, err := e.putFile(ctx, target.inst, st, target.inner, r, vfs.PutOptions{
		Size: opt.Size, ModTime: opt.ModTime, Overwrite: overwrite, MIME: opt.MIME, Progress: opt.Progress,
	})
	if err != nil {
		return Entry{}, err
	}
	e.publishChanged(target, target.inner)
	return target.toEntry(ve), nil
}

// freeName 找一个不冲突的名字：「名字 (1).扩展名」。
func (e *Engine) freeName(ctx context.Context, l *loc, st vfs.Storage) (*loc, error) {
	dir, name := vfs.Dir(l.inner), vfs.Base(l.inner)
	for i := 1; i <= 1000; i++ {
		cand := vfs.Join(dir, RenameCandidate(name, i))
		_, err := st.Stat(ctx, cand)
		if errors.Is(err, vfs.ErrNotExist) {
			return l.at(cand), nil
		}
		if err != nil {
			l.inst.noteErr(err)
			return nil, err
		}
	}
	return nil, vfs.Errorf("write", l.uni(l.inner), vfs.ErrExist, "找不到可用的新名字")
}

// RenameCandidate 返回第 i 个改名候选：「a (1).txt」「dir (1)」。
func RenameCandidate(name string, i int) string {
	ext := path.Ext(name)
	if ext == name || ext == "" || len(ext) > 16 {
		return fmt.Sprintf("%s (%d)", name, i)
	}
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
}

// Edit 实现 FS：读改写，写回前核对文件在此期间没有被修改。
func (e *Engine) Edit(ctx context.Context, p *Principal, path, oldText, newText string, all bool) (int, Entry, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return 0, Entry{}, err
	}
	l, err := e.locate(ctx, a, path, PermWrite)
	if err != nil {
		return 0, Entry{}, err
	}
	n, ent, err := e.edit(ctx, l, oldText, newText, all)
	e.audit(ctx, p, auditRec{action: audit.ActFSEdit, path: l.uni(l.inner), size: ent.Size, detail: map[string]any{"replacements": n}}, err)
	return n, ent, err
}

func (e *Engine) edit(ctx context.Context, l *loc, oldText, newText string, all bool) (int, Entry, error) {
	if oldText == "" {
		return 0, Entry{}, vfs.Errorf("edit", l.uni(l.inner), vfs.ErrConflict, "要替换的文本不能为空")
	}
	st, err := l.storage(ctx)
	if err != nil {
		return 0, Entry{}, err
	}
	data, before, err := e.readSmall(ctx, l, st, MaxEditSize)
	if err != nil {
		return 0, Entry{}, err
	}
	if !utf8.Valid(data) {
		return 0, Entry{}, vfs.Errorf("edit", l.uni(l.inner), vfs.ErrNotSupported, "不是 UTF-8 文本文件")
	}
	n := bytes.Count(data, []byte(oldText))
	switch {
	case n == 0:
		return 0, Entry{}, vfs.Errorf("edit", l.uni(l.inner), vfs.ErrConflict, "没有找到要替换的文本")
	case n > 1 && !all:
		return 0, Entry{}, vfs.Errorf("edit", l.uni(l.inner), vfs.ErrConflict, "要替换的文本出现了 %d 次，请给出更多上下文使其唯一，或选择全部替换", n)
	}
	var out []byte
	if all {
		out = bytes.ReplaceAll(data, []byte(oldText), []byte(newText))
	} else {
		out = bytes.Replace(data, []byte(oldText), []byte(newText), 1)
	}
	if err := e.unchanged(ctx, l, st, before); err != nil {
		return 0, Entry{}, err
	}
	ve, err := e.putFile(ctx, l.inst, st, l.inner, bytes.NewReader(out), vfs.PutOptions{Size: int64(len(out)), Overwrite: true, MIME: before.MIME})
	if err != nil {
		return 0, Entry{}, err
	}
	e.publishChanged(l, l.inner)
	if !all {
		n = 1
	}
	return n, l.toEntry(ve), nil
}

// readSmall 读取不超过 max 字节的整个文件。
func (e *Engine) readSmall(ctx context.Context, l *loc, st vfs.Storage, max int64) ([]byte, vfs.Entry, error) {
	ve, err := st.Stat(ctx, l.inner)
	l.inst.noteErr(err)
	if err != nil {
		return nil, ve, err
	}
	if ve.IsDir {
		return nil, ve, vfs.Errorf("read", l.uni(l.inner), vfs.ErrIsDir, "是目录")
	}
	if ve.Size > max {
		return nil, ve, vfs.Errorf("read", l.uni(l.inner), vfs.ErrTooLarge, "文件超过 %d 字节，不能直接编辑", max)
	}
	rc, err := st.Open(ctx, l.inner, vfs.ReadOptions{Length: -1})
	l.inst.noteErr(err)
	if err != nil {
		return nil, ve, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(ctxReader{ctx, rc}, max+1))
	if err != nil {
		return nil, ve, err
	}
	if int64(len(data)) > max {
		return nil, ve, vfs.Errorf("read", l.uni(l.inner), vfs.ErrTooLarge, "文件超过 %d 字节，不能直接编辑", max)
	}
	return data, ve, nil
}

// unchanged 核对文件自 before 以来没有被修改（大小、修改时间、已知哈希）。
func (e *Engine) unchanged(ctx context.Context, l *loc, st vfs.Storage, before vfs.Entry) error {
	now, err := st.Stat(ctx, l.inner)
	l.inst.noteErr(err)
	if err != nil {
		return err
	}
	if now.Size != before.Size || !now.ModTime.Equal(before.ModTime) {
		return vfs.Errorf("edit", l.uni(l.inner), vfs.ErrConflict, "文件在编辑期间被修改，请重试")
	}
	for k, v := range before.Hashes {
		if w, ok := now.Hashes[k]; ok && !strings.EqualFold(v, w) {
			return vfs.Errorf("edit", l.uni(l.inner), vfs.ErrConflict, "文件在编辑期间被修改，请重试")
		}
	}
	return nil
}

// Append 实现 FS：把原内容与追加内容拼进暂存文件后整体写回（文件不存在时新建）。
func (e *Engine) Append(ctx context.Context, p *Principal, path string, r io.Reader) (Entry, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return Entry{}, err
	}
	l, err := e.locate(ctx, a, path, PermWrite)
	if err != nil {
		return Entry{}, err
	}
	ent, err := e.appendFile(ctx, l, r)
	e.audit(ctx, p, auditRec{action: audit.ActFSAppend, path: l.uni(l.inner), size: ent.Size}, err)
	return ent, err
}

func (e *Engine) appendFile(ctx context.Context, l *loc, r io.Reader) (Entry, error) {
	if err := l.checkWritePath(); err != nil {
		return Entry{}, err
	}
	st, err := l.storage(ctx)
	if err != nil {
		return Entry{}, err
	}
	before, err := st.Stat(ctx, l.inner)
	l.inst.noteErr(err)
	if errors.Is(err, vfs.ErrNotExist) {
		return e.write(ctx, l, r, WriteOptions{Size: -1, IfAbsent: true})
	}
	if err != nil {
		return Entry{}, err
	}
	if before.IsDir {
		return Entry{}, vfs.Errorf("append", l.uni(l.inner), vfs.ErrIsDir, "是目录")
	}
	tmp, err := os.CreateTemp(e.SpoolDir(), "append-*.part")
	if err != nil {
		return Entry{}, vfs.Wrap("append", l.uni(l.inner), vfs.ErrUnavailable, err)
	}
	defer func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}()
	_ = tmp.Chmod(0o600)
	rc, err := st.Open(ctx, l.inner, vfs.ReadOptions{Length: -1})
	l.inst.noteErr(err)
	if err != nil {
		return Entry{}, err
	}
	_, err = io.Copy(tmp, ctxReader{ctx, rc})
	rc.Close()
	if err != nil {
		return Entry{}, err
	}
	if _, err := io.Copy(tmp, ctxReader{ctx, r}); err != nil {
		return Entry{}, err
	}
	size, err := tmp.Seek(0, io.SeekCurrent)
	if err != nil {
		return Entry{}, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return Entry{}, err
	}
	if err := e.unchanged(ctx, l, st, before); err != nil {
		return Entry{}, err
	}
	ve, err := e.putFile(ctx, l.inst, st, l.inner, tmp, vfs.PutOptions{Size: size, Overwrite: true, MIME: before.MIME})
	if err != nil {
		return Entry{}, err
	}
	e.publishChanged(l, l.inner)
	return l.toEntry(ve), nil
}

// Mkdir 实现 FS。
func (e *Engine) Mkdir(ctx context.Context, p *Principal, path string) (Entry, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return Entry{}, err
	}
	l, err := e.locate(ctx, a, path, PermWrite)
	if err != nil {
		return Entry{}, err
	}
	ent, err := e.mkdir(ctx, l)
	e.audit(ctx, p, auditRec{action: audit.ActFSMkdir, path: l.uni(l.inner)}, err)
	return ent, err
}

func (e *Engine) mkdir(ctx context.Context, l *loc) (Entry, error) {
	if err := l.checkWritePath(); err != nil {
		return Entry{}, err
	}
	st, err := l.storage(ctx)
	if err != nil {
		return Entry{}, err
	}
	err = st.Mkdir(ctx, l.inner)
	l.inst.noteErr(err)
	if err != nil {
		return Entry{}, err
	}
	e.publishChanged(l, l.inner)
	ve, err := st.Stat(ctx, l.inner)
	if err != nil {
		return l.toEntry(vfs.Entry{Path: l.inner, Name: vfs.Base(l.inner), IsDir: true, ModTime: time.Now()}), nil
	}
	return l.toEntry(ve), nil
}

// ---------- 改名、移动、复制 ----------

// Rename 实现 FS。
func (e *Engine) Rename(ctx context.Context, p *Principal, path, newName string) (Entry, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return Entry{}, err
	}
	l, err := e.locate(ctx, a, path, PermWrite)
	if err != nil {
		return Entry{}, err
	}
	var ent Entry
	dstUni := ""
	err = func() error {
		if l.inner == "/" {
			return vfs.Errorf("rename", l.uni(l.inner), vfs.ErrInvalidPath, "存储根目录请在存储设置里改名")
		}
		if err := l.checkName(newName); err != nil {
			return err
		}
		dst := l.at(vfs.Join(vfs.Dir(l.inner), newName))
		dstUni = dst.uni(dst.inner)
		if dst.inner == l.inner {
			x, err := e.stat(ctx, a, l.uni(l.inner))
			ent = x
			return err
		}
		if err := a.check(dst, PermWrite); err != nil {
			return err
		}
		x, _, err := e.sameStorageMove(ctx, a, l, dst, ConflictError, true)
		if err != nil {
			return err
		}
		ent = *x
		return nil
	}()
	e.audit(ctx, p, auditRec{action: audit.ActFSRename, path: l.uni(l.inner), path2: dstUni}, err)
	return ent, err
}

// Move 实现 FS。dst 是完整的目标路径。
func (e *Engine) Move(ctx context.Context, p *Principal, src, dst string, c Conflict) (*Entry, *Task, error) {
	return e.moveOrCopy(ctx, p, src, dst, c, true)
}

// Copy 实现 FS。dst 是完整的目标路径。
func (e *Engine) Copy(ctx context.Context, p *Principal, src, dst string, c Conflict) (*Entry, *Task, error) {
	return e.moveOrCopy(ctx, p, src, dst, c, false)
}

func (e *Engine) moveOrCopy(ctx context.Context, p *Principal, src, dst string, c Conflict, move bool) (*Entry, *Task, error) {
	action, kind := audit.ActFSCopy, "copy"
	if move {
		action, kind = audit.ActFSMove, "move"
	}
	a, err := e.access(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	need := PermRead
	if move {
		need = PermWrite
	}
	var ent *Entry
	var task *Task
	sl, err := e.locate(ctx, a, src, need)
	if err != nil {
		e.audit(ctx, p, auditRec{action: action, path: src, path2: dst}, err)
		return nil, nil, err
	}
	dl, err := e.locate(ctx, a, dst, PermWrite)
	if err == nil {
		err = func() error {
			if sl.inner == "/" {
				return vfs.Errorf(kind, sl.uni(sl.inner), vfs.ErrInvalidPath, "不能%s存储根目录", map[bool]string{true: "移动", false: "复制"}[move])
			}
			if err := dl.checkWritePath(); err != nil {
				return err
			}
			if c == "" {
				c = ConflictError
			}
			if sl.inst == dl.inst {
				if vfs.IsUnder(dl.inner, sl.inner) {
					return vfs.Errorf(kind, dl.uni(dl.inner), vfs.ErrInvalidPath, "不能把目录%s到它自己里面", map[bool]string{true: "移动", false: "复制"}[move])
				}
				var err error
				if move {
					ent, task, err = e.sameStorageMove(ctx, a, sl, dl, c, false)
				} else {
					ent, task, err = e.sameStorageCopy(ctx, a, sl, dl, c)
				}
				return err
			}
			var err error
			task, err = e.newTask(ctx, a.p, TaskSpec{Kind: kind, Src: sl.uni(sl.inner), Dst: dl.uni(dl.inner), Conflict: c})
			return err
		}()
	}
	rec := auditRec{action: action, path: sl.uni(sl.inner), path2: dst}
	if dl != nil {
		rec.path2 = dl.uni(dl.inner)
	}
	if task != nil {
		rec.detail = map[string]any{"task_id": task.ID}
	}
	if ent != nil {
		rec.size = ent.Size
	}
	e.audit(ctx, p, rec, err)
	return ent, task, err
}

func (e *Engine) newTask(ctx context.Context, p *Principal, spec TaskSpec) (*Task, error) {
	ts := e.taskSvc()
	if ts == nil {
		return nil, vfs.Errorf(spec.Kind, spec.Src, vfs.ErrNotSupported, "传输任务不可用")
	}
	t, err := ts.Create(ctx, p, spec)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// prepareDst 按冲突策略处理同一存储内的目标：返回最终目标、是否覆盖；skip 时返回已存在的条目。
func (e *Engine) prepareDst(ctx context.Context, a *access, dl *loc, st vfs.Storage, c Conflict, srcIsDir bool) (*loc, bool, *Entry, error) {
	cur, err := st.Stat(ctx, dl.inner)
	dl.inst.noteErr(err)
	if errors.Is(err, vfs.ErrNotExist) {
		return dl, false, nil, nil
	}
	if err != nil {
		return nil, false, nil, err
	}
	switch c {
	case ConflictSkip:
		x := dl.toEntry(cur)
		return nil, false, &x, nil
	case ConflictOverwrite, ConflictUpdate:
		if cur.IsDir != srcIsDir {
			return nil, false, nil, vfs.Errorf("overwrite", dl.uni(dl.inner), vfs.ErrConflict, "目标与源一个是文件一个是目录，不能覆盖")
		}
		return dl, true, nil, nil
	case ConflictRename:
		nl, err := e.freeName(ctx, dl, st)
		return nl, false, nil, err
	}
	return nil, false, nil, vfs.Errorf("write", dl.uni(dl.inner), vfs.ErrExist, "目标已存在")
}

func (e *Engine) ensureParent(ctx context.Context, l *loc, st vfs.Storage) error {
	parent := vfs.Dir(l.inner)
	if parent == "/" {
		return nil
	}
	err := st.Mkdir(ctx, parent)
	l.inst.noteErr(err)
	return err
}

// sameStorageMove 同一存储内移动：Mover 优先；否则小文件复制 + 删除，目录与大文件转任务。
func (e *Engine) sameStorageMove(ctx context.Context, a *access, sl, dl *loc, c Conflict, renameOnly bool) (*Entry, *Task, error) {
	st, err := sl.storage(ctx)
	if err != nil {
		return nil, nil, err
	}
	src, err := st.Stat(ctx, sl.inner)
	sl.inst.noteErr(err)
	if err != nil {
		return nil, nil, err
	}
	target, overwrite, skipped, err := e.prepareDst(ctx, a, dl, st, c, src.IsDir)
	if err != nil || skipped != nil {
		return skipped, nil, err
	}
	if overwrite && src.IsDir {
		// 目录覆盖目录：交给任务逐个文件合并
		if renameOnly {
			return nil, nil, vfs.Errorf("rename", target.uni(target.inner), vfs.ErrExist, "目标已存在")
		}
		t, err := e.newTask(ctx, a.p, TaskSpec{Kind: "move", Src: sl.uni(sl.inner), Dst: target.uni(target.inner), Conflict: c})
		return nil, t, err
	}
	if m, ok := st.(vfs.Mover); ok {
		if err := e.ensureParent(ctx, target, st); err != nil {
			return nil, nil, err
		}
		ve, err := m.Move(ctx, sl.inner, target.inner, overwrite)
		sl.inst.noteErr(err)
		if err == nil {
			e.publishChanged(sl, sl.inner)
			e.publishChanged(target, target.inner)
			x := target.toEntry(ve)
			return &x, nil, nil
		}
		if !errors.Is(err, vfs.ErrNotSupported) {
			return nil, nil, err
		}
	}
	if renameOnly && (src.IsDir || src.Size < 0 || src.Size > e.opt.SyncCopyLimit) {
		return nil, nil, vfs.Errorf("rename", sl.uni(sl.inner), vfs.ErrNotSupported, "该存储不支持直接改名目录或大文件，请改用移动（会创建传输任务）")
	}
	if src.IsDir || src.Size < 0 || src.Size > e.opt.SyncCopyLimit {
		t, err := e.newTask(ctx, a.p, TaskSpec{Kind: "move", Src: sl.uni(sl.inner), Dst: target.uni(target.inner), Conflict: c})
		return nil, t, err
	}
	ve, err := e.copyFileSame(ctx, sl, target, st, src, overwrite)
	if err != nil {
		return nil, nil, err
	}
	err = st.Remove(ctx, sl.inner)
	sl.inst.noteErr(err)
	if err != nil {
		return nil, nil, err
	}
	e.publishChanged(sl, sl.inner)
	e.publishChanged(target, target.inner)
	x := target.toEntry(ve)
	return &x, nil, nil
}

func (e *Engine) copyFileSame(ctx context.Context, sl, dl *loc, st vfs.Storage, src vfs.Entry, overwrite bool) (vfs.Entry, error) {
	if cp, ok := st.(vfs.Copier); ok {
		if err := e.ensureParent(ctx, dl, st); err != nil {
			return vfs.Entry{}, err
		}
		ve, err := cp.Copy(ctx, sl.inner, dl.inner, overwrite)
		sl.inst.noteErr(err)
		if err == nil || !errors.Is(err, vfs.ErrNotSupported) {
			return ve, err
		}
	}
	return e.streamCopyFile(ctx, sl, st, dl, st, src, overwrite, nil)
}

// sameStorageCopy 同一存储内复制：Copier 优先（目录也同步完成）；否则小文件读写复制，目录与大文件转任务。
func (e *Engine) sameStorageCopy(ctx context.Context, a *access, sl, dl *loc, c Conflict) (*Entry, *Task, error) {
	st, err := sl.storage(ctx)
	if err != nil {
		return nil, nil, err
	}
	src, err := st.Stat(ctx, sl.inner)
	sl.inst.noteErr(err)
	if err != nil {
		return nil, nil, err
	}
	target, overwrite, skipped, err := e.prepareDst(ctx, a, dl, st, c, src.IsDir)
	if err != nil || skipped != nil {
		return skipped, nil, err
	}
	if overwrite && src.IsDir {
		t, err := e.newTask(ctx, a.p, TaskSpec{Kind: "copy", Src: sl.uni(sl.inner), Dst: target.uni(target.inner), Conflict: c})
		return nil, t, err
	}
	if cp, ok := st.(vfs.Copier); ok {
		if err := e.ensureParent(ctx, target, st); err != nil {
			return nil, nil, err
		}
		ve, err := cp.Copy(ctx, sl.inner, target.inner, overwrite)
		sl.inst.noteErr(err)
		if err == nil {
			e.publishChanged(target, target.inner)
			x := target.toEntry(ve)
			return &x, nil, nil
		}
		if !errors.Is(err, vfs.ErrNotSupported) {
			return nil, nil, err
		}
	}
	if src.IsDir || src.Size < 0 || src.Size > e.opt.SyncCopyLimit {
		t, err := e.newTask(ctx, a.p, TaskSpec{Kind: "copy", Src: sl.uni(sl.inner), Dst: target.uni(target.inner), Conflict: c})
		return nil, t, err
	}
	ve, err := e.streamCopyFile(ctx, sl, st, target, st, src, overwrite, nil)
	if err != nil {
		return nil, nil, err
	}
	e.publishChanged(target, target.inner)
	x := target.toEntry(ve)
	return &x, nil, nil
}

// ---------- 删除 ----------

// Delete 实现 FS：默认进回收站；permanent 或回收站保留天数为 0 时永久删除（令牌需要 purge 权限）。
func (e *Engine) Delete(ctx context.Context, p *Principal, path string, permanent bool) error {
	a, err := e.access(ctx, p)
	if err != nil {
		return err
	}
	l, err := e.locate(ctx, a, path, PermDelete)
	if err != nil {
		e.audit(ctx, p, auditRec{action: audit.ActFSDelete, path: path}, err)
		return err
	}
	purged, size, err := e.delete(ctx, a, l, permanent)
	act := audit.ActFSDelete
	if purged {
		act = audit.ActFSPurge
	}
	e.audit(ctx, p, auditRec{action: act, path: l.uni(l.inner), size: size}, err)
	return err
}

func (e *Engine) delete(ctx context.Context, a *access, l *loc, permanent bool) (purged bool, size int64, err error) {
	if l.inner == "/" {
		return false, 0, vfs.Errorf("delete", l.uni(l.inner), vfs.ErrInvalidPath, "不能删除存储根目录")
	}
	st, err := l.storage(ctx)
	if err != nil {
		return false, 0, err
	}
	ent, err := st.Stat(ctx, l.inner)
	l.inst.noteErr(err)
	if err != nil {
		return false, 0, err
	}
	days := e.trashDays(ctx, l.inst)
	if permanent || days == 0 {
		if !a.canPurge(l.inst, l.uni(l.inner)) {
			if !permanent {
				return true, 0, vfs.Errorf("delete", l.uni(l.inner), vfs.ErrPermission, "回收站已关闭，删除即永久删除，需要永久删除（purge）权限")
			}
			return true, 0, vfs.Errorf("delete", l.uni(l.inner), vfs.ErrPermission, "没有永久删除（purge）权限")
		}
		err = st.Remove(ctx, l.inner)
		l.inst.noteErr(err)
		if err == nil {
			e.publishChanged(l, l.inner)
		}
		return true, ent.Size, err
	}
	if err := e.trashPut(ctx, a.p, l, st, ent, days); err != nil {
		return false, 0, err
	}
	e.publishChanged(l, l.inner)
	return false, ent.Size, nil
}

// ---------- 哈希、直链、容量、分享 ----------

// Hash 实现 FS。
func (e *Engine) Hash(ctx context.Context, p *Principal, path, algo string) (string, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return "", err
	}
	l, err := e.locate(ctx, a, path, PermRead)
	if err != nil {
		return "", err
	}
	algo = strings.ToLower(strings.TrimSpace(algo))
	if algo == "" {
		algo = vfs.HashSHA256
	}
	st, err := l.storage(ctx)
	if err != nil {
		return "", err
	}
	return e.hashOf(ctx, l, st, algo)
}

// Link 实现 FS。
func (e *Engine) Link(ctx context.Context, p *Principal, path string, opt vfs.LinkOptions) (vfs.Link, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return vfs.Link{}, err
	}
	l, err := e.locate(ctx, a, path, PermRead)
	if err != nil {
		return vfs.Link{}, err
	}
	link, err := func() (vfs.Link, error) {
		st, err := l.storage(ctx)
		if err != nil {
			return vfs.Link{}, err
		}
		lk, ok := st.(vfs.Linker)
		if !ok {
			return vfs.Link{}, vfs.Errorf("link", l.uni(l.inner), vfs.ErrNotSupported, "该存储不支持直链")
		}
		if opt.Expires <= 0 {
			opt.Expires = DefaultLinkExpiry
		}
		if opt.Expires > MaxLinkExpiry {
			opt.Expires = MaxLinkExpiry
		}
		link, err := lk.Link(ctx, l.inner, opt)
		l.inst.noteErr(err)
		return link, err
	}()
	e.audit(ctx, p, auditRec{action: audit.ActFSLink, path: l.uni(l.inner), detail: map[string]any{"expires_in": opt.Expires.String()}}, err)
	return link, err
}

// Quota 实现 FS。
func (e *Engine) Quota(ctx context.Context, p *Principal, path string) (vfs.Quota, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return vfs.Quota{}, err
	}
	r, err := e.resolve(ctx, path)
	if err != nil {
		return vfs.Quota{}, err
	}
	if r.loc == nil {
		return vfs.Quota{}, vfs.Errorf("quota", r.path, vfs.ErrInvalidPath, "请指定一个存储")
	}
	l := r.loc
	uni := l.uni(l.inner)
	if a.perm(l.inst, uni) < PermRead && !a.traverse(l.inst, uni) {
		return vfs.Quota{}, vfs.Errorf("quota", uni, vfs.ErrNotExist, "路径不存在")
	}
	st, err := l.storage(ctx)
	if err != nil {
		return vfs.Quota{}, err
	}
	q, ok := st.(vfs.Quotaer)
	if !ok {
		return vfs.Quota{}, vfs.Errorf("quota", uni, vfs.ErrNotSupported, "该存储不提供容量信息")
	}
	res, err := q.Quota(ctx)
	l.inst.noteErr(err)
	return res, err
}

// CreateShare 实现 FS：全部路径必须在同一个存储里，且有写入权限（分享会把数据公开出去）。
func (e *Engine) CreateShare(ctx context.Context, p *Principal, paths []string, opt vfs.ShareOptions) (vfs.Share, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return vfs.Share{}, err
	}
	var share vfs.Share
	var first *loc
	var unis []string
	err = func() error {
		if len(paths) == 0 {
			return vfs.Errorf("share", "", vfs.ErrInvalidPath, "请指定要分享的路径")
		}
		var inners []string
		for _, pth := range paths {
			l, err := e.locate(ctx, a, pth, PermWrite)
			if err != nil {
				return err
			}
			if first == nil {
				first = l
			} else if l.inst != first.inst {
				return vfs.Errorf("share", pth, vfs.ErrInvalidPath, "一次分享的文件必须在同一个存储里")
			}
			if l.inner == "/" {
				return vfs.Errorf("share", pth, vfs.ErrInvalidPath, "不能分享存储根目录")
			}
			inners = append(inners, l.inner)
			unis = append(unis, l.uni(l.inner))
		}
		st, err := first.storage(ctx)
		if err != nil {
			return err
		}
		sh, ok := st.(vfs.Sharer)
		if !ok {
			return vfs.Errorf("share", unis[0], vfs.ErrNotSupported, "该存储不支持分享链接")
		}
		share, err = sh.CreateShare(ctx, inners, opt)
		first.inst.noteErr(err)
		if err != nil {
			return err
		}
		share.Paths = mapPaths(first, share.Paths)
		return nil
	}()
	e.audit(ctx, p, auditRec{action: audit.ActFSShare, path: strings.Join(unis, "\n"), detail: map[string]any{"share_id": share.ID}}, err)
	return share, err
}

func mapPaths(l *loc, inner []string) []string {
	out := make([]string, 0, len(inner))
	for _, pth := range inner {
		if c, err := vfs.CleanPath(pth); err == nil {
			out = append(out, l.uni(c))
		}
	}
	return out
}

// ListShares 实现 FS：只返回身份对其全部路径都有读权限的分享。
func (e *Engine) ListShares(ctx context.Context, p *Principal, storage string) ([]vfs.Share, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return nil, err
	}
	l, st, err := e.shareStorage(ctx, a, storage)
	if err != nil {
		return nil, err
	}
	sh := st.(vfs.Sharer)
	list, err := sh.ListShares(ctx)
	l.inst.noteErr(err)
	if err != nil {
		return nil, err
	}
	out := []vfs.Share{}
	for _, s := range list {
		s.Paths = mapPaths(l, s.Paths)
		ok := len(s.Paths) > 0
		for _, pth := range s.Paths {
			if a.perm(l.inst, pth) < PermRead {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, s)
		}
	}
	return out, nil
}

// CancelShare 实现 FS：需要对分享的全部路径有写入权限。
func (e *Engine) CancelShare(ctx context.Context, p *Principal, storage, id string) error {
	a, err := e.access(ctx, p)
	if err != nil {
		return err
	}
	var paths []string
	err = func() error {
		l, st, err := e.shareStorage(ctx, a, storage)
		if err != nil {
			return err
		}
		sh := st.(vfs.Sharer)
		list, err := sh.ListShares(ctx)
		l.inst.noteErr(err)
		if err != nil {
			return err
		}
		for _, s := range list {
			if s.ID != id {
				continue
			}
			paths = mapPaths(l, s.Paths)
			for _, pth := range paths {
				if a.perm(l.inst, pth) < PermWrite {
					return vfs.Errorf("share", pth, vfs.ErrPermission, "没有取消这个分享的权限")
				}
			}
			err := sh.CancelShare(ctx, id)
			l.inst.noteErr(err)
			return err
		}
		return vfs.Errorf("share", id, vfs.ErrNotExist, "分享不存在")
	}()
	e.audit(ctx, p, auditRec{action: audit.ActFSShareCancel, path: strings.Join(paths, "\n"), detail: map[string]any{"share_id": id}}, err)
	return err
}

func (e *Engine) shareStorage(ctx context.Context, a *access, storage string) (*loc, vfs.Storage, error) {
	name := strings.Trim(storage, "/")
	if name == "" {
		return nil, nil, vfs.Errorf("share", "", vfs.ErrInvalidPath, "请指定存储")
	}
	r, err := e.resolve(ctx, "/"+name)
	if err != nil {
		return nil, nil, err
	}
	if r.loc == nil || r.loc.inner != "/" {
		return nil, nil, vfs.Errorf("share", "/"+name, vfs.ErrInvalidPath, "请指定存储")
	}
	l := r.loc
	if !a.traverse(l.inst, l.prefix) {
		return nil, nil, vfs.Errorf("share", "/"+name, vfs.ErrNotExist, "路径不存在")
	}
	st, err := l.storage(ctx)
	if err != nil {
		return nil, nil, err
	}
	if _, ok := st.(vfs.Sharer); !ok {
		return nil, nil, vfs.Errorf("share", l.prefix, vfs.ErrNotSupported, "该存储不支持分享链接")
	}
	return l, st, nil
}
