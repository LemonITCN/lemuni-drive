package local

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func entryOf(p string, fi fs.FileInfo) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: fi.IsDir(), ModTime: fi.ModTime()}
	if !fi.IsDir() {
		e.Size = fi.Size()
	}
	return e
}

func tmpName() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return tmpPrefix + hex.EncodeToString(b)
}

// List 实现 vfs.Storage。分页游标是上一页最后一个名字（按名字排序）。
func (s *Storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	root, err := s.prepare("list", dir)
	if err != nil {
		return vfs.ListPage{}, err
	}
	r := rel(dir)
	fi, err := root.Stat(r)
	if err != nil {
		if isNotDir(err) {
			return vfs.ListPage{}, vfs.Wrap("list", dir, vfs.ErrNotExist, err)
		}
		return vfs.ListPage{}, mapErr("list", dir, err)
	}
	if !fi.IsDir() {
		return vfs.ListPage{}, vfs.Wrap("list", dir, vfs.ErrNotDir, nil)
	}
	f, err := root.Open(r)
	if err != nil {
		return vfs.ListPage{}, mapErr("list", dir, err)
	}
	des, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return vfs.ListPage{}, mapErr("list", dir, err)
	}
	sort.Slice(des, func(i, j int) bool { return des[i].Name() < des[j].Name() })
	var pg vfs.ListPage
	for _, de := range des {
		if err := ctx.Err(); err != nil {
			return vfs.ListPage{}, vfs.Wrap("list", dir, vfs.ErrUnavailable, err)
		}
		name := de.Name()
		if opt.Cursor != "" && name <= opt.Cursor {
			continue
		}
		if strings.HasPrefix(name, tmpPrefix) {
			continue
		}
		if opt.Limit > 0 && len(pg.Entries) >= opt.Limit {
			pg.Next = pg.Entries[len(pg.Entries)-1].Name
			break
		}
		cp := vfs.Join(dir, name)
		var info fs.FileInfo
		if de.Type()&fs.ModeSymlink != 0 {
			// 只解析指向根目录之内的符号链接；指向外面或已失效的直接不列出。
			info, err = root.Stat(rel(cp))
		} else {
			info, err = de.Info()
		}
		if err != nil {
			continue
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			continue // 设备、管道、套接字等特殊文件不暴露
		}
		pg.Entries = append(pg.Entries, entryOf(cp, info))
	}
	return pg, nil
}

// Stat 实现 vfs.Storage。
func (s *Storage) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	root, err := s.prepare("stat", p)
	if err != nil {
		return vfs.Entry{}, err
	}
	fi, err := root.Stat(rel(p))
	if err != nil {
		if isNotDir(err) {
			return vfs.Entry{}, vfs.Wrap("stat", p, vfs.ErrNotExist, err)
		}
		return vfs.Entry{}, mapErr("stat", p, err)
	}
	if !fi.IsDir() && !fi.Mode().IsRegular() {
		return vfs.Entry{}, vfs.Errorf("stat", p, vfs.ErrNotSupported, "不支持特殊文件（设备、管道等）")
	}
	return entryOf(p, fi), nil
}

// Open 实现 vfs.Storage。
func (s *Storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	root, err := s.prepare("open", p)
	if err != nil {
		return nil, err
	}
	f, err := root.Open(rel(p))
	if err != nil {
		if isNotDir(err) {
			return nil, vfs.Wrap("open", p, vfs.ErrNotExist, err)
		}
		return nil, mapErr("open", p, err)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, mapErr("open", p, err)
	}
	if fi.IsDir() {
		f.Close()
		return nil, vfs.Wrap("open", p, vfs.ErrIsDir, nil)
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, vfs.Errorf("open", p, vfs.ErrNotSupported, "不支持读取特殊文件")
	}
	if opt.Offset < 0 {
		f.Close()
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidPath, "读取起点不能为负")
	}
	if opt.Offset > 0 {
		if _, err := f.Seek(opt.Offset, io.SeekStart); err != nil {
			f.Close()
			return nil, mapErr("open", p, err)
		}
	}
	var rd io.Reader = f
	if opt.Length >= 0 {
		rd = io.LimitReader(f, opt.Length)
	}
	return &ctxReader{ctx: ctx, r: rd, c: f}, nil
}

// ctxReader 在 ctx 取消后让读取尽快返回错误。
type ctxReader struct {
	ctx context.Context
	r   io.Reader
	c   io.Closer
}

func (c *ctxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

func (c *ctxReader) Close() error { return c.c.Close() }

// copyData 把 r 写入 w，检查 ctx 与长度。size >= 0 时数据必须恰好 size 字节。
func copyData(ctx context.Context, w io.Writer, r io.Reader, size int64, progress func(int64)) (int64, error) {
	src := r
	if size >= 0 {
		src = io.LimitReader(r, size+1)
	}
	buf := make([]byte, 1<<20)
	var n int64
	for {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		k, rerr := src.Read(buf)
		if k > 0 {
			if size >= 0 && n+int64(k) > size {
				return n, vfs.Errorf("put", "", vfs.ErrSizeMismatch, "数据比声明的长度 %d 多", size)
			}
			if _, err := w.Write(buf[:k]); err != nil {
				return n, err
			}
			n += int64(k)
			if progress != nil {
				progress(n)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return n, rerr
		}
	}
	if size >= 0 && n != size {
		return n, vfs.Errorf("put", "", vfs.ErrSizeMismatch, "数据长度 %d 与声明的 %d 不符", n, size)
	}
	return n, nil
}

// Put 实现 vfs.Storage：先写同目录下的临时文件，写完、落盘后再改名为正式文件名。
func (s *Storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrIsDir, nil)
	}
	root, err := s.prepare("put", p)
	if err != nil {
		return vfs.Entry{}, err
	}
	target := rel(p)
	if fi, err := root.Lstat(target); err == nil {
		if fi.IsDir() {
			return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrIsDir, nil)
		}
		if !opt.Overwrite {
			return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrExist, nil)
		}
	}
	dirRel := rel(vfs.Dir(p))
	if err := mkdirAll(root, dirRel); err != nil {
		return vfs.Entry{}, mapMkdirErr("put", vfs.Dir(p), err)
	}
	tmp := filepath.Join(dirRel, tmpName())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return vfs.Entry{}, mapErr("put", p, err)
	}
	done := false
	defer func() {
		if !done {
			f.Close()
			_ = root.Remove(tmp)
		}
	}()
	if _, err := copyData(ctx, f, r, opt.Size, opt.Progress); err != nil {
		return vfs.Entry{}, putErr(p, err)
	}
	if err := f.Sync(); err != nil {
		return vfs.Entry{}, mapErr("put", p, err)
	}
	if err := f.Close(); err != nil {
		return vfs.Entry{}, mapErr("put", p, err)
	}
	if !opt.ModTime.IsZero() {
		_ = root.Chtimes(tmp, opt.ModTime, opt.ModTime)
	}
	if err := placeFile(root, tmp, target, opt.Overwrite); err != nil {
		_ = root.Remove(tmp)
		done = true
		return vfs.Entry{}, mapErr("put", p, err)
	}
	done = true
	fi, err := root.Stat(target)
	if err != nil {
		return vfs.Entry{}, mapErr("put", p, err)
	}
	return entryOf(p, fi), nil
}

func putErr(p string, err error) error {
	var ve *vfs.Error
	if errors.As(err, &ve) {
		ve.Path = p
		return ve
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &vfs.Error{Op: "put", Path: p, Kind: vfs.ErrUnavailable, Message: "写入已取消", Err: err}
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return mapErr("put", p, err)
	}
	return &vfs.Error{Op: "put", Path: p, Kind: vfs.ErrUnavailable, Message: "读取源数据失败", Err: err}
}

// placeFile 把临时文件 tmp 改名为 target。不允许覆盖时用硬链接保证「目标已存在则失败」是原子的；
// 文件系统不支持硬链接时退化为先检查再改名。
func placeFile(root *os.Root, tmp, target string, overwrite bool) error {
	if overwrite {
		return root.Rename(tmp, target)
	}
	err := root.Link(tmp, target)
	if err == nil {
		_ = root.Remove(tmp)
		return nil
	}
	if errors.Is(err, fs.ErrExist) {
		return err
	}
	if _, serr := root.Lstat(target); serr == nil {
		return fs.ErrExist
	}
	return root.Rename(tmp, target)
}

func mkdirAll(root *os.Root, r string) error {
	if r == "." {
		return nil
	}
	return root.MkdirAll(r, 0o755)
}

func mapMkdirErr(op, p string, err error) error {
	if isNotDir(err) || errors.Is(err, fs.ErrExist) {
		return vfs.Errorf(op, p, vfs.ErrExist, "路径上已有同名文件")
	}
	return mapErr(op, p, err)
}

// Mkdir 实现 vfs.Storage。
func (s *Storage) Mkdir(ctx context.Context, p string) error {
	root, err := s.prepare("mkdir", p)
	if err != nil {
		return err
	}
	if p == "/" {
		return nil
	}
	if fi, err := root.Stat(rel(p)); err == nil {
		if fi.IsDir() {
			return nil
		}
		return vfs.Errorf("mkdir", p, vfs.ErrExist, "已有同名文件")
	}
	if err := mkdirAll(root, rel(p)); err != nil {
		return mapMkdirErr("mkdir", p, err)
	}
	return nil
}

// Remove 实现 vfs.Storage。符号链接只删除链接本身。
func (s *Storage) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	root, err := s.prepare("remove", p)
	if err != nil {
		return err
	}
	r := rel(p)
	if _, err := root.Lstat(r); err != nil {
		if isNotDir(err) {
			return vfs.Wrap("remove", p, vfs.ErrNotExist, err)
		}
		return mapErr("remove", p, err)
	}
	if err := root.RemoveAll(r); err != nil {
		return mapErr("remove", p, err)
	}
	return nil
}

// Move 实现 vfs.Mover。
func (s *Storage) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf("move", src, vfs.ErrInvalidPath, "不能移动存储根目录")
	}
	if dst != src && vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf("move", dst, vfs.ErrInvalidPath, "不能把目录移动到自身之下")
	}
	root, err := s.prepare("move", src)
	if err != nil {
		return vfs.Entry{}, err
	}
	if err := checkPlatformPath("move", dst); err != nil {
		return vfs.Entry{}, err
	}
	sr, dr := rel(src), rel(dst)
	sfi, err := root.Lstat(sr)
	if err != nil {
		if isNotDir(err) {
			return vfs.Entry{}, vfs.Wrap("move", src, vfs.ErrNotExist, err)
		}
		return vfs.Entry{}, mapErr("move", src, err)
	}
	if src == dst {
		return s.Stat(ctx, dst)
	}
	if err := mkdirAll(root, rel(vfs.Dir(dst))); err != nil {
		return vfs.Entry{}, mapMkdirErr("move", vfs.Dir(dst), err)
	}
	if err := replace(root, sr, dr, sfi, overwrite); err != nil {
		return vfs.Entry{}, mapErr("move", dst, err)
	}
	return s.Stat(ctx, dst)
}

// replace 把 sr 改名为 dr。dr 已存在时：同一个文件（大小写不敏感文件系统上只改大小写）直接改名；
// 不允许覆盖返回 ErrExist；两者都是普通文件时直接原子覆盖；否则先把旧目标挪到旁边，改名成功后再删除，失败时还原。
func replace(root *os.Root, sr, dr string, sfi fs.FileInfo, overwrite bool) error {
	dfi, err := root.Lstat(dr)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return root.Rename(sr, dr)
	}
	if os.SameFile(sfi, dfi) {
		return root.Rename(sr, dr)
	}
	if !overwrite {
		return fs.ErrExist
	}
	if !sfi.IsDir() && !dfi.IsDir() {
		return root.Rename(sr, dr)
	}
	aside := filepath.Join(filepath.Dir(dr), tmpName())
	if err := root.Rename(dr, aside); err != nil {
		return err
	}
	if err := root.Rename(sr, dr); err != nil {
		_ = root.Rename(aside, dr)
		return err
	}
	_ = root.RemoveAll(aside)
	return nil
}

// Copy 实现 vfs.Copier。目录先完整复制到同目录下的临时目录，再改名为目标。
func (s *Storage) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if dst == "/" {
		return vfs.Entry{}, vfs.Errorf("copy", dst, vfs.ErrInvalidPath, "不能覆盖存储根目录")
	}
	if vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf("copy", dst, vfs.ErrInvalidPath, "不能把目录复制到自身之下")
	}
	root, err := s.prepare("copy", src)
	if err != nil {
		return vfs.Entry{}, err
	}
	if err := checkPlatformPath("copy", dst); err != nil {
		return vfs.Entry{}, err
	}
	sfi, err := root.Stat(rel(src))
	if err != nil {
		if isNotDir(err) {
			return vfs.Entry{}, vfs.Wrap("copy", src, vfs.ErrNotExist, err)
		}
		return vfs.Entry{}, mapErr("copy", src, err)
	}
	if !sfi.IsDir() {
		f, err := root.Open(rel(src))
		if err != nil {
			return vfs.Entry{}, mapErr("copy", src, err)
		}
		defer f.Close()
		return s.Put(ctx, dst, f, vfs.PutOptions{Size: sfi.Size(), Overwrite: overwrite, ModTime: sfi.ModTime()})
	}
	dr := rel(dst)
	if _, err := root.Lstat(dr); err == nil && !overwrite {
		return vfs.Entry{}, vfs.Wrap("copy", dst, vfs.ErrExist, nil)
	}
	if err := mkdirAll(root, rel(vfs.Dir(dst))); err != nil {
		return vfs.Entry{}, mapMkdirErr("copy", vfs.Dir(dst), err)
	}
	tmp := filepath.Join(rel(vfs.Dir(dst)), tmpName())
	if err := copyTree(ctx, root, rel(src), tmp); err != nil {
		_ = root.RemoveAll(tmp)
		return vfs.Entry{}, mapErr("copy", src, err)
	}
	tfi, err := root.Lstat(tmp)
	if err != nil {
		_ = root.RemoveAll(tmp)
		return vfs.Entry{}, mapErr("copy", dst, err)
	}
	if err := replace(root, tmp, dr, tfi, overwrite); err != nil {
		_ = root.RemoveAll(tmp)
		return vfs.Entry{}, mapErr("copy", dst, err)
	}
	return s.Stat(ctx, dst)
}

// copyTree 递归复制目录。指向文件的符号链接复制其内容；指向目录的符号链接跳过（防止循环）；特殊文件跳过。
func copyTree(ctx context.Context, root *os.Root, src, dst string) error {
	if err := root.Mkdir(dst, 0o755); err != nil {
		return err
	}
	d, err := root.Open(src)
	if err != nil {
		return err
	}
	des, err := d.ReadDir(-1)
	d.Close()
	if err != nil {
		return err
	}
	for _, de := range des {
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.HasPrefix(de.Name(), tmpPrefix) {
			continue
		}
		sp, dp := filepath.Join(src, de.Name()), filepath.Join(dst, de.Name())
		fi, err := root.Stat(sp)
		if err != nil {
			continue // 失效或指向根目录之外的符号链接
		}
		switch {
		case fi.IsDir():
			if de.Type()&fs.ModeSymlink != 0 {
				continue
			}
			if err := copyTree(ctx, root, sp, dp); err != nil {
				return err
			}
		case fi.Mode().IsRegular():
			if err := copyFile(ctx, root, sp, dp, fi); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFile(ctx context.Context, root *os.Root, src, dst string, fi fs.FileInfo) error {
	in, err := root.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := root.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := copyData(ctx, out, in, -1, nil); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = root.Chtimes(dst, time.Now(), fi.ModTime())
	return nil
}

// Hash 实现 vfs.Hasher：本机读取计算。
func (s *Storage) Hash(ctx context.Context, p string, algo string) (string, error) {
	var h hash.Hash
	switch algo {
	case vfs.HashMD5:
		h = md5.New()
	case vfs.HashSHA1:
		h = sha1.New()
	case vfs.HashSHA256:
		h = sha256.New()
	default:
		return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "不支持的哈希算法 %s", algo)
	}
	rc, err := s.Open(ctx, p, vfs.ReadOptions{Length: -1})
	if err != nil {
		return "", err
	}
	defer rc.Close()
	if _, err := io.CopyBuffer(h, rc, make([]byte, 1<<20)); err != nil {
		return "", mapErr("hash", p, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Test 实现 vfs.Tester。
func (s *Storage) Test(ctx context.Context) error {
	root, err := s.getRoot()
	if err != nil {
		return err
	}
	f, err := root.Open(".")
	if err != nil {
		return mapErr("test", "/", err)
	}
	defer f.Close()
	if _, err := f.ReadDir(1); err != nil && err != io.EOF {
		return mapErr("test", "/", err)
	}
	return nil
}
