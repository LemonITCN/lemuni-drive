package aliyundrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var (
	_ vfs.Storage  = (*storage)(nil)
	_ vfs.Mover    = (*storage)(nil)
	_ vfs.Copier   = (*storage)(nil)
	_ vfs.Linker   = (*storage)(nil)
	_ vfs.Quotaer  = (*storage)(nil)
	_ vfs.Searcher = (*storage)(nil)
	_ vfs.Trasher  = (*storage)(nil)
	_ vfs.Sharer   = (*storage)(nil)
	_ vfs.Hasher   = (*storage)(nil)
	_ vfs.Tester   = (*storage)(nil)
)

const listLimit = 100

// ---------- drive ----------

// drive 返回要操作的 drive_id（首次调用时查询账号信息）。
func (s *storage) drive(ctx context.Context) (string, error) {
	s.driveMu.Lock()
	defer s.driveMu.Unlock()
	if s.driveID != "" {
		return s.driveID, nil
	}
	var u struct {
		UserID          string `json:"user_id"`
		DefaultDriveID  string `json:"default_drive_id"`
		ResourceDriveID string `json:"resource_drive_id"`
		BackupDriveID   string `json:"backup_drive_id"`
	}
	if err := s.call(ctx, "drive", "", s.path(opUser), map[string]any{}, &u, true); err != nil {
		return "", err
	}
	id := u.BackupDriveID
	if id == "" {
		id = u.DefaultDriveID
	}
	if s.driveSel == driveResource {
		id = u.ResourceDriveID
		if id == "" {
			return "", vfs.Errorf("drive", "", vfs.ErrInvalidConfig, "该账号没有资源库空间")
		}
	}
	if id == "" {
		return "", vfs.Errorf("drive", "", vfs.ErrUnavailable, "阿里云盘没有返回 drive_id")
	}
	s.driveID = id
	return id, nil
}

// ---------- 寻址 ----------

func (s *storage) rootFile() afile {
	return afile{FileID: s.rootID, Type: "folder"}
}

func (s *storage) get(ctx context.Context, p, id string) (afile, error) {
	d, err := s.drive(ctx)
	if err != nil {
		return afile{}, err
	}
	var f afile
	err = s.call(ctx, "stat", p, s.path(opGet), map[string]any{"drive_id": d, "file_id": id}, &f, true)
	return f, err
}

// resolve 把路径解析成文件信息（优先用缓存）。
func (s *storage) resolve(ctx context.Context, p string) (afile, error) {
	if p == "/" {
		return s.rootFile(), nil
	}
	if f, ok := s.cache.get(p); ok {
		return f, nil
	}
	parent, err := s.resolve(ctx, vfs.Dir(p))
	if err != nil {
		if errors.Is(err, vfs.ErrNotExist) {
			return afile{}, vfs.Wrap("stat", p, vfs.ErrNotExist, nil)
		}
		return afile{}, err
	}
	if !parent.isDir() {
		return afile{}, vfs.Errorf("stat", p, vfs.ErrNotExist, "上级路径不是目录")
	}
	return s.findChild(ctx, vfs.Dir(p), parent.FileID, vfs.Base(p))
}

// resolveFresh 与 resolve 相同，但缓存命中时用 file_id 再确认一次（防止别的客户端改名 / 删除）。
func (s *storage) resolveFresh(ctx context.Context, p string) (afile, error) {
	if p == "/" {
		return s.rootFile(), nil
	}
	if f, ok := s.cache.get(p); ok {
		g, err := s.get(ctx, p, f.FileID)
		if err == nil && g.Name == vfs.Base(p) && (f.ParentFileID == "" || g.ParentFileID == f.ParentFileID) {
			s.cache.put(p, g)
			return g, nil
		}
		if err != nil && !errors.Is(err, vfs.ErrNotExist) {
			return afile{}, err
		}
		s.cache.invalidate(p)
	}
	return s.resolve(ctx, p)
}

// findChild 在父目录里找名为 name 的子项，并把列到的子项都放进缓存。
func (s *storage) findChild(ctx context.Context, dir, parentID, name string) (afile, error) {
	p := vfs.Join(dir, name)
	if !s.isWeb() && s.rootID == "root" {
		d, err := s.drive(ctx)
		if err != nil {
			return afile{}, err
		}
		var f afile
		err = s.call(ctx, "stat", p, s.path(opGetByPath), map[string]any{"drive_id": d, "file_path": p}, &f, true)
		if err != nil {
			return afile{}, err
		}
		s.cache.put(p, f)
		return f, nil
	}
	marker := ""
	var found *afile
	for i := 0; i < 100000; i++ {
		items, next, err := s.listPage(ctx, dir, parentID, marker, listLimit)
		if err != nil {
			return afile{}, err
		}
		for j := range items {
			if items[j].Name == name && found == nil {
				f := items[j]
				found = &f
			}
		}
		if found != nil {
			return *found, nil
		}
		if next == "" {
			break
		}
		marker = next
	}
	return afile{}, vfs.Wrap("stat", p, vfs.ErrNotExist, nil)
}

// listPage 列一页并缓存子项。
func (s *storage) listPage(ctx context.Context, dir, parentID, marker string, limit int) ([]afile, string, error) {
	d, err := s.drive(ctx)
	if err != nil {
		return nil, "", err
	}
	body := map[string]any{
		"drive_id":        d,
		"parent_file_id":  parentID,
		"limit":           limit,
		"order_by":        "name",
		"order_direction": "ASC",
	}
	if marker != "" {
		body["marker"] = marker
	}
	if s.isWeb() {
		body["fields"] = "*"
	}
	var r struct {
		Items      []afile `json:"items"`
		NextMarker string  `json:"next_marker"`
	}
	if err := s.call(ctx, "list", dir, s.path(opList), body, &r, true); err != nil {
		if errors.Is(err, vfs.ErrNotExist) {
			s.cache.invalidate(dir)
		}
		return nil, "", err
	}
	for _, f := range r.Items {
		s.cache.put(vfs.Join(dir, f.Name), f)
	}
	return r.Items, r.NextMarker, nil
}

// ---------- Storage ----------

func (s *storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	var (
		f   afile
		err error
	)
	if opt.Refresh {
		f, err = s.resolveFresh(ctx, dir)
	} else {
		f, err = s.resolve(ctx, dir)
	}
	if err != nil {
		return vfs.ListPage{}, relabel(err, "list", dir)
	}
	if !f.isDir() {
		return vfs.ListPage{}, vfs.Wrap("list", dir, vfs.ErrNotDir, nil)
	}
	limit := opt.Limit
	if limit <= 0 || limit > listLimit {
		limit = listLimit
	}
	if opt.Refresh && opt.Cursor == "" {
		s.cache.invalidateChildrenOf(dir)
	}
	items, next, err := s.listPage(ctx, dir, f.FileID, opt.Cursor, limit)
	if err != nil {
		return vfs.ListPage{}, err
	}
	pg := vfs.ListPage{Next: next, Entries: make([]vfs.Entry, 0, len(items))}
	for _, it := range items {
		pg.Entries = append(pg.Entries, toEntry(vfs.Join(dir, it.Name), it))
	}
	return pg, nil
}

func (s *storage) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{Path: "/", IsDir: true, ID: s.rootID}, nil
	}
	f, err := s.resolveFresh(ctx, p)
	if err != nil {
		return vfs.Entry{}, relabel(err, "stat", p)
	}
	return toEntry(p, f), nil
}

// relabel 把内部解析错误的操作名与路径改成调用方的。
func relabel(err error, op, p string) error {
	var ve *vfs.Error
	if errors.As(err, &ve) && ve.Kind == vfs.ErrNotExist {
		return &vfs.Error{Op: op, Path: p, Kind: ve.Kind, Message: ve.Message, Err: ve.Err}
	}
	return err
}

func (s *storage) Mkdir(ctx context.Context, p string) error {
	_, err := s.mkdirAll(ctx, p)
	return err
}

func (s *storage) mkdirAll(ctx context.Context, p string) (afile, error) {
	if p == "/" {
		return s.rootFile(), nil
	}
	if f, ok := s.cache.get(p); ok {
		if !f.isDir() {
			return afile{}, vfs.Errorf("mkdir", p, vfs.ErrExist, "同名文件已存在")
		}
		return f, nil
	}
	parent, err := s.mkdirAll(ctx, vfs.Dir(p))
	if err != nil {
		return afile{}, err
	}
	f, err := s.findChild(ctx, vfs.Dir(p), parent.FileID, vfs.Base(p))
	if err == nil {
		if !f.isDir() {
			return afile{}, vfs.Errorf("mkdir", p, vfs.ErrExist, "同名文件已存在")
		}
		return f, nil
	}
	if !errors.Is(err, vfs.ErrNotExist) {
		return afile{}, err
	}
	d, err := s.drive(ctx)
	if err != nil {
		return afile{}, err
	}
	var r afile
	body := map[string]any{
		"drive_id":        d,
		"parent_file_id":  parent.FileID,
		"name":            vfs.Base(p),
		"type":            "folder",
		"check_name_mode": "refuse",
	}
	if err := s.call(ctx, "mkdir", p, s.path(opCreate), body, &r, true); err != nil {
		return afile{}, err
	}
	if r.Exist && r.Type == "file" {
		return afile{}, vfs.Errorf("mkdir", p, vfs.ErrExist, "同名文件已存在")
	}
	nf := afile{DriveID: d, FileID: r.FileID, ParentFileID: parent.FileID, Name: vfs.Base(p), Type: "folder", UpdatedAt: r.UpdatedAt}
	if nf.UpdatedAt == "" {
		nf.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	s.cache.put(p, nf)
	return nf, nil
}

// fileOp 执行删除 / 移动 / 复制这类文件操作：网页端走 /v3/batch，开放平台走独立接口。
func (s *storage) fileOp(ctx context.Context, op apiOp, opName, p string, body map[string]any, out any, idempotent bool) error {
	if !s.isWeb() {
		return s.call(ctx, opName, p, s.path(op), body, out, idempotent)
	}
	sub := map[apiOp]string{opDelete: "/file/delete", opMove: "/file/move", opCopy: "/file/copy"}[op]
	id, _ := body["file_id"].(string)
	req := map[string]any{
		"resource": "file",
		"requests": []map[string]any{{
			"body":    body,
			"headers": map[string]string{"Content-Type": "application/json"},
			"id":      id,
			"method":  "POST",
			"url":     sub,
		}},
	}
	var r struct {
		Responses []struct {
			ID     string          `json:"id"`
			Status int             `json:"status"`
			Body   json.RawMessage `json:"body"`
		} `json:"responses"`
	}
	if err := s.call(ctx, opName, p, s.path(op), req, &r, idempotent); err != nil {
		return err
	}
	if len(r.Responses) == 0 {
		return vfs.Errorf(opName, p, vfs.ErrUnavailable, "阿里云盘批量接口没有返回结果")
	}
	res := r.Responses[0]
	if res.Status >= 400 {
		return classify(opName, p, parseAPIError(res.Status, res.Body))
	}
	if out != nil && len(res.Body) > 0 {
		_ = json.Unmarshal(res.Body, out)
	}
	return nil
}

func (s *storage) deleteID(ctx context.Context, p, id string) error {
	d, err := s.drive(ctx)
	if err != nil {
		return err
	}
	return s.fileOp(ctx, opDelete, "remove", p, map[string]any{"drive_id": d, "file_id": id}, nil, true)
}

func (s *storage) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除根目录")
	}
	f, err := s.resolveFresh(ctx, p)
	if err != nil {
		return relabel(err, "remove", p)
	}
	if err := s.deleteID(ctx, p, f.FileID); err != nil {
		if errors.Is(err, vfs.ErrNotExist) {
			s.cache.invalidate(p)
		}
		return err
	}
	s.cache.invalidate(p)
	s.dropLink(f.FileID)
	return nil
}

func (s *storage) Close() error { return nil }

// ---------- 移动 / 复制 ----------

func (s *storage) prepareDst(ctx context.Context, op, src, dst string, srcF afile, overwrite bool) (afile, error) {
	if src == "/" || dst == "/" {
		return afile{}, vfs.Errorf(op, src, vfs.ErrPermission, "不能移动或复制根目录")
	}
	if vfs.IsUnder(dst, src) {
		return afile{}, vfs.Errorf(op, dst, vfs.ErrInvalidPath, "不能移动或复制到自身之下")
	}
	parent, err := s.mkdirAll(ctx, vfs.Dir(dst))
	if err != nil {
		return afile{}, err
	}
	ex, err := s.resolveFresh(ctx, dst)
	if err == nil {
		if !overwrite {
			return afile{}, vfs.Wrap(op, dst, vfs.ErrExist, nil)
		}
		if ex.isDir() || srcF.isDir() {
			return afile{}, vfs.Errorf(op, dst, vfs.ErrExist, "目标已存在且是目录，不能覆盖")
		}
		// 覆盖：先把旧文件移进回收站（可恢复），再放新文件。
		if _, err := s.Trash(ctx, dst); err != nil {
			return afile{}, err
		}
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return afile{}, err
	}
	return parent, nil
}

func (s *storage) rename(ctx context.Context, p, id, name string) (afile, error) {
	d, err := s.drive(ctx)
	if err != nil {
		return afile{}, err
	}
	var f afile
	body := map[string]any{"drive_id": d, "file_id": id, "name": name, "check_name_mode": "refuse"}
	if err := s.call(ctx, "rename", p, s.path(opUpdate), body, &f, true); err != nil {
		return afile{}, err
	}
	return f, nil
}

func (s *storage) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == dst {
		return s.Stat(ctx, src)
	}
	sf, err := s.resolveFresh(ctx, src)
	if err != nil {
		return vfs.Entry{}, relabel(err, "move", src)
	}
	parent, err := s.prepareDst(ctx, "move", src, dst, sf, overwrite)
	if err != nil {
		return vfs.Entry{}, err
	}
	d, err := s.drive(ctx)
	if err != nil {
		return vfs.Entry{}, err
	}
	name := vfs.Base(dst)
	if sf.ParentFileID != parent.FileID {
		body := map[string]any{"drive_id": d, "file_id": sf.FileID, "to_parent_file_id": parent.FileID,
			"new_name": name, "check_name_mode": "refuse"}
		if s.isWeb() {
			body["to_drive_id"] = d
		}
		if err := s.fileOp(ctx, opMove, "move", src, body, nil, true); err != nil {
			return vfs.Entry{}, err
		}
	}
	s.cache.invalidate(src)
	s.dropLink(sf.FileID)
	f, err := s.get(ctx, dst, sf.FileID)
	if err != nil {
		return vfs.Entry{}, err
	}
	if f.Name != name {
		if f, err = s.rename(ctx, dst, sf.FileID, name); err != nil {
			return vfs.Entry{}, err
		}
		if f.ParentFileID == "" {
			f.ParentFileID = parent.FileID
		}
	}
	s.cache.invalidate(dst)
	s.cache.put(dst, f)
	return toEntry(dst, f), nil
}

func (s *storage) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == dst {
		return vfs.Entry{}, vfs.Wrap("copy", dst, vfs.ErrExist, nil)
	}
	sf, err := s.resolveFresh(ctx, src)
	if err != nil {
		return vfs.Entry{}, relabel(err, "copy", src)
	}
	parent, err := s.prepareDst(ctx, "copy", src, dst, sf, overwrite)
	if err != nil {
		return vfs.Entry{}, err
	}
	d, err := s.drive(ctx)
	if err != nil {
		return vfs.Entry{}, err
	}
	name := vfs.Base(dst)
	body := map[string]any{"drive_id": d, "file_id": sf.FileID, "to_parent_file_id": parent.FileID, "auto_rename": true}
	if s.isWeb() {
		body["to_drive_id"] = d
		body["new_name"] = name
	}
	var r struct {
		FileID string `json:"file_id"`
	}
	// 复制不是幂等的（重试会多出一份），网络错误不重试。
	if err := s.fileOp(ctx, opCopy, "copy", src, body, &r, false); err != nil {
		return vfs.Entry{}, err
	}
	if r.FileID == "" {
		return vfs.Entry{}, vfs.Errorf("copy", src, vfs.ErrUnavailable, "阿里云盘没有返回新文件 ID")
	}
	f, err := s.get(ctx, dst, r.FileID)
	if err != nil {
		return vfs.Entry{}, err
	}
	if f.Name != name {
		if f, err = s.rename(ctx, dst, r.FileID, name); err != nil {
			return vfs.Entry{}, err
		}
		if f.ParentFileID == "" {
			f.ParentFileID = parent.FileID
		}
	}
	s.cache.invalidate(dst)
	s.cache.put(dst, f)
	return toEntry(dst, f), nil
}

// ---------- 读取 ----------

func (s *storage) dropLink(id string) {
	s.linkMu.Lock()
	delete(s.links, id)
	s.linkMu.Unlock()
}

// downloadURL 取下载地址（按 file_id 缓存到过期前 1 分钟）。
func (s *storage) downloadURL(ctx context.Context, p string, f afile, expires time.Duration, fresh bool) (string, time.Time, error) {
	if !fresh && expires <= 0 {
		s.linkMu.Lock()
		l, ok := s.links[f.FileID]
		s.linkMu.Unlock()
		if ok && time.Until(l.expires) > time.Minute {
			return l.url, l.expires, nil
		}
	}
	d, err := s.drive(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	sec := int64(900)
	if expires > 0 {
		sec = int64(expires / time.Second)
	}
	if sec < 60 {
		sec = 60
	}
	if sec > 14400 {
		sec = 14400
	}
	var r struct {
		URL        string `json:"url"`
		Expiration string `json:"expiration"`
	}
	body := map[string]any{"drive_id": d, "file_id": f.FileID, "expire_sec": sec}
	if err := s.call(ctx, "link", p, s.path(opDownloadURL), body, &r, true); err != nil {
		return "", time.Time{}, err
	}
	if r.URL == "" {
		return "", time.Time{}, vfs.Errorf("link", p, vfs.ErrUnavailable, "阿里云盘没有返回下载地址")
	}
	exp := parseTime(r.Expiration)
	if exp.IsZero() || exp.After(time.Now().Add(time.Duration(sec)*time.Second)) {
		exp = time.Now().Add(time.Duration(sec) * time.Second)
	}
	s.linkMu.Lock()
	s.links[f.FileID] = cachedLink{url: r.URL, expires: exp}
	s.linkMu.Unlock()
	return r.URL, exp, nil
}

func (s *storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	f, err := s.resolveFresh(ctx, p)
	if err != nil {
		return nil, relabel(err, "open", p)
	}
	if f.isDir() {
		return nil, vfs.Wrap("open", p, vfs.ErrIsDir, nil)
	}
	size := f.Size
	off := opt.Offset
	if off < 0 {
		off = 0
	}
	want := size - off
	if opt.Length >= 0 && opt.Length < want {
		want = opt.Length
	}
	if want <= 0 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	for attempt := 0; ; attempt++ {
		u, _, err := s.downloadURL(ctx, p, f, 0, attempt > 0)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, vfs.Wrap("open", p, vfs.ErrUnavailable, err)
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+want-1))
		if s.isWeb() {
			req.Header.Set("Referer", "https://www.alipan.com/")
		}
		resp, err := s.hc.Do(req)
		if err != nil {
			if attempt < maxAttempts-1 && ctx.Err() == nil && backoff(ctx, attempt, 0) == nil {
				continue
			}
			return nil, netErr("open", p, err)
		}
		switch {
		case resp.StatusCode == http.StatusPartialContent:
			return &exactReader{rc: resp.Body, left: want, p: p}, nil
		case resp.StatusCode == http.StatusOK:
			// 服务端忽略了 Range：跳过前 off 字节。
			if off > 0 {
				if _, err := io.CopyN(io.Discard, resp.Body, off); err != nil {
					resp.Body.Close()
					return nil, netErr("open", p, err)
				}
			}
			return &exactReader{rc: resp.Body, left: want, p: p}, nil
		case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone:
			// 下载地址过期：换一个再试。
			resp.Body.Close()
			s.dropLink(f.FileID)
			if attempt < 2 {
				continue
			}
			return nil, vfs.Errorf("open", p, vfs.ErrPermission, "下载地址被拒绝（HTTP %d）", resp.StatusCode)
		case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
			resp.Body.Close()
			return io.NopCloser(strings.NewReader("")), nil
		case resp.StatusCode == 429 || resp.StatusCode >= 500:
			ra := retryAfter(resp.Header)
			resp.Body.Close()
			if attempt < maxAttempts-1 && backoff(ctx, attempt, ra) == nil {
				continue
			}
			if resp.StatusCode == 429 {
				return nil, &vfs.Error{Op: "open", Path: p, Kind: vfs.ErrRateLimited, Message: "下载被限流", Retry: 10 * time.Second}
			}
			return nil, vfs.Errorf("open", p, vfs.ErrUnavailable, "下载失败（HTTP %d）", resp.StatusCode)
		default:
			resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound {
				return nil, vfs.Wrap("open", p, vfs.ErrNotExist, nil)
			}
			return nil, vfs.Errorf("open", p, vfs.ErrUnavailable, "下载失败（HTTP %d）", resp.StatusCode)
		}
	}
}

// exactReader 读满 left 字节；提前结束返回错误。
type exactReader struct {
	rc   io.ReadCloser
	left int64
	p    string
}

func (r *exactReader) Read(b []byte) (int, error) {
	if r.left <= 0 {
		return 0, io.EOF
	}
	if int64(len(b)) > r.left {
		b = b[:r.left]
	}
	n, err := r.rc.Read(b)
	r.left -= int64(n)
	if err == io.EOF {
		if r.left > 0 {
			return n, vfs.Errorf("open", r.p, vfs.ErrUnavailable, "下载数据不完整")
		}
		return n, io.EOF
	}
	if err != nil {
		return n, netErr("open", r.p, err)
	}
	if r.left == 0 {
		return n, io.EOF
	}
	return n, nil
}

func (r *exactReader) Close() error { return r.rc.Close() }

// ---------- 可选接口 ----------

func (s *storage) Link(ctx context.Context, p string, opt vfs.LinkOptions) (vfs.Link, error) {
	f, err := s.resolveFresh(ctx, p)
	if err != nil {
		return vfs.Link{}, relabel(err, "link", p)
	}
	if f.isDir() {
		return vfs.Link{}, vfs.Wrap("link", p, vfs.ErrIsDir, nil)
	}
	exp := opt.Expires
	if exp <= 0 {
		exp = 15 * time.Minute
	}
	u, until, err := s.downloadURL(ctx, p, f, exp, true)
	if err != nil {
		return vfs.Link{}, err
	}
	l := vfs.Link{URL: u, Expires: until}
	if s.isWeb() {
		l.Header = http.Header{"Referer": []string{"https://www.alipan.com/"}}
	}
	return l, nil
}

func (s *storage) Quota(ctx context.Context) (vfs.Quota, error) {
	q := vfs.Quota{Total: -1, Used: -1, Free: -1, Trash: -1}
	if s.isWeb() {
		var r struct {
			Used  int64 `json:"drive_used_size"`
			Total int64 `json:"drive_total_size"`
		}
		if err := s.call(ctx, "quota", "", s.path(opQuota), map[string]any{}, &r, true); err != nil {
			return q, err
		}
		q.Total, q.Used = r.Total, r.Used
	} else {
		var r struct {
			Info struct {
				Used  int64 `json:"used_size"`
				Total int64 `json:"total_size"`
			} `json:"personal_space_info"`
		}
		if err := s.call(ctx, "quota", "", s.path(opQuota), map[string]any{}, &r, true); err != nil {
			return q, err
		}
		q.Total, q.Used = r.Info.Total, r.Info.Used
	}
	if q.Total > 0 {
		q.Free = q.Total - q.Used
		if q.Free < 0 {
			q.Free = 0
		}
	}
	return q, nil
}

func (s *storage) Hash(ctx context.Context, p string, algo string) (string, error) {
	if algo != vfs.HashSHA1 {
		return "", vfs.Wrap("hash", p, vfs.ErrNotSupported, nil)
	}
	e, err := s.Stat(ctx, p)
	if err != nil {
		return "", err
	}
	if e.IsDir {
		return "", vfs.Wrap("hash", p, vfs.ErrIsDir, nil)
	}
	if h := e.Hashes[vfs.HashSHA1]; h != "" {
		return h, nil
	}
	return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "阿里云盘没有返回该文件的 SHA1")
}

func (s *storage) Test(ctx context.Context) error {
	if _, err := s.drive(ctx); err != nil {
		return err
	}
	_, err := s.List(ctx, "/", vfs.ListOptions{Limit: 1})
	return err
}

// ---------- 回收站 ----------

func trashID(drive, id string) string { return drive + ":" + id }

func parseTrashID(t string) (string, string, error) {
	i := strings.LastIndex(t, ":")
	if i <= 0 || i == len(t)-1 {
		return "", "", vfs.Errorf("trash", "", vfs.ErrInvalidPath, "回收站标识格式不正确")
	}
	return t[:i], t[i+1:], nil
}

func (s *storage) Trash(ctx context.Context, p string) (string, error) {
	if p == "/" {
		return "", vfs.Errorf("trash", p, vfs.ErrPermission, "不能删除根目录")
	}
	f, err := s.resolveFresh(ctx, p)
	if err != nil {
		return "", relabel(err, "trash", p)
	}
	d, err := s.drive(ctx)
	if err != nil {
		return "", err
	}
	if err := s.call(ctx, "trash", p, s.path(opTrash), map[string]any{"drive_id": d, "file_id": f.FileID}, nil, true); err != nil {
		return "", err
	}
	s.cache.invalidate(p)
	s.dropLink(f.FileID)
	return trashID(d, f.FileID), nil
}

func (s *storage) Restore(ctx context.Context, tid string) error {
	d, id, err := parseTrashID(tid)
	if err != nil {
		return err
	}
	if s.path(opRestore) == "" {
		return vfs.Errorf("restore", "", vfs.ErrNotSupported, "开放平台接口不支持从回收站恢复，请在阿里云盘 App 里恢复")
	}
	if err := s.call(ctx, "restore", "", s.path(opRestore), map[string]any{"drive_id": d, "file_id": id}, nil, true); err != nil {
		return err
	}
	return nil
}

func (s *storage) Purge(ctx context.Context, tid string) error {
	d, id, err := parseTrashID(tid)
	if err != nil {
		return err
	}
	return s.fileOp(ctx, opDelete, "purge", "", map[string]any{"drive_id": d, "file_id": id}, nil, true)
}

// ---------- 搜索 ----------

func quoteQuery(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	return `"` + strings.ReplaceAll(v, `"`, `\"`) + `"`
}

func (s *storage) Search(ctx context.Context, q vfs.SearchQuery) (vfs.ListPage, error) {
	dir := q.Dir
	if dir == "" {
		dir = "/"
	}
	df, err := s.resolve(ctx, dir)
	if err != nil {
		return vfs.ListPage{}, relabel(err, "search", dir)
	}
	if !df.isDir() {
		return vfs.ListPage{}, vfs.Wrap("search", dir, vfs.ErrNotDir, nil)
	}
	d, err := s.drive(ctx)
	if err != nil {
		return vfs.ListPage{}, err
	}
	var conds []string
	if q.Name != "" {
		conds = append(conds, "name match "+quoteQuery(q.Name))
	}
	if !q.Recursive {
		conds = append(conds, "parent_file_id = "+quoteQuery(df.FileID))
	}
	if len(conds) == 0 {
		return vfs.ListPage{}, vfs.Errorf("search", dir, vfs.ErrNotSupported, "搜索需要名称条件")
	}
	limit := q.Limit
	if limit <= 0 || limit > listLimit {
		limit = listLimit
	}
	body := map[string]any{"drive_id": d, "query": strings.Join(conds, " and "), "limit": limit, "order_by": "updated_at DESC"}
	if q.Cursor != "" {
		body["marker"] = q.Cursor
	}
	var r struct {
		Items      []afile `json:"items"`
		NextMarker string  `json:"next_marker"`
	}
	if err := s.call(ctx, "search", dir, s.path(opSearch), body, &r, true); err != nil {
		return vfs.ListPage{}, err
	}
	pg := vfs.ListPage{Next: r.NextMarker}
	for _, it := range r.Items {
		p, err := s.pathByID(ctx, it.FileID, it.ParentFileID, it.Name)
		if err != nil {
			continue // 不在本存储根目录之下，或已被删除
		}
		if !vfs.IsUnder(p, dir) || p == dir {
			continue
		}
		if !q.Recursive && vfs.Dir(p) != dir {
			continue
		}
		s.cache.put(p, it)
		pg.Entries = append(pg.Entries, toEntry(p, it))
	}
	return pg, nil
}

// pathByID 沿 parent_file_id 向上推出路径；到不了根目录返回 ErrNotExist。
func (s *storage) pathByID(ctx context.Context, id, parentID, name string) (string, error) {
	if id == s.rootID {
		return "/", nil
	}
	if p, ok := s.cache.pathOf(id); ok {
		return p, nil
	}
	if parentID == "" || name == "" {
		f, err := s.get(ctx, "", id)
		if err != nil {
			return "", err
		}
		parentID, name = f.ParentFileID, f.Name
	}
	segs := []string{name}
	cur := parentID
	for depth := 0; depth < 128; depth++ {
		if cur == s.rootID {
			return vfs.CleanPath("/" + joinRev(segs))
		}
		if p, ok := s.cache.pathOf(cur); ok {
			return vfs.CleanPath(strings.TrimSuffix(p, "/") + "/" + joinRev(segs))
		}
		if cur == "root" || cur == "" {
			return "", vfs.Wrap("search", "", vfs.ErrNotExist, nil)
		}
		f, err := s.get(ctx, "", cur)
		if err != nil {
			return "", err
		}
		segs = append(segs, f.Name)
		cur = f.ParentFileID
	}
	return "", vfs.Wrap("search", "", vfs.ErrNotExist, nil)
}

func joinRev(segs []string) string {
	out := make([]string, 0, len(segs))
	for i := len(segs) - 1; i >= 0; i-- {
		out = append(out, segs[i])
	}
	return strings.Join(out, "/")
}

// ---------- 分享（仅网页端） ----------

type shareItem struct {
	ShareID    string   `json:"share_id"`
	ShareURL   string   `json:"share_url"`
	SharePwd   string   `json:"share_pwd"`
	Expiration string   `json:"expiration"`
	CreatedAt  string   `json:"created_at"`
	FileIDList []string `json:"file_id_list"`
	FileID     string   `json:"file_id"`
	Status     string   `json:"status"`
}

func (s *storage) toShare(ctx context.Context, it shareItem) vfs.Share {
	sh := vfs.Share{ID: it.ShareID, URL: it.ShareURL, Password: it.SharePwd,
		Expires: parseTime(it.Expiration), Created: parseTime(it.CreatedAt)}
	ids := it.FileIDList
	if len(ids) == 0 && it.FileID != "" {
		ids = []string{it.FileID}
	}
	for _, id := range ids {
		if p, err := s.pathByID(ctx, id, "", ""); err == nil {
			sh.Paths = append(sh.Paths, p)
		}
	}
	return sh
}

func validSharePwd(p string) bool {
	if len(p) != 4 {
		return false
	}
	for _, c := range p {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}

func (s *storage) CreateShare(ctx context.Context, paths []string, opt vfs.ShareOptions) (vfs.Share, error) {
	if !s.isWeb() {
		return vfs.Share{}, vfs.Errorf("share", "", vfs.ErrNotSupported, "开放平台接口不支持创建分享")
	}
	if len(paths) == 0 {
		return vfs.Share{}, vfs.Errorf("share", "", vfs.ErrInvalidPath, "没有要分享的文件")
	}
	if opt.Password != "" && !validSharePwd(opt.Password) {
		return vfs.Share{}, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "阿里云盘提取码必须是 4 位字母或数字")
	}
	d, err := s.drive(ctx)
	if err != nil {
		return vfs.Share{}, err
	}
	var ids []string
	for _, p := range paths {
		if p == "/" {
			return vfs.Share{}, vfs.Errorf("share", p, vfs.ErrPermission, "不能分享根目录")
		}
		f, err := s.resolveFresh(ctx, p)
		if err != nil {
			return vfs.Share{}, relabel(err, "share", p)
		}
		ids = append(ids, f.FileID)
	}
	exp := ""
	if opt.Expires > 0 {
		exp = time.Now().Add(opt.Expires).UTC().Format("2006-01-02T15:04:05.000Z")
	}
	body := map[string]any{"drive_id": d, "file_id_list": ids, "expiration": exp, "share_pwd": opt.Password, "sync_to_homepage": false}
	var r shareItem
	if err := s.call(ctx, "share", paths[0], s.path(opShareCreate), body, &r, false); err != nil {
		return vfs.Share{}, err
	}
	sh := s.toShare(ctx, r)
	if len(sh.Paths) == 0 {
		sh.Paths = paths
	}
	return sh, nil
}

func (s *storage) ListShares(ctx context.Context) ([]vfs.Share, error) {
	if !s.isWeb() {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "开放平台接口不支持分享")
	}
	if _, err := s.drive(ctx); err != nil {
		return nil, err
	}
	s.sessMu.Lock()
	uid := s.userID
	s.sessMu.Unlock()
	var out []vfs.Share
	marker := ""
	for i := 0; i < 50; i++ {
		body := map[string]any{"creator": uid, "include_cancelled": false, "order_by": "created_at", "order_direction": "DESC", "limit": 100}
		if marker != "" {
			body["marker"] = marker
		}
		var r struct {
			Items      []shareItem `json:"items"`
			NextMarker string      `json:"next_marker"`
		}
		if err := s.call(ctx, "share", "", s.path(opShareList), body, &r, true); err != nil {
			return nil, err
		}
		for _, it := range r.Items {
			if it.Status != "" && it.Status != "enabled" {
				continue
			}
			out = append(out, s.toShare(ctx, it))
		}
		if r.NextMarker == "" {
			break
		}
		marker = r.NextMarker
	}
	return out, nil
}

func (s *storage) CancelShare(ctx context.Context, id string) error {
	if !s.isWeb() {
		return vfs.Errorf("share", "", vfs.ErrNotSupported, "开放平台接口不支持分享")
	}
	if id == "" || strings.ContainsAny(id, "/\\\"") {
		return vfs.Errorf("share", "", vfs.ErrInvalidPath, "分享 ID 格式不正确")
	}
	return s.call(ctx, "share", "", s.path(opShareCancel), map[string]any{"share_id": id}, nil, true)
}
