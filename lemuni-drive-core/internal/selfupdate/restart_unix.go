//go:build unix

package selfupdate

import (
	"os"
	"os/exec"
	"syscall"
)

// reexec 用 execve 原地换成新程序（进程号不变，服务管理器看到的是同一个进程）。成功时不返回。
func reexec(exe string) error {
	return syscall.Exec(exe, os.Args, os.Environ())
}

// SpawnDetached 启动一个不随本进程退出的子进程（新会话，脱离终端）。
func SpawnDetached(exe string, args ...string) error {
	null, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer null.Close()
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, null, null
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
