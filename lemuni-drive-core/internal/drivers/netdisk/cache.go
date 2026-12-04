package netdisk

import (
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

type cacheEnt struct {
	it Item
	at time.Time
}

// pathCache 是「路径 → 条目」缓存（内存，按存储实例独立）。过期后重新从列表确认，
// 防止别的客户端改名后仍按旧 ID 操作到错误的条目。
type pathCache struct {
	mu   sync.Mutex
	ttl  time.Duration
	byP  map[string]cacheEnt
	byID map[string]string
}

func newPathCache(ttl time.Duration) *pathCache {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &pathCache{ttl: ttl, byP: map[string]cacheEnt{}, byID: map[string]string{}}
}

func (c *pathCache) get(p string) (Item, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.byP[p]
	if !ok || time.Since(e.at) > c.ttl {
		return Item{}, false
	}
	return e.it, true
}

func (c *pathCache) put(p string, it Item) {
	if it.ID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.byP[p]; ok && old.it.ID != it.ID {
		delete(c.byID, old.it.ID)
	}
	if oldP, ok := c.byID[it.ID]; ok && oldP != p {
		delete(c.byP, oldP)
	}
	c.byP[p] = cacheEnt{it: it, at: time.Now()}
	c.byID[it.ID] = p
}

func (c *pathCache) pathOf(id string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.byID[id]
	if !ok {
		return "", false
	}
	if e, ok := c.byP[p]; !ok || time.Since(e.at) > c.ttl {
		return "", false
	}
	return p, true
}

// invalidate 清除 p 及其下全部条目。
func (c *pathCache) invalidate(p string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.byP {
		if vfs.IsUnder(k, p) {
			delete(c.byP, k)
			delete(c.byID, e.it.ID)
		}
	}
}

// invalidateChildrenOf 清除目录 dir 的直接子项。
func (c *pathCache) invalidateChildrenOf(dir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefix := dir + "/"
	if dir == "/" {
		prefix = "/"
	}
	for k, e := range c.byP {
		if k != dir && strings.HasPrefix(k, prefix) && !strings.Contains(k[len(prefix):], "/") {
			delete(c.byP, k)
			delete(c.byID, e.it.ID)
		}
	}
}

// keyedMutex 按键串行（同一路径上的建目录 / 上传不并发，避免网盘里出现同名的两份）。
type keyedMutex struct {
	mu sync.Mutex
	m  map[string]*keyedEnt
}

type keyedEnt struct {
	mu   sync.Mutex
	refs int
}

func (k *keyedMutex) lock(key string) func() {
	k.mu.Lock()
	if k.m == nil {
		k.m = map[string]*keyedEnt{}
	}
	e := k.m[key]
	if e == nil {
		e = &keyedEnt{}
		k.m[key] = e
	}
	e.refs++
	k.mu.Unlock()
	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		k.mu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
}
