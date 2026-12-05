// Package uc 是 UC 网盘驱动（docs/drivers/uc.md）。UC 网盘与夸克网盘是同一家的网页端接口，
// 实现完全复用 internal/drivers/quark，这里只给出 UC 的接口地址、pr 参数、来源页与 User-Agent。
//
// 登录方式：内嵌官方登录页（web_login，只有图形客户端能用）与粘贴 Cookie（paste_cookie）。
// 分享链接（打开别人的分享、转存到本账号）同样复用 quark 的实现（quark/share.go）。
//
// UC 网盘没有查证到可用的网页扫码登录接口，所以不单独提供扫码方式（官方登录页里如有扫码，用户可以在页面里扫）。
package uc

import (
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Variant 返回 UC 网盘的接口参数（2026-12-04 查证，见 docs/drivers/uc.md）。
func Variant() quark.Variant {
	return quark.Variant{
		ID: "uc", Name: "UC 网盘", NameEN: "UC Drive", Icon: "uc",
		API:          "https://pc-api.uc.cn/1/clouddrive",
		PR:           "UCBrowser",
		Referer:      "https://drive.uc.cn",
		UA:           "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) uc-cloud-drive/2.5.20 Chrome/100.0.4896.160 Electron/18.3.5.4-b478491100 Safari/537.36 Channel/pckk_other_ch",
		LoginURL:     "https://drive.uc.cn/",
		CookieDomain: "uc.cn",
		CookieURLs:   []string{"https://drive.uc.cn/", "https://pc-api.uc.cn/"},
		// 分享链接形如 https://drive.uc.cn/s/<id>?public=1，接口与夸克同源（share/sharepage/*）。
		ShareBase:  "https://drive.uc.cn",
		ShareHosts: []string{"drive.uc.cn"},
	}
}

func init() {
	vfs.Register(quark.NewDriver(Variant()))
	vfs.RegisterShareProvider(quark.ShareProvider(Variant()))
}
