// Package netdisk 是「按 ID 寻址的网盘」驱动的公共实现（夸克 / UC、115、123 云盘、天翼云盘共用）。
//
// 这类网盘的接口都是「目录 ID + 文件名」：列目录、建目录、改名、移动、删除、上传都按 ID 操作。
// 各驱动只实现 Backend（把网盘接口翻译成统一的几个动作），路径解析、路径 → ID 缓存、覆盖语义、
// 暂存与哈希、区间下载、移动与复制的组合、搜索结果还原路径等都在这里统一完成，保证各驱动行为一致。
//
// 只使用账号本身的权益：这里不做任何多线程加速下载、绕过限速或会员限制的事情。
package netdisk

import (
	"context"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Item 是网盘接口返回的一个条目。
type Item struct {
	ID       string
	ParentID string
	Name     string
	IsDir    bool
	Size     int64
	ModTime  time.Time
	// Hashes 是网盘给出的哈希（小写十六进制），键同 vfs.Entry.Hashes。
	Hashes map[string]string
	MIME   string
	// Extra 是展示用的附加信息（原样进 vfs.Entry.Extra）。
	Extra map[string]any
	// Aux 是驱动私有的寻址信息（如 115 的 pick_code），不对外展示。
	Aux map[string]string
}

// Upload 是一次上传：数据已经完整暂存到本地文件，大小与哈希都已算好。
type Upload struct {
	ParentID string
	Name     string
	Size     int64
	// File 是暂存文件（可随机读）；驱动用 Section 取分片，不要关闭它。
	File *os.File
	MD5  string // 小写十六进制
	SHA1 string // 小写十六进制
	MIME string
	// ModTime 是希望的修改时间（零值表示当前时间）。
	ModTime time.Time
	// Progress 回调累计已上传字节数（可为 nil）。
	Progress func(int64)
}

// Section 返回 [off, off+n) 的数据。
func (u *Upload) Section(off, n int64) *io.SectionReader { return io.NewSectionReader(u.File, off, n) }

// Report 报告进度（Progress 为 nil 时什么也不做）。
func (u *Upload) Report(n int64) {
	if u.Progress != nil {
		u.Progress(n)
	}
}

// DownloadLink 是下载地址。
type DownloadLink struct {
	URL    string
	Header http.Header // 下载时必须带的请求头
	// Expires 是地址的过期时间；零值表示未知（按 2 分钟缓存）。
	Expires time.Time
	// Shareable 为 true 表示 URL 与 Header 不含账号凭据（可以作为直链交给别人），
	// 例如带签名的 CDN 地址；需要带 Cookie 才能下载的地址必须为 false。
	Shareable bool
}

// Backend 是一个按 ID 寻址的网盘接口。返回的错误必须已经归类到 vfs.Err*（Path 可以留空，由框架补上）。
type Backend interface {
	// RootID 是存储根目录的 ID。
	RootID() string
	// List 列出目录 dirID 的一页子项。cursor 为空表示第一页；next 为空表示没有更多。
	// 目录不存在返回 ErrNotExist。
	List(ctx context.Context, dirID, cursor string, limit int) (items []Item, next string, err error)
	// Mkdir 在 parentID 下新建目录 name（框架已确认同名条目不存在）。
	Mkdir(ctx context.Context, parentID, name string) (Item, error)
	// Rename 把条目改名为 name（同一目录内）。
	Rename(ctx context.Context, it Item, name string) error
	// Move 把条目移到目录 dstDirID 下（名字不变）。
	Move(ctx context.Context, it Item, dstDirID string) error
	// Delete 删除条目（Storage.Remove 的语义：永久删除；网盘只能删进回收站时尽力再从回收站清除）。
	Delete(ctx context.Context, it Item) error
	// Upload 上传文件到 u.ParentID 下的 u.Name（框架已确认同名条目不存在）。
	// 必须在全部数据确认后才让文件可见；失败时不得留下同名文件。
	Upload(ctx context.Context, u *Upload) (Item, error)
	// DownloadURL 返回文件的下载地址。
	DownloadURL(ctx context.Context, it Item) (DownloadLink, error)
}

// Getter 能按 ID 查询单个条目（用于确认缓存、由搜索结果还原路径）。条目不存在返回 ErrNotExist。
type Getter interface {
	Get(ctx context.Context, id string) (Item, error)
}

// CopyBackend 支持服务端复制：把条目（文件或目录）复制到 dstDirID 下，名字不变。
// 返回新条目的 ID；网盘不返回时为空串，框架会按名字查找。
type CopyBackend interface {
	Copy(ctx context.Context, it Item, dstDirID string) (newID string, err error)
}

// TrashBackend 支持网盘自身的回收站。Trash 返回能用于恢复 / 清除的标识。
type TrashBackend interface {
	Trash(ctx context.Context, it Item) (string, error)
	Restore(ctx context.Context, trashID string) error
	Purge(ctx context.Context, trashID string) error
}

// QuotaBackend 能查询容量。
type QuotaBackend interface {
	Quota(ctx context.Context) (vfs.Quota, error)
}

// SearchBackend 支持服务端按名字搜索。dirID 是搜索范围（网盘不支持限定范围时可以忽略，框架会再过滤）。
// 返回的条目必须带 ParentID。
type SearchBackend interface {
	Search(ctx context.Context, dirID, name, cursor string, limit int) ([]Item, string, error)
}

// ShareInfo 是网盘返回的分享，FileIDs 是被分享条目的 ID（框架还原成路径）。
type ShareInfo struct {
	vfs.Share
	FileIDs []string
}

// ShareBackend 支持原生分享。
type ShareBackend interface {
	CreateShare(ctx context.Context, items []Item, opt vfs.ShareOptions) (ShareInfo, error)
	ListShares(ctx context.Context) ([]ShareInfo, error)
	CancelShare(ctx context.Context, id string) error
}

// CheckBackend 做一次轻量的登录有效性检查（如查询用户信息）。
type CheckBackend interface {
	Check(ctx context.Context) error
}

// Options 是框架选项。
type Options struct {
	// Name 是网盘的中文名（用在错误说明里），如「夸克网盘」。
	Name string
	// ListLimit 是每页最多条数（默认 100）。
	ListLimit int
	// SpoolDir 是上传前暂存数据的目录（空表示系统临时目录）。
	SpoolDir string
	// HTTPClient 用于下载（必须是 Deps.HTTPClient）。
	HTTPClient *http.Client
	Log        vfs.Logger
	// CacheTTL 是路径 → ID 缓存的有效期（默认 5 分钟）。
	CacheTTL time.Duration
	// AccountRoot 为 true 表示存储根目录就是整个网盘的根目录：网盘列出的分享里没有条目 ID 时也照样列出
	// （根目录是某个子目录时，这类分享无法确认是否在根目录之下，不列出，避免看到范围以外的分享）。
	AccountRoot bool
}

// PlayBackend 能给出网盘转码后的在线播放流（语义同 vfs.Player，it 是已解析好的文件条目）。
type PlayBackend interface {
	Play(ctx context.Context, it Item, id string) ([]vfs.PlayStream, error)
}

// ThumbBackend 能给出网盘生成的缩略图（语义同 vfs.Thumbnailer，it 是已解析好的文件条目）。
type ThumbBackend interface {
	Thumbnail(ctx context.Context, it Item, size int) (vfs.Link, error)
}
