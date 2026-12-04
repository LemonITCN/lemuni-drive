package vfscache

// crash 模拟进程被杀：停止后台任务、关闭文件，但不保存任何元数据、不等待也不完成上传。
func (c *Cache) crash() {
	c.mu.Lock()
	c.closed = true
	items := make([]*item, 0, len(c.items))
	for _, it := range c.items {
		items = append(items, it)
	}
	c.mu.Unlock()
	c.flushMu.Lock()
	c.metaDirty = map[*item]struct{}{}
	c.flushMu.Unlock()
	for _, it := range items {
		it.mu.Lock()
		if it.timer != nil {
			it.timer.Stop()
		}
		it.removed = true // 阻止之后的任何持久化
		if it.f != nil {
			_ = it.f.Close()
			it.f = nil
		}
		it.mu.Unlock()
	}
	c.cancel()
	c.wg.Wait()
	c.budget.unregister(c)
	if c.ownBud {
		c.budget.Close()
	}
}
