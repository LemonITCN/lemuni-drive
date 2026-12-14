package vfs

import (
	"errors"
	"fmt"
	"time"
)

// 统一错误。驱动返回的错误必须能用 errors.Is 归到下面某一类（用 Wrap / 自定义 Unwrap），
// 引擎与接口据此给出稳定的错误码（internal/apierr）。归不了类的错误按 internal 处理。
var (
	ErrNotExist      = errors.New("not_found")
	ErrExist         = errors.New("already_exists")
	ErrNotDir        = errors.New("not_a_directory")
	ErrIsDir         = errors.New("is_a_directory")
	ErrNotEmpty      = errors.New("directory_not_empty")
	ErrPermission    = errors.New("permission_denied")
	ErrAuthExpired   = errors.New("auth_expired") // 凭据失效，需要重新登录
	ErrRateLimited   = errors.New("rate_limited")
	ErrQuotaExceeded = errors.New("quota_exceeded")
	ErrNotSupported  = errors.New("not_supported")
	ErrInvalidPath   = errors.New("invalid_path")
	ErrInvalidConfig = errors.New("invalid_config")
	ErrTooLarge      = errors.New("too_large")
	ErrSizeMismatch  = errors.New("size_mismatch")
	ErrConflict      = errors.New("conflict")    // 并发修改、哈希前置条件不满足
	ErrUnavailable   = errors.New("unavailable") // 后端暂时不可用（可重试）
	// ErrInvalidArgument 调用参数不对（如访问链接指定了不属于该存储的域名、有效期超过上限），对外是 bad_request。
	ErrInvalidArgument = errors.New("bad_request")
)

// Error 携带操作、路径与人能看懂的说明，并能 errors.Is 到某个统一错误。
type Error struct {
	Op      string        // list / stat / open / put / mkdir / remove / move / copy …
	Path    string        // 相对存储根
	Kind    error         // 上面的统一错误之一
	Message string        // 给人看的说明（中文，不含凭据）
	Err     error         // 底层错误（可为 nil，不会原样暴露给网络调用方）
	Retry   time.Duration // ErrRateLimited / ErrUnavailable 时建议的重试间隔
}

func (e *Error) Error() string {
	msg := e.Message
	if msg == "" && e.Err != nil {
		msg = e.Err.Error()
	}
	if msg == "" && e.Kind != nil {
		msg = e.Kind.Error()
	}
	if e.Path != "" {
		return fmt.Sprintf("%s %s: %s", e.Op, e.Path, msg)
	}
	return fmt.Sprintf("%s: %s", e.Op, msg)
}

// Is 让 errors.Is(err, vfs.ErrNotExist) 等成立。
func (e *Error) Is(target error) bool { return e.Kind != nil && e.Kind == target }

func (e *Error) Unwrap() error { return e.Err }

// Wrap 构造一个 *Error。
func Wrap(op, path string, kind error, err error) error {
	return &Error{Op: op, Path: path, Kind: kind, Err: err}
}

// Errorf 构造一个带说明的 *Error。
func Errorf(op, path string, kind error, format string, args ...any) error {
	return &Error{Op: op, Path: path, Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// KindOf 返回错误所属的统一错误；归不了类返回 nil。
func KindOf(err error) error {
	for _, k := range []error{ErrNotExist, ErrExist, ErrNotDir, ErrIsDir, ErrNotEmpty, ErrPermission,
		ErrAuthExpired, ErrRateLimited, ErrQuotaExceeded, ErrNotSupported, ErrInvalidPath, ErrInvalidConfig,
		ErrTooLarge, ErrSizeMismatch, ErrConflict, ErrUnavailable,
		ErrSharePassword, ErrShareUnavailable, ErrVerificationRequired} {
		if errors.Is(err, k) {
			return k
		}
	}
	return nil
}
