package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/web"
)

// MaxInlineAppend 是 /fs/append、/fs/edit 这类 JSON 写接口单次内容上限（与 MCP 一致）。
const MaxInlineAppend = 10 << 20

func (s *Server) hList(w http.ResponseWriter, r *http.Request) {
	path, err := qPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := qLimit(r, 500)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	if q.Get("cache") == "only" {
		// 只读守护进程里的目录缓存（不访问存储，立即返回）：界面先显示它，再不带 cache 参数刷新。
		res, hit, err := s.eng.ListCached(r.Context(), principal(r), path, int(limit))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		out := listResp{Items: res.Items, NextCursor: res.NextCursor, Cached: &hit}
		if out.Items == nil {
			out.Items = []engine.Entry{}
		}
		if hit {
			out.ListedAt = res.ListedAt
			out.ETag = listETag(out.Items, out.NextCursor)
		}
		w.Header().Set("Cache-Control", "no-store")
		ok(w, out)
		return
	}
	res, err := s.eng.List(r.Context(), principal(r), path, vfs.ListOptions{Cursor: q.Get("cursor"), Limit: limit, Refresh: qBool(r, "refresh")})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := listResp{Items: res.Items, NextCursor: res.NextCursor, ListedAt: res.ListedAt}
	if out.Items == nil {
		out.Items = []engine.Entry{}
	}
	out.ETag = listETag(out.Items, out.NextCursor)
	w.Header().Set("ETag", out.ETag)
	w.Header().Set("Cache-Control", "no-store")
	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatch(inm, out.ETag) {
		// 内容与界面手里的那一份（上次的列表或 cache=only 的结果）相同：不必重画
		w.WriteHeader(http.StatusNotModified)
		return
	}
	ok(w, out)
}

// listResp 是 /fs/list 的响应：items / next_cursor 与其他分页接口一致；listed_at 是内容从存储读出的时间；
// etag 与响应头 ETag 相同（按内容计算），cache=only 时 cached 表示是否命中缓存（docs/spec.md §15.4）。
type listResp struct {
	Items      []engine.Entry `json:"items"`
	NextCursor string         `json:"next_cursor,omitempty"`
	ListedAt   time.Time      `json:"listed_at,omitzero"`
	ETag       string         `json:"etag,omitempty"`
	Cached     *bool          `json:"cached,omitempty"`
}

// listETag 按目录内容算弱 ETag（与读出时间无关，同样的内容得到同样的值）。
func listETag(items []engine.Entry, next string) string {
	h := sha256.New()
	_ = json.NewEncoder(h).Encode(struct {
		I []engine.Entry `json:"i"`
		N string         `json:"n"`
	}{items, next})
	return `W/"` + hex.EncodeToString(h.Sum(nil)[:16]) + `"`
}

// etagMatch 判断 If-None-Match（可以是逗号分隔的多个值或 *）是否包含 etag，按弱比较。
func etagMatch(header, etag string) bool {
	strip := func(s string) string { return strings.TrimPrefix(strings.TrimSpace(s), "W/") }
	for _, v := range strings.Split(header, ",") {
		if strings.TrimSpace(v) == "*" || strip(v) == strip(etag) {
			return true
		}
	}
	return false
}

func (s *Server) hStat(w http.ResponseWriter, r *http.Request) {
	path, err := qPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := s.eng.Stat(r.Context(), principal(r), path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, e)
}

func (s *Server) hTree(w http.ResponseWriter, r *http.Request) {
	path, err := qPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	depth, err := qInt(r, "depth", engine.MaxTreeDepth)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := qInt(r, "limit", 10000)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if depth <= 0 || depth > engine.MaxTreeDepth {
		depth = engine.MaxTreeDepth
	}
	if limit <= 0 || limit > engine.MaxTreeEntries {
		limit = engine.MaxTreeEntries
	}
	list, err := s.eng.Tree(r.Context(), principal(r), path, int(depth), int(limit))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, items(list, ""))
}

func (s *Server) hFind(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	fq := engine.FindQuery{Path: q.Get("path"), Name: q.Get("name"), Regex: q.Get("regex"), Type: q.Get("type"), Cursor: q.Get("cursor")}
	if fq.Path == "" {
		fq.Path = "/"
	}
	var err error
	if fq.MinSize, err = qInt(r, "min_size", 0); err != nil {
		s.fail(w, r, err)
		return
	}
	if fq.MaxSize, err = qInt(r, "max_size", 0); err != nil {
		s.fail(w, r, err)
		return
	}
	if fq.ModifiedAfter, err = qTime(r, "modified_after"); err != nil {
		s.fail(w, r, err)
		return
	}
	if fq.ModifiedBefore, err = qTime(r, "modified_before"); err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := qInt(r, "max_depth", 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	fq.MaxDepth = int(d)
	if fq.Limit, err = qLimit(r, 200); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.eng.Find(r.Context(), principal(r), fq)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, items(res.Items, res.NextCursor))
}

// parseRange 解析单个字节区间（多区间不支持，按整个文件返回）。返回 offset、length（-1 到结尾）与是否有区间。
func parseRange(h string, size int64) (off, n int64, partial bool, err error) {
	if h == "" || size < 0 {
		return 0, -1, false, nil
	}
	if !strings.HasPrefix(h, "bytes=") || strings.Contains(h, ",") {
		return 0, -1, false, nil
	}
	spec := strings.TrimSpace(strings.TrimPrefix(h, "bytes="))
	a, b, found := strings.Cut(spec, "-")
	if !found {
		return 0, -1, false, nil
	}
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "" && b == "":
		return 0, -1, false, nil
	case a == "":
		suffix, e := strconv.ParseInt(b, 10, 64)
		if e != nil || suffix <= 0 {
			return 0, 0, false, errRange
		}
		if suffix > size {
			suffix = size
		}
		return size - suffix, suffix, true, nil
	default:
		start, e := strconv.ParseInt(a, 10, 64)
		if e != nil || start < 0 {
			return 0, 0, false, errRange
		}
		if start >= size {
			return 0, 0, false, errRange
		}
		end := size - 1
		if b != "" {
			end, e = strconv.ParseInt(b, 10, 64)
			if e != nil || end < start {
				return 0, 0, false, errRange
			}
			if end >= size {
				end = size - 1
			}
		}
		return start, end - start + 1, true, nil
	}
}

var errRange = errors.New("range not satisfiable")

// contentDisposition 生成附件头（RFC 6266 / 5987，非 ASCII 文件名自动编码）。
func contentDisposition(kind, name string) string {
	if name == "" {
		name = "download"
	}
	if v := mime.FormatMediaType(kind, map[string]string{"filename": name}); v != "" {
		return v
	}
	return kind
}

// hRead 下载 / 预览文件（GET/HEAD /fs/content?path=…[&download=1]），支持单个 Range。
// download=1 时以附件返回；否则以隔离预览返回（CSP sandbox，HTML/XML 一律当纯文本，spec §12.2）。
func (s *Server) hRead(w http.ResponseWriter, r *http.Request) {
	path, err := qPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.serveContent(w, r, principal(r), path, qBool(r, "download"))
}

// serveContent 以 p 的身份输出 path 的内容（支持单个 Range）；download 为真时以附件返回，否则以隔离预览返回。
func (s *Server) serveContent(w http.ResponseWriter, r *http.Request, p *engine.Principal, path string, download bool) {
	ctx := r.Context()
	st, err := s.eng.Stat(ctx, p, path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if st.IsDir {
		s.fail(w, r, apierr.New(apierr.CodeIsDir, "这是目录，不能下载"))
		return
	}
	off, n, partial, err := parseRange(r.Header.Get("Range"), st.Size)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", st.Size))
		writeJSON(w, http.StatusRequestedRangeNotSatisfiable, apierr.Body{Error: apierr.New(apierr.CodeBadRequest, "请求的区间超出文件范围").WithDetail("size", st.Size)})
		return
	}
	ct := st.MIME
	if ct == "" {
		ct = web.MIMEOf(st.Name)
	}
	h := w.Header()
	if download {
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", contentDisposition("attachment", st.Name))
	} else {
		ct = web.SafeInlineType(ct)
		h.Set("Content-Type", ct)
		h.Set("Content-Disposition", contentDisposition("inline", st.Name))
		web.SetPreviewHeaders(h, ct)
	}
	h.Set("Accept-Ranges", "bytes")
	h.Set("Cache-Control", "private, no-store")
	if !st.ModTime.IsZero() {
		h.Set("Last-Modified", st.ModTime.UTC().Format(http.TimeFormat))
	}
	status := http.StatusOK
	if partial {
		status = http.StatusPartialContent
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, off+n-1, st.Size))
		h.Set("Content-Length", strconv.FormatInt(n, 10))
	} else if st.Size >= 0 {
		h.Set("Content-Length", strconv.FormatInt(st.Size, 10))
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(status)
		return
	}
	rc, _, err := s.eng.Open(ctx, p, path, vfs.ReadOptions{Offset: off, Length: n})
	if err != nil {
		for _, k := range []string{"Content-Length", "Content-Range", "Content-Disposition", "Content-Security-Policy"} {
			h.Del(k)
		}
		web.SetSecurityHeaders(h, ident(r).https)
		s.fail(w, r, err)
		return
	}
	defer rc.Close()
	w.WriteHeader(status)
	if _, err := io.Copy(w, rc); err != nil && !errors.Is(err, r.Context().Err()) {
		s.log.Debug("下载中断", "err", errString(err))
	}
}

// hWrite 上传文件（PUT /fs/content?path=…），请求体为文件内容（流式，Content-Length 可缺省）。
// 查询参数：conflict（error / overwrite / skip / rename / update，默认 error）、mod_time（RFC 3339）、
// if_match（sha256，防并发覆盖）、if_absent=1。
func (s *Server) hWrite(w http.ResponseWriter, r *http.Request) {
	path, err := qPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	opt, err := s.writeOptions(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	body := io.Reader(r.Body)
	if s.opt.MaxUploadSize > 0 {
		if opt.Size > s.opt.MaxUploadSize {
			s.fail(w, r, apierr.New(apierr.CodeTooLarge, "文件超出上传大小上限"))
			return
		}
		body = http.MaxBytesReader(w, r.Body, s.opt.MaxUploadSize)
	}
	e, err := s.eng.Write(r.Context(), principal(r), path, body, opt)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			err = apierr.New(apierr.CodeTooLarge, "文件超出上传大小上限")
		}
		s.fail(w, r, err)
		return
	}
	ok(w, e)
}

func parseConflict(s string, def engine.Conflict) (engine.Conflict, error) {
	switch c := engine.Conflict(strings.ToLower(strings.TrimSpace(s))); c {
	case "":
		return def, nil
	case engine.ConflictError, engine.ConflictOverwrite, engine.ConflictSkip, engine.ConflictRename, engine.ConflictUpdate:
		return c, nil
	}
	return "", apierr.New(apierr.CodeBadRequest, "冲突策略只能是 error、overwrite、skip、rename、update")
}

func (s *Server) writeOptions(r *http.Request) (engine.WriteOptions, error) {
	q := r.URL.Query()
	opt := engine.WriteOptions{Size: r.ContentLength, IfMatch: strings.ToLower(strings.TrimSpace(q.Get("if_match"))), IfAbsent: qBool(r, "if_absent")}
	if opt.Size < 0 {
		opt.Size = -1
	}
	if v := q.Get("size"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return opt, apierr.BadRequest("参数 size 不正确")
		}
		if opt.Size >= 0 && opt.Size != n {
			return opt, apierr.New(apierr.CodeSizeMismatch, "")
		}
		opt.Size = n
	}
	c, err := parseConflict(q.Get("conflict"), engine.ConflictError)
	if err != nil {
		return opt, err
	}
	opt.Conflict = c
	if t, err := qTime(r, "mod_time"); err != nil {
		return opt, err
	} else if t != nil {
		opt.ModTime = *t
	}
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/octet-stream") {
		if mt, _, err := mime.ParseMediaType(ct); err == nil {
			opt.MIME = mt
		}
	}
	return opt, nil
}

func (s *Server) hMkdir(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := s.eng.Mkdir(r.Context(), principal(r), in.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, e)
}

func (s *Server) hRename(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path    string `json:"path"`
		NewName string `json:"new_name"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := s.eng.Rename(r.Context(), principal(r), in.Path, in.NewName)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, e)
}

type moveReq struct {
	Src      string `json:"src"`
	Dst      string `json:"dst"`
	Conflict string `json:"conflict"`
}

// opResult 是 move / copy 的结果：同步完成给 entry，转为传输任务给 task。
type opResult struct {
	Entry *engine.Entry `json:"entry,omitempty"`
	Task  *engine.Task  `json:"task,omitempty"`
}

func (s *Server) hMove(w http.ResponseWriter, r *http.Request) { s.moveCopy(w, r, true) }
func (s *Server) hCopy(w http.ResponseWriter, r *http.Request) { s.moveCopy(w, r, false) }
func (s *Server) moveCopy(w http.ResponseWriter, r *http.Request, move bool) {
	var in moveReq
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	c, err := parseConflict(in.Conflict, engine.ConflictError)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var e *engine.Entry
	var t *engine.Task
	if move {
		e, t, err = s.eng.Move(r.Context(), principal(r), in.Src, in.Dst, c)
	} else {
		e, t, err = s.eng.Copy(r.Context(), principal(r), in.Src, in.Dst, c)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := http.StatusOK
	if t != nil {
		status = http.StatusAccepted
	}
	writeJSON(w, status, opResult{Entry: e, Task: t})
}

func (s *Server) hDelete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path      string `json:"path"`
		Permanent bool   `json:"permanent"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.eng.Delete(r.Context(), principal(r), in.Path, in.Permanent); err != nil {
		s.fail(w, r, err)
		return
	}
	noContent(w)
}

// hDeleteInfo：删除确认框用，说明每个条目进哪种回收站、能否彻底删除（不删除任何东西）。
func (s *Server) hDeleteInfo(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paths []string `json:"paths"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	info, err := s.eng.DeleteInfo(r.Context(), principal(r), in.Paths)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, info)
}

func (s *Server) hEdit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path       string `json:"path"`
		OldText    string `json:"old_text"`
		NewText    string `json:"new_text"`
		ReplaceAll bool   `json:"replace_all"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.OldText == "" {
		s.fail(w, r, apierr.BadRequest("old_text 不能为空"))
		return
	}
	n, e, err := s.eng.Edit(r.Context(), principal(r), in.Path, in.OldText, in.NewText, in.ReplaceAll)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, map[string]any{"replaced": n, "entry": e})
}

func (s *Server) hAppend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path   string `json:"path"`
		Text   string `json:"text"`
		Base64 string `json:"base64"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	data := []byte(in.Text)
	if in.Base64 != "" {
		if in.Text != "" {
			s.fail(w, r, apierr.BadRequest("text 与 base64 只能给一个"))
			return
		}
		b, err := base64.StdEncoding.DecodeString(in.Base64)
		if err != nil {
			s.fail(w, r, apierr.BadRequest("base64 内容不正确"))
			return
		}
		data = b
	}
	if len(data) > MaxInlineAppend {
		s.fail(w, r, apierr.New(apierr.CodeTooLarge, "单次追加不超过 10 MiB"))
		return
	}
	e, err := s.eng.Append(r.Context(), principal(r), in.Path, bytes.NewReader(data))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, e)
}

func (s *Server) hHash(w http.ResponseWriter, r *http.Request) {
	path, err := qPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	algo := strings.ToLower(r.URL.Query().Get("algo"))
	if algo == "" {
		algo = vfs.HashSHA256
	}
	h, err := s.eng.Hash(r.Context(), principal(r), path, algo)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, map[string]any{"hash": h, "algo": algo})
}

func (s *Server) hLink(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path           string `json:"path"`
		ExpiresSeconds int64  `json:"expires_seconds"`
		Download       bool   `json:"download"`
		Filename       string `json:"filename"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	d := time.Duration(in.ExpiresSeconds) * time.Second
	if d <= 0 {
		d = engine.DefaultLinkExpiry
	}
	if d > engine.MaxLinkExpiry {
		d = engine.MaxLinkExpiry
	}
	l, err := s.eng.Link(r.Context(), principal(r), in.Path, vfs.LinkOptions{Expires: d, Download: in.Download, Filename: in.Filename, ClientIP: ident(r).ip})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, l)
}

// shareView 是分享 + 所属存储。
type shareView struct {
	vfs.Share
	Storage string `json:"storage"`
}

// shareListError 是 GET /shares（不带 storage）里某个存储列出失败的说明。
type shareListError struct {
	Storage string `json:"storage"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// shareListTimeout 是 GET /shares 遍历时每个存储的超时（测试里会改短）。
var shareListTimeout = 20 * time.Second

// hShares：GET /shares[?storage=]。带 storage 时只列这个存储（失败即报错）；不带时并发遍历驱动声明了原生分享
// （DriverInfo.Links 含 share）的本机存储，每个 20 秒超时，返回 {items, errors}；not_supported 不算错误。
func (s *Server) hShares(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := principal(r)
	if storage := r.URL.Query().Get("storage"); storage != "" {
		shares, err := s.eng.ListShares(ctx, p, storage)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		out := make([]shareView, 0, len(shares))
		for _, sh := range shares {
			out = append(out, shareView{Share: sh, Storage: storage})
		}
		ok(w, items(out, ""))
		return
	}
	list, err := s.eng.Storages().List(ctx, p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var names []string
	for _, st := range list {
		if st.Remote == 0 && !st.Disabled && driverHasLink(st.Driver, vfs.LinkCapShare) {
			names = append(names, st.Name)
		}
	}
	type result struct {
		shares []vfs.Share
		err    error
	}
	results := make([]result, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, shareListTimeout)
			defer cancel()
			sh, err := s.eng.ListShares(c, p, n)
			if err != nil && c.Err() == context.DeadlineExceeded && ctx.Err() == nil {
				err = apierr.New(apierr.CodeUnavailable, "列出分享超时，网盘响应太慢")
			}
			results[i] = result{sh, err}
		}()
	}
	wg.Wait()
	out := []shareView{}
	errs := []shareListError{}
	for i, n := range names {
		res := results[i]
		if res.err != nil {
			e := apierr.From(res.err)
			if e.Code == apierr.CodeNotSupported {
				continue // 声明了分享但这种登录方式不支持（如百度开放平台模式）
			}
			if e.Internal() {
				s.log.Warn("列出分享失败", "storage", n, "err", errString(res.err))
			}
			errs = append(errs, shareListError{Storage: n, Code: e.Code, Message: e.Message})
			continue
		}
		for _, sh := range res.shares {
			out = append(out, shareView{Share: sh, Storage: n})
		}
	}
	ok(w, map[string]any{"items": out, "errors": errs})
}

// driverHasLink 判断驱动是否声明了链接能力 c（vfs.LinkCapShare / vfs.LinkCapPublic）。
func driverHasLink(driver, c string) bool {
	d, found := vfs.Lookup(driver)
	if !found {
		return false
	}
	return slices.Contains(d.Info().Links, c)
}

func (s *Server) hShareCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paths          []string `json:"paths"`
		ExpiresSeconds int64    `json:"expires_seconds"`
		Password       string   `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(in.Paths) == 0 || len(in.Paths) > 1000 {
		s.fail(w, r, apierr.BadRequest("paths 需要 1 到 1000 个路径"))
		return
	}
	if in.ExpiresSeconds < 0 {
		s.fail(w, r, apierr.BadRequest("expires_seconds 不能为负数"))
		return
	}
	sh, err := s.eng.CreateShare(r.Context(), principal(r), in.Paths, vfs.ShareOptions{Expires: time.Duration(in.ExpiresSeconds) * time.Second, Password: in.Password})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	storage := ""
	if c, err := vfs.CleanPath(in.Paths[0]); err == nil {
		storage = strings.SplitN(strings.TrimPrefix(c, "/"), "/", 2)[0]
	}
	writeJSON(w, http.StatusCreated, shareView{Share: sh, Storage: storage})
}

func (s *Server) hShareCancel(w http.ResponseWriter, r *http.Request) {
	storage := r.URL.Query().Get("storage")
	if storage == "" {
		s.fail(w, r, apierr.BadRequest("缺少参数 storage"))
		return
	}
	if err := s.eng.CancelShare(r.Context(), principal(r), storage, urlParam(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	noContent(w)
}

func (s *Server) hQuota(w http.ResponseWriter, r *http.Request) {
	path, err := qPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q, err := s.eng.Quota(r.Context(), principal(r), path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, q)
}
