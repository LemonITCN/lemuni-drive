// Package datadir 负责数据目录（spec §4.1）：各平台的默认位置、目录与子目录的创建与权限（0700）、
// 以及「一个数据目录同时只有一个守护进程」的进程锁 daemon.lock。
package datadir

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/gofrs/flock"
)

// 数据目录里的固定文件与子目录名。
const (
	ConfigFile    = "lemuni-drive.toml"
	MasterKeyFile = "master.key"
	DBFile        = "lemuni-drive.db"
	LockFile      = "daemon.lock"
	SockFile      = "daemon.sock"
	SetupToken    = "setup-token"
	SnapshotsDir  = "snapshots"
	CacheDir      = "cache"
	SpoolDir      = "spool"
	TrashMetaDir  = "trash-meta"
	LogsDir       = "logs"
)

// EnvInDocker 为 1 时视为运行在容器里，默认数据目录固定为 /data。
const EnvInDocker = "LEMUNI_IN_DOCKER"

// InDocker 判断是否运行在容器镜像里。
func InDocker() bool { return os.Getenv(EnvInDocker) == "1" }

// Default 返回当前平台、当前身份下的默认数据目录（spec §4.1）。
//   - Docker：/data
//   - Linux / 其他类 Unix：root 为 /var/lib/lemuni-drive，普通用户为 $XDG_DATA_HOME/lemuni-drive 或 ~/.local/share/lemuni-drive
//   - macOS：~/Library/Application Support/LemuniDrive
//   - Windows：%LOCALAPPDATA%\LemuniDrive；以系统服务运行时 %ProgramData%\LemuniDrive
func Default() string {
	if InDocker() {
		return "/data"
	}
	switch runtime.GOOS {
	case "windows":
		if isWindowsService() {
			if p := os.Getenv("ProgramData"); p != "" {
				return filepath.Join(p, "LemuniDrive")
			}
		}
		if p := os.Getenv("LOCALAPPDATA"); p != "" {
			return filepath.Join(p, "LemuniDrive")
		}
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "AppData", "Local", "LemuniDrive")
		}
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "Library", "Application Support", "LemuniDrive")
		}
	case "android", "ios":
		// 手机端由 App 传入数据目录（mobile.Start），这里只是兜底。
	default:
		if os.Geteuid() == 0 {
			return "/var/lib/lemuni-drive"
		}
		if x := os.Getenv("XDG_DATA_HOME"); x != "" && filepath.IsAbs(x) {
			return filepath.Join(x, "lemuni-drive")
		}
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, ".local", "share", "lemuni-drive")
		}
	}
	return "lemuni-drive-data"
}

// Dir 是一个已解析为绝对路径的数据目录。
type Dir struct {
	Root string
}

// New 解析数据目录为绝对路径（不创建）。
func New(root string) (Dir, error) {
	if root == "" {
		root = Default()
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return Dir{}, fmt.Errorf("数据目录路径不正确：%w", err)
	}
	return Dir{Root: abs}, nil
}

// Path 返回数据目录下的路径。
func (d Dir) Path(elem ...string) string {
	return filepath.Join(append([]string{d.Root}, elem...)...)
}

// ConfigPath 等便捷方法。
func (d Dir) ConfigPath() string     { return d.Path(ConfigFile) }
func (d Dir) MasterKeyPath() string  { return d.Path(MasterKeyFile) }
func (d Dir) DBPath() string         { return d.Path(DBFile) }
func (d Dir) LockPath() string       { return d.Path(LockFile) }
func (d Dir) SockPath() string       { return d.Path(SockFile) }
func (d Dir) SetupTokenPath() string { return d.Path(SetupToken) }
func (d Dir) SnapshotsPath() string  { return d.Path(SnapshotsDir) }
func (d Dir) CachePath() string      { return d.Path(CacheDir) }
func (d Dir) SpoolPath() string      { return d.Path(SpoolDir) }
func (d Dir) TrashMetaPath() string  { return d.Path(TrashMetaDir) }
func (d Dir) LogsPath() string       { return d.Path(LogsDir) }

// Ensure 创建数据目录及全部子目录，权限一律 0700（已存在的目录也收紧到 0700）。
// Windows 上权限位不起作用：给数据目录设受保护的显式 DACL（用户模式为当前用户 + SYSTEM，
// 系统服务模式为 SYSTEM + Administrators，向下继承），并收紧已存在的主密钥、数据库、初始化令牌等文件（见 acl.go）。
func (d Dir) Ensure() error {
	for _, p := range []string{d.Root, d.SnapshotsPath(), d.CachePath(), d.SpoolPath(), d.TrashMetaPath(), d.LogsPath()} {
		if err := EnsureDir(p); err != nil {
			return err
		}
	}
	return d.secureTree()
}

// EnsureDir 创建目录（0700）并把已有目录的权限收紧到 0700。
func EnsureDir(p string) error {
	if err := os.MkdirAll(p, 0o700); err != nil {
		return fmt.Errorf("创建目录 %s 失败：%w", p, err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(p)
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return fmt.Errorf("%s 不是目录", p)
		}
		if st.Mode().Perm() != 0o700 {
			if err := os.Chmod(p, 0o700); err != nil {
				return fmt.Errorf("设置目录 %s 权限失败：%w", p, err)
			}
		}
	}
	return nil
}

// ErrLocked 数据目录已被另一个守护进程占用。
var ErrLocked = errors.New("数据目录已被另一个 lemuni-drive 守护进程占用")

// Lock 是 daemon.lock 进程锁。进程退出时操作系统自动释放。
type Lock struct {
	f *flock.Flock
}

// AcquireLock 非阻塞地获取数据目录的进程锁；已被占用时返回 ErrLocked。
func (d Dir) AcquireLock() (*Lock, error) {
	if err := EnsureDir(d.Root); err != nil {
		return nil, err
	}
	f := flock.New(d.LockPath(), flock.SetPermissions(0o600))
	ok, err := f.TryLock()
	if err != nil {
		return nil, fmt.Errorf("获取进程锁失败：%w", err)
	}
	if !ok {
		return nil, ErrLocked
	}
	return &Lock{f: f}, nil
}

// Locked 判断数据目录当前是否有守护进程持有锁（不持有锁，立即释放）。
func (d Dir) Locked() bool {
	if _, err := os.Stat(d.LockPath()); err != nil {
		return false
	}
	f := flock.New(d.LockPath())
	ok, err := f.TryLock()
	if err != nil {
		return false
	}
	if ok {
		_ = f.Unlock()
		return false
	}
	return true
}

// Release 释放进程锁。
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	return l.f.Unlock()
}
