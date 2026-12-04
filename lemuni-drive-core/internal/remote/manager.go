package remote

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// DriverID 是远程存储的驱动 ID（internal/drivers/lemuni 注册）。
const DriverID = "lemuni"

// StorageOpener 由 lemuni 驱动实现：在一个已登录的 Client 上打开服务器上的某个存储。
// Manager 通过 vfs.Lookup(DriverID) 找到它（避免 remote 与驱动包互相导入）。
type StorageOpener interface {
	OpenRemote(c *Client, storage string, readOnly bool) (vfs.Storage, vfs.Features)
}

// DeviceInfo 是登录时报给服务器的设备信息（显示在服务器的「登录设备」里）。
type DeviceInfo struct {
	Name     string `json:"name"`
	Platform string `json:"platform"` // macos / windows / linux / android / ios / harmony / headless
	Version  string `json:"version"`
}

// DefaultDevice 返回本机的设备信息。
func DefaultDevice() DeviceInfo {
	name, _ := os.Hostname()
	if name == "" {
		name = version.Product
	}
	p := runtime.GOOS
	switch p {
	case "darwin":
		p = "macos"
	case "windows", "linux", "android", "ios":
	default:
		p = "headless"
	}
	return DeviceInfo{Name: clip(name, 64), Platform: p, Version: version.Version}
}

// Options 是 Manager 的依赖。
type Options struct {
	Store *store.Store
	Log   *slog.Logger
	// Engine 返回存储引擎（守护进程里引擎在 Manager 之后创建，所以用函数延迟获取；可返回 nil）。
	// 用于服务器状态变化时让引擎关闭旧实例、推送事件。
	Engine func() *engine.Engine
	// Device 登录时报给服务器的设备信息；零值用 DefaultDevice。
	Device DeviceInfo
	// HTTPClient 自定义连接服务器的 HTTP 客户端（测试用）；为 nil 时用 NewHTTPClient。
	HTTPClient func(plain bool) *http.Client
	// StorageTTL 服务器存储列表的缓存时间（默认 10 秒；权限变化在下次刷新列表时生效）。
	StorageTTL time.Duration
}

// Manager 管理远程服务器。实现 api.RemoteManager 与 engine.RemoteProvider。
type Manager struct {
	opt Options
	st  *store.Store
	log *slog.Logger

	mu      sync.Mutex // 串行化对 remotes 表的读改写
	cmu     sync.Mutex
	clients map[int64]*Client
	lists   map[int64]*listCache
}

type listCache struct {
	at   time.Time
	list []engine.RemoteStorage
	err  error
}

var (
	_ api.RemoteManager     = (*Manager)(nil)
	_ engine.RemoteProvider = (*Manager)(nil)
)

// 状态同步（最近同步时间、是否管理员）最多每 5 分钟写一次数据库。
const syncEvery = 5 * time.Minute

// 失败的存储列表缓存时间（服务器不可达时避免每个操作都等一次连接超时）。
const errTTL = 5 * time.Second

// New 创建 Manager。
func New(opt Options) *Manager {
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.Device.Name == "" {
		opt.Device = DefaultDevice()
	}
	if opt.StorageTTL <= 0 {
		opt.StorageTTL = 10 * time.Second
	}
	return &Manager{opt: opt, st: opt.Store, log: opt.Log, clients: map[int64]*Client{}, lists: map[int64]*listCache{}}
}

func (m *Manager) engine() *engine.Engine {
	if m.opt.Engine == nil {
		return nil
	}
	return m.opt.Engine()
}

func (m *Manager) newClient(u *Remote, token string) (*Client, error) {
	base, plain, err := parseStored(u.URL)
	if err != nil {
		return nil, err
	}
	var hc *http.Client
	if m.opt.HTTPClient != nil {
		hc = m.opt.HTTPClient(plain)
	}
	return NewClient(base, token, hc), nil
}

// Remote 是 store.Remote 的别名（便于本包内书写）。
type Remote = store.Remote

// client 返回某服务器的已登录客户端（按设备令牌缓存）。
func (m *Manager) client(ctx context.Context, id int64) (*Client, *Remote, error) {
	rem, err := m.st.RemoteByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, vfs.Errorf("remote", "", vfs.ErrNotExist, "远程服务器不存在")
		}
		return nil, nil, err
	}
	if rem.DeviceToken == "" || rem.Status == "auth_expired" {
		return nil, rem, vfs.Errorf("remote", "", vfs.ErrAuthExpired, "服务器 %s 的登录已失效，请重新登录该服务器", rem.Name)
	}
	m.cmu.Lock()
	defer m.cmu.Unlock()
	if c := m.clients[id]; c != nil && c.token == rem.DeviceToken {
		return c, rem, nil
	}
	c, err := m.newClient(rem, rem.DeviceToken)
	if err != nil {
		return nil, rem, err
	}
	c.onUnauthorized = func(tok string) { m.markAuthExpired(id, tok) }
	m.clients[id] = c
	return c, rem, nil
}

func (m *Manager) dropCaches(id int64) {
	m.cmu.Lock()
	delete(m.clients, id)
	delete(m.lists, id)
	m.cmu.Unlock()
}

// markAuthExpired 设备令牌被服务器拒绝：标记「需要重新登录」并推送事件。
// 只在被拒绝的正是当前保存的令牌时才标记（重新登录后，旧令牌的迟到请求不会把新令牌标成失效）。
func (m *Manager) markAuthExpired(id int64, tok string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.mu.Lock()
	rem, err := m.st.RemoteByID(ctx, id)
	if err != nil || rem.DeviceToken != tok || rem.Status == "auth_expired" {
		m.mu.Unlock()
		return
	}
	rem.Status, rem.StatusMsg = "auth_expired", "设备令牌已失效或被服务器吊销，请重新登录该服务器"
	err = m.st.UpdateRemote(ctx, rem)
	m.mu.Unlock()
	if err != nil {
		m.log.Warn("更新远程服务器状态失败", "remote", rem.Name, "err", err.Error())
		return
	}
	m.dropCaches(id)
	m.log.Warn("远程服务器的设备令牌已失效，需要重新登录", "remote", rem.Name)
	m.publish(rem)
}

// setStatus 记录连接状态（ok / error），状态不变时只按 syncEvery 节流更新最近同步时间。
func (m *Manager) setStatus(ctx context.Context, id int64, status, msg string, isAdmin *bool) {
	m.mu.Lock()
	rem, err := m.st.RemoteByID(ctx, id)
	if err != nil || rem.Status == "auth_expired" {
		m.mu.Unlock()
		return
	}
	now := time.Now()
	changed := rem.Status != status || rem.StatusMsg != msg
	if !changed && (status != "ok" || now.Sub(rem.LastSync) < syncEvery) {
		m.mu.Unlock()
		return
	}
	rem.Status, rem.StatusMsg = status, msg
	if status == "ok" {
		rem.LastSync = now
		if isAdmin != nil {
			rem.IsAdmin = *isAdmin
		}
	}
	err = m.st.UpdateRemote(context.WithoutCancel(ctx), rem)
	m.mu.Unlock()
	if err == nil && changed {
		m.publish(rem)
	}
}

func (m *Manager) publish(rem *Remote) {
	if e := m.engine(); e != nil {
		e.Events().Publish(engine.Event{Type: "storage.status", Data: map[string]any{
			"kind": "remote", "remote_id": rem.ID, "name": rem.Name, "status": rem.Status, "message": rem.StatusMsg,
		}})
	}
}

// ---------- engine.RemoteProvider ----------

// remoteStorageView 是服务器 GET /storages 的条目（engine.StorageInfo 的子集）。
type remoteStorageView struct {
	Name     string `json:"name"`
	Driver   string `json:"driver"`
	ReadOnly bool   `json:"read_only"`
	HiddenAI bool   `json:"hidden_from_ai"`
	Disabled bool   `json:"disabled"`
	Status   string `json:"status"`
	Remote   int64  `json:"remote_id"`
	MyPerm   string `json:"my_perm"`
}

// Storages 实现 engine.RemoteProvider：服务器上该账号可见的存储（缓存 StorageTTL）。
func (m *Manager) Storages(ctx context.Context, remoteID int64) ([]engine.RemoteStorage, error) {
	m.cmu.Lock()
	if c := m.lists[remoteID]; c != nil {
		ttl := m.opt.StorageTTL
		if c.err != nil {
			ttl = errTTL
		}
		if time.Since(c.at) < ttl {
			m.cmu.Unlock()
			return c.list, c.err
		}
	}
	m.cmu.Unlock()

	list, err := m.fetchStorages(ctx, remoteID)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	m.cmu.Lock()
	m.lists[remoteID] = &listCache{at: time.Now(), list: list, err: err}
	m.cmu.Unlock()
	return list, err
}

func (m *Manager) fetchStorages(ctx context.Context, id int64) ([]engine.RemoteStorage, error) {
	c, _, err := m.client(ctx, id)
	if err != nil {
		return nil, err
	}
	var page struct {
		Items []remoteStorageView `json:"items"`
	}
	if err := c.JSON(ctx, Request{Method: http.MethodGet, Path: "/storages"}, &page); err != nil {
		var ae *APIError
		if errors.As(err, &ae) && errors.Is(ae, vfs.ErrUnavailable) {
			m.setStatus(ctx, id, "error", ae.Message, nil)
		}
		return nil, WrapError("list", "", err)
	}
	var isAdmin *bool
	var me struct {
		IsAdmin bool `json:"is_admin"`
	}
	if err := c.JSON(ctx, Request{Method: http.MethodGet, Path: "/me"}, &me); err == nil {
		isAdmin = &me.IsAdmin
	}
	m.setStatus(ctx, id, "ok", "", isAdmin)
	out := make([]engine.RemoteStorage, 0, len(page.Items))
	seen := map[string]bool{}
	for _, it := range page.Items {
		key := strings.ToLower(it.Name)
		// 服务器上的远程服务器存储不再转出（不层层中转）；名字不合法或重复的跳过
		if it.Remote != 0 || seen[key] || engine.ValidStorageName(it.Name) != nil {
			continue
		}
		seen[key] = true
		status := it.Status
		if it.Disabled {
			status = "disabled"
		}
		perm, _ := engine.ParsePerm(it.MyPerm)
		out = append(out, engine.RemoteStorage{Name: it.Name, Driver: it.Driver, Status: status, ReadOnly: it.ReadOnly,
			HiddenAI: it.HiddenAI, Perm: perm})
	}
	return out, nil
}

// Open 实现 engine.RemoteProvider：打开服务器上的一个存储（经服务器中转）。
func (m *Manager) Open(ctx context.Context, remoteID int64, storage string) (vfs.Storage, vfs.Features, error) {
	c, _, err := m.client(ctx, remoteID)
	if err != nil {
		return nil, vfs.Features{}, err
	}
	list, err := m.Storages(ctx, remoteID)
	if err != nil {
		return nil, vfs.Features{}, err
	}
	var rs *engine.RemoteStorage
	for i := range list {
		if strings.EqualFold(list[i].Name, storage) {
			rs = &list[i]
			break
		}
	}
	if rs == nil {
		return nil, vfs.Features{}, vfs.Errorf("open", "", vfs.ErrNotExist, "服务器上没有存储 %s，或当前账号没有权限", storage)
	}
	d, ok := vfs.Lookup(DriverID)
	if !ok {
		return nil, vfs.Features{}, vfs.Errorf("open", "", vfs.ErrUnavailable, "程序里没有包含 lemuni 驱动")
	}
	op, ok := d.(StorageOpener)
	if !ok {
		return nil, vfs.Features{}, vfs.Errorf("open", "", vfs.ErrUnavailable, "lemuni 驱动版本不匹配")
	}
	st, feats := op.OpenRemote(c, rs.Name, rs.ReadOnly)
	return st, feats, nil
}

// ---------- api.RemoteManager ----------

type deviceLoginResp struct {
	Token string `json:"token"`
	User  struct {
		IsAdmin bool `json:"is_admin"`
	} `json:"user"`
}

// login 用账号 + 密码 + 两步验证码换设备令牌，并读取服务器版本。
func (m *Manager) login(ctx context.Context, base *Client, username, password, code string) (token, ver string, isAdmin bool, err error) {
	var resp deviceLoginResp
	in := map[string]any{"username": username, "password": password, "code": strings.TrimSpace(code), "device": m.opt.Device}
	if err := base.JSON(ctx, Request{Method: http.MethodPost, Path: "/auth/device", JSON: in, NoAuth: true}, &resp); err != nil {
		return "", "", false, loginErr(err)
	}
	if !strings.HasPrefix(resp.Token, "lmdv_") {
		return "", "", false, apierr.New(apierr.CodeUnavailable, "服务器返回的设备令牌格式不正确（请确认地址指向 LemuniDrive 服务器）")
	}
	authed := NewClient(base.base, resp.Token, base.hc)
	var info struct {
		Product string `json:"product"`
		Version string `json:"version"`
	}
	if err := authed.JSON(ctx, Request{Method: http.MethodGet, Path: "/info"}, &info); err == nil {
		ver = clip(info.Version, 64)
	}
	return resp.Token, ver, resp.User.IsAdmin, nil
}

// loginErr 把登录失败转换成给界面看的错误。服务器的 401 / 两步验证类错误码不能原样回给本机界面
// （本机界面会以为是自己的会话失效），一律换成不触发全局登录跳转的错误码。
func loginErr(err error) error {
	var ae *APIError
	if !errors.As(err, &ae) {
		return apierr.New(apierr.CodeUnavailable, "连接服务器失败")
	}
	msg := ae.Message
	switch ae.Code {
	case "bad_credentials":
		return apierr.New(apierr.CodeBadCredentials, "服务器上的用户名或密码错误")
	case "bad_code":
		return apierr.New(apierr.CodeBadCode, "两步验证码不正确")
	case "totp_setup_required":
		return apierr.New(apierr.CodeBadRequest, "该账号还没有绑定两步验证，请先在服务器的网页上登录并完成绑定")
	case "rate_limited":
		return apierr.New(apierr.CodeRateLimited, "服务器："+msg).WithRetry(ae.Retry)
	case "forbidden", "setup_required", "server_disabled", "blocked_address":
		return apierr.New(apierr.CodeForbidden, "服务器："+msg)
	case "unauthorized", "totp_required":
		return apierr.New(apierr.CodeBadCredentials, "服务器拒绝了登录")
	}
	if ae.Status == 0 {
		code := apierr.CodeUnavailable
		if ae.Code == "blocked_address" {
			code = apierr.CodeBlockedAddress
		}
		return apierr.New(code, msg)
	}
	if msg == "" {
		msg = "服务器拒绝了登录"
	}
	return apierr.New(apierr.CodeUnavailable, "服务器："+msg)
}

// Add 实现 api.RemoteManager：校验地址、登录拿设备令牌、加密保存（spec §11）。
func (m *Manager) Add(ctx context.Context, in api.RemoteInput) (*store.Remote, error) {
	name := strings.TrimSpace(in.Name)
	if err := engine.ValidStorageName(name); err != nil {
		return nil, apierr.From(err)
	}
	if taken, err := m.st.NameTaken(ctx, name); err != nil {
		return nil, err
	} else if taken {
		return nil, apierr.New(apierr.CodeExists, "名字已被本机存储或其他服务器使用")
	}
	username := strings.TrimSpace(in.Username)
	if username == "" || in.Password == "" || strings.TrimSpace(in.Code) == "" {
		return nil, apierr.BadRequest("请填写用户名、密码与两步验证码")
	}
	u, plain, err := ParseServerURL(ctx, in.URL, in.ConfirmPlainHTTP)
	if err != nil {
		return nil, err
	}
	var hc *http.Client
	if m.opt.HTTPClient != nil {
		hc = m.opt.HTTPClient(plain)
	}
	anon := NewClient(u, "", hc)
	tok, ver, isAdmin, err := m.login(ctx, anon, username, in.Password, in.Code)
	if err != nil {
		return nil, err
	}
	rem := &store.Remote{Name: name, URL: anon.base.String(), Username: username, DeviceToken: tok, Status: "ok",
		ServerVersion: ver, IsAdmin: isAdmin, LastSync: time.Now()}
	m.mu.Lock()
	err = m.st.CreateRemote(ctx, rem)
	m.mu.Unlock()
	if err != nil {
		// 没保存下来的令牌立即到服务器上吊销，免得在「登录设备」里留一个用不上的设备
		m.revoke(NewClient(anon.base, tok, anon.hc))
		if errors.Is(err, store.ErrDuplicate) {
			return nil, apierr.New(apierr.CodeExists, "名字已被本机存储或其他服务器使用")
		}
		return nil, err
	}
	m.log.Info("已添加远程服务器", "remote", rem.Name, "server_version", ver)
	return rem, nil
}

// Login 实现 api.RemoteManager：用保存的用户名重新登录（设备令牌失效、被吊销之后）。
func (m *Manager) Login(ctx context.Context, id int64, password, code string) (*store.Remote, error) {
	if password == "" || strings.TrimSpace(code) == "" {
		return nil, apierr.BadRequest("请填写密码与两步验证码")
	}
	rem, err := m.st.RemoteByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, apierr.NotFound("远程服务器")
		}
		return nil, err
	}
	anon, err := m.newClient(rem, "")
	if err != nil {
		return nil, err
	}
	tok, ver, isAdmin, err := m.login(ctx, anon, rem.Username, password, code)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	cur, err := m.st.RemoteByID(ctx, id)
	if err != nil {
		m.mu.Unlock()
		m.revoke(NewClient(anon.base, tok, anon.hc))
		return nil, err
	}
	old := cur.DeviceToken
	cur.DeviceToken, cur.Status, cur.StatusMsg, cur.IsAdmin, cur.LastSync = tok, "ok", "", isAdmin, time.Now()
	if ver != "" {
		cur.ServerVersion = ver
	}
	err = m.st.UpdateRemote(ctx, cur)
	m.mu.Unlock()
	if err != nil {
		m.revoke(NewClient(anon.base, tok, anon.hc))
		return nil, err
	}
	m.dropCaches(id)
	if old != "" && old != tok {
		m.revoke(NewClient(anon.base, old, anon.hc)) // 旧令牌如果还有效，顺手吊销
	}
	if e := m.engine(); e != nil {
		e.InvalidateRemote(id)
	}
	m.publish(cur)
	return cur, nil
}

// Remove 实现 api.RemoteManager：到服务器上吊销本机的设备令牌（尽力而为），再删除记录。
func (m *Manager) Remove(ctx context.Context, id int64) error {
	rem, err := m.st.RemoteByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return apierr.NotFound("远程服务器")
		}
		return err
	}
	if rem.DeviceToken != "" {
		if c, err := m.newClient(rem, rem.DeviceToken); err == nil {
			m.revoke(c)
		}
	}
	m.mu.Lock()
	err = m.st.DeleteRemote(ctx, id)
	m.mu.Unlock()
	m.dropCaches(id)
	if e := m.engine(); e != nil {
		e.InvalidateRemote(id)
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return nil
}

// revoke 在服务器上注销设备令牌（POST /auth/logout），失败只记日志。
func (m *Manager) revoke(c *Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.JSON(ctx, Request{Method: http.MethodPost, Path: "/auth/logout"}, nil); err != nil {
		m.log.Debug("吊销服务器上的设备令牌失败", "err", err.Error())
	}
}

// parseStored 解析数据库里保存的服务器地址（添加时已校验过）。
func parseStored(raw string) (*url.URL, bool, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, false, vfs.Errorf("remote", "", vfs.ErrInvalidConfig, "保存的服务器地址不正确，请删除后重新添加")
	}
	return u, u.Scheme == "http", nil
}
