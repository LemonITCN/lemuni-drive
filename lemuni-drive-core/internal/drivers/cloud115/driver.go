// Package cloud115 是 115 网盘驱动（docs/drivers/cloud115.md），走 115 开放平台（proapi.115.com）。
//
// 登录方式：
//   - open_qrcode：用自己在 115 开放平台登记的应用（AppID）发起设备码授权，用 115 App 扫码确认（PKCE，不需要 AppSecret）；
//   - paste_token：粘贴开放平台的 refresh_token（每次续期都会换新，驱动先保存再使用）。
//
// 没有提供网页 Cookie 方式：115 网页端的下载与上传接口要用客户端私有的加密算法签名，本项目不实现（见文档）。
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
		Auth:    &vfs.AuthInfo{Modes: []string{modeQR, modeToken}, ModeField: "login_mode"},
		Fields: []vfs.Field{
			{Key: "login_mode", Label: "登录方式", LabelEN: "Login method", Type: "select", Required: true, Default: modeQR, Endpoint: true,
				Options: []vfs.Option{
					{Value: modeQR, Label: "开放平台扫码授权", LabelEN: "Open platform QR authorization"},
					{Value: modeToken, Label: "粘贴 refresh_token", LabelEN: "Paste refresh_token"},
				},
				Help: "开放平台扫码授权：填入你在 115 开放平台登记的应用 AppID，用 115 App 扫码确认授权。" +
					"粘贴 refresh_token：粘贴通过 115 开放平台授权得到的 refresh_token（注意它每次续期都会换新，旧的会失效）。",
				HelpEN: "QR authorization: enter the AppID of your 115 open platform app and confirm with the 115 app. Paste refresh_token: a 115 open platform refresh token."},
			{Key: "app_id", Label: "AppID", LabelEN: "AppID", Type: "text", ShowIf: qrOnly, Endpoint: true,
				Help: "115 开放平台应用的 AppID（client_id）。", HelpEN: "AppID (client_id) of your 115 open platform app."},
			{Key: "root_folder_id", Label: "根目录 ID", LabelEN: "Root folder ID", Type: "text", Default: "0", Advanced: true,
				Help: "只挂载某个文件夹时填它的 cid；默认 0 为整个网盘。", HelpEN: "cid of the folder to use as root; default 0 (whole drive)."},
			{Key: "refresh_token", Label: "Refresh Token", LabelEN: "Refresh token", Type: "password", Secret: true, FromAuth: true,
				Help: "登录后自动填写并加密保存，续期后自动更新。", HelpEN: "Filled in after sign-in, stored encrypted and rotated automatically."},
			{Key: "access_token", Label: "Access Token", LabelEN: "Access token", Type: "password", Secret: true, FromAuth: true, Advanced: true},
			{Key: "token_expiry", Label: "令牌到期时间", LabelEN: "Token expiry", Type: "text", FromAuth: true, Advanced: true},
			{Key: "user_id", Label: "用户 ID", LabelEN: "User ID", Type: "text", FromAuth: true, Advanced: true},
			{Key: "user_name", Label: "用户名", LabelEN: "User name", Type: "text", FromAuth: true, Advanced: true},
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
	b := &backend{c: c, root: root}
	return netdisk.New(b, netdisk.Options{Name: name, ListLimit: 200, SpoolDir: deps.SpoolDir, HTTPClient: deps.HTTPClient,
		Log: deps.Log, AccountRoot: root == "0"}), nil
}
