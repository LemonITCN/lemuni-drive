package googledrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	mimeFolder   = "application/vnd.google-apps.folder"
	mimeAppsPref = "application/vnd.google-apps."
	fileFields   = "id,name,mimeType,size,modifiedTime,createdTime,md5Checksum,sha1Checksum,sha256Checksum,parents,trashed"
)

// gfile 是 Drive v3 的 File（只取用到的字段）。
type gfile struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	MimeType    string    `json:"mimeType"`
	Size        string    `json:"size"` // int64 以字符串表示
	Modified    time.Time `json:"modifiedTime"`
	Created     time.Time `json:"createdTime"`
	MD5         string    `json:"md5Checksum"`
	SHA1        string    `json:"sha1Checksum"`
	SHA256      string    `json:"sha256Checksum"`
	Parents     []string  `json:"parents"`
	Trashed     bool      `json:"trashed"`
	WebViewLink string    `json:"webViewLink"`
}

func (f *gfile) isDir() bool { return f.MimeType == mimeFolder }

// visible 判断条目能不能在本程序里表示：普通文件与文件夹；在线文档（没有内容）与快捷方式不显示。
func (f *gfile) visible() bool {
	return f.isDir() || !strings.HasPrefix(f.MimeType, mimeAppsPref)
}

func (f *gfile) size() int64 {
	var n int64
	_, _ = fmt.Sscan(f.Size, &n)
	return n
}

func entryOf(p string, f *gfile) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: f.isDir(), ModTime: f.Modified, ID: f.ID}
	if p == "/" {
		e.Name = "/"
	}
	if !e.IsDir {
		e.Size = f.size()
		e.MIME = f.MimeType
		h := map[string]string{}
		if f.MD5 != "" {
			h[vfs.HashMD5] = strings.ToLower(f.MD5)
		}
		if f.SHA1 != "" {
			h[vfs.HashSHA1] = strings.ToLower(f.SHA1)
		}
		if f.SHA256 != "" {
			h[vfs.HashSHA256] = strings.ToLower(f.SHA256)
		}
		if len(h) > 0 {
			e.Hashes = h
		}
	}
	return e
}

// apiErr 把非 2xx 响应转成 vfs 错误（调用方负责关闭响应体）。
func apiErr(op, p string, resp *http.Response) error {
	var ge struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Errors  []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"error"`
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	_ = json.Unmarshal(data, &ge)
	reason := ""
	if len(ge.Error.Errors) > 0 {
		reason = ge.Error.Errors[0].Reason
	}
	msg := oauthflow.Clip(ge.Error.Message)
	mk := func(kind error, text string) error { return &vfs.Error{Op: op, Path: p, Kind: kind, Message: text} }
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || reason == "userRateLimitExceeded" || reason == "rateLimitExceeded" ||
		reason == "sharingRateLimitExceeded":
		return oauthflow.RateLimited(op, p, resp)
	case resp.StatusCode == http.StatusNotFound || reason == "notFound":
		return mk(vfs.ErrNotExist, "文件或目录不存在")
	case resp.StatusCode == http.StatusUnauthorized:
		return mk(vfs.ErrAuthExpired, "Google 登录已失效，请重新登录")
	case reason == "storageQuotaExceeded" || reason == "quotaExceeded" || reason == "teamDriveFileLimitExceeded":
		return mk(vfs.ErrQuotaExceeded, "Google 云端硬盘空间不足")
	case reason == "downloadQuotaExceeded":
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrRateLimited, Message: "该文件的下载次数超过限制，请稍后再试", Retry: time.Hour}
	case reason == "cannotDownloadAbusiveFile" || reason == "fileNotDownloadable":
		return mk(vfs.ErrPermission, "Google 不允许下载这个文件："+msg)
	case resp.StatusCode == http.StatusForbidden:
		return mk(vfs.ErrPermission, "没有权限："+msg)
	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		return mk(vfs.ErrTooLarge, "文件太大")
	case resp.StatusCode == http.StatusPreconditionFailed || resp.StatusCode == http.StatusConflict:
		return mk(vfs.ErrConflict, "条目已被修改："+msg)
	case resp.StatusCode >= 500:
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "Google 云端硬盘服务暂时不可用", Retry: 10 * time.Second}
	}
	return mk(vfs.ErrUnavailable, fmt.Sprintf("Google 云端硬盘返回 %d %s：%s", resp.StatusCode, reason, msg))
}

// call 发送一个带令牌的请求，返回 2xx 响应，其他状态转成错误。
func (s *Storage) call(ctx context.Context, op, p, method, u string, body []byte, ctype string, hdr http.Header) (*http.Response, error) {
	resp, err := oauthflow.DoAuth(ctx, s.hc, s.src, func(tok string) (*http.Request, error) {
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, rd)
		if err != nil {
			return nil, vfs.Errorf(op, p, vfs.ErrInvalidPath, "请求地址不正确")
		}
		if body != nil {
			req.ContentLength = int64(len(body))
			if len(body) == 0 {
				req.Body = http.NoBody
			}
			req.Header.Set("Content-Type", ctype)
		}
		for k, vs := range hdr {
			req.Header[k] = vs
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		return req, nil
	})
	if err != nil {
		var ve *vfs.Error
		if errors.As(err, &ve) {
			return nil, err
		}
		return nil, oauthflow.NetError(op, "Google 云端硬盘", err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	return nil, apiErr(op, p, resp)
}

// jsonCall 发送 JSON 请求并解析响应。
func (s *Storage) jsonCall(ctx context.Context, op, p, method, u string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return vfs.Errorf(op, p, vfs.ErrInvalidPath, "请求无法编码")
		}
	}
	resp, err := s.call(ctx, op, p, method, u, body, "application/json; charset=UTF-8", nil)
	if err != nil {
		return err
	}
	if err := oauthflow.ReadJSON(resp, 32<<20, out); err != nil {
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "Google 云端硬盘响应无法解析", Err: err}
	}
	return nil
}

// apiURL 拼接口地址；共享云端硬盘需要 supportsAllDrives。
func (s *Storage) apiURL(base, pth string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	q.Set("supportsAllDrives", "true")
	return base + pth + "?" + q.Encode()
}

// listQuery 是列出 / 查找时附加的范围参数。
func (s *Storage) listParams(q url.Values) url.Values {
	q.Set("supportsAllDrives", "true")
	if s.driveID != "" {
		q.Set("corpora", "drive")
		q.Set("driveId", s.driveID)
		q.Set("includeItemsFromAllDrives", "true")
	}
	return q
}

func (s *Storage) getFile(ctx context.Context, op, p, id string) (*gfile, error) {
	var f gfile
	if err := s.jsonCall(ctx, op, p, http.MethodGet, s.apiURL(s.ep.API, "/files/"+url.PathEscape(id), url.Values{"fields": {fileFields}}), nil, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

type fileList struct {
	Files         []gfile `json:"files"`
	NextPageToken string  `json:"nextPageToken"`
}

// query 执行一次 files.list。
func (s *Storage) query(ctx context.Context, op, p, q string, pageSize int, pageToken, orderBy string) (*fileList, error) {
	v := url.Values{"q": {q}, "fields": {"nextPageToken,files(" + fileFields + ")"}, "pageSize": {fmt.Sprint(pageSize)}}
	if pageToken != "" {
		v.Set("pageToken", pageToken)
	}
	if orderBy != "" {
		v.Set("orderBy", orderBy)
	}
	var fl fileList
	if err := s.jsonCall(ctx, op, p, http.MethodGet, s.ep.API+"/files?"+s.listParams(v).Encode(), nil, &fl); err != nil {
		return nil, err
	}
	return &fl, nil
}

// child 在文件夹 parentID 下按名字找条目（同名时取最早创建的）；不存在返回 ErrNotExist。
func (s *Storage) child(ctx context.Context, op, p, parentID, name string) (*gfile, error) {
	q := fmt.Sprintf("'%s' in parents and name = '%s' and trashed = false", escapeQ(parentID), escapeQ(name))
	fl, err := s.query(ctx, op, p, q, 100, "", "createdTime")
	if err != nil {
		return nil, err
	}
	for i := range fl.Files {
		f := &fl.Files[i]
		if f.Name == name && f.visible() {
			return f, nil
		}
	}
	return nil, vfs.Errorf(op, p, vfs.ErrNotExist, "文件或目录不存在")
}

// account 返回当前账户的邮箱。
func (s *Storage) account(ctx context.Context) (string, error) {
	var a struct {
		User struct {
			Email       string `json:"emailAddress"`
			DisplayName string `json:"displayName"`
		} `json:"user"`
	}
	if err := s.jsonCall(ctx, "auth", "", http.MethodGet, s.ep.API+"/about?fields=user", nil, &a); err != nil {
		return "", err
	}
	if a.User.Email != "" {
		return a.User.Email, nil
	}
	return a.User.DisplayName, nil
}

// ---------------- 路径缓存 ----------------

// cacheTTL 是「路径 → ID」缓存的有效期，防止别的客户端改名后仍按旧 ID 操作。
const cacheTTL = 5 * time.Minute

type cacheEnt struct {
	f  gfile
	at time.Time
}

type pathCache struct {
	mu  sync.Mutex
	byP map[string]cacheEnt
}

func newPathCache() *pathCache { return &pathCache{byP: map[string]cacheEnt{}} }

func (c *pathCache) get(p string) (gfile, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.byP[p]
	if !ok || time.Since(e.at) > cacheTTL {
		return gfile{}, false
	}
	return e.f, true
}

func (c *pathCache) put(p string, f gfile) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.byP) > 100000 {
		c.byP = map[string]cacheEnt{}
	}
	c.byP[p] = cacheEnt{f: f, at: time.Now()}
}

// invalidate 清除 p 及其下全部条目。
func (c *pathCache) invalidate(p string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.byP {
		if vfs.IsUnder(k, p) {
			delete(c.byP, k)
		}
	}
}

// resolve 把路径解析成条目（逐级查找，结果缓存）。
func (s *Storage) resolve(ctx context.Context, op, p string) (*gfile, error) {
	if f, ok := s.cache.get(p); ok {
		return &f, nil
	}
	if p == "/" {
		f, err := s.getFile(ctx, op, p, s.rootID)
		if err != nil {
			if errors.Is(err, vfs.ErrNotExist) {
				return nil, vfs.Errorf(op, p, vfs.ErrInvalidConfig, "根文件夹不存在或没有权限访问")
			}
			return nil, err
		}
		if !f.isDir() {
			return nil, vfs.Errorf(op, p, vfs.ErrInvalidConfig, "根文件夹 ID 指向的不是文件夹")
		}
		s.cache.put(p, *f)
		return f, nil
	}
	parent, err := s.resolve(ctx, op, vfs.Dir(p))
	if err != nil {
		if errors.Is(err, vfs.ErrNotDir) {
			return nil, vfs.Errorf(op, p, vfs.ErrNotExist, "文件或目录不存在")
		}
		return nil, err
	}
	if !parent.isDir() {
		return nil, vfs.Errorf(op, p, vfs.ErrNotExist, "文件或目录不存在")
	}
	f, err := s.child(ctx, op, p, parent.ID, vfs.Base(p))
	if err != nil {
		return nil, err
	}
	s.cache.put(p, *f)
	return f, nil
}
