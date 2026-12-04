package vfscache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
)

// scheduleLocked 在 d 之后尝试上传（重置已有的计时器）。
func (it *item) scheduleLocked(d time.Duration) {
	if it.removed || it.holds > 0 || !it.m.Dirty || it.c.ctx.Err() != nil {
		return
	}
	if it.timer != nil {
		it.timer.Stop()
	}
	it.timer = time.AfterFunc(d, func() { it.c.startUpload(it, false) })
}

// hold 暂停条目的上传：停掉计时器，取消并等待进行中的上传。与 release 成对使用。
func (it *item) hold() {
	it.mu.Lock()
	it.holds++
	if it.timer != nil {
		it.timer.Stop()
		it.timer = nil
	}
	up, cancel, done := it.uploading, it.upCancel, it.upDone
	it.mu.Unlock()
	if up {
		cancel()
		<-done
	}
}

// release 恢复上传；有待上传的修改时重新排队。
func (it *item) release() {
	it.mu.Lock()
	it.holds--
	if it.holds == 0 && it.m.Dirty && !it.removed {
		it.scheduleLocked(it.c.opt.WriteBackDelay)
	}
	it.mu.Unlock()
}

// startUpload 开始上传（在计时器或 Flush 里调用）。force 时不等「2 秒无新写入」。
func (c *Cache) startUpload(it *item, force bool) <-chan struct{} {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.wg.Add(1)
	c.mu.Unlock()

	it.mu.Lock()
	if it.uploading {
		done := it.upDone
		it.mu.Unlock()
		c.wg.Done()
		return done
	}
	if it.removed || !it.m.Dirty || it.holds > 0 || it.writers > 0 || c.ctx.Err() != nil {
		// 有可写句柄时等最后一个句柄关闭再上传。
		it.mu.Unlock()
		c.wg.Done()
		return nil
	}
	if !force {
		if since := time.Since(it.lastWrite); since < c.opt.WriteBackDelay {
			it.scheduleLocked(c.opt.WriteBackDelay - since)
			it.mu.Unlock()
			c.wg.Done()
			return nil
		}
	}
	if it.timer != nil {
		it.timer.Stop()
		it.timer = nil
	}
	ctx, cancel := context.WithCancel(c.ctx)
	done := make(chan struct{})
	it.uploading = true
	it.upCancel = cancel
	it.upDone = done
	gen0 := it.gen
	rel := it.m.Path
	it.mu.Unlock()

	c.emit(Event{Type: "upload.start", Path: rel})
	go func() {
		defer c.wg.Done()
		e, err := c.doUpload(ctx, it, rel)
		c.finishUpload(ctx, it, gen0, rel, e, err)
		cancel()
		close(done)
	}()
	return done
}

func (c *Cache) doUpload(ctx context.Context, it *item, rel string) (engine.Entry, error) {
	it.mu.Lock()
	size := it.m.Size
	it.mu.Unlock()
	// 先把远端底版里还没下载的块补齐，才能上传完整文件。
	if err := it.ensureRange(ctx, 0, size); err != nil {
		return engine.Entry{}, err
	}
	it.mu.Lock()
	if it.f != nil {
		_ = it.f.Sync()
	}
	size = it.m.Size
	mod := it.m.ModTime
	id := it.m.ID
	it.mu.Unlock()
	f, err := os.Open(c.dataPath(id))
	if err != nil {
		return engine.Entry{}, fmt.Errorf("读取缓存文件失败: %w", err)
	}
	defer f.Close()
	return c.fs.Write(ctx, c.p, c.unified(rel), io.NewSectionReader(f, 0, size), engine.WriteOptions{
		Size:     size,
		Conflict: engine.ConflictOverwrite,
		ModTime:  mod,
	})
}

func (c *Cache) finishUpload(ctx context.Context, it *item, gen0 uint64, rel string, e engine.Entry, err error) {
	it.mu.Lock()
	it.uploading = false
	it.upCancel = nil
	canceled := err != nil && (ctx.Err() != nil || errors.Is(err, context.Canceled))
	var ev Event
	switch {
	case canceled:
		// 被改名 / 删除 / 关闭打断：不算失败，由打断方决定是否重新排队。
	case err != nil:
		it.m.Retries++
		it.m.UploadErr = err.Error()
		backoff := c.opt.RetryMin
		for i := 1; i < it.m.Retries && backoff < c.opt.RetryMax; i++ {
			backoff *= 2
		}
		if backoff > c.opt.RetryMax {
			backoff = c.opt.RetryMax
		}
		it.nextRetry = time.Now().Add(backoff)
		if perr := it.persistLocked(); perr != nil {
			c.log.Warn("保存缓存元数据失败", "err", perr)
		}
		it.scheduleLocked(backoff)
		c.log.Warn("上传失败，稍后重试", "path", c.unified(rel), "retries", it.m.Retries, "err", err)
		ev = Event{Type: "upload.failed", Path: rel, Error: it.m.UploadErr}
	default:
		it.m.RemoteExists = true
		it.m.RemoteSize = e.Size
		it.m.RemoteMod = e.ModTime
		it.m.UploadErr = ""
		it.m.Retries = 0
		it.nextRetry = time.Time{}
		if it.gen == gen0 {
			it.m.Dirty = false
			it.m.Base = it.m.Size
			for b := int64(0); b < it.nblocks(); b++ {
				it.setBit(b)
			}
			it.recomputeUsedLocked()
		} else {
			it.scheduleLocked(c.opt.WriteBackDelay)
		}
		if perr := it.persistLocked(); perr != nil {
			c.log.Warn("保存缓存元数据失败", "err", perr)
		}
		ev = Event{Type: "upload.done", Path: rel}
	}
	it.closeFileLocked(false)
	it.mu.Unlock()
	c.meta.invalidatePath(rel)
	if ev.Type != "" {
		c.emit(ev)
	}
	c.budget.Kick()
}

// Flush 立即上传全部待上传的文件并等待完成（卸载前调用）。仍有可写句柄打开的文件跳过。
// 返回仍未上传成功的文件数与第一个错误。
func (c *Cache) Flush(ctx context.Context) (int, error) {
	for {
		c.mu.Lock()
		var list []*item
		for _, it := range c.items {
			list = append(list, it)
		}
		c.mu.Unlock()
		var waits []<-chan struct{}
		pending := 0
		for _, it := range list {
			it.mu.Lock()
			dirty, writers := it.m.Dirty && !it.removed, it.writers
			it.mu.Unlock()
			if !dirty || writers > 0 {
				continue
			}
			pending++
			if ch := c.startUpload(it, true); ch != nil {
				waits = append(waits, ch)
			}
		}
		if pending == 0 {
			return 0, nil
		}
		for _, ch := range waits {
			select {
			case <-ch:
			case <-ctx.Done():
				return pending, ctx.Err()
			}
		}
		// 再数一遍：失败的（有错误）直接返回，不在这里死循环重试。
		remain := 0
		var firstErr error
		for _, it := range list {
			it.mu.Lock()
			if it.m.Dirty && !it.removed && it.writers == 0 {
				remain++
				if it.m.UploadErr != "" && firstErr == nil {
					firstErr = fmt.Errorf("%s: %s", it.m.Path, it.m.UploadErr)
				}
			}
			it.mu.Unlock()
		}
		if remain == 0 {
			return 0, nil
		}
		if firstErr != nil || len(waits) == 0 {
			if firstErr == nil {
				firstErr = errors.New("仍有文件等待上传")
			}
			return remain, firstErr
		}
		if err := ctx.Err(); err != nil {
			return remain, err
		}
	}
}
