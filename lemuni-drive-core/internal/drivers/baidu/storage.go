package baidu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	listLimitMax = 1000
	searchMax    = 500
)

// meta 是路径 → fs_id 缓存里的一项。
type meta struct {
	fsID  int64
	isDir bool
	size  int64
	mtime time.Time
}

// storage 是两种登录方式共用的实现。
type storage struct {
	c    *client
	root string // 网盘里的根目录（规范路径）
	deps vfs.Deps
	ua   string // 下载用的 User-Agent

	mu  sync.Mutex
	ids map[string]meta // 网盘完整路径 → 元信息

	thumbMu   sync.Mutex
	thumbDirs map[string]dirThumbs // 目录完整路径 → 目录里各文件的缩略图地址（media.go）
}

// webStorage 是网页扫码模式：额外支持原生回收站与分享。
type webStorage struct{ *storage }

var (
	_ vfs.Storage  = (*storage)(nil)
	_ vfs.Mover    = (*storage)(nil)
	_ vfs.Copier   = (*storage)(nil)
	_ vfs.Linker   = (*storage)(nil)
	_ vfs.Quotaer  = (*storage)(nil)
	_ vfs.Searcher = (*storage)(nil)
	_ vfs.Tester   = (*storage)(nil)
	_ vfs.Trasher  = (*webStorage)(nil)
	_ vfs.Sharer   = (*webStorage)(nil)
)

// full 把相对存储根的路径换成网盘完整路径。
func (s *storage) full(p string) string {
	if s.root == "/" {
		return p
	}
	if p == "/" {
		return s.root
	}
	return s.root + p
}

// rel 把网盘完整路径换回相对存储根的路径；不在根目录下返回 false。
func (s *storage) rel(full string) (string, bool) {
	if s.root == "/" {
		p, err := vfs.CleanPath(full)
		return p, err == nil
	}
	if full == s.root {
		return "/", true
	}
	if strings.HasPrefix(full, s.root+"/") {
		p, err := vfs.CleanPath(full[len(s.root):])
		return p, err == nil
	}
	return "", false
}

func (s *storage) remember(full string, f rfile) {
	s.mu.Lock()
	s.ids[full] = meta{fsID: int64(f.FsID), isDir: f.IsDir != 0, size: int64(f.Size), mtime: unixTime(f.ServerMtime)}
	s.mu.Unlock()
}

// forget 清掉一个路径及其下全部的缓存。
func (s *storage) forget(full string) {
	s.mu.Lock()
	for k := range s.ids {
		if vfs.IsUnder(k, full) {
			delete(s.ids, k)
		}
	}
	s.mu.Unlock()
}

func (s *storage) cached(full string) (meta, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.ids[full]
	return m, ok
}

func entryOf(p string, f rfile) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: f.IsDir != 0, ModTime: unixTime(f.ServerMtime)}
	if f.FsID != 0 {
		e.ID = strconv.FormatInt(int64(f.FsID), 10)
	}
	if !e.IsDir {
		e.Size = int64(f.Size)
		if f.MD5 != "" {
			// 网页端返回的 md5 可能经过百度变换，只作为驱动私有哈希展示，不当作标准 MD5。
			e.Hashes = map[string]string{"baidu_md5": strings.ToLower(f.MD5)}
		}
	}
	return e
}

func rootEntry() vfs.Entry { return vfs.Entry{Path: "/", Name: "", IsDir: true} }

// remoteStat 查询网盘完整路径的元信息。
func (s *storage) remoteStat(ctx context.Context, full string) (rfile, error) {
	if full == "/" {
		return rfile{IsDir: 1, Path: "/"}, nil
	}
	var f rfile
	var err error
	if s.c.web {
		f, err = s.c.filemetasByPath(ctx, full, false)
	} else {
		f, err = s.findInParent(ctx, full)
	}
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.notFound() {
			s.forget(full)
		}
		return rfile{}, err
	}
	s.remember(full, f)
	return f, nil
}

// findInParent 列出父目录找到目标（开放平台没有按路径查询的接口）。
func (s *storage) findInParent(ctx context.Context, full string) (rfile, error) {
	dir, name := vfs.Dir(full), vfs.Base(full)
	for start := 0; ; start += listLimitMax {
		files, err := s.c.listDir(ctx, dir, start, listLimitMax)
		if err != nil {
			return rfile{}, err
		}
		for _, f := range files {
			if f.name() == name {
				return f, nil
			}
		}
		if len(files) < listLimitMax {
			return rfile{}, &apiError{Code: -9}
		}
	}
}

func (s *storage) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	f, err := s.remoteStat(ctx, s.full(p))
	if err != nil {
		var ae *apiError
		if p == "/" && errors.As(err, &ae) && ae.notFound() {
			return rootEntry(), nil // 自定义根目录还没建：第一次写入时自动创建
		}
		return vfs.Entry{}, wrapErr("stat", p, err)
	}
	if p == "/" {
		if f.IsDir == 0 {
			return vfs.Entry{}, vfs.Errorf("stat", p, vfs.ErrNotDir, "配置的根目录是一个文件")
		}
		return rootEntry(), nil
	}
	return entryOf(p, f), nil
}

func parseCursor(c string, def int) (start, limit int, err error) {
	if c == "" {
		return 0, def, nil
	}
	a, b, ok := strings.Cut(c, ",")
	start, err1 := strconv.Atoi(a)
	limit, err2 := strconv.Atoi(b)
	if !ok || err1 != nil || err2 != nil || start < 0 || limit <= 0 || limit > listLimitMax || start%limit != 0 {
		return 0, 0, errors.New("分页标记不正确")
	}
	return start, limit, nil
}

func (s *storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	limit := opt.Limit
	if limit <= 0 || limit > listLimitMax {
		limit = listLimitMax
	}
	start, limit, err := parseCursor(opt.Cursor, limit)
	if err != nil {
		return vfs.ListPage{}, vfs.Errorf("list", dir, vfs.ErrInvalidPath, "%s", err.Error())
	}
	full := s.full(dir)
	files, err := s.c.listDir(ctx, full, start, limit)
	var ae *apiError
	if err != nil && !(errors.As(err, &ae) && ae.notFound()) {
		return vfs.ListPage{}, wrapErr("list", dir, err)
	}
	if len(files) == 0 && start == 0 {
		// 空列表可能是空目录、不存在或者是文件：核对一次。
		if err := s.checkDir(ctx, dir); err != nil {
			return vfs.ListPage{}, err
		}
	}
	page := vfs.ListPage{Entries: make([]vfs.Entry, 0, len(files))}
	for _, f := range files {
		name := f.name()
		if vfs.ValidName(name) != nil {
			continue
		}
		p := vfs.Join(dir, name)
		s.remember(s.full(p), f)
		page.Entries = append(page.Entries, entryOf(p, f))
	}
	if len(files) >= limit {
		page.Next = strconv.Itoa(start+limit) + "," + strconv.Itoa(limit)
	}
	return page, nil
}

// checkDir 确认 dir 是存在的目录。
func (s *storage) checkDir(ctx context.Context, dir string) error {
	f, err := s.remoteStat(ctx, s.full(dir))
	if err != nil {
		var ae *apiError
		if dir == "/" && errors.As(err, &ae) && ae.notFound() {
			return nil
		}
		return wrapErr("list", dir, err)
	}
	if f.IsDir == 0 {
		return vfs.Errorf("list", dir, vfs.ErrNotDir, "不是目录")
	}
	return nil
}

// fileWithLink 查询文件并取下载地址（dlink）。
func (s *storage) fileWithLink(ctx context.Context, p string) (rfile, error) {
	full := s.full(p)
	if s.c.web {
		f, err := s.c.filemetasByPath(ctx, full, true)
		if err != nil {
			return rfile{}, err
		}
		s.remember(full, f)
		return f, nil
	}
	// 开放平台：先用缓存里的 fs_id，失效（文件被替换 / 删除）时清缓存重查一次。
	for attempt := 0; attempt < 2; attempt++ {
		m, ok := s.cached(full)
		if !ok || attempt > 0 {
			f, err := s.remoteStat(ctx, full)
			if err != nil {
				return rfile{}, err
			}
			m = meta{fsID: int64(f.FsID), isDir: f.IsDir != 0}
		}
		if m.isDir {
			return rfile{IsDir: 1}, nil
		}
		f, err := s.c.filemetasByID(ctx, m.fsID)
		var ae *apiError
		if err != nil && !(errors.As(err, &ae) && ae.notFound()) {
			return rfile{}, err
		}
		if err == nil && f.Path == full {
			return f, nil
		}
		s.forget(full)
	}
	return rfile{}, &apiError{Code: -9}
}

func (s *storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	if p == "/" {
		return nil, vfs.Errorf("open", p, vfs.ErrIsDir, "是目录")
	}
	if opt.Offset < 0 {
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidPath, "读取位置不正确")
	}
	f, err := s.fileWithLink(ctx, p)
	if err != nil {
		return nil, wrapErr("open", p, err)
	}
	if f.IsDir != 0 {
		return nil, vfs.Errorf("open", p, vfs.ErrIsDir, "是目录")
	}
	size := int64(f.Size)
	if opt.Offset >= size {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	n := size - opt.Offset
	if opt.Length >= 0 && opt.Length < n {
		n = opt.Length
	}
	if n == 0 {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	rc, err := s.download(ctx, f.Dlink, opt.Offset, n)
	if err != nil {
		return nil, wrapErr("open", p, err)
	}
	return rc, nil
}

// dlinkURL 给 dlink 补上开放平台的 access_token（网页模式靠 Cookie）。
func (s *storage) dlinkURL(ctx context.Context, dlink string) (string, error) {
	if dlink == "" {
		return "", errors.New("百度网盘没有返回下载地址")
	}
	if !s.c.trusted(dlink) {
		return "", errors.New("百度网盘返回的下载地址不可信")
	}
	if s.c.web {
		return dlink, nil
	}
	tok, err := s.c.tok.token(ctx)
	if err != nil {
		return "", err
	}
	sep := "&"
	if !strings.Contains(dlink, "?") {
		sep = "?"
	}
	return dlink + sep + "access_token=" + url.QueryEscape(tok), nil
}

func (s *storage) newDownloadRequest(ctx context.Context, u string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, errors.New("下载地址不正确")
	}
	req.Header.Set("User-Agent", s.ua)
	if s.c.web && s.c.trusted(u) {
		req.Header.Set("Cookie", s.c.cookie)
	}
	return req, nil
}

// download 下载 [off, off+n) 区间。
func (s *storage) download(ctx context.Context, dlink string, off, n int64) (io.ReadCloser, error) {
	u, err := s.dlinkURL(ctx, dlink)
	if err != nil {
		return nil, err
	}
	resp, err := doHTTP(ctx, s.c.hc, func() (*http.Request, error) {
		req, err := s.newDownloadRequest(ctx, u)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+n-1))
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusPartialContent:
		var start int64 = -1
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			fmt.Sscanf(cr, "bytes %d-", &start)
		}
		if start != off {
			resp.Body.Close()
			return nil, errors.New("百度网盘返回的数据区间不正确")
		}
	case http.StatusOK:
		if off > 0 { // 服务端忽略了 Range：跳过前面的数据
			if _, err := io.CopyN(io.Discard, resp.Body, off); err != nil {
				resp.Body.Close()
				return nil, err
			}
		}
	default:
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		var st status
		if json.Unmarshal(data, &st) == nil {
			if ae := st.err(); ae != nil {
				return nil, ae
			}
		}
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
			return nil, &vfs.Error{Op: "open", Kind: vfs.ErrPermission, Message: fmt.Sprintf("百度网盘拒绝了下载（HTTP %d）", resp.StatusCode)}
		}
		return nil, fmt.Errorf("百度网盘下载返回 HTTP %d", resp.StatusCode)
	}
	return &exactReader{rc: resp.Body, r: io.LimitReader(resp.Body, n), remain: n}, nil
}

// exactReader 保证读到的长度与请求区间一致，提前结束时报错。
type exactReader struct {
	rc     io.Closer
	r      io.Reader
	remain int64
}

func (e *exactReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	e.remain -= int64(n)
	if err == io.EOF && e.remain > 0 {
		return n, io.ErrUnexpectedEOF
	}
	if err != nil && err != io.EOF {
		return n, errors.New("读取百度网盘数据失败：" + netErrText(err))
	}
	return n, err
}

func (e *exactReader) Close() error { return e.rc.Close() }

// Link 解析出下载地址重定向后的最终地址：返回的地址本身不含 Cookie 或 access_token，只需要带 User-Agent。
func (s *storage) Link(ctx context.Context, p string, opt vfs.LinkOptions) (vfs.Link, error) {
	f, err := s.fileWithLink(ctx, p)
	if err != nil {
		return vfs.Link{}, wrapErr("link", p, err)
	}
	if f.IsDir != 0 {
		return vfs.Link{}, vfs.Errorf("link", p, vfs.ErrIsDir, "是目录")
	}
	u, err := s.dlinkURL(ctx, f.Dlink)
	if err != nil {
		return vfs.Link{}, wrapErr("link", p, err)
	}
	nc := *s.c.hc // 共用已装好出站防护的 Transport，只是不自动跟随重定向
	nc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := doHTTP(ctx, &nc, func() (*http.Request, error) {
		req, err := s.newDownloadRequest(ctx, u)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Range", "bytes=0-0")
		return req, nil
	})
	if err != nil {
		return vfs.Link{}, wrapErr("link", p, err)
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode < 300 || resp.StatusCode > 399 || loc == "" {
		return vfs.Link{}, vfs.Errorf("link", p, vfs.ErrNotSupported, "百度网盘没有给出可直接下载的地址")
	}
	lu, err := resp.Request.URL.Parse(loc)
	if err != nil || !s.c.trusted(lu.String()) || lu.Query().Has("access_token") {
		return vfs.Link{}, vfs.Errorf("link", p, vfs.ErrNotSupported, "百度网盘给出的下载地址不可用")
	}
	exp := opt.Expires
	if exp <= 0 || exp > 15*time.Minute {
		exp = 15 * time.Minute
	}
	h := http.Header{}
	h.Set("User-Agent", s.ua)
	return vfs.Link{URL: lu.String(), Header: h, Expires: time.Now().Add(exp)}, nil
}

func (s *storage) Mkdir(ctx context.Context, p string) error {
	if p == "/" && s.root == "/" {
		return nil
	}
	f, err := s.remoteStat(ctx, s.full(p))
	if err == nil {
		if f.IsDir != 0 {
			return nil
		}
		return vfs.Errorf("mkdir", p, vfs.ErrExist, "同名文件已存在")
	}
	var ae *apiError
	if !errors.As(err, &ae) || !ae.notFound() {
		return wrapErr("mkdir", p, err)
	}
	return wrapErr("mkdir", p, s.mkdirFull(ctx, s.full(p)))
}

// mkdirFull 建目录（百度会自动建出缺少的上级目录）。已存在的目录视为成功。
func (s *storage) mkdirFull(ctx context.Context, full string) error {
	form := url.Values{"path": {full}, "isdir": {"1"}, "rtype": {"0"}, "size": {"0"}, "block_list": {"[]"}}
	f, err := s.c.createFile(ctx, form)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.kind() == vfs.ErrExist {
			if g, serr := s.remoteStat(ctx, full); serr == nil && g.IsDir != 0 {
				return nil
			}
			return vfs.Errorf("mkdir", "", vfs.ErrExist, "同名文件已存在")
		}
		return err
	}
	if f.Path != "" && f.Path != full {
		return fmt.Errorf("百度网盘把目录建成了其他名字")
	}
	f.IsDir = 1
	s.remember(full, f)
	return nil
}

func (s *storage) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除根目录")
	}
	full := s.full(p)
	f, err := s.remoteStat(ctx, full)
	if err != nil {
		return wrapErr("remove", p, err)
	}
	if err := s.c.fileManager(ctx, "delete", []string{full}, ""); err != nil {
		var ae *apiError
		if !(errors.As(err, &ae) && ae.notFound()) {
			return wrapErr("remove", p, err)
		}
	}
	s.forget(full)
	// 百度的删除一律进网盘回收站；这里是永久删除，网页模式再从回收站清掉（尽力而为，失败不影响结果）。
	if s.c.web && f.FsID != 0 {
		if err := s.c.recycle(ctx, "delete", int64(f.FsID)); err != nil && s.deps.Log != nil {
			s.deps.Log.Warn("百度网盘：从回收站清除已删除条目失败", "path", p, "error", wrapErr("remove", p, err).Error())
		}
	}
	return nil
}

// moveOrCopy 用 filemanager 做服务端移动 / 复制。
func (s *storage) moveOrCopy(ctx context.Context, op, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf(op, src, vfs.ErrPermission, "不能%s根目录", map[string]string{"move": "移动", "copy": "复制"}[op])
	}
	if vfs.IsUnder(dst, src) {
		if src == dst && op == "move" {
			return s.Stat(ctx, dst)
		}
		return vfs.Entry{}, vfs.Errorf(op, dst, vfs.ErrInvalidPath, "目标在源目录之内")
	}
	fsrc, fdst := s.full(src), s.full(dst)
	if _, err := s.remoteStat(ctx, fsrc); err != nil {
		return vfs.Entry{}, wrapErr(op, src, err)
	}
	ondup := "fail"
	if d, err := s.remoteStat(ctx, fdst); err == nil {
		if !overwrite {
			return vfs.Entry{}, vfs.Errorf(op, dst, vfs.ErrExist, "目标已存在")
		}
		if d.IsDir != 0 {
			return vfs.Entry{}, vfs.Errorf(op, dst, vfs.ErrExist, "目标是已存在的目录")
		}
		ondup = "overwrite"
	} else {
		var ae *apiError
		if !errors.As(err, &ae) || !ae.notFound() {
			return vfs.Entry{}, wrapErr(op, dst, err)
		}
	}
	parent := vfs.Dir(dst)
	if parent != "/" || s.root != "/" {
		if err := s.Mkdir(ctx, parent); err != nil {
			return vfs.Entry{}, err
		}
	}
	var err error
	if op == "move" && vfs.Dir(src) == vfs.Dir(dst) && ondup == "fail" {
		err = s.c.fileManager(ctx, "rename", []map[string]string{{"path": fsrc, "newname": vfs.Base(dst)}}, "fail")
	} else {
		err = s.c.fileManager(ctx, op, []map[string]string{{"path": fsrc, "dest": vfs.Dir(fdst), "newname": vfs.Base(dst), "ondup": ondup}}, ondup)
	}
	if op == "move" {
		s.forget(fsrc)
	}
	s.forget(fdst)
	if err != nil {
		return vfs.Entry{}, wrapErr(op, src, err)
	}
	return s.Stat(ctx, dst)
}

func (s *storage) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return s.moveOrCopy(ctx, "move", src, dst, overwrite)
}

func (s *storage) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return s.moveOrCopy(ctx, "copy", src, dst, overwrite)
}

func (s *storage) Quota(ctx context.Context) (vfs.Quota, error) {
	q, err := s.c.quota(ctx)
	if err != nil {
		return vfs.Quota{}, wrapErr("quota", "", err)
	}
	free := int64(q.Free)
	if free <= 0 && q.Total > q.Used {
		free = int64(q.Total - q.Used)
	}
	return vfs.Quota{Total: int64(q.Total), Used: int64(q.Used), Free: free, Trash: -1}, nil
}

func (s *storage) Search(ctx context.Context, q vfs.SearchQuery) (vfs.ListPage, error) {
	key := strings.TrimSpace(q.Name)
	if key == "" {
		return vfs.ListPage{}, vfs.Errorf("search", q.Dir, vfs.ErrNotSupported, "百度网盘搜索需要关键字")
	}
	dir := q.Dir
	if dir == "" {
		dir = "/"
	}
	page := 1
	if q.Cursor != "" {
		n, err := strconv.Atoi(q.Cursor)
		if err != nil || n < 1 {
			return vfs.ListPage{}, vfs.Errorf("search", dir, vfs.ErrInvalidPath, "分页标记不正确")
		}
		page = n
	}
	num := q.Limit
	if num <= 0 || num > searchMax {
		num = 100
	}
	res, err := s.c.search(ctx, s.full(dir), key, q.Recursive, page, num)
	if err != nil {
		return vfs.ListPage{}, wrapErr("search", dir, err)
	}
	out := vfs.ListPage{}
	for _, f := range res.List {
		p, ok := s.rel(f.Path)
		if !ok || p == "/" || !vfs.IsUnder(p, dir) {
			continue
		}
		s.remember(f.Path, f)
		out.Entries = append(out.Entries, entryOf(p, f))
	}
	if res.HasMore != 0 {
		out.Next = strconv.Itoa(page + 1)
	}
	return out, nil
}

// Test 做一次轻量检查：网页模式确认登录有效并读容量；开放平台只读容量（未审核应用调用次数很少）。
func (s *storage) Test(ctx context.Context) error {
	if s.c.web {
		if _, err := s.c.bdToken(ctx); err != nil {
			return wrapErr("test", "", err)
		}
	}
	_, err := s.Quota(ctx)
	return err
}

func (s *storage) Close() error { return nil }

// ---------------- 网页模式：回收站 ----------------

func (w *webStorage) Trash(ctx context.Context, p string) (string, error) {
	if p == "/" {
		return "", vfs.Errorf("trash", p, vfs.ErrPermission, "不能删除根目录")
	}
	full := w.full(p)
	f, err := w.remoteStat(ctx, full)
	if err != nil {
		return "", wrapErr("trash", p, err)
	}
	if f.FsID == 0 {
		return "", vfs.Errorf("trash", p, vfs.ErrUnavailable, "百度网盘没有返回文件编号")
	}
	if err := w.c.fileManager(ctx, "delete", []string{full}, ""); err != nil {
		return "", wrapErr("trash", p, err)
	}
	w.forget(full)
	return strconv.FormatInt(int64(f.FsID), 10), nil
}

func parseFsID(op, id string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
	if err != nil || n <= 0 {
		return 0, vfs.Errorf(op, "", vfs.ErrNotExist, "回收站条目编号不正确")
	}
	return n, nil
}

func (w *webStorage) Restore(ctx context.Context, trashID string) error {
	id, err := parseFsID("restore", trashID)
	if err != nil {
		return err
	}
	if err := w.c.recycle(ctx, "restore", id); err != nil {
		return wrapErr("restore", "", err)
	}
	return nil
}

func (w *webStorage) Purge(ctx context.Context, trashID string) error {
	id, err := parseFsID("purge", trashID)
	if err != nil {
		return err
	}
	if err := w.c.recycle(ctx, "delete", id); err != nil {
		return wrapErr("purge", "", err)
	}
	return nil
}

// ---------------- 网页模式：分享 ----------------

const sharePwdChars = "abcdefghijkmnpqrstuvwxyz23456789"

func validSharePwd(p string) bool {
	if len(p) != 4 {
		return false
	}
	for _, r := range p {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

// sharePeriod 把有效期换成百度支持的天数（1 / 7 / 30 / 365，0 为永久），取不短于要求的最小值。
func sharePeriod(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	for _, days := range []int{1, 7, 30, 365} {
		if d <= time.Duration(days)*24*time.Hour {
			return days
		}
	}
	return 0
}

func (w *webStorage) CreateShare(ctx context.Context, paths []string, opt vfs.ShareOptions) (vfs.Share, error) {
	if len(paths) == 0 {
		return vfs.Share{}, vfs.Errorf("share", "", vfs.ErrInvalidPath, "没有要分享的文件")
	}
	pwd := opt.Password
	if pwd == "" {
		var err error
		if pwd, err = randomString(sharePwdChars, 4); err != nil {
			return vfs.Share{}, vfs.Wrap("share", "", vfs.ErrUnavailable, err)
		}
	} else if !validSharePwd(pwd) {
		return vfs.Share{}, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "百度网盘提取码必须是 4 位字母或数字")
	}
	var fids []int64
	for _, p := range paths {
		if p == "/" && w.root == "/" {
			return vfs.Share{}, vfs.Errorf("share", p, vfs.ErrPermission, "不能分享整个网盘")
		}
		f, err := w.remoteStat(ctx, w.full(p))
		if err != nil {
			return vfs.Share{}, wrapErr("share", p, err)
		}
		fids = append(fids, int64(f.FsID))
	}
	period := sharePeriod(opt.Expires)
	res, err := w.c.shareSet(ctx, fids, period, pwd)
	if err != nil {
		return vfs.Share{}, wrapErr("share", paths[0], err)
	}
	link := res.Link
	if link == "" {
		link = res.ShortURL
	}
	if link != "" && !strings.Contains(link, "pwd=") {
		sep := "?"
		if strings.Contains(link, "?") {
			sep = "&"
		}
		link += sep + "pwd=" + url.QueryEscape(pwd)
	}
	now := time.Now()
	sh := vfs.Share{ID: strconv.FormatInt(int64(res.ShareID), 10), URL: link, Password: pwd,
		Paths: append([]string(nil), paths...), Created: now}
	if period > 0 {
		sh.Expires = now.Add(time.Duration(period) * 24 * time.Hour)
	}
	return sh, nil
}

func (w *webStorage) ListShares(ctx context.Context) ([]vfs.Share, error) {
	const num = 100
	var out []vfs.Share
	for page := 1; page <= 20; page++ {
		recs, err := w.c.shareRecords(ctx, page, num)
		if err != nil {
			return nil, wrapErr("shares", "", err)
		}
		for _, r := range recs {
			p, ok := w.rel(r.TypicalPath)
			if !ok {
				continue
			}
			sh := vfs.Share{ID: strconv.FormatInt(int64(r.ShareID), 10), URL: r.Shortlink, Password: r.Passwd,
				Paths: []string{p}, Created: unixTime(r.Ctime), Expires: unixTime(r.ExpiredTime)}
			out = append(out, sh)
		}
		if len(recs) < num {
			break
		}
	}
	return out, nil
}

func (w *webStorage) CancelShare(ctx context.Context, id string) error {
	n, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
	if err != nil || n <= 0 {
		return vfs.Errorf("unshare", "", vfs.ErrNotExist, "分享编号不正确")
	}
	if err := w.c.shareCancel(ctx, n); err != nil {
		return wrapErr("unshare", "", err)
	}
	return nil
}
