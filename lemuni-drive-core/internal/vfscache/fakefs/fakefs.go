// Package fakefs 是基于 memfs 的 engine.FS 假实现，只给挂载与缓存的测试使用。
//
// 统一路径直接映射到同一个内存存储（"/a/b" 就是 memfs 里的 "/a/b"），不做权限检查。
// 提供调用计数、读取字节数、注入写入失败与读取延迟，方便测试缓存行为。
package fakefs

import (
	"bytes"
	"context"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/memfs"
)

// FS 是 engine.FS 的测试实现。
type FS struct {
	Mem *memfs.FS

	OpenCalls  atomic.Int64
	BytesRead  atomic.Int64
	WriteCalls atomic.Int64
	ListCalls  atomic.Int64
	StatCalls  atomic.Int64
	MoveCalls  atomic.Int64

	mu         sync.Mutex
	failWrites int
	writeGate  chan struct{}
	readDelay  time.Duration
}

var _ engine.FS = (*FS)(nil)

// New 创建空的假文件系统。
func New() *FS { return &FS{Mem: memfs.New()} }

// FailWrites 让接下来的 n 次 Write 返回 vfs.ErrUnavailable。
func (f *FS) FailWrites(n int) {
	f.mu.Lock()
	f.failWrites = n
	f.mu.Unlock()
}

// SetReadDelay 让每次 Open 等待 d（模拟慢网络）。
func (f *FS) SetReadDelay(d time.Duration) {
	f.mu.Lock()
	f.readDelay = d
	f.mu.Unlock()
}

// BlockWrites 让之后的 Write 在读完数据后卡住，直到返回的函数被调用（模拟上传进行中）。
func (f *FS) BlockWrites() (release func()) {
	ch := make(chan struct{})
	f.mu.Lock()
	f.writeGate = ch
	f.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			if f.writeGate == ch {
				f.writeGate = nil
			}
			f.mu.Unlock()
			close(ch)
		})
	}
}

// PutFile 直接在后端写入文件（绕过缓存，模拟别处修改）。
func (f *FS) PutFile(p string, data []byte) {
	_, err := f.Mem.Put(context.Background(), p, bytesReader(data), vfs.PutOptions{Size: int64(len(data)), Overwrite: true})
	if err != nil {
		panic(err)
	}
}

// ReadFile 直接读取后端文件。
func (f *FS) ReadFile(p string) ([]byte, error) {
	rc, err := f.Mem.Open(context.Background(), p, vfs.ReadOptions{Length: -1})
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

func wrapEntry(e vfs.Entry) engine.Entry { return engine.Entry{Entry: e} }

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

func clean(_, p string) (string, error) {
	c, err := vfs.CleanPath(p)
	if err != nil {
		return "", err
	}
	return c, nil
}

// List 实现 engine.FS。
func (f *FS) List(ctx context.Context, _ *engine.Principal, p string, opt vfs.ListOptions) (engine.ListResult, error) {
	f.ListCalls.Add(1)
	p, err := clean("list", p)
	if err != nil {
		return engine.ListResult{}, err
	}
	pg, err := f.Mem.List(ctx, p, opt)
	if err != nil {
		return engine.ListResult{}, err
	}
	out := engine.ListResult{NextCursor: pg.Next}
	for _, e := range pg.Entries {
		out.Items = append(out.Items, wrapEntry(e))
	}
	return out, nil
}

// Stat 实现 engine.FS。
func (f *FS) Stat(ctx context.Context, _ *engine.Principal, p string) (engine.Entry, error) {
	f.StatCalls.Add(1)
	p, err := clean("stat", p)
	if err != nil {
		return engine.Entry{}, err
	}
	e, err := f.Mem.Stat(ctx, p)
	if err != nil {
		return engine.Entry{}, err
	}
	return wrapEntry(e), nil
}

// Tree 不支持。
func (f *FS) Tree(context.Context, *engine.Principal, string, int, int) ([]engine.Entry, error) {
	return nil, vfs.ErrNotSupported
}

// Find 不支持。
func (f *FS) Find(context.Context, *engine.Principal, engine.FindQuery) (engine.ListResult, error) {
	return engine.ListResult{}, vfs.ErrNotSupported
}

type countingReader struct {
	io.ReadCloser
	n *atomic.Int64
}

func (r countingReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.n.Add(int64(n))
	return n, err
}

// Open 实现 engine.FS。
func (f *FS) Open(ctx context.Context, _ *engine.Principal, p string, opt vfs.ReadOptions) (io.ReadCloser, engine.Entry, error) {
	f.OpenCalls.Add(1)
	f.mu.Lock()
	d := f.readDelay
	f.mu.Unlock()
	if d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return nil, engine.Entry{}, ctx.Err()
		}
	}
	p, err := clean("open", p)
	if err != nil {
		return nil, engine.Entry{}, err
	}
	e, err := f.Mem.Stat(ctx, p)
	if err != nil {
		return nil, engine.Entry{}, err
	}
	rc, err := f.Mem.Open(ctx, p, opt)
	if err != nil {
		return nil, engine.Entry{}, err
	}
	return countingReader{rc, &f.BytesRead}, wrapEntry(e), nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Write 实现 engine.FS。
func (f *FS) Write(ctx context.Context, _ *engine.Principal, p string, r io.Reader, opt engine.WriteOptions) (engine.Entry, error) {
	f.WriteCalls.Add(1)
	p, err := clean("write", p)
	if err != nil {
		return engine.Entry{}, err
	}
	f.mu.Lock()
	fail := f.failWrites > 0
	if fail {
		f.failWrites--
	}
	gate := f.writeGate
	f.mu.Unlock()
	if fail {
		_, _ = io.Copy(io.Discard, r)
		return engine.Entry{}, vfs.Errorf("write", p, vfs.ErrUnavailable, "模拟的上传失败")
	}
	data, err := io.ReadAll(ctxReader{ctx, r})
	if err != nil {
		return engine.Entry{}, err
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return engine.Entry{}, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return engine.Entry{}, err
	}
	if opt.IfAbsent || opt.Conflict == engine.ConflictError || opt.Conflict == "" {
		if _, err := f.Mem.Stat(ctx, p); err == nil {
			return engine.Entry{}, vfs.Wrap("write", p, vfs.ErrExist, nil)
		}
	}
	e, err := f.Mem.Put(ctx, p, bytesReader(data), vfs.PutOptions{Size: opt.Size, Overwrite: true, ModTime: opt.ModTime})
	if err != nil {
		return engine.Entry{}, err
	}
	return wrapEntry(e), nil
}

// Edit 不支持。
func (f *FS) Edit(context.Context, *engine.Principal, string, string, string, bool) (int, engine.Entry, error) {
	return 0, engine.Entry{}, vfs.ErrNotSupported
}

// Append 不支持。
func (f *FS) Append(context.Context, *engine.Principal, string, io.Reader) (engine.Entry, error) {
	return engine.Entry{}, vfs.ErrNotSupported
}

// Mkdir 实现 engine.FS。
func (f *FS) Mkdir(ctx context.Context, _ *engine.Principal, p string) (engine.Entry, error) {
	p, err := clean("mkdir", p)
	if err != nil {
		return engine.Entry{}, err
	}
	if err := f.Mem.Mkdir(ctx, p); err != nil {
		return engine.Entry{}, err
	}
	e, err := f.Mem.Stat(ctx, p)
	return wrapEntry(e), err
}

// Rename 实现 engine.FS。
func (f *FS) Rename(ctx context.Context, pr *engine.Principal, p, newName string) (engine.Entry, error) {
	if err := vfs.ValidName(newName); err != nil {
		return engine.Entry{}, err
	}
	e, _, err := f.Move(ctx, pr, p, vfs.Join(vfs.Dir(p), newName), engine.ConflictError)
	if err != nil {
		return engine.Entry{}, err
	}
	return *e, nil
}

// Move 实现 engine.FS（总是同步完成）。
func (f *FS) Move(ctx context.Context, _ *engine.Principal, src, dst string, c engine.Conflict) (*engine.Entry, *engine.Task, error) {
	f.MoveCalls.Add(1)
	src, err := clean("move", src)
	if err != nil {
		return nil, nil, err
	}
	dst, err = clean("move", dst)
	if err != nil {
		return nil, nil, err
	}
	e, err := f.Mem.Move(ctx, src, dst, c == engine.ConflictOverwrite)
	if err != nil {
		return nil, nil, err
	}
	we := wrapEntry(e)
	return &we, nil, nil
}

// Copy 实现 engine.FS。
func (f *FS) Copy(ctx context.Context, _ *engine.Principal, src, dst string, c engine.Conflict) (*engine.Entry, *engine.Task, error) {
	e, err := f.Mem.Copy(ctx, src, dst, c == engine.ConflictOverwrite)
	if err != nil {
		return nil, nil, err
	}
	we := wrapEntry(e)
	return &we, nil, nil
}

// Delete 实现 engine.FS（测试里直接删除）。
func (f *FS) Delete(ctx context.Context, _ *engine.Principal, p string, _ bool) error {
	p, err := clean("delete", p)
	if err != nil {
		return err
	}
	return f.Mem.Remove(ctx, p)
}

// Hash 实现 engine.FS。
func (f *FS) Hash(ctx context.Context, _ *engine.Principal, p, algo string) (string, error) {
	return f.Mem.Hash(ctx, p, algo)
}

// Link 不支持。
func (f *FS) Link(context.Context, *engine.Principal, string, vfs.LinkOptions) (vfs.Link, error) {
	return vfs.Link{}, vfs.ErrNotSupported
}

// Quota 实现 engine.FS。
func (f *FS) Quota(ctx context.Context, _ *engine.Principal, _ string) (vfs.Quota, error) {
	return f.Mem.Quota(ctx)
}

// CreateShare 不支持。
func (f *FS) CreateShare(context.Context, *engine.Principal, []string, vfs.ShareOptions) (vfs.Share, error) {
	return vfs.Share{}, vfs.ErrNotSupported
}

// ListShares 不支持。
func (f *FS) ListShares(context.Context, *engine.Principal, string) ([]vfs.Share, error) {
	return nil, vfs.ErrNotSupported
}

// CancelShare 不支持。
func (f *FS) CancelShare(context.Context, *engine.Principal, string, string) error {
	return vfs.ErrNotSupported
}
