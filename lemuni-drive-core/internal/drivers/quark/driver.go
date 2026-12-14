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
	// ShareBase 是分享页的网页根地址（规范化分享链接用，如 https://pan.quark.cn）。
	ShareBase string
	// ShareHosts 是分享链接出现过的全部域名（vfs.ShareProvider.Hosts）。
	ShareHosts []string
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
		ShareBase:    "https://pan.quark.cn",
		// pan.quark.cn 是网页版与 App 分享出来的地址；drive.quark.cn、drive-h.quark.cn 是网盘的其他网页域名，
		// 见过同样的 /s/<pwd_id> 地址（Parse 只认 /s/ 路径，多写域名不会误判首页）。
		ShareHosts: []string{"pan.quark.cn", "drive.quark.cn", "drive-h.quark.cn"},
	}
}

// Driver 是夸克 / UC 网盘驱动。
type Driver struct{ v Variant }

// NewDriver 按接口参数创建驱动（uc 包与测试使用）。
func NewDriver(v Variant) Driver { return Driver{v: v} }

func init() {
	vfs.Register(NewDriver(Quark()))
	vfs.RegisterShareProvider(ShareProvider(Quark()))
}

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

// modeActions 是各登录方式的界面动作（docs/drivers.md §3.4）。
func modeActions(modes []string) map[string]string {
	act := map[string]string{ModeQR: vfs.ModeActionQRCode, ModeLogin: vfs.ModeActionWebView, ModeCookie: vfs.ModeActionPasteCookie}
	out := map[string]string{}
	for _, m := range modes {
		out[m] = act[m]
	}
	return out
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
	help := v.Name + "官方登录页：点「登录」后在客户端里打开" + v.Name + "网页版的登录页面，用页面提供的方式登录，安全验证由你在页面里完成（只有电脑与手机客户端能用）。" +
		"粘贴 Cookie：点「登录」后在弹出的步骤里粘贴从已登录网页版的浏览器里复制的整段 Cookie。"
	helpEN := "Sign-in page (desktop and mobile clients only) opens the official " + v.NameEN + " web sign-in page; complete any verification there. " +
		"Paste cookie: paste the whole Cookie header copied from a browser signed in to the web app, in the sign-in step."
	if v.QR {
		help = "扫码登录：用" + v.Name + " App 扫码确认，推荐。" + help
		helpEN = "Scan QR code: confirm with the " + v.NameEN + " app (recommended). " + helpEN
	}
	def := ModeCookie
	if v.QR {
		def = ModeQR
	}
	fields := []vfs.Field{
		{Key: "login_mode", Label: "登录方式", LabelEN: "Login method", Type: "select", Required: true, Default: def, Endpoint: true,
			Options: opts, Help: help, HelpEN: helpEN},
		{Key: "root_folder_id", Label: "根目录 ID", LabelEN: "Root folder ID", Type: "text", Default: "0", Advanced: true,
			Help:   "只使用某个文件夹时填它的 fid（文件夹的内部 ID，网页版打开该文件夹后可在地址栏里找到）。默认 0 表示整个网盘。",
			HelpEN: "To use only one folder, enter its fid (the folder's internal ID, visible in the web address bar when the folder is open). The default 0 means the whole drive."},
		{Key: "cookie", Label: "Cookie", LabelEN: "Cookie", Type: "password", Secret: true, FromAuth: true,
			Help:   "登录后自动填写并加密保存；网盘会定期刷新其中的会话字段，驱动会自动保存新值。粘贴 Cookie 方式在登录步骤里粘贴。失效时重新登录即可。",
			HelpEN: "Filled in after sign-in and stored encrypted; session fields are refreshed and saved automatically. With paste cookie, paste it in the sign-in step."},
	}
	info := vfs.DriverInfo{
		ID: v.ID, Name: v.Name, NameEN: v.NameEN, Group: "netdisk", Network: true, Icon: v.Icon,
		Links: []string{vfs.LinkCapShare}, // 原生分享（docs/spec.md §8.5）
		Auth: &vfs.AuthInfo{Modes: d.modes(), ModeField: "login_mode", WebViewModes: []string{ModeLogin},
			ModeActions: modeActions(d.modes())},
		Fields: fields,
	}
	// 只有有账号信息接口（Pan）的网盘才能取到昵称（夸克）；UC 网盘没有查证到这个接口，不留永远为空的账号字段。
	if v.Pan != "" {
		info.Fields = append(info.Fields, vfs.Field{Key: "nickname", Label: v.Name + "账号", LabelEN: "Account", Type: "text", FromAuth: true,
			Help:   "登录的" + v.Name + "账号昵称，登录后自动填写，只用于显示「已登录：<昵称>」。",
			HelpEN: "Nickname of the signed-in " + v.NameEN + " account, filled in after sign-in; for display only."})
		info.AccountField = "nickname"
	}
	return info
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
	st := netdisk.New(b, netdisk.Options{Name: d.v.Name, ListLimit: 100, SpoolDir: deps.SpoolDir, HTTPClient: deps.HTTPClient,
		Log: deps.Log, AccountRoot: root == "0"})
	if ns, ok := st.(*netdisk.Storage); ok {
		// 在框架存储外面加上分享链接的打开与转存（share.go）
		return &Storage{Storage: ns, c: c}, nil
	}
	return st, nil
}

// webHeaders 设置网页端请求共有的头。
func (v Variant) webHeaders(h http.Header) {
	h.Set("User-Agent", v.UA)
	h.Set("Referer", v.Referer+"/")
	h.Set("Origin", v.Referer)
	h.Set("Accept", "application/json, text/plain, */*")
}
