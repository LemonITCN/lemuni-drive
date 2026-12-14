package cloud115

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// downloadUA 是取下载地址与下载时用的 User-Agent（115 的下载地址与 User-Agent 绑定，两处必须一致）。
const downloadUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36 LemuniDrive"

type backend struct {
	c    *client
	root string
	web  *webAcct // 网页版账号（分享管理用，可能没填 Cookie）
}

var (
	_ netdisk.Backend       = (*backend)(nil)
	_ netdisk.Getter        = (*backend)(nil)
	_ netdisk.CopyBackend   = (*backend)(nil)
	_ netdisk.QuotaBackend  = (*backend)(nil)
	_ netdisk.SearchBackend = (*backend)(nil)
	_ netdisk.CheckBackend  = (*backend)(nil)
)

func (b *backend) RootID() string { return b.root }

// ofile 是列表接口返回的条目。
type ofile struct {
	Fid  flexStr `json:"fid"`
	Pid  flexStr `json:"pid"`
	Fc   flexStr `json:"fc"` // 0 文件夹，1 文件
	Fn   string  `json:"fn"`
	Fs   flexInt `json:"fs"`
	Pc   string  `json:"pc"`
	Sha1 string  `json:"sha1"`
	Upt  flexInt `json:"upt"`
	Uet  flexInt `json:"uet"`
	// Isv 为 1 表示视频文件；Thumb 是图片缩略图地址（只有图片有）
	Isv   flexInt `json:"isv"`
	Thumb string  `json:"thumb"`
}

func (f ofile) item() netdisk.Item {
	it := netdisk.Item{ID: string(f.Fid), ParentID: string(f.Pid), Name: f.Fn, IsDir: f.Fc == "0"}
	it.ModTime = netdisk.UnixAuto(int64(f.Upt))
	if it.ModTime.IsZero() {
		it.ModTime = netdisk.UnixAuto(int64(f.Uet))
	}
	if !it.IsDir {
		it.Size = int64(f.Fs)
		if len(f.Sha1) == 40 {
			it.Hashes = map[string]string{vfs.HashSHA1: strings.ToLower(f.Sha1)}
		}
	}
	if f.Pc != "" {
		it.Aux = map[string]string{"pick_code": f.Pc}
	}
	if !it.IsDir && (f.Thumb != "" || f.Isv == 1) {
		if it.Aux == nil {
			it.Aux = map[string]string{}
		}
		if f.Thumb != "" {
			it.Aux["thumb"] = f.Thumb
		}
		if f.Isv == 1 {
			it.Aux["video"] = "1"
		}
	}
	return it
}

func (b *backend) List(ctx context.Context, dirID, cursor string, limit int) ([]netdisk.Item, string, error) {
	off := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 {
			return nil, "", vfs.Errorf("list", "", vfs.ErrInvalidPath, "分页游标不正确")
		}
		off = n
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	q := url.Values{"cid": {dirID}, "limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(off)}, "show_dir": {"1"},
		"cur": {"1"}, "o": {"file_name"}, "asc": {"1"}}
	var data []ofile
	env, err := b.c.callRaw(ctx, http.MethodGet, "/open/ufile/files", q, &data, true)
	if err != nil {
		return nil, "", err
	}
	var meta struct {
		Count flexInt `json:"count"`
		Cid   flexStr `json:"cid"`
	}
	_ = json.Unmarshal(rawOf(env), &meta)
	// 115 对不存在的目录会回退到根目录列表：返回的 cid 与请求的不同就是目录不存在。
	if meta.Cid != "" && string(meta.Cid) != dirID {
		return nil, "", vfs.Wrap("list", "", vfs.ErrNotExist, nil)
	}
	out := make([]netdisk.Item, 0, len(data))
	for _, f := range data {
		out = append(out, f.item())
	}
	next := ""
	if len(data) > 0 && off+len(data) < int(meta.Count) {
		next = strconv.Itoa(off + len(data))
	}
	return out, next, nil
}

// rawOf 取出整个响应（列表接口的 count、cid 在顶层）。
func rawOf(env *envelope) []byte {
	if env == nil {
		return nil
	}
	return env.raw
}

func (b *backend) Get(ctx context.Context, id string) (netdisk.Item, error) {
	if id == "0" {
		return netdisk.Item{ID: "0", IsDir: true}, nil
	}
	var r struct {
		FileID   flexStr `json:"file_id"`
		FileName string  `json:"file_name"`
		Category flexStr `json:"file_category"` // 0 文件夹，1 文件
		Size     flexInt `json:"size_byte"`
		Sha1     string  `json:"sha1"`
		PickCode string  `json:"pick_code"`
		Utime    flexInt `json:"utime"`
		Ptime    flexInt `json:"ptime"`
		Paths    []struct {
			FileID   flexStr `json:"file_id"`
			FileName string  `json:"file_name"`
		} `json:"paths"`
	}
	if err := b.c.call(ctx, http.MethodGet, "/open/folder/get_info", url.Values{"file_id": {id}}, &r, true); err != nil {
		return netdisk.Item{}, err
	}
	if r.FileID == "" {
		return netdisk.Item{}, vfs.Wrap("stat", "", vfs.ErrNotExist, nil)
	}
	it := netdisk.Item{ID: string(r.FileID), Name: r.FileName, IsDir: r.Category == "0", ModTime: netdisk.UnixAuto(int64(r.Utime))}
	if len(r.Paths) > 0 {
		it.ParentID = string(r.Paths[len(r.Paths)-1].FileID)
	}
	if !it.IsDir {
		it.Size = int64(r.Size)
		if len(r.Sha1) == 40 {
			it.Hashes = map[string]string{vfs.HashSHA1: strings.ToLower(r.Sha1)}
		}
	}
	if r.PickCode != "" {
		it.Aux = map[string]string{"pick_code": r.PickCode}
	}
	return it, nil
}

func (b *backend) Mkdir(ctx context.Context, parentID, n string) (netdisk.Item, error) {
	var r struct {
		FileID   flexStr `json:"file_id"`
		FileName string  `json:"file_name"`
	}
	if err := b.c.call(ctx, http.MethodPost, "/open/folder/add", url.Values{"pid": {parentID}, "file_name": {n}}, &r, false); err != nil {
		return netdisk.Item{}, err
	}
	if r.FileID == "" {
		return netdisk.Item{}, vfs.Errorf("mkdir", "", vfs.ErrUnavailable, "%s没有返回新目录 ID", name)
	}
	return netdisk.Item{ID: string(r.FileID), ParentID: parentID, Name: n, IsDir: true, ModTime: time.Now()}, nil
}

func (b *backend) Rename(ctx context.Context, it netdisk.Item, n string) error {
	return b.c.call(ctx, http.MethodPost, "/open/ufile/update", url.Values{"file_id": {it.ID}, "file_name": {n}}, nil, true)
}

func (b *backend) Move(ctx context.Context, it netdisk.Item, dst string) error {
	return b.c.call(ctx, http.MethodPost, "/open/ufile/move", url.Values{"file_ids": {it.ID}, "to_cid": {dst}}, nil, true)
}

func (b *backend) Copy(ctx context.Context, it netdisk.Item, dst string) (string, error) {
	// nodupli=1：目标目录已有同名条目时报错，不自动改名（框架已确认目标不存在）。
	err := b.c.call(ctx, http.MethodPost, "/open/ufile/copy", url.Values{"pid": {dst}, "file_id": {it.ID}, "nodupli": {"1"}}, nil, false)
	return "", err
}

// Delete 删除条目。开放平台的删除进 115 回收站（由 115 按自己的规则定期清理）。
func (b *backend) Delete(ctx context.Context, it netdisk.Item) error {
	p := url.Values{"file_ids": {it.ID}}
	if it.ParentID != "" {
		p.Set("parent_id", it.ParentID)
	}
	return b.c.call(ctx, http.MethodPost, "/open/ufile/delete", p, nil, true)
}

func (b *backend) pickCode(ctx context.Context, it netdisk.Item) (string, error) {
	if pc := it.Aux["pick_code"]; pc != "" {
		return pc, nil
	}
	g, err := b.Get(ctx, it.ID)
	if err != nil {
		return "", err
	}
	if pc := g.Aux["pick_code"]; pc != "" {
		return pc, nil
	}
	return "", vfs.Errorf("open", "", vfs.ErrUnavailable, "%s没有返回文件提取码", name)
}

func (b *backend) DownloadURL(ctx context.Context, it netdisk.Item) (netdisk.DownloadLink, error) {
	pc, err := b.pickCode(ctx, it)
	if err != nil {
		return netdisk.DownloadLink{}, err
	}
	// downurl 要求请求的 User-Agent 与下载时一致，单独发请求。
	var data map[string]struct {
		FileName string  `json:"file_name"`
		FileSize flexInt `json:"file_size"`
		URL      struct {
			URL string `json:"url"`
		} `json:"url"`
	}
	if err := b.c.callUA(ctx, "/open/ufile/downurl", url.Values{"pick_code": {pc}}, downloadUA, &data); err != nil {
		return netdisk.DownloadLink{}, err
	}
	for _, v := range data {
		if strings.HasPrefix(v.URL.URL, "https://") || strings.HasPrefix(v.URL.URL, "http://") {
			return netdisk.DownloadLink{URL: v.URL.URL, Header: http.Header{"User-Agent": {downloadUA}}, Shareable: true,
				Expires: time.Now().Add(30 * time.Minute)}, nil
		}
	}
	return netdisk.DownloadLink{}, vfs.Errorf("open", "", vfs.ErrUnavailable, "%s没有返回下载地址", name)
}

// ---------- 上传 ----------

type initResp struct {
	Status    flexInt `json:"status"` // 1 需要上传，2 秒传完成，6/7/8 需要二次校验
	FileID    flexStr `json:"file_id"`
	PickCode  string  `json:"pick_code"`
	SignKey   string  `json:"sign_key"`
	SignCheck string  `json:"sign_check"`
	Target    string  `json:"target"`
	Bucket    string  `json:"bucket"`
	Object    string  `json:"object"`
	Callback  struct {
		Callback    string `json:"callback"`
		CallbackVar string `json:"callback_var"`
	} `json:"callback"`
}

func sha1Range(u *netdisk.Upload, off, n int64) (string, error) {
	h := sha1.New()
	if _, err := io.Copy(h, u.Section(off, n)); err != nil {
		return "", vfs.Errorf("put", "", vfs.ErrUnavailable, "读取暂存数据失败")
	}
	return strings.ToUpper(hex.EncodeToString(h.Sum(nil))), nil
}

func (b *backend) Upload(ctx context.Context, u *netdisk.Upload) (netdisk.Item, error) {
	preid, err := sha1Range(u, 0, min(u.Size, 128<<10))
	if err != nil {
		return netdisk.Item{}, err
	}
	p := url.Values{"file_name": {u.Name}, "file_size": {strconv.FormatInt(u.Size, 10)}, "target": {"U_1_" + u.ParentID},
		"fileid": {strings.ToUpper(u.SHA1)}, "preid": {preid}, "topupload": {"0"}}
	var r initResp
	for round := 0; ; round++ {
		if err := b.c.call(ctx, http.MethodPost, "/open/upload/init", p, &r, false); err != nil {
			return netdisk.Item{}, err
		}
		if (r.Status == 6 || r.Status == 7 || r.Status == 8) && round == 0 {
			// 二次校验：按服务端给的区间算 SHA1 再提交一次。
			a, z, ok := parseRange(r.SignCheck, u.Size)
			if !ok || r.SignKey == "" {
				return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的校验区间不正确", name)
			}
			v, err := sha1Range(u, a, z-a+1)
			if err != nil {
				return netdisk.Item{}, err
			}
			p.Set("sign_key", r.SignKey)
			p.Set("sign_val", v)
			continue
		}
		break
	}
	item := func(id, pc string) netdisk.Item {
		it := netdisk.Item{ID: id, ParentID: u.ParentID, Name: u.Name, Size: u.Size, ModTime: time.Now(),
			Hashes: map[string]string{vfs.HashSHA1: u.SHA1}}
		if pc != "" {
			it.Aux = map[string]string{"pick_code": pc}
		}
		return it
	}
	switch r.Status {
	case 2:
		if r.FileID == "" {
			return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s没有返回新文件 ID", name)
		}
		u.Report(u.Size)
		return item(string(r.FileID), r.PickCode), nil
	case 1:
	default:
		return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s：上传初始化状态 %d", name, r.Status)
	}
	if r.Bucket == "" || r.Object == "" || r.Callback.Callback == "" {
		return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s没有返回上传参数", name)
	}
	var cred ossCred
	if err := b.c.call(ctx, http.MethodGet, "/open/upload/get_token", nil, &cred, true); err != nil {
		return netdisk.Item{}, err
	}
	if cred.AccessKeyID == "" || cred.Endpoint == "" {
		return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s没有返回上传凭据", name)
	}
	base, err := ossBase(b.c.ep, cred.Endpoint, r.Bucket)
	if err != nil {
		return netdisk.Item{}, err
	}
	o := &ossClient{hc: b.c.hc, cred: cred, bucket: r.Bucket, object: r.Object, base: base}
	body, err := o.multipartUpload(ctx, u, r.Callback.Callback, r.Callback.CallbackVar)
	if err != nil {
		return netdisk.Item{}, err
	}
	var cb struct {
		State json.RawMessage `json:"state"`
		Code  int             `json:"code"`
		Msg   string          `json:"message"`
		Data  struct {
			FileID   flexStr `json:"file_id"`
			PickCode string  `json:"pick_code"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &cb) != nil || (envelope{State: cb.State}).ok() == false || cb.Data.FileID == "" {
		return netdisk.Item{}, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s：上传回调没有返回新文件", name)
	}
	return item(string(cb.Data.FileID), cb.Data.PickCode), nil
}

func parseRange(s string, size int64) (int64, int64, bool) {
	a, z, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, false
	}
	x, err1 := strconv.ParseInt(a, 10, 64)
	y, err2 := strconv.ParseInt(z, 10, 64)
	if err1 != nil || err2 != nil || x < 0 || y < x || y >= size {
		return 0, 0, false
	}
	return x, y, true
}

func ossBase(ep endpoints, endpoint, bucket string) (string, error) {
	if !validBucket(bucket) {
		return "", vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的存储桶不正确", name)
	}
	if ep.OSS != nil {
		return ep.OSS(endpoint, bucket), nil
	}
	host := endpoint
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	host = strings.TrimRight(host, "/")
	if host == "" || strings.ContainsAny(host, "/?#@ ") || !strings.HasSuffix(host, ".aliyuncs.com") {
		return "", vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的上传地址不正确", name)
	}
	return "https://" + bucket + "." + host, nil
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

// ---------- 容量、搜索、检查 ----------

type userInfo struct {
	UserID    flexStr `json:"user_id"`
	UserName  string  `json:"user_name"`
	SpaceInfo struct {
		Total struct {
			Size flexInt `json:"size"`
		} `json:"all_total"`
		Remain struct {
			Size flexInt `json:"size"`
		} `json:"all_remain"`
		Use struct {
			Size flexInt `json:"size"`
		} `json:"all_use"`
	} `json:"rt_space_info"`
}

func (b *backend) user(ctx context.Context) (userInfo, error) {
	var u userInfo
	err := b.c.call(ctx, http.MethodGet, "/open/user/info", nil, &u, true)
	return u, err
}

func (b *backend) Quota(ctx context.Context) (vfs.Quota, error) {
	u, err := b.user(ctx)
	if err != nil {
		return vfs.Quota{}, err
	}
	q := vfs.Quota{Total: int64(u.SpaceInfo.Total.Size), Used: int64(u.SpaceInfo.Use.Size), Free: int64(u.SpaceInfo.Remain.Size), Trash: -1}
	if q.Total <= 0 {
		q.Total, q.Free = -1, -1
	}
	return q, nil
}

func (b *backend) Check(ctx context.Context) error {
	_, err := b.user(ctx)
	return err
}

func (b *backend) Search(ctx context.Context, dirID, kw, cursor string, limit int) ([]netdisk.Item, string, error) {
	off := 0
	if cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 {
			return nil, "", vfs.Errorf("search", "", vfs.ErrInvalidPath, "分页游标不正确")
		}
		off = n
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	q := url.Values{"search_value": {kw}, "limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(off)}, "cid": {dirID}}
	var data []struct {
		FileID   flexStr `json:"file_id"`
		FileName string  `json:"file_name"`
		FileSize flexInt `json:"file_size"`
		ParentID flexStr `json:"parent_id"`
		Category flexStr `json:"file_category"`
		Sha1     string  `json:"sha1"`
		PickCode string  `json:"pick_code"`
		Utime    flexInt `json:"user_utime"`
	}
	env, err := b.c.callRaw(ctx, http.MethodGet, "/open/ufile/search", q, &data, true)
	if err != nil {
		return nil, "", err
	}
	var meta struct {
		Count flexInt `json:"count"`
	}
	_ = json.Unmarshal(rawOf(env), &meta)
	var out []netdisk.Item
	for _, f := range data {
		it := netdisk.Item{ID: string(f.FileID), ParentID: string(f.ParentID), Name: f.FileName, IsDir: f.Category == "0",
			ModTime: netdisk.UnixAuto(int64(f.Utime))}
		if !it.IsDir {
			it.Size = int64(f.FileSize)
			if len(f.Sha1) == 40 {
				it.Hashes = map[string]string{vfs.HashSHA1: strings.ToLower(f.Sha1)}
			}
		}
		if f.PickCode != "" {
			it.Aux = map[string]string{"pick_code": f.PickCode}
		}
		out = append(out, it)
	}
	next := ""
	if len(data) > 0 && off+len(data) < int(meta.Count) {
		next = strconv.Itoa(off + len(data))
	}
	return out, next, nil
}
