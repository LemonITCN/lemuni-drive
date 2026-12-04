package smb

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/cloudsoda/go-smb2"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func entryOf(p string, fi fs.FileInfo) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: fi.IsDir(), ModTime: fi.ModTime()}
	if !fi.IsDir() {
		e.Size = fi.Size()
	}
	return e
}

// List 实现 vfs.Storage。SMB 读目录一次取回全部，在本地按名字分页（游标为上一页最后一个名字）。
func (s *Storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	var pg vfs.ListPage
	err := s.with(ctx, true, func(fsys *smb2.Share) error {
		pg = vfs.ListPage{}
		name := s.name(dir)
		fis, err := fsys.ReadDir(name)
		if err != nil {
			if !isConnErr(err) {
				if fi, serr := fsys.Stat(name); serr == nil && !fi.IsDir() {
					return vfs.Errorf("list", dir, vfs.ErrNotDir, "不是目录")
				}
			}
			return err
		}
		sort.Slice(fis, func(i, j int) bool { return fis[i].Name() < fis[j].Name() })
		for _, fi := range fis {
			n := fi.Name()
			if n == "" || n == "." || n == ".." || strings.HasPrefix(n, tmpPrefix) || vfs.ValidName(n) != nil {
				continue
			}
			if !fi.IsDir() && !fi.Mode().IsRegular() {
				continue // 符号链接等重解析点
			}
			if opt.Cursor != "" && n <= opt.Cursor {
				continue
			}
			if opt.Limit > 0 && len(pg.Entries) >= opt.Limit {
				pg.Next = pg.Entries[len(pg.Entries)-1].Name
				break
			}
			pg.Entries = append(pg.Entries, entryOf(vfs.Join(dir, n), fi))
		}
		return nil
	})
	if err != nil {
		return vfs.ListPage{}, mapErr("list", dir, err)
	}
	if pg.Entries == nil {
		pg.Entries = []vfs.Entry{}
	}
	return pg, nil
}

// Stat 实现 vfs.Storage。
func (s *Storage) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	var fi fs.FileInfo
	err := s.with(ctx, true, func(fsys *smb2.Share) (err error) {
		fi, err = fsys.Stat(s.name(p))
		return err
	})
	if err != nil {
		return vfs.Entry{}, mapErr("stat", p, err)
	}
	if p == "/" {
		if !fi.IsDir() {
			return vfs.Entry{}, vfs.Errorf("stat", p, vfs.ErrInvalidConfig, "根目录不是目录")
		}
		return vfs.Entry{Path: "/", Name: "/", IsDir: true, ModTime: fi.ModTime()}, nil
	}
	return entryOf(p, fi), nil
}

// fileReader 在读到 EOF 时核对字节数，并在关闭时关闭远端文件。
type fileReader struct {
	f    *smb2.File
	r    io.Reader
	want int64
	got  int64
	p    string
}

func (r *fileReader) Read(b []byte) (int, error) {
	n, err := r.r.Read(b)
	r.got += int64(n)
	if err == io.EOF && r.want >= 0 && r.got < r.want {
		return n, vfs.Errorf("open", r.p, vfs.ErrUnavailable, "读取中断：应读 %d 字节，实际 %d 字节", r.want, r.got)
	}
	if err != nil && err != io.EOF {
		return n, mapErr("open", r.p, err)
	}
	return n, err
}

func (r *fileReader) Close() error { return r.f.Close() }

// Open 实现 vfs.Storage。
func (s *Storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	if opt.Offset < 0 {
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidPath, "读取起点不能为负")
	}
	var rc io.ReadCloser
	err := s.with(ctx, true, func(fsys *smb2.Share) error {
		f, err := fsys.Open(s.name(p))
		if err != nil {
			return err
		}
		fi, err := f.Stat()
		if err != nil {
			f.Close()
			return err
		}
		if fi.IsDir() {
			f.Close()
			return vfs.Errorf("open", p, vfs.ErrIsDir, "是目录")
		}
		want := max(fi.Size()-opt.Offset, 0)
		if opt.Length >= 0 && opt.Length < want {
			want = opt.Length
		}
		if opt.Offset > 0 {
			if _, err := f.Seek(opt.Offset, io.SeekStart); err != nil {
				f.Close()
				return err
			}
		}
		rc = &fileReader{f: f, r: io.LimitReader(f, want), want: want, p: p}
		return nil
	})
	if err != nil {
		return nil, mapErr("open", p, err)
	}
	return rc, nil
}

// srcReader 包装数据源：检查 ctx 与长度，记录数据源自己的错误（与连接错误区分），回调进度。
type srcReader struct {
	ctx      context.Context
	r        io.Reader
	size     int64
	n        int64
	err      error
	progress func(int64)
}

func (r *srcReader) Read(b []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	if err := r.ctx.Err(); err != nil {
		r.err = &vfs.Error{Op: "put", Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: err}
		return 0, r.err
	}
	k, err := r.r.Read(b)
	if k > 0 {
		r.n += int64(k)
		if r.size >= 0 && r.n > r.size {
			r.err = vfs.Errorf("put", "", vfs.ErrSizeMismatch, "数据比声明的长度 %d 多", r.size)
			return 0, r.err
		}
		if r.progress != nil {
			r.progress(r.n)
		}
	}
	if err == io.EOF {
		if r.size >= 0 && r.n != r.size {
			r.err = vfs.Errorf("put", "", vfs.ErrSizeMismatch, "数据长度 %d 与声明的 %d 不符", r.n, r.size)
			return k, r.err
		}
		return k, io.EOF
	}
	if err != nil {
		r.err = &vfs.Error{Op: "put", Kind: vfs.ErrUnavailable, Message: "读取源数据失败", Err: err}
		return k, r.err
	}
	return k, nil
}

// mkdirAll 建目录（含父目录）；路径上有同名文件时返回 ErrExist。
func mkdirAll(fsys *smb2.Share, name string) error {
	if name == "" {
		return nil
	}
	err := fsys.MkdirAll(name, 0o755)
	if err == nil {
		return nil
	}
	if isConnErr(err) {
		return err
	}
	// 父路径上有文件时 MkdirAll 返回 ENOTDIR 或笼统的错误：逐级确认
	for d := name; d != "." && d != "" && d != "/"; d = path.Dir(d) {
		if fi, serr := fsys.Stat(d); serr == nil {
			if !fi.IsDir() {
				return vfs.Errorf("mkdir", "", vfs.ErrExist, "路径上已有同名文件")
			}
			break
		}
	}
	return err
}

// Put 实现 vfs.Storage：写同目录临时文件，核对大小后改名。
func (s *Storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrIsDir, "是目录")
	}
	final := s.name(p)
	dir := path.Dir(final)
	if dir == "." {
		dir = ""
	}
	tmp := tmpPrefix + randHex()
	if dir != "" {
		tmp = dir + "/" + tmp
	}
	var out fs.FileInfo
	err := s.with(ctx, false, func(fsys *smb2.Share) error {
		if fi, err := fsys.Stat(final); err == nil {
			if fi.IsDir() {
				return vfs.Errorf("put", p, vfs.ErrIsDir, "已有同名目录")
			}
			if !opt.Overwrite {
				return vfs.Errorf("put", p, vfs.ErrExist, "文件已存在")
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := mkdirAll(fsys, dir); err != nil {
			return err
		}
		f, err := fsys.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		ok := false
		defer func() {
			if !ok {
				if cerr := f.Close(); cerr != nil || ctx.Err() != nil {
					// 关不掉文件（ctx 已取消或连接出错）：断开连接让服务器释放句柄，否则删不掉临时文件
					s.drop(s.current())
				}
				s.removeQuiet(ctx, tmp)
			}
		}()
		src := &srcReader{ctx: ctx, r: r, size: opt.Size, progress: opt.Progress}
		n, err := f.ReadFrom(src)
		if src.err != nil {
			return src.err
		}
		if err != nil {
			return err
		}
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if st.Size() != n {
			return vfs.Errorf("put", p, vfs.ErrUnavailable, "服务器上的文件大小 %d 与实际写入的 %d 不一致", st.Size(), n)
		}
		if err := f.Close(); err != nil {
			return err
		}
		if !opt.ModTime.IsZero() {
			_ = fsys.Chtimes(tmp, opt.ModTime, opt.ModTime)
		}
		// go-smb2 的改名带 ReplaceIfExists，会覆盖已存在的文件（不覆盖时上面已经检查过）
		if err := fsys.Rename(tmp, final); err != nil {
			if !errors.Is(err, fs.ErrExist) && !errors.Is(err, fs.ErrPermission) {
				return err
			}
			// 个别服务器不支持替换：先删再改名（中间有短暂空档，但不会出现半个文件）
			if rerr := fsys.Remove(final); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
				return err
			}
			if err := fsys.Rename(tmp, final); err != nil {
				return err
			}
		}
		ok = true
		out, err = fsys.Stat(final)
		return err
	})
	if err != nil {
		return vfs.Entry{}, mapErr("put", p, err)
	}
	return entryOf(p, out), nil
}

func (s *Storage) current() *smb2.Share {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fs
}

// removeQuiet 用独立的短超时上下文删除临时文件（连接断了就重连，尽力而为）。
func (s *Storage) removeQuiet(ctx context.Context, name string) {
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	err := s.with(c, true, func(fsys *smb2.Share) error {
		if err := fsys.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
	if err != nil && s.log != nil {
		s.log.Warn("SMB 临时文件清理失败", "path", name)
	}
}

// Mkdir 实现 vfs.Storage。
func (s *Storage) Mkdir(ctx context.Context, p string) error {
	if p == "/" {
		return nil
	}
	err := s.with(ctx, true, func(fsys *smb2.Share) error {
		name := s.name(p)
		if fi, err := fsys.Stat(name); err == nil {
			if fi.IsDir() {
				return nil
			}
			return vfs.Errorf("mkdir", p, vfs.ErrExist, "已有同名文件")
		}
		return mkdirAll(fsys, name)
	})
	return mapErr("mkdir", p, err)
}

// Remove 实现 vfs.Storage（目录递归删除）。
func (s *Storage) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	err := s.with(ctx, true, func(fsys *smb2.Share) error {
		name := s.name(p)
		fi, err := fsys.Lstat(name)
		if err != nil {
			return err
		}
		if fi.IsDir() {
			return fsys.RemoveAll(name)
		}
		return fsys.Remove(name)
	})
	return mapErr("remove", p, err)
}

// Move 实现 vfs.Mover。
func (s *Storage) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf("move", src, vfs.ErrInvalidPath, "不能移动存储根目录")
	}
	if dst != src && vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf("move", dst, vfs.ErrInvalidPath, "不能把目录移动到自身之下")
	}
	err := s.with(ctx, false, func(fsys *smb2.Share) error {
		sn, dn := s.name(src), s.name(dst)
		if _, err := fsys.Lstat(sn); err != nil {
			return err
		}
		if src == dst {
			return nil
		}
		if err := mkdirAll(fsys, path.Dir(dn)); err != nil && path.Dir(dn) != "." {
			return err
		}
		dfi, err := fsys.Lstat(dn)
		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return err
		case err != nil, strings.EqualFold(src, dst):
			// 目标不存在，或只改大小写（不区分大小写的服务器上目标就是源本身）
			return fsys.Rename(sn, dn)
		case !overwrite:
			return vfs.Errorf("move", dst, vfs.ErrExist, "目标已存在")
		}
		// 覆盖：把旧目标挪到旁边，改名成功后再删除；失败时还原（替换目录时 SMB 不允许直接覆盖）
		aside := path.Join(path.Dir(dn), tmpPrefix+randHex())
		if err := fsys.Rename(dn, aside); err != nil {
			return err
		}
		if err := fsys.Rename(sn, dn); err != nil {
			_ = fsys.Rename(aside, dn)
			return err
		}
		if dfi.IsDir() {
			_ = fsys.RemoveAll(aside)
		} else {
			_ = fsys.Remove(aside)
		}
		return nil
	})
	if err != nil {
		return vfs.Entry{}, mapErr("move", src, err)
	}
	return s.Stat(ctx, dst)
}

// copyFile 复制一个文件：先写临时名再改名；同一共享内由 go-smb2 走服务端复制。
func (s *Storage) copyFile(ctx context.Context, fsys *smb2.Share, sn, dn string) error {
	in, err := fsys.Open(sn)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := path.Join(path.Dir(dn), tmpPrefix+randHex())
	if path.Dir(dn) == "." {
		tmp = tmpPrefix + randHex()
	}
	// 服务端复制（SRV_COPYCHUNK）要求目标句柄也有读权限
	out, err := fsys.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = out.Close()
			s.removeQuiet(ctx, tmp)
		}
	}()
	if _, err := out.ReadFrom(in); err != nil {
		if isConnErr(err) || ctx.Err() != nil {
			return err
		}
		// 服务器拒绝服务端复制：从头经本机读写一遍
		if _, err := in.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := out.Truncate(0); err != nil {
			return err
		}
		if _, err := out.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.Copy(struct{ io.Writer }{out}, struct{ io.Reader }{in}); err != nil {
			return err
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	if fi, err := in.Stat(); err == nil {
		_ = fsys.Chtimes(tmp, fi.ModTime(), fi.ModTime())
	}
	if err := fsys.Rename(tmp, dn); err != nil {
		return err
	}
	ok = true
	return nil
}

func (s *Storage) copyTree(ctx context.Context, fsys *smb2.Share, sn, dn string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fi, err := fsys.Stat(sn)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return s.copyFile(ctx, fsys, sn, dn)
	}
	if err := mkdirAll(fsys, dn); err != nil {
		return err
	}
	fis, err := fsys.ReadDir(sn)
	if err != nil {
		return err
	}
	for _, c := range fis {
		n := c.Name()
		if n == "." || n == ".." || strings.HasPrefix(n, tmpPrefix) || (!c.IsDir() && !c.Mode().IsRegular()) {
			continue
		}
		if err := s.copyTree(ctx, fsys, sn+"/"+n, dn+"/"+n); err != nil {
			return err
		}
	}
	return nil
}

// Copy 实现 vfs.Copier。
func (s *Storage) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf("copy", src, vfs.ErrInvalidPath, "不能复制存储根目录")
	}
	if vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf("copy", dst, vfs.ErrInvalidPath, "不能把目录复制到自身之下")
	}
	err := s.with(ctx, false, func(fsys *smb2.Share) error {
		sn, dn := s.name(src), s.name(dst)
		if _, err := fsys.Stat(sn); err != nil {
			return err
		}
		if dfi, err := fsys.Stat(dn); err == nil {
			if !overwrite {
				return vfs.Errorf("copy", dst, vfs.ErrExist, "目标已存在")
			}
			if dfi.IsDir() {
				if err := fsys.RemoveAll(dn); err != nil {
					return err
				}
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if d := path.Dir(dn); d != "." {
			if err := mkdirAll(fsys, d); err != nil {
				return err
			}
		}
		return s.copyTree(ctx, fsys, sn, dn)
	})
	if err != nil {
		return vfs.Entry{}, mapErr("copy", src, err)
	}
	return s.Stat(ctx, dst)
}

// Quota 实现 vfs.Quotaer。
func (s *Storage) Quota(ctx context.Context) (vfs.Quota, error) {
	var q vfs.Quota
	err := s.with(ctx, true, func(fsys *smb2.Share) error {
		st, err := fsys.Statfs(s.name("/"))
		if err != nil {
			return err
		}
		bs := st.BlockSize()
		q = vfs.Quota{
			Total: int64(st.TotalBlockCount() * bs),
			Free:  int64(st.AvailableBlockCount() * bs),
			Trash: -1,
		}
		q.Used = q.Total - int64(st.FreeBlockCount()*bs)
		return nil
	})
	if err != nil {
		return vfs.Quota{}, mapErr("quota", "/", err)
	}
	return q, nil
}

// Test 实现 vfs.Tester。
func (s *Storage) Test(ctx context.Context) error {
	e, err := s.Stat(ctx, "/")
	if err != nil {
		return err
	}
	if !e.IsDir {
		return vfs.Errorf("test", "/", vfs.ErrInvalidConfig, "根目录不是目录")
	}
	return nil
}
