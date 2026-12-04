package onedrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Storage 是一个 OneDrive 存储实例。
type Storage struct {
	hc     *http.Client
	src    *oauthflow.Source
	graph  string // https://graph.microsoft.com
	base   string // <graph>/v1.0/me/drive 或 /drives/<id>
	root   string // 驱动器里的根目录（规范路径，"" 表示驱动器根）
	log    vfs.Logger
	shares *shareRegistry
	now    func() time.Time

	mu          sync.Mutex
	driveID     string
	driveType   string // personal / business / documentLibrary
	noPermDel   bool   // permanentDelete 不可用，删除退回进回收站
	driveLoaded bool
}

var (
	_ vfs.Storage  = (*Storage)(nil)
	_ vfs.Mover    = (*Storage)(nil)
	_ vfs.Copier   = (*Storage)(nil)
	_ vfs.Linker   = (*Storage)(nil)
	_ vfs.Quotaer  = (*Storage)(nil)
	_ vfs.Searcher = (*Storage)(nil)
	_ vfs.Trasher  = (*Storage)(nil)
	_ vfs.Sharer   = (*Storage)(nil)
	_ vfs.Hasher   = (*Storage)(nil)
	_ vfs.Tester   = (*Storage)(nil)
)

// item 是 Graph 的 driveItem（只取用到的字段）。
type item struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"lastModifiedDateTime"`
	Folder       *struct {
		ChildCount int `json:"childCount"`
	} `json:"folder"`
	File *struct {
		MimeType string `json:"mimeType"`
		Hashes   struct {
			SHA1     string `json:"sha1Hash"`
			SHA256   string `json:"sha256Hash"`
			QuickXor string `json:"quickXorHash"`
		} `json:"hashes"`
	} `json:"file"`
	Package *struct {
		Type string `json:"type"`
	} `json:"package"`
	ParentReference struct {
		DriveID string `json:"driveId"`
		ID      string `json:"id"`
		Path    string `json:"path"`
	} `json:"parentReference"`
	DownloadURL string `json:"@microsoft.graph.downloadUrl"`
}

func (it *item) isDir() bool { return it.Folder != nil || (it.Package != nil && it.File == nil) }

func (s *Storage) entry(p string, it *item) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: it.isDir(), ModTime: it.LastModified, ID: it.ID}
	if p == "/" {
		e.Name = "/"
	}
	if !e.IsDir {
		e.Size = it.Size
		if it.File != nil {
			e.MIME = it.File.MimeType
			h := map[string]string{}
			if v := it.File.Hashes.SHA1; v != "" {
				h[vfs.HashSHA1] = strings.ToLower(v)
			}
			if v := it.File.Hashes.SHA256; v != "" {
				h[vfs.HashSHA256] = strings.ToLower(v)
			}
			if v := it.File.Hashes.QuickXor; v != "" {
				h["onedrive_quickxor"] = v
			}
			if len(h) > 0 {
				e.Hashes = h
			}
		}
	}
	return e
}

// uriEncode 按 RFC 3986 编码路径段（只保留非保留字符）。
func uriEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

// drivePath 是规范路径在驱动器里的完整路径（"" 表示驱动器根）。
func (s *Storage) drivePath(p string) string {
	if p == "/" {
		return s.root
	}
	return s.root + p
}

// ref 返回路径对应的条目地址（不含结尾 /）：<base>/root 或 <base>/root:/a/b:。
func (s *Storage) ref(p string) string {
	full := s.drivePath(p)
	if full == "" || full == "/" {
		return s.base + "/root"
	}
	segs := strings.Split(strings.TrimPrefix(full, "/"), "/")
	for i, seg := range segs {
		segs[i] = uriEncode(seg)
	}
	return s.base + "/root:/" + strings.Join(segs, "/") + ":"
}

// sub 返回条目下的子资源地址：<ref>/children 或 <base>/root:/a:/children。
func (s *Storage) sub(p, name string) string { return s.ref(p) + "/" + name }

func (s *Storage) itemURL(id string) string { return s.base + "/items/" + uriEncode(id) }

// graphError 是 Graph 的错误响应。
type graphError struct {
	Error struct {
		Code       string `json:"code"`
		Message    string `json:"message"`
		InnerError *struct {
			Code string `json:"code"`
		} `json:"innerError"`
	} `json:"error"`
}

// graphErr 把非 2xx 响应转成 vfs 错误（调用方负责关闭响应体）。
func graphErr(op, p string, resp *http.Response) error {
	var ge graphError
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	_ = json.Unmarshal(data, &ge)
	code := ge.Error.Code
	msg := oauthflow.Clip(ge.Error.Message)
	mk := func(kind error, text string) error {
		return &vfs.Error{Op: op, Path: p, Kind: kind, Message: text}
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || code == "activityLimitReached":
		return oauthflow.RateLimited(op, p, resp)
	case resp.StatusCode == http.StatusNotFound || code == "itemNotFound":
		return mk(vfs.ErrNotExist, "文件或目录不存在")
	case resp.StatusCode == http.StatusConflict || code == "nameAlreadyExists":
		return mk(vfs.ErrExist, "目标已存在")
	case resp.StatusCode == http.StatusUnauthorized || code == "unauthenticated" || code == "InvalidAuthenticationToken":
		return mk(vfs.ErrAuthExpired, "OneDrive 登录已失效，请重新登录")
	case resp.StatusCode == http.StatusInsufficientStorage || code == "quotaLimitReached":
		return mk(vfs.ErrQuotaExceeded, "OneDrive 空间不足")
	case resp.StatusCode == http.StatusForbidden || code == "accessDenied":
		return mk(vfs.ErrPermission, "没有权限："+msg)
	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		return mk(vfs.ErrTooLarge, "文件太大")
	case resp.StatusCode == http.StatusLocked || resp.StatusCode == http.StatusPreconditionFailed || code == "resourceModified":
		return mk(vfs.ErrConflict, "文件正被占用或已被修改："+msg)
	case code == "notSupported" || resp.StatusCode == http.StatusNotImplemented || resp.StatusCode == http.StatusMethodNotAllowed:
		return mk(vfs.ErrNotSupported, "OneDrive 不支持此操作："+msg)
	case code == "invalidRequest" && strings.Contains(strings.ToLower(msg), "name"):
		return mk(vfs.ErrInvalidPath, "OneDrive 不接受这个文件名："+msg)
	case resp.StatusCode >= 500:
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "OneDrive 服务暂时不可用", Retry: 10 * time.Second}
	}
	return mk(vfs.ErrUnavailable, fmt.Sprintf("OneDrive 返回 %d %s：%s", resp.StatusCode, code, msg))
}

// call 发送一个带令牌的请求。body 为 nil 表示没有请求体；返回 2xx 响应，其他状态转成错误。
func (s *Storage) call(ctx context.Context, op, p, method, u string, body []byte, ctype string) (*http.Response, error) {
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
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/json")
		return req, nil
	})
	if err != nil {
		var ve *vfs.Error
		if errors.As(err, &ve) {
			return nil, err
		}
		return nil, oauthflow.NetError(op, "OneDrive", err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	return nil, graphErr(op, p, resp)
}

// jsonCall 发送 JSON 请求并解析响应（out 为 nil 时丢弃响应体）。
func (s *Storage) jsonCall(ctx context.Context, op, p, method, u string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return vfs.Errorf(op, p, vfs.ErrInvalidPath, "请求无法编码")
		}
	}
	resp, err := s.call(ctx, op, p, method, u, body, "application/json")
	if err != nil {
		return err
	}
	if err := oauthflow.ReadJSON(resp, 16<<20, out); err != nil {
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "OneDrive 响应无法解析", Err: err}
	}
	return nil
}

// trustedURL 判断服务端给的地址（下一页、上传会话、复制进度）是不是可信的 https 地址。
// 测试里 Graph 是 http 的本地服务器，这时允许同一主机的 http。
func (s *Storage) trustedURL(u string) bool {
	if strings.HasPrefix(u, "https://") {
		return true
	}
	return strings.HasPrefix(s.graph, "http://") && strings.HasPrefix(u, s.graph+"/")
}

// drive 读取驱动器信息（ID、类型、容量），ID 与类型缓存。
type driveInfo struct {
	ID        string `json:"id"`
	DriveType string `json:"driveType"`
	Quota     *struct {
		Total     int64 `json:"total"`
		Used      int64 `json:"used"`
		Remaining int64 `json:"remaining"`
		Deleted   int64 `json:"deleted"`
	} `json:"quota"`
}

func (s *Storage) drive(ctx context.Context) (driveInfo, error) {
	var d driveInfo
	if err := s.jsonCall(ctx, "drive", "/", http.MethodGet, s.base, nil, &d); err != nil {
		return d, err
	}
	s.mu.Lock()
	s.driveID, s.driveType, s.driveLoaded = d.ID, d.DriveType, true
	s.mu.Unlock()
	return d, nil
}

func (s *Storage) driveMeta(ctx context.Context) (id, typ string, err error) {
	s.mu.Lock()
	loaded := s.driveLoaded
	id, typ = s.driveID, s.driveType
	s.mu.Unlock()
	if loaded {
		return id, typ, nil
	}
	d, err := s.drive(ctx)
	return d.ID, d.DriveType, err
}
