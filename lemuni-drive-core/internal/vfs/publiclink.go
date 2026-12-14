package vfs

import (
	"context"
	"time"
)

// 访问链接（docs/spec.md §8.5）：对象存储生成给别人用的地址，仿 COSBrowser——
// 公共读对象给不带签名的永久地址，可以在桶绑定的各个域名之间切换；任何对象都能生成带有效期的签名地址。
// 与 Linker 的区别：Linker 是内核自己下载 / 预览用的短时直链；PublicLinker 的地址是要交给别人的，
// 可以长期有效、可以换域名，生成时要求写权限并记审计。

// 访问域名的类别（LinkDomain.Kind）。界面按类别显示名称（默认域名、全球加速域名、自定义源站域名、
// 静态网站域名、CDN 加速域名、手填域名）。
const (
	LinkDomainDefault      = "default"       // 存储的默认域名（源站）
	LinkDomainAccelerate   = "accelerate"    // 全球加速 / 传输加速
	LinkDomainCustomOrigin = "custom_origin" // 桶上绑定的自定义源站域名（COS 自定义源站域名、OSS CNAME）
	LinkDomainWebsite      = "website"       // 静态网站域名（只能给不带签名的地址）
	LinkDomainCDN          = "cdn"           // CDN 加速域名（只能给不带签名的地址：CDN 鉴权密钥拿不到）
	LinkDomainManual       = "manual"        // 用户在存储设置「对外访问域名」里手填的域名
)

// LinkDomain 是一个可用来拼访问地址的域名。
type LinkDomain struct {
	// Host 是主机名（可带 :端口），不含协议与路径；同一个存储里唯一，生成地址时用它指定域名。
	Host string `json:"host"`
	// Scheme 是 https 或 http。
	Scheme string `json:"scheme"`
	// Kind 见上面的常量。
	Kind string `json:"kind"`
	// Signable 表示这个域名上能生成带签名的地址（签名不绑定主机的后端，或就是签名所用的主机）。
	Signable bool `json:"signable"`
	// Default 标记默认选中的域名（每个存储恰好一个，通常是默认域名）。
	Default bool `json:"default,omitempty"`
	// Note 是补充说明（中文，界面放进「i」气泡），如「CDN 域名只能生成公开地址」。可为空。
	Note   string `json:"note,omitempty"`
	NoteEN string `json:"note_en,omitempty"`
}

// PublicLinkInfo 是某个文件（或目录，用于批量导出）生成访问链接前要展示的信息。
type PublicLinkInfo struct {
	// Public 表示匿名能否读取：true 公共读、false 私有读、nil 无法判断（没有查询权限或后端不支持）。
	// 对象 ACL 优先，其次桶 ACL / 桶策略；目录按桶判断。经 CDN / 自定义域名访问时以桶权限为准（COS 文档），
	// 这一点由驱动写进 Warnings。
	Public *bool `json:"public"`
	// PublicSource 说明 Public 是怎么判断出来的：object_acl / bucket_acl / bucket_policy / container_access，空表示未知。
	PublicSource string `json:"public_source,omitempty"`
	// Domains 至少一项（默认域名）。
	Domains []LinkDomain `json:"domains"`
	// MaxExpires 是签名地址的最长有效期；0 表示不限（COS、OSS 原生签名）。
	MaxExpires time.Duration `json:"-"`
	// Warnings 是查询域名或权限时遇到的、不影响生成地址的问题（如「密钥没有 CDN 读权限，未列出 CDN 加速域名」）。中英文各一份。
	Warnings   []string `json:"warnings,omitempty"`
	WarningsEN []string `json:"warnings_en,omitempty"`
}

// PublicLinkOptions 是生成访问链接的选项。
type PublicLinkOptions struct {
	// Domain 是 LinkDomain.Host；空表示默认域名。不在 PublicLinkInfo.Domains 里的主机报 ErrInvalidArgument。
	Domain string
	// Signed 生成带签名的地址；为 false 时生成不带签名的地址（对象不是公共读时别人打不开，由调用方提示）。
	Signed bool
	// Expires 是签名地址的有效期（Signed 时必填，>0；超过 MaxExpires 报 ErrInvalidArgument）。
	Expires time.Duration
	// Download 让下载方按附件下载（签名地址里带 response-content-disposition；不带签名的地址忽略）。
	Download bool
	// Filename 是附件文件名（默认取对象名）。
	Filename string
}

// PublicLink 是生成的访问链接。
type PublicLink struct {
	URL     string    `json:"url"`
	Domain  string    `json:"domain"`
	Signed  bool      `json:"signed"`
	Expires time.Time `json:"expires,omitempty"` // 不带签名时为零值
}

// PublicLinker 由能生成访问链接的存储实现（对象存储：cos、cos_account、oss、oss_account、s3、s3_account、azureblob）。
// p 是存储内路径。PublicLinkInfo 的 p 可以是文件或目录；PublicLink 的 p 必须是文件（目录报 ErrIsDir）。
// 账号型存储的根目录（存储桶列表）报 ErrInvalidArgument；域名与权限按 p 所在的桶查询。
// 驱动可以缓存域名列表（建议 5 分钟），但权限判断每次都查（对象 ACL 可能刚改过）。
type PublicLinker interface {
	PublicLinkInfo(ctx context.Context, p string) (PublicLinkInfo, error)
	PublicLink(ctx context.Context, p string, opt PublicLinkOptions) (PublicLink, error)
}

// 驱动能力（DriverInfo.Links），界面据此决定菜单里出不出现对应入口。
// 声明了也可能在某些登录方式下不支持（如百度开放平台模式不能分享），这时接口返回 ErrNotSupported，界面照常提示。
const (
	LinkCapShare  = "share"       // 原生分享（Sharer）
	LinkCapPublic = "public_link" // 访问链接（PublicLinker）
)
