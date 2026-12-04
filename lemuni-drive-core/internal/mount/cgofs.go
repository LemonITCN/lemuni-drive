//go:build windows || (darwin && cgo && cgofuse)

package mount

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/winfsp/cgofuse/fuse"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

// cgofuseBackend 用 cgofuse 挂载：Windows 上是 WinFsp（不需要 cgo），macOS 上是 FUSE-T / macFUSE（需要 cgo）。
type cgofuseBackend struct {
	kind string
	c    *vfscache.Cache
	cfg  Config
	log  *slog.Logger
	mp   string
	opts []string

	host    *fuse.FileSystemHost
	fs      *cgoFS
	inited  chan struct{}
	exited  chan struct{}
	mounted bool
}

func newCgofuseBackend(kind string, cfg Config, c *vfscache.Cache, log *slog.Logger, mp string, opts []string) *cgofuseBackend {
	return &cgofuseBackend{kind: kind, c: c, cfg: cfg, log: log, mp: mp, opts: opts}
}

func (b *cgofuseBackend) Kind() string        { return b.kind }
func (b *cgofuseBackend) MountPoint() string  { return b.mp }
func (b *cgofuseBackend) WebDAV() *WebDAVInfo { return nil }

func (b *cgofuseBackend) Start(ctx context.Context) error {
	b.inited = make(chan struct{})
	b.exited = make(chan struct{})
	b.fs = &cgoFS{c: b.c, handles: map[uint64]*vfscache.Handle{}, inited: b.inited, uid: uint32(os.Getuid()), gid: uint32(os.Getgid())}
	b.host = fuse.NewFileSystemHost(b.fs)
	b.host.SetCapReaddirPlus(true)
	b.host.SetCapCaseInsensitive(isCaseInsensitiveOS())
	var ok bool
	go func() {
		defer close(b.exited)
		ok = b.host.Mount(b.mp, b.opts)
	}()
	select {
	case <-b.inited:
		b.mounted = true
		return nil
	case <-b.exited:
		_ = ok
		return fmt.Errorf("挂载到 %s 失败（%s）", b.mp, b.kind)
	case <-time.After(30 * time.Second):
		b.host.Unmount()
		return fmt.Errorf("挂载到 %s 超时", b.mp)
	case <-ctx.Done():
		b.host.Unmount()
		return ctx.Err()
	}
}

func (b *cgofuseBackend) Stop(ctx context.Context, force bool) error {
	if !b.mounted {
		return nil
	}
	if !b.host.Unmount() {
		return fmt.Errorf("卸载 %s 失败，可能仍有程序在使用", b.mp)
	}
	select {
	case <-b.exited:
	case <-time.After(10 * time.Second):
	case <-ctx.Done():
	}
	b.mounted = false
	b.fs.closeAll()
	return nil
}

// cgoFS 实现 fuse.FileSystemInterface。
type cgoFS struct {
	fuse.FileSystemBase
	c        *vfscache.Cache
	uid, gid uint32
	inited   chan struct{}
	once     sync.Once

	mu      sync.Mutex
	next    uint64
	handles map[uint64]*vfscache.Handle
}

func (f *cgoFS) ctx() context.Context { return context.Background() }

func cgoErrno(err error) int {
	switch kindOf(err) {
	case kOK:
		return 0
	case kNoEnt:
		return -fuse.ENOENT
	case kExist:
		return -fuse.EEXIST
	case kNotDir:
		return -fuse.ENOTDIR
	case kIsDir:
		return -fuse.EISDIR
	case kNotEmpty:
		return -fuse.ENOTEMPTY
	case kAccess:
		return -fuse.EACCES
	case kROFS:
		return -fuse.EROFS
	case kNotSup:
		return -fuse.ENOTSUP
	case kXDev:
		return -fuse.EXDEV
	case kNoSpc:
		return -fuse.ENOSPC
	case kFBig:
		return -fuse.EFBIG
	case kInval:
		return -fuse.EINVAL
	case kAgain:
		return -fuse.EAGAIN
	}
	return -fuse.EIO
}

// osFlags 把 FUSE 的打开标志换成 os.O_*（Windows 上两者数值不同）。
func osFlags(fl int) int {
	var o int
	switch fl & fuse.O_ACCMODE {
	case fuse.O_WRONLY:
		o = os.O_WRONLY
	case fuse.O_RDWR:
		o = os.O_RDWR
	default:
		o = os.O_RDONLY
	}
	if fl&fuse.O_CREAT != 0 {
		o |= os.O_CREATE
	}
	if fl&fuse.O_EXCL != 0 {
		o |= os.O_EXCL
	}
	if fl&fuse.O_TRUNC != 0 {
		o |= os.O_TRUNC
	}
	if fl&fuse.O_APPEND != 0 {
		o |= os.O_APPEND
	}
	return o
}

func (f *cgoFS) rel(p string) (string, error) { return vfs.CleanPath(p) }

func (f *cgoFS) fill(st *fuse.Stat_t, a vfscache.Attr) {
	*st = fuse.Stat_t{}
	ro := f.c.ReadOnly()
	if a.IsDir {
		st.Mode = fuse.S_IFDIR | 0o755
		if ro {
			st.Mode = fuse.S_IFDIR | 0o555
		}
		st.Nlink = 2
	} else {
		st.Mode = fuse.S_IFREG | 0o644
		if ro {
			st.Mode = fuse.S_IFREG | 0o444
		}
		st.Nlink = 1
		st.Size = a.Size
		st.Blocks = (a.Size + 511) / 512
	}
	st.Uid, st.Gid = f.uid, f.gid
	st.Blksize = 4096
	mt := a.ModTime
	if mt.IsZero() {
		mt = time.Unix(0, 0)
	}
	ts := fuse.NewTimespec(mt)
	st.Atim, st.Mtim, st.Ctim, st.Birthtim = ts, ts, ts, ts
}

func (f *cgoFS) Init() { f.once.Do(func() { close(f.inited) }) }

func (f *cgoFS) Statfs(path string, st *fuse.Statfs_t) int {
	*st = fuse.Statfs_t{Bsize: 4096, Frsize: 4096, Blocks: 1 << 40, Bfree: 1 << 40, Bavail: 1 << 40, Files: 1 << 30, Ffree: 1 << 30, Favail: 1 << 30, Namemax: 255}
	return 0
}

func (f *cgoFS) Getattr(path string, st *fuse.Stat_t, fh uint64) int {
	rel, err := f.rel(path)
	if err != nil {
		return cgoErrno(err)
	}
	a, err := f.c.Stat(f.ctx(), rel)
	if err != nil {
		return cgoErrno(err)
	}
	if h := f.get(fh); h != nil && !a.IsDir {
		a.Size = h.Size()
	}
	f.fill(st, a)
	return 0
}

func (f *cgoFS) Mkdir(path string, mode uint32) int {
	rel, err := f.rel(path)
	if err != nil {
		return cgoErrno(err)
	}
	return cgoErrno(f.c.Mkdir(f.ctx(), rel))
}

func (f *cgoFS) Unlink(path string) int {
	rel, err := f.rel(path)
	if err != nil {
		return cgoErrno(err)
	}
	return cgoErrno(f.c.Remove(f.ctx(), rel))
}

func (f *cgoFS) Rmdir(path string) int {
	rel, err := f.rel(path)
	if err != nil {
		return cgoErrno(err)
	}
	return cgoErrno(f.c.Rmdir(f.ctx(), rel))
}

func (f *cgoFS) Rename(oldpath, newpath string) int {
	o, err := f.rel(oldpath)
	if err != nil {
		return cgoErrno(err)
	}
	n, err := f.rel(newpath)
	if err != nil {
		return cgoErrno(err)
	}
	return cgoErrno(f.c.Rename(f.ctx(), o, n))
}

func (f *cgoFS) Chmod(path string, mode uint32) int            { return 0 }
func (f *cgoFS) Chown(path string, uid uint32, gid uint32) int { return 0 }

func (f *cgoFS) Utimens(path string, tmsp []fuse.Timespec) int {
	rel, err := f.rel(path)
	if err != nil {
		return cgoErrno(err)
	}
	if len(tmsp) >= 2 {
		return cgoErrno(f.c.SetModTime(rel, time.Unix(tmsp[1].Sec, tmsp[1].Nsec)))
	}
	return 0
}

func (f *cgoFS) put(h *vfscache.Handle) uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.handles[f.next] = h
	return f.next
}

func (f *cgoFS) get(fh uint64) *vfscache.Handle {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.handles[fh]
}

func (f *cgoFS) take(fh uint64) *vfscache.Handle {
	f.mu.Lock()
	defer f.mu.Unlock()
	h := f.handles[fh]
	delete(f.handles, fh)
	return h
}

func (f *cgoFS) closeAll() {
	f.mu.Lock()
	hs := f.handles
	f.handles = map[uint64]*vfscache.Handle{}
	f.mu.Unlock()
	for _, h := range hs {
		h.Close()
	}
}

func (f *cgoFS) Create(path string, flags int, mode uint32) (int, uint64) {
	rel, err := f.rel(path)
	if err != nil {
		return cgoErrno(err), ^uint64(0)
	}
	h, err := f.c.Open(f.ctx(), rel, osFlags(flags)|os.O_CREATE)
	if err != nil {
		return cgoErrno(err), ^uint64(0)
	}
	return 0, f.put(h)
}

func (f *cgoFS) Open(path string, flags int) (int, uint64) {
	rel, err := f.rel(path)
	if err != nil {
		return cgoErrno(err), ^uint64(0)
	}
	h, err := f.c.Open(f.ctx(), rel, osFlags(flags))
	if err != nil {
		return cgoErrno(err), ^uint64(0)
	}
	return 0, f.put(h)
}

func (f *cgoFS) Truncate(path string, size int64, fh uint64) int {
	if h := f.get(fh); h != nil && h.Writable() {
		return cgoErrno(h.Truncate(size))
	}
	rel, err := f.rel(path)
	if err != nil {
		return cgoErrno(err)
	}
	return cgoErrno(f.c.Truncate(f.ctx(), rel, size))
}

func (f *cgoFS) Read(path string, buff []byte, ofst int64, fh uint64) int {
	h := f.get(fh)
	if h == nil {
		return -fuse.EBADF
	}
	n, err := h.ReadAt(buff, ofst)
	if err != nil && !errors.Is(err, io.EOF) {
		return cgoErrno(err)
	}
	return n
}

func (f *cgoFS) Write(path string, buff []byte, ofst int64, fh uint64) int {
	h := f.get(fh)
	if h == nil {
		return -fuse.EBADF
	}
	n, err := h.WriteAt(buff, ofst)
	if err != nil {
		return cgoErrno(err)
	}
	return n
}

func (f *cgoFS) Flush(path string, fh uint64) int { return 0 }

func (f *cgoFS) Fsync(path string, datasync bool, fh uint64) int {
	if h := f.get(fh); h != nil {
		return cgoErrno(h.Sync())
	}
	return 0
}

func (f *cgoFS) Release(path string, fh uint64) int {
	if h := f.take(fh); h != nil {
		return cgoErrno(h.Close())
	}
	return 0
}

func (f *cgoFS) Opendir(path string) (int, uint64) {
	rel, err := f.rel(path)
	if err != nil {
		return cgoErrno(err), ^uint64(0)
	}
	a, err := f.c.Stat(f.ctx(), rel)
	if err != nil {
		return cgoErrno(err), ^uint64(0)
	}
	if !a.IsDir {
		return -fuse.ENOTDIR, ^uint64(0)
	}
	return 0, 0
}

func (f *cgoFS) Readdir(path string, fill func(name string, stat *fuse.Stat_t, ofst int64) bool, ofst int64, fh uint64) int {
	rel, err := f.rel(path)
	if err != nil {
		return cgoErrno(err)
	}
	list, err := f.c.List(f.ctx(), rel)
	if err != nil {
		return cgoErrno(err)
	}
	fill(".", nil, 0)
	fill("..", nil, 0)
	for _, a := range list {
		var st fuse.Stat_t
		f.fill(&st, a)
		if !fill(a.Name, &st, 0) {
			break
		}
	}
	return 0
}

func (f *cgoFS) Releasedir(path string, fh uint64) int { return 0 }
