//go:build windows

package local

import (
	"syscall"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Windows 错误码（winerror.h）。
const (
	errSharingViolation   = 32
	errLockViolation      = 33
	errHandleDiskFull     = 39
	errDiskFull           = 112
	errInvalidName        = 123
	errDirNotEmpty        = 145
	errFilenameExcedRange = 206
	errDirectory          = 267
	errNotSameDevice      = 17
	errWriteProtect       = 19
)

func classifyErrno(e syscall.Errno) (error, string) {
	switch e {
	case syscall.ENOTDIR, errDirectory:
		return vfs.ErrNotDir, "路径中有一段不是目录"
	case syscall.ENOTEMPTY, errDirNotEmpty:
		return vfs.ErrNotEmpty, "目录不为空"
	case errDiskFull, errHandleDiskFull:
		return vfs.ErrQuotaExceeded, "磁盘空间不足"
	case errInvalidName:
		return vfs.ErrInvalidPath, "文件名不合法"
	case errFilenameExcedRange:
		return vfs.ErrInvalidPath, "文件名或路径过长"
	case errSharingViolation, errLockViolation:
		return vfs.ErrConflict, "文件正被其他程序占用"
	case errNotSameDevice:
		return vfs.ErrNotSupported, "不能跨磁盘改名"
	case errWriteProtect:
		return vfs.ErrPermission, "磁盘写保护"
	}
	return nil, ""
}
