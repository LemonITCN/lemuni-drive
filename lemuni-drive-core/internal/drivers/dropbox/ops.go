package dropbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 上传参数（测试里改小）。
var (
	// singleMax 以内且大小已知的文件用一次 upload；更大或大小未知的用上传会话。文档上限 150 MiB，这里按内存占用取小。
	singleMax int64 = 8 << 20
	// chunkSize 是上传会话每片的大小（4 MiB 的整数倍，不超过 150 MiB）。
	chunkSize int64 = 8 << 20
)

func (s *Storage) meta(ctx context.Context, op, p string) (*metadata, error) {
	if s.dbxPath(p) == "" {
		return &metadata{Tag: "folder", Name: "/"}, nil
	}
	var m metadata
	if err := s.rpc(ctx, op, p, "files/get_metadata", map[string]any{"path": s.dbxPath(p)}, &m); err != nil {
		return nil, err
	}
	if m.Tag == "deleted" {
		return nil, vfs.Errorf(op, p, vfs.ErrNotExist, "文件或目录不存在")
	}
	return &m, nil
}

// Stat 实现 vfs.Storage。
func (s *Storage) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	m, err := s.meta(ctx, "stat", p)
	if err != nil {
		return vfs.Entry{}, err
	}
	if p == "/" && !m.isDir() {
		return vfs.Entry{}, vfs.Errorf("stat", p, vfs.ErrInvalidConfig, "根目录不是文件夹")
	}
	return s.entry(p, m), nil
}

type listResp struct {
	Entries []metadata `json:"entries"`
	Cursor  string     `json:"cursor"`
	HasMore bool       `json:"has_more"`
}

const cursorPrefix = "dbx1:"

// List 实现 vfs.Storage。游标是 list_folder 返回的 cursor。
func (s *Storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	var lr listResp
	var err error
	if opt.Cursor != "" {
		c, ok := strings.CutPrefix(opt.Cursor, cursorPrefix)
		if !ok || c == "" || len(c) > 8192 {
			return vfs.ListPage{}, vfs.Errorf("list", dir, vfs.ErrInvalidPath, "分页游标无效")
		}
		err = s.rpc(ctx, "list", dir, "files/list_folder/continue", map[string]any{"cursor": c}, &lr)
	} else {
		limit := opt.Limit
		if limit <= 0 || limit > 2000 {
			limit = 1000
		}
		err = s.rpc(ctx, "list", dir, "files/list_folder", map[string]any{"path": s.dbxPath(dir), "limit": limit}, &lr)
	}
	if err != nil {
		return vfs.ListPage{}, err
	}
	pg := vfs.ListPage{Entries: make([]vfs.Entry, 0, len(lr.Entries))}
	for i := range lr.Entries {
		m := &lr.Entries[i]
		if m.Tag != "file" && m.Tag != "folder" || vfs.ValidName(m.Name) != nil {
			continue
		}
		pg.Entries = append(pg.Entries, s.entry(vfs.Join(dir, m.Name), m))
	}
	if lr.HasMore && lr.Cursor != "" {
		pg.Next = cursorPrefix + lr.Cursor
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
	if err == io.EOF && c.got != c.want {
		return n, vfs.Errorf("open", c.p, vfs.ErrUnavailable, "读取中断：应读 %d 字节，实际 %d 字节", c.want, c.got)
	}
	if err != nil && err != io.EOF {
		return n, oauthflow.NetError("open", "Dropbox", err)
	}
	return n, err
}

func (c *checkedReader) Close() error { return c.rc.Close() }

// Open 实现 vfs.Storage（files/download + Range）。
func (s *Storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	if opt.Offset < 0 {
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidPath, "读取起点不能为负")
	}
	m, err := s.meta(ctx, "open", p)
	if err != nil {
		return nil, err
	}
	if m.isDir() {
		return nil, vfs.Errorf("open", p, vfs.ErrIsDir, "是目录")
	}
	want := max(m.Size-opt.Offset, 0)
	if opt.Length >= 0 && opt.Length < want {
		want = opt.Length
	}
	if want == 0 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	// 按 rev 下载，保证区间都来自同一个版本
	arg := map[string]any{"path": "rev:" + m.Rev}
	if m.Rev == "" {
		arg["path"] = s.dbxPath(p)
	}
	hdr := http.Header{"Range": {fmt.Sprintf("bytes=%d-%d", opt.Offset, opt.Offset+want-1)}}
	resp, err := s.content(ctx, "open", p, "files/download", arg, nil, hdr)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK && opt.Offset > 0 {
		if _, err := io.CopyN(io.Discard, resp.Body, opt.Offset); err != nil {
			resp.Body.Close()
			return nil, oauthflow.NetError("open", "Dropbox", err)
		}
	}
	return &checkedReader{rc: resp.Body, r: io.LimitReader(resp.Body, want), want: want, p: p}, nil
}

// srcErr 包装数据源读取失败。
func srcErr(p string, err error) error {
	var ve *vfs.Error
	if errors.As(err, &ve) {
		return err
	}
	return &vfs.Error{Op: "put", Path: p, Kind: vfs.ErrUnavailable, Message: "读取源数据失败", Err: err}
}

// readChunk 读至多 n 字节；返回的 eof 表示数据源已经读完。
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
	return nil, false, srcErr(p, err)
}

func (s *Storage) commitInfo(p string, opt vfs.PutOptions) map[string]any {
	c := map[string]any{"path": s.dbxPath(p), "mode": "add", "autorename": false, "mute": true, "strict_conflict": false}
	if opt.Overwrite {
		c["mode"] = "overwrite"
	}
	if !opt.ModTime.IsZero() {
		c["client_modified"] = opt.ModTime.UTC().Format("2006-01-02T15:04:05Z")
	}
	return c
}

// Put 实现 vfs.Storage。小文件一次 upload；大文件或大小未知时走上传会话（finish 之前文件不可见）。
func (s *Storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrIsDir, "是目录")
	}
	if old, err := s.meta(ctx, "put", p); err == nil {
		if old.isDir() {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrIsDir, "已有同名文件夹")
		}
		if !opt.Overwrite {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrExist, "文件已存在")
		}
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return vfs.Entry{}, err
	}
	var m metadata
	if opt.Size >= 0 && opt.Size <= singleMax {
		data, eof, err := readChunk(ctx, p, r, opt.Size+1)
		if err != nil {
			return vfs.Entry{}, err
		}
		if !eof || int64(len(data)) != opt.Size {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据长度与声明的 %d 不符", opt.Size)
		}
		resp, err := s.content(ctx, "put", p, "files/upload", s.commitInfo(p, opt), data, nil)
		if err != nil {
			return vfs.Entry{}, err
		}
		if err := oauthflow.ReadJSON(resp, 1<<20, &m); err != nil {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrUnavailable, "Dropbox 响应无法解析")
		}
		if opt.Progress != nil {
			opt.Progress(opt.Size)
		}
	} else {
		mp, err := s.uploadSession(ctx, p, r, opt)
		if err != nil {
			return vfs.Entry{}, err
		}
		m = *mp
	}
	return s.entry(p, &m), nil
}

// uploadSession 分片上传：start（带第一片）→ append_v2 … → finish（带最后一片并提交）。
// 中途失败时不 finish，会话 7 天后由 Dropbox 清理，正式路径上不会出现文件。
func (s *Storage) uploadSession(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (*metadata, error) {
	var off int64
	next := func() ([]byte, bool, error) {
		if opt.Size < 0 {
			return readChunk(ctx, p, r, chunkSize)
		}
		n := min(chunkSize, opt.Size-off)
		data, _, err := readChunk(ctx, p, r, n)
		if err != nil {
			return nil, false, err
		}
		if int64(len(data)) < n {
			return nil, false, vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据长度与声明的 %d 不符", opt.Size)
		}
		if off+n < opt.Size {
			return data, false, nil
		}
		// 正好读完声明的长度：确认数据源没有多余数据
		extra, _, err := readChunk(ctx, p, r, 1)
		if err != nil {
			return nil, false, err
		}
		if len(extra) > 0 {
			return nil, false, vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据比声明的长度 %d 多", opt.Size)
		}
		return data, true, nil
	}
	data, eof, err := next()
	if err != nil {
		return nil, err
	}
	var start struct {
		SessionID string `json:"session_id"`
	}
	resp, err := s.content(ctx, "put", p, "files/upload_session/start", map[string]any{"close": false}, data, nil)
	if err != nil {
		return nil, err
	}
	if err := oauthflow.ReadJSON(resp, 1<<20, &start); err != nil || start.SessionID == "" {
		return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "Dropbox 没有返回上传会话")
	}
	off = int64(len(data))
	if opt.Progress != nil {
		opt.Progress(off)
	}
	var last []byte
	for !eof {
		data, eof, err = next()
		if err != nil {
			return nil, err
		}
		if eof {
			last = data // 最后一片随 finish 一起提交
			break
		}
		cursor := map[string]any{"session_id": start.SessionID, "offset": off}
		if err := s.appendChunk(ctx, p, cursor, data); err != nil {
			return nil, err
		}
		off += int64(len(data))
		if opt.Progress != nil {
			opt.Progress(off)
		}
	}
	if last == nil {
		last = []byte{}
	}
	arg := map[string]any{"cursor": map[string]any{"session_id": start.SessionID, "offset": off}, "commit": s.commitInfo(p, opt)}
	resp, err = s.content(ctx, "put", p, "files/upload_session/finish", arg, last, nil)
	if err != nil {
		return nil, err
	}
	var m metadata
	if err := oauthflow.ReadJSON(resp, 1<<20, &m); err != nil {
		return nil, vfs.Errorf("put", p, vfs.ErrUnavailable, "Dropbox 响应无法解析")
	}
	if opt.Progress != nil {
		opt.Progress(off + int64(len(last)))
	}
	return &m, nil
}

// appendChunk 追加一片。重试后服务端报 incorrect_offset 且正确的偏移已经包含这一片时，说明上一次其实成功了。
func (s *Storage) appendChunk(ctx context.Context, p string, cursor map[string]any, data []byte) error {
	a, _ := headerJSON(map[string]any{"cursor": cursor, "close": false})
	resp, err := s.send(ctx, "put", s.ep.Content+"/2/files/upload_session/append_v2", data,
		http.Header{"Dropbox-API-Arg": {a}, "Content-Type": {"application/octet-stream"}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	ae := readAPIError(resp)
	if strings.Contains(ae.Summary, "incorrect_offset") {
		var e struct {
			CorrectOffset int64 `json:"correct_offset"`
		}
		_ = json.Unmarshal(ae.Error, &e)
		if want := cursor["offset"].(int64) + int64(len(data)); e.CorrectOffset == want {
			return nil
		}
	}
	return ae.toVFS("put", p)
}

// Mkdir 实现 vfs.Storage（create_folder_v2 会自动创建父目录）。
func (s *Storage) Mkdir(ctx context.Context, p string) error {
	if s.dbxPath(p) == "" {
		return nil
	}
	if m, err := s.meta(ctx, "mkdir", p); err == nil {
		if m.isDir() {
			return nil
		}
		return vfs.Errorf("mkdir", p, vfs.ErrExist, "已有同名文件")
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return err
	}
	err := s.rpc(ctx, "mkdir", p, "files/create_folder_v2", map[string]any{"path": s.dbxPath(p), "autorename": false}, nil)
	if errors.Is(err, vfs.ErrExist) {
		// 并发创建，或路径上有同名文件
		m, serr := s.meta(ctx, "mkdir", p)
		if serr == nil && m.isDir() {
			return nil
		}
		return vfs.Errorf("mkdir", p, vfs.ErrExist, "路径上已有同名文件")
	}
	return err
}

// Remove 实现 vfs.Storage：先试 permanently_delete（只有 Dropbox Business 团队可用），
// 不可用时退回 delete_v2（条目进 Dropbox「已删除的文件」，按账户的保留期自动清除）。
func (s *Storage) Remove(ctx context.Context, p string) error {
	if s.dbxPath(p) == "" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	if _, err := s.meta(ctx, "remove", p); err != nil {
		return err
	}
	if s.tryPermanentDelete(ctx, p, s.dbxPath(p)) {
		return nil
	}
	return s.rpc(ctx, "remove", p, "files/delete_v2", map[string]any{"path": s.dbxPath(p)}, nil)
}

// tryPermanentDelete 尝试永久删除；返回 false 表示账户不支持（之后不再尝试）。
func (s *Storage) tryPermanentDelete(ctx context.Context, p, full string) bool {
	s.mu.Lock()
	no := s.noPermDel
	s.mu.Unlock()
	if no {
		return false
	}
	ae, err := s.rpcRaw(ctx, "remove", "files/permanently_delete", map[string]any{"path": full}, nil)
	if err == nil && ae == nil {
		return true
	}
	if err == nil && ae != nil && (ae.status == http.StatusBadRequest || ae.status == http.StatusForbidden || ae.status == http.StatusConflict) &&
		!strings.Contains(ae.Summary, "not_found") {
		s.mu.Lock()
		s.noPermDel = true
		s.mu.Unlock()
		if s.log != nil {
			s.log.Info("Dropbox 账户不支持永久删除，删除的条目进入 Dropbox「已删除的文件」")
		}
	}
	return false
}

// prepareTarget 处理目标已存在：不覆盖时报 ErrExist，覆盖时先删除。
func (s *Storage) prepareTarget(ctx context.Context, op, src, dst string, overwrite bool) error {
	if strings.EqualFold(src, dst) {
		return nil // 只改大小写
	}
	_, err := s.meta(ctx, op, dst)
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

type relocResult struct {
	Metadata metadata `json:"metadata"`
}

func (s *Storage) relocate(ctx context.Context, op, endpoint, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == "/" || dst == "/" {
		return vfs.Entry{}, vfs.Errorf(op, src, vfs.ErrInvalidPath, "不能%s存储根目录", map[string]string{"move": "移动", "copy": "复制"}[op])
	}
	if dst != src && vfs.IsUnder(dst, src) {
		return vfs.Entry{}, vfs.Errorf(op, dst, vfs.ErrInvalidPath, "不能把目录放到自身之下")
	}
	m, err := s.meta(ctx, op, src)
	if err != nil {
		return vfs.Entry{}, err
	}
	if src == dst {
		if op == "copy" {
			return vfs.Entry{}, vfs.Errorf(op, dst, vfs.ErrExist, "目标已存在")
		}
		return s.entry(dst, m), nil
	}
	if err := s.prepareTarget(ctx, op, src, dst, overwrite); err != nil {
		return vfs.Entry{}, err
	}
	var res relocResult
	in := map[string]any{"from_path": s.dbxPath(src), "to_path": s.dbxPath(dst), "autorename": false, "allow_ownership_transfer": false}
	if err := s.rpc(ctx, op, src, endpoint, in, &res); err != nil {
		return vfs.Entry{}, err
	}
	return s.entry(dst, &res.Metadata), nil
}

// Move 实现 vfs.Mover（move_v2，自动创建父目录）。
func (s *Storage) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return s.relocate(ctx, "move", "files/move_v2", src, dst, overwrite)
}

// Copy 实现 vfs.Copier（copy_v2）。
func (s *Storage) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	return s.relocate(ctx, "copy", "files/copy_v2", src, dst, overwrite)
}

// Link 实现 vfs.Linker（get_temporary_link，有效期 4 小时）。
func (s *Storage) Link(ctx context.Context, p string, opt vfs.LinkOptions) (vfs.Link, error) {
	m, err := s.meta(ctx, "link", p)
	if err != nil {
		return vfs.Link{}, err
	}
	if m.isDir() {
		return vfs.Link{}, vfs.Errorf("link", p, vfs.ErrIsDir, "是目录")
	}
	var res struct {
		Link string `json:"link"`
	}
	if err := s.rpc(ctx, "link", p, "files/get_temporary_link", map[string]any{"path": s.dbxPath(p)}, &res); err != nil {
		return vfs.Link{}, err
	}
	if res.Link == "" {
		return vfs.Link{}, vfs.Errorf("link", p, vfs.ErrUnavailable, "Dropbox 没有返回下载地址")
	}
	return vfs.Link{URL: res.Link, Expires: s.now().Add(4 * time.Hour)}, nil
}

// Quota 实现 vfs.Quotaer（users/get_space_usage）。
func (s *Storage) Quota(ctx context.Context) (vfs.Quota, error) {
	var u struct {
		Used       int64 `json:"used"`
		Allocation struct {
			Tag       string `json:".tag"`
			Allocated int64  `json:"allocated"`
			Used      int64  `json:"used"`
		} `json:"allocation"`
	}
	if err := s.rpc(ctx, "quota", "/", "users/get_space_usage", nil, &u); err != nil {
		return vfs.Quota{}, err
	}
	q := vfs.Quota{Used: u.Used, Total: -1, Free: -1, Trash: -1}
	if u.Allocation.Allocated > 0 {
		q.Total = u.Allocation.Allocated
		used := u.Used
		if u.Allocation.Tag == "team" && u.Allocation.Used > 0 {
			used = u.Allocation.Used
		}
		q.Free = max(q.Total-used, 0)
	}
	return q, nil
}

// Search 实现 vfs.Searcher（search_v2，只按文件名）。
func (s *Storage) Search(ctx context.Context, q vfs.SearchQuery) (vfs.ListPage, error) {
	if strings.TrimSpace(q.Name) == "" {
		return vfs.ListPage{}, vfs.Errorf("search", q.Dir, vfs.ErrNotSupported, "Dropbox 搜索需要关键字")
	}
	dir := q.Dir
	if dir == "" {
		dir = "/"
	}
	var res struct {
		Matches []struct {
			Metadata struct {
				Metadata metadata `json:"metadata"`
			} `json:"metadata"`
		} `json:"matches"`
		HasMore bool   `json:"has_more"`
		Cursor  string `json:"cursor"`
	}
	var err error
	if q.Cursor != "" {
		c, ok := strings.CutPrefix(q.Cursor, cursorPrefix)
		if !ok || c == "" {
			return vfs.ListPage{}, vfs.Errorf("search", dir, vfs.ErrInvalidPath, "分页游标无效")
		}
		err = s.rpc(ctx, "search", dir, "files/search/continue_v2", map[string]any{"cursor": c}, &res)
	} else {
		limit := q.Limit
		if limit <= 0 || limit > 1000 {
			limit = 100
		}
		opts := map[string]any{"max_results": limit, "filename_only": true}
		if p := s.dbxPath(dir); p != "" {
			opts["path"] = p
		}
		err = s.rpc(ctx, "search", dir, "files/search_v2", map[string]any{"query": q.Name, "options": opts}, &res)
	}
	if err != nil {
		return vfs.ListPage{}, err
	}
	pg := vfs.ListPage{Entries: []vfs.Entry{}}
	for i := range res.Matches {
		m := &res.Matches[i].Metadata.Metadata
		if m.Tag != "file" && m.Tag != "folder" {
			continue
		}
		rp, ok := s.relPath(m.PathDisplay)
		if !ok || !vfs.IsUnder(rp, dir) || rp == dir {
			continue
		}
		if !q.Recursive && vfs.Dir(rp) != dir {
			continue
		}
		pg.Entries = append(pg.Entries, s.entry(rp, m))
	}
	if res.HasMore && res.Cursor != "" {
		pg.Next = cursorPrefix + res.Cursor
	}
	return pg, nil
}

// ---------------- 回收站 ----------------

// trashRef 是回收站条目的标识：版本号 + 路径。
type trashRef struct {
	Rev  string `json:"r"`
	Path string `json:"p"`
}

// Trash 实现 vfs.Trasher：文件用 delete_v2 删除（进 Dropbox「已删除的文件」），按版本号恢复。
// 文件夹不能按版本恢复，返回 ErrNotSupported，引擎改用 /.lemuni-trash。
func (s *Storage) Trash(ctx context.Context, p string) (string, error) {
	if p == "/" {
		return "", vfs.Errorf("trash", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	m, err := s.meta(ctx, "trash", p)
	if err != nil {
		return "", err
	}
	if m.isDir() || m.Rev == "" {
		return "", vfs.Errorf("trash", p, vfs.ErrNotSupported, "Dropbox 文件夹不能通过接口恢复")
	}
	if err := s.rpc(ctx, "trash", p, "files/delete_v2", map[string]any{"path": s.dbxPath(p)}, nil); err != nil {
		return "", err
	}
	raw, _ := json.Marshal(trashRef{Rev: m.Rev, Path: s.dbxPath(p)})
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func parseTrashRef(id string) (trashRef, error) {
	raw, err := base64.RawURLEncoding.DecodeString(id)
	var r trashRef
	if err == nil {
		err = json.Unmarshal(raw, &r)
	}
	if err != nil || r.Rev == "" || !strings.HasPrefix(r.Path, "/") || len(r.Rev) > 64 {
		return trashRef{}, vfs.Errorf("restore", "", vfs.ErrInvalidPath, "回收站条目标识不正确")
	}
	return r, nil
}

// Restore 实现 vfs.Trasher（files/restore）。原位置已有文件时报 ErrExist。
func (s *Storage) Restore(ctx context.Context, id string) error {
	r, err := parseTrashRef(id)
	if err != nil {
		return err
	}
	rp, _ := s.relPath(r.Path)
	var cur metadata
	if err := s.rpc(ctx, "restore", rp, "files/get_metadata", map[string]any{"path": r.Path}, &cur); err == nil && cur.Tag != "deleted" {
		return vfs.Errorf("restore", rp, vfs.ErrExist, "原位置已有同名条目")
	} else if err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return err
	}
	return s.rpc(ctx, "restore", rp, "files/restore", map[string]any{"path": r.Path, "rev": r.Rev}, nil)
}

// Purge 实现 vfs.Trasher。只有原位置上没有新文件时才调 permanently_delete（它按路径删除，会删掉同名的新文件）；
// 账户不支持永久删除时（个人账户）条目留在「已删除的文件」里由 Dropbox 到期清除，这里视为完成。
func (s *Storage) Purge(ctx context.Context, id string) error {
	r, err := parseTrashRef(id)
	if err != nil {
		return err
	}
	rp, _ := s.relPath(r.Path)
	var cur metadata
	if err := s.rpc(ctx, "purge", rp, "files/get_metadata", map[string]any{"path": r.Path}, &cur); err == nil && cur.Tag != "deleted" {
		return nil // 原位置已经是别的文件
	} else if err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return err
	}
	s.tryPermanentDelete(ctx, rp, r.Path)
	return nil
}

// ---------------- 分享 ----------------

type sharedLink struct {
	URL       string    `json:"url"`
	PathLower string    `json:"path_lower"`
	Expires   time.Time `json:"expires"`
}

// CreateShare 实现 vfs.Sharer（create_shared_link_with_settings）。有效期与提取码需要付费账户。一次只能分享一个条目。
func (s *Storage) CreateShare(ctx context.Context, paths []string, opt vfs.ShareOptions) (vfs.Share, error) {
	if len(paths) != 1 {
		return vfs.Share{}, vfs.Errorf("share", "", vfs.ErrNotSupported, "Dropbox 一次只能分享一个文件或文件夹")
	}
	p := paths[0]
	settings := map[string]any{"audience": "public", "access": "viewer"}
	if opt.Expires > 0 {
		settings["expires"] = s.now().Add(opt.Expires).UTC().Format("2006-01-02T15:04:05Z")
	}
	if opt.Password != "" {
		settings["require_password"] = true
		settings["link_password"] = opt.Password
	}
	var link sharedLink
	ae, err := s.rpcRaw(ctx, "share", "sharing/create_shared_link_with_settings", map[string]any{"path": s.dbxPath(p), "settings": settings}, &link)
	if err != nil {
		return vfs.Share{}, err
	}
	if ae != nil {
		if !strings.Contains(ae.Summary, "shared_link_already_exists") {
			return vfs.Share{}, ae.toVFS("share", p)
		}
		// 已经有分享链接：错误里带着现有链接的信息
		var e struct {
			Exists struct {
				Metadata sharedLink `json:"metadata"`
			} `json:"shared_link_already_exists"`
		}
		_ = json.Unmarshal(ae.Error, &e)
		if e.Exists.Metadata.URL == "" {
			return vfs.Share{}, vfs.Errorf("share", p, vfs.ErrExist, "已经有分享链接")
		}
		link = e.Exists.Metadata
	}
	return vfs.Share{ID: link.URL, URL: link.URL, Password: opt.Password, Paths: []string{p}, Expires: link.Expires, Created: s.now()}, nil
}

// ListShares 实现 vfs.Sharer（list_shared_links，只返回根目录下的）。
func (s *Storage) ListShares(ctx context.Context) ([]vfs.Share, error) {
	out := []vfs.Share{}
	cursor := ""
	for i := 0; i < 100; i++ {
		in := map[string]any{}
		if cursor != "" {
			in["cursor"] = cursor
		}
		var res struct {
			Links   []sharedLink `json:"links"`
			HasMore bool         `json:"has_more"`
			Cursor  string       `json:"cursor"`
		}
		if err := s.rpc(ctx, "share", "", "sharing/list_shared_links", in, &res); err != nil {
			return nil, err
		}
		for _, l := range res.Links {
			rp, ok := s.relPath(l.PathLower)
			if !ok || l.PathLower == "" {
				continue
			}
			out = append(out, vfs.Share{ID: l.URL, URL: l.URL, Paths: []string{rp}, Expires: l.Expires})
		}
		if !res.HasMore || res.Cursor == "" {
			break
		}
		cursor = res.Cursor
	}
	return out, nil
}

// CancelShare 实现 vfs.Sharer（revoke_shared_link，标识就是链接地址）。
func (s *Storage) CancelShare(ctx context.Context, id string) error {
	if !strings.HasPrefix(id, "https://") || len(id) > 2048 {
		return vfs.Errorf("share", "", vfs.ErrInvalidPath, "分享标识不正确")
	}
	err := s.rpc(ctx, "share", "", "sharing/revoke_shared_link", map[string]any{"url": id}, nil)
	if errors.Is(err, vfs.ErrNotExist) {
		return nil
	}
	return err
}

// Test 实现 vfs.Tester。
func (s *Storage) Test(ctx context.Context) error {
	if _, err := s.account(ctx); err != nil {
		return err
	}
	_, err := s.Stat(ctx, "/")
	if errors.Is(err, vfs.ErrNotExist) {
		return vfs.Errorf("test", "/", vfs.ErrNotExist, "根目录 %s 不存在", s.root)
	}
	return err
}

// NativeTrash 见 vfs.NativeTrashChecker：只有文件能进 Dropbox 回收站后再恢复，文件夹走模拟回收站。
func (s *Storage) NativeTrash(ctx context.Context, p string) bool {
	if p == "/" {
		return false
	}
	m, err := s.meta(ctx, "trash", p)
	return err == nil && !m.isDir() && m.Rev != ""
}
