package webdav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// List 实现 vfs.Storage。WebDAV 没有分页，PROPFIND Depth:1 一次取回后在本地按名字分页（游标为上一页最后一个名字）。
func (s *Storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	items, err := s.propfind(ctx, "list", dir, "1", true, propfindBody)
	if err != nil {
		if errors.Is(err, vfs.ErrNotExist) || errors.Is(err, vfs.ErrNotSupported) {
			// 对文件加了结尾 / 时部分服务端返回 404 / 405：再查一次区分「不存在」与「不是目录」
			if e, serr := s.Stat(ctx, dir); serr == nil && !e.IsDir {
				return vfs.ListPage{}, vfs.Wrap("list", dir, vfs.ErrNotDir, nil)
			}
		}
		return vfs.ListPage{}, err
	}
	var self *item
	var children []vfs.Entry
	for i := range items {
		it := items[i]
		p := it.path
		if p == "" {
			continue
		}
		if p == dir {
			self = &items[i]
			continue
		}
		if vfs.Dir(p) != dir {
			continue
		}
		if strings.HasPrefix(vfs.Base(p), tmpPrefix) {
			continue
		}
		children = append(children, it.entry(p))
	}
	if self != nil && !self.isDir {
		return vfs.ListPage{}, vfs.Wrap("list", dir, vfs.ErrNotDir, nil)
	}
	if self != nil {
		s.cachePut(self.entry(dir))
	}
	s.cachePut(children...)
	sort.Slice(children, func(i, j int) bool { return children[i].Name < children[j].Name })
	var pg vfs.ListPage
	for _, e := range children {
		if opt.Cursor != "" && e.Name <= opt.Cursor {
			continue
		}
		if opt.Limit > 0 && len(pg.Entries) >= opt.Limit {
			pg.Next = pg.Entries[len(pg.Entries)-1].Name
			break
		}
		pg.Entries = append(pg.Entries, e)
	}
	return pg, nil
}

// Stat 实现 vfs.Storage。
func (s *Storage) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	items, err := s.propfind(ctx, "stat", p, "0", false, propfindBody)
	if err != nil {
		return vfs.Entry{}, err
	}
	for _, it := range items {
		if it.path == p || len(items) == 1 {
			e := it.entry(p)
			if p == "/" {
				e.IsDir = true
				e.Size = 0
			}
			s.cachePut(e)
			return e, nil
		}
	}
	return vfs.Entry{}, vfs.Wrap("stat", p, vfs.ErrNotExist, nil)
}

// Open 实现 vfs.Storage。用 Range 请求区间；服务端忽略 Range 返回 200 时在本地跳过前面的字节。
func (s *Storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	if opt.Offset < 0 {
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidPath, "读取起点不能为负")
	}
	e, ok := s.cacheGet(p)
	if ok {
		// 缓存里的大小可能已经过时（别的客户端改过），只用来判断是不是目录，区间交给服务端处理
		e.Size = -1
	} else {
		var err error
		if e, err = s.Stat(ctx, p); err != nil {
			return nil, err
		}
	}
	if e.IsDir {
		return nil, vfs.Wrap("open", p, vfs.ErrIsDir, nil)
	}
	length := opt.Length
	if e.Size >= 0 {
		if opt.Offset >= e.Size || length == 0 {
			return io.NopCloser(strings.NewReader("")), nil
		}
		if length < 0 || opt.Offset+length > e.Size {
			length = e.Size - opt.Offset
		}
	} else if length == 0 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	hdr := http.Header{}
	ranged := opt.Offset > 0 || (opt.Length >= 0 && (e.Size < 0 || length < e.Size))
	if ranged {
		if length >= 0 {
			hdr.Set("Range", fmt.Sprintf("bytes=%d-%d", opt.Offset, opt.Offset+length-1))
		} else {
			hdr.Set("Range", fmt.Sprintf("bytes=%d-", opt.Offset))
		}
	}
	resp, err := s.do(ctx, http.MethodGet, s.urlFor(p, false), hdr, nil, true)
	if err != nil {
		return nil, netErr("open", p, err)
	}
	var body io.Reader = resp.Body
	switch resp.StatusCode {
	case http.StatusOK:
		if opt.Offset > 0 {
			if _, err := io.CopyN(io.Discard, resp.Body, opt.Offset); err != nil {
				resp.Body.Close()
				if err == io.EOF {
					return io.NopCloser(strings.NewReader("")), nil
				}
				return nil, netErr("open", p, err)
			}
		}
	case http.StatusPartialContent:
		if start, ok := contentRangeStart(resp.Header.Get("Content-Range")); ok && start != opt.Offset {
			resp.Body.Close()
			return nil, vfs.Errorf("open", p, vfs.ErrUnavailable, "服务器返回的区间与请求不符")
		}
	case http.StatusRequestedRangeNotSatisfiable:
		drain(resp)
		return io.NopCloser(strings.NewReader("")), nil
	default:
		if resp.StatusCode == http.StatusNotFound {
			s.cacheDrop(p)
		}
		return nil, statusErr("open", p, resp)
	}
	if length >= 0 {
		body = io.LimitReader(body, length)
	}
	return &readCloser{ctx: ctx, r: body, c: resp.Body}, nil
}

func contentRangeStart(v string) (int64, bool) {
	// bytes 100-199/1000
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "bytes"))
	i := strings.IndexByte(v, '-')
	if i <= 0 {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(v[:i]), 10, 64)
	return n, err == nil
}

type readCloser struct {
	ctx context.Context
	r   io.Reader
	c   io.Closer
}

func (r *readCloser) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

func (r *readCloser) Close() error { return r.c.Close() }

// sizedReader 统计长度、检查 ctx、回调进度；数据比声明的少时报 ErrSizeMismatch。
type sizedReader struct {
	ctx      context.Context
	r        io.Reader
	size     int64
	n        int64
	err      error
	progress func(int64)
}

func (s *sizedReader) Read(b []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	if err := s.ctx.Err(); err != nil {
		s.err = err
		return 0, err
	}
	if s.size >= 0 {
		if s.n >= s.size {
			return 0, io.EOF
		}
		if rem := s.size - s.n; int64(len(b)) > rem {
			b = b[:rem]
		}
	}
	k, err := s.r.Read(b)
	s.n += int64(k)
	if k > 0 && s.progress != nil {
		s.progress(s.n)
	}
	if err == io.EOF {
		if s.size >= 0 && s.n < s.size {
			s.err = vfs.Errorf("put", "", vfs.ErrSizeMismatch, "数据长度 %d 与声明的 %d 不符", s.n, s.size)
			return k, s.err
		}
		return k, io.EOF
	}
	if err != nil {
		s.err = err
	}
	return k, err
}

// extra 检查源数据在声明长度之后是否还有数据。
func (s *sizedReader) extra() bool {
	var b [1]byte
	for i := 0; i < 3; i++ {
		k, err := s.r.Read(b[:])
		if k > 0 {
			return true
		}
		if err != nil {
			return false
		}
	}
	return false
}

// spool 把大小未知的数据暂存到本地文件，返回文件与长度。调用方负责删除。
func (s *Storage) spool(ctx context.Context, r io.Reader) (*os.File, int64, error) {
	f, err := os.CreateTemp(s.spoolDir, "lemuni-webdav-*")
	if err != nil {
		return nil, 0, vfs.Errorf("put", "", vfs.ErrUnavailable, "无法创建暂存文件")
	}
	sr := &sizedReader{ctx: ctx, r: r, size: -1}
	n, err := io.CopyBuffer(f, sr, make([]byte, 1<<20))
	if err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, 0, err
	}
	return f, n, nil
}

// Put 实现 vfs.Storage。
func (s *Storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrIsDir, nil)
	}
	// 目标是目录时 MOVE 会整体替换掉目录，必须先查清楚
	if e, err := s.Stat(ctx, p); err == nil {
		if e.IsDir {
			return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrIsDir, nil)
		}
		if !opt.Overwrite {
			return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrExist, nil)
		}
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return vfs.Entry{}, err
	}
	if err := s.mkdirAll(ctx, vfs.Dir(p)); err != nil {
		return vfs.Entry{}, err
	}

	var body bodyFunc
	var sr *sizedReader
	size := opt.Size
	if size < 0 {
		// 很多 WebDAV 服务端（坚果云、nginx 等）不接受分块传输编码，大小未知时先暂存到本地
		f, n, err := s.spool(ctx, r)
		if err != nil {
			return vfs.Entry{}, putErr(p, err)
		}
		defer func() { f.Close(); os.Remove(f.Name()) }()
		size = n
		body = func() (io.ReadCloser, int64, error) {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return nil, 0, err
			}
			rd := &sizedReader{ctx: ctx, r: f, size: n, progress: opt.Progress}
			return io.NopCloser(rd), n, nil
		}
	} else {
		sr = &sizedReader{ctx: ctx, r: r, size: size, progress: opt.Progress}
		used := false
		body = func() (io.ReadCloser, int64, error) {
			if used {
				return nil, 0, errors.New("请求体不可重放")
			}
			used = true
			return io.NopCloser(sr), size, nil
		}
		if size == 0 && sr.extra() {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据比声明的长度 0 多")
		}
	}

	tmp := vfs.Join(vfs.Dir(p), tmpPrefix+randHex())
	hdr := http.Header{}
	mime := opt.MIME
	if mime == "" {
		mime = "application/octet-stream"
	}
	hdr.Set("Content-Type", mime)
	if !opt.ModTime.IsZero() && (s.preset == presetNextcloud || s.preset == presetOwncloud) {
		hdr.Set("X-OC-Mtime", strconv.FormatInt(opt.ModTime.Unix(), 10))
	}
	resp, err := s.do(ctx, http.MethodPut, s.urlFor(tmp, false), hdr, body, sr == nil)
	if sr != nil && sr.err != nil {
		if resp != nil {
			drain(resp)
		}
		s.cleanup(tmp)
		return vfs.Entry{}, putErr(p, sr.err)
	}
	if err != nil {
		s.cleanup(tmp)
		return vfs.Entry{}, putErr(p, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		e := statusErr("put", p, resp)
		s.cleanup(tmp)
		return vfs.Entry{}, e
	}
	drain(resp)
	if sr != nil && size > 0 && sr.extra() {
		s.cleanup(tmp)
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据比声明的长度 %d 多", size)
	}
	if err := s.moveCopy(ctx, "MOVE", tmp, p, opt.Overwrite); err != nil {
		s.cleanup(tmp)
		return vfs.Entry{}, relabel(err, "put", p)
	}
	s.cacheDrop(p)
	mt := opt.ModTime
	if mt.IsZero() {
		mt = time.Now()
	}
	return vfs.Entry{Path: p, Name: vfs.Base(p), Size: size, ModTime: mt, MIME: opt.MIME}, nil
}

func putErr(p string, err error) error {
	var ve *vfs.Error
	if errors.As(err, &ve) {
		ve.Op, ve.Path = "put", p
		return ve
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &vfs.Error{Op: "put", Path: p, Kind: vfs.ErrUnavailable, Message: "上传已取消", Err: err}
	}
	return &vfs.Error{Op: "put", Path: p, Kind: vfs.ErrUnavailable, Message: "上传失败", Err: err}
}

func relabel(err error, op, p string) error {
	var ve *vfs.Error
	if errors.As(err, &ve) {
		ve.Op, ve.Path = op, p
	}
	return err
}

// cleanup 删除上传失败留下的临时文件。客户端中断上传后，服务端处理这次 PUT 的协程可能还没结束，
// 会在我们 DELETE 之后才把临时文件落盘，所以「已删除 / 不存在」要隔一小段时间连续确认两次才算干净；
// 服务端短暂加锁时也会重试。
func (s *Storage) cleanup(tmp string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	gone := 0
	for i := 0; i < 8; i++ {
		resp, err := s.do(ctx, "DELETE", s.urlFor(tmp, false), nil, nil, true)
		if err == nil {
			code := resp.StatusCode
			drain(resp)
			if code < 300 || code == http.StatusNotFound {
				gone++
				if gone >= 2 {
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(300 * time.Millisecond):
				}
				continue
			}
		}
		gone = 0
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(200<<uint(i)) * time.Millisecond):
		}
	}
	if s.log != nil {
		s.log.Warn("WebDAV 临时文件清理失败", "path", tmp)
	}
}

// Mkdir 实现 vfs.Storage。
func (s *Storage) Mkdir(ctx context.Context, p string) error {
	return s.mkdirAll(ctx, p)
}

func (s *Storage) mkdirAll(ctx context.Context, p string) error {
	if p == "/" {
		return nil
	}
	if e, ok := s.cacheGet(p); ok && e.IsDir {
		return nil
	}
	for attempt := 0; attempt < 2; attempt++ {
		resp, err := s.do(ctx, "MKCOL", s.urlFor(p, true), nil, nil, true)
		if err != nil {
			return netErr("mkdir", p, err)
		}
		code := resp.StatusCode
		if code >= 200 && code < 300 {
			drain(resp)
			s.cachePut(vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: true})
			return nil
		}
		serr := statusErr("mkdir", p, resp)
		if code == http.StatusUnauthorized || code == http.StatusInsufficientStorage {
			return serr
		}
		// 已存在（405）或其他：查一下是什么
		if e, err := s.Stat(ctx, p); err == nil {
			if e.IsDir {
				return nil
			}
			return vfs.Errorf("mkdir", p, vfs.ErrExist, "已有同名文件")
		}
		if code == http.StatusConflict && attempt == 0 {
			// 父目录不存在
			if err := s.mkdirAll(ctx, vfs.Dir(p)); err != nil {
				return relabel(err, "mkdir", p)
			}
			continue
		}
		return serr
	}
	return vfs.Errorf("mkdir", p, vfs.ErrUnavailable, "创建目录失败")
}

// Remove 实现 vfs.Storage。
func (s *Storage) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	resp, err := s.do(ctx, "DELETE", s.urlFor(p, false), nil, nil, true)
	if err != nil {
		return netErr("remove", p, err)
	}
	s.cacheDrop(p)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && resp.StatusCode != http.StatusMultiStatus {
		drain(resp)
		return nil
	}
	return statusErr("remove", p, resp)
}

// moveCopy 发送 MOVE / COPY。
func (s *Storage) moveCopy(ctx context.Context, method, src, dst string, overwrite bool) error {
	op := strings.ToLower(method)
	hdr := http.Header{}
	hdr.Set("Destination", s.urlFor(dst, false))
	if overwrite {
		hdr.Set("Overwrite", "T")
	} else {
		hdr.Set("Overwrite", "F")
	}
	if method == "COPY" {
		hdr.Set("Depth", "infinity")
	}
	resp, err := s.do(ctx, method, s.urlFor(src, false), hdr, nil, true)
	if err != nil {
		return netErr(op, src, err)
	}
	s.cacheDrop(src, dst)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && resp.StatusCode != http.StatusMultiStatus {
		drain(resp)
		return nil
	}
	return statusErr(op, src, resp)
}

func (s *Storage) transfer(ctx context.Context, method, src, dst string, overwrite bool) (vfs.Entry, error) {
	op := strings.ToLower(method)
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf(op, src, vfs.ErrInvalidPath, "不能对存储根目录执行此操作")
	}
	if vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf(op, dst, vfs.ErrInvalidPath, "不能移动或复制到自身之下")
	}
	if _, err := s.Stat(ctx, src); err != nil {
		return vfs.Entry{}, relabel(err, op, src)
	}
	// 有的服务端不遵守 Overwrite: F，这里先查一次，避免误覆盖
	if _, err := s.Stat(ctx, dst); err == nil {
		if !overwrite {
			return vfs.Entry{}, vfs.Wrap(op, dst, vfs.ErrExist, nil)
		}
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return vfs.Entry{}, err
	}
	if err := s.mkdirAll(ctx, vfs.Dir(dst)); err != nil {
		return vfs.Entry{}, relabel(err, op, dst)
	}
	if err := s.moveCopy(ctx, method, src, dst, overwrite); err != nil {
		return vfs.Entry{}, err
	}
	return s.Stat(ctx, dst)
}

// Move 实现 vfs.Mover（服务端 MOVE）。
func (s *Storage) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return s.transfer(ctx, "MOVE", src, dst, overwrite)
}

// Copy 实现 vfs.Copier（服务端 COPY，Depth: infinity）。
func (s *Storage) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return s.transfer(ctx, "COPY", src, dst, overwrite)
}

// Quota 实现 vfs.Quotaer（RFC 4331）。服务端不提供时返回 ErrNotSupported。
func (s *Storage) Quota(ctx context.Context) (vfs.Quota, error) {
	items, err := s.propfind(ctx, "quota", "/", "0", true, quotaBody)
	if err != nil {
		return vfs.Quota{}, err
	}
	for _, it := range items {
		if it.qa < 0 && it.qu < 0 {
			continue
		}
		q := vfs.Quota{Total: -1, Used: it.qu, Free: it.qa, Trash: -1}
		if it.qa >= 0 && it.qu >= 0 {
			q.Total = it.qa + it.qu
		}
		return q, nil
	}
	return vfs.Quota{}, vfs.Errorf("quota", "/", vfs.ErrNotSupported, "服务器不提供容量信息")
}

// Test 实现 vfs.Tester。
func (s *Storage) Test(ctx context.Context) error {
	e, err := s.Stat(ctx, "/")
	if err != nil {
		return err
	}
	if !e.IsDir {
		return vfs.Errorf("test", "/", vfs.ErrInvalidConfig, "地址指向的不是目录")
	}
	return nil
}
