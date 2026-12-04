package baidu

// 两种登录方式下各接口的地址与参数。网页模式用 pan.baidu.com/api/*（Cookie + bdstoken），
// 开放平台模式用 pan.baidu.com/rest/2.0/xpan/*（access_token）。返回结构两边基本一致。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// rfile 是接口返回的一个文件 / 目录。
type rfile struct {
	Errno          bdInt  `json:"errno"`
	FsID           bdInt  `json:"fs_id"`
	Path           string `json:"path"`
	ServerFilename string `json:"server_filename"`
	Size           bdInt  `json:"size"`
	IsDir          bdInt  `json:"isdir"`
	ServerMtime    bdInt  `json:"server_mtime"`
	MD5            string `json:"md5"`
	Dlink          string `json:"dlink"`
	Category       bdInt  `json:"category"`
}

func (f rfile) name() string {
	if f.ServerFilename != "" {
		return f.ServerFilename
	}
	if i := strings.LastIndex(f.Path, "/"); i >= 0 {
		return f.Path[i+1:]
	}
	return f.Path
}

type listResp struct {
	List    []rfile `json:"list"`
	Info    []rfile `json:"info"`
	HasMore bdInt   `json:"has_more"`
}

func (c *client) panFile(method string) (string, url.Values) {
	return c.ep.Pan + "/rest/2.0/xpan/file", url.Values{"method": {method}}
}

// listDir 列出目录的一页（start 从 0 开始）。
func (c *client) listDir(ctx context.Context, dir string, start, limit int) ([]rfile, error) {
	var res listResp
	var err error
	if c.web {
		q := url.Values{"dir": {dir}, "page": {strconv.Itoa(start/limit + 1)}, "num": {strconv.Itoa(limit)},
			"order": {"name"}, "desc": {"0"}, "showempty": {"0"}}
		err = c.call(ctx, http.MethodGet, c.ep.Pan+"/api/list", q, nil, false, &res)
	} else {
		ep, q := c.panFile("list")
		q.Set("dir", dir)
		q.Set("start", strconv.Itoa(start))
		q.Set("limit", strconv.Itoa(limit))
		q.Set("order", "name")
		err = c.call(ctx, http.MethodGet, ep, q, nil, false, &res)
	}
	return res.List, err
}

// filemetasByPath 是网页模式按路径查询元信息（可带下载地址）。
func (c *client) filemetasByPath(ctx context.Context, full string, dlink bool) (rfile, error) {
	target, _ := json.Marshal([]string{full})
	q := url.Values{"target": {string(target)}, "dlink": {"0"}, "blocks": {"0"}}
	if dlink {
		q.Set("dlink", "1")
	}
	var res listResp
	err := c.call(ctx, http.MethodGet, c.ep.Pan+"/api/filemetas", q, nil, false, &res)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.Code == 12 {
			if len(res.Info) == 1 && res.Info[0].Errno != 0 {
				return rfile{}, &apiError{Code: int64(res.Info[0].Errno)}
			}
			return rfile{}, &apiError{Code: -9}
		}
		return rfile{}, err
	}
	if len(res.Info) == 0 {
		return rfile{}, &apiError{Code: -9}
	}
	f := res.Info[0]
	if f.Errno != 0 {
		return rfile{}, &apiError{Code: int64(f.Errno)}
	}
	if f.Path != "" && f.Path != full {
		return rfile{}, &apiError{Code: -9}
	}
	return f, nil
}

// filemetasByID 是开放平台按 fs_id 查询元信息与下载地址。
func (c *client) filemetasByID(ctx context.Context, fsID int64) (rfile, error) {
	q := url.Values{"method": {"filemetas"}, "fsids": {"[" + itoa(fsID) + "]"}, "dlink": {"1"}}
	var res listResp
	if err := c.call(ctx, http.MethodGet, c.ep.Pan+"/rest/2.0/xpan/multimedia", q, nil, false, &res); err != nil {
		return rfile{}, err
	}
	if len(res.List) != 1 {
		return rfile{}, &apiError{Code: -9}
	}
	return res.List[0], nil
}

type precreateResp struct {
	ReturnType bdInt   `json:"return_type"`
	UploadID   string  `json:"uploadid"`
	BlockList  []bdInt `json:"block_list"`
	Info       rfile   `json:"info"`
}

func (c *client) precreate(ctx context.Context, form url.Values) (precreateResp, error) {
	var res precreateResp
	var err error
	if c.web {
		err = c.call(ctx, http.MethodPost, c.ep.Pan+"/api/precreate", url.Values{}, &body{form: form}, true, &res)
	} else {
		ep, q := c.panFile("precreate")
		err = c.call(ctx, http.MethodPost, ep, q, &body{form: form}, false, &res)
	}
	return res, err
}

// createFile 是 create 接口：合并分片成文件（isdir=0），或建目录（isdir=1）。
func (c *client) createFile(ctx context.Context, form url.Values) (rfile, error) {
	var res rfile
	var err error
	if c.web {
		err = c.call(ctx, http.MethodPost, c.ep.Pan+"/api/create", url.Values{}, &body{form: form}, true, &res)
	} else {
		ep, q := c.panFile("create")
		err = c.call(ctx, http.MethodPost, ep, q, &body{form: form}, false, &res)
	}
	return res, err
}

type locateResp struct {
	Servers    []struct{ Server string } `json:"servers"`
	BakServers []struct{ Server string } `json:"bak_servers"`
	Host       string                    `json:"host"`
}

// uploadHost 用 locateupload 取上传域名，失败时退回默认的 PCS 地址。只接受百度自己的 https 域名。
func (c *client) uploadHost(ctx context.Context, full, uploadID string) string {
	var loc locateResp
	q := url.Values{"method": {"locateupload"}, "appid": {webAppID}, "path": {full},
		"uploadid": {uploadID}, "upload_version": {"2.0"}}
	if err := c.call(ctx, http.MethodGet, c.ep.PCS+"/rest/2.0/pcs/file", q, nil, false, &loc); err == nil {
		for _, list := range [][]struct{ Server string }{loc.Servers, loc.BakServers} {
			for _, s := range list {
				if c.trusted(s.Server) {
					return strings.TrimSuffix(s.Server, "/")
				}
			}
		}
	}
	return c.ep.PCS
}

type manageResp struct {
	Info []struct {
		Errno bdInt  `json:"errno"`
		Path  string `json:"path"`
	} `json:"info"`
	TaskID bdInt `json:"taskid"`
}

// fileManager 调用 filemanager（delete / move / copy / rename），同步执行。批量失败时返回第一个失败项的错误码。
func (c *client) fileManager(ctx context.Context, opera string, items any, ondup string) error {
	list, _ := json.Marshal(items)
	form := url.Values{"async": {"0"}, "filelist": {string(list)}}
	if ondup != "" {
		form.Set("ondup", ondup)
	}
	var res manageResp
	var err error
	if c.web {
		q := url.Values{"opera": {opera}, "async": {"0"}, "onnest": {"fail"}}
		err = c.call(ctx, http.MethodPost, c.ep.Pan+"/api/filemanager", q, &body{form: form}, true, &res)
	} else {
		ep, q := c.panFile("filemanager")
		q.Set("opera", opera)
		err = c.call(ctx, http.MethodPost, ep, q, &body{form: form}, false, &res)
	}
	var ae *apiError
	if errors.As(err, &ae) && ae.Code == 12 {
		for _, it := range res.Info {
			if it.Errno != 0 {
				return &apiError{Code: int64(it.Errno)}
			}
		}
	}
	if err != nil {
		return err
	}
	for _, it := range res.Info {
		if it.Errno != 0 {
			return &apiError{Code: int64(it.Errno)}
		}
	}
	return nil
}

func (c *client) search(ctx context.Context, dir, key string, recursive bool, page, num int) (listResp, error) {
	rec := "0"
	if recursive {
		rec = "1"
	}
	var res listResp
	var err error
	if c.web {
		q := url.Values{"key": {key}, "dir": {dir}, "recursion": {rec}, "page": {strconv.Itoa(page)}, "num": {strconv.Itoa(num)}, "order": {"name"}}
		err = c.call(ctx, http.MethodGet, c.ep.Pan+"/api/search", q, nil, false, &res)
	} else {
		ep, q := c.panFile("search")
		q.Set("key", key)
		q.Set("dir", dir)
		q.Set("recursion", rec)
		q.Set("page", strconv.Itoa(page))
		q.Set("num", strconv.Itoa(num))
		err = c.call(ctx, http.MethodGet, ep, q, nil, false, &res)
	}
	return res, err
}

type quotaResp struct {
	Total bdInt `json:"total"`
	Used  bdInt `json:"used"`
	Free  bdInt `json:"free"`
}

func (c *client) quota(ctx context.Context) (quotaResp, error) {
	var res quotaResp
	q := url.Values{"checkfree": {"1"}, "checkexpire": {"1"}}
	err := c.call(ctx, http.MethodGet, c.ep.Pan+"/api/quota", q, nil, false, &res)
	return res, err
}

// ---------------- 仅网页模式 ----------------

func (c *client) recycle(ctx context.Context, action string, fsID int64) error {
	form := url.Values{"fidlist": {"[" + itoa(fsID) + "]"}}
	q := url.Values{}
	if action == "restore" {
		q.Set("async", "0")
	}
	return c.call(ctx, http.MethodPost, c.ep.Pan+"/api/recycle/"+action, q, &body{form: form}, true, nil)
}

type shareSetResp struct {
	ShareID  bdInt  `json:"shareid"`
	Link     string `json:"link"`
	ShortURL string `json:"shorturl"`
	Ctime    bdInt  `json:"ctime"`
}

func (c *client) shareSet(ctx context.Context, fids []int64, period int, pwd string) (shareSetResp, error) {
	ids, _ := json.Marshal(fids)
	form := url.Values{"fid_list": {string(ids)}, "schannel": {"4"}, "channel_list": {"[]"},
		"period": {strconv.Itoa(period)}, "pwd": {pwd}}
	var res shareSetResp
	err := c.call(ctx, http.MethodPost, c.ep.Pan+"/share/set", url.Values{}, &body{form: form}, true, &res)
	return res, err
}

type shareRecord struct {
	ShareID     bdInt   `json:"shareId"`
	FsIDs       []bdInt `json:"fsIds"`
	TypicalPath string  `json:"typicalPath"`
	Shortlink   string  `json:"shortlink"`
	Passwd      string  `json:"passwd"`
	ExpiredTime bdInt   `json:"expiredTime"`
	Ctime       bdInt   `json:"ctime"`
}

func (c *client) shareRecords(ctx context.Context, page, num int) ([]shareRecord, error) {
	var res struct {
		List []shareRecord `json:"list"`
	}
	q := url.Values{"page": {strconv.Itoa(page)}, "num": {strconv.Itoa(num)}, "order": {"ctime"}, "desc": {"1"}}
	err := c.call(ctx, http.MethodGet, c.ep.Pan+"/share/record", q, nil, false, &res)
	return res.List, err
}

func (c *client) shareCancel(ctx context.Context, id int64) error {
	form := url.Values{"shareid_list": {"[" + itoa(id) + "]"}}
	return c.call(ctx, http.MethodPost, c.ep.Pan+"/share/cancel", url.Values{}, &body{form: form}, true, nil)
}

func unixTime(n bdInt) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	return time.Unix(int64(n), 0)
}
