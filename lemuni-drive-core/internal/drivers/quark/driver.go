// Package quark 是夸克网盘驱动（docs/drivers/quark.md），同时提供 UC 网盘（internal/drivers/uc）共用的实现：
// 两者是同一家的网页端接口，只有接口地址、pr 参数、来源页与 User-Agent 不同（Variant）。
//
// 登录方式：
//   - web_qrcode：夸克 App 扫码（只有夸克有，UC 网盘没有查证到可用的扫码接口）；
//   - web_login：客户端内嵌官方网页版登录页（扫码、手机验证码等），登录后读取 Cookie；只有图形客户端能用；
//   - paste_cookie：粘贴已登录网页版的 Cookie。
//
// 按 fid 寻址，路径解析与缓存由 netdisk 框架完成。只使用账号本身的权益：不做多线程加速下载、不绕过限速与会员限制；
// 网页端的下载地址需要带 Cookie，所以不提供直链（Link 返回不支持）。
package quark

import (
	"context"
	"net/http"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	ModeQR     = "web_qrcode"
	ModeLogin  = "web_login"
	ModeCookie = "paste_cookie"
)

// Variant 描述夸克 / UC 两种网盘的差异。地址字段在测试里替换成 httptest 服务器。
type Variant struct {
	ID     string
	Name   string
	NameEN string
	Icon   string
	// API 是网页端业务接口根地址（含 /1/clouddrive）。
	API string
	// PR 是每个请求都带的 pr 参数。
	PR string
	// Referer 是网页版地址（请求头 Referer / Origin）。
	Referer string
	UA      string
	// LoginURL 是内嵌登录页地址。
	LoginURL string
	// CookieDomain 是登录 Cookie 所在的主域名。
	CookieDomain string
	// CookieURLs 是只能按地址读 Cookie 的平台要读的地址。
	CookieURLs []string
	// QR 为 true 表示支持扫码登录（UOP 与 Pan 必填）。
	QR bool
	// UOP 是扫码登录接口根地址；Pan 是用 service_ticket 换 Cookie 的网页版根地址。
	UOP string
	Pan string
	// QRClientID 是扫码登录的 client_id（网页版公开常量）。
	QRClientID string
	// OSSHost 由 bucket 与接口给出的上传地址得出分片上传的根地址；nil 表示 https://<bucket>.<上传地址主机>。
	OSSHost func(bucket, uploadURL string) string
}

// Quark 返回夸克网盘的接口参数（2026-12-04 查证）。
func Quark() Variant {
	return Variant{
		ID: "quark", Name: "夸克网盘", NameEN: "Quark Drive", Icon: "quark",
		API:          "https://drive-pc.quark.cn/1/clouddrive",
		PR:           "ucpro",
		Referer:      "https://pan.quark.cn",
		UA:           "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) quark-cloud-drive/2.5.20 Chrome/100.0.4896.160 Electron/18.3.5.4-b478491100 Safari/537.36 Channel/pckk_other_ch",
		LoginURL:     "https://pan.quark.cn/",
		CookieDomain: "quark.cn",
		CookieURLs:   []string{"https://pan.quark.cn/", "https://drive-pc.quark.cn/"},
		QR:           true,
		UOP:          "https://uop.quark.cn",
		Pan:          "https://pan.quark.cn",
		QRClientID:   "532",
	}
}

// Driver 是夸克 / UC 网盘驱动。
type Driver struct{ v Variant }

// NewDriver 按接口参数创建驱动（uc 包与测试使用）。
func NewDriver(v Variant) Driver { return Driver{v: v} }

func init() { vfs.Register(NewDriver(Quark())) }

var (
	_ vfs.Driver        = Driver{}
	_ vfs.Authenticator = Driver{}
)

func (d Driver) modes() []string {
	if d.v.QR {
		return []string{ModeQR, ModeLogin, ModeCookie}
	}
	return []string{ModeLogin, ModeCookie}
}

func (d Driver) Info() vfs.DriverInfo {
	v := d.v
	opts := []vfs.Option{}
	if v.QR {
		opts = append(opts, vfs.Option{Value: ModeQR, Label: "扫码登录", LabelEN: "Scan QR code"})
	}
	opts = append(opts,
		vfs.Option{Value: ModeLogin, Label: v.Name + "官方登录页", LabelEN: v.NameEN + " sign-in page"},
		vfs.Option{Value: ModeCookie, Label: "粘贴 Cookie", LabelEN: "Paste cookie"})
	help := v.Name + "官方登录页：在客户端里打开" + v.Name + "网页版的登录页面，用页面提供的方式登录，安全验证由你在页面里完成（只有电脑与手机客户端能用）。" +
		"粘贴 Cookie：从已登录网页版的浏览器里复制整段 Cookie。"
	if v.QR {
		help = "扫码登录：用" + v.Name + " App 扫码确认。" + help
	}
	def := ModeCookie
	if v.QR {
		def = ModeQR
	}
	return vfs.DriverInfo{
		ID: v.ID, Name: v.Name, NameEN: v.NameEN, Group: "netdisk", Network: true, Icon: v.Icon,
		Auth: &vfs.AuthInfo{Modes: d.modes(), ModeField: "login_mode", WebViewModes: []string{ModeLogin}},
		Fields: []vfs.Field{
			{Key: "login_mode", Label: "登录方式", LabelEN: "Login method", Type: "select", Required: true, Default: def, Endpoint: true,
				Options: opts, Help: help,
				HelpEN: "Sign-in page (desktop and mobile clients only) opens the official web sign-in page. Paste cookie: copy the whole Cookie header from a signed-in browser."},
			{Key: "root_folder_id", Label: "根目录 ID", LabelEN: "Root folder ID", Type: "text", Default: "0", Advanced: true,
				Help: "只挂载某个文件夹时填它的 fid；默认 0 为整个网盘。", HelpEN: "fid of the folder to use as root; default 0 (whole drive)."},
			{Key: "cookie", Label: "Cookie", LabelEN: "Cookie", Type: "password", Secret: true, FromAuth: true,
				Help:   "登录后自动填写并加密保存；网盘会定期刷新其中的会话字段，驱动会自动保存新值。失效时重新登录即可。",
				HelpEN: "Filled in after sign-in and stored encrypted; refreshed automatically."},
			{Key: "nickname", Label: "昵称", LabelEN: "Nickname", Type: "text", FromAuth: true, Advanced: true},
		},
	}
}

func (d Driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{
		NameMaxLen: 255,
		// 网页版新建与改名时拒绝这些字符（与 Windows 一致）
		ForbiddenChars: "\\/:*?\"<>|",
	}
}

func validFid(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

func (d Driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	cookie := cfg.Raw("cookie")
	if strings.TrimSpace(cookie) == "" {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "尚未登录，请先登录")
	}
	root := cfg.String("root_folder_id")
	if root == "" {
		root = "0"
	}
	if !validFid(root) {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "根目录 ID 格式不正确")
	}
	c := &client{v: d.v, hc: deps.HTTPClient, deps: deps, cookie: normalizeCookie(cookie)}
	b := &backend{c: c, root: root}
	return netdisk.New(b, netdisk.Options{Name: d.v.Name, ListLimit: 100, SpoolDir: deps.SpoolDir, HTTPClient: deps.HTTPClient,
		Log: deps.Log, AccountRoot: root == "0"}), nil
}

// webHeaders 设置网页端请求共有的头。
func (v Variant) webHeaders(h http.Header) {
	h.Set("User-Agent", v.UA)
	h.Set("Referer", v.Referer+"/")
	h.Set("Origin", v.Referer)
	h.Set("Accept", "application/json, text/plain, */*")
}
