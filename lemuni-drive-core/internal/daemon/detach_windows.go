//go:build windows

package daemon

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// detachAttr 让子进程脱离控制台（DETACHED_PROCESS）并进入新的进程组（不随父控制台的 Ctrl+C 退出）。
func detachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
}
