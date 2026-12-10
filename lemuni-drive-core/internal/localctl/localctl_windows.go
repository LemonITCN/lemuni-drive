//go:build windows

package localctl

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
)

// 两种运行方式（spec §12.1、§14.1；命名与 DACL 的纯函数在 datadir/acl.go）：
//   - 用户模式：\\.\pipe\lemuni-drive-<用户 SID>，只允许当前用户与 SYSTEM；对端必须是同一用户（SYSTEM 可作为客户端）。
//   - 系统服务模式（守护进程以 LocalSystem 运行）：\\.\pipe\lemuni-drive-service，只允许 SYSTEM 与 Administrators；
//     对端必须是 SYSTEM，或已提升且 Administrators 组处于启用状态的令牌（没有提升的管理员该组只用于拒绝，连不上）。
//     客户端拨号时核对服务端进程同样是 SYSTEM 或已提升的管理员，防止普通用户在服务没运行时抢注同名管道。
//     普通用户找不到自己的用户模式管道时会试服务的管道；被拒绝时提示改用客户端或浏览器登录账号。

// ErrServiceAdminOnly 普通用户连系统服务的本机控制通道被拒绝。
var ErrServiceAdminOnly = errors.New("LemuniDrive 以系统服务运行，本机控制通道只对管理员开放：请以管理员身份运行，" +
	"或在桌面客户端 / 浏览器里用账号登录（经回环地址上的 Web 端）")

// currentSID 返回当前进程令牌的用户 SID。
func currentSID() (*windows.SID, error) {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("读取当前用户 SID 失败：%w", err)
	}
	return u.User.Sid.Copy()
}

// pipeFor 返回数据目录对应的管道名与是否为系统服务模式。
func pipeFor(dir datadir.Dir) (string, bool, error) {
	if dir.ServiceMode() {
		return datadir.PipeName(dir.Root, datadir.ServiceDefault(os.Getenv("ProgramData")), "", true), true, nil
	}
	sid, err := currentSID()
	if err != nil {
		return "", false, err
	}
	def := ""
	if d, err := datadir.New(""); err == nil {
		def = d.Root
	}
	return datadir.PipeName(dir.Root, def, sid.String(), false), false, nil
}

// address 返回命名管道名（spec §4.1）。
func address(dir datadir.Dir) (string, error) {
	name, _, err := pipeFor(dir)
	return name, err
}

func listen(dir datadir.Dir, log *slog.Logger) (*Listener, error) {
	name, service, err := pipeFor(dir)
	if err != nil {
		return nil, err
	}
	sid, err := currentSID()
	if err != nil {
		return nil, err
	}
	// 受保护的 DACL：拒绝网络登录（NU），只允许所有者。go-winio 以 FILE_FLAG_FIRST_PIPE_INSTANCE 语义创建第一个实例
	// （已存在同名管道时失败，防抢注），并设置 PIPE_REJECT_REMOTE_CLIENTS。
	sddl := datadir.PipeSDDL(sid.String(), service)
	ln, err := winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: sddl, InputBufferSize: 64 << 10, OutputBufferSize: 64 << 10})
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, errors.New("本机控制通道的命名管道已被占用（可能已有守护进程在运行）")
		}
		return nil, fmt.Errorf("监听本机控制通道失败：%w", err)
	}
	verify := func(c net.Conn) error { return checkPipePeer(c, sid, true) }
	if service {
		verify = checkServiceClient
	}
	return &Listener{Listener: ln, addr: name, log: log, verify: verify}, nil
}

type fdConn interface{ Fd() uintptr }

// peerToken 打开管道另一端进程的令牌。client 为真时取客户端，否则取服务端。调用方负责关闭。
func peerToken(c net.Conn, client bool) (windows.Token, error) {
	fc, ok := c.(fdConn)
	if !ok {
		return 0, ErrPeerRejected
	}
	h := windows.Handle(fc.Fd())
	var pid uint32
	var err error
	if client {
		err = windows.GetNamedPipeClientProcessId(h, &pid)
	} else {
		err = windows.GetNamedPipeServerProcessId(h, &pid)
	}
	if err != nil {
		return 0, fmt.Errorf("%w：读取对端进程失败：%v", ErrPeerRejected, err)
	}
	ph, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, fmt.Errorf("%w：打开对端进程失败：%v", ErrPeerRejected, err)
	}
	defer windows.CloseHandle(ph)
	var tok windows.Token
	if err := windows.OpenProcessToken(ph, windows.TOKEN_QUERY, &tok); err != nil {
		return 0, fmt.Errorf("%w：读取对端令牌失败：%v", ErrPeerRejected, err)
	}
	return tok, nil
}

// checkPipePeer 核对管道另一端进程的令牌 SID 等于 want（或 SYSTEM）。client 为真时核对客户端，否则核对服务端。
func checkPipePeer(c net.Conn, want *windows.SID, client bool) error {
	tok, err := peerToken(c, client)
	if err != nil {
		return err
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("%w：读取对端 SID 失败：%v", ErrPeerRejected, err)
	}
	got := u.User.Sid
	if got.Equals(want) {
		return nil
	}
	// SYSTEM 只允许作为客户端连进来（例如以系统身份运行的维护工具）；服务端必须是本用户。
	if client && got.String() == datadir.SIDSystem {
		return nil
	}
	return fmt.Errorf("%w：对端 SID 与当前用户不一致", ErrPeerRejected)
}

// checkServiceClient 系统服务模式：客户端必须是 SYSTEM，或已提升的管理员（Administrators 组处于启用状态）。
func checkServiceClient(c net.Conn) error {
	if err := checkPrivileged(c, true); err != nil {
		return fmt.Errorf("%w：%v", err, ErrServiceAdminOnly)
	}
	return nil
}

// checkServiceServer 拨号到系统服务的管道时核对服务端进程同样是 SYSTEM 或已提升的管理员
// （管理员在终端里对服务的数据目录手动运行守护进程时），防止普通用户在服务没运行时抢注同名管道。
func checkServiceServer(c net.Conn) error { return checkPrivileged(c, false) }

func checkPrivileged(c net.Conn, client bool) error {
	tok, err := peerToken(c, client)
	if err != nil {
		return err
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("%w：读取对端 SID 失败：%v", ErrPeerRejected, err)
	}
	if u.User.Sid.String() == datadir.SIDSystem {
		return nil
	}
	gs, err := tok.GetTokenGroups()
	if err != nil {
		return fmt.Errorf("%w：读取对端用户组失败：%v", ErrPeerRejected, err)
	}
	for _, g := range gs.AllGroups() {
		if adminGroupEnabled(g.Sid.String(), g.Attributes) {
			return nil
		}
	}
	return fmt.Errorf("%w：对端不是 SYSTEM 或已提升的管理员", ErrPeerRejected)
}

// adminGroupEnabled 判断令牌里的一个组是否是处于启用状态（不是只用于拒绝）的 Administrators。
func adminGroupEnabled(sid string, attrs uint32) bool {
	return sid == datadir.SIDAdministrators && attrs&windows.SE_GROUP_ENABLED != 0 && attrs&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0
}

func dialPipe(ctx context.Context, name string) (net.Conn, error) {
	c, err := winio.DialPipeContext(ctx, name)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil, ErrNotRunning
		}
		return nil, err
	}
	return c, nil
}

func dial(ctx context.Context, dir datadir.Dir) (net.Conn, error) {
	name, service, err := pipeFor(dir)
	if err != nil {
		return nil, err
	}
	if service {
		return dialService(ctx, name)
	}
	c, err := dialPipe(ctx, name)
	if errors.Is(err, ErrNotRunning) {
		// 自己的守护进程没在运行：用的是默认数据目录时，试一下以系统服务运行的守护进程
		if def, derr := datadir.New(""); derr == nil && strings.EqualFold(filepath.Clean(def.Root), filepath.Clean(dir.Root)) {
			sc, serr := dialService(ctx, datadir.ServicePipeBase)
			if serr == nil {
				return sc, nil
			}
			if !errors.Is(serr, ErrNotRunning) {
				return nil, serr
			}
		}
		return nil, ErrNotRunning
	}
	if err != nil {
		return nil, fmt.Errorf("连接本机控制通道失败：%w", err)
	}
	sid, err := currentSID()
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	if err := checkPipePeer(c, sid, false); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func listenPath(string, *slog.Logger) (*Listener, error) {
	return nil, errors.New("Windows 不支持额外的 Unix socket 本机控制通道")
}

func dialService(ctx context.Context, name string) (net.Conn, error) {
	c, err := dialPipe(ctx, name)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return nil, ErrServiceAdminOnly
		}
		if errors.Is(err, ErrNotRunning) {
			return nil, err
		}
		return nil, fmt.Errorf("连接本机控制通道失败：%w", err)
	}
	if err := checkServiceServer(c); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}
