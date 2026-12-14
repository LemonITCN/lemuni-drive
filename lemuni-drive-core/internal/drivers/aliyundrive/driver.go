// Package aliyundrive 是阿里云盘驱动（docs/drivers/aliyundrive.md）。
//
// 登录方式：
//   - web_qrcode：阿里云盘网页 / App 扫码拿 refresh_token，走网页端接口（api.alipan.com），带设备会话签名；
//   - web_login：客户端内嵌阿里云盘官方登录页（账号密码、短信、扫码、第三方），登录后从页面存储里取 refresh_token，之后同 web_qrcode；
//     只有图形客户端能用（AuthInfo.WebViewModes），Web 界面与命令行看不到；
//   - paste_token：粘贴网页版的 refresh_token，校验后同 web_qrcode；
//   - openapi：阿里云盘开放平台（openapi.alipan.com），用户自己的 client_id / client_secret 扫码授权。
//
// 阿里云盘按 file_id 寻址，驱动内部维护「路径 → file_id」缓存（pathcache.go）。
// 只使用账号本身的权益，不实现任何绕过限速、风控、会员限制的功能。
package aliyundrive

import (
	"context"
	"net/http"
	"strings"
	"sync"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	modeWeb      = "web_qrcode"
	modeWebLogin = "web_login"
	modeToken    = "paste_token"
	modeOpen     = "openapi"

	driveBackup   = "backup"
	driveResource = "resource"
)

// endpoints 是各接口的根地址。测试里替换成 httptest 服务器。
type endpoints struct {
	API      string // 网页端业务接口
	Auth     string // 网页端换取令牌
	Passport string // 网页扫码登录
	Open     string // 开放平台
	// OpenQR 是开放平台扫码授权页（二维码内容的前缀，后接 sid）。
	OpenQR string
}

var defaultEndpoints = endpoints{
	API:      "https://api.alipan.com",
	Auth:     "https://auth.alipan.com",
	Passport: "https://passport.alipan.com",
	Open:     "https://openapi.alipan.com",
	OpenQR:   "https://www.alipan.com/o/oauth/authorize?sid=",
}

var (
	epMu sync.RWMutex
	eps  = defaultEndpoints
)

func currentEndpoints() endpoints {
	epMu.RLock()
	defer epMu.RUnlock()
	return eps
}

// setEndpoints 只供测试使用。
func setEndpoints(e endpoints) {
	epMu.Lock()
	eps = e
	epMu.Unlock()
}

type driver struct{}

func init() { vfs.Register(driver{}) }

var (
	_ vfs.Driver        = driver{}
	_ vfs.Authenticator = driver{}
)

func (driver) Info() vfs.DriverInfo {
	webOnly := map[string]any{"login_mode": []string{modeWeb, modeWebLogin, modeToken}}
	openOnly := map[string]any{"login_mode": modeOpen}
	return vfs.DriverInfo{
		Links:   []string{vfs.LinkCapShare}, // 原生分享（docs/spec.md §8.5）
		ID:      "aliyundrive",
		Name:    "阿里云盘",
		NameEN:  "Aliyun Drive",
		Group:   "netdisk",
		Network: true,
		Icon:    "aliyundrive",
		Auth: &vfs.AuthInfo{Modes: []string{modeWeb, modeWebLogin, modeToken, modeOpen}, ModeField: "login_mode",
			WebViewModes: []string{modeWebLogin},
			ModeActions: map[string]string{modeWeb: vfs.ModeActionQRCode, modeWebLogin: vfs.ModeActionWebView,
				modeToken: vfs.ModeActionPasteToken, modeOpen: vfs.ModeActionQRCode}},
		// 四种登录方式都会填写昵称（扫码结果、换令牌接口或开放平台用户信息接口）。
		AccountField: "nickname",
		Fields: []vfs.Field{
			{Key: "login_mode", Label: "登录方式", LabelEN: "Login method", Type: "select", Required: true, Default: modeWeb, Endpoint: true,
				Options: []vfs.Option{
					{Value: modeWeb, Label: "网页扫码登录", LabelEN: "Scan QR code (web)"},
					{Value: modeWebLogin, Label: "阿里云盘官方登录页（账号密码 / 短信 / 第三方）", LabelEN: "Aliyun Drive sign-in page (password / SMS / third party)"},
					{Value: modeToken, Label: "粘贴 refresh_token", LabelEN: "Paste refresh_token"},
					{Value: modeOpen, Label: "开放平台授权", LabelEN: "Open platform"},
				},
				Help: "网页扫码登录：用阿里云盘 App 扫码，无需申请开发者。阿里云盘官方登录页：在客户端里打开阿里云盘自己的登录页面，" +
					"可用账号密码、短信验证码、扫码或第三方账号登录，安全验证由你在页面里完成（只有电脑与手机客户端能用）。" +
					"粘贴 refresh_token：从已登录阿里云盘网页版的浏览器里复制。开放平台授权：需要在阿里云盘开放平台创建应用，填入自己的 client_id 与 client_secret 后扫码授权。",
				HelpEN: "Web: scan with the Aliyun Drive app. Sign-in page (desktop and mobile clients only): password, SMS, QR or third-party accounts. " +
					"Paste refresh_token: copy it from a browser signed in to the Aliyun Drive web app. Open platform: requires your own client_id and client_secret."},
			{Key: "client_id", Label: "Client ID", LabelEN: "Client ID", Type: "text", Required: true, ShowIf: openOnly, Endpoint: true,
				Help:   "阿里云盘开放平台（www.alipan.com/developer）里你自己创建的应用的 App ID。应用需要开通文件读写权限，回调地址不用填。",
				HelpEN: "App ID of your own app on the Aliyun Drive open platform (www.alipan.com/developer). The app needs file read / write scopes."},
			{Key: "client_secret", Label: "Client Secret", LabelEN: "Client Secret", Type: "password", Required: true, Secret: true, ShowIf: openOnly,
				Help:   "同一个开放平台应用的 App Secret，在应用详情页查看，加密保存在本机。",
				HelpEN: "App Secret of the same open platform app, shown on the app details page. Stored encrypted."},
			{Key: "drive", Label: "空间", LabelEN: "Drive", Type: "select", Default: driveBackup,
				Options: []vfs.Option{
					{Value: driveBackup, Label: "备份盘", LabelEN: "Backup drive"},
					{Value: driveResource, Label: "资源库", LabelEN: "Resource drive"},
				},
				Help: "阿里云盘一个账号有两个独立的空间：备份盘是 App「文件」页里默认的空间（手机相册、电脑备份也在这里）；" +
					"资源库是 App 里单独的「资源库」页，分享转存的文件通常在这里。两者容量共享、文件不互通，要两个都用就添加两个存储。",
				HelpEN: "An Aliyun Drive account has two separate spaces: the backup drive (the default Files tab, including photo and PC backups) " +
					"and the resource drive (the separate Resources tab, where saved shares usually go). Add two storages to use both."},
			{Key: "root_folder_id", Label: "根目录 ID", LabelEN: "Root folder ID", Type: "text", Default: "root", Advanced: true,
				Help:   "只使用空间里的某个文件夹时填它的 file_id（网页版打开该文件夹后地址栏最后那一串字母数字）。默认 root 表示整个空间。",
				HelpEN: "To use only one folder, enter its file_id (the last segment of the web app address when the folder is open). The default root means the whole drive."},
			{Key: "drive_id", Label: "Drive ID", LabelEN: "Drive ID", Type: "text", Advanced: true,
				Help:   "一般留空，由「空间」选项自动确定。只有需要指定特定 drive_id（例如相册空间）时才填，填写后忽略「空间」选项。",
				HelpEN: "Usually empty: the Drive option picks it. Only set a specific drive_id (for example the album drive); it overrides the Drive option."},
			{Key: "refresh_token", Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, FromAuth: true,
				Help:   "登录后自动填写，加密保存。选「粘贴 refresh_token」时在登录步骤里粘贴网页版的 refresh_token。令牌失效时重新登录即可。",
				HelpEN: "Filled in after sign-in. With \"Paste refresh_token\", paste the web app refresh_token in the sign-in step."},
			{Key: "user_id", Label: "用户 ID", LabelEN: "User ID", Type: "text", FromAuth: true, Advanced: true,
				Help: "阿里云盘账号的内部 ID，登录后自动填写，网页端设备会话签名要用到。", HelpEN: "Internal Aliyun Drive user ID, filled in after sign-in; used by the web device session."},
			{Key: "nickname", Label: "阿里云盘账号", LabelEN: "Account", Type: "text", FromAuth: true,
				Help: "登录的阿里云盘账号昵称，登录后自动填写，只用于显示「已登录：<昵称>」。", HelpEN: "Nickname of the signed-in account, filled in after sign-in; for display only."},
			{Key: "device_id", Label: "设备 ID", LabelEN: "Device ID", Type: "text", FromAuth: true, Advanced: true, ShowIf: webOnly,
				Help: "网页端设备会话的设备标识，首次连接时自动生成并保存。", HelpEN: "Device identifier of the web device session, generated on first connection."},
			{Key: "device_key", Label: "设备密钥", LabelEN: "Device key", Type: "password", Secret: true, FromAuth: true, Advanced: true, ShowIf: webOnly,
				Help: "网页端设备会话签名用的私钥，首次连接时自动生成。", HelpEN: "Generated automatically for the web device session."},
		},
	}
}

// partSize 是默认分片大小。
const partSize = 10 << 20

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{
		NeedHash:   []string{vfs.HashSHA1},
		NameMaxLen: 1024,
		// 2026-12-04 真实账号实测：含这些字符的文件名报 file name disable。
		ForbiddenChars: "\\?\"<>|:*",
		DirMtime:       true,
	}
}

func loginMode(cfg vfs.Config) string {
	if cfg.String("login_mode") == modeOpen {
		return modeOpen
	}
	return modeWeb
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	mode := loginMode(cfg)
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	if cfg.String("refresh_token") == "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "尚未登录，请先登录")
	}
	if mode == modeOpen {
		if err := cfg.Require("client_id", "client_secret"); err != nil {
			return nil, err
		}
	}
	drive := cfg.String("drive")
	if drive != driveResource {
		drive = driveBackup
	}
	root := cfg.String("root_folder_id")
	if root == "" {
		root = "root"
	}
	if strings.ContainsAny(root, "/\\\"") {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "根目录 ID 格式不正确")
	}
	s := &storage{
		mode:         mode,
		ep:           currentEndpoints(),
		hc:           deps.HTTPClient,
		deps:         deps,
		clientID:     cfg.String("client_id"),
		clientSecret: cfg.Raw("client_secret"),
		refreshToken: cfg.Raw("refresh_token"),
		userID:       cfg.String("user_id"),
		deviceID:     cfg.String("device_id"),
		deviceKeyHex: cfg.Raw("device_key"),
		driveSel:     drive,
		driveID:      cfg.String("drive_id"),
		rootID:       root,
		cache:        newPathCache(),
		links:        map[string]cachedLink{},
	}
	return s, nil
}

// webHeaders 是网页端请求共有的头。
func webHeaders(h http.Header) {
	h.Set("Origin", "https://www.alipan.com")
	h.Set("Referer", "https://www.alipan.com/")
	h.Set("X-Canary", "client=web,app=adrive,version=v6.4.2")
}
