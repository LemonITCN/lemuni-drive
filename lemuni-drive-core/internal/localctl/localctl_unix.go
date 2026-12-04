//go:build unix

package localctl

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
)

// maxSockPath 是 sun_path 的安全上限（macOS 104 字节、Linux 108 字节，留出结尾 NUL）。
const maxSockPath = 103

func address(dir datadir.Dir) (string, error) {
	p := dir.SockPath()
	if len(p) > maxSockPath {
		return "", fmt.Errorf("本机控制通道路径过长（%d 字节，上限 %d）：请把数据目录换到更短的路径（--data 或 LEMUNI_DATA_DIR）", len(p), maxSockPath)
	}
	return p, nil
}

func listen(dir datadir.Dir, log *slog.Logger) (*Listener, error) {
	p, err := address(dir)
	if err != nil {
		return nil, err
	}
	// 数据目录必须是 0700：只有本用户能进入目录，才能连上里面的 socket。
	if err := datadir.EnsureDir(dir.Root); err != nil {
		return nil, err
	}
	return listenSocket(p, log)
}

// listenPath 在任意路径上监听（额外的 socket，例如 macOS File Provider 扩展用的 App Group 容器里的 daemon.sock）。
// 所在目录不存在时以 0700 创建；已存在时必须是本用户的目录，并收紧到 0700。
func listenPath(p string, log *slog.Logger) (*Listener, error) {
	if !filepath.IsAbs(p) {
		return nil, fmt.Errorf("额外的本机控制通道必须是绝对路径：%s", p)
	}
	p = filepath.Clean(p)
	if len(p) > maxSockPath {
		return nil, fmt.Errorf("额外的本机控制通道路径过长（%d 字节，上限 %d）：%s", len(p), maxSockPath, p)
	}
	parent := filepath.Dir(p)
	group := inGroupContainer(p)
	if group != "" {
		// macOS 的 App Group 容器只能由系统（containermanagerd）创建：自己 mkdir 出来的是系统不认的残缺容器，
		// 之后连真正属于这个 App Group 的程序也会被拒绝访问（2026-12-04 实测，docs/desktop.md §9.2）。所以容器不存在时不代为创建。
		if _, err := os.Stat(group); err != nil {
			return nil, fmt.Errorf("App Group 容器 %s 不存在：它只能由系统在带该 App Group 的程序首次使用时创建，守护进程不代为创建", group)
		}
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, fmt.Errorf("创建目录 %s 失败：%w", parent, err)
	}
	fi, err := os.Lstat(parent)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%s 不是目录（不跟随符号链接）", parent)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return nil, fmt.Errorf("目录 %s 不属于当前用户，拒绝在里面监听", parent)
	}
	if fi.Mode().Perm() != 0o700 {
		if err := os.Chmod(parent, 0o700); err != nil {
			return nil, fmt.Errorf("设置目录 %s 权限失败：%w", parent, err)
		}
	}
	ln, err := listenSocket(p, log)
	if err != nil && group != "" && errors.Is(err, syscall.EPERM) {
		// macOS 15 起组容器受「App 数据」保护：没有描述文件时只有创建容器的程序（及它直接拉起的子进程）能在里面建文件，
		// 开机自启（launchd）的守护进程、容器由 fileproviderd 等别的进程创建时都会在这里被拒绝。
		return nil, fmt.Errorf("%w（App Group 容器受系统保护，守护进程没有权限在里面建 socket；File Provider 扩展改连数据目录里的 daemon.sock，见 docs/desktop.md §9.2）", err)
	}
	return ln, err
}

// inGroupContainer 判断 p 是否在 macOS 的 App Group 容器（<家目录>/Library/Group Containers/<组>/...）里，
// 是则返回容器目录，否则返回空串。只按路径判断，不访问文件系统。
func inGroupContainer(p string) string {
	const marker = "/Library/Group Containers/"
	i := strings.Index(p, marker)
	if i < 0 {
		return ""
	}
	rest := p[i+len(marker):]
	j := strings.IndexByte(rest, '/')
	if j <= 0 {
		return ""
	}
	return p[:i+len(marker)+j]
}

// listenSocket 在 p 上监听：清理残留文件、socket 0600、每个连接核对对端 UID。
func listenSocket(p string, log *slog.Logger) (*Listener, error) {
	if fi, err := os.Lstat(p); err == nil {
		if fi.Mode()&fs.ModeSocket == 0 {
			return nil, fmt.Errorf("%s 已存在且不是 socket，拒绝覆盖", p)
		}
		// 有守护进程在监听就不能抢；连不上说明是残留文件，清掉。
		c, err := net.DialTimeout("unix", p, 500*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("已有守护进程在本机控制通道 %s 上监听", p)
		}
		if err := os.Remove(p); err != nil {
			return nil, fmt.Errorf("清理残留的 socket 失败：%w", err)
		}
	}
	// 先收紧 umask 再 bind，避免 socket 在 chmod 之前有一瞬间是宽权限（目录 0700 已经挡住，这里再兜一层）。
	old := syscall.Umask(0o177)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: p, Net: "unix"})
	syscall.Umask(old)
	if err != nil {
		return nil, fmt.Errorf("监听本机控制通道失败：%w", err)
	}
	ln.SetUnlinkOnClose(true)
	if err := os.Chmod(p, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("设置本机控制通道权限失败：%w", err)
	}
	uid := os.Getuid()
	return &Listener{Listener: ln, addr: p, log: log, verify: func(c net.Conn) error {
		return checkPeerUID(c, uid)
	}}, nil
}

func checkPeerUID(c net.Conn, want int) error {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return ErrPeerRejected
	}
	got, err := peerUID(uc)
	if err != nil {
		if errors.Is(err, errPeerCredUnsupported) {
			// 本平台取不到对端凭据：socket 位于 0700 目录内、本身 0600，只有本用户（与 root）能连上。
			return nil
		}
		return fmt.Errorf("%w：%v", ErrPeerRejected, err)
	}
	if got != want {
		return fmt.Errorf("%w：对端 UID %d 与守护进程 UID %d 不一致", ErrPeerRejected, got, want)
	}
	return nil
}

func dial(ctx context.Context, dir datadir.Dir) (net.Conn, error) {
	p, err := address(dir)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) {
			return nil, ErrNotRunning
		}
		return nil, fmt.Errorf("连接本机控制通道失败：%w", err)
	}
	// 核对服务端也是同一个用户（防止连到别人放的 socket；数据目录不是 0700 时这一步尤其重要）。
	if err := checkPeerUID(c, os.Getuid()); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

var errPeerCredUnsupported = errors.New("本平台不支持读取 socket 对端凭据")

// peerUID 读取 Unix socket 对端进程的 UID。
func peerUID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return -1, err
	}
	uid := -1
	var inner error
	if err := raw.Control(func(fd uintptr) { uid, inner = peerUIDFd(int(fd)) }); err != nil {
		return -1, err
	}
	return uid, inner
}
