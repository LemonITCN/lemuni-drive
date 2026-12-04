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
	if fi, err := os.Lstat(p); err == nil {
		if fi.Mode()&fs.ModeSocket == 0 {
			return nil, fmt.Errorf("%s 已存在且不是 socket，拒绝覆盖", p)
		}
		// 有守护进程在监听就不能抢；连不上说明是残留文件，清掉。
		c, err := net.DialTimeout("unix", p, 500*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return nil, errors.New("已有守护进程在本机控制通道上监听")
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
