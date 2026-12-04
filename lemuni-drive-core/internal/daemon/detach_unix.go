//go:build unix

package daemon

import "syscall"

// detachAttr 让子进程成为新会话的首进程，脱离控制终端（关闭终端不会收到 SIGHUP）。
func detachAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
