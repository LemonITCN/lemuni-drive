package vfscache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const metaVersion = 1

// itemMeta 是持久化的条目元数据。
//
// 数据模型：本地数据文件的逻辑大小为 Size；[0, Base) 这一段的「底版」在远端，按块下载，Blocks 位图记录哪些块已在本地；
// [Base, Size) 这一段只存在于本地（截断后扩展、或写到原文件末尾之后），不需要也不能从远端下载。
// 纯本地新建的文件 Base 为 0。上传成功后 Base = Size，且全部块都在本地。
type itemMeta struct {
	V          int       `json:"v"`
	ID         string    `json:"id"`
	Path       string    `json:"path"` // 相对挂载根
	Size       int64     `json:"size"`
	Base       int64     `json:"base"`
	BlockSize  int64     `json:"block_size"`
	Blocks     []byte    `json:"blocks,omitempty"` // 位图，第 b 块在第 b/8 字节的第 b%8 位
	RemoteSize int64     `json:"remote_size"`
	RemoteMod  time.Time `json:"remote_mod"`
	ModTime    time.Time `json:"mod_time"` // 本地修改时间（上传时作为文件修改时间）
	Dirty      bool      `json:"dirty,omitempty"`
	// RemoteExists 远端有这个文件（从远端打开的，或至少上传成功过一次）。
	RemoteExists bool      `json:"remote_exists,omitempty"`
	Atime        time.Time `json:"atime"`
	UploadErr    string    `json:"upload_error,omitempty"`
	Retries      int       `json:"retries,omitempty"`
}

type fetchOp struct {
	done chan struct{}
	err  error
}

// item 是一个缓存文件。锁顺序：Cache.mu → item.mu；持有 item.mu 时不得再取 Cache.mu。
type item struct {
	c  *Cache
	mu sync.Mutex
	m  itemMeta

	opens     int // 打开的句柄数
	writers   int // 可写句柄数
	gen       uint64
	epoch     uint64 // 远端底版被重置的次数（让进行中的下载作废）
	lastWrite time.Time
	uploading bool
	upCancel  context.CancelFunc
	upDone    chan struct{}
	timer     *time.Timer
	nextRetry time.Time
	fetches   map[int64]*fetchOp
	f         *os.File
	used      int64
	removed   bool
	persisted bool
	holds     int // >0 时暂停上传（改名、删除进行中）
}

func (c *Cache) dataPath(id string) string { return filepath.Join(c.itemDir, id+".data") }
func (c *Cache) metaPath(id string) string { return filepath.Join(c.itemDir, id+".json") }

func (it *item) nblocks() int64 {
	if it.m.Base <= 0 {
		return 0
	}
	return (it.m.Base + it.m.BlockSize - 1) / it.m.BlockSize
}

func (it *item) bit(b int64) bool {
	i := b / 8
	if i >= int64(len(it.m.Blocks)) {
		return false
	}
	return it.m.Blocks[i]&(1<<(uint(b)%8)) != 0
}

// clearBitsFrom 清除第 first 块及之后的位。
func (it *item) clearBitsFrom(first int64) {
	for b := first; b < int64(len(it.m.Blocks))*8; b++ {
		i := b / 8
		it.m.Blocks[i] &^= 1 << (uint(b) % 8)
	}
	n := (first + 7) / 8
	if n < int64(len(it.m.Blocks)) {
		it.m.Blocks = it.m.Blocks[:n]
	}
}

func (it *item) setBit(b int64) {
	i := b / 8
	for int64(len(it.m.Blocks)) <= i {
		it.m.Blocks = append(it.m.Blocks, 0)
	}
	it.m.Blocks[i] |= 1 << (uint(b) % 8)
}

// present 判断第 b 块是否可以直接从本地读取。
func (it *item) present(b int64) bool {
	if b*it.m.BlockSize >= it.m.Base {
		return true
	}
	return it.bit(b)
}

// recomputeUsedLocked 重新计算本地占用并同步到 Cache.used。
func (it *item) recomputeUsedLocked() {
	var n int64
	bs := it.m.BlockSize
	for b := int64(0); b < it.nblocks(); b++ {
		if it.bit(b) {
			end := (b + 1) * bs
			if end > it.m.Base {
				end = it.m.Base
			}
			n += end - b*bs
		}
	}
	if it.m.Size > it.m.Base {
		n += it.m.Size - it.m.Base
	}
	if it.removed {
		n = 0
	}
	if d := n - it.used; d != 0 {
		it.used = n
		it.c.used.Add(d)
		it.c.budget.add(d)
	}
}

// fileLocked 返回数据文件（按需打开）。
func (it *item) fileLocked() (*os.File, error) {
	if it.f != nil {
		return it.f, nil
	}
	p := it.c.dataPath(it.m.ID)
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开缓存文件失败: %w", err)
	}
	if fi, err := f.Stat(); err == nil && fi.Size() != it.m.Size {
		if err := f.Truncate(it.m.Size); err != nil {
			f.Close()
			return nil, fmt.Errorf("调整缓存文件大小失败: %w", err)
		}
	}
	it.f = f
	return f, nil
}

// closeFileLocked 在没有句柄、上传与下载时关闭数据文件。force 时无条件关闭。
func (it *item) closeFileLocked(force bool) {
	if it.f == nil {
		return
	}
	if !force && (it.opens > 0 || it.uploading || len(it.fetches) > 0) {
		return
	}
	_ = it.f.Close()
	it.f = nil
	if it.removed {
		_ = os.Remove(it.c.dataPath(it.m.ID))
	}
}

// persistLocked 先 fsync 数据文件再原子写入元数据。
func (it *item) persistLocked() error {
	if it.removed {
		return nil
	}
	if it.f != nil {
		if err := it.f.Sync(); err != nil {
			return fmt.Errorf("同步缓存文件失败: %w", err)
		}
	}
	it.m.V = metaVersion
	if err := writeJSONAtomic(it.c.metaPath(it.m.ID), &it.m); err != nil {
		return err
	}
	it.persisted = true
	return nil
}

// markMetaDirtyLocked 让后台定时保存元数据（干净条目的块位图变化用；丢了只会重新下载）。
func (it *item) markMetaDirtyLocked() {
	c := it.c
	c.flushMu.Lock()
	c.metaDirty[it] = struct{}{}
	c.flushMu.Unlock()
}

// deleteFilesLocked 删除条目的磁盘文件（数据文件若仍被句柄使用，在最后一个句柄关闭时删除）。
func (it *item) deleteFilesLocked() {
	it.removed = true
	it.recomputeUsedLocked()
	_ = os.Remove(it.c.metaPath(it.m.ID))
	if it.f == nil {
		_ = os.Remove(it.c.dataPath(it.m.ID))
	} else {
		it.closeFileLocked(false)
	}
}

// ---- 块下载 ----

// ensureRange 保证 [off, off+n) 覆盖的块都已在本地。
func (it *item) ensureRange(ctx context.Context, off, n int64) error {
	if n <= 0 {
		return nil
	}
	bs := it.m.BlockSize
	first, last := off/bs, (off+n-1)/bs
	for b := first; b <= last; b++ {
		if err := it.ensureBlock(ctx, b); err != nil {
			return err
		}
	}
	return nil
}

// ensureBlock 保证第 b 块在本地；同一块的并发请求只下载一次。
func (it *item) ensureBlock(ctx context.Context, b int64) error {
	for {
		it.mu.Lock()
		if it.present(b) {
			it.mu.Unlock()
			return nil
		}
		if it.removed {
			p := it.m.Path
			it.mu.Unlock()
			return vfs.Wrap("read", p, vfs.ErrNotExist, nil)
		}
		if op, ok := it.fetches[b]; ok {
			it.mu.Unlock()
			select {
			case <-op.done:
			case <-ctx.Done():
				return ctx.Err()
			}
			if op.err != nil {
				return op.err
			}
			continue
		}
		op := &fetchOp{done: make(chan struct{})}
		if it.fetches == nil {
			it.fetches = map[int64]*fetchOp{}
		}
		it.fetches[b] = op
		it.mu.Unlock()
		op.err = it.fetchBlock(ctx, b)
		it.mu.Lock()
		delete(it.fetches, b)
		it.closeFileLocked(false)
		it.mu.Unlock()
		close(op.done)
		if op.err != nil {
			return op.err
		}
	}
}

func (it *item) fetchBlock(ctx context.Context, b int64) error {
	c := it.c
	it.mu.Lock()
	bs := it.m.BlockSize
	start := b * bs
	length := bs
	if start+length > it.m.Base {
		length = it.m.Base - start
	}
	rel := it.m.Path
	epoch := it.epoch
	it.mu.Unlock()
	if length <= 0 {
		return nil
	}
	rc, _, err := c.fs.Open(ctx, c.p, c.unified(rel), vfs.ReadOptions{Offset: start, Length: length})
	if err != nil {
		return err
	}
	buf := make([]byte, length)
	_, err = io.ReadFull(rc, buf)
	rc.Close()
	if err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			// 远端文件在缓存之后变短了：让属性缓存失效，下次打开时重新比对。
			c.meta.invalidatePath(rel)
			return vfs.Errorf("read", rel, vfs.ErrConflict, "远端文件已被修改，请重新打开")
		}
		return err
	}
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.removed || it.epoch != epoch || it.present(b) {
		return nil // 期间被删除、底版被重置，或被整块写入覆盖
	}
	n := length
	if start+n > it.m.Base {
		n = it.m.Base - start
	}
	f, err := it.fileLocked()
	if err != nil {
		return err
	}
	if _, err := f.WriteAt(buf[:n], start); err != nil {
		return fmt.Errorf("写入缓存失败: %w", err)
	}
	it.setBit(b)
	it.recomputeUsedLocked()
	if it.m.Dirty {
		if err := it.persistLocked(); err != nil {
			return err
		}
	} else {
		it.markMetaDirtyLocked()
	}
	return nil
}

// resetLocked 用新的远端属性重置干净条目（远端被别处修改了）。
func (it *item) resetLocked(size int64, mod time.Time) {
	it.epoch++
	it.m.Blocks = nil
	it.m.Size = size
	it.m.Base = size
	it.m.RemoteSize = size
	it.m.RemoteMod = mod
	it.m.ModTime = mod
	if it.f != nil {
		_ = it.f.Truncate(0)
		_ = it.f.Truncate(size)
	} else {
		_ = os.Remove(it.c.dataPath(it.m.ID))
	}
	it.recomputeUsedLocked()
	it.markMetaDirtyLocked()
}

// ---- 恢复 ----

// recover 加载缓存目录里的条目；元数据损坏的条目与没有元数据的数据文件被删除。
func (c *Cache) recover() error {
	ents, err := os.ReadDir(c.itemDir)
	if err != nil {
		return fmt.Errorf("读取缓存目录失败: %w", err)
	}
	seen := map[string]bool{}
	for _, de := range ents {
		name := de.Name()
		if strings.HasSuffix(name, ".tmp") {
			_ = os.Remove(filepath.Join(c.itemDir, name))
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		var m itemMeta
		if err := readJSON(filepath.Join(c.itemDir, name), &m); err != nil || m.ID != id || m.BlockSize <= 0 {
			c.log.Warn("缓存元数据损坏，已丢弃", "id", id)
			_ = os.Remove(filepath.Join(c.itemDir, name))
			_ = os.Remove(c.dataPath(id))
			continue
		}
		rel, err := clean(m.Path)
		if err != nil {
			_ = os.Remove(filepath.Join(c.itemDir, name))
			_ = os.Remove(c.dataPath(id))
			continue
		}
		m.Path = rel
		fi, err := os.Stat(c.dataPath(id))
		switch {
		case err != nil && m.Dirty:
			c.log.Error("待上传文件的缓存数据丢失，已丢弃", "path", rel)
			_ = os.Remove(filepath.Join(c.itemDir, name))
			continue
		case err == nil && m.Dirty:
			// 写入扩展文件时不逐次保存元数据；数据文件的实际大小才是写入后的大小。
			m.Size = fi.Size()
			if m.Base > m.Size {
				m.Base = m.Size
			}
		case err != nil:
			m.Blocks = nil
		}
		if old, ok := c.items[rel]; ok {
			// 同一路径出现两个条目（极少见）：保留待上传的那个。
			if old.m.Dirty && !m.Dirty {
				_ = os.Remove(filepath.Join(c.itemDir, name))
				_ = os.Remove(c.dataPath(id))
				continue
			}
			old.mu.Lock()
			old.deleteFilesLocked()
			old.mu.Unlock()
		}
		it := &item{c: c, m: m, persisted: true}
		if it.m.BlockSize != c.bs && !it.m.Dirty {
			// 块大小变了：干净条目直接丢弃重下。
			it.mu.Lock()
			it.deleteFilesLocked()
			it.mu.Unlock()
			continue
		}
		it.mu.Lock()
		it.recomputeUsedLocked()
		if it.m.Dirty {
			it.scheduleLocked(c.opt.WriteBackDelay)
		}
		it.mu.Unlock()
		c.items[rel] = it
		seen[id] = true
	}
	for _, de := range ents {
		name := de.Name()
		if strings.HasSuffix(name, ".data") && !seen[strings.TrimSuffix(name, ".data")] {
			_ = os.Remove(filepath.Join(c.itemDir, name))
		}
	}
	return nil
}

// ---- 元数据定时保存 ----

func (c *Cache) flushLoop() {
	defer c.wg.Done()
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
			c.flushMeta()
		case <-c.flushKick:
			c.flushMeta()
		}
	}
}

func (c *Cache) flushMeta() {
	c.flushMu.Lock()
	list := make([]*item, 0, len(c.metaDirty))
	for it := range c.metaDirty {
		list = append(list, it)
	}
	c.metaDirty = map[*item]struct{}{}
	c.flushMu.Unlock()
	for _, it := range list {
		it.mu.Lock()
		if !it.removed && (it.used > 0 || it.m.Dirty || it.persisted) {
			if err := it.persistLocked(); err != nil {
				c.log.Warn("保存缓存元数据失败", "err", err)
			}
		}
		it.mu.Unlock()
	}
}

// ---- JSON 工具 ----

func readJSON(p string, v any) error {
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// writeJSONAtomic 写临时文件、fsync、改名。
func writeJSONAtomic(p string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("写入缓存元数据失败: %w", err)
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("写入缓存元数据失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("写入缓存元数据失败: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("写入缓存元数据失败: %w", err)
	}
	return nil
}
