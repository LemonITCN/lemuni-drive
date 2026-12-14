// Package dropbox 是 Dropbox 驱动（docs/drivers/dropbox.md），按 Dropbox API v2 官方文档实现（2026-12 查证）。
//
// 登录：Dropbox 没有设备码流程，用授权码 + PKCE（不带 redirect_uri，授权页直接显示授权码，用户复制回来）；
// token_access_type=offline 拿长期 refresh_token。用户在 Dropbox App Console 创建自己的应用，填 App key
// （PKCE 不需要 App secret）。Dropbox 按路径寻址，不需要「路径 → ID」缓存。
package dropbox

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// endpoints 是接口地址，测试里替换成 httptest 服务器。
type endpoints struct {
	Auth    string // 授权页
	API     string // RPC 接口与令牌端点
	Content string // 上传下载
}

var (
	epMu sync.RWMutex
	eps  = endpoints{Auth: "https://www.dropbox.com/oauth2/authorize", API: "https://api.dropboxapi.com", Content: "https://content.dropboxapi.com"}
)

func currentEndpoints() endpoints {
	epMu.RLock()
	defer epMu.RUnlock()
	return eps
}

func provider(cfg vfs.Config, ep endpoints) (*oauthflow.Provider, error) {
	if cfg.String("app_key") == "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "请先填写 Dropbox 应用的 App key")
	}
	return &oauthflow.Provider{
		Name: "Dropbox", AuthURL: ep.Auth, TokenURL: ep.API + "/oauth2/token",
		ClientID: cfg.String("app_key"), ClientSecret: cfg.Raw("app_secret"),
		AuthParams: map[string][]string{"token_access_type": {"offline"}},
	}, nil
}

type driver struct{}

func init() { vfs.Register(driver{}) }

var (
	_ vfs.Driver        = driver{}
	_ vfs.Authenticator = driver{}
)

const modeCode = "auth_code"

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{
		ID: "dropbox", Name: "Dropbox", NameEN: "Dropbox", Group: "netdisk", Network: true, Icon: "dropbox",
		Links: []string{vfs.LinkCapShare}, // 原生分享（docs/spec.md §8.5）
		Auth:  &vfs.AuthInfo{Modes: []string{modeCode}, ModeActions: map[string]string{modeCode: vfs.ModeActionAuthorize}},
		// 授权完成时查 users/get_current_account，填写邮箱（没有时用显示名）。
		AccountField: "account",
		Fields: []vfs.Field{
			{Key: "app_key", Label: "App key", LabelEN: "App key", Type: "text", Required: true, Endpoint: true,
				Help: "在 Dropbox App Console（dropbox.com/developers/apps）点 Create app：选 Scoped access，访问范围选 Full Dropbox（或只用 App folder）；" +
					"在 Permissions 页勾选 account_info.read、files.metadata.read、files.metadata.write、files.content.read、files.content.write、" +
					"sharing.read、sharing.write 并提交；然后把 Settings 页的 App key 填到这里。不需要填重定向地址。",
				HelpEN: "Create a Scoped access app in the Dropbox App Console (Full Dropbox or App folder), enable account_info.read, files.metadata.read/write, " +
					"files.content.read/write, sharing.read/write, then paste the App key from the Settings page. No redirect URI is needed."},
			{Key: "app_secret", Label: "App secret", LabelEN: "App secret", Type: "password", Secret: true, Advanced: true,
				Help:   "一般留空：登录用 PKCE，不需要 App secret。只有应用设置里关闭了 PKCE 等特殊情况才填 Settings 页的 App secret。",
				HelpEN: "Usually empty: sign-in uses PKCE and needs no secret. Fill in the App secret from the Settings page only in special setups."},
			{Key: "root_path", Label: "根目录", LabelEN: "Root folder", Type: "text", Advanced: true, Placeholder: "/备份",
				Help:   "只使用 Dropbox 里的这个文件夹，例如 /备份；留空为整个 Dropbox（App folder 类型的应用就是应用文件夹本身）。",
				HelpEN: "Use only this Dropbox folder, for example /Backup. Empty means the whole Dropbox (or the app folder for App folder apps)."},
			{Key: "account", Label: "Dropbox 账户", LabelEN: "Account", Type: "text", FromAuth: true,
				Help: "授权的 Dropbox 账户邮箱，授权后自动填写，只用于显示「已登录：<账户>」。", HelpEN: "Email of the authorized Dropbox account, filled in after sign-in; for display only."},
			{Key: oauthflow.KeyRefreshToken, Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, FromAuth: true,
				Help: "授权后自动填写的长期令牌，加密保存，用来续期 Access Token。失效时重新登录即可。", HelpEN: "Long-lived token filled in after authorization, stored encrypted and used to renew the access token. Sign in again if it stops working."},
			{Key: oauthflow.KeyAccessToken, Label: "Access Token", LabelEN: "Access token", Type: "password", Secret: true, FromAuth: true, Advanced: true,
				Help: "授权后自动填写的短期访问令牌（约 4 小时有效），过期前自动续期。", HelpEN: "Short-lived access token (about 4 hours) filled in after authorization and renewed automatically."},
			{Key: oauthflow.KeyExpiresAt, Label: "令牌过期时间", LabelEN: "Token expiry", Type: "number", FromAuth: true, Advanced: true,
				Help: "Access Token 的过期时间（Unix 秒），自动维护。", HelpEN: "Unix time when the access token expires; maintained automatically."},
		},
	}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{CaseInsensitive: true, NameMaxLen: 255, ForbiddenChars: `\`, MaxFileSize: 2 << 40, DirMtime: false}
}

func (driver) StartAuth(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.AuthSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	ep := currentEndpoints()
	p, err := provider(cfg, ep)
	if err != nil {
		return nil, err
	}
	finish := func(ctx context.Context, tok *oauthflow.Token) (map[string]any, error) {
		s := &Storage{hc: deps.HTTPClient, ep: ep, src: oauthflow.NewSource(p, deps.HTTPClient, *tok, nil)}
		acc, err := s.account(ctx)
		if err != nil {
			return nil, err
		}
		res := tok.Fields()
		res["account"] = acc
		return res, nil
	}
	return oauthflow.NewCodeSession(p, deps.HTTPClient, "打开下面的 Dropbox 授权页，登录并点「允许」，然后把页面上显示的授权码复制到这里。", finish), nil
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	ep := currentEndpoints()
	p, err := provider(cfg, ep)
	if err != nil {
		return nil, err
	}
	tok := oauthflow.TokenFromConfig(cfg)
	if tok.Refresh == "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "尚未登录，请先登录")
	}
	root := strings.Trim(strings.ReplaceAll(cfg.String("root_path"), `\`, "/"), "/")
	if root != "" {
		c, err := vfs.CleanPath("/" + root)
		if err != nil {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "根目录「%s」不正确", root)
		}
		root = c
	}
	return &Storage{hc: deps.HTTPClient, ep: ep, src: oauthflow.NewSource(p, deps.HTTPClient, tok, deps.SaveConfig),
		root: root, log: deps.Log, now: time.Now}, nil
}

// Storage 是一个 Dropbox 存储实例。
type Storage struct {
	hc   *http.Client
	ep   endpoints
	src  *oauthflow.Source
	root string // Dropbox 里的根目录（规范路径，"" 表示整个 Dropbox）
	log  vfs.Logger
	now  func() time.Time

	mu        sync.Mutex
	noPermDel bool // permanently_delete 不可用（个人账户），删除退回 delete_v2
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
	_ vfs.Tester   = (*Storage)(nil)
)

// dbxPath 是规范路径在 Dropbox 里的路径（根目录为 ""）。
func (s *Storage) dbxPath(p string) string {
	if p == "/" {
		return s.root
	}
	return s.root + p
}

// relPath 把 Dropbox 路径（path_display）转回规范路径；不在根目录下返回 false。
func (s *Storage) relPath(full string) (string, bool) {
	if s.root != "" {
		if len(full) < len(s.root) || !strings.EqualFold(full[:len(s.root)], s.root) {
			return "", false
		}
		full = full[len(s.root):]
		if full != "" && full[0] != '/' {
			return "", false
		}
	}
	if full == "" {
		full = "/"
	}
	c, err := vfs.CleanPath(full)
	if err != nil {
		return "", false
	}
	return c, true
}

// Close 实现 vfs.Storage。
func (s *Storage) Close() error { return nil }
