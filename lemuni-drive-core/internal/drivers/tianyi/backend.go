package tianyi

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	_ netdisk.CopyBackend   = (*backend)(nil)
	_ netdisk.TrashBackend  = (*backend)(nil)
	_ netdisk.QuotaBackend  = (*backend)(nil)
	_ netdisk.SearchBackend = (*backend)(nil)
	_ netdisk.ShareBackend  = (*backend)(nil)
	_ netdisk.CheckBackend  = (*backend)(nil)
)

func (b *backend) RootID() string { return b.root }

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

// idStr 接受数字或字符串形式的 ID。
type idStr string

func (f *idStr) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "null" {
		s = ""
	}
	*f = idStr(s)
	return nil
}

type tfile struct {
	ID         idStr  `json:"id"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	Md5        string `json:"md5"`
	LastOpTime string `json:"lastOpTime"`
	CreateDate string `json:"createDate"`
	ParentID   idStr  `json:"parentId"`
	IsFolder   *bool  `json:"isFolder"`
	// Icon 是图片 / 视频的缩略图地址（列表带 iconOption=5 时返回）
	Icon *struct {
		SmallURL  string `json:"smallUrl"`
		MediumURL string `json:"mediumUrl"`
		LargeURL  string `json:"largeUrl"`
		Max600    string `json:"max600"`
	} `json:"icon"`
}

func (f tfile) item(dir bool, parent string) netdisk.Item {
	it := netdisk.Item{ID: string(f.ID), ParentID: string(f.ParentID), Name: f.Name, IsDir: dir, ModTime: parseTime(f.LastOpTime)}
	if it.ParentID == "" {
		it.ParentID = parent
	}
	if it.ModTime.IsZero() {
		it.ModTime = parseTime(f.CreateDate)
	}
	if !dir {
		it.Size = f.Size
		if len(f.Md5) == 32 {
			it.Hashes = map[string]string{vfs.HashMD5: strings.ToLower(f.Md5)}
		}
		if ic := f.Icon; ic != nil {
			aux := map[string]string{}
			for k, v := range map[string]string{"icon_small": ic.SmallURL, "icon_medium": ic.MediumURL, "icon_large": ic.LargeURL, "icon_600": ic.Max600} {
				if v != "" {
					aux[k] = v
				}
			}
			if len(aux) > 0 {
				it.Aux = aux
			}
		}
	}
	return it
}

// folderFlag 是批量任务里的 isFolder。
func folderFlag(it netdisk.Item) int {
	if it.IsDir {
		return 1
	}
	return 0
}

type listResp struct {
	FileListAO struct {
		Count      int     `json:"count"`
		FileList   []tfile `json:"fileList"`
		FolderList []tfile `json:"folderList"`
	} `json:"fileListAO"`
}

func (r listResp) items(parent string) []netdisk.Item {
	var out []netdisk.Item
	for _, f := range r.FileListAO.FolderList {
		out = append(out, f.item(true, parent))
	}
	for _, f := range r.FileListAO.FileList {
		out = append(out, f.item(false, parent))
	}
	return out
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

func (b *backend) List(ctx context.Context, dirID, cursor string, limit int) ([]netdisk.Item, string, error) {
	page, err := parsePage(cursor)
	if err != nil {
		return nil, "", err
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	q := url.Values{"pageSize": {strconv.Itoa(limit)}, "pageNum": {strconv.Itoa(page)}, "mediaType": {"0"}, "folderId": {dirID},
		"iconOption": {"5"}, "orderBy": {"filename"}, "descending": {"false"}}
	var r listResp
	if err := b.c.web(ctx, http.MethodGet, "/api/open/file/listFiles.action", q, &r, true); err != nil {
		return nil, "", err
	}
	items := r.items(dirID)
	next := ""
	if len(items) > 0 && page*limit < r.FileListAO.Count {
		next = strconv.Itoa(page + 1)
	}
	return items, next, nil
}

func (b *backend) Mkdir(ctx context.Context, parentID, n string) (netdisk.Item, error) {
	var r struct {
		ID   idStr  `json:"id"`
		Name string `json:"name"`
	}
	if err := b.c.web(ctx, http.MethodPost, "/api/open/file/createFolder.action", url.Values{"parentFolderId": {parentID}, "folderName": {n}}, &r, false); err != nil {
		return netdisk.Item{}, err
	}
	if r.ID == "" {
		return netdisk.Item{}, vfs.Errorf("mkdir", "", vfs.ErrUnavailable, "%s没有返回新目录 ID", name)
	}
	nm := r.Name
	if nm == "" {
		nm = n
	}
	return netdisk.Item{ID: string(r.ID), ParentID: parentID, Name: nm, IsDir: true, ModTime: time.Now()}, nil
}

func (b *backend) Rename(ctx context.Context, it netdisk.Item, n string) error {
	if it.IsDir {
		return b.c.web(ctx, http.MethodPost, "/api/open/file/renameFolder.action", url.Values{"folderId": {it.ID}, "destFolderName": {n}}, nil, true)
	}
	return b.c.web(ctx, http.MethodPost, "/api/open/file/renameFile.action", url.Values{"fileId": {it.ID}, "destFileName": {n}}, nil, true)
}

// batch 提交批量任务（MOVE / COPY / DELETE / RESTORE / CLEAR_RECYCLE）并等到完成。
func (b *backend) batch(ctx context.Context, typ string, infos []map[string]any, target string) error {
	ti, _ := json.Marshal(infos)
	p := url.Values{"type": {typ}, "taskInfos": {string(ti)}, "targetFolderId": {target}}
	var r struct {
		TaskID idStr `json:"taskId"`
	}
	// 移动、删除重复提交结果相同；复制会多出一份，不重试。
	if err := b.c.web(ctx, http.MethodPost, "/api/open/batch/createBatchTask.action", p, &r, typ != "COPY"); err != nil {
		return err
	}
	if r.TaskID == "" {
		return vfs.Errorf(strings.ToLower(typ), "", vfs.ErrUnavailable, "%s没有返回任务 ID", name)
	}
	for i := 0; i < 300; i++ {
		var s struct {
			TaskStatus   int `json:"taskStatus"`
			FailedCount  int `json:"failedCount"`
			SuccessCount int `json:"successedCount"`
		}
		if err := b.c.web(ctx, http.MethodPost, "/api/open/batch/checkBatchTask.action", url.Values{"type": {typ}, "taskId": {string(r.TaskID)}}, &s, true); err != nil {
			return err
		}
		switch s.TaskStatus {
		case 4:
			if s.FailedCount > 0 {
				return vfs.Errorf(strings.ToLower(typ), "", vfs.ErrConflict, "%s：批量任务有 %d 项失败", name, s.FailedCount)
			}
			return nil
		case 2:
			return vfs.Errorf(strings.ToLower(typ), "", vfs.ErrExist, "%s：目标位置有同名条目", name)
		}
		d := 200 * time.Millisecond
		if i > 10 {
			d = time.Second
		}
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return netdisk.NetErr(strings.ToLower(typ), "", ctx.Err())
		case <-t.C:
		}
	}
	return vfs.Errorf(strings.ToLower(typ), "", vfs.ErrUnavailable, "%s：批量任务超时", name)
}

func taskInfo(it netdisk.Item) map[string]any {
	return map[string]any{"fileId": it.ID, "fileName": it.Name, "isFolder": folderFlag(it)}
}

func (b *backend) Move(ctx context.Context, it netdisk.Item, dst string) error {
	return b.batch(ctx, "MOVE", []map[string]any{taskInfo(it)}, dst)
}

func (b *backend) Copy(ctx context.Context, it netdisk.Item, dst string) (string, error) {
	return "", b.batch(ctx, "COPY", []map[string]any{taskInfo(it)}, dst)
}

// trashID 把恢复 / 清除回收站要用的信息编码成一个标识：<isFolder>:<id>:<base64 名字>。
func trashID(it netdisk.Item) string {
	return strconv.Itoa(folderFlag(it)) + ":" + it.ID + ":" + base64.RawURLEncoding.EncodeToString([]byte(it.Name))
}

func parseTrashID(t string) (netdisk.Item, error) {
	parts := strings.SplitN(t, ":", 3)
	if len(parts) != 3 || (parts[0] != "0" && parts[0] != "1") || !validID(parts[1]) {
		return netdisk.Item{}, vfs.Errorf("trash", "", vfs.ErrInvalidPath, "回收站标识格式不正确")
	}
	n, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return netdisk.Item{}, vfs.Errorf("trash", "", vfs.ErrInvalidPath, "回收站标识格式不正确")
	}
	return netdisk.Item{ID: parts[1], Name: string(n), IsDir: parts[0] == "1"}, nil
}

func (b *backend) Trash(ctx context.Context, it netdisk.Item) (string, error) {
	if err := b.batch(ctx, "DELETE", []map[string]any{taskInfo(it)}, ""); err != nil {
		return "", err
	}
	return trashID(it), nil
}

func (b *backend) Restore(ctx context.Context, tid string) error {
	it, err := parseTrashID(tid)
	if err != nil {
		return err
	}
	return b.batch(ctx, "RESTORE", []map[string]any{taskInfo(it)}, "")
}

func (b *backend) Purge(ctx context.Context, tid string) error {
	it, err := parseTrashID(tid)
	if err != nil {
		return err
	}
	return b.batch(ctx, "CLEAR_RECYCLE", []map[string]any{taskInfo(it)}, "")
}

// Delete 是永久删除：删进回收站后尽力从回收站清除。
func (b *backend) Delete(ctx context.Context, it netdisk.Item) error {
	tid, err := b.Trash(ctx, it)
	if err != nil {
		return err
	}
	if err := b.Purge(ctx, tid); err != nil && b.c.deps.Log != nil {
		b.c.deps.Log.Warn("天翼云盘：从回收站清除已删除条目失败（条目留在网盘回收站里）", "id", it.ID, "error", err.Error())
	}
	return nil
}

// ---------- 下载 ----------

func (b *backend) DownloadURL(ctx context.Context, it netdisk.Item) (netdisk.DownloadLink, error) {
	var r struct {
		FileDownloadURL string `json:"fileDownloadUrl"`
	}
	if err := b.c.web(ctx, http.MethodGet, "/api/portal/getFileInfo.action", url.Values{"fileId": {it.ID}}, &r, true); err != nil {
		return netdisk.DownloadLink{}, err
	}
	u := r.FileDownloadURL
	if strings.HasPrefix(u, "//") {
		u = "https:" + u
	}
	u = strings.Replace(u, "http://", "https://", 1)
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return netdisk.DownloadLink{}, vfs.Errorf("open", "", vfs.ErrUnavailable, "%s没有返回下载地址", name)
	}
	// 第一跳要带 Cookie，网盘会重定向到带签名的 CDN 地址（不需要凭据，可以作为直链）。
	resp, err := netdisk.Do(ctx, noRedirect(b.c.hc), "open", name, true, func() (*http.Request, error) {
		req, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", webUA)
		req.Header.Set("Cookie", b.c.currentCookie())
		req.Header.Set("Range", "bytes=0-0")
		return req, nil
	})
	if err != nil {
		return netdisk.DownloadLink{}, err
	}
	if resp.Status >= 300 && resp.Status < 400 {
		loc := resp.Header.Get("Location")
		if lu, err := url.Parse(loc); err == nil && (lu.Scheme == "https" || lu.Scheme == "http") && lu.Host != "" {
			return netdisk.DownloadLink{URL: strings.Replace(loc, "http://", "https://", 1), Header: http.Header{"User-Agent": {webUA}},
				Shareable: true, Expires: time.Now().Add(10 * time.Minute)}, nil
		}
	}
	if resp.Status == http.StatusOK || resp.Status == http.StatusPartialContent {
		return netdisk.DownloadLink{URL: u, Header: http.Header{"User-Agent": {webUA}, "Cookie": {b.c.currentCookie()}},
			Expires: time.Now().Add(5 * time.Minute)}, nil
	}
	return netdisk.DownloadLink{}, vfs.Errorf("open", "", vfs.ErrUnavailable, "%s下载地址不可用（HTTP %d）", name, resp.Status)
}

// ---------- 容量、搜索、检查 ----------

func (b *backend) Quota(ctx context.Context) (vfs.Quota, error) {
	var r struct {
		Cloud struct {
			Total int64 `json:"totalSize"`
			Used  int64 `json:"usedSize"`
			Free  int64 `json:"freeSize"`
		} `json:"cloudCapacityInfo"`
	}
	if err := b.c.web(ctx, http.MethodGet, "/api/portal/getUserSizeInfo.action", nil, &r, true); err != nil {
		return vfs.Quota{}, err
	}
	q := vfs.Quota{Total: r.Cloud.Total, Used: r.Cloud.Used, Free: r.Cloud.Free, Trash: -1}
	if q.Total <= 0 {
		q.Total, q.Free = -1, -1
	}
	return q, nil
}

func (b *backend) Check(ctx context.Context) error {
	_, err := b.Quota(ctx)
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
	q := url.Values{"folderId": {dirID}, "filename": {kw}, "recursive": {"1"}, "pageNum": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(limit)},
		"mediaType": {"0"}, "iconOption": {"5"}}
	var r listResp
	if err := b.c.web(ctx, http.MethodGet, "/api/open/file/searchFiles.action", q, &r, true); err != nil {
		return nil, "", err
	}
	var out []netdisk.Item
	for _, it := range r.items("") {
		if it.ParentID != "" {
			out = append(out, it)
		}
	}
	next := ""
	if len(r.FileListAO.FileList)+len(r.FileListAO.FolderList) > 0 && page*limit < r.FileListAO.Count {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

// ---------- 分享 ----------

func (b *backend) CreateShare(ctx context.Context, items []netdisk.Item, opt vfs.ShareOptions) (netdisk.ShareInfo, error) {
	if len(items) != 1 {
		return netdisk.ShareInfo{}, vfs.Errorf("share", "", vfs.ErrNotSupported, "%s一次只能分享一个文件或目录", name)
	}
	if opt.Password != "" {
		return netdisk.ShareInfo{}, vfs.Errorf("share", "", vfs.ErrNotSupported, "%s的访问码由网盘生成，不能自定义", name)
	}
	days := "2099" // 永久
	switch {
	case opt.Expires <= 0:
	case opt.Expires <= 24*time.Hour:
		days = "1"
	case opt.Expires <= 7*24*time.Hour:
		days = "7"
	}
	var r struct {
		ShareLinkList []struct {
			ShareID    idStr  `json:"shareId"`
			URL        string `json:"url"`
			AccessCode string `json:"accessCode"`
		} `json:"shareLinkList"`
	}
	p := url.Values{"fileId": {items[0].ID}, "expireTime": {days}, "shareType": {"3"}}
	if err := b.c.web(ctx, http.MethodPost, "/api/open/share/createShareLink.action", p, &r, false); err != nil {
		return netdisk.ShareInfo{}, err
	}
	if len(r.ShareLinkList) == 0 || r.ShareLinkList[0].URL == "" {
		return netdisk.ShareInfo{}, vfs.Errorf("share", "", vfs.ErrUnavailable, "%s没有返回分享链接", name)
	}
	l := r.ShareLinkList[0]
	sh := netdisk.ShareInfo{FileIDs: []string{items[0].ID}}
	sh.ID, sh.URL, sh.Password, sh.Created = string(l.ShareID), l.URL, l.AccessCode, time.Now()
	if days != "2099" {
		d, _ := strconv.Atoi(days)
		sh.Expires = time.Now().Add(time.Duration(d) * 24 * time.Hour)
	}
	return sh, nil
}

func (b *backend) ListShares(ctx context.Context) ([]netdisk.ShareInfo, error) {
	var out []netdisk.ShareInfo
	for page := 1; page <= 50; page++ {
		var r struct {
			Data []struct {
				ShareID    idStr  `json:"shareId"`
				AccessURL  string `json:"accessURL"`
				AccessCode string `json:"accessCode"`
				FileID     idStr  `json:"fileId"`
				ShareTime  int64  `json:"shareTime"`
				ExpireTime int64  `json:"expireTime"`
			} `json:"data"`
			RecordCount int `json:"recordCount"`
		}
		q := url.Values{"pageNum": {strconv.Itoa(page)}, "pageSize": {"60"}, "shareType": {"1"}}
		if err := b.c.web(ctx, http.MethodGet, "/api/portal/listShares.action", q, &r, true); err != nil {
			return nil, err
		}
		for _, s := range r.Data {
			sh := netdisk.ShareInfo{}
			sh.ID, sh.URL, sh.Password = string(s.ShareID), s.AccessURL, s.AccessCode
			sh.Created = netdisk.UnixAuto(s.ShareTime)
			if e := netdisk.UnixAuto(s.ExpireTime); e.Year() < 2090 {
				sh.Expires = e
			}
			if s.FileID != "" {
				sh.FileIDs = []string{string(s.FileID)}
			}
			out = append(out, sh)
		}
		if len(r.Data) == 0 || page*60 >= r.RecordCount {
			break
		}
	}
	return out, nil
}

func (b *backend) CancelShare(ctx context.Context, id string) error {
	if !validID(id) {
		return vfs.Errorf("share", "", vfs.ErrInvalidPath, "分享 ID 格式不正确")
	}
	return b.c.web(ctx, http.MethodPost, "/api/portal/cancelShare.action", url.Values{"shareIdList": {id}, "cancelType": {"1"}}, nil, true)
}
