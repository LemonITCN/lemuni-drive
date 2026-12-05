package vfs

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"time"
)

// 分享链接：打开别人分享的网盘链接、列出里面的文件、转存到自己的网盘（docs/spec.md §8.4，docs/drivers.md §5）。
//
// 职责划分：
//   - 驱动包在 init 里 RegisterShareProvider，声明自己认识的域名与链接解析（Parse），
//     以及不登录时能否浏览（OpenAnonymous，不能时为 nil）。
//   - 已登录的存储实例实现 ShareOpener（以该账号身份打开分享）与 ShareSaver（转存到本账号）。
//     开放平台授权模式通常没有这两项能力，此时实例方法返回 ErrNotSupported（引擎据此给出说明）。
//   - 链接识别、会话缓存、递归浏览、跨网盘中转、任务、权限、审计全部在引擎（internal/sharelink）。

// 分享链接专用错误（apierr 映射为同名错误码）。
var (
	// ErrSharePassword 需要提取码，或提取码错误（Error.Message 说明是哪种）。
	ErrSharePassword = errors.New("share_password_required")
	// ErrShareUnavailable 分享已失效：过期、被取消、被删除或因违规被屏蔽。
	ErrShareUnavailable = errors.New("share_unavailable")
	// ErrVerificationRequired 网盘要求人工验证（验证码、滑块、风控）。程序不绕过，提示用户到浏览器里打开链接完成验证后重试。
	ErrVerificationRequired = errors.New("verification_required")
)

// ShareRef 是从文本里识别出的一个分享链接。
type ShareRef struct {
	// Provider 是驱动 ID（baidu、aliyundrive、quark、uc、cloud115、pan123、tianyi……）。
	Provider string `json:"provider"`
	// URL 是规范化后的分享地址（不含提取码）。
	URL string `json:"url"`
	// ID 是分享标识（百度 surl、阿里云盘 share_id、夸克 pwd_id……）。
	ID string `json:"id"`
	// Password 是提取码 / 访问码（链接参数或文本里「提取码：xxxx」识别出的，可为空）。
	Password string `json:"password,omitempty"`
	// SubPath 链接本身指向分享里的某个子目录时的分享内路径（多数为空）。
	SubPath string `json:"sub_path,omitempty"`
}

// ShareInfo 是分享本身的信息。
type ShareInfo struct {
	Title   string     `json:"title,omitempty"`
	Owner   string     `json:"owner,omitempty"` // 分享者昵称（网盘给出时）
	Created *time.Time `json:"created,omitempty"`
	Expires *time.Time `json:"expires,omitempty"` // nil 表示永久或未知
	// FileCount / TotalSize 是网盘直接给出的统计（没有时为 -1，由引擎递归统计）。
	FileCount int64 `json:"file_count"`
	TotalSize int64 `json:"total_size"`
}

// ShareEntry 是分享里的一个条目。Path 是分享内路径：以 / 开头，根为 /，
// 由驱动按名字拼出（同目录重名时驱动给第二个起加 " (2)" 区分，并保证 ID 唯一）。
type ShareEntry struct {
	Path    string    `json:"path"`
	Name    string    `json:"name"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"` // 目录为 -1（未知）
	ModTime time.Time `json:"mod_time,omitzero"`
	// ID 是网盘内部标识（fs_id、file_id、fid……），转存时驱动用它；对调用方不透明。
	ID string `json:"id"`
	// Hashes 网盘给出的哈希（md5、sha1、content_hash……），没有时为空。
	Hashes map[string]string `json:"hashes,omitempty"`
	// Thumb 缩略图地址（https，有时）。
	Thumb string `json:"thumb,omitempty"`
}

// ShareSession 是一个已通过提取码校验的分享会话。引擎会缓存它（默认 10 分钟），实现必须可并发调用。
type ShareSession interface {
	Ref() ShareRef
	Info() ShareInfo
	// List 列出分享内目录 dir（"/" 为根）的一页；cursor 为空表示第一页，返回的 next 为空表示没有更多。
	// dir 必须是此前 List 返回过的目录路径（或 "/"、Ref().SubPath）；驱动内部按路径 → ID 缓存。
	List(ctx context.Context, dir string, cursor string) (entries []ShareEntry, next string, err error)
	// Anonymous 表示本会话是匿名打开的（不能直接用于转存）。
	Anonymous() bool
}

// ShareOpener 由已登录的存储实例实现：以该账号身份打开同一网盘的分享。
// ref.Provider 不是本驱动时返回 ErrNotSupported。
type ShareOpener interface {
	OpenShare(ctx context.Context, ref ShareRef) (ShareSession, error)
}

// ShareSaveOptions 是转存参数。
type ShareSaveOptions struct {
	// Entries 是要转存的条目（来自本会话 List 的结果，目录整体转存）。同一次调用里的条目可以来自不同目录。
	Entries []ShareEntry
	// DstDir 是本存储里的目标目录（存储内规范路径），引擎已确保存在。
	DstDir string
	// Conflict 目标已有同名时：rename（默认，网盘自动改名）/ skip / overwrite / error；
	// 网盘不支持的策略返回 ErrNotSupported，引擎会退回 rename 并在结果里说明。
	Conflict string
	// Progress 汇报进度（已完成条目数、总数），可为 nil。
	Progress func(done, total int)
}

// ShareSaveResult 是转存结果。
type ShareSaveResult struct {
	// Saved 是已保存条目在本存储里的路径（网盘返回时给出；拿不到时为 DstDir/名字）。
	Saved []string `json:"saved"`
	// Skipped / Failed 条目（按分享内路径）。
	Skipped []string          `json:"skipped,omitempty"`
	Failed  map[string]string `json:"failed,omitempty"` // 分享内路径 → 原因
	// Note 是给人看的补充说明（如「网盘自动重命名了同名文件」）。
	Note string `json:"note,omitempty"`
}

// ShareSaver 由已登录的存储实例实现：把分享里的条目转存到本账号（网盘服务端完成，不经本机流量）。
// sess 必须是本驱动打开的会话（匿名会话也可以，驱动需要时用本账号重新校验）。
// 网盘单次转存数量有上限时由驱动分批；超过账号权益（如非会员单次上限、容量不足）返回 ErrQuotaExceeded 并说明。
type ShareSaver interface {
	SaveShare(ctx context.Context, sess ShareSession, opt ShareSaveOptions) (ShareSaveResult, error)
}

// ShareProvider 是驱动注册的分享链接能力（与是否添加了存储无关）。
type ShareProvider struct {
	// ID 是驱动 ID。
	ID string
	// Name / NameEN 显示名（与 DriverInfo 一致）。
	Name, NameEN string
	// Hosts 是本网盘分享链接的域名（小写，精确匹配或以 "." 开头表示后缀匹配，如 ".alipan.com"）。
	Hosts []string
	// Parse 从一个已匹配域名的地址里解析分享；password 是引擎从附近文本里识别出的提取码（可为空），
	// 地址里自带的提取码优先。不是分享地址（如网盘首页）时返回 false。
	Parse func(u *url.URL, password string) (ShareRef, bool)
	// OpenAnonymous 不登录打开分享（网盘允许匿名浏览时）；不允许时为 nil，引擎改用该网盘已登录的存储。
	// 只能用 deps.HTTPClient 联网。
	OpenAnonymous func(ctx context.Context, ref ShareRef, deps Deps) (ShareSession, error)
}

var shareProviders = map[string]ShareProvider{}

// RegisterShareProvider 在驱动包 init 里调用；同 ID 重复注册会 panic。
func RegisterShareProvider(p ShareProvider) {
	regMu.Lock()
	defer regMu.Unlock()
	if p.ID == "" || p.Parse == nil || len(p.Hosts) == 0 {
		panic("vfs: invalid share provider")
	}
	if _, ok := shareProviders[p.ID]; ok {
		panic("vfs: share provider " + p.ID + " registered twice")
	}
	shareProviders[p.ID] = p
}

// ShareProviders 返回全部已注册的分享链接能力（按 ID 排序）。
func ShareProviders() []ShareProvider {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]ShareProvider, 0, len(shareProviders))
	for _, p := range shareProviders {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// LookupShareProvider 按驱动 ID 查找。
func LookupShareProvider(id string) (ShareProvider, bool) {
	regMu.RLock()
	defer regMu.RUnlock()
	p, ok := shareProviders[id]
	return p, ok
}

// HostMatches 判断 host（小写、无端口）是否命中 hosts 列表（精确或 "." 开头的后缀）。
func HostMatches(hosts []string, host string) bool {
	for _, h := range hosts {
		if h == host || (len(h) > 1 && h[0] == '.' && (host == h[1:] || len(host) > len(h) && host[len(host)-len(h):] == h)) {
			return true
		}
	}
	return false
}
