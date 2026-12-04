package vfscache

import (
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// remoteAttr 是远端条目的属性（相对挂载根）。
type remoteAttr struct {
	Path    string
	Name    string
	IsDir   bool
	Size    int64
	ModTime time.Time
}

type dirListing struct {
	entries []remoteAttr
	byName  map[string]int
	expires time.Time
}

type statEntry struct {
	attr    remoteAttr
	expires time.Time
}

// metaCache 是目录列表与单条属性缓存（spec §9.3：默认 30 秒）。ttl < 0 表示不缓存。
type metaCache struct {
	ttl   time.Duration
	mu    sync.Mutex
	dirs  map[string]*dirListing
	stats map[string]statEntry
}

func newMetaCache(ttl time.Duration) *metaCache {
	return &metaCache{ttl: ttl, dirs: map[string]*dirListing{}, stats: map[string]statEntry{}}
}

func (m *metaCache) getDir(dir string) (*dirListing, bool) {
	if m.ttl < 0 {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.dirs[dir]
	if !ok || time.Now().After(d.expires) {
		return nil, false
	}
	return d, true
}

func (m *metaCache) putDir(dir string, entries []remoteAttr) {
	if m.ttl < 0 {
		return
	}
	d := &dirListing{entries: entries, byName: make(map[string]int, len(entries)), expires: time.Now().Add(m.ttl)}
	for i, e := range entries {
		d.byName[e.Name] = i
	}
	m.mu.Lock()
	m.dirs[dir] = d
	// 防止长时间运行后无限增长：超过上限时清掉已过期的。
	if len(m.dirs) > 4096 {
		now := time.Now()
		for k, v := range m.dirs {
			if now.After(v.expires) {
				delete(m.dirs, k)
			}
		}
	}
	m.mu.Unlock()
}

func (m *metaCache) getStat(p string) (remoteAttr, bool) {
	if m.ttl < 0 {
		return remoteAttr{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.stats[p]
	if ok && time.Now().Before(s.expires) {
		return s.attr, true
	}
	// 父目录列表里有也算。
	if p != "/" {
		if d, ok := m.dirs[vfs.Dir(p)]; ok && time.Now().Before(d.expires) {
			if i, ok := d.byName[vfs.Base(p)]; ok {
				return d.entries[i], true
			}
		}
	}
	return remoteAttr{}, false
}

// negative 判断父目录列表仍有效且其中没有 p（可以直接判定不存在）。
func (m *metaCache) negative(p string) bool {
	if m.ttl < 0 || p == "/" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.dirs[vfs.Dir(p)]
	if !ok || time.Now().After(d.expires) {
		return false
	}
	_, found := d.byName[vfs.Base(p)]
	return !found
}

func (m *metaCache) putStat(a remoteAttr) {
	if m.ttl < 0 {
		return
	}
	m.mu.Lock()
	m.stats[a.Path] = statEntry{attr: a, expires: time.Now().Add(m.ttl)}
	if len(m.stats) > 65536 {
		now := time.Now()
		for k, v := range m.stats {
			if now.After(v.expires) {
				delete(m.stats, k)
			}
		}
	}
	m.mu.Unlock()
}

// invalidatePath 让 p 的属性与其父目录列表失效。
func (m *metaCache) invalidatePath(p string) {
	m.mu.Lock()
	delete(m.stats, p)
	if p != "/" {
		delete(m.dirs, vfs.Dir(p))
	}
	m.mu.Unlock()
}

func (m *metaCache) invalidateDir(dir string) {
	m.mu.Lock()
	delete(m.dirs, dir)
	m.mu.Unlock()
}

// invalidateTree 让 p 及其下全部缓存失效。
func (m *metaCache) invalidateTree(p string) {
	m.mu.Lock()
	for k := range m.dirs {
		if vfs.IsUnder(k, p) {
			delete(m.dirs, k)
		}
	}
	for k := range m.stats {
		if vfs.IsUnder(k, p) {
			delete(m.stats, k)
		}
	}
	m.mu.Unlock()
}
