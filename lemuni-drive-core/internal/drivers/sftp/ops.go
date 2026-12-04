package sftp

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"sort"
	"strings"
	"syscall"

	"github.com/pkg/sftp"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// SFTP 状态码（draft-ietf-secsh-filexfer，v3 只用到 0-8，部分服务端会返回更高版本的码）。
const (
	fxFailure          = 4
	fxOpUnsupported    = 8
	fxFileExists       = 11
	fxWriteProtect     = 12
	fxNoSpace          = 14
	fxQuotaExceeded    = 15
	fxDirNotEmpty      = 18
	fxNotADirectory    = 19
	fxInvalidFilename  = 20
	fxFileIsADirectory = 24
)

// isConnErr 判断错误是否意味着连接已断开（需要重连）。
func isConnErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sftp.ErrSSHFxConnectionLost) || errors.Is(err, sftp.ErrSSHFxNoConnection) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne)
}

// mapErr 把 SFTP 错误归类到 vfs.Err*。
func mapErr(op, p string, err error) error {
	if err == nil {
		return nil
	}
	var ve *vfs.Error
	if errors.As(err, &ve) {
		return err
	}
	e := &vfs.Error{Op: op, Path: p, Err: err}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		e.Kind, e.Message = vfs.ErrNotExist, "文件或目录不存在"
	case errors.Is(err, fs.ErrPermission):
		e.Kind, e.Message = vfs.ErrPermission, "没有权限"
	case errors.Is(err, fs.ErrExist):
		e.Kind, e.Message = vfs.ErrExist, "目标已存在"
	case errors.Is(err, syscall.ENOTDIR):
		e.Kind, e.Message = vfs.ErrNotDir, "路径中有一段不是目录"
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		e.Kind, e.Message = vfs.ErrUnavailable, "操作已取消或超时"
	case isConnErr(err):
		e.Kind, e.Message = vfs.ErrUnavailable, "与 SFTP 服务器的连接断开"
	}
	var se *sftp.StatusError
	if e.Kind == nil && errors.As(err, &se) {
		switch se.Code {
		case fxOpUnsupported:
			e.Kind, e.Message = vfs.ErrNotSupported, "服务器不支持此操作"
		case fxFileExists:
			e.Kind, e.Message = vfs.ErrExist, "目标已存在"
		case fxWriteProtect:
			e.Kind, e.Message = vfs.ErrPermission, "文件系统只读"
		case fxNoSpace, fxQuotaExceeded:
			e.Kind, e.Message = vfs.ErrQuotaExceeded, "服务器空间不足或超出配额"
		case fxDirNotEmpty:
			e.Kind, e.Message = vfs.ErrNotEmpty, "目录不为空"
		case fxNotADirectory:
			e.Kind, e.Message = vfs.ErrNotDir, "不是目录"
		case fxInvalidFilename:
			e.Kind, e.Message = vfs.ErrInvalidPath, "服务器不接受这个文件名"
		case fxFileIsADirectory:
			e.Kind, e.Message = vfs.ErrIsDir, "目标是目录"
		case fxFailure:
			// v3 服务端用 Failure 表示大多数失败（已存在、空间不足、权限等），无法进一步区分。
			e.Message = "SFTP 服务器拒绝了此操作"
		}
	}
	if e.Message == "" {
		e.Message = "SFTP 操作失败"
	}
	return e
}

// with 取连接执行 f；连接已断开时（retry 为 true）重连后再试一次。
func (s *Storage) with(ctx context.Context, retry bool, f func(c *conn) error) error {
	for attempt := 0; ; attempt++ {
		c, err := s.get(ctx)
		if err != nil {
			return err
		}
		err = f(c)
		if err != nil && isConnErr(err) && ctx.Err() == nil {
			c.close()
			if retry && attempt == 0 {
				continue
			}
		}
		return err
	}
}

func entryOf(p string, fi fs.FileInfo) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: fi.IsDir(), ModTime: fi.ModTime()}
	if !fi.IsDir() {
		e.Size = fi.Size()
	}
	return e
}

// List 实现 vfs.Storage。SFTP 读目录一次取回全部，在本地按名字分页（游标为上一页最后一个名字）。
func (s *Storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	var pg vfs.ListPage
	err := s.with(ctx, true, func(c *conn) error {
		pg = vfs.ListPage{}
		full := s.abs(dir)
		fis, err := c.sc.ReadDirContext(ctx, full)
		if err != nil {
			if !isConnErr(err) {
				if fi, serr := c.sc.Stat(full); serr == nil && !fi.IsDir() {
					return vfs.Wrap("list", dir, vfs.ErrNotDir, nil)
				}
			}
			return err
		}
		sort.Slice(fis, func(i, j int) bool { return fis[i].Name() < fis[j].Name() })
		for _, fi := range fis {
			name := fi.Name()
			if name == "." || name == ".." || strings.HasPrefix(name, tmpPrefix) {
				continue
			}
			if opt.Cursor != "" && name <= opt.Cursor {
				continue
			}
			if vfs.ValidName(name) != nil {
				continue // 服务器上含反斜杠、控制字符等无法表示的名字
			}
			if opt.Limit > 0 && len(pg.Entries) >= opt.Limit {
				pg.Next = pg.Entries[len(pg.Entries)-1].Name
				break
			}
			cp := vfs.Join(dir, name)
			if fi.Mode()&fs.ModeSymlink != 0 {
				ti, err := c.sc.Stat(path.Join(full, name))
				if err != nil {
					continue // 失效的符号链接
				}
				fi = ti
			}
			if !fi.IsDir() && !fi.Mode().IsRegular() {
				continue
			}
			pg.Entries = append(pg.Entries, entryOf(cp, fi))
		}
		return nil
	})
	if err != nil {
		return vfs.ListPage{}, mapErr("list", dir, err)
	}
	return pg, nil
}

// Stat 实现 vfs.Storage。
func (s *Storage) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	var fi fs.FileInfo
	err := s.with(ctx, true, func(c *conn) (err error) {
		fi, err = c.sc.Stat(s.abs(p))
		return err
	})
	if err != nil {
		return vfs.Entry{}, mapErr("stat", p, err)
	}
	if p == "/" && !fi.IsDir() {
		return vfs.Entry{}, vfs.Errorf("stat", p, vfs.ErrInvalidConfig, "根目录不是目录")
	}
	return entryOf(p, fi), nil
}

// Open 实现 vfs.Storage。
func (s *Storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	if opt.Offset < 0 {
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidPath, "读取起点不能为负")
	}
	var f *sftp.File
	err := s.with(ctx, true, func(c *conn) error {
		full := s.abs(p)
		fi, err := c.sc.Stat(full)
		if err != nil {
			return err
		}
		if fi.IsDir() {
			return vfs.Wrap("open", p, vfs.ErrIsDir, nil)
		}
		f, err = c.sc.Open(full)
		if err != nil {
			return err
		}
		if opt.Offset > 0 {
			if _, err := f.Seek(opt.Offset, io.SeekStart); err != nil {
				f.Close()
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, mapErr("open", p, err)
	}
	var rd io.Reader = f
	if opt.Length >= 0 {
		rd = io.LimitReader(f, opt.Length)
	}
	return &ctxReader{ctx: ctx, r: rd, c: f}, nil
}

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
				return n, &writeErr{err}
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
			return n, &sourceErr{rerr}
		}
	}
	if size >= 0 && n != size {
		return n, vfs.Errorf("put", "", vfs.ErrSizeMismatch, "数据长度 %d 与声明的 %d 不符", n, size)
	}
	return n, nil
}

type writeErr struct{ err error }

func (e *writeErr) Error() string { return e.err.Error() }
func (e *writeErr) Unwrap() error { return e.err }

type sourceErr struct{ err error }

func (e *sourceErr) Error() string { return "读取源数据失败: " + e.err.Error() }
func (e *sourceErr) Unwrap() error { return e.err }

// Put 实现 vfs.Storage：写同目录临时文件，完整写完再改名。
func (s *Storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrIsDir, nil)
	}
	c, err := s.get(ctx)
	if err != nil {
		return vfs.Entry{}, err
	}
	sc := c.sc
	full := s.abs(p)
	if fi, err := sc.Stat(full); err == nil {
		if fi.IsDir() {
			return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrIsDir, nil)
		}
		if !opt.Overwrite {
			return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrExist, nil)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		if isConnErr(err) {
			c.close()
		}
		return vfs.Entry{}, mapErr("put", p, err)
	}
	if err := mkdirAll(sc, path.Dir(full)); err != nil {
		return vfs.Entry{}, mkdirErr("put", vfs.Dir(p), err)
	}
	tmp := path.Join(path.Dir(full), tmpPrefix+randHex())
	f, err := sc.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return vfs.Entry{}, mapErr("put", p, err)
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			s.removeTmp(c, tmp)
		}
	}()
	if _, err := copyData(ctx, f, r, opt.Size, opt.Progress); err != nil {
		var ve *vfs.Error
		if errors.As(err, &ve) {
			ve.Path = p
			return vfs.Entry{}, ve
		}
		var se *sourceErr
		if errors.As(err, &se) {
			return vfs.Entry{}, &vfs.Error{Op: "put", Path: p, Kind: vfs.ErrUnavailable, Message: "读取源数据失败", Err: se.err}
		}
		return vfs.Entry{}, mapErr("put", p, err)
	}
	if err := f.Close(); err != nil {
		return vfs.Entry{}, mapErr("put", p, err)
	}
	if !opt.ModTime.IsZero() {
		_ = sc.Chtimes(tmp, opt.ModTime, opt.ModTime)
	}
	if err := place(c, tmp, full, opt.Overwrite); err != nil {
		return vfs.Entry{}, mapErr("put", p, err)
	}
	ok = true
	fi, err := sc.Stat(full)
	if err != nil {
		return vfs.Entry{}, mapErr("put", p, err)
	}
	return entryOf(p, fi), nil
}

// removeTmp 删除失败留下的临时文件；当前连接已断开时换一条连接再删。
func (s *Storage) removeTmp(c *conn, tmp string) {
	if err := c.sc.Remove(tmp); err == nil || errors.Is(err, fs.ErrNotExist) {
		return
	} else if isConnErr(err) {
		c.close()
		ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
		defer cancel()
		if c2, err := s.get(ctx); err == nil {
			if err := c2.sc.Remove(tmp); err == nil || errors.Is(err, fs.ErrNotExist) {
				return
			}
		}
	}
	if s.log != nil {
		s.log.Warn("SFTP 临时文件清理失败", "path", tmp)
	}
}

// place 把临时文件改名为目标。
//   - 不覆盖：SSH_FXP_RENAME 在目标存在时失败（OpenSSH 用 link + unlink 实现，是原子的）；
//   - 覆盖：优先 posix-rename@openssh.com（原子覆盖）；不支持时把旧文件挪到旁边、改名成功后再删除。
func place(c *conn, tmp, full string, overwrite bool) error {
	sc := c.sc
	if !overwrite {
		if err := sc.Rename(tmp, full); err != nil {
			if _, serr := sc.Lstat(full); serr == nil {
				return fs.ErrExist
			}
			return err
		}
		return nil
	}
	if c.posix {
		return sc.PosixRename(tmp, full)
	}
	return replaceAside(sc, tmp, full)
}

// replaceAside 在不支持 posix-rename 的服务器上实现「覆盖」：失败时还原旧目标，不丢数据。
func replaceAside(sc *sftp.Client, src, dst string) error {
	if _, err := sc.Lstat(dst); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return sc.Rename(src, dst)
		}
		return err
	}
	aside := path.Join(path.Dir(dst), tmpPrefix+randHex())
	if err := sc.Rename(dst, aside); err != nil {
		return err
	}
	if err := sc.Rename(src, dst); err != nil {
		_ = sc.Rename(aside, dst)
		return err
	}
	_ = sc.RemoveAll(aside)
	return nil
}

func mkdirAll(sc *sftp.Client, full string) error {
	return sc.MkdirAll(full)
}

func mkdirErr(op, p string, err error) error {
	if errors.Is(err, syscall.ENOTDIR) {
		return vfs.Errorf(op, p, vfs.ErrExist, "路径上已有同名文件")
	}
	var se *sftp.StatusError
	if errors.As(err, &se) && se.Code == fxNotADirectory {
		return vfs.Errorf(op, p, vfs.ErrExist, "路径上已有同名文件")
	}
	return mapErr(op, p, err)
}

// Mkdir 实现 vfs.Storage。
func (s *Storage) Mkdir(ctx context.Context, p string) error {
	err := s.with(ctx, true, func(c *conn) error {
		full := s.abs(p)
		if fi, err := c.sc.Stat(full); err == nil {
			if fi.IsDir() {
				return nil
			}
			return vfs.Errorf("mkdir", p, vfs.ErrExist, "已有同名文件")
		}
		err := mkdirAll(c.sc, full)
		if err != nil && !isConnErr(err) {
			// 父路径上有文件时 MkdirAll 可能返回笼统的 Failure，再查一次
			for d := vfs.Dir(p); ; d = vfs.Dir(d) {
				if fi, serr := c.sc.Stat(s.abs(d)); serr == nil {
					if !fi.IsDir() {
						return vfs.Errorf("mkdir", p, vfs.ErrExist, "路径上已有同名文件")
					}
					break
				}
				if d == "/" {
					break
				}
			}
		}
		return err
	})
	if err != nil {
		return mkdirErr("mkdir", p, err)
	}
	return nil
}

// Remove 实现 vfs.Storage。符号链接只删除链接本身。
func (s *Storage) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	err := s.with(ctx, true, func(c *conn) error {
		full := s.abs(p)
		fi, err := c.sc.Lstat(full)
		if err != nil {
			return err
		}
		if fi.IsDir() {
			return c.sc.RemoveAll(full)
		}
		return c.sc.Remove(full)
	})
	if err != nil {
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
	err := s.with(ctx, true, func(c *conn) error {
		sc := c.sc
		sfull, dfull := s.abs(src), s.abs(dst)
		sfi, err := sc.Lstat(sfull)
		if err != nil {
			return err
		}
		if src == dst {
			return nil
		}
		if err := mkdirAll(sc, path.Dir(dfull)); err != nil {
			return mkdirErr("move", vfs.Dir(dst), err)
		}
		dfi, err := sc.Lstat(dfull)
		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return err
		case err != nil:
			return sc.Rename(sfull, dfull)
		case strings.EqualFold(src, dst):
			// 大小写不敏感的服务器上只改大小写：目标就是源本身
			return sc.Rename(sfull, dfull)
		case !overwrite:
			return vfs.Wrap("move", dst, vfs.ErrExist, nil)
		case c.posix && !sfi.IsDir() && !dfi.IsDir():
			return sc.PosixRename(sfull, dfull)
		default:
			return replaceAside(sc, sfull, dfull)
		}
	})
	if err != nil {
		return vfs.Entry{}, mapErr("move", src, err)
	}
	return s.Stat(ctx, dst)
}

// Quota 实现 vfs.Quotaer（statvfs@openssh.com 扩展）。
func (s *Storage) Quota(ctx context.Context) (vfs.Quota, error) {
	var q vfs.Quota
	err := s.with(ctx, true, func(c *conn) error {
		if !c.statvfs {
			return vfs.Errorf("quota", "/", vfs.ErrNotSupported, "服务器不支持查询容量")
		}
		st, err := c.sc.StatVFS(s.abs("/"))
		if err != nil {
			// 声明了 statvfs@openssh.com 却笼统地回 SSH_FX_FAILURE：服务器所在的系统或文件系统给不出容量
			// （例如 Windows 上的服务端），按不支持处理，不当成拒绝访问
			var se *sftp.StatusError
			if errors.As(err, &se) && se.Code == fxFailure {
				return vfs.Errorf("quota", "/", vfs.ErrNotSupported, "服务器无法查询容量")
			}
			return err
		}
		bs := st.Frsize
		if bs == 0 {
			bs = st.Bsize
		}
		q = vfs.Quota{
			Total: int64(st.Blocks * bs),
			Used:  int64((st.Blocks - st.Bfree) * bs),
			Free:  int64(st.Bavail * bs),
			Trash: -1,
		}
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
