package quark

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// ossUA 是网页版上传时带的 x-oss-user-agent（参与签名，必须与 auth_meta 一致）。
const ossUA = "aliyun-sdk-js/6.6.1 Chrome 98.0.4758.80 on Windows 10 64-bit"

type backend struct {
	c    *client
	root string
}

var (
	_ netdisk.Backend       = (*backend)(nil)
	_ netdisk.TrashBackend  = (*backend)(nil)
	_ netdisk.QuotaBackend  = (*backend)(nil)
	_ netdisk.SearchBackend = (*backend)(nil)
	_ netdisk.ShareBackend  = (*backend)(nil)
	_ netdisk.CheckBackend  = (*backend)(nil)
)

func (b *backend) RootID() string { return b.root }

func (b *backend) name() string { return b.c.v.Name }

// qfile 是接口返回的文件信息。
type qfile struct {
	Fid       string `json:"fid"`
	FileName  string `json:"file_name"`
	PdirFid   string `json:"pdir_fid"`
	Size      int64  `json:"size"`
	FileType  int    `json:"file_type"` // 0 文件夹，1 文件
	File      bool   `json:"file"`
	Dir       bool   `json:"dir"`
	UpdatedAt int64  `json:"updated_at"`
	CreatedAt int64  `json:"created_at"`
	Category  int    `json:"category"`
	Format    string `json:"format_type"`
	// 图片 / 视频的缩略图地址（网页端列表返回；其他类型为空）
	Thumbnail    string `json:"thumbnail"`
	BigThumbnail string `json:"big_thumbnail"`
}

func (f qfile) item() netdisk.Item {
	dir := f.Dir || (!f.File && f.FileType == 0)
	it := netdisk.Item{ID: f.Fid, ParentID: f.PdirFid, Name: html.UnescapeString(f.FileName), IsDir: dir,
		ModTime: netdisk.UnixAuto(f.UpdatedAt), MIME: f.Format}
	if !dir {
		it.Size = f.Size
	} else {
		it.MIME = ""
	}
	if it.ModTime.IsZero() {
		it.ModTime = netdisk.UnixAuto(f.CreatedAt)
	}
	if !dir && (f.Thumbnail != "" || f.BigThumbnail != "") {
		it.Aux = map[string]string{"thumb": f.Thumbnail, "big_thumb": f.BigThumbnail}
	}
	return it
}

type pageMeta struct {
	Total int `json:"_total"`
	Page  int `json:"_page"`
	Size  int `json:"_size"`
	Count int `json:"_count"`
}

func parsePage(cursor string) (int, error) {
	if cursor == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(cursor)
	if err != nil || n < 1 || n > 100000 {
		return 0, vfs.Errorf("list", "", vfs.ErrInvalidPath, "分页游标不正确")
	}
	return n, nil
}

func nextPage(page, size, got int, m pageMeta) string {
	if got == 0 {
		return ""
	}
	if m.Total > 0 && page*size >= m.Total {
		return ""
	}
	if m.Total == 0 && got < size {
		return ""
	}
	return strconv.Itoa(page + 1)
}

func (b *backend) List(ctx context.Context, dirID, cursor string, limit int) ([]netdisk.Item, string, error) {
	page, err := parsePage(cursor)
	if err != nil {
		return nil, "", err
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	q := url.Values{"pdir_fid": {dirID}, "_page": {strconv.Itoa(page)}, "_size": {strconv.Itoa(limit)}, "_fetch_total": {"1"},
		"_fetch_sub_dirs": {"0"}, "_sort": {"file_type:asc,file_name:asc"}}
	var r struct {
		List []qfile `json:"list"`
	}
	var m pageMeta
	if err := b.c.call(ctx, http.MethodGet, "/file/sort", q, nil, &r, &m, true); err != nil {
		return nil, "", err
	}
	out := make([]netdisk.Item, 0, len(r.List))
	for _, f := range r.List {
		out = append(out, f.item())
	}
	return out, nextPage(page, limit, len(r.List), m), nil
}

// ---------- 目录与文件操作 ----------

func (b *backend) Mkdir(ctx context.Context, parentID, n string) (netdisk.Item, error) {
	var r struct {
		Fid    string `json:"fid"`
		Finish bool   `json:"finish"`
	}
	body := map[string]any{"pdir_fid": parentID, "file_name": n, "dir_path": "", "dir_init_lock": false}
	if err := b.c.call(ctx, http.MethodPost, "/file", nil, body, &r, nil, false); err != nil {
		return netdisk.Item{}, err
	}
	if r.Fid == "" {
		return netdisk.Item{}, vfs.Errorf("mkdir", "", vfs.ErrUnavailable, "%s没有返回新目录 ID", b.name())
	}
	return netdisk.Item{ID: r.Fid, ParentID: parentID, Name: n, IsDir: true, ModTime: time.Now()}, nil
}

func (b *backend) Rename(ctx context.Context, it netdisk.Item, n string) error {
	return b.c.call(ctx, http.MethodPost, "/file/rename", nil, map[string]any{"fid": it.ID, "file_name": n}, nil, nil, true)
}

// taskResp 是会返回后台任务的操作（移动、删除、分享）的结果。
type taskResp struct {
	TaskID string `json:"task_id"`
	Finish bool   `json:"finish"`
}

func (b *backend) Move(ctx context.Context, it netdisk.Item, dst string) error {
	var r taskResp
	body := map[string]any{"action_type": 1, "exclude_fids": []string{}, "filelist": []string{it.ID}, "to_pdir_fid": dst}
	if err := b.c.call(ctx, http.MethodPost, "/file/move", nil, body, &r, nil, true); err != nil {
		return err
	}
	if !r.Finish {
		_, err := b.c.waitTask(ctx, r.TaskID)
		return err
	}
	return nil
}

// del 把条目删进网盘回收站（网页端的删除都进回收站）。
func (b *backend) del(ctx context.Context, id string) error {
	var r taskResp
	body := map[string]any{"action_type": 2, "exclude_fids": []string{}, "filelist": []string{id}}
	if err := b.c.call(ctx, http.MethodPost, "/file/delete", nil, body, &r, nil, true); err != nil {
		return err
	}
	if !r.Finish {
		_, err := b.c.waitTask(ctx, r.TaskID)
		return err
	}
	return nil
}

// Delete 是永久删除：删进回收站后尽力从回收站清除。
func (b *backend) Delete(ctx context.Context, it netdisk.Item) error {
	if err := b.del(ctx, it.ID); err != nil {
		return err
	}
	if err := b.Purge(ctx, it.ID); err != nil && b.c.deps.Log != nil {
		b.c.deps.Log.Warn(b.name()+"：从回收站清除已删除条目失败（条目留在网盘回收站里）", "id", it.ID, "error", err.Error())
	}
	return nil
}

func (b *backend) Trash(ctx context.Context, it netdisk.Item) (string, error) {
	if err := b.del(ctx, it.ID); err != nil {
		return "", err
	}
	return it.ID, nil
}

// recordOf 在网盘回收站里按 fid 找到记录 ID。
func (b *backend) recordOf(ctx context.Context, fid string) (string, error) {
	for page := 1; page <= 40; page++ {
		var r struct {
			List []struct {
				RecordID string `json:"record_id"`
				Fid      string `json:"fid"`
			} `json:"list"`
		}
		var m pageMeta
		q := url.Values{"_page": {strconv.Itoa(page)}, "_size": {"50"}, "_fetch_total": {"1"}}
		if err := b.c.call(ctx, http.MethodGet, "/file/recycle/list", q, nil, &r, &m, true); err != nil {
			return "", err
		}
		for _, x := range r.List {
			if x.Fid == fid && x.RecordID != "" {
				return x.RecordID, nil
			}
		}
		if nextPage(page, 50, len(r.List), m) == "" {
			break
		}
	}
	return "", vfs.Errorf("trash", "", vfs.ErrNotExist, "%s回收站里没有这个条目（可能已被清除或过期）", b.name())
}

func (b *backend) Restore(ctx context.Context, tid string) error {
	if !validFid(tid) {
		return vfs.Errorf("restore", "", vfs.ErrInvalidPath, "回收站标识格式不正确")
	}
	rid, err := b.recordOf(ctx, tid)
	if err != nil {
		return err
	}
	var r taskResp
	if err := b.c.call(ctx, http.MethodPost, "/file/recycle/restore", nil, map[string]any{"select_mode": 2, "record_list": []string{rid}}, &r, nil, true); err != nil {
		return err
	}
	if r.TaskID != "" && !r.Finish {
		_, err := b.c.waitTask(ctx, r.TaskID)
		return err
	}
	return nil
}

func (b *backend) Purge(ctx context.Context, tid string) error {
	if !validFid(tid) {
		return vfs.Errorf("purge", "", vfs.ErrInvalidPath, "回收站标识格式不正确")
	}
	rid, err := b.recordOf(ctx, tid)
	if err != nil {
		return err
	}
	return b.c.call(ctx, http.MethodPost, "/file/recycle/remove", nil, map[string]any{"select_mode": 2, "record_list": []string{rid}}, nil, nil, true)
}

// ---------- 下载 ----------

func (b *backend) DownloadURL(ctx context.Context, it netdisk.Item) (netdisk.DownloadLink, error) {
	var r []struct {
		Fid         string `json:"fid"`
		DownloadURL string `json:"download_url"`
	}
	if err := b.c.call(ctx, http.MethodPost, "/file/download", nil, map[string]any{"fids": []string{it.ID}}, &r, nil, true); err != nil {
		return netdisk.DownloadLink{}, err
	}
	if len(r) == 0 || (!strings.HasPrefix(r[0].DownloadURL, "https://") && !strings.HasPrefix(r[0].DownloadURL, "http://")) {
		return netdisk.DownloadLink{}, vfs.Errorf("open", "", vfs.ErrUnavailable, "%s没有返回下载地址", b.name())
	}
	h := http.Header{}
	b.c.v.webHeaders(h)
	h.Del("Accept")
	h.Del("Origin")
	h.Set("Cookie", b.c.currentCookie())
	// 下载地址需要带账号 Cookie，不能作为直链交给别人。
	return netdisk.DownloadLink{URL: r[0].DownloadURL, Header: h, Expires: time.Now().Add(10 * time.Minute)}, nil
}

// ---------- 上传 ----------

type preResp struct {
	TaskID    string         `json:"task_id"`
	Finish    bool           `json:"finish"`
	UploadID  string         `json:"upload_id"`
	ObjKey    string         `json:"obj_key"`
	UploadURL string         `json:"upload_url"`
	Fid       string         `json:"fid"`
	Bucket    string         `json:"bucket"`
	Callback  map[string]any `json:"callback"`
	AuthInfo  string         `json:"auth_info"`
}

func contentType(u *netdisk.Upload) string {
	if u.MIME != "" {
		return u.MIME
	}
	if t := mime.TypeByExtension(path.Ext(u.Name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

func (b *backend) ossBase(pre preResp) (string, error) {
	if !validBucket(pre.Bucket) || pre.ObjKey == "" || strings.Contains(pre.ObjKey, "..") {
		return "", vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的上传参数不正确", b.name())
	}
	if b.c.v.OSSHost != nil {
		return b.c.v.OSSHost(pre.Bucket, pre.UploadURL), nil
	}
	host := pre.UploadURL
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	host = strings.TrimRight(host, "/")
	if host == "" || strings.ContainsAny(host, "/?#@ ") {
		return "", vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的上传地址不正确", b.name())
	}
	return "https://" + pre.Bucket + "." + host, nil
}

func validBucket(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

func (b *backend) Upload(ctx context.Context, u *netdisk.Upload) (netdisk.Item, error) {
	now := time.Now().UnixMilli()
	mod := now
	if !u.ModTime.IsZero() {
		mod = u.ModTime.UnixMilli()
	}
	mt := contentType(u)
	var pre preResp
	var meta struct {
		PartSize int64 `json:"part_size"`
	}
	body := map[string]any{"ccp_hash_update": true, "dir_name": "", "file_name": u.Name, "format_type": mt,
		"l_created_at": mod, "l_updated_at": mod, "pdir_fid": u.ParentID, "size": u.Size}
	if err := b.c.call(ctx, http.MethodPost, "/file/upload/pre", nil, body, &pre, &meta, false); err != nil {
		return netdisk.Item{}, err
	}
	done := func(fid string) netdisk.Item {
		if fid == "" {
			fid = pre.Fid
		}
		return netdisk.Item{ID: fid, ParentID: u.ParentID, Name: u.Name, Size: u.Size, ModTime: time.Now(), MIME: mt}
	}
	if pre.Finish && pre.Fid != "" {
		u.Report(u.Size)
		return done(""), nil
	}
	if pre.TaskID == "" {
		return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s没有返回上传任务", b.name())
	}
	// 先提交哈希：网盘里已有相同内容时直接完成（秒传）。
	var hr struct {
		Finish bool   `json:"finish"`
		Fid    string `json:"fid"`
	}
	if err := b.c.call(ctx, http.MethodPost, "/file/update/hash", nil, map[string]any{"md5": u.MD5, "sha1": u.SHA1, "task_id": pre.TaskID}, &hr, nil, true); err != nil {
		return netdisk.Item{}, err
	}
	if hr.Finish {
		u.Report(u.Size)
		return done(hr.Fid), nil
	}
	base, err := b.ossBase(pre)
	if err != nil {
		return netdisk.Item{}, err
	}
	partSize := meta.PartSize
	if partSize <= 0 {
		partSize = 8 << 20
	}
	objURL := base + "/" + escapeKey(pre.ObjKey)
	var etags []string
	var sent int64
	for n, off := 1, int64(0); off < u.Size || n == 1; n, off = n+1, off+partSize {
		size := min(partSize, u.Size-off)
		etag, err := b.putPart(ctx, pre, objURL, mt, n, u, off, size)
		if err != nil {
			return netdisk.Item{}, err
		}
		etags = append(etags, etag)
		sent += size
		u.Report(sent)
		if off+size >= u.Size {
			break
		}
	}
	if err := b.commit(ctx, pre, objURL, etags); err != nil {
		return netdisk.Item{}, err
	}
	var fr struct {
		Fid    string `json:"fid"`
		Finish bool   `json:"finish"`
	}
	if err := b.c.call(ctx, http.MethodPost, "/file/upload/finish", nil, map[string]any{"obj_key": pre.ObjKey, "task_id": pre.TaskID}, &fr, nil, true); err != nil {
		return netdisk.Item{}, err
	}
	if fr.Fid == "" && pre.Fid == "" {
		return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s没有返回新文件 ID", b.name())
	}
	return done(fr.Fid), nil
}

// escapeKey 对对象名逐段转义（保留 /）。
func escapeKey(k string) string {
	segs := strings.Split(k, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// authKey 请网盘给一次对象存储请求签名（auth_meta 是待签名的规范串）。
func (b *backend) authKey(ctx context.Context, pre preResp, meta string) (string, error) {
	var r struct {
		AuthKey string `json:"auth_key"`
	}
	if err := b.c.call(ctx, http.MethodPost, "/file/upload/auth", nil, map[string]any{"auth_info": pre.AuthInfo, "auth_meta": meta, "task_id": pre.TaskID}, &r, nil, true); err != nil {
		return "", err
	}
	if r.AuthKey == "" {
		return "", vfs.Errorf("put", "", vfs.ErrUnavailable, "%s没有返回上传签名", b.name())
	}
	return r.AuthKey, nil
}

func (b *backend) putPart(ctx context.Context, pre preResp, objURL, mt string, n int, u *netdisk.Upload, off, size int64) (string, error) {
	for attempt := 0; ; attempt++ {
		date := time.Now().UTC().Format(http.TimeFormat)
		meta := fmt.Sprintf("PUT\n\n%s\n%s\nx-oss-date:%s\nx-oss-user-agent:%s\n/%s/%s?partNumber=%d&uploadId=%s",
			mt, date, date, ossUA, pre.Bucket, pre.ObjKey, n, pre.UploadID)
		key, err := b.authKey(ctx, pre, meta)
		if err != nil {
			return "", err
		}
		u2 := fmt.Sprintf("%s?partNumber=%d&uploadId=%s", objURL, n, url.QueryEscape(pre.UploadID))
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, u2, u.Section(off, size))
		if err != nil {
			return "", vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的上传地址不正确", b.name())
		}
		req.ContentLength = size
		req.Header.Set("Authorization", key)
		req.Header.Set("Content-Type", mt)
		req.Header.Set("Referer", b.c.v.Referer+"/")
		req.Header.Set("x-oss-date", date)
		req.Header.Set("x-oss-user-agent", ossUA)
		resp, err := b.c.hc.Do(req)
		if err != nil {
			if attempt < 2 && ctx.Err() == nil && netdisk.Backoff(ctx, attempt, 0) == nil {
				continue
			}
			return "", netdisk.NetErr("put", "", err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			etag := resp.Header.Get("ETag")
			if etag == "" {
				return "", vfs.Errorf("put", "", vfs.ErrUnavailable, "%s上传分片没有返回 ETag", b.name())
			}
			return etag, nil
		}
		if attempt < 2 && (resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden) {
			if netdisk.Backoff(ctx, attempt, 0) != nil {
				return "", netdisk.NetErr("put", "", ctx.Err())
			}
			continue
		}
		return "", vfs.Errorf("put", "", vfs.ErrUnavailable, "%s上传分片失败（HTTP %d）", b.name(), resp.StatusCode)
	}
}

func (b *backend) commit(ctx context.Context, pre preResp, objURL string, etags []string) error {
	var x strings.Builder
	x.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<CompleteMultipartUpload>\n")
	for i, e := range etags {
		fmt.Fprintf(&x, "<Part>\n<PartNumber>%d</PartNumber>\n<ETag>%s</ETag>\n</Part>\n", i+1, e)
	}
	x.WriteString("</CompleteMultipartUpload>")
	body := []byte(x.String())
	sum := md5.Sum(body)
	cmd5 := base64.StdEncoding.EncodeToString(sum[:])
	cbJSON, _ := json.Marshal(pre.Callback)
	cb := base64.StdEncoding.EncodeToString(cbJSON)
	for attempt := 0; ; attempt++ {
		date := time.Now().UTC().Format(http.TimeFormat)
		meta := fmt.Sprintf("POST\n%s\napplication/xml\n%s\nx-oss-callback:%s\nx-oss-date:%s\nx-oss-user-agent:%s\n/%s/%s?uploadId=%s",
			cmd5, date, cb, date, ossUA, pre.Bucket, pre.ObjKey, pre.UploadID)
		key, err := b.authKey(ctx, pre, meta)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, objURL+"?uploadId="+url.QueryEscape(pre.UploadID), bytes.NewReader(body))
		if err != nil {
			return vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的上传地址不正确", b.name())
		}
		req.Header.Set("Authorization", key)
		req.Header.Set("Content-MD5", cmd5)
		req.Header.Set("Content-Type", "application/xml")
		req.Header.Set("Referer", b.c.v.Referer+"/")
		req.Header.Set("x-oss-callback", cb)
		req.Header.Set("x-oss-date", date)
		req.Header.Set("x-oss-user-agent", ossUA)
		resp, err := b.c.hc.Do(req)
		if err != nil {
			if attempt < 2 && ctx.Err() == nil && netdisk.Backoff(ctx, attempt, 0) == nil {
				continue
			}
			return netdisk.NetErr("put", "", err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
		if attempt < 2 && resp.StatusCode >= 500 {
			if netdisk.Backoff(ctx, attempt, 0) != nil {
				return netdisk.NetErr("put", "", ctx.Err())
			}
			continue
		}
		return vfs.Errorf("put", "", vfs.ErrUnavailable, "%s合并分片失败（HTTP %d）", b.name(), resp.StatusCode)
	}
}

// ---------- 容量、搜索、分享 ----------

func (b *backend) member(ctx context.Context) (int64, int64, error) {
	var r struct {
		Total int64 `json:"total_capacity"`
		Used  int64 `json:"use_capacity"`
	}
	q := url.Values{"fetch_subscribe": {"true"}, "_ch": {"home"}, "fetch_identity": {"true"}}
	if err := b.c.call(ctx, http.MethodGet, "/member", q, nil, &r, nil, true); err != nil {
		return 0, 0, err
	}
	return r.Total, r.Used, nil
}

func (b *backend) Quota(ctx context.Context) (vfs.Quota, error) {
	t, u, err := b.member(ctx)
	if err != nil {
		return vfs.Quota{}, err
	}
	q := vfs.Quota{Total: t, Used: u, Free: -1, Trash: -1}
	if t <= 0 {
		q.Total = -1
	}
	return q, nil
}

func (b *backend) Check(ctx context.Context) error {
	_, _, err := b.member(ctx)
	return err
}

func (b *backend) Search(ctx context.Context, dirID, kw, cursor string, limit int) ([]netdisk.Item, string, error) {
	page, err := parsePage(cursor)
	if err != nil {
		return nil, "", err
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	q := url.Values{"q": {kw}, "_page": {strconv.Itoa(page)}, "_size": {strconv.Itoa(limit)}, "_fetch_total": {"1"},
		"_sort": {"file_type:desc,updated_at:desc"}, "_is_hl": {"0"}}
	var r struct {
		List []qfile `json:"list"`
	}
	var m pageMeta
	if err := b.c.call(ctx, http.MethodGet, "/file/search", q, nil, &r, &m, true); err != nil {
		return nil, "", err
	}
	out := make([]netdisk.Item, 0, len(r.List))
	for _, f := range r.List {
		out = append(out, f.item())
	}
	return out, nextPage(page, limit, len(r.List), m), nil
}

type shareDetail struct {
	ShareID   string `json:"share_id"`
	ShareURL  string `json:"share_url"`
	Title     string `json:"title"`
	Passcode  string `json:"passcode"`
	ExpiredAt int64  `json:"expired_at"`
	CreatedAt int64  `json:"created_at"`
	FirstFid  string `json:"first_fid"`
	Status    int    `json:"status"`
}

func (s shareDetail) info() netdisk.ShareInfo {
	sh := netdisk.ShareInfo{}
	sh.ID, sh.URL, sh.Password = s.ShareID, s.ShareURL, s.Passcode
	sh.Created = netdisk.UnixAuto(s.CreatedAt)
	if exp := netdisk.UnixAuto(s.ExpiredAt); exp.Year() < 2090 {
		sh.Expires = exp
	}
	if s.FirstFid != "" {
		sh.FileIDs = []string{s.FirstFid}
	}
	return sh
}

func validPasscode(p string) bool {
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

func (b *backend) CreateShare(ctx context.Context, items []netdisk.Item, opt vfs.ShareOptions) (netdisk.ShareInfo, error) {
	if opt.Password != "" && !validPasscode(opt.Password) {
		return netdisk.ShareInfo{}, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "%s提取码必须是 4 位字母或数字", b.name())
	}
	exp := 1 // 永久
	switch {
	case opt.Expires <= 0:
	case opt.Expires <= 24*time.Hour:
		exp = 2
	case opt.Expires <= 7*24*time.Hour:
		exp = 3
	case opt.Expires <= 30*24*time.Hour:
		exp = 4
	}
	var fids []string
	for _, it := range items {
		fids = append(fids, it.ID)
	}
	urlType := 1
	if opt.Password != "" {
		urlType = 2
	}
	body := map[string]any{"fid_list": fids, "title": items[0].Name, "url_type": urlType, "expired_type": exp}
	if opt.Password != "" {
		body["passcode"] = opt.Password
	}
	var t taskResp
	if err := b.c.call(ctx, http.MethodPost, "/share", nil, body, &t, nil, false); err != nil {
		return netdisk.ShareInfo{}, err
	}
	raw, err := b.c.waitTask(ctx, t.TaskID)
	if err != nil {
		return netdisk.ShareInfo{}, err
	}
	var tr struct {
		ShareID string `json:"share_id"`
	}
	_ = json.Unmarshal(raw, &tr)
	if tr.ShareID == "" {
		return netdisk.ShareInfo{}, vfs.Errorf("share", "", vfs.ErrUnavailable, "%s没有返回分享 ID", b.name())
	}
	var d shareDetail
	if err := b.c.call(ctx, http.MethodPost, "/share/password", nil, map[string]any{"share_id": tr.ShareID}, &d, nil, true); err != nil {
		return netdisk.ShareInfo{}, err
	}
	if d.ShareID == "" {
		d.ShareID = tr.ShareID
	}
	sh := d.info()
	sh.FileIDs = fids
	if sh.Created.IsZero() {
		sh.Created = time.Now()
	}
	return sh, nil
}

func (b *backend) ListShares(ctx context.Context) ([]netdisk.ShareInfo, error) {
	var out []netdisk.ShareInfo
	for page := 1; page <= 40; page++ {
		var r struct {
			List []shareDetail `json:"list"`
		}
		var m pageMeta
		q := url.Values{"_page": {strconv.Itoa(page)}, "_size": {"50"}, "_order_field": {"created_at"}, "_order_type": {"desc"}, "_fetch_total": {"1"}}
		if err := b.c.call(ctx, http.MethodGet, "/share/mypage/detail", q, nil, &r, &m, true); err != nil {
			return nil, err
		}
		for _, s := range r.List {
			if s.Status != 0 && s.Status != 1 {
				continue // 已失效 / 被取消
			}
			out = append(out, s.info())
		}
		if nextPage(page, 50, len(r.List), m) == "" {
			break
		}
	}
	return out, nil
}

func (b *backend) CancelShare(ctx context.Context, id string) error {
	return b.c.call(ctx, http.MethodPost, "/share/delete", nil, map[string]any{"share_ids": []string{id}}, nil, nil, true)
}
