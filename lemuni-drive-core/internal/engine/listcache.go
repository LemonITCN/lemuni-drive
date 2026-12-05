package engine

import (
	"container/list"
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 目录列表缓存（docs/spec.md §15.4「先显缓存后刷新」）。
//
// 网盘列目录常常要几秒，界面切回已经打开过的目录时应立即显示上次的内容，再在后台刷新。
// 守护进程常驻，所以缓存放在这里，七个端共用：每个存储实例各自保存最近成功列出的若干目录的第一页
// （驱动原始结果，按目录与每页条数区分），读取时与 List 走同样的权限过滤与内部目录过滤。
// 存储配置变化时实例重建，缓存随之丢弃；经引擎的写操作（publishChanged）会丢弃受影响目录的缓存。
const (
	dirCacheMax = 256            // 每个存储实例最多缓存的目录数
	dirCacheTTL = 24 * time.Hour // 超过这个时间的缓存不再返回
)

type dirCache struct {
	mu  sync.Mutex
	m   map[string]*list.Element
	lru *list.List // 前面是最近用过的
}

type dirCacheEntry struct {
	key  string
	dir  string
	page vfs.ListPage
	at   time.Time
}

func dirCacheKey(dir string, limit int) string { return dir + "\x00" + strconv.Itoa(limit) }

func (c *dirCache) put(dir string, limit int, page vfs.ListPage, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m, c.lru = map[string]*list.Element{}, list.New()
	}
	key := dirCacheKey(dir, limit)
	ent := &dirCacheEntry{key: key, dir: dir, page: vfs.ListPage{Entries: append([]vfs.Entry(nil), page.Entries...), Next: page.Next}, at: at}
	if el, ok := c.m[key]; ok {
		el.Value = ent
		c.lru.MoveToFront(el)
		return
	}
	c.m[key] = c.lru.PushFront(ent)
	for c.lru.Len() > dirCacheMax {
		old := c.lru.Back()
		c.lru.Remove(old)
		delete(c.m, old.Value.(*dirCacheEntry).key)
	}
}

func (c *dirCache) get(dir string, limit int, now time.Time) (vfs.ListPage, time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.m[dirCacheKey(dir, limit)]
	if !ok {
		return vfs.ListPage{}, time.Time{}, false
	}
	ent := el.Value.(*dirCacheEntry)
	if now.Sub(ent.at) > dirCacheTTL {
		c.lru.Remove(el)
		delete(c.m, ent.key)
		return vfs.ListPage{}, time.Time{}, false
	}
	c.lru.MoveToFront(el)
	return ent.page, ent.at, true
}

// drop 丢弃目录 dir 以及 tree 本身与其下全部目录的缓存（tree 为空时只丢 dir）。
func (c *dirCache) drop(dir, tree string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, el := range c.m {
		d := el.Value.(*dirCacheEntry).dir
		if d == dir || (tree != "" && vfs.IsUnder(d, tree)) {
			c.lru.Remove(el)
			delete(c.m, key)
		}
	}
}

// ListCached 返回目录上次成功列出的第一页（只读守护进程内存里的缓存，不访问存储），供界面先显示、再调 List 刷新。
// ok=false 表示没有可用的缓存（从没列过、超过 24 小时、存储配置变了、或目录刚被修改）。
// 权限与内部目录过滤与 List 完全相同；根目录（存储列表）不需要缓存，直接返回实时结果。
func (e *Engine) ListCached(ctx context.Context, p *Principal, path string, limit int) (ListResult, bool, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return ListResult{}, false, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	r, err := e.resolve(ctx, path)
	if err != nil {
		return ListResult{}, false, err
	}
	if r.root {
		res, err := e.list(ctx, a, path, vfs.ListOptions{Limit: limit})
		return res, err == nil, err
	}
	if r.remote != nil {
		return ListResult{}, false, nil
	}
	l := r.loc
	if vfs.IsInternal(l.inner) {
		return ListResult{}, false, vfs.Errorf("list", r.path, vfs.ErrNotExist, "路径不存在")
	}
	full := a.perm(l.inst, r.path) >= PermRead
	if !full && !a.traverse(l.inst, r.path) {
		return ListResult{}, false, vfs.Errorf("list", r.path, vfs.ErrNotExist, "路径不存在")
	}
	page, at, ok := l.inst.dirs.get(l.inner, limit, time.Now())
	if !ok {
		return ListResult{}, false, nil
	}
	out := filterPage(a, l, page, full)
	out.ListedAt = at
	return out, true, nil
}

// filterPage 把驱动返回的一页转成对外条目：去掉内部目录，没有读权限时只留下能穿过的目录。
func filterPage(a *access, l *loc, page vfs.ListPage, full bool) ListResult {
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
	return out
}
