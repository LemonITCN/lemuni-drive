// Package local 是本机目录驱动：把本机（守护进程所在机器）上的一个目录作为存储。
//
// 安全要点（服务可能暴露在公网）：
//   - 只有管理员 / 本机所有者可以添加（DriverInfo.AdminOnly，Open 里再检查一次 Deps.AdminOwned）；
//   - 管理员设置了 Deps.AllowedLocalRoots 时，根目录（解析符号链接后的真实路径）必须在其中某一个之下；
//   - 所有文件操作都经过 os.Root：任何经由符号链接或 .. 指向根目录之外的访问都会被内核级拒绝；
//   - 写入先写同目录下的临时文件，完整写完再改名，失败时不会以正式文件名留下半个文件。
package local

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// tmpPrefix 是写入过程中的临时文件 / 目录前缀，List 时隐藏。
const tmpPrefix = ".lemuni-part-"

func init() { vfs.Register(driver{}) }

type driver struct{}

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{
		ID:        "local",
		Name:      "本机目录",
		NameEN:    "Local folder",
		Group:     "local",
		AdminOnly: true,
		Network:   false,
		Icon:      "local",
		Fields: []vfs.Field{
			{
				Key: "root", Label: "根目录", LabelEN: "Root folder", Type: "path", Required: true, Endpoint: true,
				Placeholder: placeholderRoot(),
				Help:        "本机上的绝对路径。只能访问这个目录及其子目录，指向目录外的符号链接会被拒绝。管理员设置了本机目录白名单时，必须位于白名单内。",
				HelpEN:      "Absolute path on this machine. Only this folder and its subfolders are accessible; symlinks pointing outside are refused.",
			},
			{
				Key: "watch_interval", Label: "变更检查间隔（秒）", LabelEN: "Change scan interval (s)", Type: "number", Default: 10, Advanced: true,
				Help:   "挂载时按这个间隔扫描目录变化，让挂载缓存及时失效。0 表示不检查。目录很大时扫描有开销，最多扫描 10 万个条目。",
				HelpEN: "Interval for scanning changes so mount caches stay fresh. 0 disables it. At most 100k entries are scanned.",
			},
		},
	}
}

func placeholderRoot() string {
	if runtime.GOOS == "windows" {
		return `D:\Data`
	}
	return "/data/files"
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	f := vfs.Features{DirMtime: true, NameMaxLen: 255}
	switch runtime.GOOS {
	case "windows":
		f.CaseInsensitive = true
		f.ForbiddenChars = `<>:"|?*`
		f.NoTrailingDotSpace = true
	case "darwin", "ios":
		// APFS / HFS+ 默认不区分大小写（区分大小写的卷也按不区分处理，只是更保守）。
		f.CaseInsensitive = true
	}
	return f
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if err := cfg.Require("root"); err != nil {
		return nil, err
	}
	if !deps.AdminOwned {
		return nil, vfs.Errorf("config", "", vfs.ErrPermission, "本机目录只能由管理员或本机所有者添加")
	}
	dir := cfg.Raw("root")
	dir = strings.TrimSpace(dir)
	if !filepath.IsAbs(dir) {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "根目录必须是绝对路径")
	}
	dir = filepath.Clean(dir)
	s := &Storage{
		dir:     dir,
		allowed: append([]string(nil), deps.AllowedLocalRoots...),
		log:     deps.Log,
	}
	// 先按字面检查一次白名单（真实路径在第一次访问时再查）。
	if err := s.checkAllowed(dir); err != nil {
		return nil, err
	}
	interval := cfg.Int("watch_interval", 10)
	if interval < 0 {
		interval = 0
	}
	if interval > 0 && interval < 2 {
		interval = 2
	}
	s.watchEvery = interval
	return s, nil
}

// Storage 是一个本机目录存储实例。
type Storage struct {
	dir        string
	allowed    []string
	log        vfs.Logger
	watchEvery int64

	mu   sync.Mutex
	root *os.Root
}

var (
	_ vfs.Storage       = (*Storage)(nil)
	_ vfs.Mover         = (*Storage)(nil)
	_ vfs.Copier        = (*Storage)(nil)
	_ vfs.Hasher        = (*Storage)(nil)
	_ vfs.Quotaer       = (*Storage)(nil)
	_ vfs.ChangeWatcher = (*Storage)(nil)
	_ vfs.Tester        = (*Storage)(nil)
)

// checkAllowed 检查本机路径 real 是否位于白名单内（白名单为空表示不限制）。
func (s *Storage) checkAllowed(real string) error {
	if len(s.allowed) == 0 {
		return nil
	}
	for _, a := range s.allowed {
		a = strings.TrimSpace(a)
		if a == "" || !filepath.IsAbs(a) {
			continue
		}
		a = filepath.Clean(a)
		if under(real, a) {
			return nil
		}
		if ra, err := filepath.EvalSymlinks(a); err == nil && under(real, ra) {
			return nil
		}
	}
	return vfs.Errorf("config", "", vfs.ErrPermission, "根目录不在管理员允许的本机目录范围内")
}

// under 判断本机路径 p 是否等于 base 或位于其下。Windows 不区分大小写。
func under(p, base string) bool {
	eq := func(a, b string) bool { return a == b }
	hasPrefix := strings.HasPrefix
	if runtime.GOOS == "windows" {
		eq = strings.EqualFold
		hasPrefix = func(s, pre string) bool { return len(s) >= len(pre) && strings.EqualFold(s[:len(pre)], pre) }
	}
	if eq(p, base) {
		return true
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(base, sep) {
		return hasPrefix(p, base)
	}
	return hasPrefix(p, base+sep)
}

// getRoot 打开（或复用）根目录句柄。根目录暂时不存在（外接盘未连接）时返回 ErrUnavailable，之后可以自动恢复。
func (s *Storage) getRoot() (*os.Root, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root != nil {
		return s.root, nil
	}
	real, err := filepath.EvalSymlinks(s.dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, vfs.Errorf("open", "/", vfs.ErrUnavailable, "根目录不存在（外接盘未连接或目录已被删除）")
		}
		if errors.Is(err, fs.ErrPermission) {
			return nil, vfs.Errorf("open", "/", vfs.ErrPermission, "没有权限访问根目录")
		}
		return nil, vfs.Errorf("open", "/", vfs.ErrUnavailable, "无法解析根目录")
	}
	if err := s.checkAllowed(real); err != nil {
		return nil, err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return nil, vfs.Errorf("open", "/", vfs.ErrUnavailable, "无法访问根目录")
	}
	if !fi.IsDir() {
		return nil, vfs.Errorf("open", "/", vfs.ErrInvalidConfig, "根目录不是一个目录")
	}
	r, err := os.OpenRoot(real)
	if err != nil {
		return nil, mapErr("open", "/", err)
	}
	s.root = r
	return r, nil
}

// Close 实现 vfs.Storage。
func (s *Storage) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root != nil {
		err := s.root.Close()
		s.root = nil
		return err
	}
	return nil
}

// rel 把规范路径转换为相对根目录的本机路径。
func rel(p string) string {
	if p == "/" || p == "" {
		return "."
	}
	return filepath.FromSlash(strings.TrimPrefix(p, "/"))
}

// prepare 校验路径在本平台合法并返回根句柄。
func (s *Storage) prepare(op, p string) (*os.Root, error) {
	if err := checkPlatformPath(op, p); err != nil {
		return nil, err
	}
	return s.getRoot()
}
