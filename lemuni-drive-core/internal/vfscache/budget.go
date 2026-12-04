package vfscache

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Budget 是缓存总容量上限，可以被多个 Cache（多个挂载）共享（spec §9.3：默认 20 GiB）。
// 超出上限时按最近访问时间淘汰；固定的、还没上传完的、正在打开或下载中的条目不淘汰。
// 淘汰到上限的 95% 为止，避免每次只差一点就反复淘汰。实在淘汰不动时允许暂时超出（读写不会因此失败）。
type Budget struct {
	max   atomic.Int64
	total atomic.Int64

	mu     sync.Mutex
	caches map[*Cache]struct{}

	kick chan struct{}
	stop chan struct{}
	done chan struct{}
	once sync.Once
}

// NewBudget 创建容量上限并启动后台淘汰。
func NewBudget(max int64) *Budget {
	b := &Budget{caches: map[*Cache]struct{}{}, kick: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	b.max.Store(max)
	go b.loop()
	return b
}

// Max 返回上限。
func (b *Budget) Max() int64 { return b.max.Load() }

// Used 返回已占用字节数。
func (b *Budget) Used() int64 { return b.total.Load() }

// SetMax 修改上限（立即触发一次淘汰）。
func (b *Budget) SetMax(n int64) {
	b.max.Store(n)
	b.Kick()
}

// Kick 请求后台淘汰（不阻塞）。
func (b *Budget) Kick() {
	select {
	case b.kick <- struct{}{}:
	default:
	}
}

// Close 停止后台淘汰。
func (b *Budget) Close() {
	b.once.Do(func() { close(b.stop) })
	<-b.done
}

func (b *Budget) loop() {
	defer close(b.done)
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-b.stop:
			return
		case <-b.kick:
		case <-t.C:
		}
		b.Evict()
	}
}

func (b *Budget) add(d int64) {
	if b.total.Add(d) > b.max.Load() && d > 0 {
		b.Kick()
	}
}

func (b *Budget) register(c *Cache) {
	b.mu.Lock()
	b.caches[c] = struct{}{}
	b.mu.Unlock()
}

func (b *Budget) unregister(c *Cache) {
	b.mu.Lock()
	if _, ok := b.caches[c]; ok {
		delete(b.caches, c)
		b.total.Add(-c.used.Load())
	}
	b.mu.Unlock()
}

type evictCand struct {
	c     *Cache
	it    *item
	atime time.Time
}

// Evict 同步执行一次淘汰，返回释放的字节数。
func (b *Budget) Evict() int64 {
	b.mu.Lock()
	caches := make([]*Cache, 0, len(b.caches))
	for c := range b.caches {
		caches = append(caches, c)
	}
	b.mu.Unlock()
	for _, c := range caches {
		c.pruneEmpty()
	}
	max := b.max.Load()
	if b.total.Load() <= max {
		return 0
	}
	target := max - max/20
	var cands []evictCand
	for _, c := range caches {
		cands = append(cands, c.evictCandidates()...)
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].atime.Before(cands[j].atime) })
	var freed int64
	for _, cd := range cands {
		if b.total.Load() <= target {
			break
		}
		freed += cd.c.evictItem(cd.it)
	}
	return freed
}

func evictableLocked(it *item) bool {
	return !it.m.Dirty && !it.uploading && it.opens == 0 && len(it.fetches) == 0 && it.holds == 0 && !it.removed
}

func (c *Cache) evictCandidates() []evictCand {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []evictCand
	for rel, it := range c.items {
		if c.isPinnedLocked(rel) {
			continue
		}
		it.mu.Lock()
		if evictableLocked(it) && it.used > 0 {
			out = append(out, evictCand{c: c, it: it, atime: it.m.Atime})
		}
		it.mu.Unlock()
	}
	return out
}

// evictItem 删除一个可淘汰的条目，返回释放的字节数。
func (c *Cache) evictItem(it *item) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	it.mu.Lock()
	defer it.mu.Unlock()
	if c.items[it.m.Path] != it || c.isPinnedLocked(it.m.Path) || !evictableLocked(it) {
		return 0
	}
	delete(c.items, it.m.Path)
	freed := it.used
	it.deleteFilesLocked()
	return freed
}

// pruneEmpty 丢掉没有任何本地数据、也不在使用中的条目（只占内存）。
func (c *Cache) pruneEmpty() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for rel, it := range c.items {
		it.mu.Lock()
		if evictableLocked(it) && it.used == 0 {
			delete(c.items, rel)
			it.deleteFilesLocked()
		}
		it.mu.Unlock()
	}
}
