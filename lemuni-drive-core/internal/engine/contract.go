// Package engine 是存储引擎：管理存储实例、统一命名空间（spec §7）、权限检查、回收站、文件操作，
// 并把跨存储与递归操作交给传输引擎（internal/transfer）。
//
// 本文件是引擎对上层（internal/api、internal/mcpserver、internal/jobs、internal/mount）的权威契约。
// 上层只依赖这里的接口与类型；实现放在同包其他文件。改接口前先改 docs/spec.md。
package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Source 是操作来源（写进审计）。
type Source string

const (
	SourceLocal  Source = "local"  // 本机控制通道（桌面界面、菜单、命令行）
	SourceWeb    Source = "web"    // 浏览器会话
	SourceClient Source = "client" // 远程客户端（设备令牌）
	SourceMCP    Source = "mcp"
	SourceJob    Source = "job"
	SourceSystem Source = "system"
)

// Perm 是存储权限，逐级包含：read < write < delete < manage。
type Perm int

const (
	PermNone Perm = iota
	PermRead
	PermWrite
	PermDelete
	PermManage
)

// String 返回 none/read/write/delete/manage。
func (p Perm) String() string {
	return [...]string{"none", "read", "write", "delete", "manage"}[p]
}

// ParsePerm 解析权限名。
func ParsePerm(s string) (Perm, bool) {
	for p := PermNone; p <= PermManage; p++ {
		if p.String() == s {
			return p, true
		}
	}
	return PermNone, false
}

// MarshalJSON 把权限序列化成名字（"read" 等），与接口文档、MCP、Web 一致。
func (p Perm) MarshalJSON() ([]byte, error) {
	if p < PermNone || p > PermManage {
		return nil, fmt.Errorf("权限值 %d 不正确", int(p))
	}
	return json.Marshal(p.String())
}

// UnmarshalJSON 接受名字（"read" 等）或整数 0–4（兼容早期写进数据库的整数格式）。
func (p *Perm) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		v, ok := ParsePerm(s)
		if !ok {
			return fmt.Errorf("不认识的权限 %q（可选 none、read、write、delete、manage）", s)
		}
		*p = v
		return nil
	}
	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return fmt.Errorf("权限必须是名字或整数")
	}
	if n < int(PermNone) || n > int(PermManage) {
		return fmt.Errorf("权限值 %d 不正确", n)
	}
	*p = Perm(n)
	return nil
}

// PathGrant 是对统一命名空间里某个路径（含其下全部）的授权。
type PathGrant struct {
	Path string `json:"path"` // 统一命名空间路径，"/" 表示全部
	Perm Perm   `json:"perm"`
}

// TokenScope 是 MCP 令牌（或本机默认 AI 权限）的授权范围（spec §13.3）。
type TokenScope struct {
	Storages  []PathGrant `json:"storages"`
	HostPaths []PathGrant `json:"host_paths"` // 本机文件桥：Perm 只用 read / write
	Manage    bool        `json:"manage"`
	Purge     bool        `json:"purge"`
}

// Principal 是发起操作的身份。由 api 层根据会话 / 令牌 / 本机通道构造。
type Principal struct {
	UserID     int64
	Username   string
	IsAdmin    bool
	LocalOwner bool        // 经本机控制通道
	Token      *TokenScope // 非 nil 表示以 MCP 令牌（或本机默认 AI 权限）行事，有效权限再与它取最小
	TokenID    int64
	Source     Source
	IP         string
}

// IsAI 表示以 AI 身份行事（对「对 AI 隐藏」的存储不可见）。
func (p *Principal) IsAI() bool { return p.Source == SourceMCP }

// Entry 是统一命名空间里的条目（vfs.Entry 的路径换成统一路径）。
type Entry struct {
	vfs.Entry
	Storage string `json:"storage,omitempty"` // 所属存储名（根下的存储 / 远程服务器条目为自身名字）
	// Kind 只在根目录与远程服务器目录的条目上有：storage / remote。
	Kind   string `json:"kind,omitempty"`
	Driver string `json:"driver,omitempty"`
	Status string `json:"status,omitempty"` // ok / auth_expired / error / disabled
	Pinned bool   `json:"pinned,omitempty"`
	Cached bool   `json:"cached,omitempty"`
}

// ListResult 是一页列表。
type ListResult struct {
	Items      []Entry `json:"items"`
	NextCursor string  `json:"next_cursor,omitempty"`
	// ListedAt 是这页内容从存储读出的时间（ListCached 返回缓存时是当时的时间）；零值表示未知。
	ListedAt time.Time `json:"listed_at,omitzero"`
}

// StorageInfo 是一个存储实例的对外信息（不含任何密钥明文）。
type StorageInfo struct {
	ID        int64          `json:"id"`
	Name      string         `json:"name"`
	Driver    string         `json:"driver"`
	Config    map[string]any `json:"config"` // 密钥字段替换为 {"set": true}
	OwnerID   int64          `json:"owner_id"`
	ReadOnly  bool           `json:"read_only"`
	HiddenAI  bool           `json:"hidden_from_ai"`
	Disabled  bool           `json:"disabled"`
	Status    string         `json:"status"`
	StatusMsg string         `json:"status_message,omitempty"`
	Remote    int64          `json:"remote_id,omitempty"` // 来自远程服务器时非 0
	MyPerm    string         `json:"my_perm"`
	Created   time.Time      `json:"created"`
	Updated   time.Time      `json:"updated"`
}

// StorageInput 是添加 / 修改存储的输入。修改时 Config 只含要改的键；密钥字段不传表示保持原值。
type StorageInput struct {
	Name     *string        `json:"name,omitempty"`
	Driver   string         `json:"driver,omitempty"` // 只在添加时
	Config   map[string]any `json:"config,omitempty"`
	ReadOnly *bool          `json:"read_only,omitempty"`
	HiddenAI *bool          `json:"hidden_from_ai,omitempty"`
	Disabled *bool          `json:"disabled,omitempty"`
	// AuthSession 为添加前已完成的交互授权会话 ID（StartLogin 时 storageID=0 返回的会话）。
	AuthSession string `json:"auth_session,omitempty"`
}

// FindQuery 是 find 条件（spec §13.2）。
type FindQuery struct {
	Path           string     `json:"path"`
	Name           string     `json:"name,omitempty"`  // 通配（* ?），不区分大小写
	Regex          string     `json:"regex,omitempty"` // RE2
	Type           string     `json:"type,omitempty"`  // file / dir / ""
	MinSize        int64      `json:"min_size,omitempty"`
	MaxSize        int64      `json:"max_size,omitempty"`
	ModifiedAfter  *time.Time `json:"modified_after,omitempty"`
	ModifiedBefore *time.Time `json:"modified_before,omitempty"`
	MaxDepth       int        `json:"max_depth,omitempty"`
	Limit          int        `json:"limit,omitempty"`
	Cursor         string     `json:"cursor,omitempty"`
}

// Conflict 是冲突策略。
type Conflict string

const (
	ConflictError     Conflict = "error"
	ConflictOverwrite Conflict = "overwrite"
	ConflictSkip      Conflict = "skip"
	ConflictRename    Conflict = "rename"
	// ConflictUpdate 目标已存在且内容相同（哈希或大小 + 修改时间）时跳过，不同时覆盖（定时任务与 sync 使用）。
	ConflictUpdate Conflict = "update"
)

// WriteOptions 是写文件选项。
type WriteOptions struct {
	Size     int64    // < 0 未知
	Conflict Conflict // 默认 error
	IfMatch  string   // 非空时：目标当前内容的 sha256 必须等于它（防并发覆盖），否则 ErrConflict
	IfAbsent bool     // 目标必须不存在
	MIME     string
	ModTime  time.Time
	Progress func(int64)
}

// TaskSpec 是新建传输任务的输入（spec §8.2）。
type TaskSpec struct {
	Kind     string   `json:"kind"` // copy / move / upload / download / fetch_url / delete / sync / share_save
	Src      string   `json:"src"`  // 统一路径；upload 时为本机路径；fetch_url 时为 URL
	Dst      string   `json:"dst"`  // 统一路径；download 时为本机路径
	Conflict Conflict `json:"conflict,omitempty"`
	Include  []string `json:"include,omitempty"`
	Exclude  []string `json:"exclude,omitempty"`
	// DeleteSource upload 成功后删除本机源文件。
	DeleteSource bool `json:"delete_source,omitempty"`
	// Mirror sync 时删除目标多出的文件（进回收站）。
	Mirror bool `json:"mirror,omitempty"`
	// 以下过滤只作用于文件（目录照常遍历）。
	MinSize        int64      `json:"min_size,omitempty"`
	MaxSize        int64      `json:"max_size,omitempty"` // 0 表示不限
	ModifiedAfter  *time.Time `json:"modified_after,omitempty"`
	ModifiedBefore *time.Time `json:"modified_before,omitempty"`
	// Permanent delete 任务永久删除（需要 purge 权限），默认进回收站。
	Permanent bool `json:"permanent,omitempty"`
	// Share 是 share_save（分享转存，spec §8.4）任务的分享参数；此时 Src 是规范化的分享地址（不含提取码），
	// Dst 是目标目录。share_save 只能经分享接口（/shares/save、MCP save_share）创建。
	Share *ShareTaskSpec `json:"share,omitempty"`
}

// ShareTaskSpec 是 share_save 任务的分享参数。提取码不在这里：它加密保存在任务断点里（spec §12.3），完成 7 天后清除。
type ShareTaskSpec struct {
	Provider string `json:"provider"`           // 网盘驱动 ID
	ID       string `json:"id"`                 // 分享 ID
	SubPath  string `json:"sub_path,omitempty"` // 链接本身指向的分享内子目录
	Title    string `json:"title,omitempty"`    // 分享标题（创建时的快照，只用于显示）
	// Paths 是要转存的分享内路径；All 为真时转存（SubPath 或根下的）全部条目。
	Paths []string `json:"paths,omitempty"`
	All   bool     `json:"all,omitempty"`
	// Opener 是打开分享并执行网盘服务端转存的存储名：同网盘时就是目标存储，跨网盘时是中转存储。
	Opener string `json:"opener"`
	// Staged 为真表示跨网盘：先转存到 Opener 的 /.lemuni-staging/<任务 ID>/，再复制到目标。
	Staged bool `json:"staged,omitempty"`
}

// ShareTaskResult 是 share_save 任务的结果（运行中也会更新）。
type ShareTaskResult struct {
	// Phase 当前阶段：saving（网盘服务端转存）/ copying（跨网盘复制）/ cleanup（删除中转目录）/ done。
	Phase string `json:"phase,omitempty"`
	// Saved 是已保存条目的统一路径（跨网盘时为目标里的路径）。
	Saved []string `json:"saved,omitempty"`
	// Skipped 是因冲突策略跳过的分享内路径。
	Skipped []string `json:"skipped,omitempty"`
	// Staged 表示经过了中转；StagingDir 是中转目录的统一路径（失败时保留，供检查与重试）。
	Staged     bool   `json:"staged"`
	StagingDir string `json:"staging_dir,omitempty"`
	// StagingKept 为真表示中转目录仍然保留（失败、取消或清理失败）。
	StagingKept bool `json:"staging_kept,omitempty"`
	// Notes 是网盘给出的说明（自动改名、冲突策略回退等）。
	Notes []string `json:"notes,omitempty"`
}

// Task 是传输任务状态。
type Task struct {
	ID         string     `json:"id"`
	Spec       TaskSpec   `json:"spec"`
	State      string     `json:"state"` // queued / running / done / failed / canceled
	Error      string     `json:"error,omitempty"`
	FilesTotal int64      `json:"files_total"`
	FilesDone  int64      `json:"files_done"`
	FilesSkip  int64      `json:"files_skipped"`
	FilesFail  int64      `json:"files_failed"`
	BytesTotal int64      `json:"bytes_total"`
	BytesDone  int64      `json:"bytes_done"`
	Speed      int64      `json:"speed"` // 字节 / 秒
	Failures   []Failure  `json:"failures,omitempty"`
	Created    time.Time  `json:"created"`
	Started    *time.Time `json:"started,omitempty"`
	Finished   *time.Time `json:"finished,omitempty"`
	UserID     int64      `json:"user_id"`
	Source     Source     `json:"source"`
	JobID      int64      `json:"job_id,omitempty"`
	// Share 是 share_save 任务的结果（其他类型为 nil）。
	Share *ShareTaskResult `json:"share,omitempty"`
}

// Failure 是任务里单个文件的失败。
type Failure struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

// TrashItem 是回收站条目。
type TrashItem struct {
	ID        string    `json:"id"`
	Path      string    `json:"path"` // 原统一路径
	IsDir     bool      `json:"is_dir"`
	Size      int64     `json:"size"`
	DeletedBy string    `json:"deleted_by"`
	Source    Source    `json:"source"`
	DeletedAt time.Time `json:"deleted_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// 删除前给界面看的回收站方式（DeleteInfo 的 Mode / DeleteInfoItem.Mode）。
const (
	// TrashNative 进网盘自带的回收站（百度、阿里云盘等）；在网盘官方客户端的回收站里也能看到。
	TrashNative = "native"
	// TrashEmulated 网盘没有可用的回收站，由 LemuniDrive 移到存储里的隐藏目录 /.lemuni-trash 模拟；
	// 文件仍在存储里、仍占空间，保留期满后才真正删除，在网盘官方客户端 / 控制台里能看到这个目录。
	TrashEmulated = "emulated"
	// TrashOff 回收站保留天数为 0：删除即彻底删除。
	TrashOff = "off"
	// TrashMixed 多个条目方式不同（只用于汇总的 Mode）。
	TrashMixed = "mixed"
)

// DeleteInfo 是删除前的说明（POST /fs/delete-info）：每个条目删除时进哪种回收站、能否彻底删除。
type DeleteInfo struct {
	// Mode 汇总：全部相同时为该方式，否则为 mixed。
	Mode string `json:"mode"`
	// Days 回收站保留天数（条目之间不同时取最小的非零值；全部关闭时为 0）。
	Days int `json:"days"`
	// CanPurge 调用者能否彻底删除全部条目。
	CanPurge bool             `json:"can_purge"`
	Items    []DeleteInfoItem `json:"items"`
}

// DeleteInfoItem 是一个条目的删除说明。
type DeleteInfoItem struct {
	Path     string `json:"path"`
	Mode     string `json:"mode"`
	Days     int    `json:"days"`
	CanPurge bool   `json:"can_purge"`
}

// FS 是统一命名空间上的文件操作。所有路径都是统一路径；所有方法先做权限检查与审计。
type FS interface {
	List(ctx context.Context, p *Principal, path string, opt vfs.ListOptions) (ListResult, error)
	Stat(ctx context.Context, p *Principal, path string) (Entry, error)
	Tree(ctx context.Context, p *Principal, path string, depth int, limit int) ([]Entry, error)
	Find(ctx context.Context, p *Principal, q FindQuery) (ListResult, error)
	Open(ctx context.Context, p *Principal, path string, opt vfs.ReadOptions) (io.ReadCloser, Entry, error)
	Write(ctx context.Context, p *Principal, path string, r io.Reader, opt WriteOptions) (Entry, error)
	// Edit 文本精确替换（spec §13.2 edit_file）。oldText 必须唯一匹配，除非 all。返回替换次数。
	Edit(ctx context.Context, p *Principal, path, oldText, newText string, all bool) (int, Entry, error)
	Append(ctx context.Context, p *Principal, path string, r io.Reader) (Entry, error)
	Mkdir(ctx context.Context, p *Principal, path string) (Entry, error)
	Rename(ctx context.Context, p *Principal, path, newName string) (Entry, error)
	// Move / Copy：同存储且驱动支持时同步完成并返回 Entry；否则创建传输任务并返回任务。
	Move(ctx context.Context, p *Principal, src, dst string, c Conflict) (*Entry, *Task, error)
	Copy(ctx context.Context, p *Principal, src, dst string, c Conflict) (*Entry, *Task, error)
	// Delete 进回收站；permanent=true 需要 purge 权限（令牌）或 delete 权限（人）。
	Delete(ctx context.Context, p *Principal, path string, permanent bool) error
	Hash(ctx context.Context, p *Principal, path, algo string) (string, error)
	Link(ctx context.Context, p *Principal, path string, opt vfs.LinkOptions) (vfs.Link, error)
	Quota(ctx context.Context, p *Principal, path string) (vfs.Quota, error)
	CreateShare(ctx context.Context, p *Principal, paths []string, opt vfs.ShareOptions) (vfs.Share, error)
	ListShares(ctx context.Context, p *Principal, storage string) ([]vfs.Share, error)
	CancelShare(ctx context.Context, p *Principal, storage, id string) error
}

// Storages 是存储实例管理。
type Storages interface {
	List(ctx context.Context, p *Principal) ([]StorageInfo, error)
	Get(ctx context.Context, p *Principal, id int64) (StorageInfo, error)
	Add(ctx context.Context, p *Principal, in StorageInput) (StorageInfo, error)
	Update(ctx context.Context, p *Principal, id int64, in StorageInput) (StorageInfo, error)
	Remove(ctx context.Context, p *Principal, id int64) error
	Test(ctx context.Context, p *Principal, id int64) error
	// StartLogin 开始交互授权；id=0 表示添加前（需给出 driver 与 cfg）。返回会话 ID 与第一步。
	StartLogin(ctx context.Context, p *Principal, id int64, driver string, cfg map[string]any) (string, vfs.AuthStep, error)
	// PollLogin 推进授权；对已保存的存储，成功时自动写回配置并恢复状态。
	PollLogin(ctx context.Context, p *Principal, session string, inputs map[string]string) (vfs.AuthStep, error)
}

// Tasks 是传输任务。
type Tasks interface {
	Create(ctx context.Context, p *Principal, spec TaskSpec) (Task, error)
	List(ctx context.Context, p *Principal, state string, limit int, cursor string) ([]Task, string, error)
	Get(ctx context.Context, p *Principal, id string) (Task, error)
	Wait(ctx context.Context, p *Principal, id string, timeout time.Duration) (Task, error)
	Cancel(ctx context.Context, p *Principal, id string) error
	Retry(ctx context.Context, p *Principal, id string) (Task, error)
}

// Trash 是回收站。
type Trash interface {
	List(ctx context.Context, p *Principal, storage string, limit int, cursor string) ([]TrashItem, string, error)
	Restore(ctx context.Context, p *Principal, id string, c Conflict) (Entry, error)
	Purge(ctx context.Context, p *Principal, id string) error
}

// Event 是推给事件流（SSE）的事件（spec §15.3）。
type Event struct {
	Type   string `json:"type"`
	UserID int64  `json:"-"` // 0 表示管理员可见的系统事件
	Data   any    `json:"data"`
}

// Events 是事件总线。
type Events interface {
	Publish(e Event)
	// Subscribe 订阅当前身份可见的事件，ctx 结束时关闭通道。
	Subscribe(ctx context.Context, p *Principal) <-chan Event
}
