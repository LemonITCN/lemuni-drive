package pan123

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

type backend struct {
	c    *client
	root string
}

var (
	_ netdisk.Backend       = (*backend)(nil)
	_ netdisk.Getter        = (*backend)(nil)
	_ netdisk.CopyBackend   = (*backend)(nil)
	_ netdisk.TrashBackend  = (*backend)(nil)
	_ netdisk.QuotaBackend  = (*backend)(nil)
	_ netdisk.SearchBackend = (*backend)(nil)
	_ netdisk.ShareBackend  = (*backend)(nil)
	_ netdisk.CheckBackend  = (*backend)(nil)
)

func (b *backend) RootID() string { return b.root }

// pfile 是开放平台返回的文件信息（列表与详情接口字段大小写不一致，两种都收）。
type pfile struct {
	FileID        int64  `json:"fileId"`
	FileID2       int64  `json:"fileID"`
	Filename      string `json:"filename"`
	Type          int    `json:"type"` // 0 文件，1 文件夹
	Size          int64  `json:"size"`
	Etag          string `json:"etag"`
	Status        int    `json:"status"`
	ParentFileID  int64  `json:"parentFileId"`
	ParentFileID2 int64  `json:"parentFileID"`
	Category      int    `json:"category"`
	Trashed       int    `json:"trashed"`
	CreateAt      string `json:"createAt"`
	UpdateAt      string `json:"updateAt"`
}

func (f pfile) id() int64 {
	if f.FileID != 0 {
		return f.FileID
	}
	return f.FileID2
}

func (f pfile) parent() int64 {
	if f.ParentFileID != 0 {
		return f.ParentFileID
	}
	return f.ParentFileID2
}

var shanghai = time.FixedZone("CST", 8*3600)

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.ParseInLocation("2006-01-02 15:04:05", s, shanghai)
	if err != nil {
		return time.Time{}
	}
	return t
}

func (f pfile) item() netdisk.Item {
	it := netdisk.Item{ID: strconv.FormatInt(f.id(), 10), ParentID: strconv.FormatInt(f.parent(), 10), Name: f.Filename,
		IsDir: f.Type == 1, Size: f.Size, ModTime: parseTime(f.UpdateAt)}
	if it.ModTime.IsZero() {
		it.ModTime = parseTime(f.CreateAt)
	}
	if !it.IsDir && len(f.Etag) == 32 {
		it.Hashes = map[string]string{vfs.HashMD5: strings.ToLower(f.Etag)}
	}
	if it.IsDir {
		it.Size = 0
	}
	return it
}

func idNum(id string) int64 {
	n, _ := strconv.ParseInt(id, 10, 64)
	return n
}

// ---------- 列表 ----------

func (b *backend) List(ctx context.Context, dirID, cursor string, limit int) ([]netdisk.Item, string, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	q := url.Values{"parentFileId": {dirID}, "limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		if _, err := strconv.ParseInt(cursor, 10, 64); err != nil {
			return nil, "", vfs.Errorf("list", "", vfs.ErrInvalidPath, "分页游标不正确")
		}
		q.Set("lastFileId", cursor)
	}
	var r struct {
		LastFileID int64   `json:"lastFileId"`
		FileList   []pfile `json:"fileList"`
	}
	if err := b.c.call(ctx, http.MethodGet, "/api/v2/file/list", q, nil, &r, true); err != nil {
		return nil, "", err
	}
	// 列表接口对不存在的目录返回空列表：第一页为空且不是根目录时确认目录还在。
	if cursor == "" && len(r.FileList) == 0 && dirID != "0" {
		if _, err := b.Get(ctx, dirID); err != nil {
			return nil, "", err
		}
	}
	var out []netdisk.Item
	for _, f := range r.FileList {
		if f.Trashed != 0 {
			continue
		}
		out = append(out, f.item())
	}
	next := ""
	if r.LastFileID > 0 {
		next = strconv.FormatInt(r.LastFileID, 10)
	}
	return out, next, nil
}

func (b *backend) Get(ctx context.Context, id string) (netdisk.Item, error) {
	if id == "0" {
		return netdisk.Item{ID: "0", IsDir: true}, nil
	}
	var f pfile
	if err := b.c.call(ctx, http.MethodGet, "/api/v1/file/detail", url.Values{"fileID": {id}}, nil, &f, true); err != nil {
		return netdisk.Item{}, err
	}
	if f.id() == 0 || f.Trashed != 0 {
		return netdisk.Item{}, vfs.Wrap("stat", "", vfs.ErrNotExist, nil)
	}
	return f.item(), nil
}

// ---------- 目录与文件操作 ----------

func (b *backend) Mkdir(ctx context.Context, parentID, n string) (netdisk.Item, error) {
	var r struct {
		DirID int64 `json:"dirID"`
	}
	if err := b.c.call(ctx, http.MethodPost, "/upload/v1/file/mkdir", nil, map[string]any{"name": n, "parentID": parentID}, &r, false); err != nil {
		return netdisk.Item{}, err
	}
	if r.DirID == 0 {
		return netdisk.Item{}, vfs.Errorf("mkdir", "", vfs.ErrUnavailable, "%s没有返回新目录 ID", name)
	}
	return netdisk.Item{ID: strconv.FormatInt(r.DirID, 10), ParentID: parentID, Name: n, IsDir: true, ModTime: time.Now()}, nil
}

func (b *backend) Rename(ctx context.Context, it netdisk.Item, n string) error {
	return b.c.call(ctx, http.MethodPut, "/api/v1/file/name", nil, map[string]any{"fileId": idNum(it.ID), "fileName": n}, nil, true)
}

func (b *backend) Move(ctx context.Context, it netdisk.Item, dst string) error {
	return b.c.call(ctx, http.MethodPost, "/api/v1/file/move", nil,
		map[string]any{"fileIDs": []int64{idNum(it.ID)}, "toParentFileID": idNum(dst)}, nil, true)
}

func (b *backend) Trash(ctx context.Context, it netdisk.Item) (string, error) {
	if err := b.c.call(ctx, http.MethodPost, "/api/v1/file/trash", nil, map[string]any{"fileIDs": []int64{idNum(it.ID)}}, nil, true); err != nil {
		return "", err
	}
	return it.ID, nil
}

func (b *backend) Restore(ctx context.Context, tid string) error {
	if !validID(tid) {
		return vfs.Errorf("restore", "", vfs.ErrInvalidPath, "回收站标识格式不正确")
	}
	var r struct {
		Abnormal []int64 `json:"abnormalFileIDs"`
	}
	if err := b.c.call(ctx, http.MethodPost, "/api/v1/file/recover", nil, map[string]any{"fileIDs": []int64{idNum(tid)}}, &r, true); err != nil {
		return err
	}
	if len(r.Abnormal) > 0 {
		return vfs.Errorf("restore", "", vfs.ErrConflict, "%s：原位置已不存在或有同名条目，未能恢复", name)
	}
	return nil
}

func (b *backend) Purge(ctx context.Context, tid string) error {
	if !validID(tid) {
		return vfs.Errorf("purge", "", vfs.ErrInvalidPath, "回收站标识格式不正确")
	}
	return b.c.call(ctx, http.MethodPost, "/api/v1/file/delete", nil, map[string]any{"fileIDs": []int64{idNum(tid)}}, nil, true)
}

// Delete 是永久删除：开放平台只能先进回收站，再从回收站彻底删除。
func (b *backend) Delete(ctx context.Context, it netdisk.Item) error {
	if _, err := b.Trash(ctx, it); err != nil {
		return err
	}
	if err := b.Purge(ctx, it.ID); err != nil && b.c.deps.Log != nil {
		b.c.deps.Log.Warn("123 云盘：从回收站彻底删除失败（条目留在网盘回收站里）", "id", it.ID, "error", err.Error())
	}
	return nil
}

func (b *backend) Copy(ctx context.Context, it netdisk.Item, dst string) (string, error) {
	if !it.IsDir {
		var r map[string]any
		if err := b.c.call(ctx, http.MethodPost, "/api/v1/file/copy", nil, map[string]any{"fileId": idNum(it.ID), "targetDirId": idNum(dst)}, &r, false); err != nil {
			return "", err
		}
		for _, k := range []string{"fileId", "fileID", "newFileId", "newFileID"} {
			if v, ok := r[k].(float64); ok && v > 0 {
				return strconv.FormatInt(int64(v), 10), nil
			}
		}
		return "", nil
	}
	// 目录走异步复制，轮询到完成。
	var t struct {
		TaskID int64 `json:"taskId"`
	}
	if err := b.c.call(ctx, http.MethodPost, "/api/v1/file/async/copy", nil, map[string]any{"fileIDs": []int64{idNum(it.ID)}, "targetDirId": idNum(dst)}, &t, false); err != nil {
		return "", err
	}
	for i := 0; i < 600; i++ {
		var p struct {
			Status int `json:"status"`
		}
		if err := b.c.call(ctx, http.MethodGet, "/api/v1/file/async/copy/process", url.Values{"taskId": {strconv.FormatInt(t.TaskID, 10)}}, nil, &p, true); err != nil {
			return "", err
		}
		switch p.Status {
		case 2:
			return "", nil
		case 3:
			return "", vfs.Errorf("copy", "", vfs.ErrConflict, "%s：复制任务失败", name)
		}
		if err := sleep(ctx, 500*time.Millisecond); err != nil {
			return "", netdisk.NetErr("copy", "", err)
		}
	}
	return "", vfs.Errorf("copy", "", vfs.ErrUnavailable, "%s：复制任务超时", name)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ---------- 下载 ----------

func (b *backend) DownloadURL(ctx context.Context, it netdisk.Item) (netdisk.DownloadLink, error) {
	var r struct {
		DownloadURL string `json:"downloadUrl"`
	}
	if err := b.c.call(ctx, http.MethodGet, "/api/v1/file/download_info", url.Values{"fileId": {it.ID}}, nil, &r, true); err != nil {
		return netdisk.DownloadLink{}, err
	}
	if !strings.HasPrefix(r.DownloadURL, "https://") && !strings.HasPrefix(r.DownloadURL, "http://") {
		return netdisk.DownloadLink{}, vfs.Errorf("open", "", vfs.ErrUnavailable, "%s没有返回下载地址", name)
	}
	// 下载地址是带签名的临时地址，不需要令牌。
	return netdisk.DownloadLink{URL: r.DownloadURL, Shareable: true}, nil
}

// ---------- 上传 ----------

func (b *backend) Upload(ctx context.Context, u *netdisk.Upload) (netdisk.Item, error) {
	var cr struct {
		FileID      int64    `json:"fileID"`
		Reuse       bool     `json:"reuse"`
		PreuploadID string   `json:"preuploadID"`
		SliceSize   int64    `json:"sliceSize"`
		Servers     []string `json:"servers"`
	}
	body := map[string]any{"parentFileID": idNum(u.ParentID), "filename": u.Name, "etag": u.MD5, "size": u.Size,
		"duplicate": 1, "containDir": false}
	if err := b.c.call(ctx, http.MethodPost, "/upload/v2/file/create", nil, body, &cr, false); err != nil {
		return netdisk.Item{}, err
	}
	item := func(id int64) netdisk.Item {
		return netdisk.Item{ID: strconv.FormatInt(id, 10), ParentID: u.ParentID, Name: u.Name, Size: u.Size, ModTime: time.Now(),
			Hashes: map[string]string{vfs.HashMD5: u.MD5}}
	}
	if cr.Reuse && cr.FileID != 0 {
		// 秒传：网盘里已有相同内容
		u.Report(u.Size)
		return item(cr.FileID), nil
	}
	if cr.PreuploadID == "" || len(cr.Servers) == 0 {
		return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s没有返回上传地址", name)
	}
	server := strings.TrimRight(cr.Servers[0], "/")
	if su, err := url.Parse(server); err != nil || (su.Scheme != "https" && su.Scheme != "http") || su.Host == "" {
		return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的上传地址不正确", name)
	}
	slice := cr.SliceSize
	if slice <= 0 {
		slice = 16 << 20
	}
	var done int64
	for no, off := 1, int64(0); off < u.Size || (u.Size == 0 && no == 1); no, off = no+1, off+slice {
		n := min(slice, u.Size-off)
		if err := b.putSlice(ctx, server, cr.PreuploadID, no, u, off, n); err != nil {
			return netdisk.Item{}, err
		}
		done += n
		u.Report(done)
		if u.Size == 0 {
			break
		}
	}
	for i := 0; i < 120; i++ {
		var r struct {
			Completed bool  `json:"completed"`
			FileID    int64 `json:"fileID"`
		}
		if err := b.c.call(ctx, http.MethodPost, "/upload/v2/file/upload_complete", nil, map[string]any{"preuploadID": cr.PreuploadID}, &r, true); err != nil {
			return netdisk.Item{}, err
		}
		if r.Completed && r.FileID != 0 {
			return item(r.FileID), nil
		}
		// 小文件通常很快校验完：200ms 起步，逐步放宽到 1 秒。
		if err := sleep(ctx, min(time.Duration(200*(i+1))*time.Millisecond, time.Second)); err != nil {
			return netdisk.Item{}, netdisk.NetErr("put", "", err)
		}
	}
	return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s：等待上传校验超时", name)
}

// putSlice 上传一个分片（multipart 表单：preuploadID、sliceNo、sliceMD5、slice）。
func (b *backend) putSlice(ctx context.Context, server, pre string, no int, u *netdisk.Upload, off, n int64) error {
	h := md5.New()
	if _, err := io.Copy(h, u.Section(off, n)); err != nil {
		return vfs.Errorf("put", "", vfs.ErrUnavailable, "读取暂存数据失败")
	}
	sum := hex.EncodeToString(h.Sum(nil))
	for attempt := 0; ; attempt++ {
		tok, err := b.c.token(ctx, false)
		if err != nil {
			return err
		}
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("preuploadID", pre)
		_ = mw.WriteField("sliceNo", strconv.Itoa(no))
		_ = mw.WriteField("sliceMD5", sum)
		fw, _ := mw.CreateFormFile("slice", fmt.Sprintf("%s.part%d", "slice", no))
		if _, err := io.Copy(fw, u.Section(off, n)); err != nil {
			return vfs.Errorf("put", "", vfs.ErrUnavailable, "读取暂存数据失败")
		}
		mw.Close()
		payload := buf.Bytes()
		resp, err := netdisk.Do(ctx, b.c.hc, "put", name, true, func() (*http.Request, error) {
			req, err := http.NewRequest(http.MethodPost, server+"/upload/v2/file/slice", bytes.NewReader(payload))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Platform", "open_platform")
			req.Header.Set("Content-Type", mw.FormDataContentType())
			return req, nil
		})
		if err != nil {
			return err
		}
		var env envelope
		_ = json.Unmarshal(resp.Body, &env)
		if resp.Status == http.StatusOK && env.Code == 0 {
			return nil
		}
		if (env.Code == 401 || resp.Status == http.StatusUnauthorized) && attempt == 0 && b.c.canRenew() {
			if _, err := b.c.token(ctx, true); err != nil {
				return err
			}
			continue
		}
		if attempt < 2 && (env.Code == 429 || resp.Status >= 500) {
			if netdisk.Backoff(ctx, attempt, 0) != nil {
				return netdisk.NetErr("put", "", ctx.Err())
			}
			continue
		}
		if env.Code == 0 {
			env.Code = resp.Status
		}
		return classify(env.Code, resp.Status, env.Message)
	}
}

// ---------- 容量、搜索、分享、检查 ----------

type userInfo struct {
	UID            int64  `json:"uid"`
	Nickname       string `json:"nickname"`
	SpaceUsed      int64  `json:"spaceUsed"`
	SpacePermanent int64  `json:"spacePermanent"`
	SpaceTemp      int64  `json:"spaceTemp"`
}

func (b *backend) user(ctx context.Context) (userInfo, error) {
	var u userInfo
	err := b.c.call(ctx, http.MethodGet, "/api/v1/user/info", nil, nil, &u, true)
	return u, err
}

func (b *backend) Quota(ctx context.Context) (vfs.Quota, error) {
	u, err := b.user(ctx)
	if err != nil {
		return vfs.Quota{}, err
	}
	total := u.SpacePermanent + u.SpaceTemp
	q := vfs.Quota{Total: total, Used: u.SpaceUsed, Free: -1, Trash: -1}
	if total <= 0 {
		q.Total = -1
	}
	return q, nil
}

func (b *backend) Check(ctx context.Context) error {
	_, err := b.user(ctx)
	return err
}

func (b *backend) Search(ctx context.Context, dirID, kw, cursor string, limit int) ([]netdisk.Item, string, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	// searchData 非空时开放平台忽略 parentFileId，在全盘搜索；框架按路径再过滤范围。
	q := url.Values{"parentFileId": {"0"}, "limit": {strconv.Itoa(limit)}, "searchData": {kw}, "searchMode": {"0"}}
	if cursor != "" {
		if _, err := strconv.ParseInt(cursor, 10, 64); err != nil {
			return nil, "", vfs.Errorf("search", "", vfs.ErrInvalidPath, "分页游标不正确")
		}
		q.Set("lastFileId", cursor)
	}
	var r struct {
		LastFileID int64   `json:"lastFileId"`
		FileList   []pfile `json:"fileList"`
	}
	if err := b.c.call(ctx, http.MethodGet, "/api/v2/file/list", q, nil, &r, true); err != nil {
		return nil, "", err
	}
	var out []netdisk.Item
	for _, f := range r.FileList {
		if f.Trashed == 0 {
			out = append(out, f.item())
		}
	}
	next := ""
	if r.LastFileID > 0 {
		next = strconv.FormatInt(r.LastFileID, 10)
	}
	return out, next, nil
}

func shareURL(key string) string { return "https://www.123pan.com/s/" + url.PathEscape(key) }

func (b *backend) CreateShare(ctx context.Context, items []netdisk.Item, opt vfs.ShareOptions) (netdisk.ShareInfo, error) {
	days := 0
	switch {
	case opt.Expires <= 0:
		days = 0
	case opt.Expires <= 24*time.Hour:
		days = 1
	case opt.Expires <= 7*24*time.Hour:
		days = 7
	case opt.Expires <= 30*24*time.Hour:
		days = 30
	default:
		days = 0
	}
	if opt.Password != "" && (len(opt.Password) < 4 || len(opt.Password) > 8) {
		return netdisk.ShareInfo{}, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "123 云盘提取码为 4～8 位")
	}
	var ids []string
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	body := map[string]any{"shareName": items[0].Name, "shareExpire": days, "fileIDList": strings.Join(ids, ",")}
	if opt.Password != "" {
		body["sharePwd"] = opt.Password
	}
	var r struct {
		ShareID  int64  `json:"shareID"`
		ShareKey string `json:"shareKey"`
	}
	if err := b.c.call(ctx, http.MethodPost, "/api/v1/share/create", nil, body, &r, false); err != nil {
		return netdisk.ShareInfo{}, err
	}
	if r.ShareKey == "" {
		return netdisk.ShareInfo{}, vfs.Errorf("share", "", vfs.ErrUnavailable, "%s没有返回分享链接", name)
	}
	sh := netdisk.ShareInfo{FileIDs: ids}
	sh.ID = strconv.FormatInt(r.ShareID, 10)
	sh.URL = shareURL(r.ShareKey)
	sh.Password = opt.Password
	sh.Created = time.Now()
	if days > 0 {
		sh.Expires = time.Now().Add(time.Duration(days) * 24 * time.Hour)
	}
	return sh, nil
}

func (b *backend) ListShares(ctx context.Context) ([]netdisk.ShareInfo, error) {
	var out []netdisk.ShareInfo
	last := int64(0)
	for page := 0; page < 50; page++ {
		var r struct {
			LastShareID int64 `json:"lastShareId"`
			ShareList   []struct {
				ShareID    int64  `json:"shareId"`
				ShareKey   string `json:"shareKey"`
				ShareName  string `json:"shareName"`
				Expiration string `json:"expiration"`
				Expired    int    `json:"expired"`
				SharePwd   string `json:"sharePwd"`
			} `json:"shareList"`
		}
		q := url.Values{"limit": {"100"}}
		if last > 0 {
			q.Set("lastShareId", strconv.FormatInt(last, 10))
		}
		if err := b.c.call(ctx, http.MethodGet, "/api/v1/share/list", q, nil, &r, true); err != nil {
			return nil, err
		}
		for _, s := range r.ShareList {
			if s.Expired != 0 {
				continue
			}
			var sh netdisk.ShareInfo
			sh.ID = strconv.FormatInt(s.ShareID, 10)
			sh.URL = shareURL(s.ShareKey)
			sh.Password = s.SharePwd
			sh.Expires = parseTime(s.Expiration)
			if sh.Expires.Year() > 2090 {
				sh.Expires = time.Time{}
			}
			out = append(out, sh)
		}
		if r.LastShareID <= 0 || r.LastShareID == last {
			break
		}
		last = r.LastShareID
	}
	return out, nil
}

// CancelShare：开放平台没有提供取消分享的接口（2026-12 查证），请在 123 云盘 App 或网页里取消。
func (b *backend) CancelShare(ctx context.Context, id string) error {
	return vfs.Errorf("share", "", vfs.ErrNotSupported, "123 云盘开放平台不支持取消分享，请在 123 云盘 App 或网页里取消")
}
