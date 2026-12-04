//go:build linux && !android

package mount

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"syscall"
	"time"

	gofs "github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

// fuseBackend 用 go-fuse 挂载（纯 Go；挂载与卸载经系统的 fusermount3 / fusermount 完成，普通用户即可）。
type fuseBackend struct {
	c   *vfscache.Cache
	cfg Config
	log *slog.Logger
	mp  string
	srv *fuse.Server
}

func newFUSEBackend(cfg Config, c *vfscache.Cache, log *slog.Logger) *fuseBackend {
	return &fuseBackend{c: c, cfg: cfg, log: log, mp: cfg.MountPoint}
}

func (b *fuseBackend) Kind() string        { return BackendFUSE }
func (b *fuseBackend) MountPoint() string  { return b.mp }
func (b *fuseBackend) WebDAV() *WebDAVInfo { return nil }

func (b *fuseBackend) Start(ctx context.Context) error {
	if err := prepareDirMountPoint(b.mp); err != nil {
		return err
	}
	sec := time.Second
	root := &fuseNode{fsys: &fuseFS{c: b.c, uid: uint32(os.Getuid()), gid: uint32(os.Getgid())}}
	opts := &gofs.Options{
		MountOptions: fuse.MountOptions{
			FsName:        "lemuni-drive",
			Name:          "lemunidrive",
			DisableXAttrs: true,
			MaxReadAhead:  1 << 20,
		},
		EntryTimeout:    &sec,
		AttrTimeout:     &sec,
		NegativeTimeout: &sec,
		UID:             uint32(os.Getuid()),
		GID:             uint32(os.Getgid()),
	}
	if b.c.ReadOnly() {
		opts.MountOptions.Options = append(opts.MountOptions.Options, "ro")
	}
	srv, err := gofs.Mount(b.mp, root, opts)
	if err != nil {
		return fmt.Errorf("FUSE 挂载失败: %w%s", err, fuseHint())
	}
	if err := srv.WaitMount(); err != nil {
		_ = srv.Unmount()
		return fmt.Errorf("FUSE 挂载失败: %w", err)
	}
	b.srv = srv
	return nil
}

func (b *fuseBackend) Stop(ctx context.Context, force bool) error {
	if b.srv == nil {
		return nil
	}
	if err := b.srv.Unmount(); err != nil {
		if !force {
			return fmt.Errorf("卸载 %s 失败（可能仍有程序在使用）: %w", b.mp, err)
		}
		// 强制：延迟卸载（lazy），等占用的程序退出后由内核完成。
		for _, bin := range []string{"fusermount3", "fusermount"} {
			if p, lerr := exec.LookPath(bin); lerr == nil {
				if out, xerr := exec.CommandContext(ctx, p, "-uz", b.mp).CombinedOutput(); xerr != nil {
					return fmt.Errorf("强制卸载 %s 失败: %s", b.mp, string(out))
				}
				break
			}
		}
	}
	b.srv.Wait()
	b.srv = nil
	return nil
}

func fuseHint() string {
	if _, err := os.Stat("/dev/fuse"); err != nil {
		return "（系统没有 /dev/fuse：容器里需要 --device /dev/fuse --cap-add SYS_ADMIN，或改用 webdav 挂载）"
	}
	if _, err := exec.LookPath("fusermount3"); err != nil {
		if _, err := exec.LookPath("fusermount"); err != nil {
			return "（找不到 fusermount3：Debian/Ubuntu 运行 apt install fuse3，Fedora/RHEL 运行 dnf install fuse3，Alpine 运行 apk add fuse3）"
		}
	}
	return ""
}

func fuseAvailable() (bool, string) {
	if _, err := os.Stat("/dev/fuse"); err != nil {
		return false, "系统没有 /dev/fuse（容器里需要 --device /dev/fuse --cap-add SYS_ADMIN）；可改用 webdav"
	}
	if _, err := exec.LookPath("fusermount3"); err != nil {
		if _, err := exec.LookPath("fusermount"); err != nil {
			return false, "找不到 fusermount3，请安装 fuse3 软件包（apt install fuse3 / dnf install fuse3 / apk add fuse3）"
		}
	}
	return true, ""
}

type fuseFS struct {
	c        *vfscache.Cache
	uid, gid uint32
}

func errnoOf(err error) syscall.Errno {
	switch kindOf(err) {
	case kOK:
		return 0
	case kNoEnt:
		return syscall.ENOENT
	case kExist:
		return syscall.EEXIST
	case kNotDir:
		return syscall.ENOTDIR
	case kIsDir:
		return syscall.EISDIR
	case kNotEmpty:
		return syscall.ENOTEMPTY
	case kAccess:
		return syscall.EACCES
	case kROFS:
		return syscall.EROFS
	case kNotSup:
		return syscall.ENOTSUP
	case kXDev:
		return syscall.EXDEV
	case kNoSpc:
		return syscall.ENOSPC
	case kFBig:
		return syscall.EFBIG
	case kInval:
		return syscall.EINVAL
	case kAgain:
		return syscall.EAGAIN
	}
	return syscall.EIO
}

func (f *fuseFS) fill(out *fuse.Attr, a vfscache.Attr) {
	ro := f.c.ReadOnly()
	if a.IsDir {
		out.Mode = syscall.S_IFDIR | 0o755
		if ro {
			out.Mode = syscall.S_IFDIR | 0o555
		}
		out.Nlink = 2
		out.Size = 0
	} else {
		out.Mode = syscall.S_IFREG | 0o644
		if ro {
			out.Mode = syscall.S_IFREG | 0o444
		}
		out.Nlink = 1
		out.Size = uint64(a.Size)
		out.Blocks = (uint64(a.Size) + 511) / 512
	}
	out.Uid, out.Gid = f.uid, f.gid
	out.Blksize = 4096
	mt := a.ModTime
	if mt.IsZero() {
		mt = time.Unix(0, 0)
	}
	out.SetTimes(&mt, &mt, &mt)
}

func stableIno(rel string, dir bool) uint64 {
	h := fnv.New64a()
	h.Write([]byte(rel))
	if dir {
		h.Write([]byte{0, 'd'})
	}
	v := h.Sum64()
	if v < 2 {
		v += 2
	}
	return v
}

// fuseNode 是一个文件或目录节点；路径从 go-fuse 维护的节点树得到（改名后 go-fuse 会自动移动节点）。
type fuseNode struct {
	gofs.Inode
	fsys *fuseFS
}

var (
	_ gofs.NodeGetattrer = (*fuseNode)(nil)
	_ gofs.NodeSetattrer = (*fuseNode)(nil)
	_ gofs.NodeLookuper  = (*fuseNode)(nil)
	_ gofs.NodeReaddirer = (*fuseNode)(nil)
	_ gofs.NodeOpener    = (*fuseNode)(nil)
	_ gofs.NodeCreater   = (*fuseNode)(nil)
	_ gofs.NodeMkdirer   = (*fuseNode)(nil)
	_ gofs.NodeUnlinker  = (*fuseNode)(nil)
	_ gofs.NodeRmdirer   = (*fuseNode)(nil)
	_ gofs.NodeRenamer   = (*fuseNode)(nil)
	_ gofs.NodeStatfser  = (*fuseNode)(nil)
)

func (n *fuseNode) rel() string { return "/" + n.Path(nil) }

func (n *fuseNode) child(name string) (string, syscall.Errno) {
	if err := vfs.ValidName(name); err != nil {
		return "", syscall.EINVAL
	}
	return vfs.Join(n.rel(), name), 0
}

func (n *fuseNode) newChild(ctx context.Context, rel string, a vfscache.Attr) *gofs.Inode {
	mode := uint32(syscall.S_IFREG)
	if a.IsDir {
		mode = syscall.S_IFDIR
	}
	return n.NewInode(ctx, &fuseNode{fsys: n.fsys}, gofs.StableAttr{Mode: mode, Ino: stableIno(rel, a.IsDir)})
}

func (n *fuseNode) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	out.Bsize = 4096
	out.Frsize = 4096
	out.Blocks = 1 << 40
	out.Bfree = 1 << 40
	out.Bavail = 1 << 40
	out.Files = 1 << 30
	out.Ffree = 1 << 30
	out.NameLen = 255
	return 0
}

func (n *fuseNode) Getattr(ctx context.Context, f gofs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	a, err := n.fsys.c.Stat(ctx, n.rel())
	if err != nil {
		return errnoOf(err)
	}
	if fh, ok := f.(*fuseHandle); ok && !a.IsDir {
		a.Size = fh.h.Size()
	}
	n.fsys.fill(&out.Attr, a)
	return 0
}

func (n *fuseNode) Setattr(ctx context.Context, f gofs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if sz, ok := in.GetSize(); ok {
		var err error
		if fh, ok := f.(*fuseHandle); ok && fh.h.Writable() {
			err = fh.h.Truncate(int64(sz))
		} else {
			err = n.fsys.c.Truncate(ctx, n.rel(), int64(sz))
		}
		if err != nil {
			return errnoOf(err)
		}
	}
	if mt, ok := in.GetMTime(); ok {
		_ = n.fsys.c.SetModTime(n.rel(), mt)
	}
	return n.Getattr(ctx, f, out)
}

func (n *fuseNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*gofs.Inode, syscall.Errno) {
	rel, e := n.child(name)
	if e != 0 {
		return nil, e
	}
	a, err := n.fsys.c.Stat(ctx, rel)
	if err != nil {
		return nil, errnoOf(err)
	}
	n.fsys.fill(&out.Attr, a)
	return n.newChild(ctx, rel, a), 0
}

func (n *fuseNode) Readdir(ctx context.Context) (gofs.DirStream, syscall.Errno) {
	list, err := n.fsys.c.List(ctx, n.rel())
	if err != nil {
		return nil, errnoOf(err)
	}
	ents := make([]fuse.DirEntry, 0, len(list))
	for _, a := range list {
		mode := uint32(syscall.S_IFREG)
		if a.IsDir {
			mode = syscall.S_IFDIR
		}
		ents = append(ents, fuse.DirEntry{Name: a.Name, Mode: mode, Ino: stableIno(a.Path, a.IsDir)})
	}
	return gofs.NewListDirStream(ents), 0
}

func openFlags(flags uint32) int {
	return int(flags) & (os.O_RDONLY | os.O_WRONLY | os.O_RDWR | os.O_APPEND | os.O_CREATE | os.O_EXCL | os.O_TRUNC)
}

func (n *fuseNode) Open(ctx context.Context, flags uint32) (gofs.FileHandle, uint32, syscall.Errno) {
	h, err := n.fsys.c.Open(ctx, n.rel(), openFlags(flags))
	if err != nil {
		return nil, 0, errnoOf(err)
	}
	return &fuseHandle{h: h, fsys: n.fsys}, 0, 0
}

func (n *fuseNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*gofs.Inode, gofs.FileHandle, uint32, syscall.Errno) {
	rel, e := n.child(name)
	if e != 0 {
		return nil, nil, 0, e
	}
	h, err := n.fsys.c.Open(ctx, rel, openFlags(flags)|os.O_CREATE)
	if err != nil {
		return nil, nil, 0, errnoOf(err)
	}
	a := vfscache.Attr{Path: rel, Name: name, Size: h.Size(), ModTime: time.Now()}
	n.fsys.fill(&out.Attr, a)
	return n.newChild(ctx, rel, a), &fuseHandle{h: h, fsys: n.fsys}, 0, 0
}

func (n *fuseNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*gofs.Inode, syscall.Errno) {
	rel, e := n.child(name)
	if e != 0 {
		return nil, e
	}
	if err := n.fsys.c.Mkdir(ctx, rel); err != nil {
		return nil, errnoOf(err)
	}
	a := vfscache.Attr{Path: rel, Name: name, IsDir: true, ModTime: time.Now()}
	n.fsys.fill(&out.Attr, a)
	return n.newChild(ctx, rel, a), 0
}

func (n *fuseNode) Unlink(ctx context.Context, name string) syscall.Errno {
	rel, e := n.child(name)
	if e != 0 {
		return e
	}
	return errnoOf(n.fsys.c.Remove(ctx, rel))
}

func (n *fuseNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	rel, e := n.child(name)
	if e != 0 {
		return e
	}
	return errnoOf(n.fsys.c.Rmdir(ctx, rel))
}

const (
	renameNoReplace = 1
	renameExchange  = 2
)

func (n *fuseNode) Rename(ctx context.Context, name string, newParent gofs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if flags&renameExchange != 0 {
		return syscall.ENOTSUP
	}
	oldRel, e := n.child(name)
	if e != 0 {
		return e
	}
	if err := vfs.ValidName(newName); err != nil {
		return syscall.EINVAL
	}
	newRel := vfs.Join("/"+newParent.EmbeddedInode().Path(nil), newName)
	if flags&renameNoReplace != 0 {
		if _, err := n.fsys.c.Stat(ctx, newRel); err == nil {
			return syscall.EEXIST
		}
	}
	return errnoOf(n.fsys.c.Rename(ctx, oldRel, newRel))
}

// fuseHandle 是打开的文件。
type fuseHandle struct {
	h    *vfscache.Handle
	fsys *fuseFS
}

var (
	_ gofs.FileReader    = (*fuseHandle)(nil)
	_ gofs.FileWriter    = (*fuseHandle)(nil)
	_ gofs.FileFlusher   = (*fuseHandle)(nil)
	_ gofs.FileFsyncer   = (*fuseHandle)(nil)
	_ gofs.FileReleaser  = (*fuseHandle)(nil)
	_ gofs.FileGetattrer = (*fuseHandle)(nil)
)

func (f *fuseHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	n, err := f.h.ReadAtContext(ctx, dest, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, errnoOf(err)
	}
	return fuse.ReadResultData(dest[:n]), 0
}

func (f *fuseHandle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	n, err := f.h.WriteAtContext(ctx, data, off)
	if err != nil {
		return uint32(n), errnoOf(err)
	}
	return uint32(n), 0
}

func (f *fuseHandle) Flush(ctx context.Context) syscall.Errno { return 0 }

func (f *fuseHandle) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	return errnoOf(f.h.Sync())
}

func (f *fuseHandle) Release(ctx context.Context) syscall.Errno {
	return errnoOf(f.h.Close())
}

func (f *fuseHandle) Getattr(ctx context.Context, out *fuse.AttrOut) syscall.Errno {
	a, err := f.fsys.c.Stat(ctx, f.h.Path())
	if err != nil {
		return errnoOf(err)
	}
	a.Size = f.h.Size()
	f.fsys.fill(&out.Attr, a)
	return 0
}
