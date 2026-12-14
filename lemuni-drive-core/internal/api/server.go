// Package api 是 LemuniDrive 的 HTTP 接口层（spec §15）：Web 端（浏览器、远程客户端）与本机控制通道共用同一套路由。
//
// 两种入口：
//   - LocalHandler：跑在 internal/localctl 的已核对身份的 socket / 命名管道上，每个请求都是本机所有者，
//     不需要登录、不需要 CSRF；
//   - PublicHandler：跑在 Web 端的监听地址上，身份来自 Cookie 会话（浏览器，必须带 CSRF）或
//     Authorization: Bearer 设备令牌（远程客户端）。MCP 令牌只能用于 /mcp。
//
// 所有权限判断都在引擎里（engine.FS / engine.Storages），这里负责身份、会话阶段、敏感操作的重新验证、
// 管理员与本机所有者限制、请求体上限、限速、安全响应头与错误格式。
package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/jobs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/mount"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/web"
)

// Exposure 是 Web 端的网络暴露设置（spec §10.2），由守护进程在打开 / 修改 Web 端时设置。
type Exposure struct {
	// PublicURL 对外地址（https://…）；非空时 Host 必须与它一致（或回环），防 DNS 重绑定。
	PublicURL *url.URL
	// TrustedProxies 只信任这些来源的 X-Forwarded-For / X-Forwarded-Proto / X-Forwarded-Host。
	TrustedProxies []netip.Prefix
	// AllowPlainHTTP 允许非回环来源以明文 HTTP 访问。
	AllowPlainHTTP bool
	// PrivateOnly 明文访问时只接受私有网段与回环来源，公网来源直接断开。
	PrivateOnly bool
}

func (e *Exposure) trusted(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range e.TrustedProxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// ServerStatus 是 Web 端的状态（GET /api/v1/server）。
type ServerStatus struct {
	Enabled        bool     `json:"enabled"`
	Running        bool     `json:"running"`
	Listen         string   `json:"listen"`
	PublicURL      string   `json:"public_url,omitempty"`
	TrustedProxies []string `json:"trusted_proxies"`
	AllowPlainHTTP bool     `json:"allow_plain_http"`
	PrivateOnly    bool     `json:"private_only"`
	Error          string   `json:"error,omitempty"`
	NeedsSetup     bool     `json:"needs_setup"`
	// SetupToken 一次性初始化令牌，只返回给本机所有者（spec §10.3）。
	SetupToken string `json:"setup_token,omitempty"`
	// Pinned 由命令行参数或环境变量固定、界面上不能修改的设置项。
	Pinned    []string `json:"pinned,omitempty"`
	CanToggle bool     `json:"can_toggle"`
	HasUI     bool     `json:"has_ui"`
}

// ServerPatch 是修改 Web 端的输入（PATCH /api/v1/server），只有本机所有者能调用。
type ServerPatch struct {
	Enabled        *bool     `json:"enabled,omitempty"`
	Listen         *string   `json:"listen,omitempty"`
	PublicURL      *string   `json:"public_url,omitempty"`
	TrustedProxies *[]string `json:"trusted_proxies,omitempty"`
	AllowPlainHTTP *bool     `json:"allow_plain_http,omitempty"`
	PrivateOnly    *bool     `json:"private_only,omitempty"`
}

// ServerControl 由守护进程实现：Web 端的开关与监听设置。
type ServerControl interface {
	Status(ctx context.Context) ServerStatus
	Update(ctx context.Context, patch ServerPatch) (ServerStatus, error)
}

// UpdateInfo 是升级检查结果（GET /api/v1/update）。
type UpdateInfo struct {
	Current     string     `json:"current"`
	Latest      string     `json:"latest,omitempty"`
	Available   bool       `json:"available"`
	Notes       string     `json:"notes,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	URL         string     `json:"url,omitempty"`
	CheckedAt   *time.Time `json:"checked_at,omitempty"`
	AutoUpdate  bool       `json:"auto_update"`
	Applying    bool       `json:"applying"`
	Error       string     `json:"error,omitempty"`
}

// Updater 由 internal/selfupdate 实现（spec §16）。
type Updater interface {
	// Info 返回最近一次检查的结果（不联网）。
	Info(ctx context.Context) UpdateInfo
	// Check 立即联网检查。
	Check(ctx context.Context) (UpdateInfo, error)
	// Apply 下载、校验签名并替换程序，然后平滑重启守护进程。
	Apply(ctx context.Context) (UpdateInfo, error)
}

// ClientUpdateRequest 是桌面客户端整包升级接口的参数（docs/desktop.md §10；GET 时为查询参数）。
type ClientUpdateRequest struct {
	// Kind 安装方式（app_bundle / installer / portable / deb / rpm / appimage），空时由内核按程序位置判断。
	Kind string `json:"kind,omitempty"`
	// AppImage Linux 上正在运行的 .AppImage 文件（界面的 APPIMAGE 环境变量）。
	AppImage string `json:"appimage,omitempty"`
	// PID 界面进程号（apply 时替换程序等它退出）。
	PID int `json:"pid,omitempty"`
}

// ClientUpdateDownload 是安装包的下载状态。
type ClientUpdateDownload struct {
	State   string `json:"state"` // idle | downloading | ready | failed
	Version string `json:"version,omitempty"`
	Name    string `json:"name,omitempty"`
	Done    int64  `json:"done"`
	Total   int64  `json:"total"`
	Error   string `json:"error,omitempty"`
}

// ClientUpdateResult 是上一次整包升级的结果（替换程序写下，新守护进程启动时读走）。
type ClientUpdateResult struct {
	OK      bool      `json:"ok"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	Message string    `json:"message,omitempty"`
	At      time.Time `json:"at"`
}

// ClientUpdateInfo 是 GET/POST /api/v1/client/update 的返回。
type ClientUpdateInfo struct {
	Current     string     `json:"current"`
	Latest      string     `json:"latest,omitempty"`
	Available   bool       `json:"available"`
	Notes       string     `json:"notes,omitempty"`
	URL         string     `json:"url,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	CheckedAt   *time.Time `json:"checked_at,omitempty"`
	Error       string     `json:"error,omitempty"`
	// Kind 安装方式；Action：restart（自动替换后重新打开）| manual（deb / rpm：下载校验后给出包管理器命令）。
	Kind   string `json:"kind"`
	Action string `json:"action"`
	// Asset 这台电脑要用的安装包文件名与大小（有新版本且能安装时）。
	Asset string `json:"asset,omitempty"`
	Size  int64  `json:"size,omitempty"`
	// CanInstall 能在线安装；不能时 Reason 是给人看的原因。
	CanInstall bool                 `json:"can_install"`
	Reason     string               `json:"reason,omitempty"`
	Download   ClientUpdateDownload `json:"download"`
	LastResult *ClientUpdateResult  `json:"last_result,omitempty"`
}

// ClientUpdateApply 是 POST /api/v1/client/update/apply 的返回。
type ClientUpdateApply struct {
	// Action：quit（替换程序已启动，界面立即退出，守护进程随后自行退出）| manual（按 Command 手动安装）。
	Action  string `json:"action"`
	Version string `json:"version"`
	Path    string `json:"path,omitempty"`
	Command string `json:"command,omitempty"`
	Message string `json:"message,omitempty"`
}

// ClientUpdater 由 internal/clientupdate 实现：桌面客户端整包升级（只在本机控制通道上提供）。
// 实现了它的 Updater（Options.Updater）同时开放 /api/v1/client/update* 接口。
type ClientUpdater interface {
	ClientInfo(ctx context.Context, req ClientUpdateRequest) ClientUpdateInfo
	ClientCheck(ctx context.Context, req ClientUpdateRequest) (ClientUpdateInfo, error)
	ClientDownload(ctx context.Context, req ClientUpdateRequest) (ClientUpdateInfo, error)
	ClientCancel(ctx context.Context, req ClientUpdateRequest) ClientUpdateInfo
	ClientApply(ctx context.Context, req ClientUpdateRequest) (ClientUpdateApply, error)
}

// RemoteInput 是添加远程服务器的输入（spec §11）。
type RemoteInput struct {
	Name             string `json:"name"`
	URL              string `json:"url"`
	Username         string `json:"username"`
	Password         string `json:"password"`
	Code             string `json:"code"`
	ConfirmPlainHTTP bool   `json:"confirm_plain_http,omitempty"`
}

// RemoteManager 由 internal/remote 实现：远程服务器的添加、登录、删除与管理请求转发。
type RemoteManager interface {
	Add(ctx context.Context, in RemoteInput) (*store.Remote, error)
	Login(ctx context.Context, id int64, password, code string) (*store.Remote, error)
	Remove(ctx context.Context, id int64) error
	// Proxy 把 /api/v1/remotes/{id}/proxy/<rest> 转发为服务器上的 /api/v1/<rest>（带本机保存的设备令牌）。
	// rest 已去掉前缀，以 / 开头；请求体与查询参数原样转发。调用方已确认身份是本机所有者或管理员。
	Proxy(w http.ResponseWriter, r *http.Request, id int64, rest string)
}

// Options 是接口层的依赖。
type Options struct {
	Dir    datadir.Dir
	Store  *store.Store
	Engine *engine.Engine
	Auth   *auth.Service
	Tokens *tokens.Service
	Audit  *audit.Log
	Tasks  engine.Tasks
	// Shares 分享链接服务（spec §8.4）；为 nil 时用 Tasks 自带的（transfer.Manager.Shares）。
	Shares  *sharelink.Service
	Jobs    *jobs.Service
	Mounts  *mount.Manager // 为 nil 时挂载接口返回 not_supported
	Server  ServerControl  // 为 nil 时 Web 端接口返回 not_supported
	Updater Updater        // 为 nil 时升级接口返回 not_supported
	Remotes RemoteManager  // 为 nil 时只能列出 / 删除远程服务器
	// MCP 是 /mcp 的处理器（internal/mcpserver）。请求到达时身份已核对，用 MCPPrincipal(ctx) 取。
	MCP http.Handler
	// OAuth 处理 /oauth/* 与 /.well-known/*（internal/oauth），可为 nil；同时实现 OAuthConsent 时开放 Web 授权页接口。
	OAuth http.Handler
	// OAuthBearer 校验 /mcp 上的 OAuth 访问令牌（非 lmd_ 前缀的 Bearer），可为 nil。
	OAuthBearer func(ctx context.Context, raw, ip string) (*tokens.Token, error)
	// Shutdown 由 POST /api/v1/daemon/stop（只限本机所有者）触发正常停止。
	Shutdown func()
	// OnSettings 在 PATCH /settings 成功后回调（守护进程据此重新应用日志级别、时区、传输并发等），keys 为改动的设置键。
	OnSettings func(keys []string)
	// Home 本机所有者的主目录（本机默认 AI 权限的默认本机路径）。
	Home string
	// MaxUploadSize 单个文件上传上限（0 表示不限制）。
	MaxUploadSize int64
	// UploadQuota 每个账号未完成的断点续传会话声明大小合计上限（0 = 默认 50 GiB，负数 = 不限；本机所有者不限）。
	UploadQuota int64
	// UploadSessions 每个账号同时存在的未完成断点续传会话个数上限（0 = 默认 32）。
	UploadSessions int
	Log            *slog.Logger
}

// Server 是接口层。
type Server struct {
	opt Options
	st  *store.Store
	eng *engine.Engine
	au  *auth.Service
	tok *tokens.Service
	log *slog.Logger

	exposure atomic.Pointer[Exposure]
	hasAdmin atomic.Bool

	ipLimit   *auth.RateLimiter // 每 IP 全部请求
	anonLimit *auth.RateLimiter // 每 IP 未登录请求

	uploadsMu sync.Mutex
	uploading map[string]bool // 正在接收数据的上传会话（同一会话不允许并发写）

	mcp atomic.Pointer[http.Handler]

	local, public http.Handler

	plays    playRegistry           // 在线播放令牌（h_play.go）
	playBase atomic.Pointer[string] // 本机播放端口地址
	thumbs   thumbCache             // 缩略图缓存（h_thumb.go）
}

// 限速（每 IP 每分钟）。
const (
	ipRatePerMinute   = 1200
	anonRatePerMinute = 120
)

// New 创建接口层。
func New(opt Options) *Server {
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Server{opt: opt, st: opt.Store, eng: opt.Engine, au: opt.Auth, tok: opt.Tokens, log: opt.Log,
		ipLimit: auth.NewRateLimiter(ipRatePerMinute, time.Minute), anonLimit: auth.NewRateLimiter(anonRatePerMinute, time.Minute),
		uploading: map[string]bool{}}
	s.exposure.Store(&Exposure{PrivateOnly: true})
	if opt.MCP != nil {
		s.SetMCP(opt.MCP)
	}
	s.local = s.routes(true)
	s.public = s.routes(false)
	return s
}

// SetMCP 设置 /mcp 的处理器（守护进程在接口层建好之后注入 internal/mcpserver）。
func (s *Server) SetMCP(h http.Handler) {
	if h == nil {
		s.mcp.Store(nil)
		return
	}
	s.mcp.Store(&h)
}

// SetExposure 设置 Web 端的网络暴露参数（Web 端打开或设置变化时调用）。
func (s *Server) SetExposure(e Exposure) {
	c := e
	s.exposure.Store(&c)
}

func (s *Server) exp() *Exposure { return s.exposure.Load() }

// LocalHandler 是本机控制通道上的处理器（每个请求都是本机所有者）。
// 只能挂在 internal/localctl 核对过身份的监听器上。
func (s *Server) LocalHandler() http.Handler { return s.local }

// PublicHandler 是 Web 端的处理器。
func (s *Server) PublicHandler() http.Handler { return s.public }

// NeedsSetup 判断 Web 端是否尚未初始化（还没有管理员）。
func (s *Server) NeedsSetup(ctx context.Context) bool {
	if s.hasAdmin.Load() {
		return false
	}
	ok, err := s.st.HasAdmin(ctx)
	if err != nil {
		return false // 查询失败时不放开初始化入口
	}
	if ok {
		s.hasAdmin.Store(true)
	}
	return !ok
}

func (s *Server) routes(local bool) http.Handler {
	r := chi.NewRouter()
	r.Use(s.recoverer)
	if local {
		r.Use(s.localIdentity)
	} else {
		r.Use(s.clientInfo, s.publicGuard, s.rateLimit)
	}
	r.Use(s.securityHeaders, s.accessLog)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("ok"))
	})

	r.Route("/api/v1", func(r chi.Router) {
		if !local {
			r.Use(s.publicIdentity, s.setupGate)
		}
		s.apiRoutes(r)
		r.NotFound(func(w http.ResponseWriter, r *http.Request) {
			s.fail(w, r, apierr.New(apierr.CodeNotFound, "接口不存在"))
		})
		r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
			s.fail(w, r, apierr.New(apierr.CodeBadRequest, "不支持的请求方法"))
		})
	})

	// 在线播放地址：令牌即授权，不需要登录（h_play.go）
	r.Get("/play/*", s.hPlayServe)
	r.Head("/play/*", s.hPlayServe)

	mcpH := s.mcpHandler(local)
	r.Handle("/mcp", mcpH)
	r.Handle("/mcp/*", mcpH)
	if s.opt.OAuth != nil && !local {
		oh := s.withBase(s.opt.OAuth)
		r.Handle("/oauth/*", oh)
		r.Handle("/.well-known/*", oh)
	}

	ui := web.Handler()
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if !web.IsAppPath(r.URL.Path) {
			s.fail(w, r, apierr.New(apierr.CodeNotFound, "接口不存在"))
			return
		}
		ui.ServeHTTP(w, r)
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, apierr.New(apierr.CodeBadRequest, "不支持的请求方法"))
	})
	return r
}

func (s *Server) apiRoutes(r chi.Router) {
	// 无需登录
	r.Get("/info", s.hInfo)
	r.Post("/setup", s.hSetup)
	r.Post("/setup/confirm", s.hSetupConfirm)
	r.Route("/auth", func(r chi.Router) {
		r.Post("/login", s.hLogin)
		r.Post("/device", s.hDeviceLogin)
		r.Post("/totp", s.hTOTP)
		r.Post("/totp/setup", s.hTOTPSetup)
		r.Post("/totp/confirm", s.hTOTPConfirm)
		r.Post("/reauth", s.hReauth)
		r.Post("/logout", s.hLogout)
	})

	// 需要登录
	r.Group(func(r chi.Router) {
		r.Use(s.needAuth)

		r.Get("/me", s.hMe)
		r.Patch("/me", s.hMePatch)
		r.Post("/me/recovery-codes", s.hRecoveryCodes)
		r.Get("/me/sessions", s.hSessions)
		r.Delete("/me/sessions/{id}", s.hSessionRevoke)
		r.Get("/me/tokens", s.hTokens)
		r.Post("/me/tokens", s.hTokenCreate)
		r.Patch("/me/tokens/{id}", s.hTokenUpdate)
		r.Delete("/me/tokens/{id}", s.hTokenRevoke)
		r.Post("/oauth/authorize-info", s.hOAuthInfo)
		r.Post("/oauth/consent", s.hOAuthConsent)

		r.Get("/drivers", s.hDrivers)
		r.Get("/storages", s.hStorages)
		r.Post("/storages", s.hStorageAdd)
		r.Post("/storages/login/start", s.hLoginStartNew)
		r.Post("/storages/login/poll", s.hLoginPoll)
		r.Get("/storages/{id}", s.hStorageGet)
		r.Patch("/storages/{id}", s.hStorageUpdate)
		r.Delete("/storages/{id}", s.hStorageRemove)
		r.Post("/storages/{id}/test", s.hStorageTest)
		r.Post("/storages/{id}/login/start", s.hLoginStart)
		r.Post("/storages/{id}/login/poll", s.hLoginPoll)

		r.Get("/fs/list", s.hList)
		r.Get("/fs/stat", s.hStat)
		r.Get("/fs/tree", s.hTree)
		r.Get("/fs/find", s.hFind)
		r.Get("/fs/content", s.hRead)
		r.Head("/fs/content", s.hRead)
		r.Put("/fs/content", s.hWrite)
		r.Post("/fs/mkdir", s.hMkdir)
		r.Post("/fs/rename", s.hRename)
		r.Post("/fs/move", s.hMove)
		r.Post("/fs/copy", s.hCopy)
		r.Post("/fs/delete", s.hDelete)
		r.Post("/fs/delete-info", s.hDeleteInfo)
		r.Post("/fs/edit", s.hEdit)
		r.Post("/fs/append", s.hAppend)
		r.Get("/fs/hash", s.hHash)
		r.Post("/fs/link", s.hLink)
		r.Post("/fs/public-link/info", s.hPublicLinkInfo)
		r.Post("/fs/public-link", s.hPublicLink)
		r.Post("/fs/public-link/export", s.hPublicLinkExport)
		r.Post("/fs/play", s.hPlay)
		r.Get("/fs/thumb", s.hThumb)
		r.Get("/shares", s.hShares)
		r.Post("/shares", s.hShareCreate)
		r.Delete("/shares/{id}", s.hShareCancel)
		r.Post("/shares/parse", s.hShareParse)
		r.Post("/shares/inspect", s.hShareInspect)
		r.Post("/shares/save", s.hShareSave)
		r.Get("/quota", s.hQuota)

		r.Post("/uploads", s.hUploadCreate)
		r.Get("/uploads/{id}", s.hUploadGet)
		r.Put("/uploads/{id}", s.hUploadPut)
		r.Post("/uploads/{id}/complete", s.hUploadComplete)
		r.Delete("/uploads/{id}", s.hUploadDelete)

		r.Get("/tasks", s.hTasks)
		r.Post("/tasks", s.hTaskCreate)
		r.Get("/tasks/{id}", s.hTaskGet)
		r.Get("/tasks/{id}/wait", s.hTaskWait)
		r.Post("/tasks/{id}/cancel", s.hTaskCancel)
		r.Post("/tasks/{id}/retry", s.hTaskRetry)

		r.Get("/trash", s.hTrash)
		r.Post("/trash/{id}/restore", s.hTrashRestore)
		r.Delete("/trash/{id}", s.hTrashPurge)

		r.Get("/jobs", s.hJobs)
		r.Post("/jobs", s.hJobCreate)
		r.Get("/jobs/{id}", s.hJobGet)
		r.Patch("/jobs/{id}", s.hJobUpdate)
		r.Delete("/jobs/{id}", s.hJobDelete)
		r.Post("/jobs/{id}/run", s.hJobRun)
		r.Get("/jobs/{id}/runs", s.hJobRuns)

		r.Get("/events", s.hEvents)
		r.Get("/host/list", s.hHostList)

		// 管理员（含本机所有者）
		r.Group(func(r chi.Router) {
			r.Use(s.needAdmin)
			r.Get("/mounts", s.hMounts)
			r.Get("/mounts/backends", s.hMountBackends)
			r.Post("/mounts", s.hMountCreate)
			r.Get("/mounts/{id}", s.hMountGet)
			r.Delete("/mounts/{id}", s.hMountDelete)
			r.Post("/mounts/{id}/free", s.hMountFree)
			r.Post("/mounts/{id}/pin", s.hMountPin)
			r.Post("/mounts/{id}/retry", s.hMountRetry)

			r.Get("/server", s.hServer)
			r.Patch("/server", s.hServerPatch)

			r.Get("/admin/users", s.hUsers)
			r.Post("/admin/users", s.hUserCreate)
			r.Get("/admin/users/{id}", s.hUserGet)
			r.Patch("/admin/users/{id}", s.hUserUpdate)
			r.Delete("/admin/users/{id}", s.hUserDelete)
			r.Post("/admin/users/{id}/reset-password", s.hUserResetPassword)
			r.Post("/admin/users/{id}/reset-totp", s.hUserResetTOTP)
			r.Post("/admin/users/{id}/unlock", s.hUserUnlock)
			r.Get("/admin/users/{id}/grants", s.hGrants)
			r.Put("/admin/users/{id}/grants", s.hGrantsPut)
			r.Get("/admin/audit", s.hAudit)
			r.Get("/admin/audit/export.csv", s.hAuditExport)
			r.Get("/admin/tokens", s.hAdminTokens)
			r.Delete("/admin/tokens/{id}", s.hAdminTokenRevoke)

			r.Get("/settings", s.hSettings)
			r.Patch("/settings", s.hSettingsPatch)

			r.Get("/update", s.hUpdate)
			r.Post("/update", s.hUpdateCheck)
			r.Post("/update/apply", s.hUpdateApply)

			r.Get("/remotes", s.hRemotes)
			r.Post("/remotes", s.hRemoteAdd)
			r.Delete("/remotes/{id}", s.hRemoteDelete)
			r.Post("/remotes/{id}/login", s.hRemoteLogin)
			r.HandleFunc("/remotes/{id}/proxy", s.hRemoteProxy)
			r.HandleFunc("/remotes/{id}/proxy/*", s.hRemoteProxy)
		})

		// 只限本机所有者
		r.Group(func(r chi.Router) {
			r.Use(s.needLocal)
			r.Post("/daemon/stop", s.hDaemonStop)
			s.desktopRoutes(r) // 桌面客户端：版本协商、系统级占位（h_desktop.go）
		})
	})
}

// fail 写错误响应；内部错误记日志（只记本机日志，不回给调用方）。
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	e := apierr.Write(w, err)
	if e.Internal() {
		s.log.Error("接口内部错误", "method", r.Method, "path", r.URL.Path, "err", errString(e.Cause()))
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return audit.Redact(err.Error())
}

// isLoopback 判断地址是否回环。
func isLoopback(ip netip.Addr) bool { return ip.IsValid() && ip.Unmap().IsLoopback() }

// isPrivate 判断地址是否私有网段或回环（含 IPv6 ULA 与链路本地）。
func isPrivate(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// hostOnly 去掉端口。
func hostOnly(h string) string {
	h = strings.TrimSpace(h)
	if strings.HasPrefix(h, "[") {
		if i := strings.Index(h, "]"); i > 0 {
			return h[1:i]
		}
	}
	if i := strings.LastIndex(h, ":"); i >= 0 && strings.Count(h, ":") == 1 {
		return h[:i]
	}
	return h
}
