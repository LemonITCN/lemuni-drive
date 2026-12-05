package engine

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/trash"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// trashDays 返回存储的回收站保留天数：存储选项 > 全局设置 > 默认 30 天。0 表示删除不进回收站。
func (e *Engine) trashDays(ctx context.Context, in *instance) int {
	rec := in.record()
	if rec != nil && rec.Options != nil {
		if v, ok := rec.Options[StorageOptTrashDays].(float64); ok && v >= 0 {
			return int(v)
		}
	}
	var days int
	if err := e.st.GetSetting(ctx, SettingTrashDays, &days); err == nil && days >= 0 {
		return days
	}
	return DefaultTrashDays
}

// putter 给回收站与兜底复制用的写入函数（带暂存、哈希等兜底）。
func (e *Engine) putter(in *instance, st vfs.Storage) trash.Putter {
	return func(ctx context.Context, p string, r io.Reader, size int64, mod time.Time) error {
		_, err := e.putFile(ctx, in, st, p, r, vfs.PutOptions{Size: size, ModTime: mod, Overwrite: true})
		return err
	}
}

// trashPut 把条目放进回收站并记录。
func (e *Engine) trashPut(ctx context.Context, p *Principal, l *loc, st vfs.Storage, ent vfs.Entry, days int) error {
	rec := l.inst.record()
	if l.inst.isRemote() {
		// 远程服务器上的存储：交给服务器的回收站（lemuni 驱动实现 Trasher），本机不留记录
		t, ok := st.(vfs.Trasher)
		if !ok {
			return vfs.Errorf("delete", l.uni(l.inner), vfs.ErrNotSupported, "该远程存储不支持回收站，请使用永久删除")
		}
		_, err := t.Trash(ctx, l.inner)
		l.inst.noteErr(err)
		return err
	}
	id := ulid.Make().String()
	method, ref, err := trash.Put(ctx, st, l.inner, id, e.putter(l.inst, st))
	l.inst.noteErr(err)
	if err != nil {
		return err
	}
	now := e.st.Now()
	item := &store.TrashItem{
		ID: id, StorageID: rec.ID, Path: l.inner, IsDir: ent.IsDir, Size: ent.Size, Method: method, Ref: ref,
		DeletedBy: p.UserID, DeletedName: p.Username, TokenID: p.TokenID, Source: string(p.Source), Deleted: now,
		Expires: now.Add(time.Duration(days) * 24 * time.Hour),
	}
	if item.Source == "" {
		item.Source = string(SourceLocal)
	}
	if err := e.st.CreateTrash(context.WithoutCancel(ctx), item); err != nil {
		// 记录写失败时把条目放回去，避免数据进了回收站却没有记录（找不回来也清不掉）
		if rerr := trash.Restore(context.WithoutCancel(ctx), st, method, ref, l.inner, false, e.putter(l.inst, st)); rerr != nil {
			e.log.Error("回收站记录写入失败且无法放回原处", "storage", rec.Name, "ref", ref, "error", rerr)
		}
		return err
	}
	return nil
}

// trashAPI 实现 Trash。
type trashAPI struct{ e *Engine }

func (t *trashAPI) item(ctx context.Context, a *access, id string, need Perm) (*store.TrashItem, *loc, error) {
	e := t.e
	it, err := e.st.TrashByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, vfs.Errorf("trash", id, vfs.ErrNotExist, "回收站条目不存在")
		}
		return nil, nil, err
	}
	rec, err := e.recordByID(ctx, it.StorageID)
	if err != nil {
		return nil, nil, err
	}
	if rec == nil {
		return nil, nil, vfs.Errorf("trash", id, vfs.ErrNotExist, "回收站条目不存在")
	}
	in, err := e.instanceFor(rec)
	if err != nil {
		return nil, nil, err
	}
	l := &loc{inst: in, prefix: "/" + rec.Name, name: rec.Name, inner: it.Path}
	uni := l.uni(it.Path)
	if a.perm(in, uni) < need {
		if a.perm(in, uni) >= PermRead {
			return nil, nil, vfs.Errorf("trash", uni, vfs.ErrPermission, "没有%s权限", permText(need))
		}
		return nil, nil, vfs.Errorf("trash", id, vfs.ErrNotExist, "回收站条目不存在")
	}
	return it, l, nil
}

func toTrashItem(l *loc, it *store.TrashItem) TrashItem {
	return TrashItem{ID: it.ID, Path: l.uni(it.Path), IsDir: it.IsDir, Size: it.Size, DeletedBy: it.DeletedName,
		Source: Source(it.Source), DeletedAt: it.Deleted, ExpiresAt: it.Expires}
}

// List 实现 Trash。storage 为空时列出全部可见存储的回收站。
func (t *trashAPI) List(ctx context.Context, p *Principal, storage string, limit int, cursor string) ([]TrashItem, string, error) {
	e := t.e
	a, err := e.access(ctx, p)
	if err != nil {
		return nil, "", err
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	recs, err := e.records(ctx)
	if err != nil {
		return nil, "", err
	}
	locs := map[int64]*loc{}
	var ids []int64
	for _, rec := range recs {
		if storage != "" && !equalFoldTrim(rec.Name, storage) {
			continue
		}
		in, err := e.instanceFor(rec)
		if err != nil {
			continue
		}
		if !a.traverse(in, "/"+rec.Name) {
			continue
		}
		locs[rec.ID] = &loc{inst: in, prefix: "/" + rec.Name, name: rec.Name}
		ids = append(ids, rec.ID)
	}
	if len(ids) == 0 {
		return []TrashItem{}, "", nil
	}
	raw, err := e.st.ListTrash(ctx, ids, cursor, limit)
	if err != nil {
		return nil, "", err
	}
	out := []TrashItem{}
	for _, it := range raw {
		l := locs[it.StorageID]
		if l == nil || a.perm(l.inst, l.uni(it.Path)) < PermRead {
			continue
		}
		out = append(out, toTrashItem(l, it))
	}
	next := ""
	if len(raw) == limit {
		next = raw[len(raw)-1].ID
	}
	return out, next, nil
}

// Restore 实现 Trash：恢复到原路径；原路径已有内容时按冲突策略处理（native 方法由网盘自己处理冲突）。
func (t *trashAPI) Restore(ctx context.Context, p *Principal, id string, c Conflict) (Entry, error) {
	e := t.e
	a, err := e.access(ctx, p)
	if err != nil {
		return Entry{}, err
	}
	var ent Entry
	var uni string
	err = func() error {
		it, l, err := t.item(ctx, a, id, PermWrite)
		if err != nil {
			return err
		}
		uni = l.uni(it.Path)
		if err := l.writable(); err != nil {
			return err
		}
		st, err := l.storage(ctx)
		if err != nil {
			return err
		}
		dst := l
		overwrite := false
		if it.Method != trash.MethodNative {
			cur, err := st.Stat(ctx, it.Path)
			if err == nil {
				switch c {
				case ConflictOverwrite, ConflictUpdate:
					if cur.IsDir != it.IsDir {
						return vfs.Errorf("restore", uni, vfs.ErrConflict, "原位置上的条目类型不同，不能覆盖")
					}
					overwrite = true
				case ConflictRename:
					if dst, err = e.freeName(ctx, l, st); err != nil {
						return err
					}
				case ConflictSkip:
					ent = l.toEntry(cur)
					return nil
				default:
					return vfs.Errorf("restore", uni, vfs.ErrExist, "原位置已有同名条目")
				}
			} else if !errors.Is(err, vfs.ErrNotExist) {
				return err
			}
		}
		err = trash.Restore(ctx, st, it.Method, it.Ref, dst.inner, overwrite, e.putter(l.inst, st))
		l.inst.noteErr(err)
		if err != nil {
			return err
		}
		if err := e.st.DeleteTrash(context.WithoutCancel(ctx), it.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		e.publishChanged(dst, dst.inner)
		uni = dst.uni(dst.inner)
		if ve, err := st.Stat(ctx, dst.inner); err == nil {
			ent = dst.toEntry(ve)
		} else {
			ent = dst.toEntry(vfs.Entry{Path: dst.inner, Name: vfs.Base(dst.inner), IsDir: it.IsDir, Size: it.Size})
		}
		return nil
	}()
	e.audit(ctx, p, auditRec{action: audit.ActFSRestore, path: uni, size: ent.Size, detail: map[string]any{"trash_id": id}}, err)
	return ent, err
}

// Purge 实现 Trash：永久删除回收站条目（令牌需要 purge 权限）。
func (t *trashAPI) Purge(ctx context.Context, p *Principal, id string) error {
	e := t.e
	a, err := e.access(ctx, p)
	if err != nil {
		return err
	}
	var uni string
	var size int64
	err = func() error {
		it, l, err := t.item(ctx, a, id, PermDelete)
		if err != nil {
			return err
		}
		uni, size = l.uni(it.Path), it.Size
		if !a.canPurge(l.inst, uni) {
			return vfs.Errorf("purge", uni, vfs.ErrPermission, "没有永久删除（purge）权限")
		}
		st, err := l.storage(ctx)
		if err != nil {
			return err
		}
		err = trash.Purge(ctx, st, it.Method, it.Ref)
		l.inst.noteErr(err)
		if err != nil {
			return err
		}
		if err := e.st.DeleteTrash(context.WithoutCancel(ctx), it.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return nil
	}()
	e.audit(ctx, p, auditRec{action: audit.ActFSPurge, path: uni, size: size, detail: map[string]any{"trash_id": id}}, err)
	return err
}

// PurgeExpiredTrash 清空已到期的回收站条目，返回清空的条数。存储暂时不可用的条目留到下次。
func (e *Engine) PurgeExpiredTrash(ctx context.Context) (int, error) {
	items, err := e.st.ExpiredTrash(ctx, e.st.Now(), 500)
	if err != nil {
		return 0, err
	}
	n := 0
	sys := &Principal{LocalOwner: true, Source: SourceSystem, Username: "system"}
	for _, it := range items {
		if ctx.Err() != nil {
			break
		}
		rec, err := e.recordByID(ctx, it.StorageID)
		if err != nil || rec == nil {
			continue
		}
		in, err := e.instanceFor(rec)
		if err != nil {
			continue
		}
		st, err := in.storage(ctx)
		if err != nil {
			continue
		}
		err = trash.Purge(ctx, st, it.Method, it.Ref)
		in.noteErr(err)
		if err != nil {
			e.log.Warn("回收站条目到期清空失败", "storage", rec.Name, "error", safeMsg(err))
			continue
		}
		if err := e.st.DeleteTrash(ctx, it.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			continue
		}
		e.audit(ctx, sys, auditRec{action: audit.ActFSPurge, path: "/" + rec.Name + it.Path, size: it.Size, detail: map[string]any{"trash_id": it.ID, "reason": "expired"}}, nil)
		n++
	}
	return n, nil
}

// DeleteInfo 给界面在删除确认框里说明：每个条目「移到回收站」时进网盘自带回收站还是 LemuniDrive 模拟的回收站，
// 以及调用者能否彻底删除。需要 delete 权限；不实际删除任何东西。
func (e *Engine) DeleteInfo(ctx context.Context, p *Principal, paths []string) (DeleteInfo, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return DeleteInfo{}, err
	}
	if len(paths) == 0 || len(paths) > 1000 {
		return DeleteInfo{}, vfs.Errorf("delete", "", vfs.ErrInvalidPath, "条目数量必须在 1 到 1000 之间")
	}
	out := DeleteInfo{CanPurge: true, Items: make([]DeleteInfoItem, 0, len(paths))}
	for i, path := range paths {
		l, err := e.locate(ctx, a, path, PermDelete)
		if err != nil {
			return DeleteInfo{}, err
		}
		it := DeleteInfoItem{Path: l.uni(l.inner), Days: e.trashDays(ctx, l.inst), CanPurge: a.canPurge(l.inst, l.uni(l.inner))}
		switch {
		case it.Days == 0:
			it.Mode = TrashOff
		default:
			it.Mode = TrashEmulated
			if st, err := l.storage(ctx); err == nil {
				if _, ok := st.(vfs.Trasher); ok {
					it.Mode = TrashNative
					if c, ok := st.(vfs.NativeTrashChecker); ok && !c.NativeTrash(ctx, l.inner) {
						it.Mode = TrashEmulated
					}
				}
			}
		}
		if i == 0 {
			out.Mode = it.Mode
		} else if out.Mode != it.Mode {
			out.Mode = TrashMixed
		}
		if it.Days > 0 && (out.Days == 0 || it.Days < out.Days) {
			out.Days = it.Days
		}
		out.CanPurge = out.CanPurge && it.CanPurge
		out.Items = append(out.Items, it)
	}
	return out, nil
}
