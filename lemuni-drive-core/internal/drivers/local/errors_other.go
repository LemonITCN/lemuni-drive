//go:build !windows && !plan9

package local

import (
	"syscall"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func classifyErrno(e syscall.Errno) (error, string) {
	switch e {
	case syscall.ENOTDIR:
		return vfs.ErrNotDir, "路径中有一段不是目录"
	case syscall.EISDIR:
		return vfs.ErrIsDir, "目标是目录"
	case syscall.ENOTEMPTY:
		return vfs.ErrNotEmpty, "目录不为空"
	case syscall.ENOSPC:
		return vfs.ErrQuotaExceeded, "磁盘空间不足"
	case syscall.EROFS:
		return vfs.ErrPermission, "文件系统只读"
	case syscall.ENAMETOOLONG:
		return vfs.ErrInvalidPath, "文件名或路径过长"
	case syscall.ELOOP:
		return vfs.ErrPermission, "符号链接层级过多或指向根目录之外"
	case syscall.EXDEV:
		return vfs.ErrNotSupported, "不能跨文件系统改名"
	case syscall.EBUSY:
		return vfs.ErrConflict, "文件正被占用"
	}
	return nil, ""
}
