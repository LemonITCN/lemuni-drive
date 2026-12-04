package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/localctl"
)

// ConsoleLog 是后台守护进程的标准输出 / 标准错误文件（启动早期的错误写在这里）。
const ConsoleLog = "daemon-console.log"

// ErrAlreadyRunning 表示数据目录已有守护进程在运行。
var ErrAlreadyRunning = errors.New("守护进程已经在运行")

// StripDetach 去掉参数里的 --detach / -detach（含 =true 写法）。
func StripDetach(args []string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		switch strings.ToLower(a) {
		case "--detach", "-detach", "--detach=true", "-detach=true", "--detach=1", "-detach=1":
			continue
		}
		out = append(out, a)
	}
	return out
}

// Detach 在后台重新启动当前程序（args 为不含 --detach 的完整子命令参数，如 ["daemon", "--data", "/x"]），
// 新进程脱离终端（Unix 新会话，Windows DETACHED_PROCESS），等本机控制通道可连接后返回新进程的 PID。
// 新进程在 timeout 内退出或没有就绪时返回错误，并附上控制台日志的最后几行。
func Detach(dir datadir.Dir, args []string, timeout time.Duration) (int, error) {
	if localctl.Running(dir) {
		return 0, ErrAlreadyRunning
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("找不到程序路径：%w", err)
	}
	if err := dir.Ensure(); err != nil {
		return 0, err
	}
	logPath := filepath.Join(dir.LogsPath(), ConsoleLog)
	out, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	start, _ := out.Seek(0, io.SeekEnd)
	null, err := os.Open(os.DevNull)
	if err != nil {
		return 0, err
	}
	defer null.Close()
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, out, out
	cmd.Env = append(os.Environ(), "LEMUNI_DETACHED=1")
	cmd.Dir = "/"
	if wd, err := os.UserHomeDir(); err == nil {
		cmd.Dir = wd
	}
	cmd.SysProcAttr = detachAttr()
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("启动后台守护进程失败：%w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ready := make(chan error, 1)
	go func() { ready <- localctl.WaitRunning(ctx, dir, timeout) }()
	select {
	case err := <-ready:
		if err != nil {
			return 0, fmt.Errorf("后台守护进程没有就绪：%v%s", err, consoleTail(logPath, start))
		}
		return cmd.Process.Pid, nil
	case err := <-exited:
		msg := "已退出"
		if err != nil {
			msg = err.Error()
		}
		return 0, fmt.Errorf("后台守护进程启动失败（%s）%s", msg, consoleTail(logPath, start))
	}
}

// consoleTail 读取控制台日志从 start 起的最后 2 KiB。
func consoleTail(path string, start int64) string {
	b, err := os.ReadFile(path)
	if err != nil || int64(len(b)) <= start {
		return ""
	}
	b = b[start:]
	if len(b) > 2048 {
		b = b[len(b)-2048:]
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return ""
	}
	return "：\n" + s
}
