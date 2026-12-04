package mount

import (
	"context"
	"errors"
	"io/fs"
	"os"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

// errKind 是挂载后端需要区分的错误类别，各后端再映射到自己的错误码（errno / NFS 状态 / HTTP）。
type errKind int

const (
	kOK errKind = iota
	kNoEnt
	kExist
	kNotDir
	kIsDir
	kNotEmpty
	kAccess
	kROFS
	kNotSup
	kXDev
	kNoSpc
	kFBig
	kInval
	kAgain
	kIO
)

func kindOf(err error) errKind {
	switch {
	case err == nil:
		return kOK
	case errors.Is(err, vfscache.ErrReadOnly):
		return kROFS
	case errors.Is(err, vfscache.ErrCrossDevice):
		return kXDev
	case errors.Is(err, vfs.ErrNotExist), errors.Is(err, fs.ErrNotExist):
		return kNoEnt
	case errors.Is(err, vfs.ErrExist), errors.Is(err, fs.ErrExist):
		return kExist
	case errors.Is(err, vfs.ErrNotDir):
		return kNotDir
	case errors.Is(err, vfs.ErrIsDir):
		return kIsDir
	case errors.Is(err, vfs.ErrNotEmpty):
		return kNotEmpty
	case errors.Is(err, vfs.ErrPermission), errors.Is(err, vfs.ErrAuthExpired), errors.Is(err, fs.ErrPermission):
		return kAccess
	case errors.Is(err, vfs.ErrNotSupported):
		return kNotSup
	case errors.Is(err, vfs.ErrQuotaExceeded):
		return kNoSpc
	case errors.Is(err, vfs.ErrTooLarge):
		return kFBig
	case errors.Is(err, vfs.ErrInvalidPath), errors.Is(err, vfs.ErrInvalidConfig):
		return kInval
	case errors.Is(err, vfs.ErrRateLimited):
		return kAgain
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return kIO
	}
	return kIO
}

// osErr 把错误包装成 os 包能识别的形式（WebDAV、NFS 后端按 os.IsNotExist 等判断）。
func osErr(op, path string, err error) error {
	if err == nil {
		return nil
	}
	var target error
	switch kindOf(err) {
	case kNoEnt:
		target = fs.ErrNotExist
	case kExist:
		target = fs.ErrExist
	case kAccess, kROFS:
		target = fs.ErrPermission
	default:
		return err
	}
	// os.IsNotExist 等只认 PathError.Err 本身等于 fs.ErrNotExist（不走 errors.Is 链），所以这里直接放哨兵错误。
	return &os.PathError{Op: op, Path: path, Err: target}
}
