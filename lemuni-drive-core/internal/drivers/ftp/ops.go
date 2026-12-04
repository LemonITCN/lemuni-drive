package ftp

import (
	"context"
	"errors"
	"io"
	"net/textproto"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jlaffaye/ftp"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func ftpCode(err error) int {
	var te *textproto.Error
	if errors.As(err, &te) {
		return te.Code
	}
	return 0
}

// notFoundCode 判断是不是「文件不存在 / 不可用」一类的永久错误（550、450）。
func notFoundCode(err error) bool {
	c := ftpCode(err)
	return c == ftp.StatusFileUnavailable || c == ftp.StatusFileActionIgnored
}

// unsupportedCode 判断是不是「命令不支持」。
func unsupportedCode(c int) bool {
	return c == ftp.StatusNotImplemented || c == ftp.StatusCommandNotImplemented || c == ftp.StatusBadCommand ||
		c == ftp.StatusBadArguments || c == ftp.StatusNotImplementedParameter
}

// mapErr 把 FTP 错误归类到 vfs.Err*。
func mapErr(op, p string, err error) error {
	if err == nil {
		return nil
	}
	var ve *vfs.Error
	if errors.As(err, &ve) {
		if ve.Path == "" && ve.Op != "connect" {
			ve.Path = p
		}
		return err
	}
	e := &vfs.Error{Op: op, Path: p, Err: err}
	var te *textproto.Error
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		e.Kind, e.Message = vfs.ErrUnavailable, "操作已取消或超时"
	case errors.As(err, &te):
		switch te.Code {
		case ftp.StatusNotLoggedIn:
			e.Kind, e.Message = vfs.ErrAuthExpired, "登录已失效，请检查用户名和密码"
		case ftp.StatusNotAvailable:
			e.Kind, e.Message = vfs.ErrUnavailable, "服务器暂时不可用（421）"
		case ftp.StatusExceededStorage, 452:
			e.Kind, e.Message = vfs.ErrQuotaExceeded, "服务器空间不足或超出配额"
		case ftp.StatusFileUnavailable, ftp.StatusFileActionIgnored:
			e.Kind, e.Message = vfs.ErrPermission, "服务器拒绝了此操作（550）："+clip(te.Msg)
		case ftp.StatusBadFileName:
			e.Kind, e.Message = vfs.ErrPermission, "服务器不接受这个文件名或没有写权限（553）"
		default:
			if unsupportedCode(te.Code) {
				e.Kind, e.Message = vfs.ErrNotSupported, "服务器不支持此操作"
			} else {
				e.Kind = vfs.ErrUnavailable
				e.Message = "FTP 服务器返回 " + clip(te.Error())
			}
		}
	case isConnErr(err):
		e.Kind, e.Message = vfs.ErrUnavailable, "与 FTP 服务器的连接断开"
	default:
		e.Kind, e.Message = vfs.ErrUnavailable, "FTP 操作失败"
	}
	return e
}

// info 是一个路径的查询结果。
type info struct {
	isDir bool
	size  int64
	mtime time.Time
}

var errNotExist = errors.New("not exist")

// stat 查询单个路径（绝对路径）；不存在返回 errNotExist。
func (s *Storage) stat(fc *conn, full string) (info, error) {
	s.mu.Lock()
	noMLST := s.noMLST
	s.mu.Unlock()
	if !noMLST {
		e, err := fc.sc.GetEntry(full)
		if err == nil {
			if e.Type == ftp.EntryTypeFolder {
				return info{isDir: true, mtime: e.Time}, nil
			}
			if e.Type == ftp.EntryTypeFile {
				return info{size: int64(e.Size), mtime: e.Time}, nil
			}
			// 符号链接等：退回 CWD / SIZE 判断
		} else {
			switch c := ftpCode(err); {
			case c == ftp.StatusFileUnavailable || c == ftp.StatusFileActionIgnored:
				return info{}, errNotExist
			case unsupportedCode(c):
				s.mu.Lock()
				s.noMLST = true
				s.mu.Unlock()
			case c == 0 && !isConnErr(err):
				// MLST 的回复格式不标准，库解析不了：这次退回 CWD / SIZE
			default:
				return info{}, err
			}
		}
	}
	if err := fc.sc.ChangeDir(full); err == nil {
		return info{isDir: true}, nil
	} else if isConnErr(err) {
		return info{}, err
	}
	n, err := fc.sc.FileSize(full)
	if err != nil {
		if notFoundCode(err) {
			return info{}, errNotExist
		}
		return info{}, err
	}
	in := info{size: n}
	if fc.sc.IsGetTimeSupported() {
		in.mtime, _ = fc.sc.GetTime(full)
	}
	return in, nil
}

func entryOf(p string, in info) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: in.isDir, ModTime: in.mtime}
	if !in.isDir {
		e.Size = in.size
	}
	if p == "/" {
		e.Name = "/"
	}
	return e
}

// listDir 列出绝对路径目录的直接子项（先 CWD 再不带参数列出：LIST 的参数在很多服务器上会被当成 ls 选项，
// 带空格的路径不可靠）。目录不存在返回 errNotExist。
func (s *Storage) listDir(fc *conn, full string) ([]*ftp.Entry, error) {
	if err := fc.sc.ChangeDir(full); err != nil {
		if notFoundCode(err) {
			return nil, errNotExist
		}
		return nil, err
	}
	ents, err := fc.sc.List("")
	if err != nil {
		if notFoundCode(err) {
			return nil, errNotExist
		}
		return nil, err
	}
	return ents, nil
}

// List 实现 vfs.Storage。FTP 一次取回整个目录，在本地按名字分页（游标为上一页最后一个名字）。
func (s *Storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	var pg vfs.ListPage
	err := s.with(ctx, true, func(fc *conn) error {
		pg = vfs.ListPage{}
		full := s.abs(dir)
		ents, err := s.listDir(fc, full)
		if errors.Is(err, errNotExist) {
			if in, serr := s.stat(fc, full); serr == nil && !in.isDir {
				return vfs.Errorf("list", dir, vfs.ErrNotDir, "不是目录")
			}
			return vfs.Errorf("list", dir, vfs.ErrNotExist, "目录不存在")
		}
		if err != nil {
			return err
		}
		sort.Slice(ents, func(i, j int) bool { return ents[i].Name < ents[j].Name })
		for _, e := range ents {
			name := e.Name
			// 部分服务器的 MLSD / LIST 返回完整路径
			if i := strings.LastIndexByte(name, '/'); i >= 0 {
				name = name[i+1:]
			}
			if name == "" || name == "." || name == ".." || strings.HasPrefix(name, tmpPrefix) || vfs.ValidName(name) != nil {
				continue
			}
			if e.Type != ftp.EntryTypeFile && e.Type != ftp.EntryTypeFolder {
				continue // 符号链接：目标未知，不展示
			}
			if opt.Cursor != "" && name <= opt.Cursor {
				continue
			}
			if opt.Limit > 0 && len(pg.Entries) >= opt.Limit {
				pg.Next = pg.Entries[len(pg.Entries)-1].Name
				break
			}
			pg.Entries = append(pg.Entries, entryOf(vfs.Join(dir, name), info{isDir: e.Type == ftp.EntryTypeFolder, size: int64(e.Size), mtime: e.Time}))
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
	var in info
	err := s.with(ctx, true, func(fc *conn) (err error) {
		full := s.abs(p)
		if p == "/" {
			if err := fc.sc.ChangeDir(full); err != nil {
				if notFoundCode(err) {
					return vfs.Errorf("stat", p, vfs.ErrNotExist, "根目录 %s 不存在", full)
				}
				return err
			}
			in = info{isDir: true}
			return nil
		}
		in, err = s.stat(fc, full)
		if errors.Is(err, errNotExist) {
			return vfs.Errorf("stat", p, vfs.ErrNotExist, "文件或目录不存在")
		}
		return err
	})
	if err != nil {
		return vfs.Entry{}, mapErr("stat", p, err)
	}
	return entryOf(p, in), nil
}

// reader 读取期间独占连接，Close 时结束数据连接并把连接放回池里。
type reader struct {
	s    *Storage
	fc   *conn
	resp *ftp.Response
	r    io.Reader
	stop func() bool
	want int64
	got  int64
	p    string
	once sync.Once
}

func (r *reader) Read(b []byte) (int, error) {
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

func (r *reader) Close() error {
	r.once.Do(func() {
		stopped := r.stop()
		partial := r.want >= 0 && r.got < r.want
		err := r.resp.Close()
		if !stopped || err != nil || partial {
			// 没读完就关闭时服务器会回 426，连接状态不可靠，直接作废
			r.fc.kill()
		}
		r.s.release(r.fc)
	})
	return nil
}

// Open 实现 vfs.Storage（REST + RETR 区间读取）。
func (s *Storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	if opt.Offset < 0 {
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidPath, "读取起点不能为负")
	}
	if p == "/" {
		return nil, vfs.Errorf("open", p, vfs.ErrIsDir, "是目录")
	}
	for attempt := 0; ; attempt++ {
		fc, err := s.get(ctx)
		if err != nil {
			return nil, err
		}
		stop := context.AfterFunc(ctx, fc.kill)
		full := s.abs(p)
		in, err := s.stat(fc, full)
		if err == nil && in.isDir {
			err = vfs.Errorf("open", p, vfs.ErrIsDir, "是目录")
		} else if errors.Is(err, errNotExist) {
			err = vfs.Errorf("open", p, vfs.ErrNotExist, "文件不存在")
		}
		want := int64(-1)
		if err == nil {
			want = max(in.size-opt.Offset, 0)
			if opt.Length >= 0 && opt.Length < want {
				want = opt.Length
			}
			if want == 0 {
				stop()
				s.release(fc)
				return io.NopCloser(strings.NewReader("")), nil
			}
		}
		var resp *ftp.Response
		if err == nil {
			if opt.Offset > 0 {
				resp, err = fc.sc.RetrFrom(full, uint64(opt.Offset))
			} else {
				resp, err = fc.sc.Retr(full)
			}
		}
		if err != nil {
			stopped := stop()
			if !stopped || ctx.Err() != nil {
				fc.kill()
				s.release(fc)
				return nil, &vfs.Error{Op: "open", Path: p, Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: ctx.Err()}
			}
			if isConnErr(err) {
				fc.kill()
				s.release(fc)
				if attempt == 0 {
					continue
				}
				return nil, mapErr("open", p, err)
			}
			s.release(fc)
			return nil, mapErr("open", p, err)
		}
		var rd io.Reader = resp
		if opt.Length >= 0 {
			rd = io.LimitReader(resp, opt.Length)
		}
		return &reader{s: s, fc: fc, resp: resp, r: rd, stop: stop, want: want, p: p}, nil
	}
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
		r.err = err
		return 0, err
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

// mkdirAll 逐级建目录（绝对路径，已存在的跳过；根目录不存在时也一并创建）。路径上有同名文件时返回 ErrExist。
func (s *Storage) mkdirAll(fc *conn, full string) error {
	if full == "/" || fc.sc.ChangeDir(full) == nil {
		return nil
	}
	if parent := path.Dir(full); parent != full {
		if err := s.mkdirAll(fc, parent); err != nil {
			return err
		}
	}
	err := fc.sc.MakeDir(full)
	if err == nil {
		return nil
	}
	if isConnErr(err) {
		return err
	}
	in, serr := s.stat(fc, full)
	switch {
	case serr == nil && in.isDir:
		return nil // 并发创建
	case serr == nil:
		return vfs.Errorf("mkdir", "", vfs.ErrExist, "路径上已有同名文件")
	}
	return err
}

// Put 实现 vfs.Storage：STOR 到同目录临时文件，核对大小后改名。
func (s *Storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrIsDir, "是目录")
	}
	var leftover string
	var out info
	err := s.with(ctx, false, func(fc *conn) error {
		final := s.abs(p)
		dir := path.Dir(final)
		if in, err := s.stat(fc, final); err == nil {
			if in.isDir {
				return vfs.Errorf("put", p, vfs.ErrIsDir, "已有同名目录")
			}
			if !opt.Overwrite {
				return vfs.Errorf("put", p, vfs.ErrExist, "文件已存在")
			}
		} else if !errors.Is(err, errNotExist) {
			return err
		}
		if err := s.mkdirAll(fc, dir); err != nil {
			return err
		}
		tmp := path.Join(dir, tmpPrefix+randHex())
		ok := false
		defer func() {
			if ok {
				return
			}
			if fc.isDead() || ctx.Err() != nil {
				leftover = tmp
			} else if err := fc.sc.Delete(tmp); err != nil && isConnErr(err) {
				fc.kill()
				leftover = tmp
			}
		}()
		src := &srcReader{ctx: ctx, r: r, size: opt.Size, progress: opt.Progress}
		err := fc.sc.Stor(tmp, src)
		if src.err != nil {
			// 数据源出错（长度不符、读取失败、取消）：库已经结束数据连接，临时文件在 defer 里删除。
			// 服务器可能还没处理完数据连接的关闭，连接状态不可靠，作废
			fc.kill()
			return src.err
		}
		if err != nil {
			return err
		}
		// 核对服务器上的大小（服务器不支持 SIZE 时跳过）
		if n, err := fc.sc.FileSize(tmp); err == nil && n != src.n {
			return vfs.Errorf("put", p, vfs.ErrUnavailable, "服务器上的文件大小 %d 与实际写入的 %d 不一致", n, src.n)
		} else if err != nil && isConnErr(err) {
			return err
		}
		if !opt.ModTime.IsZero() && fc.sc.IsSetTimeSupported() {
			_ = fc.sc.SetTime(tmp, opt.ModTime)
		}
		if err := fc.sc.Rename(tmp, final); err != nil {
			if isConnErr(err) {
				return err
			}
			// 有的服务器（如 IIS）改名不覆盖已存在的文件：先删再改名（中间有短暂空档，但不会出现半个文件）
			if derr := fc.sc.Delete(final); derr == nil || notFoundCode(derr) {
				err = fc.sc.Rename(tmp, final)
			}
			if err != nil {
				return err
			}
		}
		ok = true
		out = info{size: src.n, mtime: opt.ModTime}
		if in, err := s.stat(fc, final); err == nil {
			out = in
		}
		return nil
	})
	if leftover != "" {
		s.removeLater(ctx, leftover)
	}
	if err != nil {
		return vfs.Entry{}, mapErr("put", p, err)
	}
	return entryOf(p, out), nil
}

// removeLater 用独立的短超时上下文换一条连接删除临时文件（尽力而为）。上传被中断时服务器那边可能还没关掉文件，
// Windows 上的 FTP 服务器这时删不掉（文件被占用），所以删除失败时稍等再试几次。
func (s *Storage) removeLater(ctx context.Context, tmp string) {
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	wait := 100 * time.Millisecond
	for attempt := 0; attempt < 5; attempt++ {
		gone := false
		_ = s.with(c, true, func(fc *conn) error {
			derr := fc.sc.Delete(tmp)
			if derr == nil {
				gone = true
				return nil
			}
			if isConnErr(derr) {
				return derr
			}
			if _, serr := s.stat(fc, tmp); errors.Is(serr, errNotExist) {
				gone = true
			} else if serr != nil && isConnErr(serr) {
				return serr
			}
			return nil
		})
		if gone {
			return
		}
		select {
		case <-c.Done():
			if s.log != nil {
				s.log.Warn("FTP 临时文件清理失败", "path", tmp)
			}
			return
		case <-time.After(wait):
		}
		wait *= 2
	}
	if s.log != nil {
		s.log.Warn("FTP 临时文件清理失败", "path", tmp)
	}
}

// Mkdir 实现 vfs.Storage。
func (s *Storage) Mkdir(ctx context.Context, p string) error {
	if p == "/" {
		return nil
	}
	err := s.with(ctx, true, func(fc *conn) error {
		full := s.abs(p)
		if in, err := s.stat(fc, full); err == nil {
			if in.isDir {
				return nil
			}
			return vfs.Errorf("mkdir", p, vfs.ErrExist, "已有同名文件")
		} else if !errors.Is(err, errNotExist) {
			return err
		}
		return s.mkdirAll(fc, full)
	})
	return mapErr("mkdir", p, err)
}

// removeTree 递归删除目录（绝对路径）。
func (s *Storage) removeTree(ctx context.Context, fc *conn, full string) error {
	ents, err := s.listDir(fc, full)
	if err != nil && !errors.Is(err, errNotExist) {
		return err
	}
	for _, e := range ents {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := e.Name
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			name = name[i+1:]
		}
		if name == "" || name == "." || name == ".." {
			continue
		}
		child := path.Join(full, name)
		if e.Type == ftp.EntryTypeFolder {
			if err := s.removeTree(ctx, fc, child); err != nil {
				return err
			}
			continue
		}
		if err := fc.sc.Delete(child); err != nil && !notFoundCode(err) {
			return err
		}
	}
	// 当前目录不能是要删除的目录（部分服务器拒绝删除当前目录）
	_ = fc.sc.ChangeDir(path.Dir(full))
	return fc.sc.RemoveDir(full)
}

// Remove 实现 vfs.Storage。
func (s *Storage) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	err := s.with(ctx, true, func(fc *conn) error {
		full := s.abs(p)
		in, err := s.stat(fc, full)
		if errors.Is(err, errNotExist) {
			return vfs.Errorf("remove", p, vfs.ErrNotExist, "文件或目录不存在")
		}
		if err != nil {
			return err
		}
		if in.isDir {
			return s.removeTree(ctx, fc, full)
		}
		if err := fc.sc.Delete(full); err != nil {
			if notFoundCode(err) {
				if _, serr := s.stat(fc, full); errors.Is(serr, errNotExist) {
					return nil
				}
			}
			return err
		}
		return nil
	})
	return mapErr("remove", p, err)
}

// Move 实现 vfs.Mover（RNFR / RNTO）。
func (s *Storage) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf("move", src, vfs.ErrInvalidPath, "不能移动存储根目录")
	}
	if dst != src && vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf("move", dst, vfs.ErrInvalidPath, "不能把目录移动到自身之下")
	}
	var out info
	err := s.with(ctx, false, func(fc *conn) error {
		sfull, dfull := s.abs(src), s.abs(dst)
		sin, err := s.stat(fc, sfull)
		if errors.Is(err, errNotExist) {
			return vfs.Errorf("move", src, vfs.ErrNotExist, "源不存在")
		}
		if err != nil {
			return err
		}
		out = sin
		if src == dst {
			return nil
		}
		if err := s.mkdirAll(fc, path.Dir(dfull)); err != nil {
			return err
		}
		din, err := s.stat(fc, dfull)
		switch {
		case errors.Is(err, errNotExist):
			return fc.sc.Rename(sfull, dfull)
		case err != nil:
			return err
		case strings.EqualFold(src, dst):
			return fc.sc.Rename(sfull, dfull) // 大小写不敏感的服务器上只改大小写
		case !overwrite:
			return vfs.Errorf("move", dst, vfs.ErrExist, "目标已存在")
		}
		// 覆盖：把旧目标挪到旁边，改名成功后再删除；失败时还原
		aside := path.Join(path.Dir(dfull), tmpPrefix+randHex())
		if err := fc.sc.Rename(dfull, aside); err != nil {
			return err
		}
		if err := fc.sc.Rename(sfull, dfull); err != nil {
			_ = fc.sc.Rename(aside, dfull)
			return err
		}
		if din.isDir {
			_ = s.removeTree(ctx, fc, aside)
		} else {
			_ = fc.sc.Delete(aside)
		}
		return nil
	})
	if err != nil {
		return vfs.Entry{}, mapErr("move", src, err)
	}
	return entryOf(dst, out), nil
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
