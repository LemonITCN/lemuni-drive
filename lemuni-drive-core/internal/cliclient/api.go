package cliclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Page 是分页结果。
type Page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// Info 是 GET /info 的内容。
type Info struct {
	Product      string   `json:"product"`
	Version      string   `json:"version"`
	Commit       string   `json:"commit,omitempty"`
	OS           string   `json:"os"`
	Arch         string   `json:"arch"`
	LocalOwner   bool     `json:"local_owner"`
	NeedsSetup   bool     `json:"needs_setup"`
	Capabilities []string `json:"capabilities"`
}

// Has 判断守护进程是否有某项能力（mounts、mcp、update、jobs、ui、remotes）。
func (i *Info) Has(c string) bool {
	for _, x := range i.Capabilities {
		if x == c {
			return true
		}
	}
	return false
}

// Info 读取守护进程信息。
func (c *Client) Info(ctx context.Context) (*Info, error) {
	var out Info
	return &out, c.Call(ctx, http.MethodGet, "/info", nil, nil, &out)
}

// ---------- 存储 ----------

// Drivers 列出驱动。
func (c *Client) Drivers(ctx context.Context) ([]vfs.DriverInfo, error) {
	var out Page[vfs.DriverInfo]
	return out.Items, c.Call(ctx, http.MethodGet, "/drivers", nil, nil, &out)
}

// Driver 按 ID 找驱动。
func (c *Client) Driver(ctx context.Context, id string) (*vfs.DriverInfo, error) {
	list, err := c.Drivers(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if strings.EqualFold(list[i].ID, id) {
			return &list[i], nil
		}
	}
	return nil, apierr.Newf(apierr.CodeNotFound, "没有驱动 %s（lemuni-drive storage drivers 查看全部）", id)
}

// Storages 列出存储。
func (c *Client) Storages(ctx context.Context) ([]engine.StorageInfo, error) {
	var out Page[engine.StorageInfo]
	return out.Items, c.Call(ctx, http.MethodGet, "/storages", nil, nil, &out)
}

// FindStorage 按名字（不区分大小写）或数字 ID 找存储。
func (c *Client) FindStorage(ctx context.Context, nameOrID string) (*engine.StorageInfo, error) {
	list, err := c.Storages(ctx)
	if err != nil {
		return nil, err
	}
	nameOrID = strings.TrimPrefix(strings.TrimSpace(nameOrID), "/")
	for i := range list {
		if strings.EqualFold(list[i].Name, nameOrID) {
			return &list[i], nil
		}
	}
	if id, err := strconv.ParseInt(nameOrID, 10, 64); err == nil {
		for i := range list {
			if list[i].ID == id {
				return &list[i], nil
			}
		}
	}
	return nil, apierr.Newf(apierr.CodeNotFound, "存储 %s 不存在", nameOrID)
}

// AddStorage 添加存储。
func (c *Client) AddStorage(ctx context.Context, in engine.StorageInput) (*engine.StorageInfo, error) {
	var out engine.StorageInfo
	return &out, c.Call(ctx, http.MethodPost, "/storages", nil, in, &out)
}

// UpdateStorage 修改存储。
func (c *Client) UpdateStorage(ctx context.Context, id int64, in engine.StorageInput) (*engine.StorageInfo, error) {
	var out engine.StorageInfo
	return &out, c.Call(ctx, http.MethodPatch, "/storages/"+strconv.FormatInt(id, 10), nil, in, &out)
}

// RemoveStorage 删除存储。
func (c *Client) RemoveStorage(ctx context.Context, id int64) error {
	return c.Call(ctx, http.MethodDelete, "/storages/"+strconv.FormatInt(id, 10), nil, nil, nil)
}

// TestStorage 测试存储连接。
func (c *Client) TestStorage(ctx context.Context, id int64) error {
	return c.Call(ctx, http.MethodPost, "/storages/"+strconv.FormatInt(id, 10)+"/test", nil, map[string]any{}, nil)
}

// LoginStep 是交互授权的一步。
type LoginStep struct {
	Session string       `json:"session"`
	Step    vfs.AuthStep `json:"step"`
}

// StartLogin 开始交互授权：id 为 0 时是未保存的新存储（driver + config）。
func (c *Client) StartLogin(ctx context.Context, id int64, driver string, cfg map[string]any) (*LoginStep, error) {
	var out LoginStep
	if id == 0 {
		return &out, c.Call(ctx, http.MethodPost, "/storages/login/start", nil, map[string]any{"driver": driver, "config": cfg}, &out)
	}
	return &out, c.Call(ctx, http.MethodPost, "/storages/"+strconv.FormatInt(id, 10)+"/login/start", nil, map[string]any{}, &out)
}

// PollLogin 推进交互授权。
func (c *Client) PollLogin(ctx context.Context, id int64, session string, inputs map[string]string) (*LoginStep, error) {
	var out LoginStep
	p := "/storages/login/poll"
	if id != 0 {
		p = "/storages/" + strconv.FormatInt(id, 10) + "/login/poll"
	}
	return &out, c.Call(ctx, http.MethodPost, p, nil, map[string]any{"session": session, "inputs": inputs}, &out)
}

// ---------- 文件 ----------

// List 列一页目录。
func (c *Client) List(ctx context.Context, p, cursor string, limit int, refresh bool) (*Page[engine.Entry], error) {
	q := url.Values{"path": {p}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if refresh {
		q.Set("refresh", "1")
	}
	var out Page[engine.Entry]
	return &out, c.Call(ctx, http.MethodGet, "/fs/list", q, nil, &out)
}

// ListAll 列出目录的全部条目（最多 max 条，0 表示 100000）。
func (c *Client) ListAll(ctx context.Context, p string, max int) ([]engine.Entry, bool, error) {
	if max <= 0 {
		max = 100000
	}
	var all []engine.Entry
	cursor := ""
	for {
		pg, err := c.List(ctx, p, cursor, 1000, false)
		if err != nil {
			return nil, false, err
		}
		all = append(all, pg.Items...)
		if len(all) >= max {
			return all[:max], true, nil
		}
		if pg.NextCursor == "" {
			return all, false, nil
		}
		cursor = pg.NextCursor
	}
}

// Stat 查询条目。
func (c *Client) Stat(ctx context.Context, p string) (*engine.Entry, error) {
	var out engine.Entry
	return &out, c.Call(ctx, http.MethodGet, "/fs/stat", url.Values{"path": {p}}, nil, &out)
}

// Read 打开文件内容流（offset > 0 或 length > 0 时用 Range）。调用方关闭返回的 ReadCloser。
func (c *Client) Read(ctx context.Context, p string, offset, length int64) (io.ReadCloser, int64, error) {
	h := http.Header{}
	if offset > 0 || length > 0 {
		end := ""
		if length > 0 {
			end = strconv.FormatInt(offset+length-1, 10)
		}
		h.Set("Range", fmt.Sprintf("bytes=%d-%s", offset, end))
	}
	resp, err := c.Do(ctx, http.MethodGet, "/fs/content", url.Values{"path": {p}}, nil, h)
	if err != nil {
		return nil, 0, err
	}
	return resp.Body, resp.ContentLength, nil
}

// WriteOptions 是上传选项。
type WriteOptions struct {
	Size     int64 // < 0 未知
	Conflict string
	ModTime  time.Time
	IfAbsent bool
	IfMatch  string
}

// Write 流式上传文件内容（PUT /fs/content）。
func (c *Client) Write(ctx context.Context, p string, r io.Reader, opt WriteOptions) (*engine.Entry, error) {
	q := url.Values{"path": {p}}
	if opt.Conflict != "" {
		q.Set("conflict", opt.Conflict)
	}
	if !opt.ModTime.IsZero() {
		q.Set("mod_time", opt.ModTime.UTC().Format(time.RFC3339))
	}
	if opt.IfAbsent {
		q.Set("if_absent", "1")
	}
	if opt.IfMatch != "" {
		q.Set("if_match", opt.IfMatch)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.URL("/fs/content", q), r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/json")
	if opt.Size >= 0 {
		req.ContentLength = opt.Size
		if opt.Size == 0 {
			req.Body = http.NoBody
		}
	} else {
		req.ContentLength = -1
	}
	resp, err := c.HC.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, wrapNotRunning(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, DecodeError(resp)
	}
	var out engine.Entry
	if err := decodeJSON(resp.Body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// OpResult 是移动 / 复制的结果：同步完成时 Entry 非空，转成传输任务时 Task 非空。
type OpResult struct {
	Entry *engine.Entry `json:"entry,omitempty"`
	Task  *engine.Task  `json:"task,omitempty"`
}

// MoveCopy 移动（move=true）或复制。
func (c *Client) MoveCopy(ctx context.Context, move bool, src, dst, conflict string) (*OpResult, error) {
	p := "/fs/copy"
	if move {
		p = "/fs/move"
	}
	var out OpResult
	return &out, c.Call(ctx, http.MethodPost, p, nil, map[string]any{"src": src, "dst": dst, "conflict": conflict}, &out)
}

// Mkdir 建目录。
func (c *Client) Mkdir(ctx context.Context, p string) (*engine.Entry, error) {
	var out engine.Entry
	return &out, c.Call(ctx, http.MethodPost, "/fs/mkdir", nil, map[string]any{"path": p}, &out)
}

// Rename 改名。
func (c *Client) Rename(ctx context.Context, p, newName string) (*engine.Entry, error) {
	var out engine.Entry
	return &out, c.Call(ctx, http.MethodPost, "/fs/rename", nil, map[string]any{"path": p, "new_name": newName}, &out)
}

// Delete 删除（permanent=false 进回收站）。
func (c *Client) Delete(ctx context.Context, p string, permanent bool) error {
	return c.Call(ctx, http.MethodPost, "/fs/delete", nil, map[string]any{"path": p, "permanent": permanent}, nil)
}

// ---------- 传输任务 ----------

// CreateTask 新建传输任务。
func (c *Client) CreateTask(ctx context.Context, spec engine.TaskSpec) (*engine.Task, error) {
	var out engine.Task
	return &out, c.Call(ctx, http.MethodPost, "/tasks", nil, spec, &out)
}

// Task 读取任务。
func (c *Client) Task(ctx context.Context, id string) (*engine.Task, error) {
	var out engine.Task
	return &out, c.Call(ctx, http.MethodGet, "/tasks/"+url.PathEscape(id), nil, nil, &out)
}

// WaitTask 等任务结束（服务端每次最多等 timeout 秒）。
func (c *Client) WaitTask(ctx context.Context, id string, timeout int) (*engine.Task, error) {
	var out engine.Task
	return &out, c.Call(ctx, http.MethodGet, "/tasks/"+url.PathEscape(id)+"/wait", url.Values{"timeout": {strconv.Itoa(timeout)}}, nil, &out)
}

// TaskFinished 判断任务是否已结束。
func TaskFinished(t *engine.Task) bool {
	switch t.State {
	case "done", "failed", "canceled":
		return true
	}
	return false
}

// ---------- Web 端、升级、挂载、远程 ----------

// Server 读取 Web 端状态。
func (c *Client) Server(ctx context.Context) (*api.ServerStatus, error) {
	var out api.ServerStatus
	return &out, c.Call(ctx, http.MethodGet, "/server", nil, nil, &out)
}

// PatchServer 修改 Web 端（只有本机控制通道能改开关）。
func (c *Client) PatchServer(ctx context.Context, p api.ServerPatch) (*api.ServerStatus, error) {
	var out api.ServerStatus
	return &out, c.Call(ctx, http.MethodPatch, "/server", nil, p, &out)
}

// SetupResult 是本机初始化管理员的结果。
type SetupResult struct {
	State      string `json:"state"`
	UserID     int64  `json:"user_id"`
	Secret     string `json:"secret"`
	OTPAuthURI string `json:"otpauth_uri"`
}

// Setup 经本机控制通道创建管理员，返回两步验证密钥（随后用 SetupConfirm 确认）。
func (c *Client) Setup(ctx context.Context, username, password string) (*SetupResult, error) {
	var out SetupResult
	return &out, c.Call(ctx, http.MethodPost, "/setup", nil, map[string]any{"username": username, "password": password}, &out)
}

// SetupConfirm 确认两步验证绑定，返回恢复码。
func (c *Client) SetupConfirm(ctx context.Context, userID int64, code string) ([]string, error) {
	var out struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	return out.RecoveryCodes, c.Call(ctx, http.MethodPost, "/setup/confirm", nil, map[string]any{"user_id": userID, "code": code}, &out)
}

// Update 读取最近一次升级检查结果；check 为真时立即联网检查。
func (c *Client) Update(ctx context.Context, check bool) (*api.UpdateInfo, error) {
	var out api.UpdateInfo
	if check {
		return &out, c.Call(ctx, http.MethodPost, "/update", nil, map[string]any{}, &out)
	}
	return &out, c.Call(ctx, http.MethodGet, "/update", nil, nil, &out)
}

// ApplyUpdate 请求守护进程升级并重启。
func (c *Client) ApplyUpdate(ctx context.Context) (*api.UpdateInfo, error) {
	var out api.UpdateInfo
	return &out, c.Call(ctx, http.MethodPost, "/update/apply", nil, map[string]any{}, &out)
}

// Mount 是挂载记录 + 运行状态（GET /mounts）。
type Mount struct {
	store.Mount
	State          string `json:"state"`
	Backend        string `json:"backend,omitempty"`
	Error          string `json:"error,omitempty"`
	CacheUsed      int64  `json:"cache_used"`
	PendingUploads int    `json:"pending_uploads"`
	FailedUploads  int    `json:"failed_uploads"`
	WebDAV         *struct {
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
	} `json:"webdav,omitempty"`
}

// Mounts 列出挂载。
func (c *Client) Mounts(ctx context.Context) ([]Mount, error) {
	var out Page[Mount]
	return out.Items, c.Call(ctx, http.MethodGet, "/mounts", nil, nil, &out)
}

// Remotes 列出远程服务器。
func (c *Client) Remotes(ctx context.Context) ([]store.Remote, error) {
	var out Page[store.Remote]
	return out.Items, c.Call(ctx, http.MethodGet, "/remotes", nil, nil, &out)
}

// Users 列出账号。
func (c *Client) Users(ctx context.Context) ([]UserView, error) {
	var out Page[UserView]
	return out.Items, c.Call(ctx, http.MethodGet, "/admin/users", nil, nil, &out)
}

// UserView 是账号。
type UserView struct {
	store.User
	RecoveryLeft int  `json:"recovery_left"`
	Locked       bool `json:"locked"`
}

// FindUser 按用户名（不区分大小写）或数字 ID 找账号。
func (c *Client) FindUser(ctx context.Context, nameOrID string) (*UserView, error) {
	list, err := c.Users(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if strings.EqualFold(list[i].Username, nameOrID) || strconv.FormatInt(list[i].ID, 10) == nameOrID {
			return &list[i], nil
		}
	}
	return nil, apierr.Newf(apierr.CodeNotFound, "账号 %s 不存在", nameOrID)
}

// Token 是 MCP 令牌（不含明文）。
type Token struct {
	store.MCPToken
	Scope   engine.TokenScope `json:"scope"`
	Expired bool              `json:"expired"`
}

// CreatedToken 是新建令牌的结果：Token 为明文，只返回这一次。
type CreatedToken struct {
	Token string `json:"token"`
	Item  Token  `json:"item"`
}

func wrapNotRunning(err error) error {
	if errors.Is(err, ErrNotRunning) {
		return ErrNotRunning
	}
	return err
}

func decodeJSON(r io.Reader, out any) error {
	if err := json.NewDecoder(r).Decode(out); err != nil {
		return fmt.Errorf("守护进程返回的内容无法解析：%w", err)
	}
	return nil
}
