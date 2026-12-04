//go:build windows

package mount

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

func autoBackend() string { return BackendWinFsp }

func isCaseInsensitiveOS() bool { return true }

// DefaultMountPoint 返回第一个空闲盘符（从 D: 起）。
func DefaultMountPoint(name string) (string, error) {
	used, err := windows.GetLogicalDrives()
	if err != nil {
		return "", fmt.Errorf("读取盘符失败: %w", err)
	}
	for l := 'D'; l <= 'Z'; l++ {
		if used&(1<<uint(l-'A')) == 0 {
			return string(l) + ":", nil
		}
	}
	return "", errors.New("没有空闲的盘符，请指定一个空目录作为挂载点")
}

func winfspDLLName() string {
	switch runtime.GOARCH {
	case "arm64":
		return "winfsp-a64.dll"
	case "386":
		return "winfsp-x86.dll"
	}
	return "winfsp-x64.dll"
}

// winfspAvailable 检查 WinFsp 运行库（与 cgofuse 的加载逻辑一致：先按名字找，再查注册表里的安装目录）。
// cgofuse 在找不到运行库时会直接终止进程，所以挂载前必须先检查。
func winfspAvailable() error {
	name := winfspDLLName()
	if d, err := windows.LoadDLL(name); err == nil {
		d.Release()
		return nil
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\WinFsp`, registry.QUERY_VALUE|registry.WOW64_32KEY)
	if err == nil {
		dir, _, err2 := k.GetStringValue("InstallDir")
		k.Close()
		if err2 == nil {
			if _, err := os.Stat(filepath.Join(dir, "bin", name)); err == nil {
				return nil
			}
		}
	}
	return errors.New("未安装 WinFsp。LemuniDrive 客户端安装包已内置 WinFsp；无头版请先从 https://winfsp.dev/rel/ 安装后重试，或改用 webdav 挂载")
}

// Backends 返回本机可用的挂载方式。
func Backends() []BackendInfo {
	w := BackendInfo{Kind: BackendWinFsp, Default: true}
	if err := winfspAvailable(); err != nil {
		w.Reason = err.Error()
	} else {
		w.Available = true
	}
	return []BackendInfo{w, {Kind: BackendWebDAV, Available: true}}
}

func isDriveLetter(mp string) bool {
	return len(mp) == 2 && mp[1] == ':' && ((mp[0] >= 'A' && mp[0] <= 'Z') || (mp[0] >= 'a' && mp[0] <= 'z'))
}

// prepareWinMountPoint：盘符必须空闲；目录挂载点必须不存在（WinFsp 自己创建），且父目录存在。
func prepareWinMountPoint(mp string) (string, error) {
	if isDriveLetter(mp) {
		mp = strings.ToUpper(mp)
		used, err := windows.GetLogicalDrives()
		if err == nil && used&(1<<uint(mp[0]-'A')) != 0 {
			return "", fmt.Errorf("盘符 %s 已被占用", mp)
		}
		return mp, nil
	}
	if !filepath.IsAbs(mp) {
		return "", fmt.Errorf("挂载点必须是盘符（如 X:）或绝对路径")
	}
	if _, err := os.Stat(mp); err == nil {
		return "", fmt.Errorf("目录挂载点 %s 已存在；WinFsp 需要一个还不存在的路径（会自动创建）", mp)
	}
	if fi, err := os.Stat(filepath.Dir(mp)); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("挂载点的上级目录 %s 不存在", filepath.Dir(mp))
	}
	return mp, nil
}

func newBackend(kind string, cfg Config, c *vfscache.Cache, log *slog.Logger) (backend, error) {
	switch kind {
	case BackendWinFsp, BackendFUSE:
		if err := winfspAvailable(); err != nil {
			return nil, err
		}
		mp, err := prepareWinMountPoint(cfg.MountPoint)
		if err != nil {
			return nil, err
		}
		opts := []string{"-o", "uid=-1", "-o", "gid=-1", "-o", "volname=" + cfg.Name, "-o", "FileSystemName=LemuniDrive"}
		if c.ReadOnly() {
			opts = append(opts, "-o", "ro")
		}
		return newCgofuseBackend(BackendWinFsp, cfg, c, log, mp, opts), nil
	case BackendWebDAV:
		return newWebDAVBackend(cfg, c, log), nil
	}
	return nil, fmt.Errorf("Windows 不支持挂载方式 %s（可选 winfsp、webdav）", kind)
}
