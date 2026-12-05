package sharelink

import (
	"strconv"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 会话缓存（spec §8.4「打开（会话）」）：只在守护进程内存里，键含调用者账号（与令牌），
// 不同账号之间不共享；提取码只作为键的一部分留在内存里，不落盘、不进日志。

// sessKey 是缓存键。
type sessKey struct {
	acct     string // 账号（u<ID>）
	caller   string // 账号 + 令牌（同账号不同令牌也不共享：令牌的授权范围可能不同）
	provider string
	id       string
	subPath  string
	password string
	via      string // 打开所用存储名；匿名为 anonymous
}

type cached struct {
	key  sessKey
	sess vfs.ShareSession
	last time.Time
}

type sessionCache struct {
	mu   sync.Mutex
	ttl  time.Duration
	max  int
	now  func() time.Time
	m    map[sessKey]*cached
	hits int // 测试观察用
}

func newSessionCache(ttl time.Duration, max int, now func() time.Time) *sessionCache {
	return &sessionCache{ttl: ttl, max: max, now: now, m: map[sessKey]*cached{}}
}

// acctKey 是账号标识（本机所有者为 u0）。
func acctKey(p *engine.Principal) string { return "u" + strconv.FormatInt(p.UserID, 10) }

// callerKey 是账号 + 令牌标识。
func callerKey(p *engine.Principal) string {
	k := acctKey(p)
	if p.Token != nil {
		k += "/t" + strconv.FormatInt(p.TokenID, 10)
	}
	if p.IsAI() {
		k += "/ai"
	}
	return k
}

func (c *sessionCache) get(k sessKey) vfs.ShareSession {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.m[k]
	if e == nil {
		return nil
	}
	now := c.now()
	if now.Sub(e.last) > c.ttl {
		delete(c.m, k)
		return nil
	}
	e.last = now
	c.hits++
	return e.sess
}

func (c *sessionCache) put(k sessKey, s vfs.ShareSession) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	n := 0
	var oldest *cached
	for kk, e := range c.m {
		if now.Sub(e.last) > c.ttl {
			delete(c.m, kk)
			continue
		}
		if kk.acct == k.acct && kk != k {
			n++
			if oldest == nil || e.last.Before(oldest.last) {
				oldest = e
			}
		}
	}
	if n >= c.max && oldest != nil {
		delete(c.m, oldest.key)
	}
	c.m[k] = &cached{key: k, sess: s, last: now}
}

// drop 删除一个缓存项（会话在使用中报告分享失效或需要重新校验时）。
func (c *sessionCache) drop(k sessKey) {
	c.mu.Lock()
	delete(c.m, k)
	c.mu.Unlock()
}

// count 返回某账号的缓存数（测试用）。
func (c *sessionCache) count(acct string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for k := range c.m {
		if k.acct == acct {
			n++
		}
	}
	return n
}
