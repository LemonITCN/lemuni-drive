// Package pan123 是 123 云盘驱动（docs/drivers/pan123.md），走 123 云盘开放平台（open-api.123pan.com）。
//
// 登录方式：
//   - openapi：开发者自己的 client_id / client_secret（开放平台「开发者」权益），直接换 access_token，无需交互；
//   - oauth_web：第三方应用授权。客户端内嵌 123 云盘官方授权页（账号密码、短信、扫码均由用户在页面里完成），
//     授权后跳到应用登记的回调地址，客户端读出地址里的 code 交给驱动换令牌；只有图形客户端能用；
//   - paste_token：粘贴开放平台的 access_token（可选再填 refresh_token 与应用密钥以便自动续期）。
//
// 123 云盘按 fileId 寻址，路径解析与缓存由 netdisk 框架完成。只使用账号本身的权益，遵守开放平台的 QPS 限制。
package pan123

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	modeOpenAPI = "openapi"
	modeOAuth   = "oauth_web"
	modeToken   = "paste_token"

	name = "123 云盘"
)

// endpoints 是接口根地址，测试里替换成 httptest 服务器。
type endpoints struct {
	API string // 开放平台接口
	// Authorize 是第三方应用授权页（内嵌浏览器打开）。
	Authorize string
}

var defaultEndpoints = endpoints{
	API:       "https://open-api.123pan.com",
	Authorize: "https://www.123pan.com/auth",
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
	appFields := map[string]any{"login_mode": []string{modeOpenAPI, modeOAuth, modeToken}}
	oauthOnly := map[string]any{"login_mode": modeOAuth}
	return vfs.DriverInfo{
		ID:      "pan123",
		Name:    "123 云盘",
		NameEN:  "123Pan",
		Group:   "netdisk",
		Network: true,
		Icon:    "pan123",
		Auth: &vfs.AuthInfo{Modes: []string{modeOAuth, modeToken}, ModeField: "login_mode",
			WebViewModes: []string{modeOAuth}},
		Fields: []vfs.Field{
			{Key: "login_mode", Label: "登录方式", LabelEN: "Login method", Type: "select", Required: true, Default: modeOpenAPI, Endpoint: true,
				Options: []vfs.Option{
					{Value: modeOpenAPI, Label: "开放平台开发者密钥", LabelEN: "Open platform developer credentials"},
					{Value: modeOAuth, Label: "123 云盘官方授权页（第三方应用授权）", LabelEN: "123Pan authorization page (OAuth app)"},
					{Value: modeToken, Label: "粘贴 access_token", LabelEN: "Paste access_token"},
				},
				Help: "开放平台开发者密钥：在 123 云盘开放平台申请开发者权益后得到 client_id 与 client_secret，直接使用。" +
					"官方授权页：需要已在开放平台登记的第三方应用（client_id、client_secret 与回调地址），在客户端里打开 123 云盘的授权页登录并同意授权（只有电脑与手机客户端能用）。" +
					"粘贴 access_token：粘贴开放平台签发的访问令牌。",
				HelpEN: "Developer credentials: client_id and client_secret from the 123Pan open platform. Authorization page (desktop and mobile clients only): " +
					"requires a registered third-party app (client_id, client_secret and redirect URI). Paste access_token: an open platform access token."},
			{Key: "client_id", Label: "Client ID", LabelEN: "Client ID", Type: "text", ShowIf: appFields, Endpoint: true,
				Help: "开放平台的 client_id。粘贴令牌方式可以不填（填了并同时填 refresh_token 时可自动续期）。", HelpEN: "Open platform client_id."},
			{Key: "client_secret", Label: "Client Secret", LabelEN: "Client Secret", Type: "password", Secret: true, ShowIf: appFields,
				Help: "开放平台的 client_secret，加密保存。", HelpEN: "Open platform client_secret, stored encrypted."},
			{Key: "redirect_uri", Label: "回调地址", LabelEN: "Redirect URI", Type: "text", ShowIf: oauthOnly, Endpoint: true,
				Help: "第三方应用在开放平台登记的回调地址（https），授权后 123 云盘会跳到这个地址并带上授权码。", HelpEN: "Redirect URI registered for the app (https)."},
			{Key: "root_folder_id", Label: "根目录 ID", LabelEN: "Root folder ID", Type: "text", Default: "0", Advanced: true,
				Help: "只挂载某个文件夹时填它的 fileId；默认 0 为整个网盘。", HelpEN: "fileId of the folder to use as root; default 0 (whole drive)."},
			{Key: "access_token", Label: "Access Token", LabelEN: "Access token", Type: "password", Secret: true, FromAuth: true,
				Help: "登录后自动填写并加密保存；开发者密钥方式会自动换取与续期。", HelpEN: "Filled in automatically and stored encrypted."},
			{Key: "refresh_token", Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, FromAuth: true, Advanced: true,
				Help: "第三方应用授权得到的 refresh_token，用来自动续期。", HelpEN: "OAuth refresh_token used to renew the access token."},
			{Key: "token_expiry", Label: "令牌到期时间", LabelEN: "Token expiry", Type: "text", FromAuth: true, Advanced: true},
			{Key: "uid", Label: "用户 ID", LabelEN: "User ID", Type: "text", FromAuth: true, Advanced: true},
			{Key: "nickname", Label: "昵称", LabelEN: "Nickname", Type: "text", FromAuth: true, Advanced: true},
		},
	}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{
		NameMaxLen: 255,
		// 开放平台文档：文件名不能包含 "\/:*?|><
		ForbiddenChars: "\"\\/:*?|><",
	}
}

func loginMode(cfg vfs.Config) string {
	switch m := cfg.String("login_mode"); m {
	case modeOAuth, modeToken:
		return m
	}
	return modeOpenAPI
}

func validID(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

// validRedirect 校验回调地址：必须是 https（测试里允许本机 http）。
func validRedirect(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	h := u.Hostname()
	return u.Scheme == "http" && (h == "127.0.0.1" || h == "localhost")
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	mode := loginMode(cfg)
	switch mode {
	case modeOpenAPI:
		if err := cfg.Require("client_id", "client_secret"); err != nil {
			return nil, err
		}
	case modeOAuth:
		if cfg.Raw("access_token") == "" && cfg.Raw("refresh_token") == "" {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "尚未授权，请先登录")
		}
	case modeToken:
		if cfg.Raw("access_token") == "" {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "尚未登录，请先粘贴 access_token")
		}
	}
	root := strings.TrimSpace(cfg.String("root_folder_id"))
	if root == "" {
		root = "0"
	}
	if !validID(root) {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "根目录 ID 必须是数字")
	}
	c := newClient(currentEndpoints(), deps, cfg, mode)
	b := &backend{c: c, root: root}
	return netdisk.New(b, netdisk.Options{Name: name, ListLimit: 100, SpoolDir: deps.SpoolDir, HTTPClient: deps.HTTPClient,
		Log: deps.Log, AccountRoot: root == "0"}), nil
}
