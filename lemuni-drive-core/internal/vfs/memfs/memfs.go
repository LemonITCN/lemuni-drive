// Package memfs 是内存存储，只用于测试（引擎、接口、MCP、挂载的测试都用它当后端）。
// 它同时是 vfs 契约的参考实现：行为与 vfstest 的要求逐条对应。
package memfs

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

type node struct {
	dir  bool
	data []byte
	mod  time.Time
}

// FS 是内存存储。
type FS struct {
	mu    sync.RWMutex
	nodes map[string]*node
}

// New 创建空的内存存储。
func New() *FS {
	return &FS{nodes: map[string]*node{"/": {dir: true, mod: time.Now()}}}
}

var (
	_ vfs.Storage = (*FS)(nil)
	_ vfs.Mover   = (*FS)(nil)
	_ vfs.Copier  = (*FS)(nil)
	_ vfs.Hasher  = (*FS)(nil)
	_ vfs.Quotaer = (*FS)(nil)
)

func (f *FS) entry(p string, n *node) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: n.dir, ModTime: n.mod}
	if !n.dir {
		e.Size = int64(len(n.data))
	}
	return e
}

func (f *FS) children(dir string) []string {
	var out []string
	prefix := dir + "/"
	if dir == "/" {
		prefix = "/"
	}
	for p := range f.nodes {
		if p == dir || !strings.HasPrefix(p, prefix) {
			continue
		}
		if !strings.Contains(p[len(prefix):], "/") {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// List 实现 vfs.Storage。
func (f *FS) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	n, ok := f.nodes[dir]
	if !ok {
		return vfs.ListPage{}, vfs.Wrap("list", dir, vfs.ErrNotExist, nil)
	}
	if !n.dir {
		return vfs.ListPage{}, vfs.Wrap("list", dir, vfs.ErrNotDir, nil)
	}
	all := f.children(dir)
	start := 0
	if opt.Cursor != "" {
		start, _ = strconv.Atoi(opt.Cursor)
	}
	end := len(all)
	if opt.Limit > 0 && start+opt.Limit < end {
		end = start + opt.Limit
	}
	var pg vfs.ListPage
	for _, p := range all[start:end] {
		pg.Entries = append(pg.Entries, f.entry(p, f.nodes[p]))
	}
	if end < len(all) {
		pg.Next = strconv.Itoa(end)
	}
	return pg, nil
}

// Stat 实现 vfs.Storage。
func (f *FS) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	n, ok := f.nodes[p]
	if !ok {
		return vfs.Entry{}, vfs.Wrap("stat", p, vfs.ErrNotExist, nil)
	}
	return f.entry(p, n), nil
}

// Open 实现 vfs.Storage。
func (f *FS) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	n, ok := f.nodes[p]
	if !ok {
		return nil, vfs.Wrap("open", p, vfs.ErrNotExist, nil)
	}
	if n.dir {
		return nil, vfs.Wrap("open", p, vfs.ErrIsDir, nil)
	}
	size := int64(len(n.data))
	off := opt.Offset
	if off > size {
		off = size
	}
	end := size
	if opt.Length >= 0 && off+opt.Length < size {
		end = off + opt.Length
	}
	return io.NopCloser(bytes.NewReader(append([]byte(nil), n.data[off:end]...))), nil
}

func (f *FS) mkdirLocked(p string) error {
	if n, ok := f.nodes[p]; ok {
		if !n.dir {
			return vfs.Wrap("mkdir", p, vfs.ErrExist, nil)
		}
		return nil
	}
	if p != "/" {
		if err := f.mkdirLocked(vfs.Dir(p)); err != nil {
			return err
		}
	}
	f.nodes[p] = &node{dir: true, mod: time.Now()}
	return nil
}

// Put 实现 vfs.Storage。
func (f *FS) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	var buf bytes.Buffer
	n, err := io.Copy(&buf, r)
	if err != nil {
		return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrUnavailable, err)
	}
	if opt.Size >= 0 && n != opt.Size {
		return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrSizeMismatch, nil)
	}
	if err := ctx.Err(); err != nil {
		return vfs.Entry{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if old, ok := f.nodes[p]; ok {
		if old.dir {
			return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrIsDir, nil)
		}
		if !opt.Overwrite {
			return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrExist, nil)
		}
	}
	if err := f.mkdirLocked(vfs.Dir(p)); err != nil {
		return vfs.Entry{}, err
	}
	mod := opt.ModTime
	if mod.IsZero() {
		mod = time.Now()
	}
	nd := &node{data: buf.Bytes(), mod: mod}
	f.nodes[p] = nd
	if opt.Progress != nil {
		opt.Progress(n)
	}
	return f.entry(p, nd), nil
}

// Mkdir 实现 vfs.Storage。
func (f *FS) Mkdir(ctx context.Context, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mkdirLocked(p)
}

// Remove 实现 vfs.Storage。
func (f *FS) Remove(ctx context.Context, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.nodes[p]; !ok {
		return vfs.Wrap("remove", p, vfs.ErrNotExist, nil)
	}
	if p == "/" {
		return vfs.Wrap("remove", p, vfs.ErrPermission, nil)
	}
	for k := range f.nodes {
		if vfs.IsUnder(k, p) {
			delete(f.nodes, k)
		}
	}
	return nil
}

func (f *FS) transfer(op, src, dst string, overwrite, keep bool) (vfs.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sn, ok := f.nodes[src]
	if !ok {
		return vfs.Entry{}, vfs.Wrap(op, src, vfs.ErrNotExist, nil)
	}
	if vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf(op, dst, vfs.ErrInvalidPath, "不能移动到自身之下")
	}
	if dn, ok := f.nodes[dst]; ok {
		if !overwrite || dn.dir != sn.dir {
			return vfs.Entry{}, vfs.Wrap(op, dst, vfs.ErrExist, nil)
		}
		for k := range f.nodes {
			if vfs.IsUnder(k, dst) {
				delete(f.nodes, k)
			}
		}
	}
	if err := f.mkdirLocked(vfs.Dir(dst)); err != nil {
		return vfs.Entry{}, err
	}
	moved := map[string]*node{}
	for k, n := range f.nodes {
		if vfs.IsUnder(k, src) {
			cp := *n
			cp.data = append([]byte(nil), n.data...)
			moved[dst+k[len(src):]] = &cp
			if !keep {
				delete(f.nodes, k)
			}
		}
	}
	for k, n := range moved {
		f.nodes[k] = n
	}
	return f.entry(dst, f.nodes[dst]), nil
}

// Move 实现 vfs.Mover。
func (f *FS) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return f.transfer("move", src, dst, overwrite, false)
}

// Copy 实现 vfs.Copier。
func (f *FS) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return f.transfer("copy", src, dst, overwrite, true)
}

// Hash 实现 vfs.Hasher。
func (f *FS) Hash(ctx context.Context, p, algo string) (string, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	n, ok := f.nodes[p]
	if !ok {
		return "", vfs.Wrap("hash", p, vfs.ErrNotExist, nil)
	}
	if n.dir {
		return "", vfs.Wrap("hash", p, vfs.ErrIsDir, nil)
	}
	switch algo {
	case vfs.HashMD5:
		s := md5.Sum(n.data)
		return hex.EncodeToString(s[:]), nil
	case vfs.HashSHA1:
		s := sha1.Sum(n.data)
		return hex.EncodeToString(s[:]), nil
	case vfs.HashSHA256:
		s := sha256.Sum256(n.data)
		return hex.EncodeToString(s[:]), nil
	}
	return "", vfs.Wrap("hash", p, vfs.ErrNotSupported, nil)
}

// Quota 实现 vfs.Quotaer。
func (f *FS) Quota(ctx context.Context) (vfs.Quota, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	var used int64
	for _, n := range f.nodes {
		used += int64(len(n.data))
	}
	return vfs.Quota{Total: -1, Used: used, Free: -1, Trash: -1}, nil
}

// Close 实现 vfs.Storage。
func (f *FS) Close() error { return nil }
