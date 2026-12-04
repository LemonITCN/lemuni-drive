package aliyundrive

import (
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// cacheTTL 是「路径 → file_id」缓存的有效期。过期后重新从列表确认，
// 防止别的客户端改名后仍按旧 ID 操作到错误的文件。
const cacheTTL = 5 * time.Minute

type cacheEnt struct {
	f  afile
	at time.Time
}

// pathCache 是路径到文件信息的缓存（内存，按存储实例独立）。
type pathCache struct {
	mu   sync.Mutex
	byP  map[string]cacheEnt
	byID map[string]string // file_id → 路径
}

func newPathCache() *pathCache {
	return &pathCache{byP: map[string]cacheEnt{}, byID: map[string]string{}}
}

func (c *pathCache) get(p string) (afile, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.byP[p]
	if !ok || time.Since(e.at) > cacheTTL {
		return afile{}, false
	}
	return e.f, true
}

func (c *pathCache) put(p string, f afile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.byP[p]; ok && old.f.FileID != f.FileID {
		delete(c.byID, old.f.FileID)
	}
	c.byP[p] = cacheEnt{f: f, at: time.Now()}
	c.byID[f.FileID] = p
}

func (c *pathCache) pathOf(id string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.byID[id]
	return p, ok
}

// invalidate 清除 p 及其下全部条目。
func (c *pathCache) invalidate(p string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.byP {
		if vfs.IsUnder(k, p) {
			delete(c.byP, k)
			delete(c.byID, e.f.FileID)
		}
	}
}

// invalidateChildrenOf 清除目录 dir 的直接子项（重新列表前用）。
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
			delete(c.byID, e.f.FileID)
		}
	}
}
