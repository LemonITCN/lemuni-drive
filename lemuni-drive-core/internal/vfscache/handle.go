package vfscache

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Handle 是一个打开的文件。方法可以并发调用（ReadAt / WriteAt 带偏移，不依赖内部位置）。
type Handle struct {
	c     *Cache
	it    *item // 经缓存时非 nil
	rel   string
	flags int
	write bool

	pass *passReader   // 不经缓存的只读
	sw   *streamWriter // off 模式的顺序写

	mu      sync.Mutex
	closed  bool
	lastEnd int64
}

func accMode(flags int) int { return flags & (os.O_RDONLY | os.O_WRONLY | os.O_RDWR) }

// Open 打开文件。flags 用 os.O_* 语义：O_CREATE 新建、O_EXCL 与 O_CREATE 同用时要求不存在、O_TRUNC 截断、O_APPEND 追加。
// 目录返回 vfs.ErrIsDir（目录用 List）。
func (c *Cache) Open(ctx context.Context, rel string, flags int) (*Handle, error) {
	rel, err := clean(rel)
	if err != nil {
		return nil, err
	}
	if c.isClosed() {
		return nil, ErrClosed
	}
	write := accMode(flags) != os.O_RDONLY || flags&os.O_TRUNC != 0
	if write && c.opt.ReadOnly {
		return nil, ErrReadOnly
	}
	if c.opt.Mode == ModeOff {
		return c.openOff(ctx, rel, flags, write)
	}

	c.mu.Lock()
	it := c.items[rel]
	c.mu.Unlock()
	exists := false
	var ra remoteAttr
	if it != nil && it.localAuthoritative() {
		exists = true
	} else {
		ra, err = c.remoteStat(ctx, rel)
		switch {
		case err == nil:
			exists = true
			if ra.IsDir {
				return nil, vfs.Wrap("open", rel, vfs.ErrIsDir, nil)
			}
		case errors.Is(err, vfs.ErrNotExist):
			if it != nil {
				c.dropClean(it)
				it = nil
			}
		default:
			// 远端暂时不可用（断网、限流）：已缓存的文件照常打开，读到没缓存的块时才报错。
			if it == nil || errors.Is(err, vfs.ErrPermission) || errors.Is(err, vfs.ErrAuthExpired) {
				return nil, err
			}
			c.log.Debug("远端不可用，使用缓存", "path", c.unified(rel), "err", err)
			exists = true
		}
	}

	if !exists {
		if flags&os.O_CREATE == 0 {
			return nil, vfs.Wrap("open", rel, vfs.ErrNotExist, nil)
		}
		if c.opt.ReadOnly {
			return nil, ErrReadOnly
		}
		if err := c.checkParent(ctx, rel); err != nil {
			return nil, err
		}
		it, err = c.createLocal(rel)
		if err != nil {
			return nil, err
		}
		write = true
	} else {
		if flags&os.O_CREATE != 0 && flags&os.O_EXCL != 0 {
			return nil, vfs.Wrap("open", rel, vfs.ErrExist, nil)
		}
		if it == nil {
			if !write && (c.opt.Mode == ModeWrites || ra.Size < 0) {
				// 只读且不需要缓存：直接从远端流式读取。
				h := &Handle{c: c, rel: rel, flags: flags, pass: &passReader{c: c, rel: rel}}
				return h, nil
			}
			it = c.getItem(rel, ra)
		} else if !c.acquire(rel, it) {
			// 条目刚被淘汰：重新打开。
			return c.Open(ctx, rel, flags)
		} else if ra.Path != "" {
			it.refresh(ra)
		}
	}

	// 到这里 it 已经计入 opens（getItem / createLocal / acquire），不会被淘汰。
	h := &Handle{c: c, it: it, rel: rel, flags: flags, write: write}
	it.mu.Lock()
	if write {
		it.writers++
	}
	it.m.Atime = time.Now()
	it.mu.Unlock()
	if write && flags&os.O_TRUNC != 0 {
		if err := h.Truncate(0); err != nil {
			h.Close()
			return nil, err
		}
	}
	return h, nil
}

// localAuthoritative 表示本地内容比远端新（有待上传的修改，或远端还没有这个文件）。
func (it *item) localAuthoritative() bool {
	it.mu.Lock()
	defer it.mu.Unlock()
	return !it.removed && (it.m.Dirty || it.uploading || !it.m.RemoteExists)
}

// refresh 用远端属性校验干净条目，远端变了就重置。
func (it *item) refresh(ra remoteAttr) {
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.m.Dirty || it.uploading || it.removed {
		return
	}
	if it.m.RemoteSize != ra.Size || !it.m.RemoteMod.Equal(ra.ModTime) {
		it.resetLocked(ra.Size, ra.ModTime)
	}
}

func (c *Cache) checkParent(ctx context.Context, rel string) error {
	parent := vfs.Dir(rel)
	if parent == "/" && c.root == "/" {
		return vfs.Errorf("create", rel, vfs.ErrPermission, "根目录下只能是存储，不能新建文件")
	}
	pa, err := c.remoteStat(ctx, parent)
	if err != nil {
		return err
	}
	if !pa.IsDir {
		return vfs.Wrap("create", rel, vfs.ErrNotDir, nil)
	}
	return nil
}

// acquire 在条目仍在表里时把它计入 opens（防止被淘汰），返回是否成功。
func (c *Cache) acquire(rel string, it *item) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items[rel] != it {
		return false
	}
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.removed {
		return false
	}
	it.opens++
	return true
}

// getItem 取得（或创建）对应远端文件的干净条目并计入 opens，再按远端属性校验新鲜度。
// 调用方用完后必须 opens--（Handle.Close 或 prefetchFile 里）。
func (c *Cache) getItem(rel string, ra remoteAttr) *item {
	c.mu.Lock()
	it := c.items[rel]
	if it == nil {
		it = &item{c: c, m: itemMeta{
			ID: newID(), Path: rel, Size: ra.Size, Base: ra.Size, BlockSize: c.bs,
			RemoteSize: ra.Size, RemoteMod: ra.ModTime, ModTime: ra.ModTime, RemoteExists: true, Atime: time.Now(),
		}}
		c.items[rel] = it
	}
	it.mu.Lock()
	it.opens++
	it.mu.Unlock()
	c.mu.Unlock()
	it.refresh(ra)
	return it
}

// createLocal 新建一个只在本地的空文件（标记为待上传），返回时已计入 opens。
func (c *Cache) createLocal(rel string) (*item, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if it := c.items[rel]; it != nil && it.localAuthoritative() {
		it.mu.Lock()
		it.opens++
		it.mu.Unlock()
		return it, nil
	} else if it != nil {
		it.mu.Lock()
		it.deleteFilesLocked()
		it.mu.Unlock()
	}
	now := time.Now()
	it := &item{c: c, m: itemMeta{ID: newID(), Path: rel, BlockSize: c.bs, ModTime: now, Atime: now, Dirty: true}, lastWrite: now, opens: 1}
	it.mu.Lock()
	if _, err := it.fileLocked(); err != nil {
		it.mu.Unlock()
		return nil, err
	}
	if err := it.persistLocked(); err != nil {
		it.closeFileLocked(true)
		it.mu.Unlock()
		return nil, err
	}
	it.mu.Unlock()
	c.items[rel] = it
	c.meta.invalidatePath(rel)
	return it, nil
}

// dropClean 丢掉远端已不存在的干净条目。
func (c *Cache) dropClean(it *item) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it.mu.Lock()
	defer it.mu.Unlock()
	if c.items[it.m.Path] == it && !it.m.Dirty && !it.uploading && it.m.RemoteExists {
		delete(c.items, it.m.Path)
		it.deleteFilesLocked()
	}
}

// Path 返回相对挂载根的路径。
func (h *Handle) Path() string { return h.rel }

// Writable 表示可写句柄。
func (h *Handle) Writable() bool { return h.write || h.sw != nil }

// Size 返回当前大小。
func (h *Handle) Size() int64 {
	switch {
	case h.it != nil:
		h.it.mu.Lock()
		defer h.it.mu.Unlock()
		return h.it.m.Size
	case h.sw != nil:
		return h.sw.size()
	case h.pass != nil:
		if a, err := h.c.Stat(h.c.ctx, h.rel); err == nil {
			return a.Size
		}
	}
	return 0
}

// ReadAt 读取。到达文件末尾时返回 io.EOF（可能同时返回 n > 0）。
func (h *Handle) ReadAt(p []byte, off int64) (int, error) {
	return h.ReadAtContext(h.c.ctx, p, off)
}

// ReadAtContext 带取消的读取。
func (h *Handle) ReadAtContext(ctx context.Context, p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, vfs.Wrap("read", h.rel, vfs.ErrInvalidPath, errors.New("负偏移"))
	}
	if h.sw != nil {
		return 0, vfs.Errorf("read", h.rel, vfs.ErrNotSupported, "缓存模式为 off 时写入中的文件不能读取")
	}
	if h.pass != nil {
		return h.pass.ReadAt(ctx, p, off)
	}
	it := h.it
	it.mu.Lock()
	size := it.m.Size
	it.m.Atime = time.Now()
	it.mu.Unlock()
	if off >= size {
		return 0, io.EOF
	}
	n := int64(len(p))
	if off+n > size {
		n = size - off
	}
	if err := it.ensureRange(ctx, off, n); err != nil {
		return 0, err
	}
	it.mu.Lock()
	f, err := it.fileLocked()
	it.mu.Unlock()
	if err != nil {
		return 0, err
	}
	m, err := f.ReadAt(p[:n], off)
	if err != nil && !(errors.Is(err, io.EOF) && int64(m) == n) {
		if errors.Is(err, io.EOF) {
			// 文件在读取期间被截断。
			return m, io.EOF
		}
		return m, err
	}
	h.readAhead(off, n, size)
	if int64(m) < int64(len(p)) {
		return m, io.EOF
	}
	return m, nil
}

// readAhead 顺序读时后台预取下一块。
func (h *Handle) readAhead(off, n, size int64) {
	h.mu.Lock()
	seq := h.lastEnd == off
	h.lastEnd = off + n
	h.mu.Unlock()
	c := h.c
	if c.opt.NoReadAhead || c.opt.Mode != ModeFull || !seq || off+n >= size {
		return
	}
	it := h.it
	next := (off+n)/c.bs + 1
	if (off+n)%c.bs == 0 {
		next = (off + n) / c.bs
	}
	if next*c.bs >= size {
		return
	}
	it.mu.Lock()
	need := !it.present(next) && it.fetches[next] == nil
	it.mu.Unlock()
	if !need {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.wg.Add(1)
	c.mu.Unlock()
	go func() {
		defer c.wg.Done()
		_ = it.ensureBlock(c.ctx, next)
	}()
}

// WriteAt 写入。O_APPEND 打开时忽略 off，总是追加到末尾。
func (h *Handle) WriteAt(p []byte, off int64) (int, error) {
	return h.WriteAtContext(h.c.ctx, p, off)
}

// WriteAtContext 带取消的写入。
func (h *Handle) WriteAtContext(ctx context.Context, p []byte, off int64) (int, error) {
	if h.sw != nil {
		return h.sw.writeAt(p, off)
	}
	if !h.write || h.it == nil {
		return 0, vfs.Wrap("write", h.rel, vfs.ErrPermission, errors.New("句柄不可写"))
	}
	if off < 0 {
		return 0, vfs.Wrap("write", h.rel, vfs.ErrInvalidPath, errors.New("负偏移"))
	}
	if len(p) == 0 {
		return 0, nil
	}
	return h.it.writeAt(ctx, p, off, h.flags&os.O_APPEND != 0)
}

func (it *item) writeAt(ctx context.Context, p []byte, off int64, appendMode bool) (int, error) {
	bs := it.m.BlockSize
	var end int64
	for {
		it.mu.Lock()
		if appendMode {
			off = it.m.Size
		}
		end = off + int64(len(p))
		need := int64(-1)
		for _, b := range []int64{off / bs, (end - 1) / bs} {
			if it.present(b) {
				continue
			}
			s, e := b*bs, (b+1)*bs
			// 这一块里没被本次写入覆盖、又有远端底版的部分必须先下载。
			if (off > s && s < it.m.Base) || (end < e && end < it.m.Base) {
				need = b
				break
			}
		}
		if need < 0 {
			break // 持锁继续
		}
		it.mu.Unlock()
		if err := it.ensureBlock(ctx, need); err != nil {
			return 0, err
		}
	}
	defer it.mu.Unlock()
	if !it.m.Dirty {
		it.m.Dirty = true
		if err := it.persistLocked(); err != nil {
			it.m.Dirty = false
			return 0, err
		}
	}
	f, err := it.fileLocked()
	if err != nil {
		return 0, err
	}
	n, err := f.WriteAt(p, off)
	if n > 0 {
		if off+int64(n) > it.m.Size {
			it.m.Size = off + int64(n)
		}
		newBits := false
		for b := off / bs; b <= (off+int64(n)-1)/bs; b++ {
			if b*bs < it.m.Base && !it.bit(b) {
				it.setBit(b)
				newBits = true
			}
		}
		now := time.Now()
		it.gen++
		it.lastWrite = now
		it.m.ModTime = now
		it.m.Atime = now
		it.recomputeUsedLocked()
		if newBits {
			if perr := it.persistLocked(); perr != nil && err == nil {
				err = perr
			}
		} else {
			it.markMetaDirtyLocked()
		}
	}
	return n, err
}

// Truncate 改变文件大小。
func (h *Handle) Truncate(size int64) error {
	if h.sw != nil {
		if size == h.sw.size() {
			return nil
		}
		return vfs.Errorf("truncate", h.rel, vfs.ErrNotSupported, "缓存模式为 off 时不支持改变大小")
	}
	if !h.write || h.it == nil {
		return vfs.Wrap("truncate", h.rel, vfs.ErrPermission, errors.New("句柄不可写"))
	}
	if size < 0 {
		return vfs.Wrap("truncate", h.rel, vfs.ErrInvalidPath, errors.New("负大小"))
	}
	return h.it.truncate(h.c.ctx, size)
}

func (it *item) truncate(ctx context.Context, size int64) error {
	bs := it.m.BlockSize
	for {
		it.mu.Lock()
		if size < it.m.Size && size < it.m.Base && size%bs != 0 && !it.present(size/bs) {
			b := size / bs
			it.mu.Unlock()
			if err := it.ensureBlock(ctx, b); err != nil {
				return err
			}
			continue
		}
		break
	}
	defer it.mu.Unlock()
	if size == it.m.Size && it.m.Dirty {
		return nil
	}
	it.m.Dirty = true
	f, err := it.fileLocked()
	if err != nil {
		return err
	}
	if err := f.Truncate(size); err != nil {
		return err
	}
	if size < it.m.Base {
		it.m.Base = size
		it.clearBitsFrom((size + bs - 1) / bs)
	}
	now := time.Now()
	it.m.Size = size
	it.gen++
	it.lastWrite = now
	it.m.ModTime = now
	it.recomputeUsedLocked()
	return it.persistLocked()
}

// Sync 把本地缓存落盘（不等待上传）。
func (h *Handle) Sync() error {
	if h.it == nil {
		return nil
	}
	h.it.mu.Lock()
	defer h.it.mu.Unlock()
	if h.it.f != nil {
		if err := h.it.f.Sync(); err != nil {
			return err
		}
	}
	if h.it.m.Dirty {
		return h.it.persistLocked()
	}
	return nil
}

// Close 关闭句柄。最后一个可写句柄关闭后，2 秒内没有新写入就开始上传。
// off 模式的写句柄在 Close 时提交，返回上传结果。
func (h *Handle) Close() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	h.mu.Unlock()
	if h.pass != nil {
		h.pass.Close()
		return nil
	}
	if h.sw != nil {
		return h.sw.close()
	}
	it := h.it
	it.mu.Lock()
	defer it.mu.Unlock()
	it.opens--
	var err error
	if h.write {
		it.writers--
		if it.m.Dirty && !it.removed {
			if it.f != nil {
				err = it.f.Sync()
			}
			if perr := it.persistLocked(); perr != nil && err == nil {
				err = perr
			}
			if it.writers == 0 {
				it.scheduleLocked(it.c.opt.WriteBackDelay)
			}
		}
	}
	it.closeFileLocked(false)
	return err
}

// ---- 直读 ----

// passReader 不经缓存从远端读取；顺序读复用同一个连接。
type passReader struct {
	c   *Cache
	rel string
	mu  sync.Mutex
	rc  io.ReadCloser
	pos int64
}

func (r *passReader) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rc != nil && r.pos != off {
		r.rc.Close()
		r.rc = nil
	}
	if r.rc == nil {
		// 连接的生命周期跟随缓存而不是单次调用，才能被后续顺序读复用。
		rc, _, err := r.c.fs.Open(r.c.ctx, r.c.p, r.c.unified(r.rel), vfs.ReadOptions{Offset: off, Length: -1})
		if err != nil {
			return 0, err
		}
		r.rc = rc
		r.pos = off
	}
	type res struct {
		n   int
		err error
	}
	ch := make(chan res, 1)
	go func() {
		n, err := io.ReadFull(r.rc, p)
		ch <- res{n, err}
	}()
	var out res
	select {
	case out = <-ch:
	case <-ctx.Done():
		r.rc.Close()
		out = <-ch
		r.rc = nil
		return out.n, ctx.Err()
	}
	r.pos += int64(out.n)
	if out.err != nil {
		r.rc.Close()
		r.rc = nil
		if errors.Is(out.err, io.ErrUnexpectedEOF) || errors.Is(out.err, io.EOF) {
			return out.n, io.EOF
		}
		return out.n, out.err
	}
	return out.n, nil
}

func (r *passReader) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rc != nil {
		r.rc.Close()
		r.rc = nil
	}
}

// ---- off 模式 ----

func (c *Cache) openOff(ctx context.Context, rel string, flags int, write bool) (*Handle, error) {
	ra, err := c.remoteStat(ctx, rel)
	exists := err == nil
	if err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return nil, err
	}
	if exists && ra.IsDir {
		return nil, vfs.Wrap("open", rel, vfs.ErrIsDir, nil)
	}
	if !exists && flags&os.O_CREATE == 0 {
		return nil, vfs.Wrap("open", rel, vfs.ErrNotExist, nil)
	}
	if exists && flags&os.O_CREATE != 0 && flags&os.O_EXCL != 0 {
		return nil, vfs.Wrap("open", rel, vfs.ErrExist, nil)
	}
	if !exists {
		if c.opt.ReadOnly {
			return nil, ErrReadOnly
		}
		if err := c.checkParent(ctx, rel); err != nil {
			return nil, err
		}
		write = true
	}
	if !write {
		return &Handle{c: c, rel: rel, flags: flags, pass: &passReader{c: c, rel: rel}}, nil
	}
	if exists && flags&os.O_TRUNC == 0 {
		return nil, vfs.Errorf("open", rel, vfs.ErrNotSupported, "缓存模式为 off 时只能整体重写文件（需要截断打开），不支持修改部分内容")
	}
	sw := c.newStreamWriter(rel)
	return &Handle{c: c, rel: rel, flags: flags, write: true, sw: sw}, nil
}

// streamWriter 把顺序写入直接流式上传（off 模式）。
type streamWriter struct {
	c    *Cache
	rel  string
	mu   sync.Mutex
	pw   *io.PipeWriter
	off  int64
	done chan struct{}
	err  error
}

func (c *Cache) newStreamWriter(rel string) *streamWriter {
	pr, pw := io.Pipe()
	sw := &streamWriter{c: c, rel: rel, pw: pw, done: make(chan struct{})}
	c.mu.Lock()
	if c.streams == nil {
		c.streams = map[string]*streamWriter{}
	}
	c.streams[rel] = sw
	c.mu.Unlock()
	c.meta.invalidatePath(rel)
	go func() {
		_, err := c.fs.Write(c.ctx, c.p, c.unified(rel), pr, engine.WriteOptions{Size: -1, Conflict: engine.ConflictOverwrite})
		pr.CloseWithError(err)
		sw.err = err
		close(sw.done)
	}()
	return sw
}

func (sw *streamWriter) size() int64 {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.off
}

func (sw *streamWriter) writeAt(p []byte, off int64) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if off != sw.off {
		return 0, vfs.Errorf("write", sw.rel, vfs.ErrNotSupported, "缓存模式为 off 时只支持顺序写入")
	}
	n, err := sw.pw.Write(p)
	sw.off += int64(n)
	return n, err
}

func (sw *streamWriter) close() error {
	sw.pw.Close()
	<-sw.done
	c := sw.c
	c.mu.Lock()
	if c.streams[sw.rel] == sw {
		delete(c.streams, sw.rel)
	}
	c.mu.Unlock()
	c.meta.invalidatePath(sw.rel)
	return sw.err
}
