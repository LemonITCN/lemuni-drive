// Package vfs 是 LemuniDrive 的存储抽象层（docs/spec.md §6、docs/drivers.md）。
//
// 本文件是全部驱动与引擎共同遵守的权威契约。每个存储驱动实现必选接口 Storage，
// 其余能力用可选接口表达；引擎（internal/engine）用类型断言探测能力，缺失时走 fallback.go 里的通用实现。
//
// 路径约定（驱动收到的路径已经过 CleanPath 校验）：
//   - 相对存储根的绝对形式：以 / 开头、/ 分隔；根目录是 "/"；
//   - 没有空段、"."、".."、反斜杠、NUL 与控制字符，结尾没有 /（根除外）；
//   - 驱动不需要再校验，但必须把路径安全地映射到后端（例如 local 驱动必须防止符号链接逃逸出根目录）。
//
// 并发：Storage 的所有方法都可以被并发调用。
// 取消：所有方法都必须尊重 ctx；Open 返回的 Reader 在 ctx 取消后读取应尽快返回错误。
package vfs

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Entry 是存储上的一个文件或目录。
type Entry struct {
	Path    string    `json:"path"` // 相对存储根，规范形式
	Name    string    `json:"name"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`     // 目录为 0；未知为 -1
	ModTime time.Time `json:"mod_time"` // 未知为零值
	// Hashes 是后端已知的哈希，键为 HashMD5 / HashSHA1 / HashSHA256 / HashCRC64 / 驱动私有（如 "baidu_md5"、"aliyun_sha1"），值为小写十六进制。
	Hashes map[string]string `json:"hashes,omitempty"`
	// ID 是驱动内部 ID（百度 fs_id、阿里云盘 file_id、对象存储为空）。只用于展示与调试，接口上一律按路径寻址。
	ID   string `json:"id,omitempty"`
	MIME string `json:"mime,omitempty"`
	// Extra 是驱动私有的展示信息（存储类别、缩略图地址等），不参与逻辑。
	Extra map[string]any `json:"extra,omitempty"`
}

// 常用哈希名。
const (
	HashMD5    = "md5"
	HashSHA1   = "sha1"
	HashSHA256 = "sha256"
	HashCRC64  = "crc64"
)

// ListOptions 是 List 的选项。
type ListOptions struct {
	// Cursor 为上一页返回的 next；空表示第一页。驱动不支持分页时忽略并一次返回全部。
	Cursor string
	// Limit 建议的每页条数（0 表示驱动默认）；驱动可以返回更少或更多。
	Limit int
	// Refresh 要求跳过驱动内部的列表缓存。
	Refresh bool
}

// ListPage 是一页目录列表。
type ListPage struct {
	Entries []Entry
	Next    string // 空表示没有更多
}

// ReadOptions 是 Open 的选项。
type ReadOptions struct {
	Offset int64 // 起始字节
	Length int64 // 读取长度；< 0 表示读到文件末尾
}

// PutOptions 是 Put 的选项。
type PutOptions struct {
	// Size 为数据长度；< 0 表示未知，读到 EOF 为止。Size >= 0 时数据长度不符必须报 ErrSizeMismatch 并放弃写入。
	Size int64
	// ModTime 希望设置的修改时间（后端支持时）；零值表示当前时间。
	ModTime time.Time
	// Hashes 是调用方已知的源数据哈希（可能为空）。驱动可用于秒传（百度、阿里云盘）或完整性校验。
	Hashes map[string]string
	// Overwrite 为 false 时目标已存在必须返回 ErrExist；为 true 时覆盖。
	Overwrite bool
	// MIME 内容类型提示。
	MIME string
	// Progress 每写出一段数据后回调已写出的累计字节数（可为 nil）。
	Progress func(written int64)
}

// Storage 是每个驱动都必须实现的接口。
type Storage interface {
	// List 列出目录的直接子项。目录不存在返回 ErrNotExist；路径是文件返回 ErrNotDir。
	List(ctx context.Context, dir string, opt ListOptions) (ListPage, error)
	// Stat 查询单个条目。根目录 "/" 必须返回 IsDir=true 的条目。
	Stat(ctx context.Context, p string) (Entry, error)
	// Open 读取文件内容，支持区间读取（Offset/Length）。路径是目录返回 ErrIsDir。
	// 返回的数据长度必须与请求区间一致（文件末尾截断除外），否则 Read 返回错误。
	Open(ctx context.Context, p string, opt ReadOptions) (io.ReadCloser, error)
	// Put 写入完整文件（流式）。父目录不存在时自动创建。
	// r 返回非 EOF 错误、ctx 取消或长度不符时必须放弃写入：不得以正式文件名留下半个文件
	// （先写临时名再改名，或分片上传在合并前不可见）。返回写入后的条目。
	Put(ctx context.Context, p string, r io.Reader, opt PutOptions) (Entry, error)
	// Mkdir 创建目录（含父目录）。已存在的目录视为成功；同名文件存在返回 ErrExist。
	// 对象存储用以 / 结尾的空对象表示目录。
	Mkdir(ctx context.Context, p string) error
	// Remove 永久删除文件或目录（目录递归删除）。不存在返回 ErrNotExist。
	// 进回收站由引擎处理（Trasher 或移动到 /.lemuni-trash），驱动这里就是真删除。
	Remove(ctx context.Context, p string) error
	// Close 释放连接等资源。
	Close() error
}

// Mover 支持服务端移动 / 改名。dst 已存在时按 overwrite 处理（false 返回 ErrExist）。
// 跨目录移动与同目录改名都走它。目录移动必须是原子的或至少在失败时不丢数据。
type Mover interface {
	Move(ctx context.Context, src, dst string, overwrite bool) (Entry, error)
}

// Copier 支持服务端复制（文件或目录）。
type Copier interface {
	Copy(ctx context.Context, src, dst string, overwrite bool) (Entry, error)
}

// LinkOptions 是直链选项。
type LinkOptions struct {
	Expires  time.Duration // 0 表示驱动默认（不超过 15 分钟）
	Download bool          // 加附件下载头（后端支持时）
	Filename string        // 附件文件名
	// ClientIP 下载方 IP（部分网盘直链与 IP 绑定）。
	ClientIP string
}

// Link 是一个可直接下载的地址。
type Link struct {
	URL     string      `json:"url"`
	Header  http.Header `json:"header,omitempty"` // 下载时必须带的请求头（如百度 User-Agent）
	Expires time.Time   `json:"expires,omitempty"`
	// Client 非空时内核用它取这个地址（如远程服务器驱动：带设备令牌的请求要走拨号时核对地址的客户端）；只在内核内部使用。
	Client *http.Client `json:"-"`
}

// Linker 能给出直链 / 预签名地址。
type Linker interface {
	Link(ctx context.Context, p string, opt LinkOptions) (Link, error)
}

// PlayStream 是网盘转码后的一路在线播放流（某一清晰度）。
type PlayStream struct {
	ID     string `json:"id"`    // 清晰度标识，同一文件内唯一，如 "1080"、"720"
	Label  string `json:"label"` // 显示名，如 "1080P"
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	// URL 是 HLS 播放列表（m3u8）地址；Playlist 非空时直接用它（如百度直接返回播放列表内容），
	// 列表里的相对地址按 URL 解析（URL 为空时必须都是绝对地址）。
	URL      string `json:"-"`
	Playlist []byte `json:"-"`
	// HeaderFor 给出取某个地址（列表、子列表、分片、密钥）时要带的请求头；可为 nil。
	// 只对网盘自己的域名带凭据（Cookie 等），别的域名返回 nil 或只含 User-Agent。
	HeaderFor func(u string) http.Header `json:"-"`
	// Default 标记默认清晰度（例如非会员能播的最高清晰度）；都没有标记时取第一项。
	Default bool `json:"-"`
}

// Player 能给出网盘转码后的在线播放流（HLS），按清晰度从高到低排列。
// id 为空时只需列出可用清晰度（URL / Playlist 可以为空，开销要小）；id 非空时只需返回该清晰度一项，且必须带 URL 或 Playlist。
// 文件不是视频或网盘不提供转码时返回 ErrNotSupported；正在转码时返回 ErrUnavailable 让调用方稍后再试。
type Player interface {
	Play(ctx context.Context, p string, id string) ([]PlayStream, error)
}

// Thumbnailer 能给出网盘生成的缩略图 / 视频封面地址。size 是希望的长边像素（驱动取最接近且不小于它的规格）。
// 没有缩略图时返回 ErrNotSupported。
type Thumbnailer interface {
	Thumbnail(ctx context.Context, p string, size int) (Link, error)
}

// Quota 是容量信息；未知字段为 -1。
type Quota struct {
	Total int64 `json:"total"`
	Used  int64 `json:"used"`
	Free  int64 `json:"free"`
	Trash int64 `json:"trash"`
}

// Quotaer 能查询容量。
type Quotaer interface {
	Quota(ctx context.Context) (Quota, error)
}

// SearchQuery 是服务端搜索条件。驱动只需支持能支持的部分，并在 SearchCapabilities 里声明。
type SearchQuery struct {
	Dir       string // 搜索范围（含子目录）
	Name      string // 名称包含（不区分大小写）
	Recursive bool
	Limit     int
	Cursor    string
}

// Searcher 支持服务端搜索。引擎在驱动不支持的条件上自行在结果里再过滤。
type Searcher interface {
	Search(ctx context.Context, q SearchQuery) (ListPage, error)
}

// Trasher 支持原生回收站：Trash 把条目移入网盘自身的回收站并返回能用于恢复的标识。
type Trasher interface {
	Trash(ctx context.Context, p string) (trashID string, err error)
	Restore(ctx context.Context, trashID string) error
	Purge(ctx context.Context, trashID string) error
}

// NativeTrashChecker 由实现了 Trasher、但网盘自带回收站只在部分情况下可用的驱动实现（例如只有某些账户类型、
// 只有文件能恢复、账号型存储其实是桶内模拟的回收站）：判断删除 p 时会不会进网盘自带的回收站。
// 不实现时认为实现了 Trasher 就总是网盘自带回收站。只用于界面说明，判断失败时返回 false。
type NativeTrashChecker interface {
	NativeTrash(ctx context.Context, p string) bool
}

// ShareOptions 是分享选项。
type ShareOptions struct {
	Expires  time.Duration // 0 表示永久（驱动支持时）
	Password string        // 提取码；空表示驱动默认或无
}

// Share 是一个原生分享链接。
type Share struct {
	ID       string    `json:"id"`
	URL      string    `json:"url"`
	Password string    `json:"password,omitempty"`
	Paths    []string  `json:"paths"`
	Expires  time.Time `json:"expires,omitempty"`
	Created  time.Time `json:"created,omitempty"`
}

// Sharer 支持原生分享。
type Sharer interface {
	CreateShare(ctx context.Context, paths []string, opt ShareOptions) (Share, error)
	ListShares(ctx context.Context) ([]Share, error)
	CancelShare(ctx context.Context, id string) error
}

// Hasher 能让服务端计算或直接给出哈希（无需下载）。algo 不支持时返回 ErrNotSupported。
type Hasher interface {
	Hash(ctx context.Context, p string, algo string) (string, error)
}

// MultipartUpload 是一个可续传的分片上传会话。
type MultipartUpload interface {
	// ID 是可持久化的会话标识，传给 MultipartPutter.ResumeUpload 可以恢复。
	ID() string
	// PartSize 是除最后一片外每片的大小。
	PartSize() int64
	// Completed 返回已完成的分片编号（从 1 开始）。
	Completed() []int
	// PutPart 上传第 n 片（从 1 开始），data 长度必须等于 PartSize（最后一片除外）。
	PutPart(ctx context.Context, n int, data io.Reader, size int64) error
	// Complete 合并；合并前对象不可见。
	Complete(ctx context.Context) (Entry, error)
	// Abort 放弃并清理。
	Abort(ctx context.Context) error
}

// PartUploader 是 MultipartUpload 的可选接口：不同分片可以并发上传，并按实际发往网络的字节数报告进度。
type PartUploader interface {
	// UploadPart 与 PutPart 相同，但可以对不同分片并发调用。data 实现 RandomReader 且 Size 等于 size 时，
	// 驱动直接从数据源边读边传，不把整片读进内存。progress 的参数是字节增量：失败重发时先报告负数退回已计的部分；
	// 同一片的回调不会并发，UploadPart 返回之后不再回调。返回错误时由调用方退回这一片已计的进度。
	UploadPart(ctx context.Context, n int, data io.Reader, size int64, progress func(delta int64)) error
}

// RandomReader 是可以重复、随机读取的数据源（例如本机文件的一段），偏移 0 是数据的开头。
// *io.SectionReader 与 *bytes.Reader 都满足。
type RandomReader interface {
	io.Reader
	io.ReaderAt
	Size() int64
}

// MultipartPutter 支持可续传的分片上传。size 必须已知。
type MultipartPutter interface {
	CreateUpload(ctx context.Context, p string, opt PutOptions) (MultipartUpload, error)
	ResumeUpload(ctx context.Context, p string, id string) (MultipartUpload, error)
}

// Change 是一条目录变更。
type Change struct {
	Dir string // 发生变更的目录（相对存储根）
}

// ChangeWatcher 能推送变更（用于挂载缓存失效）。通道在 ctx 取消后关闭。
type ChangeWatcher interface {
	Watch(ctx context.Context) (<-chan Change, error)
}

// URLFetcher 支持离线下载 / 服务端拉取 URL（网盘离线下载）。返回驱动侧任务 ID。
type URLFetcher interface {
	FetchURL(ctx context.Context, url string, dstDir string) (string, error)
}

// Features 是驱动的静态特性。
type Features struct {
	CaseInsensitive bool // 文件名不区分大小写
	// NoEmptyFile 不支持空文件（百度开放平台）。
	NoEmptyFile bool
	// NeedSize Put 时必须预先知道大小（引擎会先暂存到 spool 再上传）。
	NeedSize bool
	// NeedHash Put 时必须预先知道哈希（秒传协议需要），引擎会先暂存并计算 Hashes 里的哈希。
	NeedHash []string
	// MaxFileSize 单文件上限（0 表示无限制）。
	MaxFileSize int64
	// ReadOnly 后端只读。
	ReadOnly bool
	// DirMtime 目录有可靠的修改时间。
	DirMtime bool
	// NameMaxLen 文件名最大字节数（0 表示 255）。
	NameMaxLen int
	// ForbiddenChars 文件名里不允许出现的字符。
	ForbiddenChars string
	// NoTrailingDotSpace 文件名不能以点或空格结尾（Windows 文件系统会悄悄去掉结尾的点和空格）。
	NoTrailingDotSpace bool
	// NoSupplementaryChars 文件名不能含基本多文种平面以外的字符（UTF-8 四字节字符，如 emoji）。
	// 2026-12-04 用真实账号实测百度网盘网页接口：含 emoji 的文件名上传报错误码 -7。
	NoSupplementaryChars bool
}

// AuthStep 是交互授权的一步，界面按它展示。
type AuthStep struct {
	// Kind：qrcode（展示 QRContent 为二维码，或 QRImage 为 data: 图片）、url（让用户打开 URL）、
	// input（让用户填写 Fields）、webview（在客户端内嵌浏览器里打开官方登录页，见 WebView 与 webview.go）、
	// done、failed、expired。
	Kind      string  `json:"kind"`
	QRContent string  `json:"qr_content,omitempty"`
	QRImage   string  `json:"qr_image,omitempty"`
	URL       string  `json:"url,omitempty"`
	UserCode  string  `json:"user_code,omitempty"`
	Fields    []Field `json:"fields,omitempty"`
	Message   string  `json:"message,omitempty"`
	// Status 补充状态：waiting_scan / scanned / confirmed 等，供界面显示「已扫码，请在手机上确认」。
	Status string `json:"status,omitempty"`
	// Account 是登录成功（Kind=done）时的账号显示名（取自 DriverInfo.AccountField 对应的结果字段，由引擎填写），
	// 界面显示「已登录：<Account>」；驱动给不出时为空，界面只显示「已登录」。
	Account   string    `json:"account,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitempty"`
	// PollAfter 建议的下次轮询间隔。
	PollAfter time.Duration `json:"poll_after,omitempty"`
	// WebView 是 Kind=webview 时的内嵌登录页描述（docs/drivers.md §3.2）。客户端判定成功后把 Cookie 与
	// 脚本结果放进 Poll 的 inputs（InputWebViewCookies / InputWebViewResult / InputWebViewURL）。
	WebView *WebViewSpec `json:"webview,omitempty"`
}

// AuthSession 是一次进行中的交互授权（扫码、设备码、验证码）。
type AuthSession interface {
	// Current 返回当前步骤。
	Current() AuthStep
	// Poll 推进一次：轮询扫码状态，或提交 inputs。返回新步骤。Kind=done 时 Result 可用。
	Poll(ctx context.Context, inputs map[string]string) (AuthStep, error)
	// Result 返回授权成功后应合并进存储配置的字段（包括密钥字段，如 cookie、refresh_token）。
	Result() map[string]any
	Close()
}

// Authenticator 由需要交互授权的驱动实现（在 DriverInfo.Auth 不为空时必须实现）。
// cfg 是用户已经填写的配置（可能只填了登录方式等少数字段）。
type Authenticator interface {
	StartAuth(ctx context.Context, cfg Config, deps Deps) (AuthSession, error)
}

// Field 是驱动配置表单的一个字段。所有界面（Web、桌面、手机、菜单、MCP）都按它渲染。
type Field struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	LabelEN  string `json:"label_en"`
	Type     string `json:"type"` // text | password | number | bool | select | textarea | path
	Required bool   `json:"required,omitempty"`
	// Secret 加密保存、接口只写不读。
	Secret      bool     `json:"secret,omitempty"`
	Default     any      `json:"default,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Help        string   `json:"help,omitempty"` // 「i」气泡里的说明（中文）
	HelpEN      string   `json:"help_en,omitempty"`
	Options     []Option `json:"options,omitempty"`
	// ShowIf 只有当另一个字段等于给定值时才显示，如 {"login_mode": "openapi"}；
	// 值也可以是数组，等于其中任一个即显示，如 {"login_mode": ["web_qrcode", "web_login"]}。
	ShowIf map[string]any `json:"show_if,omitempty"`
	// Advanced 归入「高级」折叠区。
	Advanced bool `json:"advanced,omitempty"`
	// FromAuth 由交互授权自动填写，用户不需要手填（如 cookie）。
	FromAuth bool `json:"from_auth,omitempty"`
	// Endpoint 修改此字段时必须重新输入全部 Secret 字段（防止把旧密钥带去别的地址，spec §12.3）。
	Endpoint bool `json:"endpoint,omitempty"`
}

// Option 是 select 字段的一个选项。
type Option struct {
	Value   string `json:"value"`
	Label   string `json:"label"`
	LabelEN string `json:"label_en"`
}

// AuthInfo 描述驱动的交互授权方式。
type AuthInfo struct {
	// Modes 是支持的登录方式（与配置里某个 select 字段的值对应），如 ["web_qrcode", "openapi_device"]。
	Modes []string `json:"modes"`
	// ModeField 是选择登录方式的字段 Key（只有一种方式时为空）。
	ModeField string `json:"mode_field,omitempty"`
	// WebViewModes 是 Modes 里需要客户端内嵌浏览器（Kind=webview 步骤）的登录方式。
	// 没有内嵌浏览器的界面（Web 界面、交互菜单、命令行、MCP）必须隐藏这些方式；
	// 服务器只在请求声明了客户端能力 webview（请求头 X-Lemuni-Client-Caps）时才允许开始这些方式的登录。
	WebViewModes []string `json:"webview_modes,omitempty"`
	// ModeActions 是每种登录方式在界面上的动作（docs/drivers.md §3.4），键为登录方式（含 ModeField 下拉里
	// 不需要交互登录的选项），值为 ModeAction* 常量之一。界面据此决定登录按钮的文字与图标；
	// 缺少某个键时界面按登录方式名推断（InferModeAction）。注册表测试要求每个选项都有值。
	ModeActions map[string]string `json:"mode_actions,omitempty"`
}

// 登录方式的界面动作（AuthInfo.ModeActions 的值）。
const (
	ModeActionQRCode      = "qrcode"       // 扫码登录：显示二维码（Kind=qrcode）
	ModeActionWebView     = "webview"      // 打开官方登录页：客户端内嵌浏览器（Kind=webview）
	ModeActionPasteCookie = "paste_cookie" // 粘贴 Cookie（Kind=input）
	ModeActionPasteToken  = "paste_token"  // 粘贴令牌（Kind=input）
	ModeActionDevice      = "device"       // 设备码授权：打开验证页输入代码（Kind=url + user_code）
	ModeActionAuthorize   = "authorize"    // 授权：打开授权页同意后粘贴授权码（OAuth 授权码，Kind=input + url）
	ModeActionNone        = "none"         // 不需要交互登录：填好表单保存即可（如开放平台开发者密钥）
)

// ModeActionValues 是全部合法的界面动作。
var ModeActionValues = []string{ModeActionQRCode, ModeActionWebView, ModeActionPasteCookie, ModeActionPasteToken,
	ModeActionDevice, ModeActionAuthorize, ModeActionNone}

// ModeAction 返回登录方式 mode 的界面动作：优先取 ModeActions，没有时按名字推断。
func (a *AuthInfo) ModeAction(mode string) string {
	if a == nil {
		return ModeActionNone
	}
	if v, ok := a.ModeActions[mode]; ok && v != "" {
		return v
	}
	if a.IsWebViewMode(mode) {
		return ModeActionWebView
	}
	return InferModeAction(mode)
}

// InferModeAction 按登录方式名推断界面动作（老版本内核没有 mode_actions 时界面也用同样的规则）。
func InferModeAction(mode string) string {
	m := strings.ToLower(mode)
	switch {
	case strings.Contains(m, "cookie"):
		return ModeActionPasteCookie
	case strings.Contains(m, "token"):
		return ModeActionPasteToken
	case strings.Contains(m, "qr"):
		return ModeActionQRCode
	case strings.Contains(m, "device"):
		return ModeActionDevice
	case strings.Contains(m, "login") || strings.Contains(m, "webview"):
		return ModeActionWebView
	case strings.Contains(m, "auth") || strings.Contains(m, "oauth") || strings.Contains(m, "code"):
		return ModeActionAuthorize
	}
	return ModeActionQRCode
}

// IsWebViewMode 判断登录方式 mode 是否需要内嵌浏览器。
func (a *AuthInfo) IsWebViewMode(mode string) bool {
	if a == nil {
		return false
	}
	for _, m := range a.WebViewModes {
		if m == mode {
			return true
		}
	}
	return false
}

// DriverInfo 描述一种驱动。
type DriverInfo struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	NameEN string    `json:"name_en"`
	Group  string    `json:"group"` // netdisk | object | protocol | local | lemuni
	Fields []Field   `json:"fields"`
	Auth   *AuthInfo `json:"auth,omitempty"`
	// AdminOnly 只有管理员 / 本机所有者可以添加（如 local）。
	AdminOnly bool `json:"admin_only,omitempty"`
	// Network 经网络访问（出站受 netsafe 约束）。
	Network bool `json:"network"`
	// Icon 是 Web 与各端图标集里的图标名。
	Icon string `json:"icon"`
	// Hidden 不出现在「添加存储」列表里（如 lemuni 由「添加服务器」产生）。
	Hidden bool `json:"hidden,omitempty"`
	// AccountField 是存放账号显示名的配置键（标记 FromAuth 的非密钥字段，如百度 username、阿里云盘 nickname）。
	// 没有交互登录的账号型驱动（cos_account 等）由驱动在第一次列出存储桶后经 Deps.SaveConfig 回写账号 ID。
	// 所有界面都不把 FromAuth 字段画成输入框，而是在登录按钮旁边显示「已登录：<账号>」（docs/drivers.md §3.3）。
	AccountField string `json:"account_field,omitempty"`
	// BucketRoot 表示账号型对象存储（cos_account / oss_account / s3_account）：根目录第一层是存储桶，
	// 根目录下不能放文件；桶条目的 Extra 带 region、storage_class、created（docs/spec.md §6.2）。
	BucketRoot bool `json:"bucket_root,omitempty"`
	// Links 是这个驱动能给出的链接能力：LinkCapShare（原生分享）、LinkCapPublic（访问链接），见 publiclink.go。
	// 界面据此决定文件菜单里有没有「分享…」「生成访问链接…」「导出访问链接…」。
	Links []string `json:"links,omitempty"`
}

// Config 是一个存储实例的配置（已解密），值为 JSON 解出的 string / float64 / bool。
type Config map[string]any

// Deps 是驱动运行需要的外部依赖，由引擎提供。
type Deps struct {
	// HTTPClient 已经装好出站防护（netsafe）、代理与超时的 HTTP 客户端。驱动必须用它，不许自建客户端。
	HTTPClient *http.Client
	// Dial 用于 TCP 类驱动（SFTP/FTP/SMB），已经装好出站防护。
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// SaveConfig 在驱动刷新了令牌 / Cookie 后回写配置（只需给出变化的键）。必须在使用新令牌之前调用成功。
	SaveConfig func(ctx context.Context, changed map[string]any) error
	// SpoolDir 驱动需要暂存数据时使用的目录。
	SpoolDir string
	// CacheDir 驱动私有的持久缓存目录（如路径 → ID 映射），每个存储实例独立。
	CacheDir string
	// Logger 结构化日志（不得记录凭据）。
	Log Logger
	// Owner 是添加该存储的身份是否为管理员（决定 local 驱动等能否访问内网 / 本机）。
	AdminOwned bool
	// AllowedLocalRoots 是 local 驱动允许的根目录前缀（管理员设置）；空表示不限制（仅本机所有者）。
	AllowedLocalRoots []string
}

// Logger 是驱动可用的日志接口（与 slog 兼容的子集）。
type Logger interface {
	Debug(msg string, args ...any)
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
	Error(msg string, args ...any)
}

// Driver 是一种驱动的工厂。
type Driver interface {
	Info() DriverInfo
	// Features 在给定配置下的特性（同一驱动不同模式可能不同）。
	Features(cfg Config) Features
	// Open 按配置创建一个存储实例。只校验配置、不连网（第一次操作时才连接）。
	Open(ctx context.Context, cfg Config, deps Deps) (Storage, error)
}

// Tester 由驱动的 Storage 可选实现：做一次轻量的连通性与权限检查（列根目录、读容量等），返回人能看懂的结果。
type Tester interface {
	Test(ctx context.Context) error
}
