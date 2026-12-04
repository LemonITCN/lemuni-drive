package auth

import (
	"net/netip"
	"sync"
	"time"
)

// RateLimiter 是按键的固定窗口计数限速器（进程内）。用于登录的 IP 限速（每分钟 10 次），
// 也给 MCP 令牌限速（每分钟 300 次）复用。
type RateLimiter struct {
	limit  int
	window time.Duration
	max    int // 最多记录的键数，防止伪造大量来源撑爆内存
	now    func() time.Time

	mu   sync.Mutex
	keys map[string]*bucket
}

type bucket struct {
	start time.Time
	n     int
}

// NewRateLimiter 创建限速器：每个键在 window 内最多 limit 次。
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{limit: limit, window: window, max: 100_000, now: time.Now, keys: map[string]*bucket{}}
}

// SetClock 替换时钟（测试用）。
func (l *RateLimiter) SetClock(now func() time.Time) {
	l.mu.Lock()
	l.now = now
	l.mu.Unlock()
}

// Allow 记一次尝试；超过限额时返回 false 与需要等待的时间。
func (l *RateLimiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b := l.keys[key]
	if b == nil || now.Sub(b.start) >= l.window {
		if b == nil && len(l.keys) >= l.max {
			l.gc(now)
		}
		b = &bucket{start: now}
		l.keys[key] = b
	}
	if b.n >= l.limit {
		return false, b.start.Add(l.window).Sub(now)
	}
	b.n++
	return true, 0
}

// Peek 只检查不计数。
func (l *RateLimiter) Peek(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b := l.keys[key]
	if b == nil || now.Sub(b.start) >= l.window || b.n < l.limit {
		return true, 0
	}
	return false, b.start.Add(l.window).Sub(now)
}

// Reset 清除某个键的计数。
func (l *RateLimiter) Reset(key string) {
	l.mu.Lock()
	delete(l.keys, key)
	l.mu.Unlock()
}

// gc 删除已过窗口的键；调用方持有锁。
func (l *RateLimiter) gc(now time.Time) {
	for k, b := range l.keys {
		if now.Sub(b.start) >= l.window {
			delete(l.keys, k)
		}
	}
	// 窗口内的键仍然太多（大规模分布式来源）：整体清空，宁可放过也不能让内存无限增长；
	// 账号级锁定（存数据库）仍然有效。
	if len(l.keys) >= l.max {
		l.keys = map[string]*bucket{}
	}
}

// IPKey 把来源地址规范成限速键：IPv4 按单个地址，IPv6 按 /64（同一用户通常拿到整个 /64）。
func IPKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return "ip:" + ip
	}
	a = a.Unmap()
	if a.Is6() {
		p, _ := a.Prefix(64)
		return "ip6:" + p.String()
	}
	return "ip:" + a.String()
}
