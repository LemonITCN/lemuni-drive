package googledrive

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 上传参数（测试里改小）。
var (
	// smallMax 以内且大小已知的文件用一次 multipart 上传；更大或大小未知的用可续传上传。
	smallMax int64 = 5 << 20
	// chunkSize 是可续传上传每片的大小（必须是 256 KiB 的整数倍）。
	chunkSize int64 = 32 * 256 << 10
)

// withFile 解析路径后执行 fn；按缓存的 ID 操作时条目已经不在（别处删除或改名），清缓存重查一次。
func (s *Storage) withFile(ctx context.Context, op, p string, fn func(f *gfile) error) error {
	for attempt := 0; ; attempt++ {
		_, cached := s.cache.get(p)
		f, err := s.resolve(ctx, op, p)
		if err != nil {
			return err
		}
		err = fn(f)
		if err != nil && errors.Is(err, vfs.ErrNotExist) && cached && attempt == 0 {
			s.cache.invalidate(p)
			continue
		}
		return err
	}
}

// Stat 实现 vfs.Storage。
func (s *Storage) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	f, err := s.resolve(ctx, "stat", p)
	if err != nil {
		return vfs.Entry{}, err
	}
	return entryOf(p, f), nil
}

const cursorPrefix = "g1:"

// List 实现 vfs.Storage。游标是 files.list 的 pageToken（前面带文件夹 ID，防止拿别的目录的游标来用）。
func (s *Storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	if opt.Refresh {
		s.cache.invalidate(dir)
	}
	var pg vfs.ListPage
	err := s.withFile(ctx, "list", dir, func(d *gfile) error {
		if !d.isDir() {
			return vfs.Errorf("list", dir, vfs.ErrNotDir, "不是目录")
		}
		token := ""
		if opt.Cursor != "" {
			rest, ok := strings.CutPrefix(opt.Cursor, cursorPrefix+d.ID+":")
			if !ok || rest == "" {
				return vfs.Errorf("list", dir, vfs.ErrInvalidPath, "分页游标无效")
			}
			token = rest
		}
		size := opt.Limit
		if size <= 0 || size > 1000 {
			size = 1000
		}
		fl, err := s.query(ctx, "list", dir, fmt.Sprintf("'%s' in parents and trashed = false", escapeQ(d.ID)), size, token, "folder,name,createdTime")
		if err != nil {
			return err
		}
		pg = vfs.ListPage{Entries: make([]vfs.Entry, 0, len(fl.Files))}
		for i := range fl.Files {
			f := &fl.Files[i]
			if !f.visible() || vfs.ValidName(f.Name) != nil {
				continue
			}
			cp := vfs.Join(dir, f.Name)
			pg.Entries = append(pg.Entries, entryOf(cp, f))
			if _, ok := s.cache.get(cp); !ok {
				s.cache.put(cp, *f)
			}
		}
		if fl.NextPageToken != "" {
			pg.Next = cursorPrefix + d.ID + ":" + fl.NextPageToken
		}
		return nil
	})
	return pg, err
}

// checkedReader 在读到 EOF 时核对字节数。
type checkedReader struct {
	rc   io.ReadCloser
	r    io.Reader
	want int64
	got  int64
	p    string
}

func (c *checkedReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.got += int64(n)
	if err == io.EOF && c.got != c.want {
		return n, vfs.Errorf("open", c.p, vfs.ErrUnavailable, "读取中断：应读 %d 字节，实际 %d 字节", c.want, c.got)
	}
	if err != nil && err != io.EOF {
		return n, oauthflow.NetError("open", "Google 云端硬盘", err)
	}
	return n, err
}

func (c *checkedReader) Close() error { return c.rc.Close() }

// Open 实现 vfs.Storage（alt=media + Range）。
func (s *Storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	if opt.Offset < 0 {
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidPath, "读取起点不能为负")
	}
	var rc io.ReadCloser
	err := s.withFile(ctx, "open", p, func(f *gfile) error {
		if f.isDir() {
			return vfs.Errorf("open", p, vfs.ErrIsDir, "是目录")
		}
		want := max(f.size()-opt.Offset, 0)
		if opt.Length >= 0 && opt.Length < want {
			want = opt.Length
		}
		if want == 0 {
			rc = io.NopCloser(strings.NewReader(""))
			return nil
		}
		hdr := http.Header{"Range": {fmt.Sprintf("bytes=%d-%d", opt.Offset, opt.Offset+want-1)}}
		resp, err := s.call(ctx, "open", p, http.MethodGet, s.apiURL(s.ep.API, "/files/"+url.PathEscape(f.ID), url.Values{"alt": {"media"}}), nil, "", hdr)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusOK && opt.Offset > 0 {
			if _, err := io.CopyN(io.Discard, resp.Body, opt.Offset); err != nil {
				resp.Body.Close()
				return oauthflow.NetError("open", "Google 云端硬盘", err)
			}
		}
		rc = &checkedReader{rc: resp.Body, r: io.LimitReader(resp.Body, want), want: want, p: p}
		return nil
	})
	return rc, err
}

// mkdirAll 确保 p 是文件夹（逐级创建），返回它的条目。
func (s *Storage) mkdirAll(ctx context.Context, op, p string) (*gfile, error) {
	f, err := s.resolve(ctx, op, p)
	if err == nil {
		if !f.isDir() {
			return nil, vfs.Errorf(op, p, vfs.ErrExist, "路径上已有同名文件")
		}
		return f, nil
	}
	if !errors.Is(err, vfs.ErrNotExist) || p == "/" {
		return nil, err
	}
	parent, err := s.mkdirAll(ctx, op, vfs.Dir(p))
	if err != nil {
		return nil, err
	}
	// Google 允许同名：并发创建同一个文件夹时只建一个
	s.mkMu.Lock()
	defer s.mkMu.Unlock()
	s.cache.invalidate(p)
	if f, err := s.child(ctx, op, p, parent.ID, vfs.Base(p)); err == nil {
		if !f.isDir() {
			return nil, vfs.Errorf(op, p, vfs.ErrExist, "已有同名文件")
		}
		s.cache.put(p, *f)
		return f, nil
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return nil, err
	}
	var created gfile
	body := map[string]any{"name": vfs.Base(p), "mimeType": mimeFolder, "parents": []string{parent.ID}}
	if err := s.jsonCall(ctx, op, p, http.MethodPost, s.apiURL(s.ep.API, "/files", url.Values{"fields": {fileFields}}), body, &created); err != nil {
		return nil, err
	}
	s.cache.put(p, created)
	return &created, nil
}

// Mkdir 实现 vfs.Storage。
func (s *Storage) Mkdir(ctx context.Context, p string) error {
	_, err := s.mkdirAll(ctx, "mkdir", p)
	return err
}

// readChunk 读至多 n 字节；eof 表示数据源已经读完。
func readChunk(ctx context.Context, p string, r io.Reader, n int64) ([]byte, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, &vfs.Error{Op: "put", Path: p, Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: err}
	}
	buf := make([]byte, n)
	k, err := io.ReadFull(r, buf)
	switch {
	case err == nil:
		return buf, false, nil
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		return buf[:k], true, nil
	}
	var ve *vfs.Error
	if errors.As(err, &ve) {
		return nil, false, err
	}
	return nil, false, &vfs.Error{Op: "put", Path: p, Kind: vfs.ErrUnavailable, Message: "读取源数据失败", Err: err}
}

func randBoundary() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "lemuni" + hex.EncodeToString(b)
}

// Put 实现 vfs.Storage。目标已存在且覆盖时更新原文件的内容（保留 ID 与分享设置）。
// 小文件一次 multipart 上传；大文件或大小未知时走可续传上传（完成前不可见，更新时旧内容保持不变）。
func (s *Storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrIsDir, "是目录")
	}
	parent, err := s.mkdirAll(ctx, "put", vfs.Dir(p))
	if err != nil {
		return vfs.Entry{}, err
	}
	s.cache.invalidate(p)
	existing, err := s.child(ctx, "put", p, parent.ID, vfs.Base(p))
	switch {
	case err == nil && existing.isDir():
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrIsDir, "已有同名文件夹")
	case err == nil && !opt.Overwrite:
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrExist, "文件已存在")
	case err != nil && !errors.Is(err, vfs.ErrNotExist):
		return vfs.Entry{}, err
	case err != nil:
		existing = nil
	}
	meta := map[string]any{}
	method, pth := http.MethodPost, "/files"
	if existing != nil {
		method, pth = http.MethodPatch, "/files/"+url.PathEscape(existing.ID)
	} else {
		meta["name"] = vfs.Base(p)
		meta["parents"] = []string{parent.ID}
	}
	if !opt.ModTime.IsZero() {
		meta["modifiedTime"] = opt.ModTime.UTC().Format(time.RFC3339Nano)
	}
	if opt.MIME != "" && !strings.HasPrefix(opt.MIME, mimeAppsPref) {
		meta["mimeType"] = opt.MIME
	}
	var out gfile
	if opt.Size >= 0 && opt.Size <= smallMax {
		data, eof, err := readChunk(ctx, p, r, opt.Size+1)
		if err != nil {
			return vfs.Entry{}, err
		}
		if !eof || int64(len(data)) != opt.Size {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据长度与声明的 %d 不符", opt.Size)
		}
		mj, _ := json.Marshal(meta)
		boundary := randBoundary()
		var body bytes.Buffer
		body.WriteString("--" + boundary + "\r\nContent-Type: application/json; charset=UTF-8\r\n\r\n")
		body.Write(mj)
		body.WriteString("\r\n--" + boundary + "\r\nContent-Type: application/octet-stream\r\n\r\n")
		body.Write(data)
		body.WriteString("\r\n--" + boundary + "--")
		u := s.apiURL(s.ep.Upload, pth, url.Values{"uploadType": {"multipart"}, "fields": {fileFields}})
		resp, err := s.call(ctx, "put", p, method, u, body.Bytes(), "multipart/related; boundary="+boundary, nil)
		if err != nil {
			return vfs.Entry{}, err
		}
		if err := oauthflow.ReadJSON(resp, 1<<20, &out); err != nil {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrUnavailable, "Google 云端硬盘响应无法解析")
		}
		if opt.Progress != nil {
			opt.Progress(opt.Size)
		}
	} else {
		f, err := s.resumable(ctx, p, method, pth, meta, r, opt)
		if err != nil {
			return vfs.Entry{}, err
		}
		out = *f
	}
	s.cache.put(p, out)
	return entryOf(p, &out), nil
}

// resumable 可续传上传：建会话 → 逐片 PUT（Content-Range，大小未知时总长写 *，最后一片给出总长）。
func (s *Storage) resumable(ctx context.Context, p, method, pth string, meta map[string]any, r io.Reader, opt vfs.PutOptions) (*gfile, error) {
	mj, _ := json.Marshal(meta)
	var hdr http.Header
	if opt.Size >= 0 {
		hdr = http.Header{"X-Upload-Content-Length": {strconv.FormatInt(opt.Size, 10)}}
	}
	u := s.apiURL(s.ep.Upload, pth, url.Values{"uploadType": {"resumable"}, "fields": {fileFields}})
	resp, err := s.call(ctx, "put", p, method, u, mj, "application/json; charset=UTF-8", hdr)
	if err != nil {
		return nil, err
	}
	session := resp.Header.Get("Location")
	resp.Body.Close()
	if !s.trustedURL(session) {
		return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "Google 云端硬盘没有返回有效的上传地址")
	}
	ok := false
	defer func() {
		if !ok {
			// 取消会话（尽力而为）：正式文件不会出现，更新时旧内容保持不变
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if req, err := http.NewRequestWithContext(c, http.MethodDelete, session, nil); err == nil {
				if resp, err := s.hc.Do(req); err == nil {
					resp.Body.Close()
				}
			}
		}
	}()
	var off int64
	for {
		n := chunkSize
		if opt.Size >= 0 {
			n = min(chunkSize, opt.Size-off)
		}
		data, eof, err := readChunk(ctx, p, r, n)
		if err != nil {
			return nil, err
		}
		last := eof
		if opt.Size >= 0 {
			if int64(len(data)) < n {
				return nil, vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据长度与声明的 %d 不符", opt.Size)
			}
			last = off+n == opt.Size
			if last {
				extra, _, err := readChunk(ctx, p, r, 1)
				if err != nil {
					return nil, err
				}
				if len(extra) > 0 {
					return nil, vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据比声明的长度 %d 多", opt.Size)
				}
			}
		}
		total := "*"
		if last {
			total = strconv.FormatInt(off+int64(len(data)), 10)
		}
		cr := fmt.Sprintf("bytes %d-%d/%s", off, off+int64(len(data))-1, total)
		if len(data) == 0 {
			cr = "bytes */" + total
		}
		resp, err := oauthflow.Do(ctx, s.hc, func() (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, bytes.NewReader(data))
			if err != nil {
				return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "上传地址不正确")
			}
			req.ContentLength = int64(len(data))
			req.Header.Set("Content-Range", cr)
			return req, nil
		})
		if err != nil {
			return nil, oauthflow.NetError("put", "Google 云端硬盘", err)
		}
		switch {
		case resp.StatusCode == http.StatusPermanentRedirect && !last:
			// 308 Resume Incomplete：核对服务端已收到的范围
			rg := resp.Header.Get("Range")
			resp.Body.Close()
			want := fmt.Sprintf("bytes=0-%d", off+int64(len(data))-1)
			if rg != want {
				return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "Google 云端硬盘收到的数据范围不对（%s）", rg)
			}
		case (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated) && last:
			var f gfile
			if err := oauthflow.ReadJSON(resp, 1<<20, &f); err != nil || f.ID == "" {
				return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "Google 云端硬盘响应无法解析")
			}
			ok = true
			if opt.Progress != nil {
				opt.Progress(off + int64(len(data)))
			}
			return &f, nil
		default:
			defer resp.Body.Close()
			if resp.StatusCode < 400 {
				return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "Google 云端硬盘上传状态异常（HTTP %d）", resp.StatusCode)
			}
			return nil, apiErr("put", p, resp)
		}
		off += int64(len(data))
		if opt.Progress != nil {
			opt.Progress(off)
		}
	}
}

// Remove 实现 vfs.Storage：永久删除（files.delete，不进回收站）。
func (s *Storage) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	err := s.withFile(ctx, "remove", p, func(f *gfile) error {
		resp, err := s.call(ctx, "remove", p, http.MethodDelete, s.apiURL(s.ep.API, "/files/"+url.PathEscape(f.ID), nil), nil, "", nil)
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	})
	s.cache.invalidate(p)
	return err
}

// prepareTarget 处理目标已存在：不覆盖时报 ErrExist，覆盖时先删除。
func (s *Storage) prepareTarget(ctx context.Context, op, dst string, srcID string, overwrite bool) error {
	s.cache.invalidate(dst)
	f, err := s.resolve(ctx, op, dst)
	switch {
	case errors.Is(err, vfs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case f.ID == srcID:
		return nil
	case !overwrite:
		return vfs.Errorf(op, dst, vfs.ErrExist, "目标已存在")
	}
	return s.Remove(ctx, dst)
}

// Move 实现 vfs.Mover（files.update：addParents / removeParents / name）。
func (s *Storage) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf("move", src, vfs.ErrInvalidPath, "不能移动存储根目录")
	}
	if dst != src && vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf("move", dst, vfs.ErrInvalidPath, "不能把目录移动到自身之下")
	}
	var out gfile
	err := s.withFile(ctx, "move", src, func(f *gfile) error {
		if src == dst {
			out = *f
			return nil
		}
		if err := s.prepareTarget(ctx, "move", dst, f.ID, overwrite); err != nil {
			return err
		}
		parent, err := s.mkdirAll(ctx, "move", vfs.Dir(dst))
		if err != nil {
			return err
		}
		q := url.Values{"fields": {fileFields}}
		if !(len(f.Parents) == 1 && f.Parents[0] == parent.ID) {
			q.Set("addParents", parent.ID)
			if len(f.Parents) > 0 {
				q.Set("removeParents", strings.Join(f.Parents, ","))
			}
		}
		return s.jsonCall(ctx, "move", src, http.MethodPatch, s.apiURL(s.ep.API, "/files/"+url.PathEscape(f.ID), q),
			map[string]any{"name": vfs.Base(dst)}, &out)
	})
	if err != nil {
		return vfs.Entry{}, err
	}
	s.cache.invalidate(src)
	s.cache.invalidate(dst)
	s.cache.put(dst, out)
	return entryOf(dst, &out), nil
}

// Copy 实现 vfs.Copier（files.copy）。Google 不能服务端复制文件夹，文件夹返回 ErrNotSupported（引擎逐个复制）。
func (s *Storage) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf("copy", src, vfs.ErrInvalidPath, "不能复制存储根目录")
	}
	if vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf("copy", dst, vfs.ErrInvalidPath, "不能复制到自身之下")
	}
	var out gfile
	err := s.withFile(ctx, "copy", src, func(f *gfile) error {
		if f.isDir() {
			return vfs.Errorf("copy", src, vfs.ErrNotSupported, "Google 云端硬盘不能在服务端复制文件夹")
		}
		if err := s.prepareTarget(ctx, "copy", dst, "", overwrite); err != nil {
			return err
		}
		parent, err := s.mkdirAll(ctx, "copy", vfs.Dir(dst))
		if err != nil {
			return err
		}
		body := map[string]any{"name": vfs.Base(dst), "parents": []string{parent.ID}}
		return s.jsonCall(ctx, "copy", src, http.MethodPost, s.apiURL(s.ep.API, "/files/"+url.PathEscape(f.ID)+"/copy", url.Values{"fields": {fileFields}}), body, &out)
	})
	if err != nil {
		return vfs.Entry{}, err
	}
	s.cache.put(dst, out)
	return entryOf(dst, &out), nil
}

// trustedURL 判断服务端给的上传会话地址可信：https，或与上传端点同一个源（测试里的本地 http 服务器）。
func (s *Storage) trustedURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	up, err := url.Parse(s.ep.Upload)
	return err == nil && u.Scheme == up.Scheme && u.Host == up.Host
}
