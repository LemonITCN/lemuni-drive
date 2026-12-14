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
	// 粘贴令牌方式只用粘贴的 access_token（没有 refresh_token，填了应用密钥也不能续期），不显示应用字段。
	appFields := map[string]any{"login_mode": []string{modeOpenAPI, modeOAuth}}
	oauthOnly := map[string]any{"login_mode": modeOAuth}
	return vfs.DriverInfo{
		Links:   []string{vfs.LinkCapShare}, // 原生分享（docs/spec.md §8.5）
		ID:      "pan123",
		Name:    "123 云盘",
		NameEN:  "123Pan",
		Group:   "netdisk",
		Network: true,
		Icon:    "pan123",
		Auth: &vfs.AuthInfo{Modes: []string{modeOAuth, modeToken}, ModeField: "login_mode",
			WebViewModes: []string{modeOAuth},
			ModeActions:  map[string]string{modeOAuth: vfs.ModeActionWebView, modeToken: vfs.ModeActionPasteToken, modeOpenAPI: vfs.ModeActionNone}},
		// 两种交互登录都经 fillUser 查用户信息填写昵称；开发者密钥方式不需要登录，没有「已登录」状态。
		AccountField: "nickname",
		Fields: []vfs.Field{
			{Key: "login_mode", Label: "登录方式", LabelEN: "Login method", Type: "select", Required: true, Default: modeOpenAPI, Endpoint: true,
				Options: []vfs.Option{
					{Value: modeOpenAPI, Label: "开放平台开发者密钥", LabelEN: "Open platform developer credentials"},
					{Value: modeOAuth, Label: "123 云盘官方授权页（第三方应用授权）", LabelEN: "123Pan authorization page (OAuth app)"},
					{Value: modeToken, Label: "粘贴 access_token", LabelEN: "Paste access_token"},
				},
				Help: "开放平台开发者密钥：在 123 云盘开放平台申请开发者权益后得到 client_id 与 client_secret，填好即可使用，不需要登录。" +
					"123 云盘官方授权页：需要已在开放平台登记的第三方应用（client_id、client_secret 与回调地址），点「登录」后在客户端里打开 123 云盘的授权页登录并同意授权（只有电脑与手机客户端能用）。" +
					"粘贴 access_token：在登录步骤里粘贴开放平台签发的访问令牌，令牌到期后要重新粘贴。",
				HelpEN: "Developer credentials: client_id and client_secret from the 123Pan open platform developer program; no sign-in needed. Authorization page (desktop and mobile clients only): " +
					"requires a registered third-party app (client_id, client_secret and redirect URI); sign in and approve on 123Pan's page. " +
					"Paste access_token: paste an open platform access token in the sign-in step; paste a new one when it expires."},
			{Key: "client_id", Label: "Client ID", LabelEN: "Client ID", Type: "text", Required: true, ShowIf: appFields, Endpoint: true,
				Help:   "123 云盘开放平台发给你的 client_id：开发者密钥方式是开发者权益的 client_id，官方授权页方式是登记的第三方应用的 client_id。",
				HelpEN: "client_id issued by the 123Pan open platform: your developer client_id, or that of the registered third-party app for the authorization page."},
			{Key: "client_secret", Label: "Client Secret", LabelEN: "Client Secret", Type: "password", Required: true, Secret: true, ShowIf: appFields,
				Help:   "与 client_id 一起下发的 client_secret，加密保存在本机。",
				HelpEN: "The client_secret issued together with the client_id. Stored encrypted."},
			{Key: "redirect_uri", Label: "回调地址", LabelEN: "Redirect URI", Type: "text", Required: true, ShowIf: oauthOnly, Endpoint: true,
				Help:   "第三方应用在开放平台登记的回调地址（必须是 https），授权后 123 云盘会跳到这个地址并带上授权码，客户端从地址里读出授权码。要与登记的完全一致。",
				HelpEN: "The https redirect URI registered for the third-party app. After approval 123Pan redirects there with the code, which the client reads. Must match exactly."},
			{Key: "root_folder_id", Label: "根目录 ID", LabelEN: "Root folder ID", Type: "text", Default: "0", Advanced: true,
				Help:   "只使用某个文件夹时填它的 fileId（文件夹的数字 ID，网页版打开该文件夹后可在地址栏里找到）。默认 0 表示整个网盘。",
				HelpEN: "To use only one folder, enter its fileId (the folder's numeric ID, visible in the web address bar when the folder is open). The default 0 means the whole drive."},
			{Key: "web_token", Label: "网页登录令牌（分享转存）", LabelEN: "Web sign-in token (share saving)", Type: "password", Secret: true, Advanced: true,
				Help: "可选。只用于把别人分享的 123 云盘链接转存到本账号：开放平台没有转存接口，要走网页版。" +
					"在浏览器登录 www.123pan.com 后，从开发者工具「应用 → 本地存储」里复制 authorToken 的值（或请求头 Authorization 里 Bearer 后面的部分）粘贴到这里，加密保存。" +
					"必须是与本存储同一个 123 云盘账号，否则转存时报错；令牌失效后重新复制。不填时仍可浏览分享，只是不能直接转存。",
				HelpEN: "Optional. Only used to save other people's 123Pan share links to this account, because the open platform has no save API. " +
					"Sign in at www.123pan.com in a browser and copy the authorToken value from local storage (or the Bearer value of the Authorization header); it is stored encrypted. " +
					"It must belong to the same 123Pan account as this storage. Without it shares can still be browsed but not saved directly."},
			{Key: "access_token", Label: "Access Token", LabelEN: "Access token", Type: "password", Secret: true, FromAuth: true,
				Help:   "登录后自动填写并加密保存；开发者密钥方式会自动换取与续期。粘贴令牌方式在登录步骤里粘贴。",
				HelpEN: "Filled in automatically and stored encrypted; renewed automatically with developer credentials. With paste access_token, paste it in the sign-in step."},
			{Key: "refresh_token", Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, FromAuth: true, Advanced: true,
				Help:   "官方授权页方式授权后得到的 refresh_token，用来自动续期 Access Token。",
				HelpEN: "Refresh token from the authorization page sign-in, used to renew the access token automatically."},
			{Key: "token_expiry", Label: "令牌到期时间", LabelEN: "Token expiry", Type: "text", FromAuth: true, Advanced: true,
				Help: "Access Token 的到期时间（RFC 3339），自动维护；粘贴令牌方式为空。", HelpEN: "Expiry time of the access token (RFC 3339), maintained automatically; empty for pasted tokens."},
			{Key: "uid", Label: "用户 ID", LabelEN: "User ID", Type: "text", FromAuth: true, Advanced: true,
				Help: "123 云盘账号的数字 ID，登录后自动填写。", HelpEN: "Numeric 123Pan account ID, filled in after sign-in."},
			{Key: "nickname", Label: "123 云盘账号", LabelEN: "Account", Type: "text", FromAuth: true,
				Help: "登录的 123 云盘账号昵称，登录后自动填写，只用于显示「已登录：<昵称>」。", HelpEN: "Nickname of the signed-in 123Pan account, filled in after sign-in; for display only."},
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
	ns := netdisk.New(b, netdisk.Options{Name: name, ListLimit: 100, SpoolDir: deps.SpoolDir, HTTPClient: deps.HTTPClient,
		Log: deps.Log, AccountRoot: root == "0"})
	cs, ok := ns.(*netdisk.CopyStorage)
	if !ok {
		return ns, nil
	}
	return &storage{CopyStorage: cs, hc: deps.HTTPClient, token: normalizeToken(cfg.Raw("web_token")), uid: cfg.String("uid")}, nil
}
