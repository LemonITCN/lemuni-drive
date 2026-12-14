// Package baidu 是百度网盘驱动（docs/drivers/baidu.md）。
//
// 登录方式：
//   - web_qrcode（默认）：百度账号网页扫码登录，保存 Cookie（BDUSS、STOKEN 等），调用网页端接口；
//     支持回收站（Trasher）与分享（Sharer）。
//   - web_login：客户端内嵌百度官方登录页（账号密码、短信、扫码、第三方），登录后取 Cookie，之后同网页模式；
//     只有图形客户端能用（AuthInfo.WebViewModes），Web 界面与命令行看不到。
//   - paste_cookie：粘贴浏览器里的 Cookie，校验后同网页模式。
//   - openapi_device：用户自己在百度网盘开放平台创建应用，设备码授权，调用开放平台接口（xpan）。
//
// 前三种都是网页模式（Cookie），和开放平台共用同一套文件逻辑（storage），差别只在 client 的地址与认证方式。
// 只使用账号本身的权益，不实现任何绕过限速、风控、会员限制的功能。
package baidu

import (
	"context"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	driverID     = "baidu"
	modeWeb      = "web_qrcode"
	modeWebLogin = "web_login"
	modeCookie   = "paste_cookie"
	modeOpenAPI  = "openapi_device"
)

// webModes 是使用网页端接口与 Cookie 的登录方式。
var webModes = []string{modeWeb, modeWebLogin, modeCookie}

type driver struct{}

func init() { vfs.Register(driver{}) }

var (
	_ vfs.Driver        = driver{}
	_ vfs.Authenticator = driver{}
)

func (driver) Info() vfs.DriverInfo {
	web := map[string]any{"login_mode": webModes}
	open := map[string]any{"login_mode": modeOpenAPI}
	return vfs.DriverInfo{
		ID: driverID, Name: "百度网盘", NameEN: "Baidu Netdisk", Group: "netdisk", Network: true, Icon: "baidu",
		Links: []string{vfs.LinkCapShare}, // 原生分享（docs/spec.md §8.5）
		Auth: &vfs.AuthInfo{Modes: []string{modeWeb, modeWebLogin, modeCookie, modeOpenAPI}, ModeField: "login_mode",
			WebViewModes: []string{modeWebLogin},
			ModeActions: map[string]string{modeWeb: vfs.ModeActionQRCode, modeWebLogin: vfs.ModeActionWebView,
				modeCookie: vfs.ModeActionPasteCookie, modeOpenAPI: vfs.ModeActionDevice}},
		// 网页三种方式经 gettemplatevariable、开放平台经 uinfo 取百度账号名（2026-12-04 用户实测扫码后账号为空，已改为统一取网盘接口的账号名）。
		AccountField: "username",
		Fields: []vfs.Field{
			{Key: "login_mode", Label: "登录方式", LabelEN: "Sign-in method", Type: "select", Default: modeWeb, Required: true,
				Options: []vfs.Option{
					{Value: modeWeb, Label: "网页扫码登录", LabelEN: "Scan QR code (web)"},
					{Value: modeWebLogin, Label: "百度官方登录页（账号密码 / 短信 / 第三方）", LabelEN: "Baidu sign-in page (password / SMS / third party)"},
					{Value: modeCookie, Label: "粘贴 Cookie", LabelEN: "Paste cookie"},
					{Value: modeOpenAPI, Label: "开放平台设备码（自己的应用）", LabelEN: "Open platform device code (own app)"},
				},
				Help: "网页扫码登录：点「登录」后用百度网盘 App 扫码确认，推荐，功能最全（含回收站、分享）。百度官方登录页：点「登录」后在客户端里打开百度自己的登录页面，" +
					"可用账号密码、短信验证码、扫码、QQ / 微信 / 微博等方式登录，安全验证由你在页面里完成（只有电脑与手机客户端能用）。" +
					"粘贴 Cookie：点「登录」后在弹出的步骤里粘贴从已登录百度网盘的浏览器里复制的 Cookie。以上三种登录后功能相同。" +
					"开放平台设备码：需要先在百度网盘开放平台创建自己的应用并填写 AppKey、SecretKey，未审核应用每小时只能调用 10 次接口，只适合试用。",
				HelpEN: "Scan QR code (recommended): confirm with the Baidu Netdisk app; supports recycle bin and sharing. Baidu sign-in page (desktop and mobile clients only): password, SMS, QR or third-party accounts. " +
					"Paste cookie: paste the cookie of a signed-in browser in the sign-in step. These three behave the same after sign-in. " +
					"Open platform device code: requires your own app on the Baidu Netdisk open platform (AppKey and SecretKey); unreviewed apps allow only 10 calls per hour."},
			{Key: "cookie", Label: "登录 Cookie", LabelEN: "Cookie", Type: "textarea", Secret: true, FromAuth: true, ShowIf: web,
				Placeholder: "BDUSS=...; STOKEN=...",
				Help: "登录后自动填写，不需要手填。选「粘贴 Cookie」时在登录步骤里粘贴：在已登录 pan.baidu.com 的浏览器里打开开发者工具，" +
					"复制请求头里的整段 Cookie（至少包含 BDUSS，分享功能还需要 pan.baidu.com 域下的 STOKEN）。Cookie 等同于账号密码，只加密保存在本机。",
				HelpEN: "Filled in after sign-in. With \"Paste cookie\", paste the whole Cookie header from a browser signed in to pan.baidu.com (at least BDUSS; STOKEN is needed for sharing)."},
			{Key: "username", Label: "百度账号", LabelEN: "Account", Type: "text", FromAuth: true,
				Help: "登录的百度账号名，登录后自动填写，只用于显示「已登录：<账号>」。", HelpEN: "Name of the signed-in Baidu account, filled in after sign-in; for display only."},
			{Key: "app_key", Label: "AppKey", LabelEN: "AppKey", Type: "text", Required: true, ShowIf: open, Endpoint: true,
				Help:   "百度网盘开放平台（pan.baidu.com/union）里你自己创建的应用的 AppKey。注意：未通过审核的应用每小时只能调用 10 次接口、最多 10 个用户，只适合试用；日常使用请提交应用审核或改用网页扫码登录。",
				HelpEN: "AppKey of your own app on the Baidu Netdisk open platform (pan.baidu.com/union). Unreviewed apps are limited to 10 API calls per hour and 10 users."},
			{Key: "secret_key", Label: "SecretKey", LabelEN: "SecretKey", Type: "password", Required: true, Secret: true, ShowIf: open,
				Help:   "同一个开放平台应用的 SecretKey，在应用详情里查看，加密保存在本机。",
				HelpEN: "SecretKey of the same open platform app, shown in the app details. Stored encrypted."},
			{Key: "access_token", Label: "Access Token", LabelEN: "Access token", Type: "password", Secret: true, FromAuth: true, Advanced: true, ShowIf: open,
				Help: "设备码授权后自动填写，30 天有效，到期前自动刷新。", HelpEN: "Filled in by device authorization; valid 30 days and refreshed automatically."},
			{Key: "refresh_token", Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, FromAuth: true, Advanced: true, ShowIf: open,
				Help: "设备码授权后自动填写，只能使用一次，刷新后自动更新。", HelpEN: "Filled in by device authorization; single use, rotated automatically."},
			{Key: "expires_at", Label: "令牌过期时间", LabelEN: "Token expiry", Type: "number", FromAuth: true, Advanced: true, ShowIf: open,
				Help: "Access Token 过期时间（Unix 秒），自动维护。", HelpEN: "Unix time when the access token expires; maintained automatically."},
			{Key: "root_path", Label: "根目录", LabelEN: "Root folder", Type: "path", Default: "/",
				Help:   "只使用网盘里的这个目录，例如 /我的资源。默认整个网盘。开放平台未审核的应用可能只能写入 /apps/<应用名>。",
				HelpEN: "Only use this folder of the netdisk, for example /Resources. Defaults to the whole drive. Unreviewed open platform apps may only write to /apps/<app name>."},
			{Key: "user_agent", Label: "下载 User-Agent", LabelEN: "Download User-Agent", Type: "text", Advanced: true,
				Help:   "下载文件时使用的 User-Agent。留空使用默认值（网页登录为 netdisk，开放平台为 pan.baidu.com）。只有百度调整校验规则导致下载失败时才需要修改。",
				HelpEN: "User-Agent used for downloads. Leave empty for the default (netdisk for web sign-in, pan.baidu.com for the open platform). Change it only if Baidu changes its checks."},
		},
	}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{
		// 百度网盘不支持空文件（开放平台文档明确不支持；网页端未验证，统一按不支持处理）。
		NoEmptyFile: true,
		// 驱动内部先暂存再计算每片 MD5，所以不需要引擎预先给出大小与哈希。
		NeedSize:       false,
		NameMaxLen:     255,
		ForbiddenChars: "\\?|\"<>:*",
		// 真实账号实测：含 emoji 的文件名报错误码 -7。
		NoSupplementaryChars: true,
		// 真实账号实测：结尾是空格报 -7，结尾是点会被百度改成别的名字。
		NoTrailingDotSpace: true,
		DirMtime:           true,
		// 单文件上限取决于账号会员等级（普通用户 4 GB），超出时由百度返回错误。
		MaxFileSize: 0,
	}
}

// StartAuth 按登录方式开始扫码 / 设备码授权。
func (driver) StartAuth(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.AuthSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "缺少网络客户端")
	}
	switch mode(cfg) {
	case modeOpenAPI:
		return startDeviceAuth(ctx, cfg, deps, defaultEndpoints)
	case modeWeb:
		return startQRAuth(ctx, deps, defaultEndpoints)
	case modeWebLogin:
		return startWebViewAuth(deps, defaultEndpoints), nil
	case modeCookie:
		return startCookieAuth(deps, defaultEndpoints), nil
	}
	return nil, vfs.Errorf("auth", "", vfs.ErrInvalidConfig, "不支持的登录方式")
}

func mode(cfg vfs.Config) string {
	m := cfg.String("login_mode")
	if m == "" {
		return modeWeb
	}
	return m
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少网络客户端")
	}
	root := "/"
	if r := cfg.String("root_path"); r != "" {
		var err error
		if root, err = vfs.CleanPath(r); err != nil {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "根目录不正确")
		}
	}
	ep := defaultEndpoints
	c := &client{ep: ep, hc: deps.HTTPClient, log: deps.Log}
	ua := cfg.String("user_agent")
	if strings.ContainsAny(ua, "\r\n") {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "User-Agent 不能包含换行")
	}
	switch mode(cfg) {
	case modeWeb, modeWebLogin, modeCookie:
		cookie := normalizeCookie(cfg.Raw("cookie"))
		if cookie == "" {
			return nil, vfs.Errorf("config", "", vfs.ErrAuthExpired, "百度网盘尚未登录，请先登录")
		}
		if !cookieHas(cookie, "BDUSS") {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "Cookie 里没有 BDUSS，请重新登录或粘贴完整的 Cookie")
		}
		c.web, c.cookie = true, cookie
		if ua == "" {
			ua = webDownloadUserAgent
		}
	case modeOpenAPI:
		if err := cfg.Require("app_key", "secret_key"); err != nil {
			return nil, err
		}
		access, refresh := cfg.Raw("access_token"), cfg.Raw("refresh_token")
		if access == "" && refresh == "" {
			return nil, vfs.Errorf("config", "", vfs.ErrAuthExpired, "百度网盘尚未授权，请先完成设备码授权")
		}
		c.tok = &tokenSource{appKey: cfg.String("app_key"), secretKey: cfg.String("secret_key"), oauthBase: ep.OAuth,
			hc: deps.HTTPClient, save: deps.SaveConfig, now: timeNow,
			access: strings.TrimSpace(access), refresh: strings.TrimSpace(refresh), expires: cfg.Int("expires_at", 0)}
		if ua == "" {
			ua = openAPIUserAgent
		}
	default:
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "不支持的登录方式")
	}
	s := &storage{c: c, root: root, deps: deps, ua: ua, ids: map[string]meta{}}
	if c.web {
		return &webStorage{s}, nil
	}
	return s, nil
}

var timeNow = time.Now
