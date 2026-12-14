// Package cloud115 是 115 网盘驱动（docs/drivers/cloud115.md），走 115 开放平台（proapi.115.com）。
//
// 登录方式：
//   - open_qrcode：用自己在 115 开放平台登记的应用（AppID）发起设备码授权，用 115 App 扫码确认（PKCE，不需要 AppSecret）；
//   - paste_token：粘贴开放平台的 refresh_token（每次续期都会换新，驱动先保存再使用）。
//
// 没有提供网页 Cookie 登录方式：115 网页端的下载与上传接口要用客户端私有的加密算法签名，本项目不实现（见文档）。
// 分享（浏览、转存别人的分享，创建 / 列出 / 取消自己的分享）只有网页版接口，另用可选的 web_cookie 字段（share.go、myshare.go）。
// 按 file_id 寻址，路径解析与缓存由 netdisk 框架完成。只使用账号本身的权益，不绕过任何限速或会员限制。
package cloud115

import (
	"context"
	"strconv"
	"sync"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	modeQR    = "open_qrcode"
	modeToken = "paste_token"

	name = "115 网盘"
)

// endpoints 是接口根地址，测试里替换成 httptest 服务器。
type endpoints struct {
	API      string // 文件接口
	Passport string // 授权与令牌
	QRCode   string // 扫码状态
	// OSS 由上传凭据里的 endpoint 与 bucket 得出对象存储根地址；nil 表示 https://<bucket>.<endpoint 主机>。
	OSS func(endpoint, bucket string) string
}

var defaultEndpoints = endpoints{
	API:      "https://proapi.115.com",
	Passport: "https://passportapi.115.com",
	QRCode:   "https://qrcodeapi.115.com",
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
	qrOnly := map[string]any{"login_mode": modeQR}
	return vfs.DriverInfo{
		ID:      "cloud115",
		Name:    "115 网盘",
		NameEN:  "115 Cloud",
		Group:   "netdisk",
		Network: true,
		Icon:    "cloud115",
		// 原生分享走网页版接口，需要填写网页 Cookie；没填时分享接口返回不支持（myshare.go）。
		Links: []string{vfs.LinkCapShare},
		Auth: &vfs.AuthInfo{Modes: []string{modeQR, modeToken}, ModeField: "login_mode",
			ModeActions: map[string]string{modeQR: vfs.ModeActionQRCode, modeToken: vfs.ModeActionPasteToken}},
		// 两种方式最后都经 finishTokens 查用户信息，填写 user_name。
		AccountField: "user_name",
		Fields: []vfs.Field{
			{Key: "login_mode", Label: "登录方式", LabelEN: "Login method", Type: "select", Required: true, Default: modeQR, Endpoint: true,
				Options: []vfs.Option{
					{Value: modeQR, Label: "开放平台扫码授权", LabelEN: "Open platform QR authorization"},
					{Value: modeToken, Label: "粘贴 refresh_token", LabelEN: "Paste refresh_token"},
				},
				Help: "开放平台扫码授权：填入你在 115 开放平台（open.115.com）登记并通过审核的应用 AppID，点「登录」后用 115 App 扫码确认授权。" +
					"粘贴 refresh_token：在登录步骤里粘贴通过 115 开放平台授权得到的 refresh_token（它每次续期都会换新，粘贴后原来的随即失效）。" +
					"115 没有给个人用的免申请登录方式，两种都需要开放平台应用。",
				HelpEN: "Open platform QR authorization: enter the AppID of your approved app on open.115.com, then sign in and confirm with the 115 app. " +
					"Paste refresh_token: paste a refresh token from the 115 open platform in the sign-in step (it rotates on every renewal, so the pasted one stops working). Both need an open platform app."},
			{Key: "app_id", Label: "AppID", LabelEN: "AppID", Type: "text", Required: true, ShowIf: qrOnly, Endpoint: true,
				Help:   "115 开放平台（open.115.com）→ 应用管理里你自己的应用的 AppID（即 client_id），应用需要已通过审核。",
				HelpEN: "AppID (client_id) of your own approved app under App management on the 115 open platform (open.115.com)."},
			{Key: "root_folder_id", Label: "根目录 ID", LabelEN: "Root folder ID", Type: "text", Default: "0", Advanced: true,
				Help: "只使用某个文件夹时填它的 cid（网页版打开该文件夹，地址栏里 cid= 后面的数字）。默认 0 表示整个网盘。", HelpEN: "To use only one folder, enter its cid (the cid= value in the web address bar when the folder is open). The default 0 means the whole drive."},
			{Key: "web_cookie", Label: "网页 Cookie（分享）", LabelEN: "Web cookie (sharing)", Type: "password", Secret: true, Advanced: true,
				Help: "可选。只用于分享：打开别人分享的 115 链接并转存到本账号，以及创建、列出、取消自己的分享。115 开放平台没有分享接口，这些要走网页版。" +
					"在浏览器登录 115.com 后，从开发者工具里复制请求头 Cookie（含 UID、CID、SEID、KID）粘贴到这里，加密保存。" +
					"必须是与本存储同一个 115 账号，否则使用时报错。不填时本存储不能使用分享功能，其他功能不受影响。",
				HelpEN: "Optional. Only used for sharing: opening 115 share links and saving them to this account, and creating, listing and cancelling your own shares, because the 115 open platform has no share API. " +
					"Sign in at 115.com in a browser and paste the request Cookie header (UID, CID, SEID, KID); it is stored encrypted. " +
					"It must belong to the same 115 account as this storage. Without it this storage cannot use sharing; nothing else changes."},
			{Key: "refresh_token", Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, FromAuth: true,
				Help: "登录后自动填写并加密保存，续期后自动更新。", HelpEN: "Filled in after sign-in, stored encrypted and rotated automatically."},
			{Key: "access_token", Label: "Access Token", LabelEN: "Access token", Type: "password", Secret: true, FromAuth: true, Advanced: true,
				Help: "登录后自动填写的访问令牌（约 2 小时有效），过期前用 refresh_token 自动续期。", HelpEN: "Access token filled in after sign-in (valid about 2 hours), renewed automatically."},
			{Key: "token_expiry", Label: "令牌到期时间", LabelEN: "Token expiry", Type: "text", FromAuth: true, Advanced: true,
				Help: "Access Token 的到期时间（RFC 3339），自动维护。", HelpEN: "Expiry time of the access token (RFC 3339); maintained automatically."},
			{Key: "user_id", Label: "用户 ID", LabelEN: "User ID", Type: "text", FromAuth: true, Advanced: true,
				Help: "115 账号的数字 ID，登录后自动填写。", HelpEN: "Numeric 115 account ID, filled in after sign-in."},
			{Key: "user_name", Label: "115 账号", LabelEN: "Account", Type: "text", FromAuth: true,
				Help: "登录的 115 账号用户名，登录后自动填写，只用于显示「已登录：<账号>」。", HelpEN: "User name of the signed-in 115 account, filled in after sign-in; for display only."},
		},
	}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{
		NameMaxLen:     255,
		ForbiddenChars: "\\/:*?\"<>|",
	}
}

func validID(s string) bool {
	if s == "" || len(s) > 24 {
		return false
	}
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	if cfg.Raw("refresh_token") == "" && cfg.Raw("access_token") == "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "尚未登录，请先登录")
	}
	root := cfg.String("root_folder_id")
	if root == "" {
		root = "0"
	}
	if !validID(root) {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "根目录 ID 必须是数字")
	}
	c := newClient(currentEndpoints(), deps, cfg)
	acct := &webAcct{hc: deps.HTTPClient, cookie: normalizeCookie(cfg.Raw("web_cookie")), userID: cfg.String("user_id")}
	b := &backend{c: c, root: root, web: acct}
	ns := netdisk.New(b, netdisk.Options{Name: name, ListLimit: 200, SpoolDir: deps.SpoolDir, HTTPClient: deps.HTTPClient,
		Log: deps.Log, AccountRoot: root == "0"})
	cs, ok := ns.(*netdisk.CopyStorage)
	if !ok {
		return ns, nil
	}
	return &storage{CopyStorage: cs, acct: acct}, nil
}
