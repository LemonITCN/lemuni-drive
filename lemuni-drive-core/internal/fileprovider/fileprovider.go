// Package fileprovider 是系统级占位（docs/spec.md §9.2）在守护进程一侧的公共部分：给 macOS File Provider 扩展
// 与 Windows Cloud Files 同步根提供「稳定条目标识 + 版本号 + 增量变更」，详见 docs/desktop.md §9。
//
// 概念：
//   - 根（root）：一个统一命名空间目录（一个存储、存储里的子目录或远程服务器上的目录），对应 File Provider 的一个
//     域（domain）/ Cloud Files 的一个同步根。根下的路径用「根内相对路径」（rel，/ 开头，根自身为 /）。
//   - 条目标识（id）：驱动给出内部 ID（百度 fs_id、阿里云盘 file_id）时由「存储名 + 驱动 ID」派生，改名移动后不变；
//     否则由统一路径派生，改名移动表现为「删除旧条目 + 新增条目」。根自身固定为 root。
//   - 版本：内容版本（大小 + 修改时间，修改时间未知时用后端哈希 / ETag）与元数据版本（内容版本 + 名字 + 父目录）。
//   - 工作集：客户端列过（enumerate）的目录记为「跟踪目录」，只对它们生成变更；30 天没再列过的目录不再跟踪。
//   - 变更日志：扫描跟踪目录时与上次结果比对，差异写进持久化的变更日志（自增序号）。扫描由三件事触发：
//     引擎的 fs.changed 事件（经本机写入时立即知道）、定期全量比对（发现在别处发生的修改）、客户端列目录。
//   - 同步锚点：v1.<纪元>.<序号>。纪元在根新建（或变更日志重建）时随机生成；锚点的纪元不符或早于已清理的序号时
//     返回 ErrAnchorExpired，客户端应丢弃本地状态重新全量枚举（File Provider 的 syncAnchorExpired）。
//
// 数据放在数据目录的 fileprovider.db（独立的 SQLite 文件，不进元数据库与其快照：变更日志写入频繁、可以随时重建）。
// 所有操作以构造时给定的身份（本机所有者）经 engine.FS 完成，权限与审计仍在引擎里。
package fileprovider

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// RootID 是根目录自身的条目标识（File Provider 的 rootContainer）。
const RootID = "root"

// EventChanged 是某个根有了新变更时发到事件总线的事件类型（界面据此通知系统重新枚举）。
const EventChanged = "fp.changed"

// 默认参数。
const (
	DefaultRescanInterval = 10 * time.Minute
	DefaultTick           = time.Minute
	DefaultScanBatch      = 20
	DefaultTrackTTL       = 30 * 24 * time.Hour
	DefaultRetention      = 30 * 24 * time.Hour
	DefaultMaxChanges     = 50000
	DefaultDebounce       = time.Second
	// MaxDirEntries 是单个目录扫描的条目上限（与 spec §12.5 的递归上限一致）。
	MaxDirEntries = engine.MaxTreeEntries
	// MaxPage 是列表与变更接口的单页上限。
	MaxPage = 1000
)

var (
	// ErrAnchorExpired 表示同步锚点已失效（纪元不符或早于已清理的日志），客户端需要重新全量枚举。
	ErrAnchorExpired = errors.New("同步锚点已失效，请重新枚举")
	// ErrBadAnchor 表示锚点格式不对。
	ErrBadAnchor = errors.New("同步锚点格式不正确")
	// ErrClosed 表示服务已关闭。
	ErrClosed = errors.New("占位同步服务已关闭")
)

// ConflictError 表示条件写入时云端版本已经变了。Current 为云端当前条目（云端已不存在时为 nil）。
type ConflictError struct {
	Current *Item
}

func (e *ConflictError) Error() string {
	if e.Current == nil {
		return "云端文件已被删除"
	}
	return "云端文件已被修改"
}

// Options 是 Open 的参数。
type Options struct {
	// Path 数据库文件（<数据目录>/fileprovider.db）。
	Path string
	FS   engine.FS
	// Events 为 nil 时不订阅 fs.changed、也不发 fp.changed（只靠定期比对与客户端列目录）。
	Events engine.Events
	// Principal 以谁的身份访问存储（本机所有者）。
	Principal *engine.Principal
	Log       *slog.Logger

	RescanInterval time.Duration // 跟踪目录多久全量比对一次
	Tick           time.Duration // 后台循环间隔
	ScanBatch      int           // 每轮最多比对的目录数
	TrackTTL       time.Duration // 多久没列过的目录不再跟踪
	Retention      time.Duration // 变更日志保留时长
	MaxChanges     int           // 每个根最多保留的变更条数
	Debounce       time.Duration // fs.changed 之后多久扫描
	Now            func() time.Time
}

// Service 是占位同步服务。
type Service struct {
	opt Options
	db  *sql.DB
	log *slog.Logger

	locksMu sync.Mutex
	locks   map[string]*sync.Mutex // 每个 (根, 目录) 一把锁，同一目录的扫描串行

	dirtyMu sync.Mutex
	flushMu sync.Mutex // flushDirty 串行：Changes 会等后台正在进行的扫描写完变更日志再查询
	dirty   map[int64]map[string]bool
	kick    chan struct{}

	rootsMu sync.RWMutex
	roots   []rootRec // 内存里的根列表（事件匹配用）

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once
}

// Root 是一个根的对外信息。
type Root struct {
	DomainID    string     `json:"domain_id"`
	Path        string     `json:"path"`
	Anchor      string     `json:"anchor"`
	TrackedDirs int        `json:"tracked_dirs"`
	Items       int        `json:"items"`
	LastScanAt  *time.Time `json:"last_scan_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// Item 是一个条目（File Provider 的 NSFileProviderItem / Cloud Files 的占位信息）。
type Item struct {
	ID              string            `json:"id"`
	ParentID        string            `json:"parent_id"`
	Path            string            `json:"path"` // 统一路径
	Name            string            `json:"name"`
	IsDir           bool              `json:"is_dir"`
	Size            int64             `json:"size"`
	ModTime         *time.Time        `json:"mod_time,omitempty"`
	ContentVersion  string            `json:"content_version"`
	MetadataVersion string            `json:"metadata_version"`
	Hashes          map[string]string `json:"hashes,omitempty"`
	MIME            string            `json:"mime,omitempty"`
	DriverID        string            `json:"driver_id,omitempty"`

	rel    string
	parent string
	modMS  int64
}

// ListResult 是一页目录内容。Anchor 只在第一页给出：取自扫描开始之前，之后的变更一定能从它增量取到。
type ListResult struct {
	Items      []Item `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
	Anchor     string `json:"anchor,omitempty"`
}

// Change 是一条变更。Type 为 update（新增或修改，Item 为当前条目）或 delete（ID、Path 为被删条目；删除目录即删除其子树）。
type Change struct {
	Type string `json:"type"`
	Item *Item  `json:"item,omitempty"`
	ID   string `json:"id,omitempty"`
	Path string `json:"path,omitempty"`
}

// ChangesResult 是一页变更。More 为 true 时用新锚点继续取。
type ChangesResult struct {
	Changes []Change `json:"changes"`
	Anchor  string   `json:"anchor"`
	More    bool     `json:"more"`
}

type rootRec struct {
	id      int64
	path    string
	domain  string
	epoch   string
	pruned  int64
	created int64
}

// Open 打开（不存在则创建）占位同步数据库。调用 Start 之后才有后台扫描。
func Open(ctx context.Context, opt Options) (*Service, error) {
	if opt.FS == nil || opt.Principal == nil || opt.Path == "" {
		return nil, errors.New("fileprovider: 需要 FS、Principal 与数据库路径")
	}
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.RescanInterval <= 0 {
		opt.RescanInterval = DefaultRescanInterval
	}
	if opt.Tick <= 0 {
		opt.Tick = DefaultTick
	}
	if opt.ScanBatch <= 0 {
		opt.ScanBatch = DefaultScanBatch
	}
	if opt.TrackTTL <= 0 {
		opt.TrackTTL = DefaultTrackTTL
	}
	if opt.Retention <= 0 {
		opt.Retention = DefaultRetention
	}
	if opt.MaxChanges <= 0 {
		opt.MaxChanges = DefaultMaxChanges
	}
	if opt.Debounce <= 0 {
		opt.Debounce = DefaultDebounce
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if err := os.MkdirAll(filepath.Dir(opt.Path), 0o700); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(15000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_txlock", "immediate")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(opt.Path)+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(0)
	db.SetConnMaxLifetime(0)
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化占位同步数据库失败：%w", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Chmod(opt.Path+suffix, 0o600)
	}
	cctx, cancel := context.WithCancel(context.Background())
	s := &Service{opt: opt, db: db, log: opt.Log, locks: map[string]*sync.Mutex{}, dirty: map[int64]map[string]bool{},
		kick: make(chan struct{}, 1), ctx: cctx, cancel: cancel}
	if err := s.loadRoots(ctx); err != nil {
		db.Close()
		cancel()
		return nil, err
	}
	return s, nil
}

const schema = `
CREATE TABLE IF NOT EXISTS roots (
  id INTEGER PRIMARY KEY,
  path TEXT NOT NULL UNIQUE,
  domain_id TEXT NOT NULL,
  epoch TEXT NOT NULL,
  pruned_through INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS dirs (
  root_id INTEGER NOT NULL,
  rel TEXT NOT NULL,
  item_id TEXT NOT NULL,
  last_scan INTEGER NOT NULL DEFAULT 0,
  last_access INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (root_id, rel)
);
CREATE TABLE IF NOT EXISTS items (
  root_id INTEGER NOT NULL,
  rel TEXT NOT NULL,
  parent TEXT NOT NULL,
  item_id TEXT NOT NULL,
  parent_id TEXT NOT NULL,
  name TEXT NOT NULL,
  is_dir INTEGER NOT NULL,
  size INTEGER NOT NULL,
  mod_ms INTEGER NOT NULL,
  hashes TEXT NOT NULL DEFAULT '',
  mime TEXT NOT NULL DEFAULT '',
  driver_id TEXT NOT NULL DEFAULT '',
  cver TEXT NOT NULL,
  mver TEXT NOT NULL,
  PRIMARY KEY (root_id, rel)
);
CREATE INDEX IF NOT EXISTS items_parent ON items(root_id, parent, name);
CREATE INDEX IF NOT EXISTS items_id ON items(root_id, item_id);
CREATE TABLE IF NOT EXISTS changes (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  root_id INTEGER NOT NULL,
  kind TEXT NOT NULL,
  item_id TEXT NOT NULL,
  rel TEXT NOT NULL,
  at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS changes_root ON changes(root_id, seq);
PRAGMA user_version = 1;
`

// Start 启动后台循环：订阅 fs.changed、按 Debounce 扫描变更目录、定期全量比对与清理。
func (s *Service) Start() {
	// Events 为 nil 表示不跟踪写操作（只靠定期比对与客户端列目录），同步钩子也不挂
	if h, ok := s.opt.FS.(interface{ OnChange(func(string)) }); ok && s.opt.Events != nil {
		// 同步钩子：写操作返回前就记为脏目录，紧接着的 Changes 一定能看到（见 engine.OnChange）
		h.OnChange(func(dir string) {
			if !s.closed() {
				s.MarkChanged(dir)
			}
		})
	} else if s.opt.Events != nil {
		ch := s.opt.Events.Subscribe(s.ctx, s.opt.Principal)
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			for ev := range ch {
				if ev.Type != "fs.changed" {
					continue
				}
				if p := eventPath(ev.Data); p != "" {
					s.MarkChanged(p)
				}
			}
		}()
	}
	s.wg.Add(1)
	go s.loop()
}

// Close 停止后台循环并关闭数据库。
func (s *Service) Close() error {
	var err error
	s.once.Do(func() {
		s.cancel()
		s.wg.Wait()
		err = s.db.Close()
	})
	return err
}

func (s *Service) closed() bool { return s.ctx.Err() != nil }

func eventPath(data any) string {
	switch d := data.(type) {
	case map[string]any:
		if p, ok := d["path"].(string); ok {
			return p
		}
	case map[string]string:
		return d["path"]
	}
	return ""
}

func (s *Service) loop() {
	defer s.wg.Done()
	tick := time.NewTicker(s.opt.Tick)
	defer tick.Stop()
	var debounce <-chan time.Time
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.kick:
			if debounce == nil {
				debounce = time.After(s.opt.Debounce)
			}
		case <-debounce:
			debounce = nil
			s.flushDirty(s.ctx, 0)
		case <-tick.C:
			if _, err := s.Maintain(s.ctx); err != nil && !s.closed() {
				s.log.Warn("占位同步定期比对失败", "error", err)
			}
		}
	}
}

// ---------- 根 ----------

func (s *Service) loadRoots(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, path, domain_id, epoch, pruned_through, created_at FROM roots ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var out []rootRec
	for rows.Next() {
		var r rootRec
		if err := rows.Scan(&r.id, &r.path, &r.domain, &r.epoch, &r.pruned, &r.created); err != nil {
			return err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.rootsMu.Lock()
	s.roots = out
	s.rootsMu.Unlock()
	return nil
}

func (s *Service) rootByPath(p string) (rootRec, bool) {
	s.rootsMu.RLock()
	defer s.rootsMu.RUnlock()
	for _, r := range s.roots {
		if r.path == p {
			return r, true
		}
	}
	return rootRec{}, false
}

// DomainID 返回根对应的域标识（由根路径派生，数据库重建后不变）。
func DomainID(rootPath string) string { return "ld-" + shortHash(32, "domain", rootPath) }

// root 返回根记录，不存在时校验路径是目录并新建。
func (s *Service) root(ctx context.Context, p string) (rootRec, error) {
	if s.closed() {
		return rootRec{}, ErrClosed
	}
	cp, err := vfs.CleanPath(strings.TrimSpace(p))
	if err != nil {
		return rootRec{}, err
	}
	if r, ok := s.rootByPath(cp); ok {
		return r, nil
	}
	ent, err := s.opt.FS.Stat(ctx, s.opt.Principal, cp)
	if err != nil {
		return rootRec{}, err
	}
	if !ent.IsDir {
		return rootRec{}, vfs.Errorf("fp.root", cp, vfs.ErrInvalidPath, "占位同步的根必须是目录")
	}
	now := s.opt.Now().UnixMilli()
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO roots(path, domain_id, epoch, created_at) VALUES(?,?,?,?)`,
		cp, DomainID(cp), newEpoch(), now); err != nil {
		return rootRec{}, err
	}
	if err := s.loadRoots(ctx); err != nil {
		return rootRec{}, err
	}
	if r, ok := s.rootByPath(cp); ok {
		return r, nil
	}
	return rootRec{}, errors.New("fileprovider: 新建根失败")
}

// Register 登记一个根（客户端新建域 / 同步根时调用）；已存在时直接返回。
func (s *Service) Register(ctx context.Context, rootPath string) (Root, error) {
	r, err := s.root(ctx, rootPath)
	if err != nil {
		return Root{}, err
	}
	return s.rootInfo(ctx, r)
}

// Roots 列出全部根。
func (s *Service) Roots(ctx context.Context) ([]Root, error) {
	if s.closed() {
		return nil, ErrClosed
	}
	s.rootsMu.RLock()
	rs := append([]rootRec(nil), s.roots...)
	s.rootsMu.RUnlock()
	out := make([]Root, 0, len(rs))
	for _, r := range rs {
		info, err := s.rootInfo(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, nil
}

func (s *Service) rootInfo(ctx context.Context, r rootRec) (Root, error) {
	info := Root{DomainID: r.domain, Path: r.path, CreatedAt: time.UnixMilli(r.created).UTC()}
	a, err := s.currentAnchor(ctx, r)
	if err != nil {
		return Root{}, err
	}
	info.Anchor = a
	var last sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), MAX(last_scan) FROM dirs WHERE root_id=?`, r.id).Scan(&info.TrackedDirs, &last); err != nil {
		return Root{}, err
	}
	if last.Valid && last.Int64 > 0 {
		t := time.UnixMilli(last.Int64).UTC()
		info.LastScanAt = &t
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE root_id=?`, r.id).Scan(&info.Items); err != nil {
		return Root{}, err
	}
	return info, nil
}

// Forget 删除一个根及其全部状态（客户端移除域 / 同步根时调用）。不存在时不报错。
func (s *Service) Forget(ctx context.Context, rootPath string) error {
	if s.closed() {
		return ErrClosed
	}
	cp, err := vfs.CleanPath(strings.TrimSpace(rootPath))
	if err != nil {
		return err
	}
	r, ok := s.rootByPath(cp)
	if !ok {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM changes WHERE root_id=?`, `DELETE FROM items WHERE root_id=?`, `DELETE FROM dirs WHERE root_id=?`, `DELETE FROM roots WHERE id=?`} {
		if _, err := tx.ExecContext(ctx, q, r.id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.dirtyMu.Lock()
	delete(s.dirty, r.id)
	s.dirtyMu.Unlock()
	return s.loadRoots(ctx)
}

// ---------- 路径与标识 ----------

func (r rootRec) rel(uni string) (string, bool) {
	if !vfs.IsUnder(uni, r.path) {
		return "", false
	}
	if r.path == "/" {
		return uni, true
	}
	if uni == r.path {
		return "/", true
	}
	return uni[len(r.path):], true
}

func (r rootRec) uni(rel string) string {
	switch {
	case r.path == "/":
		return rel
	case rel == "/":
		return r.path
	}
	return r.path + rel
}

func shortHash(n int, parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:n]
}

func newEpoch() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// storageOf 返回统一路径的第一段（本机存储名或远程服务器名）。
func storageOf(uni string) string {
	s := strings.TrimPrefix(uni, "/")
	if i := strings.IndexByte(s, '/'); i >= 0 {
		s = s[:i]
	}
	return strings.ToLower(s)
}

// itemID 由驱动 ID（有时）或统一路径派生条目标识。
func itemID(uni, driverID string) string {
	if driverID != "" {
		return "i" + shortHash(31, "id", storageOf(uni), driverID)
	}
	return "p" + shortHash(31, "path", uni)
}

// preferredHashes 是参与内容版本的哈希优先顺序（只在修改时间未知时使用）。
var preferredHashes = []string{vfs.HashSHA256, vfs.HashSHA1, vfs.HashMD5, vfs.HashCRC64}

func bestHash(h map[string]string) string {
	if len(h) == 0 {
		return ""
	}
	for _, k := range preferredHashes {
		if v := h[k]; v != "" {
			return k + ":" + v
		}
	}
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys[0] + ":" + h[keys[0]]
}

// versions 计算内容版本与元数据版本。
//
// 内容版本只用大小与修改时间（毫秒）：同一个文件经「列目录」与「单个查询」拿到的哈希集合常常不同（对象存储列表给 ETag、
// 查询给更多），把哈希算进去会让版本来回跳、产生假变更。修改时间未知（零值）时才用后端哈希 / ETag。
func versions(name, parentRel string, isDir bool, size, modMS int64, hashes map[string]string) (cver, mver string) {
	if isDir {
		cver = "d"
		mver = "m" + shortHash(16, "meta", name, parentRel)
		return
	}
	key := strconv.FormatInt(size, 10) + "|" + strconv.FormatInt(modMS, 10)
	if modMS == 0 {
		key += "|" + bestHash(hashes)
	}
	cver = "c" + shortHash(16, "content", key)
	mver = "m" + shortHash(16, "meta", cver, name, parentRel)
	return
}

func (s *Service) makeItem(r rootRec, rel, parentID string, e engine.Entry) Item {
	it := Item{Path: r.uni(rel), IsDir: e.IsDir, Size: e.Size, Hashes: e.Hashes, MIME: e.MIME, DriverID: e.ID, rel: rel}
	if rel == "/" {
		it.ID, it.ParentID, it.parent = RootID, RootID, "/"
		it.Name = vfs.Base(r.path)
		if it.Name == "" {
			it.Name = "LemuniDrive"
		}
	} else {
		it.ID = itemID(it.Path, e.ID)
		it.ParentID = parentID
		it.parent = vfs.Dir(rel)
		it.Name = vfs.Base(rel)
	}
	if e.IsDir || it.Size < 0 {
		it.Size = max(it.Size, 0)
	}
	if !e.ModTime.IsZero() {
		it.modMS = e.ModTime.UnixMilli()
		t := time.UnixMilli(it.modMS).UTC()
		it.ModTime = &t
	}
	it.ContentVersion, it.MetadataVersion = versions(it.Name, it.parent, it.IsDir, it.Size, it.modMS, e.Hashes)
	return it
}

// ---------- 数据库里的条目 ----------

type querier interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

const itemCols = `rel, parent, item_id, parent_id, name, is_dir, size, mod_ms, hashes, mime, driver_id, cver, mver`

func scanItem(r rootRec, sc interface{ Scan(...any) error }) (Item, error) {
	var it Item
	var isDir int
	var hashes string
	if err := sc.Scan(&it.rel, &it.parent, &it.ID, &it.ParentID, &it.Name, &isDir, &it.Size, &it.modMS, &hashes, &it.MIME, &it.DriverID,
		&it.ContentVersion, &it.MetadataVersion); err != nil {
		return Item{}, err
	}
	it.IsDir = isDir != 0
	it.Path = r.uni(it.rel)
	if it.modMS != 0 {
		t := time.UnixMilli(it.modMS).UTC()
		it.ModTime = &t
	}
	if hashes != "" {
		_ = json.Unmarshal([]byte(hashes), &it.Hashes)
	}
	return it, nil
}

func (s *Service) itemAt(ctx context.Context, q querier, r rootRec, rel string) (*Item, error) {
	it, err := scanItem(r, q.QueryRowContext(ctx, `SELECT `+itemCols+` FROM items WHERE root_id=? AND rel=?`, r.id, rel))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

func (s *Service) itemByID(ctx context.Context, q querier, r rootRec, id string) (*Item, error) {
	it, err := scanItem(r, q.QueryRowContext(ctx, `SELECT `+itemCols+` FROM items WHERE root_id=? AND item_id=? ORDER BY rel LIMIT 1`, r.id, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

func putItem(ctx context.Context, q querier, r rootRec, it Item) error {
	hashes := ""
	if len(it.Hashes) > 0 {
		b, _ := json.Marshal(it.Hashes)
		hashes = string(b)
	}
	isDir := 0
	if it.IsDir {
		isDir = 1
	}
	_, err := q.ExecContext(ctx, `INSERT INTO items(root_id, `+itemCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(root_id, rel) DO UPDATE SET parent=excluded.parent, item_id=excluded.item_id, parent_id=excluded.parent_id, name=excluded.name,
is_dir=excluded.is_dir, size=excluded.size, mod_ms=excluded.mod_ms, hashes=excluded.hashes, mime=excluded.mime, driver_id=excluded.driver_id,
cver=excluded.cver, mver=excluded.mver`,
		r.id, it.rel, it.parent, it.ID, it.ParentID, it.Name, isDir, it.Size, it.modMS, hashes, it.MIME, it.DriverID, it.ContentVersion, it.MetadataVersion)
	return err
}

func (s *Service) record(ctx context.Context, q querier, r rootRec, kind, id, rel string) error {
	_, err := q.ExecContext(ctx, `INSERT INTO changes(root_id, kind, item_id, rel, at) VALUES(?,?,?,?,?)`, r.id, kind, id, rel, s.opt.Now().UnixMilli())
	return err
}

// dropSubtree 删除 rel 之下（不含 rel 自身）的全部条目与跟踪目录，不写变更（删除目录即删除其子树）。
func dropSubtree(ctx context.Context, q querier, r rootRec, rel string) error {
	prefix := rel + "/"
	if rel == "/" {
		prefix = "/"
	}
	n := len(prefix)
	if _, err := q.ExecContext(ctx, `DELETE FROM items WHERE root_id=? AND substr(rel,1,?)=? AND rel<>?`, r.id, n, prefix, rel); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `DELETE FROM dirs WHERE root_id=? AND substr(rel,1,?)=? AND rel<>?`, r.id, n, prefix, rel)
	return err
}

// evictMoved 处理按驱动 ID 标识的条目被移动：同一标识在别的位置还有旧记录时（旧目录还没重新比对），
// 静默删掉旧记录及其子树。这样之后比对旧目录时不会再为它写「删除」，客户端只看到一次「更新」（位置变了）。
func evictMoved(ctx context.Context, q querier, r rootRec, it Item) error {
	if !strings.HasPrefix(it.ID, "i") {
		return nil
	}
	rows, err := q.QueryContext(ctx, `SELECT rel, is_dir FROM items WHERE root_id=? AND item_id=? AND rel<>?`, r.id, it.ID, it.rel)
	if err != nil {
		return err
	}
	type old struct {
		rel   string
		isDir bool
	}
	var olds []old
	for rows.Next() {
		var o old
		var d int
		if err := rows.Scan(&o.rel, &d); err != nil {
			rows.Close()
			return err
		}
		o.isDir = d != 0
		olds = append(olds, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, o := range olds {
		if _, err := q.ExecContext(ctx, `DELETE FROM items WHERE root_id=? AND rel=?`, r.id, o.rel); err != nil {
			return err
		}
		if o.isDir {
			if _, err := q.ExecContext(ctx, `DELETE FROM dirs WHERE root_id=? AND rel=?`, r.id, o.rel); err != nil {
				return err
			}
			if err := dropSubtree(ctx, q, r, o.rel); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---------- 扫描 ----------

func (s *Service) lockDir(r rootRec, rel string) func() {
	k := strconv.FormatInt(r.id, 10) + "\x00" + rel
	s.locksMu.Lock()
	m := s.locks[k]
	if m == nil {
		m = &sync.Mutex{}
		s.locks[k] = m
	}
	s.locksMu.Unlock()
	m.Lock()
	return m.Unlock
}

// listAll 列出目录的全部条目（翻完所有页，上限 MaxDirEntries）。
func (s *Service) listAll(ctx context.Context, uni string) ([]engine.Entry, error) {
	var out []engine.Entry
	cursor := ""
	for {
		page, err := s.opt.FS.List(ctx, s.opt.Principal, uni, vfs.ListOptions{Cursor: cursor, Limit: MaxPage})
		if err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if len(out) > MaxDirEntries {
			return nil, vfs.Errorf("fp.scan", uni, vfs.ErrTooLarge, "目录条目超过 %d 个，无法同步", MaxDirEntries)
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

// dirID 返回目录 rel 的条目标识（作为子项的 parent_id）。
func (s *Service) dirID(ctx context.Context, r rootRec, rel string) (string, error) {
	if rel == "/" {
		return RootID, nil
	}
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT item_id FROM dirs WHERE root_id=? AND rel=?`, r.id, rel).Scan(&id)
	if err == nil && id != "" {
		return id, nil
	}
	if it, err := s.itemAt(ctx, s.db, r, rel); err != nil {
		return "", err
	} else if it != nil {
		return it.ID, nil
	}
	e, err := s.opt.FS.Stat(ctx, s.opt.Principal, r.uni(rel))
	if err != nil {
		return "", err
	}
	if !e.IsDir {
		return "", vfs.Errorf("fp.list", r.uni(rel), vfs.ErrNotDir, "不是目录")
	}
	return itemID(r.uni(rel), e.ID), nil
}

// scan 列出目录 rel 并与上次结果比对，差异写进变更日志。access 为 true 表示客户端列目录（开始或续期跟踪）；
// 为 false 时只扫描已跟踪的目录。返回写入的变更条数。
func (s *Service) scan(ctx context.Context, r rootRec, rel string, access bool) (int, error) {
	unlock := s.lockDir(r, rel)
	defer unlock()
	if !access {
		var one int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM dirs WHERE root_id=? AND rel=?`, r.id, rel).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
	}
	entries, err := s.listAll(ctx, r.uni(rel))
	if err != nil {
		if errors.Is(err, vfs.ErrNotExist) && rel != "/" {
			// 目录没了：不再跟踪，子树静默删除（父目录的扫描会写「删除」）
			if _, derr := s.db.ExecContext(ctx, `DELETE FROM dirs WHERE root_id=? AND rel=?`, r.id, rel); derr == nil {
				_ = dropSubtree(ctx, s.db, r, rel)
			}
		}
		return 0, err
	}
	pid, err := s.dirID(ctx, r, rel)
	if err != nil {
		return 0, err
	}
	now := s.opt.Now().UnixMilli()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	old := map[string]Item{}
	rows, err := tx.QueryContext(ctx, `SELECT `+itemCols+` FROM items WHERE root_id=? AND parent=? AND rel<>'/'`, r.id, rel)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		it, err := scanItem(r, rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		old[it.rel] = it
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	seen := map[string]bool{}
	for _, e := range entries {
		crel, ok := r.rel(e.Path)
		if !ok || crel == "/" || seen[crel] {
			continue
		}
		seen[crel] = true
		it := s.makeItem(r, crel, pid, e)
		prev, had := old[crel]
		if had && prev.ID == it.ID && prev.ContentVersion == it.ContentVersion && prev.MetadataVersion == it.MetadataVersion && prev.ParentID == it.ParentID {
			continue
		}
		if had && prev.ID != it.ID {
			if err := s.record(ctx, tx, r, "delete", prev.ID, crel); err != nil {
				return 0, err
			}
			n++
		}
		if had && prev.IsDir && !it.IsDir {
			if err := dropSubtree(ctx, tx, r, crel); err != nil {
				return 0, err
			}
		}
		if err := evictMoved(ctx, tx, r, it); err != nil {
			return 0, err
		}
		if err := putItem(ctx, tx, r, it); err != nil {
			return 0, err
		}
		if err := s.record(ctx, tx, r, "update", it.ID, crel); err != nil {
			return 0, err
		}
		n++
	}
	for crel, prev := range old {
		if seen[crel] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM items WHERE root_id=? AND rel=?`, r.id, crel); err != nil {
			return 0, err
		}
		if prev.IsDir {
			if _, err := tx.ExecContext(ctx, `DELETE FROM dirs WHERE root_id=? AND rel=?`, r.id, crel); err != nil {
				return 0, err
			}
			if err := dropSubtree(ctx, tx, r, crel); err != nil {
				return 0, err
			}
		}
		if err := s.record(ctx, tx, r, "delete", prev.ID, crel); err != nil {
			return 0, err
		}
		n++
	}
	if access {
		_, err = tx.ExecContext(ctx, `INSERT INTO dirs(root_id, rel, item_id, last_scan, last_access) VALUES(?,?,?,?,?)
ON CONFLICT(root_id, rel) DO UPDATE SET item_id=excluded.item_id, last_scan=excluded.last_scan, last_access=excluded.last_access`, r.id, rel, pid, now, now)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE dirs SET item_id=?, last_scan=? WHERE root_id=? AND rel=?`, pid, now, r.id, rel)
	}
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if n > 0 {
		s.notify(ctx, r)
	}
	return n, nil
}

func (s *Service) notify(ctx context.Context, r rootRec) {
	if s.opt.Events == nil {
		return
	}
	a, err := s.currentAnchor(ctx, r)
	if err != nil {
		return
	}
	s.opt.Events.Publish(engine.Event{Type: EventChanged, Data: map[string]any{"root": r.path, "domain_id": r.domain, "anchor": a}})
}

// MarkChanged 记下统一目录 dir 有变化（引擎的 fs.changed）。已跟踪的目录在 Debounce 之后扫描。
func (s *Service) MarkChanged(dir string) {
	s.rootsMu.RLock()
	var hit []struct {
		id  int64
		rel string
	}
	for _, r := range s.roots {
		if rel, ok := r.rel(dir); ok {
			hit = append(hit, struct {
				id  int64
				rel string
			}{r.id, rel})
		}
	}
	s.rootsMu.RUnlock()
	if len(hit) == 0 {
		return
	}
	s.dirtyMu.Lock()
	for _, h := range hit {
		m := s.dirty[h.id]
		if m == nil {
			m = map[string]bool{}
			s.dirty[h.id] = m
		}
		m[h.rel] = true
	}
	s.dirtyMu.Unlock()
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// flushDirty 扫描记为有变化的目录；rootID 非 0 时只处理这个根。
func (s *Service) flushDirty(ctx context.Context, rootID int64) {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.dirtyMu.Lock()
	work := map[int64][]string{}
	for id, m := range s.dirty {
		if rootID != 0 && id != rootID {
			continue
		}
		for rel := range m {
			work[id] = append(work[id], rel)
		}
		delete(s.dirty, id)
	}
	s.dirtyMu.Unlock()
	if len(work) == 0 {
		return
	}
	s.rootsMu.RLock()
	byID := map[int64]rootRec{}
	for _, r := range s.roots {
		byID[r.id] = r
	}
	s.rootsMu.RUnlock()
	for id, rels := range work {
		r, ok := byID[id]
		if !ok {
			continue
		}
		sort.Strings(rels)
		for _, rel := range rels {
			if ctx.Err() != nil {
				return
			}
			if _, err := s.scan(ctx, r, rel, false); err != nil && !errors.Is(err, vfs.ErrNotExist) && !s.closed() {
				s.log.Warn("占位同步扫描失败", "root", r.path, "dir", rel, "error", err)
			}
		}
	}
}

// Maintain 做一轮后台维护：比对最久没比对的跟踪目录（最多 ScanBatch 个）、停止跟踪过期目录、清理变更日志。
// 返回本轮写入的变更条数。
func (s *Service) Maintain(ctx context.Context) (int, error) {
	return s.rescan(ctx, false)
}

// RescanAll 立即比对全部跟踪目录（守护进程启动后、测试用）。
func (s *Service) RescanAll(ctx context.Context) (int, error) {
	return s.rescan(ctx, true)
}

func (s *Service) rescan(ctx context.Context, all bool) (int, error) {
	if s.closed() {
		return 0, ErrClosed
	}
	now := s.opt.Now()
	if err := s.untrackStale(ctx, now); err != nil {
		return 0, err
	}
	if err := s.prune(ctx, now); err != nil {
		return 0, err
	}
	q := `SELECT root_id, rel FROM dirs WHERE last_scan < ? ORDER BY last_scan, rel LIMIT ?`
	args := []any{now.Add(-s.opt.RescanInterval).UnixMilli(), s.opt.ScanBatch}
	if all {
		q = `SELECT root_id, rel FROM dirs ORDER BY root_id, rel`
		args = nil
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	type job struct {
		id  int64
		rel string
	}
	var jobs []job
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.id, &j.rel); err != nil {
			rows.Close()
			return 0, err
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	s.rootsMu.RLock()
	byID := map[int64]rootRec{}
	for _, r := range s.roots {
		byID[r.id] = r
	}
	s.rootsMu.RUnlock()
	total := 0
	for _, j := range jobs {
		r, ok := byID[j.id]
		if !ok {
			continue
		}
		n, err := s.scan(ctx, r, j.rel, false)
		total += n
		if err != nil {
			if ctx.Err() != nil {
				return total, ctx.Err()
			}
			if !errors.Is(err, vfs.ErrNotExist) {
				s.log.Warn("占位同步比对失败", "root", r.path, "dir", j.rel, "error", err)
			}
			// 失败的目录也推后，避免一个坏目录卡住整轮
			_, _ = s.db.ExecContext(ctx, `UPDATE dirs SET last_scan=? WHERE root_id=? AND rel=?`, now.UnixMilli(), j.id, j.rel)
		}
	}
	return total, nil
}

func (s *Service) untrackStale(ctx context.Context, now time.Time) error {
	cut := now.Add(-s.opt.TrackTTL).UnixMilli()
	rows, err := s.db.QueryContext(ctx, `SELECT root_id, rel FROM dirs WHERE last_access < ? AND rel <> '/'`, cut)
	if err != nil {
		return err
	}
	type job struct {
		id  int64
		rel string
	}
	var jobs []job
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.id, &j.rel); err != nil {
			rows.Close()
			return err
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	for _, j := range jobs {
		// 只删目录记录与直接子项（子目录若仍被列过，自己还有跟踪记录）
		if _, err := s.db.ExecContext(ctx, `DELETE FROM dirs WHERE root_id=? AND rel=?`, j.id, j.rel); err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM items WHERE root_id=? AND parent=? AND rel<>?`, j.id, j.rel, j.rel); err != nil {
			return err
		}
	}
	return rows.Err()
}

// prune 清理过期的变更日志，并记下每个根已清理到的序号（早于它的锚点失效）。
func (s *Service) prune(ctx context.Context, now time.Time) error {
	s.rootsMu.RLock()
	rs := append([]rootRec(nil), s.roots...)
	s.rootsMu.RUnlock()
	cut := now.Add(-s.opt.Retention).UnixMilli()
	changed := false
	for _, r := range rs {
		var through sql.NullInt64
		if err := s.db.QueryRowContext(ctx, `SELECT MAX(seq) FROM changes WHERE root_id=? AND at < ?`, r.id, cut).Scan(&through); err != nil {
			return err
		}
		var capSeq sql.NullInt64
		err := s.db.QueryRowContext(ctx, `SELECT seq FROM changes WHERE root_id=? ORDER BY seq DESC LIMIT 1 OFFSET ?`, r.id, s.opt.MaxChanges).Scan(&capSeq)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		t := through.Int64
		if capSeq.Valid && capSeq.Int64 > t {
			t = capSeq.Int64
		}
		if t <= r.pruned {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM changes WHERE root_id=? AND seq <= ?`, r.id, t); err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE roots SET pruned_through=? WHERE id=?`, t, r.id); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		return s.loadRoots(ctx)
	}
	return nil
}

// ---------- 锚点 ----------

func (s *Service) currentAnchor(ctx context.Context, r rootRec) (string, error) {
	var seq sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(seq) FROM changes WHERE root_id=?`, r.id).Scan(&seq); err != nil {
		return "", err
	}
	n := r.pruned
	if seq.Valid && seq.Int64 > n {
		n = seq.Int64
	}
	return formatAnchor(r.epoch, n), nil
}

func formatAnchor(epoch string, seq int64) string {
	return "v1." + epoch + "." + strconv.FormatInt(seq, 10)
}

func parseAnchor(a string) (epoch string, seq int64, err error) {
	parts := strings.Split(a, ".")
	if len(parts) != 3 || parts[0] != "v1" || parts[1] == "" {
		return "", 0, ErrBadAnchor
	}
	seq, err = strconv.ParseInt(parts[2], 10, 64)
	if err != nil || seq < 0 {
		return "", 0, ErrBadAnchor
	}
	return parts[1], seq, nil
}

// ---------- 对外操作 ----------

// resolveDir 把 path（统一路径）或 id 解析成根内相对路径。
func (s *Service) resolveRel(ctx context.Context, r rootRec, path, id string) (string, error) {
	if id != "" {
		if id == RootID {
			return "/", nil
		}
		it, err := s.itemByID(ctx, s.db, r, id)
		if err != nil {
			return "", err
		}
		if it == nil {
			return "", vfs.Errorf("fp.item", id, vfs.ErrNotExist, "条目不存在或尚未枚举")
		}
		return it.rel, nil
	}
	if path == "" {
		return "/", nil
	}
	cp, err := vfs.CleanPath(strings.TrimSpace(path))
	if err != nil {
		return "", err
	}
	rel, ok := r.rel(cp)
	if !ok {
		return "", vfs.Errorf("fp.item", cp, vfs.ErrInvalidPath, "路径不在占位同步的根之下")
	}
	return rel, nil
}

// List 列出根下目录（path 为统一路径，或用 id 指定；都为空表示根）。第一页（cursor 为空）先扫描并开始跟踪该目录。
func (s *Service) List(ctx context.Context, rootPath, path, id, cursor string, limit int) (ListResult, error) {
	r, err := s.root(ctx, rootPath)
	if err != nil {
		return ListResult{}, err
	}
	rel, err := s.resolveRel(ctx, r, path, id)
	if err != nil {
		return ListResult{}, err
	}
	if limit <= 0 || limit > MaxPage {
		limit = MaxPage
	}
	var res ListResult
	after := ""
	if cursor == "" {
		if res.Anchor, err = s.currentAnchor(ctx, r); err != nil {
			return ListResult{}, err
		}
		if _, err := s.scan(ctx, r, rel, true); err != nil {
			return ListResult{}, err
		}
	} else {
		b, derr := base64.RawURLEncoding.DecodeString(cursor)
		if derr != nil || len(b) == 0 {
			return ListResult{}, vfs.Errorf("fp.list", cursor, vfs.ErrInvalidPath, "游标不正确")
		}
		after = string(b)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+itemCols+` FROM items WHERE root_id=? AND parent=? AND rel<>'/' AND name > ? ORDER BY name LIMIT ?`,
		r.id, rel, after, limit+1)
	if err != nil {
		return ListResult{}, err
	}
	defer rows.Close()
	res.Items = []Item{}
	for rows.Next() {
		it, err := scanItem(r, rows)
		if err != nil {
			return ListResult{}, err
		}
		res.Items = append(res.Items, it)
	}
	if err := rows.Err(); err != nil {
		return ListResult{}, err
	}
	if len(res.Items) > limit {
		res.Items = res.Items[:limit]
		res.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(res.Items[limit-1].Name))
	}
	return res, nil
}

// Item 查询单个条目（path 为统一路径，或用 id 指定）。总是向存储重新查询；与记录不同时更新记录并写变更。
func (s *Service) Item(ctx context.Context, rootPath, path, id string) (Item, error) {
	r, err := s.root(ctx, rootPath)
	if err != nil {
		return Item{}, err
	}
	rel, err := s.resolveRel(ctx, r, path, id)
	if err != nil {
		return Item{}, err
	}
	return s.refresh(ctx, r, rel)
}

// refresh 向存储查询 rel 的当前状态并与记录合并。
func (s *Service) refresh(ctx context.Context, r rootRec, rel string) (Item, error) {
	e, err := s.opt.FS.Stat(ctx, s.opt.Principal, r.uni(rel))
	if err != nil {
		if errors.Is(err, vfs.ErrNotExist) && rel != "/" {
			if prev, _ := s.itemAt(ctx, s.db, r, rel); prev != nil {
				s.removeItem(ctx, r, *prev)
			}
		}
		return Item{}, err
	}
	if rel == "/" {
		return s.makeItem(r, "/", RootID, e), nil
	}
	pid, err := s.dirID(ctx, r, vfs.Dir(rel))
	if err != nil {
		return Item{}, err
	}
	it := s.makeItem(r, rel, pid, e)
	prev, err := s.itemAt(ctx, s.db, r, rel)
	if err != nil {
		return Item{}, err
	}
	if prev != nil {
		// 单个查询与列目录给出的驱动 ID / 哈希可能不同：大小与修改时间没变时沿用记录里的标识与版本，避免假变更
		if prev.IsDir == it.IsDir && prev.Size == it.Size && prev.modMS == it.modMS && prev.Name == it.Name {
			if it.DriverID == "" || prev.DriverID == "" {
				it.ID, it.DriverID = prev.ID, prev.DriverID
			}
			if it.modMS == 0 {
				it.ContentVersion, it.MetadataVersion = prev.ContentVersion, prev.MetadataVersion
			}
		}
		if prev.ID == it.ID && prev.ContentVersion == it.ContentVersion && prev.MetadataVersion == it.MetadataVersion && prev.ParentID == it.ParentID {
			return *prev, nil
		}
	}
	if err := s.storeItem(ctx, r, prev, it); err != nil {
		return Item{}, err
	}
	return it, nil
}

func (s *Service) storeItem(ctx context.Context, r rootRec, prev *Item, it Item) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if prev != nil && prev.ID != it.ID {
		if err := s.record(ctx, tx, r, "delete", prev.ID, it.rel); err != nil {
			return err
		}
	}
	if err := evictMoved(ctx, tx, r, it); err != nil {
		return err
	}
	if err := putItem(ctx, tx, r, it); err != nil {
		return err
	}
	if err := s.record(ctx, tx, r, "update", it.ID, it.rel); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.notify(ctx, r)
	return nil
}

func (s *Service) removeItem(ctx context.Context, r rootRec, prev Item) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM items WHERE root_id=? AND rel=?`, r.id, prev.rel); err != nil {
		return
	}
	if prev.IsDir {
		_, _ = tx.ExecContext(ctx, `DELETE FROM dirs WHERE root_id=? AND rel=?`, r.id, prev.rel)
		_ = dropSubtree(ctx, tx, r, prev.rel)
	}
	if err := s.record(ctx, tx, r, "delete", prev.ID, prev.rel); err != nil {
		return
	}
	if tx.Commit() == nil {
		s.notify(ctx, r)
	}
}

// Changes 返回自 anchor 以来的变更（同一条目只给最后状态）。anchor 为空时只返回当前锚点。
// 返回前先扫描该根下记为有变化的目录，刚经本机写入的修改一定在结果里。
func (s *Service) Changes(ctx context.Context, rootPath, anchor string, limit int) (ChangesResult, error) {
	r, err := s.root(ctx, rootPath)
	if err != nil {
		return ChangesResult{}, err
	}
	if limit <= 0 || limit > MaxPage {
		limit = MaxPage
	}
	s.flushDirty(ctx, r.id)
	if anchor == "" {
		a, err := s.currentAnchor(ctx, r)
		return ChangesResult{Changes: []Change{}, Anchor: a}, err
	}
	epoch, seq, err := parseAnchor(anchor)
	if err != nil {
		return ChangesResult{}, err
	}
	if epoch != r.epoch || seq < r.pruned {
		return ChangesResult{}, ErrAnchorExpired
	}
	rows, err := s.db.QueryContext(ctx, `SELECT seq, kind, item_id, rel FROM changes WHERE root_id=? AND seq > ? ORDER BY seq LIMIT ?`, r.id, seq, limit+1)
	if err != nil {
		return ChangesResult{}, err
	}
	type ch struct {
		seq      int64
		kind, id string
		rel      string
	}
	var list []ch
	for rows.Next() {
		var c ch
		if err := rows.Scan(&c.seq, &c.kind, &c.id, &c.rel); err != nil {
			rows.Close()
			return ChangesResult{}, err
		}
		list = append(list, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return ChangesResult{}, err
	}
	res := ChangesResult{Changes: []Change{}}
	if len(list) > limit {
		list = list[:limit]
		res.More = true
	}
	if len(list) == 0 {
		a, err := s.currentAnchor(ctx, r)
		res.Anchor = a
		if epoch, n, perr := parseAnchor(a); perr == nil && epoch == r.epoch && n < seq {
			res.Anchor = anchor // 锚点不后退
		}
		return res, err
	}
	// 同一条目只保留最后一条
	last := map[string]int{}
	for i, c := range list {
		last[c.id] = i
	}
	for i, c := range list {
		if last[c.id] != i {
			continue
		}
		if c.kind == "update" {
			it, err := s.itemByID(ctx, s.db, r, c.id)
			if err != nil {
				return ChangesResult{}, err
			}
			if it != nil {
				res.Changes = append(res.Changes, Change{Type: "update", Item: it})
				continue
			}
			// 条目已经不在记录里（之后被删掉、删除记录在下一页）：直接按删除给出
		}
		res.Changes = append(res.Changes, Change{Type: "delete", ID: c.id, Path: r.uni(c.rel)})
	}
	res.Anchor = formatAnchor(r.epoch, list[len(list)-1].seq)
	return res, nil
}

// WriteOptions 是 Write 的条件。
type WriteOptions struct {
	Size int64 // < 0 未知
	// IfVersion 非空时：云端当前内容版本必须等于它，否则返回 *ConflictError（客户端据此保留两份）。
	IfVersion string
	// IfAbsent 目标必须不存在（新建文件），否则返回 *ConflictError。
	IfAbsent bool
	ModTime  time.Time
}

// Write 写入文件（本地修改上传、新建文件），成功后返回新条目并写变更。
// 版本检查与写入之间没有锁：两个写入者几乎同时修改时以后写者为准（与网盘本身的语义一致）。
func (s *Service) Write(ctx context.Context, rootPath, path string, body io.Reader, opt WriteOptions) (Item, error) {
	r, err := s.root(ctx, rootPath)
	if err != nil {
		return Item{}, err
	}
	rel, err := s.resolveRel(ctx, r, path, "")
	if err != nil {
		return Item{}, err
	}
	if rel == "/" {
		return Item{}, vfs.Errorf("fp.write", r.path, vfs.ErrIsDir, "不能写入根目录")
	}
	if opt.IfVersion != "" || opt.IfAbsent {
		cur, err := s.refresh(ctx, r, rel)
		switch {
		case err == nil:
			if opt.IfAbsent || cur.ContentVersion != opt.IfVersion || cur.IsDir {
				return Item{}, &ConflictError{Current: &cur}
			}
		case errors.Is(err, vfs.ErrNotExist):
			if !opt.IfAbsent {
				return Item{}, &ConflictError{}
			}
		default:
			return Item{}, err
		}
	}
	wo := engine.WriteOptions{Size: opt.Size, Conflict: engine.ConflictOverwrite, ModTime: opt.ModTime}
	if opt.IfAbsent {
		wo.Conflict, wo.IfAbsent = engine.ConflictError, true
	}
	if _, err := s.opt.FS.Write(ctx, s.opt.Principal, r.uni(rel), body, wo); err != nil {
		if opt.IfAbsent && errors.Is(err, vfs.ErrExist) {
			return Item{}, &ConflictError{}
		}
		return Item{}, err
	}
	return s.refresh(ctx, r, rel)
}
