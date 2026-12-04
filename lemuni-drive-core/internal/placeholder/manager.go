package placeholder

// Manager 管理守护进程里的全部 Windows 同步根（docs/desktop.md §9.3、§12）：
//   - 配置存在 <数据目录>/syncroots.json（只有名字、源目录、本机目录，不含任何凭据），守护进程打开 Manager 时按配置逐个连接；
//   - 界面经 /api/v1/fp/syncroots 新建、移除、重新连接，经 /fp/syncroots/pin|free 处理资源管理器右键菜单「始终保留在此设备上 /
//     释放空间」（参数是本机路径，Manager 找到它所在的同步根）；
//   - 同步根的占位与按需下载由 cfapi_windows.go 实现；资源管理器导航窗格入口与图标由 Windows 客户端用
//     StorageProviderSyncRootManager 注册（同步根 ID LemuniDrive!<SID>!<id>）。
// 非 Windows 平台上 Manager 照样可以打开（列表为空），新建返回 ErrUnsupported。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// ErrNotFound 表示同步根不存在，或本机路径不在任何同步根里。
var ErrNotFound = errors.New("同步根不存在")

// ErrInvalid 表示参数不正确（Error 文案可以直接给人看）。
type ErrInvalid struct{ Msg string }

func (e *ErrInvalid) Error() string { return e.Msg }

// RootConfig 是一个同步根的持久化配置。
type RootConfig struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Source    string    `json:"source"`
	Path      string    `json:"path"`
	CreatedAt time.Time `json:"created_at"`
}

// RootView 是接口返回的同步根：配置 + 运行状态。
type RootView struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Source     string     `json:"source"`
	Path       string     `json:"path"`
	CreatedAt  time.Time  `json:"created_at"`
	Connected  bool       `json:"connected"`
	Hydrations int64      `json:"hydrations"`
	Uploads    int64      `json:"uploads"`
	Pending    int        `json:"pending"`
	LastError  string     `json:"last_error,omitempty"`
	Since      *time.Time `json:"since,omitempty"`
	// Error 是连接失败的原因（同步根没有在运行）。
	Error string `json:"error,omitempty"`
}

// syncRoot 是 *SyncRoot 的方法集（测试里替换成假的实现）。
type syncRoot interface {
	Stop() error
	Unregister() error
	Pin(rel string, pin bool) error
	Free(rel string) error
	Status() Status
}

// ManagerOptions 是 OpenManager 的参数。
type ManagerOptions struct {
	// File 是配置文件路径（<数据目录>/syncroots.json）。
	File      string
	FS        engine.FS
	Principal *engine.Principal
	Events    engine.Events
	Logger    *slog.Logger
	// ProviderVersion 写进同步根注册信息（守护进程版本）。
	ProviderVersion string

	// start 替换 Start（测试用）。
	start func(ctx context.Context, opt Options) (syncRoot, error)
	// defaultPath 替换 DefaultPath（测试用）。
	defaultPath func(name string) (string, error)
	// supported 替换 Supported（测试用）。
	supported func() error
}

type rootEntry struct {
	cfg RootConfig
	sr  syncRoot
	err string
}

// Manager 见文件开头的说明。
type Manager struct {
	opt   ManagerOptions
	log   *slog.Logger
	mu    sync.Mutex
	roots map[string]*rootEntry
	order []string
}

// OpenManager 读取配置并连接全部同步根（单个失败只记录原因，不影响其他）。
func OpenManager(ctx context.Context, opt ManagerOptions) (*Manager, error) {
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.start == nil {
		opt.start = func(ctx context.Context, o Options) (syncRoot, error) {
			s, err := Start(ctx, o)
			if err != nil {
				return nil, err
			}
			return s, nil
		}
	}
	if opt.defaultPath == nil {
		opt.defaultPath = DefaultPath
	}
	if opt.supported == nil {
		opt.supported = Supported
	}
	m := &Manager{opt: opt, log: opt.Logger.With("module", "syncroots"), roots: map[string]*rootEntry{}}
	cfgs, err := m.load()
	if err != nil {
		return nil, err
	}
	for _, c := range cfgs {
		e := &rootEntry{cfg: c}
		m.roots[c.ID] = e
		m.order = append(m.order, c.ID)
		m.connect(ctx, e)
	}
	return m, nil
}

func (m *Manager) load() ([]RootConfig, error) {
	b, err := os.ReadFile(m.opt.File)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取同步根配置失败：%w", err)
	}
	var cfgs []RootConfig
	if err := json.Unmarshal(b, &cfgs); err != nil {
		return nil, fmt.Errorf("同步根配置格式不正确：%w", err)
	}
	out := cfgs[:0]
	for _, c := range cfgs {
		if validateID(c.ID) == nil && c.Path != "" && c.Source != "" {
			out = append(out, c)
		}
	}
	return out, nil
}

// save 原子写入配置（调用方持有 mu）。
func (m *Manager) save() error {
	cfgs := make([]RootConfig, 0, len(m.order))
	for _, id := range m.order {
		cfgs = append(cfgs, m.roots[id].cfg)
	}
	b, err := json.MarshalIndent(cfgs, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.opt.File), 0o700); err != nil {
		return err
	}
	tmp := m.opt.File + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.opt.File)
}

// connect 连接一个同步根（调用方持有 mu 或在打开阶段）。
func (m *Manager) connect(ctx context.Context, e *rootEntry) {
	id := e.cfg.ID
	sr, err := m.opt.start(ctx, Options{
		ID: e.cfg.ID, Name: e.cfg.Name, Path: e.cfg.Path, Source: e.cfg.Source, FS: m.opt.FS, Principal: m.opt.Principal,
		ProviderVersion: m.opt.ProviderVersion, Logger: m.opt.Logger,
		OnEvent: func(ev Event) {
			if m.opt.Events != nil {
				m.opt.Events.Publish(engine.Event{Type: "fp.syncroot", Data: map[string]any{"id": id, "type": ev.Type, "path": ev.Path, "error": ev.Error}})
			}
		},
	})
	if err != nil {
		e.sr, e.err = nil, err.Error()
		m.log.Warn("同步根连接失败", "id", e.cfg.ID, "err", err)
		return
	}
	e.sr, e.err = sr, ""
}

func (m *Manager) view(e *rootEntry) RootView {
	v := RootView{ID: e.cfg.ID, Name: e.cfg.Name, Source: e.cfg.Source, Path: e.cfg.Path, CreatedAt: e.cfg.CreatedAt, Error: e.err}
	if e.sr != nil {
		st := e.sr.Status()
		v.Connected, v.Hydrations, v.Uploads, v.Pending, v.LastError = st.Connected, st.Hydrations, st.Uploads, st.Pending, st.LastError
		if !st.Since.IsZero() {
			t := st.Since
			v.Since = &t
		}
	}
	return v
}

// List 返回全部同步根（按新建顺序）。
func (m *Manager) List() []RootView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]RootView, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, m.view(m.roots[id]))
	}
	return out
}

// windowsBadName 是 Windows 文件名里不能出现的字符。
const windowsBadName = `\/:*?"<>|`

func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "r" + hex.EncodeToString(b[:])
}

// Add 新建同步根：name 是资源管理器里显示的名字（也是默认目录名），source 是统一命名空间里的目录，
// path 为空时用 %USERPROFILE%\LemuniDrive\<name>。新建后立即连接；连接失败时撤销。
func (m *Manager) Add(ctx context.Context, name, source, path string) (RootView, error) {
	if err := m.opt.supported(); err != nil {
		return RootView{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 64 || strings.ContainsAny(name, windowsBadName) || name == "." || name == ".." ||
		strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return RootView{}, &ErrInvalid{Msg: "名字不能为空、不超过 64 个字符，不能包含 \\ / : * ? \" < > | 也不能以点或空格结尾"}
	}
	src, err := vfs.CleanPath(source)
	if err != nil || src == "/" {
		return RootView{}, &ErrInvalid{Msg: "请选择一个存储或其中的目录"}
	}
	st, err := m.opt.FS.Stat(ctx, m.opt.Principal, src)
	if err != nil {
		return RootView{}, err
	}
	if !st.IsDir {
		return RootView{}, &ErrInvalid{Msg: "源必须是目录"}
	}
	if strings.TrimSpace(path) == "" {
		if path, err = m.opt.defaultPath(name); err != nil {
			return RootView{}, err
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return RootView{}, &ErrInvalid{Msg: "本机目录不正确"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range m.order {
		c := m.roots[id].cfg
		if strings.EqualFold(c.Name, name) {
			return RootView{}, &ErrInvalid{Msg: "已有同名的同步根"}
		}
		if overlaps(c.Path, abs) {
			return RootView{}, &ErrInvalid{Msg: "本机目录与已有的同步根「" + c.Name + "」重叠"}
		}
	}
	e := &rootEntry{cfg: RootConfig{ID: newID(), Name: name, Source: src, Path: abs, CreatedAt: time.Now().UTC()}}
	m.connect(ctx, e)
	if e.sr == nil {
		return RootView{}, fmt.Errorf("连接同步根失败：%s", e.err)
	}
	m.roots[e.cfg.ID] = e
	m.order = append(m.order, e.cfg.ID)
	if err := m.save(); err != nil {
		_ = e.sr.Unregister()
		delete(m.roots, e.cfg.ID)
		m.order = m.order[:len(m.order)-1]
		return RootView{}, fmt.Errorf("保存同步根配置失败：%w", err)
	}
	return m.view(e), nil
}

// Reconnect 重新连接一个同步根（连接失败、源存储重新登录之后）。
func (m *Manager) Reconnect(ctx context.Context, id string) (RootView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.roots[id]
	if !ok {
		return RootView{}, ErrNotFound
	}
	if e.sr != nil {
		_ = e.sr.Stop()
		e.sr = nil
	}
	m.connect(ctx, e)
	return m.view(e), nil
}

// Remove 断开并注销同步根、删除配置。目录里已经下载的文件保留在原处，占位文件不再能按需下载。
func (m *Manager) Remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.roots[id]
	if !ok {
		return ErrNotFound
	}
	if e.sr != nil {
		if err := e.sr.Unregister(); err != nil {
			m.log.Warn("注销同步根失败", "id", id, "err", err)
		}
	}
	delete(m.roots, id)
	for i, x := range m.order {
		if x == id {
			m.order = append(m.order[:i], m.order[i+1:]...)
			break
		}
	}
	return m.save()
}

// locate 找到本机路径所在的同步根，返回它与同步根内的相对路径（/ 开头）。
func (m *Manager) locate(local string) (*rootEntry, string, error) {
	abs, err := filepath.Abs(local)
	if err != nil {
		return nil, "", ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *rootEntry
	for _, id := range m.order {
		e := m.roots[id]
		if under(abs, e.cfg.Path) && (best == nil || len(e.cfg.Path) > len(best.cfg.Path)) {
			best = e
		}
	}
	if best == nil {
		return nil, "", ErrNotFound
	}
	if best.sr == nil {
		return nil, "", fmt.Errorf("同步根「%s」没有连接：%s", best.cfg.Name, best.err)
	}
	r, err := filepath.Rel(best.cfg.Path, abs)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return nil, "", ErrNotFound
	}
	rel := "/"
	if r != "." {
		rel = "/" + filepath.ToSlash(r)
	}
	return best, rel, nil
}

// Pin 设置本机路径（文件或目录）「始终保留在此设备上」（pinned=true，后台下载全部内容）或取消。
func (m *Manager) Pin(local string, pinned bool) error {
	e, rel, err := m.locate(local)
	if err != nil {
		return err
	}
	return e.sr.Pin(rel, pinned)
}

// Free 释放本机路径占用的空间（只保留占位；还没上传的修改不释放）。
func (m *Manager) Free(local string) error {
	e, rel, err := m.locate(local)
	if err != nil {
		return err
	}
	return e.sr.Free(rel)
}

// Close 断开全部同步根（占位文件保留，下次打开继续使用）。
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var first error
	ids := append([]string(nil), m.order...)
	sort.Strings(ids)
	for _, id := range ids {
		if e := m.roots[id]; e.sr != nil {
			if err := e.sr.Stop(); err != nil && first == nil {
				first = err
			}
			e.sr = nil
		}
	}
	return first
}

// under 判断 p 是否等于或位于 dir 之下（Windows 不区分大小写）。
func under(p, dir string) bool {
	p, dir = filepath.Clean(p), filepath.Clean(dir)
	if caseInsensitive() {
		p, dir = strings.ToLower(p), strings.ToLower(dir)
	}
	if p == dir {
		return true
	}
	return strings.HasPrefix(p, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

func overlaps(a, b string) bool { return under(a, b) || under(b, a) }

func caseInsensitive() bool { return runtime.GOOS == "windows" || runtime.GOOS == "darwin" }
