package local

import (
	"errors"
	"io/fs"
	"strings"
	"syscall"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// mapErr 把本机文件系统错误归类到 vfs.Err*。说明文字不含本机绝对路径（底层错误只放在 Err 里供日志排查）。
func mapErr(op, p string, err error) error {
	if err == nil {
		return nil
	}
	var ve *vfs.Error
	if errors.As(err, &ve) {
		return err
	}
	kind, msg := classify(err)
	return &vfs.Error{Op: op, Path: p, Kind: kind, Message: msg, Err: err}
}

func classify(err error) (error, string) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return vfs.ErrNotExist, "文件或目录不存在"
	case errors.Is(err, fs.ErrExist):
		return vfs.ErrExist, "目标已存在"
	case errors.Is(err, fs.ErrPermission):
		return vfs.ErrPermission, "没有权限"
	}
	if strings.Contains(err.Error(), "escapes from parent") {
		// os.Root 拒绝了经由符号链接或 .. 指向根目录之外的访问。
		return vfs.ErrPermission, "路径指向存储根目录之外，已拒绝"
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if k, m := classifyErrno(errno); k != nil {
			return k, m
		}
	}
	return vfs.ErrUnavailable, "本机文件操作失败"
}

// isNotDir 判断错误是否表示路径中某一段不是目录。
func isNotDir(err error) bool {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		k, _ := classifyErrno(errno)
		return k == vfs.ErrNotDir
	}
	return false
}
