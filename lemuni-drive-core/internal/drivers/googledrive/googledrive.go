// Package googledrive 是 Google 云端硬盘驱动（docs/drivers/googledrive.md），按 Google Drive API v3 官方文档实现（2026-12 查证）。
//
// 登录：用户在 Google Cloud Console 创建「桌面应用」类型的 OAuth 客户端，填 client_id 与 client_secret。
// Google 的设备码流程不允许完整云端硬盘权限（只允许 drive.file / drive.appdata），所以用授权码 + PKCE：
// 回调地址是本机回环地址，浏览器跳转到打不开的页面后把地址栏里的地址粘贴回来。
//
// Google 云端硬盘按 ID 寻址，同一文件夹里允许同名条目：驱动内部维护「路径 → ID」缓存（pathcache.go），
// 同名时取最早创建的那个；Google 文档 / 表格等在线文档（没有文件内容）与快捷方式不显示。
package googledrive

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// endpoints 是接口地址，测试里替换成 httptest 服务器。
type endpoints struct {
	Auth   string
	Token  string
	API    string // https://www.googleapis.com/drive/v3
	Upload string // https://www.googleapis.com/upload/drive/v3
}

var (
	epMu sync.RWMutex
	eps  = endpoints{Auth: "https://accounts.google.com/o/oauth2/v2/auth", Token: "https://oauth2.googleapis.com/token",
		API: "https://www.googleapis.com/drive/v3", Upload: "https://www.googleapis.com/upload/drive/v3"}
)

func currentEndpoints() endpoints {
	epMu.RLock()
	defer epMu.RUnlock()
	return eps
}

const (
	modeCode        = "auth_code"
	defaultRedirect = "http://127.0.0.1:53682/"
	scopeDrive      = "https://www.googleapis.com/auth/drive"
)

func provider(cfg vfs.Config, ep endpoints) (*oauthflow.Provider, error) {
	if cfg.String("client_id") == "" || cfg.Raw("client_secret") == "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "请先填写 OAuth 客户端的 client_id 与 client_secret（在 Google Cloud Console 创建桌面应用客户端）")
	}
	redirect := cfg.String("redirect_uri")
	if redirect == "" {
		redirect = defaultRedirect
	}
	return &oauthflow.Provider{
		Name: "Google 云端硬盘", AuthURL: ep.Auth, TokenURL: ep.Token,
		ClientID: cfg.String("client_id"), ClientSecret: cfg.Raw("client_secret"),
		Scopes: []string{scopeDrive}, RedirectURI: redirect,
		// prompt=consent 保证每次都返回 refresh_token
		AuthParams: map[string][]string{"access_type": {"offline"}, "prompt": {"consent"}},
	}, nil
}

type driver struct{}

func init() { vfs.Register(driver{}) }

var (
	_ vfs.Driver        = driver{}
	_ vfs.Authenticator = driver{}
)

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{
		ID: "googledrive", Name: "Google 云端硬盘", NameEN: "Google Drive", Group: "netdisk", Network: true, Icon: "googledrive",
		Links: []string{vfs.LinkCapShare}, // 原生分享（docs/spec.md §8.5）
		Auth:  &vfs.AuthInfo{Modes: []string{modeCode}, ModeActions: map[string]string{modeCode: vfs.ModeActionAuthorize}},
		// 授权完成时查 about.user，填写邮箱。
		AccountField: "account",
		Fields: []vfs.Field{
			{Key: "client_id", Label: "客户端 ID", LabelEN: "Client ID", Type: "text", Required: true, Endpoint: true,
				Help: "在 Google Cloud Console 新建项目 → 「API 和服务」启用 Google Drive API → 「OAuth 同意屏幕」选外部并把自己加为测试用户" +
					"（或发布为正式版：测试状态下 refresh_token 7 天就会失效）→ 「凭据」创建 OAuth 客户端 ID，应用类型选「桌面应用」，" +
					"把客户端 ID 与客户端密钥填到这里。",
				HelpEN: "In Google Cloud Console enable the Drive API, configure the OAuth consent screen (publish it, or refresh tokens expire after 7 days in testing), " +
					"create an OAuth client ID of type Desktop app and paste its ID and secret."},
			{Key: "client_secret", Label: "客户端密钥", LabelEN: "Client secret", Type: "password", Required: true, Secret: true,
				Help:   "同一个 OAuth 客户端的客户端密钥，在 Google Cloud Console「凭据」里点开该客户端查看。桌面应用的密钥不算机密，但仍加密保存在本机。",
				HelpEN: "Client secret of the same OAuth client, shown in Google Cloud Console → Credentials. Stored encrypted."},
			{Key: "redirect_uri", Label: "回调地址", LabelEN: "Redirect URI", Type: "text", Default: defaultRedirect, Advanced: true,
				Help:   "授权完成后浏览器跳转的地址。桌面应用类型的客户端允许任意本机回环地址，一般不用改；跳转后的页面打不开是正常的，把地址栏复制回来即可。",
				HelpEN: "Where the browser goes after authorization. Desktop app clients accept any loopback address, so this rarely needs changing; the page not loading is expected."},
			{Key: "drive_id", Label: "共享云端硬盘 ID", LabelEN: "Shared drive ID", Type: "text", Advanced: true,
				Help:   "留空表示「我的云端硬盘」。要使用共享云端硬盘时填它的 ID（打开共享云端硬盘时地址栏 folders/ 后面那一段）。",
				HelpEN: "Empty means My Drive. To use a shared drive, enter its ID (the part after folders/ in the address bar when it is open)."},
			{Key: "root_folder_id", Label: "根文件夹 ID", LabelEN: "Root folder ID", Type: "text", Advanced: true,
				Help:   "只使用某个文件夹时填它的 ID（打开文件夹时地址栏 folders/ 后面那一段）。留空表示整个云端硬盘。",
				HelpEN: "To use only one folder, enter its ID (the part after folders/ in the address bar). Empty means the whole drive."},
			{Key: "account", Label: "Google 账户", LabelEN: "Account", Type: "text", FromAuth: true,
				Help: "授权的 Google 账户邮箱，授权后自动填写，只用于显示「已登录：<账户>」。", HelpEN: "Email of the authorized Google account, filled in after sign-in; for display only."},
			{Key: oauthflow.KeyRefreshToken, Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, FromAuth: true,
				Help: "授权后自动填写的长期令牌，加密保存，用来续期 Access Token。失效时重新登录即可。", HelpEN: "Long-lived token filled in after authorization, stored encrypted and used to renew the access token. Sign in again if it stops working."},
			{Key: oauthflow.KeyAccessToken, Label: "Access Token", LabelEN: "Access token", Type: "password", Secret: true, FromAuth: true, Advanced: true,
				Help: "授权后自动填写的短期访问令牌（约 1 小时有效），过期前自动续期。", HelpEN: "Short-lived access token (about 1 hour) filled in after authorization and renewed automatically."},
			{Key: oauthflow.KeyExpiresAt, Label: "令牌过期时间", LabelEN: "Token expiry", Type: "number", FromAuth: true, Advanced: true,
				Help: "Access Token 的过期时间（Unix 秒），自动维护。", HelpEN: "Unix time when the access token expires; maintained automatically."},
		},
	}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{NameMaxLen: 1024, MaxFileSize: 5 << 40, DirMtime: true}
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
	return oauthflow.NewCodeSession(p, deps.HTTPClient,
		"打开下面的 Google 授权页，选择账户并同意授权（未发布的应用会提示「Google 未验证此应用」，点「继续」）。"+
			"浏览器随后会跳转到一个打不开的 127.0.0.1 页面，把地址栏里的完整地址复制到这里。", finish), nil
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9_\-]{1,256}$`)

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
	driveID, rootID := cfg.String("drive_id"), cfg.String("root_folder_id")
	for _, v := range []string{driveID, rootID} {
		if v != "" && !idRe.MatchString(v) {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "ID「%s」格式不正确", v)
		}
	}
	if rootID == "" {
		rootID = "root"
		if driveID != "" {
			rootID = driveID
		}
	}
	return &Storage{hc: deps.HTTPClient, ep: ep, src: oauthflow.NewSource(p, deps.HTTPClient, tok, deps.SaveConfig),
		driveID: driveID, rootID: rootID, cache: newPathCache(), log: deps.Log, now: time.Now}, nil
}

// Storage 是一个 Google 云端硬盘存储实例。
type Storage struct {
	hc      *http.Client
	ep      endpoints
	src     *oauthflow.Source
	driveID string // 共享云端硬盘 ID（空表示我的云端硬盘）
	rootID  string
	cache   *pathCache
	log     vfs.Logger
	now     func() time.Time

	mkMu sync.Mutex // 串行化「查找或创建文件夹」，避免并发时建出同名文件夹
}

var (
	_ vfs.Storage  = (*Storage)(nil)
	_ vfs.Mover    = (*Storage)(nil)
	_ vfs.Copier   = (*Storage)(nil)
	_ vfs.Quotaer  = (*Storage)(nil)
	_ vfs.Searcher = (*Storage)(nil)
	_ vfs.Trasher  = (*Storage)(nil)
	_ vfs.Sharer   = (*Storage)(nil)
	_ vfs.Hasher   = (*Storage)(nil)
	_ vfs.Tester   = (*Storage)(nil)
)

// Close 实现 vfs.Storage。
func (s *Storage) Close() error { return nil }

// escapeQ 转义查询字符串里的值（反斜杠与单引号）。
func escapeQ(v string) string {
	return strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), `'`, `\'`)
}
