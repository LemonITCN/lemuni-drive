package mount

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"hash/fnv"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	billy "github.com/go-git/go-billy/v5"
	nfs "github.com/willscott/go-nfs"
	nfsfile "github.com/willscott/go-nfs/file"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

// nfsServer 是只监听 127.0.0.1 的 NFSv3 服务（go-nfs），给 macOS 内核 NFS 客户端回环挂载。
//
// 安全：NFS 用 AUTH_NULL / AUTH_SYS，协议本身不认证，而本机其他用户的进程也能连 127.0.0.1。防护：
//   - 只接受回环连接；
//   - MOUNT 请求的导出路径必须等于每次启动随机生成的 export（128 位），且只允许成功挂载一次——
//     挂载完成后即使导出路径出现在系统挂载表里，别人也无法再次 MOUNT 拿到根句柄；
//   - 文件句柄带 64 位随机前缀，拿不到根句柄就无法构造任何有效句柄；服务重启后旧句柄一律失效。
type nfsServer struct {
	c      *vfscache.Cache
	log    *slog.Logger
	export string

	ln    net.Listener
	port  int
	h     *nfsHandler
	mu    sync.Mutex
	conns map[net.Conn]struct{}
	done  chan struct{}
}

func newNFSServer(c *vfscache.Cache, log *slog.Logger) *nfsServer {
	return &nfsServer{c: c, log: log, export: "/lemuni-" + randomSecret(16), conns: map[net.Conn]struct{}{}, done: make(chan struct{})}
}

var nfsLogOnce sync.Once

func (s *nfsServer) start() error {
	nfsLogOnce.Do(func() { nfs.Log.SetLevel(nfs.FatalLevel) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	s.ln = &guardListener{Listener: ln, s: s}
	s.port = ln.Addr().(*net.TCPAddr).Port
	s.h = newNFSHandler(&billyFS{c: s.c}, s.export, s.log)
	srv := &nfs.Server{Handler: s.h, Context: context.Background()}
	go func() {
		defer close(s.done)
		if err := srv.Serve(s.ln); err != nil && !errors.Is(err, net.ErrClosed) {
			s.log.Debug("NFS 服务退出", "err", err)
		}
	}()
	return nil
}

func (s *nfsServer) stop() {
	if s.ln == nil {
		return
	}
	s.ln.Close()
	s.mu.Lock()
	for c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
	}
}

// guardListener 拒绝非回环连接，并记录连接以便停止时关闭。
type guardListener struct {
	net.Listener
	s *nfsServer
}

func (l *guardListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ra, ok := c.RemoteAddr().(*net.TCPAddr)
		if !ok || !ra.IP.IsLoopback() {
			l.s.log.Warn("拒绝了不可信的 NFS 连接", "remote", c.RemoteAddr().String())
			c.Close()
			continue
		}
		tc := &trackedConn{Conn: c, s: l.s}
		l.s.mu.Lock()
		l.s.conns[tc] = struct{}{}
		l.s.mu.Unlock()
		return tc, nil
	}
}

type trackedConn struct {
	net.Conn
	s    *nfsServer
	once sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() {
		c.s.mu.Lock()
		delete(c.s.conns, c)
		c.s.mu.Unlock()
	})
	return c.Conn.Close()
}

// ---- nfs.Handler ----

type nfsHandler struct {
	fs      *billyFS
	prefix  [8]byte
	export  string
	log     *slog.Logger
	mounted bool

	mu    sync.Mutex
	next  uint64
	ids   map[string]uint64
	paths map[uint64][]string

	vmu       sync.Mutex
	verifiers map[uint64][]fs.FileInfo
	vorder    []uint64
}

const maxNFSHandles = 1 << 20

func newNFSHandler(f *billyFS, export string, log *slog.Logger) *nfsHandler {
	h := &nfsHandler{fs: f, export: export, log: log, ids: map[string]uint64{}, paths: map[uint64][]string{}, verifiers: map[uint64][]fs.FileInfo{}}
	if _, err := rand.Read(h.prefix[:]); err != nil {
		panic(err)
	}
	return h
}

func (h *nfsHandler) Mount(ctx context.Context, conn net.Conn, req nfs.MountRequest) (nfs.MountStatus, billy.Filesystem, []nfs.AuthFlavor) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.mounted || subtle.ConstantTimeCompare(req.Dirpath, []byte(h.export)) != 1 {
		h.log.Warn("拒绝了 NFS 挂载请求", "remote", conn.RemoteAddr().String())
		return nfs.MountStatusErrAcces, nil, nil
	}
	h.mounted = true
	return nfs.MountStatusOk, h.fs, []nfs.AuthFlavor{nfs.AuthFlavorNull}
}

func (h *nfsHandler) Change(billy.Filesystem) billy.Change {
	if h.fs.c.ReadOnly() {
		return nil
	}
	return h.fs
}

func (h *nfsHandler) FSStat(ctx context.Context, f billy.Filesystem, s *nfs.FSStat) error {
	return nil
}

func (h *nfsHandler) ToHandle(f billy.Filesystem, p []string) []byte {
	key := strings.Join(p, "/")
	h.mu.Lock()
	id, ok := h.ids[key]
	if !ok {
		if len(h.ids) >= maxNFSHandles {
			// 极端情况下清空重来：旧句柄变为失效，客户端会重新查找。
			h.ids = map[string]uint64{}
			h.paths = map[uint64][]string{}
		}
		h.next++
		id = h.next
		h.ids[key] = id
		h.paths[id] = append([]string(nil), p...)
	}
	h.mu.Unlock()
	b := make([]byte, 16)
	copy(b, h.prefix[:])
	binary.BigEndian.PutUint64(b[8:], id)
	return b
}

func (h *nfsHandler) FromHandle(b []byte) (billy.Filesystem, []string, error) {
	if len(b) != 16 || string(b[:8]) != string(h.prefix[:]) {
		return nil, nil, &nfs.NFSStatusError{NFSStatus: nfs.NFSStatusStale}
	}
	id := binary.BigEndian.Uint64(b[8:])
	h.mu.Lock()
	p, ok := h.paths[id]
	h.mu.Unlock()
	if !ok {
		return nil, nil, &nfs.NFSStatusError{NFSStatus: nfs.NFSStatusStale}
	}
	return h.fs, append([]string(nil), p...), nil
}

func (h *nfsHandler) InvalidateHandle(f billy.Filesystem, b []byte) error {
	if len(b) != 16 {
		return nil
	}
	id := binary.BigEndian.Uint64(b[8:])
	h.mu.Lock()
	if p, ok := h.paths[id]; ok {
		delete(h.ids, strings.Join(p, "/"))
		delete(h.paths, id)
	}
	h.mu.Unlock()
	return nil
}

func (h *nfsHandler) HandleLimit() int { return maxNFSHandles }

// VerifierFor / DataForVerifier 实现 nfs.CachingHandler：分页读目录时用同一份快照。
func (h *nfsHandler) VerifierFor(p string, contents []fs.FileInfo) uint64 {
	hs := fnv.New64a()
	hs.Write([]byte(p))
	for _, c := range contents {
		hs.Write([]byte(c.Name()))
		hs.Write([]byte{0})
	}
	v := hs.Sum64()
	if v == 0 {
		v = 1
	}
	h.vmu.Lock()
	if _, ok := h.verifiers[v]; !ok {
		h.vorder = append(h.vorder, v)
		if len(h.vorder) > 256 {
			delete(h.verifiers, h.vorder[0])
			h.vorder = h.vorder[1:]
		}
	}
	h.verifiers[v] = contents
	h.vmu.Unlock()
	return v
}

func (h *nfsHandler) DataForVerifier(p string, v uint64) []fs.FileInfo {
	h.vmu.Lock()
	defer h.vmu.Unlock()
	return h.verifiers[v]
}

// ---- billy.Filesystem 适配 ----

// billyFS 把 vfscache.Cache 包装成 go-billy 文件系统。go-nfs 每个 READ / WRITE 请求都会打开、关闭一次文件，
// 缓存的「关闭后 2 秒无新写入再上传」正好把连续写入合并成一次上传。
type billyFS struct {
	c *vfscache.Cache
}

var (
	_ billy.Filesystem = (*billyFS)(nil)
	_ billy.Change     = (*billyFS)(nil)
	_ billy.Capable    = (*billyFS)(nil)
)

func (b *billyFS) ctx() context.Context { return context.Background() }

func toRel(name string) (string, error) {
	name = strings.TrimPrefix(name, ".")
	return vfs.CleanPath(name)
}

func (b *billyFS) Capabilities() billy.Capability {
	if b.c.ReadOnly() {
		return billy.ReadCapability | billy.SeekCapability
	}
	return billy.WriteCapability | billy.ReadCapability | billy.ReadAndWriteCapability | billy.SeekCapability | billy.TruncateCapability
}

func (b *billyFS) Create(name string) (billy.File, error) {
	return b.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
}

func (b *billyFS) Open(name string) (billy.File, error) {
	return b.OpenFile(name, os.O_RDONLY, 0)
}

func (b *billyFS) OpenFile(name string, flag int, perm os.FileMode) (billy.File, error) {
	rel, err := toRel(name)
	if err != nil {
		return nil, osErr("open", name, err)
	}
	h, err := b.c.Open(b.ctx(), rel, flag)
	if err != nil {
		return nil, osErr("open", name, err)
	}
	return &billyFile{h: h, name: name}, nil
}

func (b *billyFS) info(rel string, a vfscache.Attr) os.FileInfo {
	hs := fnv.New64a()
	hs.Write([]byte(rel))
	return fileInfo{a: a, ro: b.c.ReadOnly(), sys: &nfsfile.FileInfo{
		Nlink: 1, UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Fileid: hs.Sum64(),
	}}
}

func (b *billyFS) Stat(name string) (os.FileInfo, error) {
	rel, err := toRel(name)
	if err != nil {
		return nil, osErr("stat", name, err)
	}
	a, err := b.c.Stat(b.ctx(), rel)
	if err != nil {
		return nil, osErr("stat", name, err)
	}
	return b.info(rel, a), nil
}

func (b *billyFS) Lstat(name string) (os.FileInfo, error) { return b.Stat(name) }

func (b *billyFS) Rename(oldpath, newpath string) error {
	o, err := toRel(oldpath)
	if err != nil {
		return osErr("rename", oldpath, err)
	}
	n, err := toRel(newpath)
	if err != nil {
		return osErr("rename", newpath, err)
	}
	return osErr("rename", oldpath, b.c.Rename(b.ctx(), o, n))
}

func (b *billyFS) Remove(name string) error {
	rel, err := toRel(name)
	if err != nil {
		return osErr("remove", name, err)
	}
	a, err := b.c.Stat(b.ctx(), rel)
	if err != nil {
		return osErr("remove", name, err)
	}
	if a.IsDir {
		err = b.c.Rmdir(b.ctx(), rel)
	} else {
		err = b.c.Remove(b.ctx(), rel)
	}
	return osErr("remove", name, err)
}

func (b *billyFS) Join(elem ...string) string {
	return "/" + strings.TrimPrefix(strings.Join(elem, "/"), "/")
}

func (b *billyFS) TempFile(dir, prefix string) (billy.File, error) { return nil, billy.ErrNotSupported }

func (b *billyFS) ReadDir(p string) ([]os.FileInfo, error) {
	rel, err := toRel(p)
	if err != nil {
		return nil, osErr("readdir", p, err)
	}
	list, err := b.c.List(b.ctx(), rel)
	if err != nil {
		return nil, osErr("readdir", p, err)
	}
	out := make([]os.FileInfo, len(list))
	for i, a := range list {
		out[i] = b.info(a.Path, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}

func (b *billyFS) MkdirAll(name string, perm os.FileMode) error {
	rel, err := toRel(name)
	if err != nil {
		return osErr("mkdir", name, err)
	}
	return osErr("mkdir", name, b.c.Mkdir(b.ctx(), rel))
}

func (b *billyFS) Symlink(target, link string) error    { return billy.ErrNotSupported }
func (b *billyFS) Readlink(link string) (string, error) { return "", billy.ErrNotSupported }
func (b *billyFS) Chroot(p string) (billy.Filesystem, error) {
	return nil, billy.ErrNotSupported
}
func (b *billyFS) Root() string { return "/" }

// Change：权限与属主不支持修改，静默成功（存储没有这些概念）；修改时间只对未上传的修改生效。
func (b *billyFS) Chmod(name string, mode os.FileMode) error { return nil }
func (b *billyFS) Lchown(name string, uid, gid int) error    { return nil }
func (b *billyFS) Chown(name string, uid, gid int) error     { return nil }
func (b *billyFS) Chtimes(name string, atime, mtime time.Time) error {
	rel, err := toRel(name)
	if err != nil {
		return osErr("chtimes", name, err)
	}
	return b.c.SetModTime(rel, mtime)
}

type billyFile struct {
	h    *vfscache.Handle
	name string
	mu   sync.Mutex
	pos  int64
}

func (f *billyFile) Name() string { return f.name }

func (f *billyFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.h.WriteAt(p, f.pos)
	f.pos += int64(n)
	return n, osErr("write", f.name, err)
}

func (f *billyFile) Read(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.h.ReadAt(p, f.pos)
	f.pos += int64(n)
	if err == io.EOF && n > 0 {
		err = nil
	}
	if err != nil && err != io.EOF {
		err = osErr("read", f.name, err)
	}
	return n, err
}

func (f *billyFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.h.ReadAt(p, off)
	if err != nil && err != io.EOF {
		err = osErr("read", f.name, err)
	}
	return n, err
}

func (f *billyFile) Seek(offset int64, whence int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch whence {
	case io.SeekStart:
		f.pos = offset
	case io.SeekCurrent:
		f.pos += offset
	case io.SeekEnd:
		f.pos = f.h.Size() + offset
	}
	return f.pos, nil
}

func (f *billyFile) Close() error              { return osErr("close", f.name, f.h.Close()) }
func (f *billyFile) Lock() error               { return nil }
func (f *billyFile) Unlock() error             { return nil }
func (f *billyFile) Truncate(size int64) error { return osErr("truncate", f.name, f.h.Truncate(size)) }
