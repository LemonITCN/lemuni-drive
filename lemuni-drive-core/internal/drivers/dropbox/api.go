package dropbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// metadata 是 Dropbox 的文件 / 文件夹元数据（只取用到的字段）。
type metadata struct {
	Tag            string    `json:".tag"`
	Name           string    `json:"name"`
	ID             string    `json:"id"`
	PathDisplay    string    `json:"path_display"`
	PathLower      string    `json:"path_lower"`
	Size           int64     `json:"size"`
	ClientModified time.Time `json:"client_modified"`
	ServerModified time.Time `json:"server_modified"`
	Rev            string    `json:"rev"`
	ContentHash    string    `json:"content_hash"`
}

func (m *metadata) isDir() bool { return m.Tag == "folder" }

func (s *Storage) entry(p string, m *metadata) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: m.isDir(), ID: m.ID}
	if p == "/" {
		e.Name = "/"
	}
	if !e.IsDir {
		e.Size = m.Size
		e.ModTime = m.ClientModified
		if e.ModTime.IsZero() {
			e.ModTime = m.ServerModified
		}
		if m.ContentHash != "" {
			e.Hashes = map[string]string{"dropbox_content_hash": m.ContentHash}
		}
	}
	return e
}

// headerJSON 把参数编码成「HTTP 头安全」的 JSON：0x7F 与非 ASCII 字符一律写成 \uXXXX（文档要求）。
func headerJSON(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, r := range string(data) {
		switch {
		case r < 0x7f:
			b.WriteRune(r)
		case r > 0xffff:
			r1, r2 := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, r1, r2)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String(), nil
}

// apiError 是 Dropbox 的错误响应。
type apiError struct {
	Summary string          `json:"error_summary"`
	Error   json.RawMessage `json:"error"`
	status  int
	retry   time.Duration
	raw     string
}

func readAPIError(resp *http.Response) *apiError {
	ae := &apiError{status: resp.StatusCode}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if json.Unmarshal(data, ae) != nil || ae.Summary == "" {
		ae.raw = oauthflow.Clip(string(data))
	}
	if ra, ok := oauthflow.RetryAfter(resp.Header); ok {
		ae.retry = ra
	}
	return ae
}

// toVFS 把 Dropbox 错误归类到 vfs.Err*。
func (ae *apiError) toVFS(op, p string) error {
	sum := ae.Summary
	mk := func(kind error, msg string) error { return &vfs.Error{Op: op, Path: p, Kind: kind, Message: msg} }
	switch {
	case ae.status == http.StatusTooManyRequests || strings.Contains(sum, "too_many_write_operations") || strings.Contains(sum, "too_many_requests"):
		d := max(ae.retry, time.Second)
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrRateLimited, Message: "请求太频繁，被 Dropbox 限流", Retry: d}
	case ae.status == http.StatusUnauthorized:
		return mk(vfs.ErrAuthExpired, "Dropbox 登录已失效，请重新登录")
	case strings.Contains(sum, "not_found"):
		return mk(vfs.ErrNotExist, "文件或目录不存在")
	case strings.Contains(sum, "not_folder"):
		return mk(vfs.ErrNotDir, "不是目录")
	case strings.Contains(sum, "not_file"):
		return mk(vfs.ErrIsDir, "是目录")
	case strings.Contains(sum, "conflict"):
		return mk(vfs.ErrExist, "目标已存在")
	case strings.Contains(sum, "insufficient_space") || strings.Contains(sum, "insufficient_quota"):
		return mk(vfs.ErrQuotaExceeded, "Dropbox 空间不足")
	case strings.Contains(sum, "too_many_files"):
		return mk(vfs.ErrNotSupported, "条目太多，Dropbox 不能一次完成")
	case strings.Contains(sum, "malformed_path") || strings.Contains(sum, "disallowed_name") || strings.Contains(sum, "cant_move_folder_into_itself") ||
		strings.Contains(sum, "cant_copy_shared_folder") || strings.Contains(sum, "duplicated_or_nested_paths"):
		return mk(vfs.ErrInvalidPath, "Dropbox 不接受这个路径（"+oauthflow.Clip(sum)+"）")
	case strings.Contains(sum, "no_write_permission") || strings.Contains(sum, "no_permission") || strings.Contains(sum, "access_denied") ||
		ae.status == http.StatusForbidden || strings.Contains(sum, "team_folder"):
		return mk(vfs.ErrPermission, "没有权限（"+oauthflow.Clip(sum)+"）")
	case strings.Contains(sum, "settings_error") || strings.Contains(sum, "not_authorized"):
		return mk(vfs.ErrNotSupported, "当前 Dropbox 账户不支持这个设置（"+oauthflow.Clip(sum)+"）")
	case ae.status >= 500:
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "Dropbox 服务暂时不可用", Retry: 10 * time.Second}
	}
	if sum == "" {
		sum = ae.raw
	}
	return mk(vfs.ErrUnavailable, fmt.Sprintf("Dropbox 返回 %d：%s", ae.status, oauthflow.Clip(sum)))
}

// send 发送一个带令牌的请求，返回响应（任意状态码）。
func (s *Storage) send(ctx context.Context, op, u string, body []byte, hdr http.Header) (*http.Response, error) {
	resp, err := oauthflow.DoAuth(ctx, s.hc, s.src, func(tok string) (*http.Request, error) {
		var rd io.Reader = http.NoBody
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, rd)
		if err != nil {
			return nil, vfs.Errorf(op, "", vfs.ErrInvalidConfig, "请求地址不正确")
		}
		req.ContentLength = int64(len(body))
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
		return nil, oauthflow.NetError(op, "Dropbox", err)
	}
	return resp, nil
}

// rpc 调用 RPC 接口（JSON 进 JSON 出）。in 为 nil 时不带请求体。
func (s *Storage) rpc(ctx context.Context, op, p, endpoint string, in, out any) error {
	var body []byte
	hdr := http.Header{}
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return vfs.Errorf(op, p, vfs.ErrInvalidPath, "请求无法编码")
		}
		hdr.Set("Content-Type", "application/json")
	}
	resp, err := s.send(ctx, op, s.ep.API+"/2/"+endpoint, body, hdr)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return readAPIError(resp).toVFS(op, p)
	}
	if err := oauthflow.ReadJSON(resp, 32<<20, out); err != nil {
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "Dropbox 响应无法解析", Err: err}
	}
	return nil
}

// rpcRaw 调用 RPC 接口，返回 Dropbox 错误（不转成 vfs 错误），供需要看错误细节的地方用。
func (s *Storage) rpcRaw(ctx context.Context, op, endpoint string, in, out any) (*apiError, error) {
	body, _ := json.Marshal(in)
	resp, err := s.send(ctx, op, s.ep.API+"/2/"+endpoint, body, http.Header{"Content-Type": {"application/json"}})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return readAPIError(resp), nil
	}
	if err := oauthflow.ReadJSON(resp, 32<<20, out); err != nil {
		return nil, &vfs.Error{Op: op, Kind: vfs.ErrUnavailable, Message: "Dropbox 响应无法解析", Err: err}
	}
	return nil, nil
}

// content 调用内容接口（参数在 Dropbox-API-Arg 头里）。返回 200 响应，其他状态转成错误。
func (s *Storage) content(ctx context.Context, op, p, endpoint string, arg any, body []byte, extra http.Header) (*http.Response, error) {
	a, err := headerJSON(arg)
	if err != nil {
		return nil, vfs.Errorf(op, p, vfs.ErrInvalidPath, "请求无法编码")
	}
	hdr := http.Header{"Dropbox-API-Arg": {a}}
	if body != nil {
		hdr.Set("Content-Type", "application/octet-stream")
	}
	for k, vs := range extra {
		hdr[k] = vs
	}
	resp, err := s.send(ctx, op, s.ep.Content+"/2/"+endpoint, body, hdr)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		defer resp.Body.Close()
		return nil, readAPIError(resp).toVFS(op, p)
	}
	return resp, nil
}

// account 返回当前账户的邮箱或名字。
func (s *Storage) account(ctx context.Context) (string, error) {
	var acc struct {
		Email string `json:"email"`
		Name  struct {
			DisplayName string `json:"display_name"`
		} `json:"name"`
	}
	if err := s.rpc(ctx, "auth", "", "users/get_current_account", nil, &acc); err != nil {
		return "", err
	}
	if acc.Email != "" {
		return acc.Email, nil
	}
	if acc.Name.DisplayName != "" {
		return acc.Name.DisplayName, nil
	}
	return "Dropbox", nil
}
