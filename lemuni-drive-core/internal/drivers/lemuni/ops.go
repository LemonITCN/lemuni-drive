package lemuni

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/remote"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

type page struct {
	Items      []vfs.Entry `json:"items"`
	NextCursor string      `json:"next_cursor"`
}

func (s *Storage) get(ctx context.Context, op, p, apiPath string, q url.Values, out any) error {
	err := s.c.JSON(ctx, remote.Request{Method: http.MethodGet, Path: apiPath, Query: q}, out)
	return remote.WrapError(op, p, err)
}

func (s *Storage) post(ctx context.Context, op, p, apiPath string, in, out any) error {
	err := s.c.JSON(ctx, remote.Request{Method: http.MethodPost, Path: apiPath, JSON: in}, out)
	return remote.WrapError(op, p, err)
}

// List 实现 vfs.Storage（GET /fs/list，分页游标透传）。
func (s *Storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	q := url.Values{"path": {s.uni(dir)}}
	if opt.Cursor != "" {
		q.Set("cursor", opt.Cursor)
	}
	if opt.Limit > 0 {
		q.Set("limit", strconv.Itoa(min(opt.Limit, 1000)))
	}
	if opt.Refresh {
		q.Set("refresh", "1")
	}
	var pg page
	if err := s.get(ctx, "list", dir, "/fs/list", q, &pg); err != nil {
		return vfs.ListPage{}, err
	}
	out := vfs.ListPage{Entries: make([]vfs.Entry, 0, len(pg.Items)), Next: pg.NextCursor}
	for _, e := range pg.Items {
		e = fix(e)
		if e.Path == "/" || vfs.IsInternal(e.Path) {
			continue
		}
		out.Entries = append(out.Entries, e)
	}
	return out, nil
}

// Stat 实现 vfs.Storage。
func (s *Storage) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	var e vfs.Entry
	if err := s.get(ctx, "stat", p, "/fs/stat", url.Values{"path": {s.uni(p)}}, &e); err != nil {
		return vfs.Entry{}, err
	}
	return fix(e), nil
}

// Test 实现 vfs.Tester：读一次存储根目录。
func (s *Storage) Test(ctx context.Context) error {
	_, err := s.Stat(ctx, "/")
	return err
}

// Open 实现 vfs.Storage（GET /fs/content，区间读取用 Range）。
func (s *Storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	if opt.Offset < 0 {
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidPath, "读取起点不能为负数")
	}
	if opt.Length == 0 {
		e, err := s.Stat(ctx, p)
		if err != nil {
			return nil, err
		}
		if e.IsDir {
			return nil, vfs.Errorf("open", p, vfs.ErrIsDir, "这是目录")
		}
		return emptyReader{}, nil
	}
	h := http.Header{}
	if opt.Offset > 0 || opt.Length > 0 {
		if opt.Length > 0 {
			h.Set("Range", fmt.Sprintf("bytes=%d-%d", opt.Offset, opt.Offset+opt.Length-1))
		} else {
			h.Set("Range", fmt.Sprintf("bytes=%d-", opt.Offset))
		}
	}
	resp, err := s.c.Do(ctx, remote.Request{Method: http.MethodGet, Path: "/fs/content",
		Query: url.Values{"path": {s.uni(p)}, "download": {"1"}}, Header: h})
	if err != nil {
		var ae *remote.APIError
		if errors.As(err, &ae) && ae.Status == http.StatusRequestedRangeNotSatisfiable {
			return emptyReader{}, nil // 起点在文件末尾之后
		}
		return nil, remote.WrapError("open", p, err)
	}
	var body io.Reader = resp.Body
	want := resp.ContentLength
	switch resp.StatusCode {
	case http.StatusPartialContent:
		start, ok := contentRangeStart(resp.Header.Get("Content-Range"))
		if !ok || start != opt.Offset {
			resp.Body.Close()
			return nil, vfs.Errorf("open", p, vfs.ErrUnavailable, "服务器返回的区间与请求不一致")
		}
	case http.StatusOK:
		if opt.Offset > 0 {
			// 服务器忽略了 Range：跳过前面的字节
			if _, err := io.CopyN(io.Discard, resp.Body, opt.Offset); err != nil {
				resp.Body.Close()
				if errors.Is(err, io.EOF) {
					return emptyReader{}, nil
				}
				return nil, vfs.Wrap("open", p, vfs.ErrUnavailable, err)
			}
			if want >= 0 {
				want -= opt.Offset
			}
		}
		if opt.Length > 0 {
			body = io.LimitReader(body, opt.Length)
			if want < 0 || want > opt.Length {
				want = opt.Length
			}
		}
	default:
		resp.Body.Close()
		return nil, vfs.Errorf("open", p, vfs.ErrUnavailable, "服务器返回了意外的状态 %d", resp.StatusCode)
	}
	return &readBody{r: body, c: resp.Body, want: want, path: p}, nil
}

func contentRangeStart(v string) (int64, bool) {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "bytes"))
	a, _, ok := strings.Cut(v, "-")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(a), 10, 64)
	return n, err == nil
}

// readBody 核对读到的字节数：连接中途断开（少于 Content-Length）时返回错误而不是假装读完。
type readBody struct {
	r    io.Reader
	c    io.Closer
	want int64 // < 0 表示未知
	got  int64
	path string
}

func (b *readBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.got += int64(n)
	if err == io.EOF && b.want >= 0 && b.got < b.want {
		return n, vfs.Errorf("open", b.path, vfs.ErrUnavailable, "下载中断：只收到 %d / %d 字节", b.got, b.want)
	}
	if err != nil && err != io.EOF {
		return n, vfs.Wrap("open", b.path, vfs.ErrUnavailable, err)
	}
	return n, err
}

func (b *readBody) Close() error { return b.c.Close() }

// Put 实现 vfs.Storage（PUT /fs/content 流式上传；大小未知时分块传输）。
// 中途出错、取消或长度不符时请求被中断，服务器的引擎放弃写入，不会留下半个文件。
func (s *Storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	q := url.Values{"path": {s.uni(p)}, "conflict": {conflict(opt.Overwrite)}}
	if !opt.ModTime.IsZero() {
		q.Set("mod_time", opt.ModTime.UTC().Format(time.RFC3339))
	}
	h := http.Header{}
	if opt.MIME != "" {
		h.Set("Content-Type", opt.MIME)
	} else {
		h.Set("Content-Type", "application/octet-stream")
	}
	size := opt.Size
	if size < 0 {
		size = -1
	}
	var body io.Reader
	sr := &sizedReader{src: r, size: size, progress: opt.Progress, path: p}
	if size == 0 {
		// 空文件：先确认源确实没有数据
		var one [1]byte
		n, err := io.ReadFull(r, one[:])
		if n > 0 {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据比声明的大小（0）长")
		}
		if err != nil && err != io.EOF {
			return vfs.Entry{}, &vfs.Error{Op: "put", Path: p, Err: err, Message: "读取源数据失败"}
		}
	} else {
		body = sr
	}
	var e vfs.Entry
	err := s.c.JSON(ctx, remote.Request{Method: http.MethodPut, Path: "/fs/content", Query: q, Body: orEmpty(body), Size: size, Header: h}, &e)
	if sr.err != nil {
		if errors.Is(sr.err, vfs.ErrSizeMismatch) {
			return vfs.Entry{}, sr.err
		}
		if ctx.Err() != nil {
			return vfs.Entry{}, ctx.Err()
		}
		return vfs.Entry{}, &vfs.Error{Op: "put", Path: p, Err: sr.err, Message: "读取源数据失败：" + sr.err.Error()}
	}
	if err != nil {
		return vfs.Entry{}, remote.WrapError("put", p, err)
	}
	return fix(e), nil
}

func orEmpty(r io.Reader) io.Reader {
	if r == nil {
		return http.NoBody
	}
	return r
}

func conflict(overwrite bool) string {
	if overwrite {
		return "overwrite"
	}
	return "error"
}

// sizedReader 按声明的大小读取源数据：数据短了或长了都在交出最后一个字节之前报 ErrSizeMismatch，
// 这样请求一定在服务器收全之前被中断，服务器不会把截断或多出的数据当成完整文件写入。
type sizedReader struct {
	src      io.Reader
	size     int64 // < 0 表示未知
	n        int64
	done     bool
	err      error
	progress func(int64)
	path     string
}

func (r *sizedReader) report(n int) {
	if n > 0 {
		r.n += int64(n)
		if r.progress != nil {
			r.progress(r.n)
		}
	}
}

func (r *sizedReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	if r.done {
		return 0, io.EOF
	}
	if r.size < 0 {
		n, err := r.src.Read(p)
		r.report(n)
		if err == io.EOF {
			r.done = true
		} else if err != nil {
			r.err = err
		}
		return n, err
	}
	remain := r.size - r.n
	if int64(len(p)) < remain {
		n, err := r.src.Read(p)
		r.report(n)
		switch {
		case err == io.EOF:
			r.err = vfs.Errorf("put", r.path, vfs.ErrSizeMismatch, "数据比声明的大小（%d）短", r.size)
			return n, r.err
		case err != nil:
			r.err = err
			return n, err
		}
		return n, nil
	}
	// 最后一段：多读一个字节确认源恰好在声明的大小处结束
	buf := make([]byte, remain+1)
	k, err := io.ReadFull(r.src, buf)
	switch {
	case int64(k) == remain+1:
		r.err = vfs.Errorf("put", r.path, vfs.ErrSizeMismatch, "数据比声明的大小（%d）长", r.size)
		return 0, r.err
	case int64(k) == remain && (err == io.EOF || err == io.ErrUnexpectedEOF || err == nil):
		copy(p, buf[:k])
		r.report(k)
		r.done = true
		return k, io.EOF
	case err == io.EOF || err == io.ErrUnexpectedEOF:
		r.err = vfs.Errorf("put", r.path, vfs.ErrSizeMismatch, "数据比声明的大小（%d）短", r.size)
		return 0, r.err
	default:
		r.err = err
		return 0, err
	}
}

// Mkdir 实现 vfs.Storage。
func (s *Storage) Mkdir(ctx context.Context, p string) error {
	return s.post(ctx, "mkdir", p, "/fs/mkdir", map[string]any{"path": s.uni(p)}, nil)
}

// Remove 实现 vfs.Storage：在服务器上永久删除（进回收站走 Trash）。
func (s *Storage) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	return s.post(ctx, "remove", p, "/fs/delete", map[string]any{"path": s.uni(p), "permanent": true}, nil)
}

// task 是服务器传输任务的子集。
type task struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Error string `json:"error"`
}

type opResult struct {
	Entry *vfs.Entry `json:"entry"`
	Task  *task      `json:"task"`
}

// moveCopy 调服务器的 /fs/move、/fs/copy。服务器转成传输任务时（目录、大文件、驱动不支持服务端操作）等任务结束。
func (s *Storage) moveCopy(ctx context.Context, op, src, dst string, overwrite bool) (vfs.Entry, error) {
	var res opResult
	in := map[string]any{"src": s.uni(src), "dst": s.uni(dst), "conflict": conflict(overwrite)}
	if err := s.post(ctx, op, src, "/fs/"+op, in, &res); err != nil {
		return vfs.Entry{}, err
	}
	if res.Task != nil {
		if err := s.waitTask(ctx, op, src, res.Task.ID); err != nil {
			return vfs.Entry{}, err
		}
		return s.Stat(ctx, dst)
	}
	if res.Entry == nil {
		return s.Stat(ctx, dst)
	}
	return fix(*res.Entry), nil
}

// waitTask 等服务器上的任务结束（每次长轮询最多 60 秒，直到 ctx 结束）。
func (s *Storage) waitTask(ctx context.Context, op, p, id string) error {
	if id == "" {
		return vfs.Errorf(op, p, vfs.ErrUnavailable, "服务器没有返回任务编号")
	}
	for {
		var t task
		if err := s.get(ctx, op, p, "/tasks/"+url.PathEscape(id)+"/wait", url.Values{"timeout": {"60"}}, &t); err != nil {
			return err
		}
		switch t.State {
		case "done":
			return nil
		case "failed", "canceled":
			msg := t.Error
			if msg == "" {
				msg = "任务" + t.State
			}
			return &vfs.Error{Op: op, Path: p, Message: "服务器：" + msg}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

// Move 实现 vfs.Mover。
func (s *Storage) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return s.moveCopy(ctx, "move", src, dst, overwrite)
}

// Copy 实现 vfs.Copier。
func (s *Storage) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return s.moveCopy(ctx, "copy", src, dst, overwrite)
}

// Link 实现 vfs.Linker：由服务器上的存储给出直链（服务器上的驱动不支持时返回 ErrNotSupported）。
func (s *Storage) Link(ctx context.Context, p string, opt vfs.LinkOptions) (vfs.Link, error) {
	in := map[string]any{"path": s.uni(p), "expires_seconds": int64(opt.Expires / time.Second), "download": opt.Download, "filename": opt.Filename}
	var l vfs.Link
	if err := s.post(ctx, "link", p, "/fs/link", in, &l); err != nil {
		return vfs.Link{}, err
	}
	return l, nil
}

// Quota 实现 vfs.Quotaer。
func (s *Storage) Quota(ctx context.Context) (vfs.Quota, error) {
	var q vfs.Quota
	if err := s.get(ctx, "quota", "/", "/quota", url.Values{"path": {s.uni("/")}}, &q); err != nil {
		return vfs.Quota{}, err
	}
	return q, nil
}

// Search 实现 vfs.Searcher（服务器的 /fs/find，名称包含匹配）。
func (s *Storage) Search(ctx context.Context, sq vfs.SearchQuery) (vfs.ListPage, error) {
	q := url.Values{"path": {s.uni(sq.Dir)}}
	if sq.Name != "" {
		q.Set("name", "*"+sq.Name+"*")
	}
	if !sq.Recursive {
		q.Set("max_depth", "1")
	}
	if sq.Limit > 0 {
		q.Set("limit", strconv.Itoa(min(sq.Limit, 1000)))
	}
	if sq.Cursor != "" {
		q.Set("cursor", sq.Cursor)
	}
	var pg page
	if err := s.get(ctx, "search", sq.Dir, "/fs/find", q, &pg); err != nil {
		return vfs.ListPage{}, err
	}
	out := vfs.ListPage{Entries: make([]vfs.Entry, 0, len(pg.Items)), Next: pg.NextCursor}
	for _, e := range pg.Items {
		if e = fix(e); e.Path != "/" {
			out.Entries = append(out.Entries, e)
		}
	}
	return out, nil
}

// Hash 实现 vfs.Hasher（服务器能直接给出或替我们读一遍文件计算，数据不经本机）。
func (s *Storage) Hash(ctx context.Context, p, algo string) (string, error) {
	var res struct {
		Hash string `json:"hash"`
	}
	if err := s.get(ctx, "hash", p, "/fs/hash", url.Values{"path": {s.uni(p)}, "algo": {algo}}, &res); err != nil {
		return "", err
	}
	return strings.ToLower(res.Hash), nil
}

// trashItem 是服务器回收站条目的子集。
type trashItem struct {
	ID        string    `json:"id"`
	Path      string    `json:"path"`
	DeletedAt time.Time `json:"deleted_at"`
}

// Trash 实现 vfs.Trasher：删除进服务器的回收站，返回服务器上的回收站条目 ID（找不到时为空，不影响删除结果）。
func (s *Storage) Trash(ctx context.Context, p string) (string, error) {
	if p == "/" {
		return "", vfs.Errorf("trash", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	start := time.Now().Add(-time.Minute)
	if err := s.post(ctx, "trash", p, "/fs/delete", map[string]any{"path": s.uni(p), "permanent": false}, nil); err != nil {
		return "", err
	}
	var pg struct {
		Items []trashItem `json:"items"`
	}
	if err := s.get(ctx, "trash", p, "/trash", url.Values{"storage": {s.name}, "limit": {"100"}}, &pg); err != nil {
		return "", nil
	}
	want := s.uni(p)
	var best trashItem
	for _, it := range pg.Items {
		if strings.EqualFold(it.Path, want) && it.DeletedAt.After(start) && it.DeletedAt.After(best.DeletedAt) {
			best = it
		}
	}
	return best.ID, nil
}

// Restore 实现 vfs.Trasher（同名冲突时由服务器按默认策略改名）。
func (s *Storage) Restore(ctx context.Context, id string) error {
	if id == "" {
		return vfs.Errorf("restore", "", vfs.ErrNotExist, "回收站条目不存在")
	}
	return s.post(ctx, "restore", "", "/trash/"+url.PathEscape(id)+"/restore", map[string]any{}, nil)
}

// Purge 实现 vfs.Trasher。
func (s *Storage) Purge(ctx context.Context, id string) error {
	if id == "" {
		return vfs.Errorf("purge", "", vfs.ErrNotExist, "回收站条目不存在")
	}
	err := s.c.JSON(ctx, remote.Request{Method: http.MethodDelete, Path: "/trash/" + url.PathEscape(id)}, nil)
	return remote.WrapError("purge", "", err)
}

// shareView 是服务器分享的结构（vfs.Share + 所属存储）。
type shareView struct {
	vfs.Share
	Storage string `json:"storage"`
}

func (s *Storage) fixShare(sh vfs.Share) vfs.Share {
	ps := make([]string, 0, len(sh.Paths))
	for _, p := range sh.Paths {
		ps = append(ps, rel(p))
	}
	sh.Paths = ps
	return sh
}

// CreateShare 实现 vfs.Sharer（服务器上的存储支持原生分享时）。
func (s *Storage) CreateShare(ctx context.Context, paths []string, opt vfs.ShareOptions) (vfs.Share, error) {
	uni := make([]string, 0, len(paths))
	for _, p := range paths {
		uni = append(uni, s.uni(p))
	}
	in := map[string]any{"paths": uni, "expires_seconds": int64(opt.Expires / time.Second), "password": opt.Password}
	var sv shareView
	op := "/"
	if len(paths) > 0 {
		op = paths[0]
	}
	if err := s.post(ctx, "share", op, "/shares", in, &sv); err != nil {
		return vfs.Share{}, err
	}
	return s.fixShare(sv.Share), nil
}

// ListShares 实现 vfs.Sharer。
func (s *Storage) ListShares(ctx context.Context) ([]vfs.Share, error) {
	var pg struct {
		Items []shareView `json:"items"`
	}
	if err := s.get(ctx, "share", "", "/shares", url.Values{"storage": {s.name}}, &pg); err != nil {
		return nil, err
	}
	out := make([]vfs.Share, 0, len(pg.Items))
	for _, sv := range pg.Items {
		out = append(out, s.fixShare(sv.Share))
	}
	return out, nil
}

// CancelShare 实现 vfs.Sharer。
func (s *Storage) CancelShare(ctx context.Context, id string) error {
	err := s.c.JSON(ctx, remote.Request{Method: http.MethodDelete, Path: "/shares/" + url.PathEscape(id), Query: url.Values{"storage": {s.name}}}, nil)
	return remote.WrapError("share", "", err)
}

// FetchURL 实现 vfs.URLFetcher：让服务器去拉取 URL 存进 dstDir（服务器的 fetch_url 任务，出站由服务器的安全策略约束）。
// 返回服务器上的任务 ID。
func (s *Storage) FetchURL(ctx context.Context, rawURL string, dstDir string) (string, error) {
	var t task
	in := map[string]any{"kind": "fetch_url", "src": rawURL, "dst": s.uni(dstDir), "conflict": "rename"}
	if err := s.post(ctx, "fetch_url", dstDir, "/tasks", in, &t); err != nil {
		return "", err
	}
	return t.ID, nil
}
