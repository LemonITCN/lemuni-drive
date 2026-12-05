// Package sharelink 是分享链接的引擎部分（docs/spec.md §8.4）：从任意文本里识别别人分享的网盘链接、
// 以合适的身份打开分享（会话缓存）、分页 / 递归浏览、为转存任务准备条目，以及权限、限速与审计。
//
// 驱动只负责「认识自己的链接」（vfs.RegisterShareProvider）与「打开 / 列出 / 转存」（vfs.ShareOpener、
// vfs.ShareSaver）；选身份、缓存、递归、截断续读、跨网盘中转（在 internal/transfer 的 share_save 任务里）都在这里统一做，
// 各驱动不用重复实现。
//
// 安全约定：提取码与网盘返回的分享令牌只在内存里（会话缓存），不进日志、不进审计、不落盘
// （转存任务需要重启后续跑时由 internal/transfer 加密保存，见 spec §12.3）。分享里的文件名、标题是外部数据，
// 对外返回前去掉控制字符。
package sharelink

import (
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 上限。
const (
	// MaxTextLen 是一次识别的文本上限（字节），超出部分忽略。
	MaxTextLen = 64 << 10
	// MaxLinks 是一段文本里最多识别的链接数。
	MaxLinks = 50
	// passwordWindow 是链接之后找提取码的范围（字符数）。
	passwordWindow = 60
)

// ProviderShortLink 是短链接（打开时才跟随跳转解析出真正的网盘）的 provider 值。
const ProviderShortLink = "short_link"

// Link 是从文本里识别出的一个链接（POST /shares/parse 的 links 元素）。
type Link struct {
	// Provider 是网盘驱动 ID（未注册分享能力的网盘为「已知网盘表」里的标识；短链接为 short_link）。
	Provider       string `json:"provider"`
	ProviderName   string `json:"provider_name"`
	ProviderNameEN string `json:"provider_name_en"`
	// Supported 表示能打开（驱动已注册分享能力，或是可以跟随的短链接）。
	Supported bool `json:"supported"`
	// URL 是规范化后的地址（不含提取码）。
	URL string `json:"url"`
	// ID 是分享 ID（短链接与不支持的网盘为空）。
	ID string `json:"id,omitempty"`
	// HasPassword 表示识别到了提取码（地址参数或附近文字）；提取码本身不返回。
	HasPassword bool   `json:"has_password"`
	SubPath     string `json:"sub_path,omitempty"`

	ref   vfs.ShareRef // 含提取码，只在内核里用
	short bool
	raw   *url.URL // 短链接的原始地址
}

// Ref 返回驱动解析出的分享引用（含提取码）。只给 internal/transfer 等内核模块用，不得写进日志或返回给调用方。
func (l Link) Ref() vfs.ShareRef { return l.ref }

// Short 表示这是需要联网跟随的短链接。
func (l Link) Short() bool { return l.short }

// withPassword 返回换了提取码的副本（调用方显式给的提取码最优先）。
func (l Link) withPassword(pwd string) Link {
	if pwd == "" {
		return l
	}
	l.ref.Password = pwd
	l.HasPassword = true
	return l
}

// urlRe 找地址：可带 http(s)://，主机名 + 可选端口 + 可选路径。路径只取地址里合法的 ASCII 字符，
// 这样「https://pan.baidu.com/s/1abc，提取码：xxxx」里的中文标点与说明不会被吞进地址。
var urlRe = regexp.MustCompile(`(?i)(?:https?://)?(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{1,23}(?::[0-9]{1,5})?(?:[/?#][A-Za-z0-9\-._~:/?#\[\]@!$&'()*+,;=%]*)?`)

// pwdRe 找提取码：关键字后的 4–8 位字母数字。
var pwdRe = regexp.MustCompile(`(?i)(?:提取码|访问码|密码|提取|code|pwd)\s*(?:[:：=]|是|为)?\s*([A-Za-z0-9]{4,8})(?:[^A-Za-z0-9]|$)`)

// Parse 从文本里识别全部分享链接（不联网）。顺序与在文本里出现的顺序一致。
func Parse(text string) []Link {
	if len(text) > MaxTextLen {
		text = text[:MaxTextLen]
		for !utf8.ValidString(text) && len(text) > 0 {
			text = text[:len(text)-1]
		}
	}
	locs := urlRe.FindAllStringIndex(text, -1)
	out := []Link{}
	for i, lc := range locs {
		if len(out) >= MaxLinks {
			break
		}
		start, end := lc[0], lc[1]
		// 跳过邮箱地址里的域名与紧跟在字母数字后面的片段（如 abc.pan.baidu.com 的一部分不会出现，因为正则贪婪匹配整段主机名）
		if start > 0 && (text[start-1] == '@' || isASCIIAlnum(text[start-1])) {
			continue
		}
		raw := strings.TrimRight(text[start:end], ".,;:!?)]}'")
		if raw == "" {
			continue
		}
		next := len(text)
		if i+1 < len(locs) {
			next = locs[i+1][0]
		}
		tail := text[start+len(raw) : next]
		l, ok := classify(raw, nearbyPassword(tail))
		if !ok {
			continue
		}
		out = append(out, l)
	}
	return dedupe(out)
}

func isASCIIAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// nearbyPassword 在链接后 60 个字符内找「提取码：xxxx」一类的写法。
func nearbyPassword(tail string) string {
	n := 0
	for i := range tail {
		if n == passwordWindow {
			tail = tail[:i]
			break
		}
		n++
	}
	m := pwdRe.FindStringSubmatch(tail)
	if m == nil {
		return ""
	}
	return m[1]
}

// classify 把一个地址交给匹配的驱动解析；没有驱动认识时查已知网盘表与短链表。
func classify(raw, pwd string) (Link, bool) {
	s := raw
	if !strings.Contains(strings.ToLower(s[:min(len(s), 8)]), "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return Link{}, false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	u.Host = strings.ToLower(u.Host)
	hasScheme := s == raw
	for _, p := range vfs.ShareProviders() {
		if !vfs.HostMatches(p.Hosts, host) {
			continue
		}
		ref, ok := p.Parse(u, pwd)
		if !ok {
			return Link{}, false
		}
		ref.Provider = p.ID
		ref.URL = stripSecrets(ref.URL)
		if ref.URL == "" {
			ref.URL = stripSecrets(u.String())
		}
		return Link{Provider: p.ID, ProviderName: p.Name, ProviderNameEN: knownNameEN(p.ID), Supported: true, URL: ref.URL, ID: ref.ID,
			HasPassword: ref.Password != "", SubPath: ref.SubPath, ref: ref}, true
	}
	if k, ok := lookupKnown(host); ok {
		if strings.Trim(u.EscapedPath(), "/") == "" && u.RawQuery == "" {
			return Link{}, false // 网盘首页，不是分享链接
		}
		return Link{Provider: k.id, ProviderName: k.name, ProviderNameEN: knownNameEN(k.id), Supported: false, URL: stripSecrets(u.String()), HasPassword: pwd != ""}, true
	}
	if shortHost(host) {
		if strings.Trim(u.EscapedPath(), "/") == "" {
			return Link{}, false
		}
		if !hasScheme {
			u.Scheme = "https"
		}
		return Link{Provider: ProviderShortLink, ProviderName: "短链接", ProviderNameEN: "Short link", Supported: true, URL: u.String(),
			HasPassword: pwd != "", short: true, raw: u, ref: vfs.ShareRef{Password: pwd}}, true
	}
	return Link{}, false
}

// secretParams 是地址里常见的提取码参数（驱动的规范化地址理应已去掉，这里兜底）。
var secretParams = []string{"pwd", "password", "passcode", "pw", "pass", "code", "access_code", "accesscode", "sharepwd"}

// stripSecrets 去掉地址里的提取码参数与用户名口令。
func stripSecrets(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	u.User = nil
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			for _, sp := range secretParams {
				if strings.EqualFold(k, sp) {
					q.Del(k)
				}
			}
		}
		u.RawQuery = q.Encode()
	}
	return u.String()
}

// dedupe 去掉重复的链接（同一网盘同一分享 ID 同一子目录只留第一个；后面的若带提取码而前面的没有，把提取码补给前面的）。
func dedupe(in []Link) []Link {
	out := make([]Link, 0, len(in))
	idx := map[string]int{}
	for _, l := range in {
		key := l.Provider + "\x00" + l.ID + "\x00" + l.SubPath
		if l.ID == "" {
			key = l.Provider + "\x00" + l.URL
		}
		if j, ok := idx[key]; ok {
			if !out[j].HasPassword && l.HasPassword {
				out[j].HasPassword, out[j].ref.Password = true, l.ref.Password
			}
			continue
		}
		idx[key] = len(out)
		out = append(out, l)
	}
	return out
}
