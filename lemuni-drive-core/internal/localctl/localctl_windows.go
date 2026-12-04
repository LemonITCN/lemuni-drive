//go:build windows

package localctl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
)

// systemSID 是 LocalSystem（S-1-5-18）。
const systemSID = "S-1-5-18"

// currentSID 返回当前进程令牌的用户 SID。
func currentSID() (*windows.SID, error) {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("读取当前用户 SID 失败：%w", err)
	}
	return u.User.Sid.Copy()
}

// address 返回命名管道名：默认数据目录为 \\.\pipe\lemuni-drive-<SID>（spec §4.1）；
// 其他数据目录在后面加数据目录路径的短哈希，避免同一用户的两个守护进程抢同一个管道。
func address(dir datadir.Dir) (string, error) {
	sid, err := currentSID()
	if err != nil {
		return "", err
	}
	name := `\\.\pipe\lemuni-drive-` + sid.String()
	if def, err := datadir.New(""); err == nil && !strings.EqualFold(filepath.Clean(def.Root), filepath.Clean(dir.Root)) {
		sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(dir.Root))))
		name += "-" + hex.EncodeToString(sum[:4])
	}
	return name, nil
}

func listen(dir datadir.Dir, log *slog.Logger) (*Listener, error) {
	name, err := address(dir)
	if err != nil {
		return nil, err
	}
	sid, err := currentSID()
	if err != nil {
		return nil, err
	}
	// 受保护的 DACL：拒绝网络登录（NU），只允许当前用户与 SYSTEM。
	// go-winio 以 FILE_FLAG_FIRST_PIPE_INSTANCE 语义创建第一个实例（已存在同名管道时失败，防抢注），
	// 并设置 PIPE_REJECT_REMOTE_CLIENTS。
	sddl := fmt.Sprintf("D:P(D;;GA;;;NU)(A;;GA;;;%s)(A;;GA;;;SY)", sid.String())
	ln, err := winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: sddl, InputBufferSize: 64 << 10, OutputBufferSize: 64 << 10})
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, errors.New("本机控制通道的命名管道已被占用（可能已有守护进程在运行）")
		}
		return nil, fmt.Errorf("监听本机控制通道失败：%w", err)
	}
	return &Listener{Listener: ln, addr: name, log: log, verify: func(c net.Conn) error {
		return checkPipePeer(c, sid, true)
	}}, nil
}

type fdConn interface{ Fd() uintptr }

// checkPipePeer 核对管道另一端进程的令牌 SID 等于 want（或 SYSTEM）。client 为真时核对客户端，否则核对服务端。
func checkPipePeer(c net.Conn, want *windows.SID, client bool) error {
	fc, ok := c.(fdConn)
	if !ok {
		return ErrPeerRejected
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
		return fmt.Errorf("%w：读取对端进程失败：%v", ErrPeerRejected, err)
	}
	ph, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("%w：打开对端进程失败：%v", ErrPeerRejected, err)
	}
	defer windows.CloseHandle(ph)
	var tok windows.Token
	if err := windows.OpenProcessToken(ph, windows.TOKEN_QUERY, &tok); err != nil {
		return fmt.Errorf("%w：读取对端令牌失败：%v", ErrPeerRejected, err)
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
	if client && got.String() == systemSID {
		return nil
	}
	return fmt.Errorf("%w：对端 SID 与当前用户不一致", ErrPeerRejected)
}

func dial(ctx context.Context, dir datadir.Dir) (net.Conn, error) {
	name, err := address(dir)
	if err != nil {
		return nil, err
	}
	c, err := winio.DialPipeContext(ctx, name)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil, ErrNotRunning
		}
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
