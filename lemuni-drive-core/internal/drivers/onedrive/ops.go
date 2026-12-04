package onedrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 上传参数（测试里改小）。
var (
	// smallMax 以内的文件用一次 PUT 上传，更大的用上传会话。
	smallMax int64 = 4 << 20
	// chunkSize 是上传会话每片的大小，必须是 320 KiB 的整数倍（文档要求），不超过 60 MiB。
	chunkSize int64 = 32 * 320 << 10
	// copyWait 是等待服务端复制完成的最长时间。
	copyWait = 30 * time.Minute
)

// refDrive 是驱动器路径（"" 或 / 开头）对应的条目地址。
func (s *Storage) refDrive(full string) string {
	if full == "" || full == "/" {
		return s.base + "/root"
	}
	segs := strings.Split(strings.TrimPrefix(full, "/"), "/")
	for i, seg := range segs {
		segs[i] = uriEncode(seg)
	}
	return s.base + "/root:/" + strings.Join(segs, "/") + ":"
}

func (s *Storage) statDrive(ctx context.Context, op, p, full string) (*item, error) {
	var it item
	if err := s.jsonCall(ctx, op, p, http.MethodGet, s.refDrive(full), nil, &it); err != nil {
		return nil, err
	}
	return &it, nil
}

// Stat 实现 vfs.Storage。
func (s *Storage) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	it, err := s.statDrive(ctx, "stat", p, s.drivePath(p))
	if err != nil {
		return vfs.Entry{}, err
	}
	e := s.entry(p, it)
	if p == "/" && !e.IsDir {
		return vfs.Entry{}, vfs.Errorf("stat", p, vfs.ErrInvalidConfig, "根目录不是文件夹")
	}
	return e, nil
}

type listResp struct {
	Value    []item `json:"value"`
	NextLink string `json:"@odata.nextLink"`
}

// List 实现 vfs.Storage。游标是 Graph 返回的下一页地址（只接受本服务的地址）。
func (s *Storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	u := ""
	if opt.Cursor != "" {
		if !strings.HasPrefix(opt.Cursor, s.graph+"/v1.0/") {
			return vfs.ListPage{}, vfs.Errorf("list", dir, vfs.ErrInvalidPath, "分页游标无效")
		}
		u = opt.Cursor
	} else {
		top := opt.Limit
		if top <= 0 || top > 1000 {
			top = 200
		}
		u = s.ref(dir) + "/children?$top=" + strconv.Itoa(top)
	}
	var lr listResp
	err := s.jsonCall(ctx, "list", dir, http.MethodGet, u, nil, &lr)
	if err != nil && opt.Cursor == "" && !errors.Is(err, vfs.ErrNotExist) && vfs.KindOf(err) != vfs.ErrAuthExpired {
		// 对文件列子项：确认一下是不是文件
		if it, serr := s.statDrive(ctx, "list", dir, s.drivePath(dir)); serr == nil && !it.isDir() {
			return vfs.ListPage{}, vfs.Errorf("list", dir, vfs.ErrNotDir, "不是目录")
		}
	}
	if err != nil {
		return vfs.ListPage{}, err
	}
	if opt.Cursor == "" && len(lr.Value) == 0 && lr.NextLink == "" && dir != "/" {
		it, err := s.statDrive(ctx, "list", dir, s.drivePath(dir))
		if err != nil {
			return vfs.ListPage{}, err
		}
		if !it.isDir() {
			return vfs.ListPage{}, vfs.Errorf("list", dir, vfs.ErrNotDir, "不是目录")
		}
	}
	pg := vfs.ListPage{Entries: make([]vfs.Entry, 0, len(lr.Value))}
	for i := range lr.Value {
		it := &lr.Value[i]
		if vfs.ValidName(it.Name) != nil {
			continue
		}
		pg.Entries = append(pg.Entries, s.entry(vfs.Join(dir, it.Name), it))
	}
	if lr.NextLink != "" {
		if !strings.HasPrefix(lr.NextLink, s.graph+"/v1.0/") {
			return vfs.ListPage{}, vfs.Errorf("list", dir, vfs.ErrUnavailable, "OneDrive 返回了异常的分页地址")
		}
		pg.Next = lr.NextLink
	}
	return pg, nil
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
	if err == io.EOF && c.want >= 0 && c.got != c.want {
		return n, vfs.Errorf("open", c.p, vfs.ErrUnavailable, "读取中断：应读 %d 字节，实际 %d 字节", c.want, c.got)
	}
	if err != nil && err != io.EOF {
		return n, oauthflow.NetError("open", "OneDrive", err)
	}
	return n, err
}

func (c *checkedReader) Close() error { return c.rc.Close() }

// Open 实现 vfs.Storage：先取条目的下载地址，再按区间下载（下载地址是预授权的，不带令牌）。
func (s *Storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	if opt.Offset < 0 {
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidPath, "读取起点不能为负")
	}
	it, err := s.statDrive(ctx, "open", p, s.drivePath(p))
	if err != nil {
		return nil, err
	}
	if it.isDir() {
		return nil, vfs.Errorf("open", p, vfs.ErrIsDir, "是目录")
	}
	want := max(it.Size-opt.Offset, 0)
	if opt.Length >= 0 && opt.Length < want {
		want = opt.Length
	}
	if want == 0 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	rng := fmt.Sprintf("bytes=%d-%d", opt.Offset, opt.Offset+want-1)
	var resp *http.Response
	if it.DownloadURL != "" && s.trustedURL(it.DownloadURL) {
		resp, err = oauthflow.Do(ctx, s.hc, func() (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, it.DownloadURL, nil)
			if err != nil {
				return nil, vfs.Errorf("open", p, vfs.ErrUnavailable, "下载地址不正确")
			}
			req.Header.Set("Range", rng)
			return req, nil
		})
		if err != nil {
			return nil, oauthflow.NetError("open", "OneDrive", err)
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			defer resp.Body.Close()
			return nil, graphErr("open", p, resp)
		}
	} else {
		resp, err = oauthflow.DoAuth(ctx, s.hc, s.src, func(tok string) (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.itemURL(it.ID)+"/content", nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Range", rng)
			return req, nil
		})
		if err != nil {
			return nil, oauthflow.NetError("open", "OneDrive", err)
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			defer resp.Body.Close()
			return nil, graphErr("open", p, resp)
		}
	}
	if resp.StatusCode == http.StatusOK && opt.Offset > 0 {
		// 服务端忽略了 Range：跳过前面的字节
		if _, err := io.CopyN(io.Discard, resp.Body, opt.Offset); err != nil {
			resp.Body.Close()
			return nil, oauthflow.NetError("open", "OneDrive", err)
		}
	}
	return &checkedReader{rc: resp.Body, r: io.LimitReader(resp.Body, want), want: want, p: p}, nil
}

// readN 从数据源读 n 字节（size 已知时多读一个字节检查长度）。
func readN(ctx context.Context, p string, r io.Reader, n int64, last bool) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, &vfs.Error{Op: "put", Path: p, Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: err}
	}
	want := n
	if last {
		want = n + 1
	}
	buf := make([]byte, want)
	k, err := io.ReadFull(r, buf)
	switch {
	case err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
	default:
		var ve *vfs.Error
		if errors.As(err, &ve) {
			return nil, err
		}
		return nil, &vfs.Error{Op: "put", Path: p, Kind: vfs.ErrUnavailable, Message: "读取源数据失败", Err: err}
	}
	if int64(k) != n {
		return nil, vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据长度与声明的不符")
	}
	return buf[:k], nil
}

func conflict(overwrite bool) string {
	if overwrite {
		return "replace"
	}
	return "fail"
}

// Put 实现 vfs.Storage。小文件一次 PUT；大文件走上传会话（全部分片完成前文件不可见）。
func (s *Storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrIsDir, "是目录")
	}
	if old, err := s.statDrive(ctx, "put", p, s.drivePath(p)); err == nil {
		if old.isDir() {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrIsDir, "已有同名文件夹")
		}
		if !opt.Overwrite {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrExist, "文件已存在")
		}
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return vfs.Entry{}, err
	}
	size := opt.Size
	var first []byte
	if size < 0 {
		// 大小未知（驱动声明了 NeedSize，引擎一般会先暂存）：能一次装下的小文件仍然直接传
		data, err := io.ReadAll(io.LimitReader(r, smallMax+1))
		if err != nil {
			return vfs.Entry{}, &vfs.Error{Op: "put", Path: p, Kind: vfs.ErrUnavailable, Message: "读取源数据失败", Err: err}
		}
		if int64(len(data)) > smallMax {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrNotSupported, "OneDrive 上传大文件需要预先知道大小")
		}
		first, size = data, int64(len(data))
	}
	if _, err := s.mkdirFull(ctx, "put", p, s.drivePath(vfs.Dir(p))); err != nil {
		return vfs.Entry{}, err
	}
	var it item
	if size <= smallMax {
		data := first
		if data == nil {
			var err error
			if data, err = readN(ctx, p, r, size, true); err != nil {
				return vfs.Entry{}, err
			}
		}
		u := s.ref(p) + "/content?@microsoft.graph.conflictBehavior=" + conflict(opt.Overwrite)
		resp, err := s.call(ctx, "put", p, http.MethodPut, u, data, "application/octet-stream")
		if err != nil {
			return vfs.Entry{}, err
		}
		if err := oauthflow.ReadJSON(resp, 1<<20, &it); err != nil {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrUnavailable, "OneDrive 响应无法解析")
		}
		if opt.Progress != nil {
			opt.Progress(size)
		}
	} else {
		ip, err := s.uploadSession(ctx, p, r, size, opt)
		if err != nil {
			return vfs.Entry{}, err
		}
		it = *ip
	}
	if !opt.ModTime.IsZero() {
		var upd item
		body := map[string]any{"fileSystemInfo": map[string]any{"lastModifiedDateTime": opt.ModTime.UTC().Format(time.RFC3339)}}
		if err := s.jsonCall(ctx, "put", p, http.MethodPatch, s.itemURL(it.ID), body, &upd); err == nil {
			it = upd
		}
	}
	return s.entry(p, &it), nil
}

func (s *Storage) uploadSession(ctx context.Context, p string, r io.Reader, size int64, opt vfs.PutOptions) (*item, error) {
	var sess struct {
		UploadURL string `json:"uploadUrl"`
	}
	body := map[string]any{"item": map[string]any{"@microsoft.graph.conflictBehavior": conflict(opt.Overwrite)}}
	if err := s.jsonCall(ctx, "put", p, http.MethodPost, s.ref(p)+"/createUploadSession", body, &sess); err != nil {
		return nil, err
	}
	if sess.UploadURL == "" || !s.trustedURL(sess.UploadURL) {
		return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "OneDrive 没有返回有效的上传地址")
	}
	ok := false
	defer func() {
		if !ok {
			// 放弃上传会话（尽力而为）：已传的分片由服务端清理，正式路径上不会出现文件
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if req, err := http.NewRequestWithContext(c, http.MethodDelete, sess.UploadURL, nil); err == nil {
				if resp, err := s.hc.Do(req); err == nil {
					resp.Body.Close()
				}
			}
		}
	}()
	var off int64
	for off < size {
		n := min(chunkSize, size-off)
		last := off+n == size
		data, err := readN(ctx, p, r, n, last)
		if err != nil {
			return nil, err
		}
		cr := fmt.Sprintf("bytes %d-%d/%d", off, off+n-1, size)
		resp, err := oauthflow.Do(ctx, s.hc, func() (*http.Request, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPut, sess.UploadURL, bytes.NewReader(data))
			if err != nil {
				return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "上传地址不正确")
			}
			req.ContentLength = int64(len(data))
			req.Header.Set("Content-Range", cr)
			return req, nil
		})
		if err != nil {
			return nil, oauthflow.NetError("put", "OneDrive", err)
		}
		switch {
		case resp.StatusCode == http.StatusAccepted && !last:
			resp.Body.Close()
		case (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated) && last:
			var it item
			if err := oauthflow.ReadJSON(resp, 1<<20, &it); err != nil || it.ID == "" {
				return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "OneDrive 响应无法解析")
			}
			ok = true
			if opt.Progress != nil {
				opt.Progress(size)
			}
			return &it, nil
		default:
			defer resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "OneDrive 上传会话状态异常（HTTP %d）", resp.StatusCode)
			}
			return nil, graphErr("put", p, resp)
		}
		off += n
		if opt.Progress != nil {
			opt.Progress(off)
		}
	}
	return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "OneDrive 上传会话没有完成")
}

// mkdirFull 确保驱动器路径 full 是文件夹（逐级创建），返回它的条目。
func (s *Storage) mkdirFull(ctx context.Context, op, p, full string) (*item, error) {
	it, err := s.statDrive(ctx, op, p, full)
	if err == nil {
		if !it.isDir() {
			return nil, vfs.Errorf(op, p, vfs.ErrExist, "路径上已有同名文件")
		}
		return it, nil
	}
	if !errors.Is(err, vfs.ErrNotExist) || full == "" || full == "/" {
		return nil, err
	}
	parent := path.Dir(full)
	if parent == "/" {
		parent = ""
	}
	if _, err := s.mkdirFull(ctx, op, p, parent); err != nil {
		return nil, err
	}
	var created item
	body := map[string]any{"name": path.Base(full), "folder": map[string]any{}, "@microsoft.graph.conflictBehavior": "fail"}
	err = s.jsonCall(ctx, op, p, http.MethodPost, s.refDrive(parent)+"/children", body, &created)
	if errors.Is(err, vfs.ErrExist) {
		// 并发创建或同名文件
		it, serr := s.statDrive(ctx, op, p, full)
		if serr != nil {
			return nil, serr
		}
		if !it.isDir() {
			return nil, vfs.Errorf(op, p, vfs.ErrExist, "已有同名文件")
		}
		return it, nil
	}
	if err != nil {
		return nil, err
	}
	return &created, nil
}

// Mkdir 实现 vfs.Storage。
func (s *Storage) Mkdir(ctx context.Context, p string) error {
	_, err := s.mkdirFull(ctx, "mkdir", p, s.drivePath(p))
	return err
}

// permanentDelete 永久删除条目；不支持时（返回 false）由调用方退回普通删除（进回收站）。
func (s *Storage) permanentDelete(ctx context.Context, op, p, id string) (bool, error) {
	resp, err := oauthflow.DoAuth(ctx, s.hc, s.src, func(tok string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.itemURL(id)+"/permanentDelete", http.NoBody)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		return req, nil
	})
	if err != nil {
		return false, oauthflow.NetError(op, "OneDrive", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return true, nil
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented:
		return false, nil
	}
	return false, graphErr(op, p, resp)
}

// Remove 实现 vfs.Storage：永久删除（permanentDelete）。驱动器不支持永久删除时退回普通删除，条目进 OneDrive 回收站。
func (s *Storage) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	it, err := s.statDrive(ctx, "remove", p, s.drivePath(p))
	if err != nil {
		return err
	}
	s.mu.Lock()
	noPerm := s.noPermDel
	s.mu.Unlock()
	if !noPerm {
		done, err := s.permanentDelete(ctx, "remove", p, it.ID)
		if err != nil || done {
			return err
		}
		s.mu.Lock()
		s.noPermDel = true
		s.mu.Unlock()
		if s.log != nil {
			s.log.Info("OneDrive 驱动器不支持永久删除，删除的条目会进入 OneDrive 回收站")
		}
	}
	resp, err := s.call(ctx, "remove", p, http.MethodDelete, s.itemURL(it.ID), nil, "")
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// Move 实现 vfs.Mover（PATCH parentReference / name）。
func (s *Storage) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf("move", src, vfs.ErrInvalidPath, "不能移动存储根目录")
	}
	if dst != src && vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf("move", dst, vfs.ErrInvalidPath, "不能把目录移动到自身之下")
	}
	sit, err := s.statDrive(ctx, "move", src, s.drivePath(src))
	if err != nil {
		return vfs.Entry{}, err
	}
	if src == dst {
		return s.entry(dst, sit), nil
	}
	if !strings.EqualFold(src, dst) {
		if err := s.clearTarget(ctx, "move", dst, overwrite); err != nil {
			return vfs.Entry{}, err
		}
	}
	pit, err := s.mkdirFull(ctx, "move", dst, s.drivePath(vfs.Dir(dst)))
	if err != nil {
		return vfs.Entry{}, err
	}
	var out item
	body := map[string]any{"parentReference": map[string]any{"id": pit.ID}, "name": vfs.Base(dst)}
	if err := s.jsonCall(ctx, "move", src, http.MethodPatch, s.itemURL(sit.ID)+"?@microsoft.graph.conflictBehavior=fail", body, &out); err != nil {
		return vfs.Entry{}, err
	}
	return s.entry(dst, &out), nil
}

// clearTarget 处理目标已存在：不覆盖时报 ErrExist，覆盖时先删除。
func (s *Storage) clearTarget(ctx context.Context, op, dst string, overwrite bool) error {
	_, err := s.statDrive(ctx, op, dst, s.drivePath(dst))
	switch {
	case errors.Is(err, vfs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !overwrite:
		return vfs.Errorf(op, dst, vfs.ErrExist, "目标已存在")
	}
	return s.Remove(ctx, dst)
}

// Copy 实现 vfs.Copier（服务端异步复制，轮询进度地址直到完成）。
func (s *Storage) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf("copy", src, vfs.ErrInvalidPath, "不能复制存储根目录")
	}
	if vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf("copy", dst, vfs.ErrInvalidPath, "不能把目录复制到自身之下")
	}
	sit, err := s.statDrive(ctx, "copy", src, s.drivePath(src))
	if err != nil {
		return vfs.Entry{}, err
	}
	if err := s.clearTarget(ctx, "copy", dst, overwrite); err != nil {
		return vfs.Entry{}, err
	}
	pit, err := s.mkdirFull(ctx, "copy", dst, s.drivePath(vfs.Dir(dst)))
	if err != nil {
		return vfs.Entry{}, err
	}
	driveID := pit.ParentReference.DriveID
	if driveID == "" {
		if driveID, _, err = s.driveMeta(ctx); err != nil {
			return vfs.Entry{}, err
		}
	}
	body, _ := json.Marshal(map[string]any{"parentReference": map[string]any{"driveId": driveID, "id": pit.ID}, "name": vfs.Base(dst)})
	resp, err := s.call(ctx, "copy", src, http.MethodPost, s.itemURL(sit.ID)+"/copy?@microsoft.graph.conflictBehavior=fail", body, "application/json")
	if err != nil {
		return vfs.Entry{}, err
	}
	monitor := resp.Header.Get("Location")
	resp.Body.Close()
	if monitor != "" {
		if !s.trustedURL(monitor) {
			return vfs.Entry{}, vfs.Errorf("copy", src, vfs.ErrUnavailable, "OneDrive 返回了异常的复制进度地址")
		}
		if err := s.waitCopy(ctx, src, monitor); err != nil {
			return vfs.Entry{}, err
		}
	}
	return s.Stat(ctx, dst)
}

// waitCopy 轮询复制进度（进度地址不需要令牌；完成时可能 303 跳到新条目，不跟随）。
func (s *Storage) waitCopy(ctx context.Context, p, monitor string) error {
	hc := *s.hc
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	deadline := time.Now().Add(copyWait)
	wait := 200 * time.Millisecond
	for {
		resp, err := oauthflow.Do(ctx, &hc, func() (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodGet, monitor, nil)
		})
		if err != nil {
			return oauthflow.NetError("copy", "OneDrive", err)
		}
		if resp.StatusCode == http.StatusSeeOther || resp.StatusCode == http.StatusFound {
			resp.Body.Close()
			return nil
		}
		var st struct {
			Status string `json:"status"`
			Error  *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		code := resp.StatusCode
		_ = oauthflow.ReadJSON(resp, 1<<20, &st)
		switch {
		case st.Status == "completed":
			return nil
		case st.Status == "failed" || code >= 400:
			msg := ""
			if st.Error != nil {
				msg = st.Error.Code + " " + oauthflow.Clip(st.Error.Message)
				if st.Error.Code == "nameAlreadyExists" {
					return vfs.Errorf("copy", p, vfs.ErrExist, "目标已存在")
				}
			}
			return vfs.Errorf("copy", p, vfs.ErrUnavailable, "OneDrive 服务端复制失败 %s", msg)
		}
		if time.Now().After(deadline) {
			return vfs.Errorf("copy", p, vfs.ErrUnavailable, "OneDrive 服务端复制超时")
		}
		if err := oauthflow.Sleep(ctx, wait); err != nil {
			return &vfs.Error{Op: "copy", Path: p, Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: err}
		}
		wait = min(wait*2, 5*time.Second)
	}
}

// Close 实现 vfs.Storage。
func (s *Storage) Close() error { return nil }
