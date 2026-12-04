package vfscache

import (
	"context"
	"errors"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func toRemote(rel string, e engine.Entry) remoteAttr {
	return remoteAttr{Path: rel, Name: vfs.Base(rel), IsDir: e.IsDir, Size: e.Size, ModTime: e.ModTime}
}

func (a remoteAttr) attr() Attr {
	size := a.Size
	if size < 0 {
		size = 0
	}
	if a.IsDir {
		size = 0
	}
	return Attr{Path: a.Path, Name: a.Name, IsDir: a.IsDir, Size: size, ModTime: a.ModTime}
}

// remoteStat 查询远端属性（经 30 秒缓存）。
func (c *Cache) remoteStat(ctx context.Context, rel string) (remoteAttr, error) {
	if a, ok := c.meta.getStat(rel); ok {
		return a, nil
	}
	if c.meta.negative(rel) {
		return remoteAttr{}, vfs.Wrap("stat", rel, vfs.ErrNotExist, nil)
	}
	e, err := c.fs.Stat(ctx, c.p, c.unified(rel))
	if err != nil {
		return remoteAttr{}, err
	}
	a := toRemote(rel, e)
	c.meta.putStat(a)
	return a, nil
}

// remoteList 列出远端目录的全部条目（经 30 秒缓存）。
func (c *Cache) remoteList(ctx context.Context, rel string) ([]remoteAttr, error) {
	if d, ok := c.meta.getDir(rel); ok {
		return d.entries, nil
	}
	var out []remoteAttr
	cursor := ""
	for {
		res, err := c.fs.List(ctx, c.p, c.unified(rel), vfs.ListOptions{Cursor: cursor, Limit: 1000})
		if err != nil {
			return nil, err
		}
		for _, e := range res.Items {
			name := e.Name
			if name == "" {
				name = vfs.Base(e.Path)
			}
			if vfs.ValidName(name) != nil {
				continue // 后端返回了本地无法表示的名字（含 / 或控制字符），跳过
			}
			out = append(out, toRemote(vfs.Join(rel, name), e))
		}
		if res.NextCursor == "" || res.NextCursor == cursor {
			break
		}
		cursor = res.NextCursor
	}
	c.meta.putDir(rel, out)
	return out, nil
}

// decorate 给属性加上缓存状态；本地有更新内容时用本地的大小与时间。
func (c *Cache) decorate(a *Attr, it *item, pinned bool) {
	a.Pinned = pinned
	if it == nil {
		return
	}
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.removed {
		return
	}
	a.Cached = it.used
	a.Dirty = it.m.Dirty
	a.Uploading = it.uploading
	a.Error = it.m.UploadErr
	if it.m.Dirty || it.uploading || !it.m.RemoteExists {
		a.Size = it.m.Size
		a.ModTime = it.m.ModTime
	}
}

// Stat 查询条目属性（相对挂载根）。
func (c *Cache) Stat(ctx context.Context, rel string) (Attr, error) {
	rel, err := clean(rel)
	if err != nil {
		return Attr{}, err
	}
	c.mu.Lock()
	it := c.items[rel]
	sw := c.streams[rel]
	pinned := c.isPinnedLocked(rel)
	c.mu.Unlock()
	if sw != nil {
		return Attr{Path: rel, Name: vfs.Base(rel), Size: sw.size(), ModTime: time.Now(), Dirty: true}, nil
	}
	if it != nil && it.localAuthoritative() {
		a := Attr{Path: rel, Name: vfs.Base(rel)}
		c.decorate(&a, it, pinned)
		return a, nil
	}
	ra, err := c.remoteStat(ctx, rel)
	if err != nil {
		if it != nil && !errors.Is(err, vfs.ErrNotExist) && !errors.Is(err, vfs.ErrPermission) && !errors.Is(err, vfs.ErrAuthExpired) {
			// 远端暂时不可用：用缓存里记录的远端属性。
			it.mu.Lock()
			a := Attr{Path: rel, Name: vfs.Base(rel), Size: it.m.RemoteSize, ModTime: it.m.RemoteMod}
			removed := it.removed
			it.mu.Unlock()
			if !removed {
				c.decorate(&a, it, pinned)
				return a, nil
			}
		}
		return Attr{}, err
	}
	a := ra.attr()
	if !a.IsDir {
		c.decorate(&a, it, pinned)
	} else {
		a.Pinned = pinned
	}
	return a, nil
}

// List 列出目录（按名称排序），包含本地还没上传的新文件。
func (c *Cache) List(ctx context.Context, rel string) ([]Attr, error) {
	rel, err := clean(rel)
	if err != nil {
		return nil, err
	}
	remote, err := c.remoteList(ctx, rel)
	if err != nil {
		return nil, err
	}
	out := make([]Attr, 0, len(remote))
	idx := make(map[string]int, len(remote))
	for _, r := range remote {
		idx[r.Name] = len(out)
		out = append(out, r.attr())
	}
	type local struct {
		it     *item
		pinned bool
	}
	c.mu.Lock()
	var locals []local
	for p, it := range c.items {
		if p != rel && p != "/" && vfs.Dir(p) == rel {
			locals = append(locals, local{it, c.isPinnedLocked(p)})
		}
	}
	var streams []*streamWriter
	for p, sw := range c.streams {
		if p != "/" && vfs.Dir(p) == rel {
			streams = append(streams, sw)
		}
	}
	dirPinned := c.isPinnedLocked(rel)
	c.mu.Unlock()
	for _, l := range locals {
		name := vfs.Base(l.it.path())
		i, ok := idx[name]
		if !ok {
			if !l.it.localAuthoritative() {
				continue // 远端已经没有了的干净条目
			}
			idx[name] = len(out)
			out = append(out, Attr{Path: vfs.Join(rel, name), Name: name})
			i = len(out) - 1
		}
		if out[i].IsDir {
			continue
		}
		c.decorate(&out[i], l.it, l.pinned)
	}
	for _, sw := range streams {
		name := vfs.Base(sw.rel)
		if _, ok := idx[name]; !ok {
			out = append(out, Attr{Path: sw.rel, Name: name, Size: sw.size(), ModTime: time.Now(), Dirty: true})
		}
	}
	if dirPinned {
		for i := range out {
			out[i].Pinned = true
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (it *item) path() string {
	it.mu.Lock()
	defer it.mu.Unlock()
	return it.m.Path
}

// Mkdir 新建目录。
func (c *Cache) Mkdir(ctx context.Context, rel string) error {
	rel, err := clean(rel)
	if err != nil {
		return err
	}
	if c.opt.ReadOnly {
		return ErrReadOnly
	}
	if _, err := c.Stat(ctx, rel); err == nil {
		return vfs.Wrap("mkdir", rel, vfs.ErrExist, nil)
	}
	if err := c.checkParent(ctx, rel); err != nil {
		return err
	}
	_, err = c.fs.Mkdir(ctx, c.p, c.unified(rel))
	c.meta.invalidatePath(rel)
	return err
}

// itemsUnder 返回 rel 及其下的条目。
func (c *Cache) itemsUnder(rel string) []*item {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []*item
	for p, it := range c.items {
		if vfs.IsUnder(p, rel) {
			out = append(out, it)
		}
	}
	return out
}

// forget 从表里移除并删除条目（调用前应已 hold）。
func (c *Cache) forget(items []*item) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, it := range items {
		it.mu.Lock()
		if c.items[it.m.Path] == it {
			delete(c.items, it.m.Path)
		}
		it.deleteFilesLocked()
		it.mu.Unlock()
	}
}

func holdAll(items []*item) {
	for _, it := range items {
		it.hold()
	}
}

func releaseAll(items []*item) {
	for _, it := range items {
		it.release()
	}
}

// Remove 删除文件（删除走引擎，默认进回收站）。
func (c *Cache) Remove(ctx context.Context, rel string) error {
	rel, err := clean(rel)
	if err != nil {
		return err
	}
	if c.opt.ReadOnly {
		return ErrReadOnly
	}
	c.mu.Lock()
	it := c.items[rel]
	c.mu.Unlock()
	if it != nil {
		it.hold()
		defer it.release()
		it.mu.Lock()
		remote := it.m.RemoteExists
		it.mu.Unlock()
		if !remote {
			// 只在本地的新文件：远端没有，直接丢掉。
			c.forget([]*item{it})
			c.meta.invalidatePath(rel)
			return nil
		}
	}
	a, err := c.remoteStat(ctx, rel)
	if err != nil {
		return err
	}
	if a.IsDir {
		return vfs.Wrap("remove", rel, vfs.ErrIsDir, nil)
	}
	if err := c.fs.Delete(ctx, c.p, c.unified(rel), false); err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return err
	}
	if it != nil {
		c.forget([]*item{it})
	}
	c.meta.invalidatePath(rel)
	return nil
}

// Rmdir 删除空目录。
func (c *Cache) Rmdir(ctx context.Context, rel string) error {
	rel, err := clean(rel)
	if err != nil {
		return err
	}
	if c.opt.ReadOnly {
		return ErrReadOnly
	}
	if rel == "/" {
		return vfs.Wrap("rmdir", rel, vfs.ErrPermission, nil)
	}
	a, err := c.remoteStat(ctx, rel)
	if err != nil {
		return err
	}
	if !a.IsDir {
		return vfs.Wrap("rmdir", rel, vfs.ErrNotDir, nil)
	}
	c.meta.invalidateDir(rel)
	list, err := c.List(ctx, rel)
	if err != nil {
		return err
	}
	if len(list) > 0 {
		return vfs.Wrap("rmdir", rel, vfs.ErrNotEmpty, nil)
	}
	if err := c.fs.Delete(ctx, c.p, c.unified(rel), false); err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return err
	}
	c.meta.invalidateTree(rel)
	c.meta.invalidatePath(rel)
	return nil
}

// RemoveAll 递归删除（WebDAV DELETE 用）。
func (c *Cache) RemoveAll(ctx context.Context, rel string) error {
	rel, err := clean(rel)
	if err != nil {
		return err
	}
	if c.opt.ReadOnly {
		return ErrReadOnly
	}
	if rel == "/" {
		return vfs.Wrap("remove", rel, vfs.ErrPermission, nil)
	}
	a, err := c.Stat(ctx, rel)
	if err != nil {
		return err
	}
	if !a.IsDir {
		return c.Remove(ctx, rel)
	}
	items := c.itemsUnder(rel)
	holdAll(items)
	defer releaseAll(items)
	if err := c.fs.Delete(ctx, c.p, c.unified(rel), false); err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return err
	}
	c.forget(items)
	c.meta.invalidateTree(rel)
	c.meta.invalidatePath(rel)
	return nil
}

// storageKey 返回统一路径的第一段（存储或远程服务器名）。
func storageKey(unified string) string {
	s := strings.TrimPrefix(unified, "/")
	if i := strings.IndexByte(s, '/'); i >= 0 {
		return s[:i]
	}
	return s
}

// Rename 改名 / 移动（目标是文件时覆盖）。跨存储返回 ErrCrossDevice。
func (c *Cache) Rename(ctx context.Context, oldRel, newRel string) error {
	oldRel, err := clean(oldRel)
	if err != nil {
		return err
	}
	newRel, err = clean(newRel)
	if err != nil {
		return err
	}
	if c.opt.ReadOnly {
		return ErrReadOnly
	}
	if oldRel == newRel {
		return nil
	}
	if oldRel == "/" || newRel == "/" {
		return vfs.Wrap("rename", oldRel, vfs.ErrPermission, nil)
	}
	if vfs.IsUnder(newRel, oldRel) {
		return vfs.Errorf("rename", oldRel, vfs.ErrInvalidPath, "不能把目录移动到它自己里面")
	}
	uo, un := c.unified(oldRel), c.unified(newRel)
	if storageKey(uo) != storageKey(un) || storageKey(uo) == "" {
		return ErrCrossDevice
	}
	src, err := c.Stat(ctx, oldRel)
	if err != nil {
		return err
	}
	if err := c.checkParent(ctx, newRel); err != nil {
		return err
	}
	dst, derr := c.Stat(ctx, newRel)
	dstExists := derr == nil
	if derr != nil && !errors.Is(derr, vfs.ErrNotExist) {
		return derr
	}
	if dstExists {
		switch {
		case dst.IsDir && !src.IsDir:
			return vfs.Wrap("rename", newRel, vfs.ErrIsDir, nil)
		case !dst.IsDir && src.IsDir:
			return vfs.Wrap("rename", newRel, vfs.ErrNotDir, nil)
		case dst.IsDir:
			// POSIX：目标是空目录时被替换。
			if err := c.Rmdir(ctx, newRel); err != nil {
				return err
			}
			dstExists = false
		}
	}

	srcItems := c.itemsUnder(oldRel)
	dstItems := c.itemsUnder(newRel)
	holdAll(srcItems)
	holdAll(dstItems)
	defer releaseAll(srcItems)
	defer releaseAll(dstItems)

	localOnly := false
	if !src.IsDir && len(srcItems) == 1 {
		srcItems[0].mu.Lock()
		localOnly = !srcItems[0].m.RemoteExists
		srcItems[0].mu.Unlock()
	}
	if localOnly {
		// 远端还没有源文件：只在本地改名；目标已有的远端文件先删掉（进回收站），上传时写到新位置。
		if dstExists {
			if dstRemote, err := c.remoteStat(ctx, newRel); err == nil && !dstRemote.IsDir {
				if err := c.fs.Delete(ctx, c.p, un, false); err != nil && !errors.Is(err, vfs.ErrNotExist) {
					return err
				}
			}
		}
	} else {
		if _, _, err := c.fs.Move(ctx, c.p, uo, un, engine.ConflictOverwrite); err != nil {
			return err
		}
	}

	c.forget(dstItems)
	c.mu.Lock()
	for _, it := range srcItems {
		it.mu.Lock()
		if c.items[it.m.Path] == it {
			delete(c.items, it.m.Path)
			np := newRel + strings.TrimPrefix(it.m.Path, oldRel)
			it.m.Path = np
			c.items[np] = it
			if it.persisted || it.m.Dirty {
				if err := it.persistLocked(); err != nil {
					c.log.Warn("保存缓存元数据失败", "err", err)
				}
			}
		}
		it.mu.Unlock()
	}
	changed := false
	for i, p := range c.pins {
		if vfs.IsUnder(p, oldRel) {
			c.pins[i] = newRel + strings.TrimPrefix(p, oldRel)
			changed = true
		}
	}
	if changed {
		sort.Strings(c.pins)
		_ = c.savePinsLocked()
	}
	c.mu.Unlock()
	c.meta.invalidateTree(oldRel)
	c.meta.invalidateTree(newRel)
	c.meta.invalidatePath(oldRel)
	c.meta.invalidatePath(newRel)
	return nil
}

// Truncate 按路径改变文件大小。
func (c *Cache) Truncate(ctx context.Context, rel string, size int64) error {
	h, err := c.Open(ctx, rel, os.O_WRONLY)
	if err != nil {
		return err
	}
	if c.opt.Mode == ModeOff {
		h.Close()
		if size != 0 {
			return vfs.Errorf("truncate", rel, vfs.ErrNotSupported, "缓存模式为 off 时不支持改变大小")
		}
		h2, err := c.Open(ctx, rel, os.O_WRONLY|os.O_TRUNC)
		if err != nil {
			return err
		}
		return h2.Close()
	}
	if err := h.Truncate(size); err != nil {
		h.Close()
		return err
	}
	return h.Close()
}

// SetModTime 设置修改时间。只对还没上传的本地修改生效（上传时带上）；其余情况忽略并返回成功，
// 因为多数后端不支持单独修改时间，而 touch、cp -p 等工具会因为报错而失败。
func (c *Cache) SetModTime(rel string, t time.Time) error {
	rel, err := clean(rel)
	if err != nil {
		return err
	}
	c.mu.Lock()
	it := c.items[rel]
	c.mu.Unlock()
	if it == nil {
		return nil
	}
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.m.Dirty && !it.removed {
		it.m.ModTime = t
		it.markMetaDirtyLocked()
	}
	return nil
}

// FreeResult 是释放缓存的结果。
type FreeResult struct {
	Freed   int64 `json:"freed"`   // 释放的字节数
	Items   int   `json:"items"`   // 释放的文件数
	Skipped int   `json:"skipped"` // 因待上传、正在使用而跳过的文件数
}

// Free 释放 rel（含其下）的本地缓存，并取消固定。待上传与正在打开的文件跳过。
func (c *Cache) Free(rel string) (FreeResult, error) {
	rel, err := clean(rel)
	if err != nil {
		return FreeResult{}, err
	}
	if c.opt.Mode != ModeOff {
		if err := c.SetPinned(rel, false); err != nil {
			return FreeResult{}, err
		}
	}
	var res FreeResult
	c.mu.Lock()
	defer c.mu.Unlock()
	for p, it := range c.items {
		if !vfs.IsUnder(p, rel) {
			continue
		}
		it.mu.Lock()
		if evictableLocked(it) {
			res.Freed += it.used
			if it.used > 0 {
				res.Items++
			}
			delete(c.items, p)
			it.deleteFilesLocked()
		} else if it.used > 0 || it.m.Dirty {
			res.Skipped++
		}
		it.mu.Unlock()
	}
	return res, nil
}

// Prefetch 把 rel（文件或目录，递归）完整下载到缓存。通常在固定之后调用。
func (c *Cache) Prefetch(ctx context.Context, rel string) error {
	rel, err := clean(rel)
	if err != nil {
		return err
	}
	if c.opt.Mode == ModeOff {
		return vfs.Errorf("prefetch", rel, vfs.ErrNotSupported, "缓存模式为 off 时不能预取")
	}
	a, err := c.Stat(ctx, rel)
	if err != nil {
		return err
	}
	if !a.IsDir {
		return c.prefetchFile(ctx, rel)
	}
	list, err := c.List(ctx, rel)
	if err != nil {
		return err
	}
	for _, e := range list {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.Prefetch(ctx, e.Path); err != nil {
			if errors.Is(err, context.Canceled) {
				return err
			}
			c.log.Warn("预取失败", "path", c.unified(e.Path), "err", err)
		}
	}
	return nil
}

func (c *Cache) prefetchFile(ctx context.Context, rel string) error {
	c.mu.Lock()
	it := c.items[rel]
	c.mu.Unlock()
	if it == nil || !it.localAuthoritative() {
		ra, err := c.remoteStat(ctx, rel)
		if err != nil {
			return err
		}
		if ra.IsDir || ra.Size < 0 {
			return nil
		}
		it = c.getItem(rel, ra)
	} else if !c.acquire(rel, it) {
		return c.prefetchFile(ctx, rel)
	}
	it.mu.Lock()
	size := it.m.Size
	it.mu.Unlock()
	err := it.ensureRange(ctx, 0, size)
	it.mu.Lock()
	it.opens--
	it.closeFileLocked(false)
	it.mu.Unlock()
	return err
}
