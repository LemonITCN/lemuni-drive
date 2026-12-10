// Package mount 把统一命名空间里的目录挂载成本机磁盘（docs/spec.md §9.1）。
//
// Manager 统一管理挂载：每个挂载有独立的 vfscache.Cache（缓存目录 <CacheDir>/<挂载 ID>，全部挂载共享一个容量上限），
// 再交给平台后端暴露给系统：
//
//	Linux    fuse    go-fuse（纯 Go，需要系统的 fusermount3 / fusermount）
//	macOS    nfs     本机 NFSv3 回环（go-nfs 服务只监听 127.0.0.1，只接受内核从保留端口发起的连接；普通用户可挂载，见 mount_darwin.go）
//	         fuse    已安装 FUSE-T 或 macFUSE、且程序以 cgo 编译时可选（cgofuse）
//	Windows  winfsp  WinFsp（cgofuse，无需 cgo；未安装 WinFsp 时报错并提示安装）
//	任意     webdav  只监听回环地址、随机口令的 WebDAV 服务，给系统自带的 WebDAV 客户端挂载（兜底）
//
// 挂载配置的持久化与开机恢复由守护进程负责（存数据库，启动时逐个调用 Mount）；本包只管运行时。
// 同一挂载 ID 的缓存目录跨重启保留，未上传完的文件在下次挂载时继续上传。
package mount

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

// 后端类型。
const (
	BackendAuto   = "auto"
	BackendFUSE   = "fuse"
	BackendNFS    = "nfs"
	BackendWinFsp = "winfsp"
	BackendWebDAV = "webdav"
)

// 挂载状态。
const (
	StateMounting   = "mounting"
	StateMounted    = "mounted"
	StateUnmounting = "unmounting"
	StateError      = "error"
)

// Config 是一个挂载的配置（由守护进程持久化）。
type Config struct {
	// ID 稳定标识，决定缓存目录；[A-Za-z0-9_-]{1,64}。
	ID string `json:"id"`
	// Name 显示名（也用于默认挂载点 ~/LemuniDrive/<名字> 与卷名）。
	Name string `json:"name"`
	// Source 是统一命名空间里的路径：根 "/"、某个存储 "/oss-prod"、子目录、远程服务器上的目录。
	Source string `json:"source"`
	// MountPoint 挂载点：Windows 盘符（"X:"）或空目录；空表示默认。WebDAV 后端忽略。
	MountPoint string `json:"mount_point,omitempty"`
	// Backend：auto / fuse / nfs / winfsp / webdav。
	Backend string `json:"backend,omitempty"`
	// CacheMode：full（默认）/ writes / off。
	CacheMode string `json:"cache_mode,omitempty"`
	ReadOnly  bool   `json:"read_only,omitempty"`
	// WebDAVAddr WebDAV 后端的监听地址，只允许回环地址；空为 127.0.0.1 上的随机端口。
	WebDAVAddr string `json:"webdav_addr,omitempty"`
}

// WebDAVInfo 是 WebDAV 后端的连接信息。Password 只能展示给本机所有者 / 管理员。
type WebDAVInfo struct {
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// Status 是一个挂载的运行状态。
type Status struct {
	Config
	State         string         `json:"state"`
	ActiveBackend string         `json:"active_backend,omitempty"`
	Error         string         `json:"error,omitempty"`
	MountedAt     time.Time      `json:"mounted_at,omitempty"`
	WebDAV        *WebDAVInfo    `json:"webdav,omitempty"`
	Cache         vfscache.Stats `json:"cache"`
}

// Options 是 NewManager 的参数。
type Options struct {
	FS           engine.FS
	CacheDir     string
	CacheMaxSize int64
	Logger       *slog.Logger
	// OnStatus 在挂载状态或上传状态变化时回调（事件 mount.status），不得阻塞。
	OnStatus func(Status)

	// 以下仅测试调整。
	BlockSize      int64
	WriteBackDelay time.Duration
	DirCacheTTL    time.Duration
}

// backend 是平台挂载后端。
type backend interface {
	Kind() string
	// Start 挂载并在挂载可用后返回。
	Start(ctx context.Context) error
	// Stop 卸载。force 时尽量强制卸载（有进程占用时）。
	Stop(ctx context.Context, force bool) error
	WebDAV() *WebDAVInfo
	// MountPoint 实际挂载点（WebDAV 后端为空）。
	MountPoint() string
}

type mountEntry struct {
	cfg     Config
	p       *engine.Principal
	cache   *vfscache.Cache
	be      backend
	state   string
	err     string
	at      time.Time
	cancel  context.CancelFunc // 预取等后台任务
	bgWG    sync.WaitGroup
	backend string
}

// Manager 管理全部挂载。
type Manager struct {
	opt    Options
	log    *slog.Logger
	budget *vfscache.Budget

	mu     sync.Mutex
	mounts map[string]*mountEntry
	closed bool
}

// NewManager 创建挂载管理器。
func NewManager(opt Options) (*Manager, error) {
	if opt.FS == nil {
		return nil, errors.New("mount: 缺少 FS")
	}
	if opt.CacheDir == "" {
		return nil, errors.New("mount: 缺少缓存目录")
	}
	if opt.CacheMaxSize <= 0 {
		opt.CacheMaxSize = vfscache.DefaultMaxSize
	}
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if err := os.MkdirAll(opt.CacheDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建缓存目录失败: %w", err)
	}
	return &Manager{opt: opt, log: opt.Logger, budget: vfscache.NewBudget(opt.CacheMaxSize), mounts: map[string]*mountEntry{}}, nil
}

// SetCacheMaxSize 修改缓存总上限。
func (m *Manager) SetCacheMaxSize(n int64) {
	if n > 0 {
		m.budget.SetMax(n)
	}
}

// CacheUsage 返回缓存总占用与上限。
func (m *Manager) CacheUsage() (used, max int64) { return m.budget.Used(), m.budget.Max() }

var idRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidateConfig 校验并规范化配置（不检查挂载点是否可用）。
func ValidateConfig(cfg Config) (Config, error) {
	if !idRE.MatchString(cfg.ID) {
		return cfg, fmt.Errorf("挂载 ID 只能包含字母、数字、下划线与连字符（1 到 64 个字符）")
	}
	cfg.Name = strings.TrimSpace(cfg.Name)
	if cfg.Name == "" {
		cfg.Name = cfg.ID
	}
	if err := vfs.ValidName(cfg.Name); err != nil || strings.ContainsAny(cfg.Name, `<>:"\|?*`) || len(cfg.Name) > 64 {
		return cfg, fmt.Errorf("挂载名称不合法（不能包含 / \\ : * ? \" < > | 与控制字符，最长 64 字节）")
	}
	src, err := vfs.CleanPath(cfg.Source)
	if err != nil {
		return cfg, fmt.Errorf("挂载源路径不合法: %w", err)
	}
	cfg.Source = src
	mode, err := vfscache.ParseMode(cfg.CacheMode)
	if err != nil {
		return cfg, err
	}
	cfg.CacheMode = string(mode)
	switch cfg.Backend {
	case "", BackendAuto:
		cfg.Backend = BackendAuto
	case BackendFUSE, BackendNFS, BackendWinFsp, BackendWebDAV:
	default:
		return cfg, fmt.Errorf("未知的挂载方式 %q（可选 auto、fuse、nfs、winfsp、webdav）", cfg.Backend)
	}
	if cfg.WebDAVAddr != "" {
		host, _, err := net.SplitHostPort(cfg.WebDAVAddr)
		if err != nil {
			return cfg, fmt.Errorf("WebDAV 监听地址不合法: %w", err)
		}
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return cfg, errors.New("WebDAV 兜底服务只能监听本机回环地址（127.0.0.1 / ::1）；对外访问请用「Web 端」")
		}
	}
	return cfg, nil
}

// Mount 挂载。p 是挂载所属身份（所有远端访问都以它进行，需要管理员或本机所有者）。挂载可用后返回。
func (m *Manager) Mount(ctx context.Context, p *engine.Principal, cfg Config) (Status, error) {
	cfg, err := ValidateConfig(cfg)
	if err != nil {
		return Status{}, err
	}
	if p == nil {
		return Status{}, errors.New("mount: 缺少身份")
	}
	kind := cfg.Backend
	if kind == BackendAuto {
		kind = autoBackend()
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Status{}, errors.New("挂载管理器已关闭")
	}
	if _, ok := m.mounts[cfg.ID]; ok {
		m.mu.Unlock()
		return Status{}, fmt.Errorf("挂载 %s 已存在", cfg.ID)
	}
	for _, e := range m.mounts {
		if cfg.MountPoint != "" && samePath(e.cfg.MountPoint, cfg.MountPoint) {
			m.mu.Unlock()
			return Status{}, fmt.Errorf("挂载点 %s 已被挂载 %s 使用", cfg.MountPoint, e.cfg.ID)
		}
	}
	ent := &mountEntry{cfg: cfg, p: p, state: StateMounting, backend: kind}
	m.mounts[cfg.ID] = ent
	m.mu.Unlock()

	fail := func(err error) (Status, error) {
		m.mu.Lock()
		delete(m.mounts, cfg.ID)
		m.mu.Unlock()
		if ent.cache != nil {
			ent.cache.Close()
		}
		st := m.statusOf(ent)
		st.State, st.Error = StateError, err.Error()
		m.notify(st)
		return st, err
	}

	if kind != BackendWebDAV && cfg.MountPoint == "" {
		mp, err := DefaultMountPoint(cfg.Name)
		if err != nil {
			return fail(err)
		}
		cfg.MountPoint = mp
		ent.cfg.MountPoint = mp
	}
	mode := vfscache.Mode(cfg.CacheMode)
	if mode == vfscache.ModeOff && kind == BackendNFS && !cfg.ReadOnly {
		// NFS 每次写请求都会重新打开文件，off 模式的「只能顺序整体写」无法满足。
		m.log.Info("NFS 挂载不支持缓存模式 off，已改用 writes", "mount", cfg.ID)
		mode = vfscache.ModeWrites
	}
	cache, err := vfscache.New(vfscache.Options{
		FS: m.opt.FS, Principal: p, Root: cfg.Source,
		Dir:  filepath.Join(m.opt.CacheDir, cfg.ID),
		Mode: mode, ReadOnly: cfg.ReadOnly, Budget: m.budget,
		BlockSize: m.opt.BlockSize, WriteBackDelay: m.opt.WriteBackDelay, DirCacheTTL: m.opt.DirCacheTTL,
		Logger:  m.log.With("mount", cfg.ID),
		OnEvent: func(vfscache.Event) { m.notifyID(cfg.ID) },
	})
	if err != nil {
		return fail(err)
	}
	ent.cache = cache
	// 先确认挂载源存在且是目录，免得挂上一个打不开的盘。
	if a, err := cache.Stat(ctx, "/"); err != nil {
		return fail(fmt.Errorf("挂载源不可用: %w", err))
	} else if !a.IsDir {
		return fail(fmt.Errorf("挂载源 %s 不是目录", cfg.Source))
	}
	be, err := newBackend(kind, ent.cfg, cache, m.log.With("mount", cfg.ID))
	if err != nil {
		return fail(err)
	}
	if err := be.Start(ctx); err != nil {
		return fail(err)
	}
	m.mu.Lock()
	ent.be = be
	ent.state = StateMounted
	ent.at = time.Now()
	m.mu.Unlock()
	st := m.statusOf(ent)
	m.notify(st)
	m.log.Info("已挂载", "mount", cfg.ID, "source", cfg.Source, "backend", be.Kind(), "mount_point", be.MountPoint())
	return st, nil
}

// Unmount 卸载：先卸载系统挂载，再在 ctx 期限内上传待上传的文件，最后关闭缓存。
// 期限内没上传完的文件保留在缓存目录里，下次挂载同一 ID 时继续上传。
func (m *Manager) Unmount(ctx context.Context, id string, force bool) error {
	m.mu.Lock()
	ent, ok := m.mounts[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("挂载 %s 不存在", id)
	}
	if ent.state != StateMounted {
		m.mu.Unlock()
		return fmt.Errorf("挂载 %s 正在%s", id, map[string]string{StateMounting: "挂载", StateUnmounting: "卸载"}[ent.state])
	}
	ent.state = StateUnmounting
	m.mu.Unlock()
	m.notify(m.statusOf(ent))

	if err := ent.be.Stop(ctx, force); err != nil {
		m.mu.Lock()
		ent.state = StateMounted
		ent.err = err.Error()
		m.mu.Unlock()
		m.notify(m.statusOf(ent))
		return err
	}
	if ent.cancel != nil {
		ent.cancel()
	}
	ent.bgWG.Wait()
	if n, err := ent.cache.Flush(ctx); err != nil {
		m.log.Warn("卸载时仍有文件未上传，下次挂载时继续", "mount", id, "pending", n, "err", err)
	}
	ent.cache.Close()
	m.mu.Lock()
	delete(m.mounts, id)
	m.mu.Unlock()
	st := m.statusOf(ent)
	st.State = "unmounted"
	m.notify(st)
	m.log.Info("已卸载", "mount", id)
	return nil
}

// List 返回全部挂载状态（按 ID 排序）。
func (m *Manager) List() []Status {
	m.mu.Lock()
	ents := make([]*mountEntry, 0, len(m.mounts))
	for _, e := range m.mounts {
		ents = append(ents, e)
	}
	m.mu.Unlock()
	out := make([]Status, 0, len(ents))
	for _, e := range ents {
		out = append(out, m.statusOf(e))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Get 返回一个挂载的状态。
func (m *Manager) Get(id string) (Status, bool) {
	m.mu.Lock()
	e, ok := m.mounts[id]
	m.mu.Unlock()
	if !ok {
		return Status{}, false
	}
	return m.statusOf(e), true
}

func (m *Manager) statusOf(e *mountEntry) Status {
	m.mu.Lock()
	st := Status{Config: e.cfg, State: e.state, Error: e.err, MountedAt: e.at, ActiveBackend: e.backend}
	be, cache := e.be, e.cache
	m.mu.Unlock()
	if be != nil {
		st.WebDAV = be.WebDAV()
		if mp := be.MountPoint(); mp != "" {
			st.MountPoint = mp
		}
	}
	if cache != nil {
		st.Cache = cache.Stats()
	}
	return st
}

func (m *Manager) notify(st Status) {
	if m.opt.OnStatus != nil {
		m.opt.OnStatus(st)
	}
}

func (m *Manager) notifyID(id string) {
	if m.opt.OnStatus == nil {
		return
	}
	if st, ok := m.Get(id); ok {
		m.opt.OnStatus(st)
	}
}

func (m *Manager) entry(id string) (*mountEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.mounts[id]
	if !ok || e.cache == nil {
		return nil, fmt.Errorf("挂载 %s 不存在", id)
	}
	return e, nil
}

// Items 返回挂载里 prefix（相对挂载根）之下的缓存条目状态。
func (m *Manager) Items(id, prefix string) ([]vfscache.ItemStatus, error) {
	e, err := m.entry(id)
	if err != nil {
		return nil, err
	}
	return e.cache.Items(prefix), nil
}

// Free 释放挂载里 rel（相对挂载根）的缓存并取消固定。
func (m *Manager) Free(id, rel string) (vfscache.FreeResult, error) {
	e, err := m.entry(id)
	if err != nil {
		return vfscache.FreeResult{}, err
	}
	return e.cache.Free(rel)
}

// Pin 固定或取消固定 rel；固定后在后台把内容完整下载到本机。
func (m *Manager) Pin(id, rel string, pin bool) error {
	e, err := m.entry(id)
	if err != nil {
		return err
	}
	if err := e.cache.SetPinned(rel, pin); err != nil {
		return err
	}
	if pin {
		m.prefetch(e, rel)
	}
	return nil
}

func (m *Manager) prefetch(e *mountEntry, rel string) {
	m.mu.Lock()
	if e.state != StateMounted {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	prev := e.cancel
	e.cancel = func() {
		cancel()
		if prev != nil {
			prev()
		}
	}
	e.bgWG.Add(1)
	m.mu.Unlock()
	go func() {
		defer e.bgWG.Done()
		defer cancel()
		if err := e.cache.Prefetch(ctx, rel); err != nil && !errors.Is(err, context.Canceled) {
			m.log.Warn("固定后下载失败", "mount", e.cfg.ID, "path", rel, "err", err)
		}
		m.notifyID(e.cfg.ID)
	}()
}

// covering 返回覆盖统一路径 p 的挂载与对应的相对路径。
func (m *Manager) covering(p string) ([]*mountEntry, []string, error) {
	p, err := vfs.CleanPath(p)
	if err != nil {
		return nil, nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var ents []*mountEntry
	var rels []string
	for _, e := range m.mounts {
		if e.cache == nil || e.state != StateMounted {
			continue
		}
		src := e.cfg.Source
		if !vfs.IsUnder(p, src) {
			continue
		}
		rel := "/"
		if src == "/" {
			rel = p
		} else if p != src {
			rel = strings.TrimPrefix(p, src)
		}
		ents = append(ents, e)
		rels = append(rels, rel)
	}
	return ents, rels, nil
}

// FreePath 按统一路径释放缓存（MCP free_space 用）：作用于覆盖该路径的全部挂载。
func (m *Manager) FreePath(p string) (vfscache.FreeResult, error) {
	ents, rels, err := m.covering(p)
	if err != nil {
		return vfscache.FreeResult{}, err
	}
	if len(ents) == 0 {
		return vfscache.FreeResult{}, fmt.Errorf("路径 %s 不在任何挂载里", p)
	}
	var total vfscache.FreeResult
	for i, e := range ents {
		r, err := e.cache.Free(rels[i])
		if err != nil {
			return total, err
		}
		total.Freed += r.Freed
		total.Items += r.Items
		total.Skipped += r.Skipped
	}
	return total, nil
}

// PinPath 按统一路径固定 / 取消固定（MCP pin 用）。
func (m *Manager) PinPath(p string, pin bool) error {
	ents, rels, err := m.covering(p)
	if err != nil {
		return err
	}
	if len(ents) == 0 {
		return fmt.Errorf("路径 %s 不在任何挂载里", p)
	}
	for i, e := range ents {
		if err := m.Pin(e.cfg.ID, rels[i], pin); err != nil {
			return err
		}
	}
	return nil
}

// Invalidate 让统一路径 p 在全部挂载里的目录与属性缓存失效（收到 fs.changed 时调用）。
func (m *Manager) Invalidate(p string) {
	ents, rels, err := m.covering(p)
	if err != nil {
		return
	}
	for i, e := range ents {
		e.cache.Invalidate(rels[i])
	}
}

// RetryUploads 让挂载里上传失败的文件立即重试。
func (m *Manager) RetryUploads(id string) error {
	e, err := m.entry(id)
	if err != nil {
		return err
	}
	e.cache.RetryUploads()
	return nil
}

// DeleteCache 删除一个（已卸载的）挂载的缓存目录。有未上传的文件时拒绝，除非 force。
func (m *Manager) DeleteCache(id string, force bool) error {
	if !idRE.MatchString(id) {
		return errors.New("挂载 ID 不合法")
	}
	m.mu.Lock()
	_, mounted := m.mounts[id]
	m.mu.Unlock()
	if mounted {
		return fmt.Errorf("挂载 %s 仍在使用，先卸载", id)
	}
	dir := filepath.Join(m.opt.CacheDir, id)
	if !force {
		pending, err := vfscache.PendingUploads(dir)
		if err != nil {
			return err
		}
		if pending > 0 {
			return fmt.Errorf("挂载 %s 还有 %d 个文件没有上传", id, pending)
		}
	}
	return os.RemoveAll(dir)
}

// Close 卸载全部挂载（每个最多等待 ctx 期限内的上传）。
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	ids := make([]string, 0, len(m.mounts))
	for id := range m.mounts {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	var first error
	for _, id := range ids {
		if err := m.Unmount(ctx, id, true); err != nil && first == nil {
			first = err
		}
	}
	m.budget.Close()
	return first
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if isCaseInsensitiveOS() {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// prepareDirMountPoint 准备目录挂载点：不存在则创建（0700）；存在则必须是空目录。
func prepareDirMountPoint(mp string) error {
	fi, err := os.Stat(mp)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(mp, 0o700)
	}
	if err != nil {
		return fmt.Errorf("挂载点不可用: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("挂载点 %s 不是目录", mp)
	}
	f, err := os.Open(mp)
	if err != nil {
		return fmt.Errorf("挂载点不可用: %w", err)
	}
	defer f.Close()
	if names, _ := f.Readdirnames(1); len(names) > 0 {
		return fmt.Errorf("挂载点 %s 不是空目录（为了不遮住已有文件，只能挂载到空目录）", mp)
	}
	return nil
}

// defaultUnixMountPoint 返回 ~/LemuniDrive/<名字>。
func defaultUnixMountPoint(name string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("找不到用户主目录: %w", err)
	}
	return filepath.Join(home, "LemuniDrive", name), nil
}

// BackendInfo 描述一种后端在本机是否可用。
type BackendInfo struct {
	Kind      string `json:"kind"`
	Available bool   `json:"available"`
	Default   bool   `json:"default,omitempty"`
	Reason    string `json:"reason,omitempty"` // 不可用的原因与解决办法
}
