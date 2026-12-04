// Package baidu 是百度网盘驱动（docs/drivers/baidu.md）。
//
// 两种登录方式：
//   - web_qrcode（默认）：百度账号网页扫码登录，保存 Cookie（BDUSS、STOKEN 等），调用网页端接口；
//     支持回收站（Trasher）与分享（Sharer）。
//   - openapi_device：用户自己在百度网盘开放平台创建应用，设备码授权，调用开放平台接口（xpan）。
//
// 两种方式共用同一套文件逻辑（storage），差别只在 client 的地址与认证方式。
// 只使用账号本身的权益，不实现任何绕过限速、风控、会员限制的功能。
package baidu

import (
	"context"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	driverID    = "baidu"
	modeWeb     = "web_qrcode"
	modeOpenAPI = "openapi_device"
)

type driver struct{}

func init() { vfs.Register(driver{}) }

var (
	_ vfs.Driver        = driver{}
	_ vfs.Authenticator = driver{}
)

func (driver) Info() vfs.DriverInfo {
	web := map[string]any{"login_mode": modeWeb}
	open := map[string]any{"login_mode": modeOpenAPI}
	return vfs.DriverInfo{
		ID: driverID, Name: "百度网盘", NameEN: "Baidu Netdisk", Group: "netdisk", Network: true, Icon: "baidu",
		Auth: &vfs.AuthInfo{Modes: []string{modeWeb, modeOpenAPI}, ModeField: "login_mode"},
		Fields: []vfs.Field{
			{Key: "login_mode", Label: "登录方式", LabelEN: "Sign-in method", Type: "select", Default: modeWeb, Required: true,
				Options: []vfs.Option{
					{Value: modeWeb, Label: "网页扫码登录", LabelEN: "Scan QR code (web)"},
					{Value: modeOpenAPI, Label: "开放平台设备码（自己的应用）", LabelEN: "Open platform device code (own app)"},
				},
				Help:   "网页扫码登录：用百度网盘 App 扫码，功能最全（含回收站、分享）。开放平台：需要先在百度网盘开放平台创建自己的应用，接口稳定但未审核应用有严格的调用次数限制。",
				HelpEN: "QR login uses the web endpoints and supports recycle bin and sharing. Open platform requires your own app registered on the Baidu Netdisk open platform."},
			{Key: "cookie", Label: "登录 Cookie", LabelEN: "Cookie", Type: "textarea", Secret: true, FromAuth: true, ShowIf: web,
				Help:   "扫码登录后自动填写。也可以从已登录百度网盘的浏览器里复制 Cookie 粘贴进来（至少包含 BDUSS，分享功能还需要 STOKEN）。Cookie 等同于账号密码，只加密保存在本机。",
				HelpEN: "Filled in by QR login. You may also paste a browser cookie containing at least BDUSS (STOKEN is needed for sharing)."},
			{Key: "username", Label: "百度账号", LabelEN: "Account", Type: "text", FromAuth: true, ShowIf: web,
				Help: "扫码登录后自动填写，仅用于显示。", HelpEN: "Filled in by QR login, for display only."},
			{Key: "app_key", Label: "AppKey", LabelEN: "AppKey", Type: "text", ShowIf: open, Endpoint: true,
				Help:   "百度网盘开放平台（pan.baidu.com/union）里你自己创建的应用的 AppKey。注意：未通过审核的应用每小时只能调用 10 次接口、最多 10 个用户，只适合试用；日常使用请提交应用审核或改用网页扫码登录。",
				HelpEN: "AppKey of your own app on the Baidu Netdisk open platform. Unreviewed apps are limited to 10 API calls per hour."},
			{Key: "secret_key", Label: "SecretKey", LabelEN: "SecretKey", Type: "password", Secret: true, ShowIf: open,
				Help: "开放平台应用的 SecretKey。未审核的应用每小时只能调用 10 次接口。", HelpEN: "SecretKey of your open platform app."},
			{Key: "access_token", Label: "Access Token", LabelEN: "Access token", Type: "password", Secret: true, FromAuth: true, Advanced: true, ShowIf: open,
				Help: "设备码授权后自动填写，30 天有效，到期前自动刷新。", HelpEN: "Filled in by device authorization; refreshed automatically."},
			{Key: "refresh_token", Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, FromAuth: true, Advanced: true, ShowIf: open,
				Help: "设备码授权后自动填写，只能使用一次，刷新后自动更新。", HelpEN: "Filled in by device authorization; single use, rotated automatically."},
			{Key: "expires_at", Label: "令牌过期时间", LabelEN: "Token expiry", Type: "number", FromAuth: true, Advanced: true, ShowIf: open,
				Help: "Access Token 过期时间（Unix 秒），自动维护。", HelpEN: "Unix time when the access token expires; maintained automatically."},
			{Key: "root_path", Label: "根目录", LabelEN: "Root folder", Type: "path", Default: "/",
				Help:   "只使用网盘里的这个目录，例如 /我的资源。默认整个网盘。开放平台未审核的应用可能只能写入 /apps/<应用名>。",
				HelpEN: "Only use this folder of the netdisk. Defaults to the whole drive."},
			{Key: "user_agent", Label: "下载 User-Agent", LabelEN: "Download User-Agent", Type: "text", Advanced: true,
				Help:   "下载文件时使用的 User-Agent。留空使用默认值（网页登录为 netdisk，开放平台为 pan.baidu.com）。只有百度调整校验规则导致下载失败时才需要修改。",
				HelpEN: "User-Agent for downloads. Leave empty for the default."},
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
	case modeWeb:
		cookie := normalizeCookie(cfg.Raw("cookie"))
		if cookie == "" {
			return nil, vfs.Errorf("config", "", vfs.ErrAuthExpired, "百度网盘尚未登录，请先扫码登录")
		}
		if !cookieHas(cookie, "BDUSS") {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "Cookie 里没有 BDUSS，请重新扫码登录或粘贴完整的 Cookie")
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
