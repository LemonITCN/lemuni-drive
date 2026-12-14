// Package tianyi 是天翼云盘驱动（docs/drivers/tianyi.md），走天翼云盘网页版接口（cloud.189.cn）。
//
// 登录方式：
//   - web_qrcode：天翼账号统一认证（open.e.189.cn）的网页扫码登录，用天翼云盘 App 扫码确认；
//   - web_login：客户端内嵌天翼云盘官方登录页（账号密码、短信、扫码），登录后读取 Cookie；只有图形客户端能用；
//   - paste_cookie：粘贴已登录网页版的 Cookie（至少包含 COOKIE_LOGIN_USER）。
//
// 天翼云盘没有面向个人开发者开放的开放平台（2026-12 查证），所以没有开放平台方式。
// 按文件 / 目录 ID 寻址，路径解析与缓存由 netdisk 框架完成。只使用账号本身的权益，不绕过任何限速或会员限制。
package tianyi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	modeQR     = "web_qrcode"
	modeLogin  = "web_login"
	modeCookie = "paste_cookie"

	name = "天翼云盘"

	// rootID 是个人云根目录的 ID。
	rootID = "-11"

	webUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
)

// endpoints 是接口根地址，测试里替换成 httptest 服务器。
type endpoints struct {
	Web    string // cloud.189.cn
	Upload string // upload.cloud.189.cn
	Auth   string // open.e.189.cn
}

var defaultEndpoints = endpoints{
	Web:    "https://cloud.189.cn",
	Upload: "https://upload.cloud.189.cn",
	Auth:   "https://open.e.189.cn",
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
	return vfs.DriverInfo{
		Links:   []string{vfs.LinkCapShare}, // 原生分享（docs/spec.md §8.5）
		ID:      "tianyi",
		Name:    "天翼云盘",
		NameEN:  "Tianyi Cloud (189)",
		Group:   "netdisk",
		Network: true,
		Icon:    "tianyi",
		Auth: &vfs.AuthInfo{Modes: []string{modeQR, modeLogin, modeCookie}, ModeField: "login_mode", WebViewModes: []string{modeLogin},
			ModeActions: map[string]string{modeQR: vfs.ModeActionQRCode, modeLogin: vfs.ModeActionWebView, modeCookie: vfs.ModeActionPasteCookie}},
		// 三种方式最后都经 verifyCookie 查 getUserBriefInfo，填写账号（网盘返回的脱敏手机号或昵称）。
		AccountField: "account",
		Fields: []vfs.Field{
			{Key: "login_mode", Label: "登录方式", LabelEN: "Login method", Type: "select", Required: true, Default: modeQR, Endpoint: true,
				Options: []vfs.Option{
					{Value: modeQR, Label: "扫码登录", LabelEN: "Scan QR code"},
					{Value: modeLogin, Label: "天翼云盘官方登录页（账号密码 / 短信 / 扫码）", LabelEN: "Tianyi sign-in page (password / SMS / QR)"},
					{Value: modeCookie, Label: "粘贴 Cookie", LabelEN: "Paste cookie"},
				},
				Help: "扫码登录：用天翼云盘 App 扫码确认，推荐。天翼云盘官方登录页：点「登录」后在客户端里打开天翼云盘网页版的登录页面，可用账号密码、短信或扫码登录，" +
					"安全验证由你在页面里完成（只有电脑与手机客户端能用）。粘贴 Cookie：点「登录」后在弹出的步骤里粘贴从已登录网页版的浏览器里复制的整段 Cookie。",
				HelpEN: "Scan QR code: confirm with the Tianyi Cloud app (recommended). Sign-in page (desktop and mobile clients only): sign in on the official web page with password, SMS or QR. " +
					"Paste cookie: paste the whole Cookie header of a signed-in browser in the sign-in step."},
			{Key: "root_folder_id", Label: "根目录 ID", LabelEN: "Root folder ID", Type: "text", Default: rootID, Advanced: true,
				Help:   "只使用某个文件夹时填它的 ID（文件夹的数字 ID，网页版打开该文件夹后可在地址栏里找到）。默认 -11 表示整个个人云。",
				HelpEN: "To use only one folder, enter its numeric ID (visible in the web address bar when the folder is open). The default -11 means the whole personal cloud."},
			{Key: "cookie", Label: "Cookie", LabelEN: "Cookie", Type: "password", Secret: true, FromAuth: true,
				Help:   "登录后自动填写并加密保存。粘贴 Cookie 方式在登录步骤里粘贴。失效时重新登录即可。",
				HelpEN: "Filled in after sign-in and stored encrypted. With paste cookie, paste it in the sign-in step. Sign in again when it expires."},
			{Key: "account", Label: "天翼云盘账号", LabelEN: "Account", Type: "text", FromAuth: true,
				Help: "登录的天翼云盘账号（网盘返回的脱敏手机号或昵称），登录后自动填写，只用于显示「已登录：<账号>」。", HelpEN: "The signed-in Tianyi Cloud account (masked phone number or nickname as returned by the service), filled in after sign-in; for display only."},
		},
	}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{
		NameMaxLen: 255,
		// 网页版新建与改名时拒绝这些字符
		ForbiddenChars: "\\/:*?\"<>|",
	}
}

func validID(s string) bool {
	if s == "" || len(s) > 24 {
		return false
	}
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	cookie := normalizeCookie(cfg.Raw("cookie"))
	if cookie == "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "尚未登录，请先登录")
	}
	root := strings.TrimSpace(cfg.String("root_folder_id"))
	if root == "" {
		root = rootID
	}
	if !validID(root) {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "根目录 ID 必须是数字")
	}
	c := &client{ep: currentEndpoints(), hc: deps.HTTPClient, deps: deps, cookie: cookie}
	b := &backend{c: c, root: root}
	ns := netdisk.New(b, netdisk.Options{Name: name, ListLimit: 100, SpoolDir: deps.SpoolDir, HTTPClient: deps.HTTPClient,
		Log: deps.Log, AccountRoot: root == rootID})
	cs, ok := ns.(*netdisk.CopyStorage)
	if !ok {
		return ns, nil
	}
	return &storage{CopyStorage: cs, c: c}, nil
}

// noRedirect 返回不自动跟随重定向的客户端（共用原客户端的 Transport，即同一套出站防护与代理）。
func noRedirect(hc *http.Client) *http.Client {
	c := *hc
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}
