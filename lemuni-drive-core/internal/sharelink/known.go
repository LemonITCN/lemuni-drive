package sharelink

import (
	"strings"
	"sync"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// knownDisk 是「已知网盘」：认得出是哪家网盘，但没有驱动注册分享能力时返回 supported=false，
// 让调用方知道「这是 XX 网盘的链接，暂不支持」，而不是「无法识别」。
type knownDisk struct {
	id, name string
	hosts    []string
	// match 额外的主机名判断（蓝奏云这种域名很多的）。
	match func(host string) bool
}

var knownDisks = []knownDisk{
	// 第一批支持的网盘（驱动注册了分享能力时由驱动接管；还没注册时按「暂不支持」返回）
	{id: "baidu", name: "百度网盘", hosts: []string{"pan.baidu.com", "yun.baidu.com", "eyun.baidu.com"}},
	{id: "aliyundrive", name: "阿里云盘", hosts: []string{".alipan.com", ".aliyundrive.com", "alipan.com", "aliyundrive.com"}},
	{id: "quark", name: "夸克网盘", hosts: []string{"pan.quark.cn", "drive.quark.cn"}},
	{id: "uc", name: "UC 网盘", hosts: []string{"drive.uc.cn", "fast.uc.cn", "yun.uc.cn"}},
	{id: "cloud115", name: "115 网盘", hosts: []string{"115.com", ".115.com", "115cdn.com", ".115cdn.com", "anxia.com", ".anxia.com"}},
	{id: "pan123", name: "123 云盘", hosts: []string{".123pan.com", "123pan.com", ".123pan.cn", "123pan.cn", ".123684.com", ".123685.com",
		".123912.com", ".123865.com", ".123592.com", ".123yunpan.com"}},
	{id: "tianyi", name: "天翼云盘", hosts: []string{"cloud.189.cn", "h5.cloud.189.cn", "m.cloud.189.cn"}},
	// 已知但暂不支持
	{id: "xunlei", name: "迅雷云盘", hosts: []string{"pan.xunlei.com"}},
	{id: "lanzou", name: "蓝奏云", hosts: []string{".woozooo.com", "woozooo.com", ".ilanzou.com", "ilanzou.com"}, match: lanzouHost},
	{id: "caiyun", name: "移动云盘", hosts: []string{"caiyun.139.com", "yun.139.com", ".caiyun.feixin.10086.cn"}},
	{id: "pikpak", name: "PikPak", hosts: []string{"mypikpak.com", ".mypikpak.com"}},
	{id: "weiyun", name: "腾讯微云", hosts: []string{"share.weiyun.com", "www.weiyun.com"}},
	{id: "wocloud", name: "联通云盘", hosts: []string{"pan.wo.cn"}},
	{id: "teambition", name: "Teambition 网盘", hosts: []string{".teambition.com", "teambition.com"}},
	{id: "onedrive", name: "OneDrive", hosts: []string{"1drv.ms", "onedrive.live.com", ".sharepoint.com"}},
	{id: "googledrive", name: "Google Drive", hosts: []string{"drive.google.com"}},
	{id: "dropbox", name: "Dropbox", hosts: []string{"dropbox.com", "www.dropbox.com", "db.tt"}},
	{id: "jianguoyun", name: "坚果云", hosts: []string{"jianguoyun.com", "www.jianguoyun.com"}},
	{id: "yunpan360", name: "360 安全云盘", hosts: []string{"yunpan.360.cn", ".yunpan.360.cn"}},
	{id: "mega", name: "MEGA", hosts: []string{"mega.nz", "mega.co.nz"}},
}

// lanzouHost 蓝奏云的分享域名是 lanzou + 一个字母（lanzoux.com、lanzoui.com、lanzouw.com ……），常带二级域名。
func lanzouHost(host string) bool {
	parts := strings.Split(host, ".")
	if len(parts) < 2 {
		return false
	}
	base := parts[len(parts)-2]
	return strings.HasPrefix(base, "lanzou") && len(base) <= 8
}

func lookupKnown(host string) (knownDisk, bool) {
	for _, k := range knownDisks {
		if vfs.HostMatches(k.hosts, host) || (k.match != nil && k.match(host)) {
			return k, true
		}
	}
	return knownDisk{}, false
}

// knownName 返回网盘的显示名（驱动注册了分享能力时用驱动给的名字）。
// knownNameEN 是英文显示名（界面英文模式用）。
func knownNameEN(id string) string {
	if p, ok := vfs.LookupShareProvider(id); ok && p.NameEN != "" {
		return p.NameEN
	}
	if n, ok := knownEN[id]; ok {
		return n
	}
	return knownName(id)
}

var knownEN = map[string]string{
	"baidu": "Baidu Netdisk", "aliyundrive": "Aliyun Drive", "quark": "Quark Drive", "uc": "UC Drive",
	"cloud115": "115 Cloud", "pan123": "123 Cloud", "tianyi": "Tianyi Cloud", "xunlei": "Xunlei Drive",
	"lanzou": "Lanzou Cloud", "caiyun": "China Mobile Cloud", "pikpak": "PikPak", "weiyun": "Tencent Weiyun",
	"wocloud": "China Unicom Cloud", "teambition": "Teambition Drive", "onedrive": "OneDrive",
	"googledrive": "Google Drive", "dropbox": "Dropbox", "jianguoyun": "Nutstore",
	ProviderShortLink: "Short link",
}

func knownName(id string) string {
	if p, ok := vfs.LookupShareProvider(id); ok && p.Name != "" {
		return p.Name
	}
	for _, k := range knownDisks {
		if k.id == id {
			return k.name
		}
	}
	return id
}

// 已知短链域名：只对这些域名跟随跳转（最多 3 跳），每一跳都必须落在已知网盘或已知短链域名上。
var (
	shortMu    sync.RWMutex
	shortHosts = []string{"t.cn", "url.cn", "w.url.cn", "dwz.cn", "suo.im", "tinyurl.com", "bit.ly", "is.gd", "s.r.sn.cn"}
)

func shortHost(host string) bool {
	shortMu.RLock()
	defer shortMu.RUnlock()
	return vfs.HostMatches(shortHosts, host)
}

// RegisterShortHost 增加一个已知短链域名（测试与将来按需扩充用）。
func RegisterShortHost(host string) {
	shortMu.Lock()
	defer shortMu.Unlock()
	host = strings.ToLower(strings.TrimSpace(host))
	for _, h := range shortHosts {
		if h == host {
			return
		}
	}
	shortHosts = append(shortHosts, host)
}

// regDomain 返回主机名的注册域（最后两段；二级后缀如 com.cn 时取最后三段）。
func regDomain(host string) string {
	parts := strings.Split(strings.TrimSuffix(host, "."), ".")
	if len(parts) <= 2 {
		return host
	}
	n := 2
	switch parts[len(parts)-2] {
	case "com", "net", "org", "gov", "edu", "co", "ac":
		if len(parts[len(parts)-1]) == 2 {
			n = 3
		}
	}
	if len(parts) < n {
		return host
	}
	return strings.Join(parts[len(parts)-n:], ".")
}

// providerAllows 判断匿名打开时驱动能访问的主机：分享链接声明的域名，或与它们同一注册域的接口域名
// （阿里云盘的分享页在 www.alipan.com，接口在 api.aliyundrive.com 一类同注册域的主机上）。
func providerAllows(p vfs.ShareProvider, host string) bool {
	host = strings.ToLower(host)
	if vfs.HostMatches(p.Hosts, host) {
		return true
	}
	rd := regDomain(host)
	for _, h := range p.Hosts {
		if regDomain(strings.TrimPrefix(h, ".")) == rd {
			return true
		}
	}
	for _, k := range knownDisks {
		if k.id != p.ID {
			continue
		}
		for _, h := range k.hosts {
			if regDomain(strings.TrimPrefix(h, ".")) == rd {
				return true
			}
		}
	}
	return false
}
