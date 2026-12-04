// Package vfscache 是挂载用的文件缓存（docs/spec.md §9.3）。
//
// 一个 Cache 对应一个挂载：把统一命名空间里的某个目录（Root）以「相对挂载根」的路径暴露给各平台的挂载后端
// （FUSE、NFS、WinFsp、WebDAV）。所有远端访问都经 engine.FS，以挂载所属身份（Principal）进行，权限与审计由引擎负责。
//
// 能力：
//   - 按块缓存（默认 4 MiB），区间读取只下载用到的块；同一块的并发下载合并为一次；顺序读时预读下一块。
//   - 写入先落本地缓存文件，最后一个写句柄关闭后 2 秒无新写入再整体上传；上传失败保留在缓存里按退避重试，状态可查询。
//   - 缓存总容量上限（Budget，可多个挂载共享），按最近访问时间淘汰；固定（pin）的路径、还没上传完的文件、正在打开的文件不淘汰。
//   - 目录列表与单条属性缓存 30 秒；本地的增删改会立即让相关缓存失效；本地还没上传的文件在列表里可见。
//   - 每个缓存条目的元数据（块位图、是否待上传等）持久化在 <Dir>/items/<id>.json，数据在 <id>.data（稀疏文件）；
//     进程意外退出后重新打开同一目录，未上传的文件会恢复并继续上传。
//
// 持久化顺序保证：先写数据、fsync 数据文件，再原子替换元数据文件。因此元数据里标记为「已在本地」的块一定已经落盘；
// 断电最多丢失最后一次 fsync 之后的写入（与普通本地文件系统未 fsync 的语义一致），不会把零字节当作有效数据上传。
//
// 模式（Options.Mode）：
//   - full：读写都经缓存；
//   - writes：只有写过的文件进缓存，只读打开且不在缓存里的文件直接从远端流式读取；
//   - off：不使用缓存，读直接走远端，写只支持从 0 开始的顺序写（新建或截断后写入），关闭时提交。
package vfscache

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 默认参数（spec §9.3）。
const (
	DefaultBlockSize      = 4 << 20
	DefaultWriteBackDelay = 2 * time.Second
	DefaultDirCacheTTL    = 30 * time.Second
	DefaultMaxSize        = 20 << 30
	DefaultRetryMin       = 5 * time.Second
	DefaultRetryMax       = 5 * time.Minute
)

// Mode 是缓存模式。
type Mode string

// 缓存模式。
const (
	ModeOff    Mode = "off"
	ModeWrites Mode = "writes"
	ModeFull   Mode = "full"
)

// ParseMode 解析缓存模式；空串为默认 full。
func ParseMode(s string) (Mode, error) {
	switch Mode(strings.ToLower(strings.TrimSpace(s))) {
	case "", ModeFull:
		return ModeFull, nil
	case ModeWrites:
		return ModeWrites, nil
	case ModeOff:
		return ModeOff, nil
	}
	return "", fmt.Errorf("未知的缓存模式 %q（可选 full、writes、off）", s)
}

// 缓存自身的错误（其余错误沿用 vfs 的统一错误）。
var (
	// ErrReadOnly 只读挂载上的写操作。
	ErrReadOnly = errors.New("read_only")
	// ErrCrossDevice 跨存储改名（挂载后端应返回 EXDEV，让应用退回复制 + 删除）。
	ErrCrossDevice = errors.New("cross_device")
	// ErrClosed 缓存已关闭。
	ErrClosed = errors.New("cache_closed")
)

// Options 是 New 的参数。
type Options struct {
	// FS 与 Principal：所有远端访问都经它们进行。
	FS        engine.FS
	Principal *engine.Principal
	// Root 是挂载源在统一命名空间里的路径，如 "/oss-prod/photos"；"/" 表示整个命名空间。
	Root string
	// Dir 是本缓存实例独占的目录（不存在会创建，权限 0700）。
	Dir  string
	Mode Mode
	// ReadOnly 拒绝一切写操作。
	ReadOnly bool
	// Budget 是共享的容量上限；为 nil 时按 MaxSize 自建一个。
	Budget  *Budget
	MaxSize int64

	BlockSize      int64
	WriteBackDelay time.Duration
	DirCacheTTL    time.Duration
	RetryMin       time.Duration
	RetryMax       time.Duration
	// NoReadAhead 关闭顺序读预读（测试用）。
	NoReadAhead bool

	Logger *slog.Logger
	// OnEvent 在条目上传状态变化时回调（不得阻塞）。
	OnEvent func(Event)
}

// Event 是上传状态变化。
type Event struct {
	Type  string // upload.start / upload.done / upload.failed
	Path  string // 相对挂载根
	Error string
}

// Attr 是条目属性（含缓存状态）。
type Attr struct {
	Path    string    `json:"path"` // 相对挂载根
	Name    string    `json:"name"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	// Cached 本地已缓存的字节数。
	Cached    int64  `json:"cached"`
	Pinned    bool   `json:"pinned,omitempty"`
	Dirty     bool   `json:"dirty,omitempty"` // 有尚未上传的修改
	Uploading bool   `json:"uploading,omitempty"`
	Error     string `json:"error,omitempty"` // 最近一次上传失败原因
}

// Cache 是一个挂载的缓存。
type Cache struct {
	opt     Options
	fs      engine.FS
	p       *engine.Principal
	root    string
	itemDir string
	bs      int64
	log     *slog.Logger
	budget  *Budget
	ownBud  bool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	items   map[string]*item // 相对路径 → 条目
	pins    []string         // 固定的路径前缀（相对路径）
	closed  bool
	meta    *metaCache
	streams map[string]*streamWriter // off 模式正在写入的文件

	used atomic.Int64

	flushMu    sync.Mutex
	metaDirty  map[*item]struct{}
	flushKick  chan struct{}
	flushTimer *time.Ticker
}

// New 创建（或恢复）一个缓存。Dir 里已有的条目会被加载，未上传完的文件会重新排队上传。
func New(opt Options) (*Cache, error) {
	if opt.FS == nil {
		return nil, errors.New("vfscache: 缺少 FS")
	}
	if opt.Dir == "" {
		return nil, errors.New("vfscache: 缺少缓存目录")
	}
	root, err := vfs.CleanPath(opt.Root)
	if err != nil {
		return nil, err
	}
	if opt.Mode == "" {
		opt.Mode = ModeFull
	}
	if _, err := ParseMode(string(opt.Mode)); err != nil {
		return nil, err
	}
	if opt.BlockSize <= 0 {
		opt.BlockSize = DefaultBlockSize
	}
	if opt.WriteBackDelay <= 0 {
		opt.WriteBackDelay = DefaultWriteBackDelay
	}
	if opt.DirCacheTTL == 0 {
		opt.DirCacheTTL = DefaultDirCacheTTL
	}
	if opt.RetryMin <= 0 {
		opt.RetryMin = DefaultRetryMin
	}
	if opt.RetryMax <= 0 {
		opt.RetryMax = DefaultRetryMax
	}
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	p := opt.Principal
	if p == nil {
		p = &engine.Principal{Source: engine.SourceSystem}
	}
	itemDir := filepath.Join(opt.Dir, "items")
	if err := os.MkdirAll(itemDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建缓存目录失败: %w", err)
	}
	_ = os.Chmod(opt.Dir, 0o700)
	ctx, cancel := context.WithCancel(context.Background())
	c := &Cache{
		opt:       opt,
		fs:        opt.FS,
		p:         p,
		root:      root,
		itemDir:   itemDir,
		bs:        opt.BlockSize,
		log:       opt.Logger,
		ctx:       ctx,
		cancel:    cancel,
		items:     map[string]*item{},
		meta:      newMetaCache(opt.DirCacheTTL),
		metaDirty: map[*item]struct{}{},
		flushKick: make(chan struct{}, 1),
	}
	if opt.Budget != nil {
		c.budget = opt.Budget
	} else {
		max := opt.MaxSize
		if max <= 0 {
			max = DefaultMaxSize
		}
		c.budget = NewBudget(max)
		c.ownBud = true
	}
	if err := c.loadPins(); err != nil {
		c.log.Warn("读取固定列表失败，已忽略", "err", err)
	}
	if err := c.recover(); err != nil {
		cancel()
		return nil, err
	}
	c.budget.register(c)
	c.wg.Add(1)
	go c.flushLoop()
	c.budget.Kick()
	return c, nil
}

// Mode 返回缓存模式。
func (c *Cache) Mode() Mode { return c.opt.Mode }

// ReadOnly 表示只读挂载。
func (c *Cache) ReadOnly() bool { return c.opt.ReadOnly }

// Root 返回挂载源的统一路径。
func (c *Cache) Root() string { return c.root }

// Used 返回本缓存占用的字节数。
func (c *Cache) Used() int64 { return c.used.Load() }

// Budget 返回容量上限对象。
func (c *Cache) Budget() *Budget { return c.budget }

// unified 把相对挂载根的路径换成统一路径。
func (c *Cache) unified(rel string) string {
	if rel == "/" {
		return c.root
	}
	if c.root == "/" {
		return rel
	}
	return c.root + rel
}

// clean 校验相对路径。
func clean(rel string) (string, error) {
	return vfs.CleanPath(rel)
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// Close 停止后台任务并保存元数据。还没上传完的文件保留在缓存目录里，下次 New 同一目录时继续上传。
// 需要先上传再关闭时，先调用 Flush。
func (c *Cache) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	items := make([]*item, 0, len(c.items))
	for _, it := range c.items {
		items = append(items, it)
	}
	c.mu.Unlock()
	c.cancel()
	for _, it := range items {
		it.mu.Lock()
		if it.timer != nil {
			it.timer.Stop()
			it.timer = nil
		}
		it.mu.Unlock()
	}
	c.wg.Wait()
	c.flushMeta()
	for _, it := range items {
		it.mu.Lock()
		it.closeFileLocked(true)
		it.mu.Unlock()
	}
	c.budget.unregister(c)
	if c.ownBud {
		c.budget.Close()
	}
	return nil
}

func (c *Cache) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// ---- 固定（pin） ----

func (c *Cache) pinsFile() string { return filepath.Join(c.opt.Dir, "pins.json") }

func (c *Cache) loadPins() error {
	var pins []string
	if err := readJSON(c.pinsFile(), &pins); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, p := range pins {
		if cp, err := clean(p); err == nil {
			c.pins = append(c.pins, cp)
		}
	}
	return nil
}

func (c *Cache) savePinsLocked() error {
	return writeJSONAtomic(c.pinsFile(), c.pins)
}

// isPinnedLocked 判断 rel 是否在某个固定前缀之下（需持有 c.mu）。
func (c *Cache) isPinnedLocked(rel string) bool {
	for _, p := range c.pins {
		if vfs.IsUnder(rel, p) {
			return true
		}
	}
	return false
}

// Pins 返回固定的路径列表。
func (c *Cache) Pins() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.pins...)
}

// SetPinned 固定或取消固定 rel（文件或目录，含其下全部）。固定只是标记不淘汰；要立即把内容下载到本机，再调用 Prefetch。
// 取消固定会同时取消 rel 之下更深的固定。
func (c *Cache) SetPinned(rel string, pin bool) error {
	rel, err := clean(rel)
	if err != nil {
		return err
	}
	if pin && c.opt.Mode == ModeOff {
		return vfs.Errorf("pin", rel, vfs.ErrNotSupported, "缓存模式为 off 时不能固定")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, p := range c.pins {
		if vfs.IsUnder(p, rel) {
			continue // 去掉 rel 本身与其下的固定
		}
		out = append(out, p)
	}
	if pin {
		covered := false
		for _, p := range out {
			if vfs.IsUnder(rel, p) {
				covered = true
			}
		}
		if !covered {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	c.pins = out
	return c.savePinsLocked()
}

// ---- 失效 ----

// Invalidate 让 rel 及其下的目录列表与属性缓存失效（收到远端变更推送时调用）。
func (c *Cache) Invalidate(rel string) {
	rel, err := clean(rel)
	if err != nil {
		return
	}
	c.meta.invalidateTree(rel)
	c.meta.invalidateDir(vfs.Dir(rel))
}

// ---- 状态 ----

// ItemStatus 是一个缓存条目的状态。
type ItemStatus struct {
	Path      string    `json:"path"`
	Size      int64     `json:"size"`
	Cached    int64     `json:"cached"`
	Dirty     bool      `json:"dirty"`
	Uploading bool      `json:"uploading"`
	Pinned    bool      `json:"pinned"`
	Open      int       `json:"open"`
	Error     string    `json:"error,omitempty"`
	Retries   int       `json:"retries,omitempty"`
	NextRetry time.Time `json:"next_retry,omitempty"`
	Atime     time.Time `json:"atime"`
}

// Stats 是缓存概况。
type Stats struct {
	Mode      Mode     `json:"mode"`
	Used      int64    `json:"used"`
	Max       int64    `json:"max"`
	TotalUsed int64    `json:"total_used"` // 共享上限内全部缓存的占用
	Items     int      `json:"items"`
	Dirty     int      `json:"dirty"`
	Uploading int      `json:"uploading"`
	Failed    int      `json:"failed"`
	Pins      []string `json:"pins,omitempty"`
}

// Stats 返回概况。
func (c *Cache) Stats() Stats {
	st := Stats{Mode: c.opt.Mode, Used: c.Used(), Max: c.budget.Max(), TotalUsed: c.budget.Used()}
	for _, s := range c.Items("") {
		st.Items++
		if s.Dirty {
			st.Dirty++
		}
		if s.Uploading {
			st.Uploading++
		}
		if s.Error != "" {
			st.Failed++
		}
	}
	st.Pins = c.Pins()
	return st
}

// Items 返回 prefix（相对路径，空表示全部）之下的缓存条目，按路径排序。
func (c *Cache) Items(prefix string) []ItemStatus {
	if prefix != "" {
		if p, err := clean(prefix); err == nil {
			prefix = p
		}
	}
	c.mu.Lock()
	list := make([]*item, 0, len(c.items))
	for rel, it := range c.items {
		if prefix == "" || vfs.IsUnder(rel, prefix) {
			list = append(list, it)
		}
	}
	c.mu.Unlock()
	out := make([]ItemStatus, 0, len(list))
	for _, it := range list {
		out = append(out, c.itemStatus(it))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (c *Cache) itemStatus(it *item) ItemStatus {
	it.mu.Lock()
	s := ItemStatus{
		Path: it.m.Path, Size: it.m.Size, Cached: it.used, Dirty: it.m.Dirty, Uploading: it.uploading,
		Open: it.opens, Error: it.m.UploadErr, Retries: it.m.Retries, Atime: it.m.Atime,
	}
	if it.m.Dirty && it.m.UploadErr != "" {
		s.NextRetry = it.nextRetry
	}
	path := it.m.Path
	it.mu.Unlock()
	c.mu.Lock()
	s.Pinned = c.isPinnedLocked(path)
	c.mu.Unlock()
	return s
}

// RetryUploads 让所有上传失败的条目立即重试。
func (c *Cache) RetryUploads() {
	c.mu.Lock()
	list := make([]*item, 0, len(c.items))
	for _, it := range c.items {
		list = append(list, it)
	}
	c.mu.Unlock()
	for _, it := range list {
		it.mu.Lock()
		if it.m.Dirty && !it.uploading && it.m.UploadErr != "" {
			it.scheduleLocked(0)
		}
		it.mu.Unlock()
	}
}

func (c *Cache) emit(e Event) {
	if c.opt.OnEvent != nil {
		c.opt.OnEvent(e)
	}
}

// PendingUploads 统计缓存目录 dir（New 的 Options.Dir）里还没上传的文件数，不需要打开缓存。
func PendingUploads(dir string) (int, error) {
	ents, err := os.ReadDir(filepath.Join(dir, "items"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, de := range ents {
		if !strings.HasSuffix(de.Name(), ".json") {
			continue
		}
		var m itemMeta
		if readJSON(filepath.Join(dir, "items", de.Name()), &m) == nil && m.Dirty {
			n++
		}
	}
	return n, nil
}
