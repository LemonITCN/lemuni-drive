package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/netsafe"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 默认值。
const (
	// DefaultSyncCopyLimit 超过这个大小的复制（走读写兜底时）转为传输任务（spec §8.1）。
	DefaultSyncCopyLimit = 64 << 20
	// DefaultTrashDays 回收站默认保留天数（spec §8.3）。
	DefaultTrashDays = 30
	// MaxEditSize 是 Edit 读改写的文件上限（与 MCP read_file 一致）。
	MaxEditSize = 10 << 20
	// MaxTreeDepth / MaxTreeEntries 是递归遍历的默认上限（spec §12.5）。
	MaxTreeDepth   = 10
	MaxTreeEntries = 100000
	// DefaultLinkExpiry / MaxLinkExpiry 是直链有效期（spec §12.3）。
	DefaultLinkExpiry = 15 * time.Minute
	MaxLinkExpiry     = 7 * 24 * time.Hour

	// SettingTrashDays 是回收站保留天数的设置键（值为整数；0 表示删除不进回收站）。
	SettingTrashDays = "trash.retention_days"
	// StorageOptTrashDays 是存储级回收站保留天数（storages.options 里的键，覆盖全局设置）。
	StorageOptTrashDays = "trash_days"
	// StorageOptConcurrency 是存储级传输并发（storages.options 里的键）。
	StorageOptConcurrency = "concurrency"

	recordTTL = 5 * time.Second
)

// RemoteStorage 是远程服务器上当前账号可见的一个存储。
type RemoteStorage struct {
	Name     string
	Driver   string
	Status   string
	ReadOnly bool
	HiddenAI bool
	// Perm 是该账号在服务器上对这个存储的权限（服务器的 my_perm）；PermNone 按 read 处理。
	Perm Perm
}

// RemoteProvider 由 internal/remote 实现：把远程 LemuniDrive 服务器上的存储接进统一命名空间（spec §11）。
// 远程服务器本身的记录（名字、状态）在 store.remotes 表里，引擎直接读；服务器上的存储列表与连接由它提供。
type RemoteProvider interface {
	// Storages 返回服务器上该账号可见的存储（实现方自行缓存，权限变化在下次列表时生效）。
	Storages(ctx context.Context, remoteID int64) ([]RemoteStorage, error)
	// Open 打开服务器上的一个存储（经服务器中转）。返回的 Storage 由引擎缓存，直到 InvalidateRemote。
	Open(ctx context.Context, remoteID int64, storage string) (vfs.Storage, vfs.Features, error)
}

// Options 是引擎的依赖与参数。
type Options struct {
	Store *store.Store
	Audit *audit.Log // 为 nil 时不记审计（只用于测试）
	Log   *slog.Logger
	// SpoolDir 上传暂存目录（<数据目录>/spool）；为空时用系统临时目录。
	SpoolDir string
	// CacheDir 驱动私有缓存的根目录，每个存储一个子目录 <CacheDir>/<存储 ID>。为空时不提供。
	CacheDir string
	// AllowedLocalRoots 返回 local 驱动允许的根目录（管理员设置）；为 nil 时不限制。
	AllowedLocalRoots func() []string
	// HTTPClient / Dial 为驱动提供出站连接；为 nil 时用 netsafe。
	HTTPClient func(adminOwned bool) *http.Client
	Dial       func(adminOwned bool) func(ctx context.Context, network, addr string) (net.Conn, error)
	// Remote 远程服务器提供者（可为 nil）。
	Remote RemoteProvider
	// SyncCopyLimit 见 DefaultSyncCopyLimit。
	SyncCopyLimit int64
}

// Engine 是存储引擎，实现 FS、Storages、Trash、Events。
type Engine struct {
	opt Options
	st  *store.Store
	au  *audit.Log
	log *slog.Logger

	mu        sync.Mutex
	insts     map[int64]*instance
	remotes   map[string]*instance // "r<remoteID>/<小写存储名>"
	recs      []*store.Storage
	recsAt    time.Time
	recsDirty bool

	tasksMu sync.RWMutex
	tasks   Tasks

	bus    *bus
	logins *loginManager

	closeOnce sync.Once
	stop      chan struct{}

	hooksMu     sync.Mutex
	closeHooks  []func()           // OnClose 注册的回调（hooks.go）
	changeHooks []func(dir string) // OnChange 注册的回调（hooks.go）
	hooksRan    bool
}

var (
	_ FS       = (*Engine)(nil)
	_ Storages = (*storagesAPI)(nil)
	_ Trash    = (*trashAPI)(nil)
	_ Events   = (*bus)(nil)
)

// New 创建引擎。
func New(opt Options) (*Engine, error) {
	if opt.Store == nil {
		return nil, errors.New("engine: 需要 Store")
	}
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.SyncCopyLimit <= 0 {
		opt.SyncCopyLimit = DefaultSyncCopyLimit
	}
	if opt.HTTPClient == nil {
		opt.HTTPClient = netsafe.DriverHTTPClient
	}
	if opt.Dial == nil {
		opt.Dial = netsafe.DriverDial
	}
	if opt.SpoolDir != "" {
		if err := os.MkdirAll(opt.SpoolDir, 0o700); err != nil {
			return nil, fmt.Errorf("创建暂存目录失败：%w", err)
		}
	}
	e := &Engine{
		opt: opt, st: opt.Store, au: opt.Audit, log: opt.Log,
		insts: map[int64]*instance{}, remotes: map[string]*instance{},
		bus: newBus(), stop: make(chan struct{}),
	}
	e.logins = newLoginManager(e)
	return e, nil
}

// Close 关闭全部存储实例与后台循环。
func (e *Engine) Close() error {
	e.closeOnce.Do(func() { close(e.stop) })
	e.runCloseHooks()
	e.mu.Lock()
	insts := make([]*instance, 0, len(e.insts)+len(e.remotes))
	for _, in := range e.insts {
		insts = append(insts, in)
	}
	for _, in := range e.remotes {
		insts = append(insts, in)
	}
	e.insts, e.remotes = map[int64]*instance{}, map[string]*instance{}
	e.mu.Unlock()
	for _, in := range insts {
		in.close()
	}
	e.logins.closeAll()
	return nil
}

// Storages 返回存储实例管理接口。
func (e *Engine) Storages() Storages { return &storagesAPI{e} }

// Trash 返回回收站接口。
func (e *Engine) Trash() Trash { return &trashAPI{e} }

// Events 返回事件总线。
func (e *Engine) Events() Events { return e.bus }

// SetTasks 注入传输任务实现（internal/transfer），跨存储与递归的移动 / 复制经它创建任务。
func (e *Engine) SetTasks(t Tasks) {
	e.tasksMu.Lock()
	e.tasks = t
	e.tasksMu.Unlock()
}

func (e *Engine) taskSvc() Tasks {
	e.tasksMu.RLock()
	defer e.tasksMu.RUnlock()
	return e.tasks
}

// Store 返回元数据库（transfer / jobs 使用）。
func (e *Engine) Store() *store.Store { return e.st }

// SpoolDir 返回暂存目录。
func (e *Engine) SpoolDir() string {
	if e.opt.SpoolDir != "" {
		return e.opt.SpoolDir
	}
	return os.TempDir()
}

// Invalidate 让引擎重新读取存储记录（其他模块直接改了 storages 表之后调用）。
func (e *Engine) Invalidate() {
	e.mu.Lock()
	e.recsDirty = true
	e.mu.Unlock()
}

// InvalidateRemote 关闭某个远程服务器下已打开的存储实例（服务器被删除、重新登录、存储列表变化时由 remote 调用）。
func (e *Engine) InvalidateRemote(remoteID int64) {
	prefix := "r" + strconv.FormatInt(remoteID, 10) + "/"
	e.mu.Lock()
	var closing []*instance
	for k, in := range e.remotes {
		if strings.HasPrefix(k, prefix) {
			closing = append(closing, in)
			delete(e.remotes, k)
		}
	}
	e.mu.Unlock()
	for _, in := range closing {
		in.close()
	}
}

// Run 运行后台维护（回收站到期清理、过期交互授权清理），直到 ctx 结束或 Close。
func (e *Engine) Run(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	e.maintain(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.stop:
			return
		case <-t.C:
			e.maintain(ctx)
		}
	}
}

func (e *Engine) maintain(ctx context.Context) {
	if n, err := e.PurgeExpiredTrash(ctx); err != nil {
		e.log.Warn("回收站到期清理失败", "error", err)
	} else if n > 0 {
		e.log.Info("回收站到期清理", "count", n)
	}
	_ = e.st.DeleteExpiredPendingAuth(ctx, e.st.Now())
	e.logins.sweep()
}

// ---------- 存储记录缓存 ----------

func (e *Engine) records(ctx context.Context) ([]*store.Storage, error) {
	e.mu.Lock()
	if !e.recsDirty && e.recs != nil && time.Since(e.recsAt) < recordTTL {
		r := e.recs
		e.mu.Unlock()
		return r, nil
	}
	e.mu.Unlock()
	zero := int64(0)
	recs, err := e.st.ListStorages(ctx, store.StorageFilter{RemoteID: &zero})
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	e.recs, e.recsAt, e.recsDirty = recs, time.Now(), false
	e.mu.Unlock()
	return recs, nil
}

func (e *Engine) recordByName(ctx context.Context, name string) (*store.Storage, error) {
	recs, err := e.records(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range recs {
		if strings.EqualFold(r.Name, name) {
			return r, nil
		}
	}
	return nil, nil
}

func (e *Engine) recordByID(ctx context.Context, id int64) (*store.Storage, error) {
	recs, err := e.records(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range recs {
		if r.ID == id {
			return r, nil
		}
	}
	return nil, nil
}

// fingerprint 是决定实例是否需要重开的配置指纹（驱动、配置、密钥）。
func fingerprint(r *store.Storage) string {
	h := sha256.New()
	h.Write([]byte(r.Driver))
	h.Write([]byte{0})
	b, _ := json.Marshal(r.Config)
	h.Write(b)
	h.Write([]byte{0})
	keys := make([]string, 0, len(r.Secrets))
	for k := range r.Secrets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write([]byte(r.Secrets[k]))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// instanceFor 返回存储记录对应的实例（配置变化时关闭旧实例换新）。
func (e *Engine) instanceFor(r *store.Storage) (*instance, error) {
	fp := fingerprint(r)
	e.mu.Lock()
	in := e.insts[r.ID]
	if in != nil && in.fp == fp {
		in.updateRecord(r)
		e.mu.Unlock()
		return in, nil
	}
	drv, ok := vfs.Lookup(r.Driver)
	if !ok {
		e.mu.Unlock()
		return nil, vfs.Errorf("open", "", vfs.ErrUnavailable, "驱动 %s 不可用（本版本未包含）", r.Driver)
	}
	nin := newInstance(e, r, drv, fp)
	e.insts[r.ID] = nin
	e.mu.Unlock()
	if in != nil {
		in.close()
	}
	return nin, nil
}

func (e *Engine) dropInstance(id int64) {
	e.mu.Lock()
	in := e.insts[id]
	delete(e.insts, id)
	e.recsDirty = true
	e.mu.Unlock()
	if in != nil {
		in.close()
	}
}

func (e *Engine) remoteInstance(ctx context.Context, rem *store.Remote, rs RemoteStorage) (*instance, error) {
	if e.opt.Remote == nil {
		return nil, vfs.Errorf("open", "", vfs.ErrUnavailable, "远程服务器功能不可用")
	}
	key := "r" + strconv.FormatInt(rem.ID, 10) + "/" + strings.ToLower(rs.Name)
	e.mu.Lock()
	in := e.remotes[key]
	if in == nil {
		in = newRemoteInstance(e, rem, rs)
		e.remotes[key] = in
	} else {
		in.updateRemote(rem, rs)
	}
	e.mu.Unlock()
	return in, nil
}

// ---------- 实例 ----------

type instance struct {
	e  *Engine
	fp string

	mu      sync.Mutex
	rec     *store.Storage
	drv     vfs.Driver
	info    vfs.DriverInfo
	feats   vfs.Features
	st      vfs.Storage
	closed  bool
	status  string
	message string

	// 远程存储
	remote     *store.Remote
	remoteName string // 服务器上的存储名
	remotePerm Perm

	// dirs 是目录列表缓存（listcache.go），随实例重建而丢弃。
	dirs dirCache
}

func newInstance(e *Engine, r *store.Storage, drv vfs.Driver, fp string) *instance {
	in := &instance{e: e, fp: fp, rec: r, drv: drv, info: drv.Info(), status: r.Status, message: r.StatusMsg}
	in.feats = drv.Features(in.config())
	return in
}

func newRemoteInstance(e *Engine, rem *store.Remote, rs RemoteStorage) *instance {
	in := &instance{e: e}
	in.updateRemote(rem, rs)
	return in
}

func (in *instance) updateRemote(rem *store.Remote, rs RemoteStorage) {
	in.mu.Lock()
	defer in.mu.Unlock()
	perm := rs.Perm
	if perm == PermNone {
		perm = PermRead
	}
	status := rs.Status
	if status == "" {
		status = "ok"
	}
	if rem.Status != "" && rem.Status != "ok" {
		status = rem.Status
	}
	in.remote, in.remoteName, in.remotePerm = rem, rs.Name, perm
	in.rec = &store.Storage{Name: rs.Name, Driver: rs.Driver, RemoteID: rem.ID, ReadOnly: rs.ReadOnly, HiddenAI: rs.HiddenAI, Status: status}
	if in.info.ID == "" {
		in.info = vfs.DriverInfo{ID: "lemuni", Name: "LemuniDrive 服务器", NameEN: "LemuniDrive server", Group: "lemuni", Network: true}
	}
	in.status = status
}

func (in *instance) updateRecord(r *store.Storage) {
	in.mu.Lock()
	in.rec = r
	if in.status == "" {
		in.status = r.Status
	}
	in.mu.Unlock()
}

func (in *instance) record() *store.Storage {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.rec
}

func (in *instance) features() vfs.Features {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.feats
}

func (in *instance) isRemote() bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.remote != nil
}

// config 返回解密后的完整配置（明文配置 + 密钥字段）。
func (in *instance) config() vfs.Config {
	cfg := vfs.Config{}
	for k, v := range in.rec.Config {
		cfg[k] = v
	}
	for k, v := range in.rec.Secrets {
		cfg[k] = v
	}
	return cfg
}

func (in *instance) statusOf() (string, string) {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.rec != nil && in.rec.Disabled {
		return "disabled", ""
	}
	if in.status == "" {
		return "ok", ""
	}
	return in.status, in.message
}

// storage 返回驱动实例；第一次调用时才打开（懒连接）。
func (in *instance) storage(ctx context.Context) (vfs.Storage, error) {
	in.mu.Lock()
	if in.closed {
		in.mu.Unlock()
		return nil, vfs.Errorf("open", "", vfs.ErrUnavailable, "存储实例已关闭，请重试")
	}
	if in.st != nil {
		st := in.st
		in.mu.Unlock()
		return st, nil
	}
	if in.rec != nil && in.rec.Disabled {
		in.mu.Unlock()
		return nil, vfs.Errorf("open", "", vfs.ErrUnavailable, "存储已停用")
	}
	if in.remote != nil {
		rid, name := in.remote.ID, in.remoteName
		in.mu.Unlock()
		st, feats, err := in.e.opt.Remote.Open(ctx, rid, name)
		if err != nil {
			in.noteErr(err)
			return nil, err
		}
		in.mu.Lock()
		if in.closed {
			in.mu.Unlock()
			_ = st.Close()
			return nil, vfs.Errorf("open", "", vfs.ErrUnavailable, "存储实例已关闭，请重试")
		}
		if in.st == nil {
			in.st, in.feats = st, feats
		} else {
			_ = st.Close()
		}
		st = in.st
		in.mu.Unlock()
		return st, nil
	}
	rec := in.rec
	cfg := in.config()
	deps := in.e.depsFor(rec, in.info)
	in.mu.Unlock()

	st, err := in.drv.Open(ctx, cfg, deps)
	if err != nil {
		if errors.Is(err, vfs.ErrAuthExpired) {
			in.setStatus("auth_expired", safeMsg(err))
		} else if !errors.Is(err, context.Canceled) {
			in.setStatus("error", safeMsg(err))
		}
		return nil, err
	}
	in.mu.Lock()
	if in.closed {
		in.mu.Unlock()
		_ = st.Close()
		return nil, vfs.Errorf("open", "", vfs.ErrUnavailable, "存储实例已关闭，请重试")
	}
	if in.st == nil {
		in.st = st
	} else {
		_ = st.Close()
	}
	st = in.st
	wasErr := in.status == "error"
	in.mu.Unlock()
	if wasErr {
		in.setStatus("ok", "")
	}
	return st, nil
}

func (in *instance) close() {
	in.mu.Lock()
	st := in.st
	in.st, in.closed = nil, true
	in.mu.Unlock()
	if st != nil {
		_ = st.Close()
	}
}

// noteErr 按操作结果更新存储状态：凭据失效 → auth_expired；成功 → 从 auth_expired / error 恢复为 ok。
func (in *instance) noteErr(err error) {
	in.mu.Lock()
	cur := in.status
	in.mu.Unlock()
	switch {
	case err == nil:
		if cur == "auth_expired" || cur == "error" {
			in.setStatus("ok", "")
		}
	case errors.Is(err, vfs.ErrAuthExpired):
		if cur != "auth_expired" {
			in.setStatus("auth_expired", "登录已失效，请重新登录该存储")
		}
	}
}

func (in *instance) setStatus(status, msg string) {
	in.mu.Lock()
	if in.status == status && in.message == msg {
		in.mu.Unlock()
		return
	}
	in.status, in.message = status, msg
	rec, remote := in.rec, in.remote
	in.mu.Unlock()
	if remote != nil || rec == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := in.e.st.SetStorageStatus(ctx, rec.ID, status, msg); err != nil && !errors.Is(err, store.ErrNotFound) {
		in.e.log.Warn("更新存储状态失败", "storage", rec.Name, "error", err)
	}
	in.e.Invalidate()
	in.e.bus.Publish(Event{Type: "storage.status", UserID: rec.OwnerID, Data: map[string]any{
		"id": rec.ID, "name": rec.Name, "status": status, "message": msg,
	}})
}

// depsFor 构造驱动依赖。
func (e *Engine) depsFor(rec *store.Storage, info vfs.DriverInfo) vfs.Deps {
	adminOwned := e.ownerIsAdmin(rec.OwnerID)
	d := vfs.Deps{
		HTTPClient: e.opt.HTTPClient(adminOwned),
		Dial:       e.opt.Dial(adminOwned),
		SpoolDir:   e.SpoolDir(),
		Log:        e.log.With("storage", rec.Name, "driver", rec.Driver),
		AdminOwned: adminOwned,
	}
	if e.opt.AllowedLocalRoots != nil {
		d.AllowedLocalRoots = e.opt.AllowedLocalRoots()
	}
	if e.opt.CacheDir != "" && rec.ID > 0 {
		dir := filepath.Join(e.opt.CacheDir, strconv.FormatInt(rec.ID, 10))
		if err := os.MkdirAll(dir, 0o700); err == nil {
			d.CacheDir = dir
		}
	}
	if rec.ID > 0 {
		id := rec.ID
		secretKeys := map[string]bool{}
		for _, k := range info.SecretKeys() {
			secretKeys[k] = true
		}
		d.SaveConfig = func(ctx context.Context, changed map[string]any) error {
			if err := e.st.MergeStorageConfig(ctx, id, changed, secretKeys); err != nil {
				return err
			}
			// 只更新缓存的记录，不重开实例（驱动已经在用新凭据）
			if fresh, err := e.st.StorageByID(ctx, id); err == nil {
				e.mu.Lock()
				if in := e.insts[id]; in != nil {
					in.fp = fingerprint(fresh)
					in.mu.Lock()
					in.rec = fresh
					in.mu.Unlock()
				}
				e.recsDirty = true
				e.mu.Unlock()
			}
			return nil
		}
	}
	return d
}

// ownerIsAdmin 判断存储所有者是否是管理员（本机所有者算管理员）。
func (e *Engine) ownerIsAdmin(ownerID int64) bool {
	if ownerID == 0 {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u, err := e.st.UserByID(ctx, ownerID)
	return err == nil && u.IsAdmin
}

// safeMsg 给出可以写进状态说明的错误文字：vfs.Error 的 Message（驱动保证不含凭据），否则只给分类。
func safeMsg(err error) string {
	var ve *vfs.Error
	if errors.As(err, &ve) && ve.Message != "" {
		return ve.Message
	}
	if k := vfs.KindOf(err); k != nil {
		return kindText(k)
	}
	return "连接失败"
}

func kindText(k error) string {
	switch k {
	case vfs.ErrNotExist:
		return "不存在"
	case vfs.ErrExist:
		return "已存在"
	case vfs.ErrPermission:
		return "没有权限"
	case vfs.ErrAuthExpired:
		return "登录已失效，请重新登录该存储"
	case vfs.ErrRateLimited:
		return "请求过于频繁"
	case vfs.ErrQuotaExceeded:
		return "空间不足"
	case vfs.ErrNotSupported:
		return "该存储不支持此操作"
	case vfs.ErrInvalidConfig:
		return "配置不正确"
	case vfs.ErrUnavailable:
		return "存储暂时不可用"
	}
	return k.Error()
}
