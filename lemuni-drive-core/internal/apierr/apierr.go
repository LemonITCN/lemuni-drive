// Package apierr 定义接口、MCP、命令行共用的错误码与 HTTP 状态（spec §15）。
//
// 各模块返回 *Error（可直接给调用方看的错误），或返回能归类的错误（vfs.Err*、store.ErrNotFound 等），
// From 统一转换。归不了类的错误一律当内部错误：只回「服务器内部错误」，细节由调用方记日志，
// 防止把底层错误里的地址、签名、路径等泄露给网络调用方（spec §12.3）。
package apierr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/netsafe"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 错误码（稳定，前端与 AI 按它判断；新增只加不改）。
const (
	CodeBadRequest        = "bad_request"
	CodeInvalidPath       = "invalid_path"
	CodeInvalidConfig     = "invalid_config"
	CodeUnauthorized      = "unauthorized"             // 未登录或会话 / 令牌失效
	CodeBadCredentials    = "bad_credentials"          // 用户名或密码错误
	CodeBadCode           = "bad_code"                 // 两步验证码 / 恢复码错误
	CodeTOTPRequired      = "totp_required"            // 需要先完成两步验证
	CodeTOTPSetupRequired = "totp_setup_required"      // 需要先绑定两步验证
	CodeReauthRequired    = "reauth_required"          // 敏感操作需要 10 分钟内重新验证身份
	CodePasswordChange    = "password_change_required" // 管理员要求先修改密码
	CodeCSRF              = "csrf_failed"
	CodeForbidden         = "forbidden"
	CodePermission        = "permission_denied"
	CodeBlockedAddress    = "blocked_address" // 出站地址被安全策略拦截
	CodeNotFound          = "not_found"
	CodeExists            = "already_exists"
	CodeNotDir            = "not_a_directory"
	CodeIsDir             = "is_a_directory"
	CodeNotEmpty          = "directory_not_empty"
	CodeConflict          = "conflict"
	CodeSizeMismatch      = "size_mismatch"
	CodeTooLarge          = "too_large"
	CodeRateLimited       = "rate_limited"
	CodeQuotaExceeded     = "quota_exceeded"
	CodeAuthExpired       = "auth_expired" // 存储的登录凭据失效，需要重新登录该存储（不是本服务的会话失效）
	CodeNotSupported      = "not_supported"
	CodeUnavailable       = "unavailable"
	CodeSetupRequired     = "setup_required" // Web 端尚未初始化
	CodeServerDisabled    = "server_disabled"
	CodeTimeout           = "timeout"
	CodeCanceled          = "canceled"
	CodeInternal          = "internal"
	// 分享链接（docs/spec.md §8.4）
	CodeSharePassword        = "share_password_required" // 需要提取码或提取码错误
	CodeShareUnavailable     = "share_unavailable"       // 分享已失效 / 被取消 / 被屏蔽
	CodeVerificationRequired = "verification_required"   // 网盘要求人工验证，到浏览器里打开链接完成后重试
)

// statusOf 是错误码对应的 HTTP 状态。
var statusOf = map[string]int{
	CodeBadRequest:           http.StatusBadRequest,
	CodeInvalidPath:          http.StatusBadRequest,
	CodeInvalidConfig:        http.StatusBadRequest,
	CodeUnauthorized:         http.StatusUnauthorized,
	CodeBadCredentials:       http.StatusUnauthorized,
	CodeBadCode:              http.StatusUnauthorized,
	CodeTOTPRequired:         http.StatusUnauthorized,
	CodeTOTPSetupRequired:    http.StatusForbidden,
	CodePasswordChange:       http.StatusForbidden,
	CodeReauthRequired:       http.StatusForbidden,
	CodeCSRF:                 http.StatusForbidden,
	CodeForbidden:            http.StatusForbidden,
	CodePermission:           http.StatusForbidden,
	CodeBlockedAddress:       http.StatusForbidden,
	CodeNotFound:             http.StatusNotFound,
	CodeExists:               http.StatusConflict,
	CodeNotDir:               http.StatusConflict,
	CodeIsDir:                http.StatusConflict,
	CodeNotEmpty:             http.StatusConflict,
	CodeConflict:             http.StatusConflict,
	CodeSizeMismatch:         http.StatusBadRequest,
	CodeTooLarge:             http.StatusRequestEntityTooLarge,
	CodeRateLimited:          http.StatusTooManyRequests,
	CodeQuotaExceeded:        http.StatusInsufficientStorage,
	CodeAuthExpired:          http.StatusFailedDependency,
	CodeNotSupported:         http.StatusNotImplemented,
	CodeUnavailable:          http.StatusServiceUnavailable,
	CodeSharePassword:        http.StatusForbidden,
	CodeShareUnavailable:     http.StatusGone,
	CodeVerificationRequired: http.StatusForbidden,
	CodeSetupRequired:        http.StatusForbidden,
	CodeServerDisabled:       http.StatusServiceUnavailable,
	CodeTimeout:              http.StatusGatewayTimeout,
	CodeCanceled:             499,
	CodeInternal:             http.StatusInternalServerError,
}

// defaultMessage 是各错误码的默认中文说明。
var defaultMessage = map[string]string{
	CodeBadRequest:           "请求不正确",
	CodeInvalidPath:          "路径不正确",
	CodeInvalidConfig:        "配置不正确",
	CodeUnauthorized:         "请先登录",
	CodeBadCredentials:       "用户名或密码错误",
	CodeBadCode:              "验证码不正确",
	CodeTOTPRequired:         "请输入两步验证码",
	CodeTOTPSetupRequired:    "请先绑定两步验证",
	CodePasswordChange:       "请先修改密码",
	CodeReauthRequired:       "这是敏感操作，请重新验证身份",
	CodeCSRF:                 "请求来源校验失败，请刷新页面后重试",
	CodeForbidden:            "没有权限",
	CodePermission:           "没有权限",
	CodeBlockedAddress:       "目标地址是内网、回环或云元数据地址，已被安全策略拦截",
	CodeNotFound:             "文件或资源不存在",
	CodeExists:               "已存在同名文件或资源",
	CodeNotDir:               "不是目录",
	CodeIsDir:                "是目录",
	CodeNotEmpty:             "目录不为空",
	CodeConflict:             "内容已被修改或状态冲突，请刷新后重试",
	CodeSizeMismatch:         "写入的长度与声明的大小不一致",
	CodeTooLarge:             "超出大小上限",
	CodeRateLimited:          "请求过于频繁，请稍后再试",
	CodeQuotaExceeded:        "存储空间不足",
	CodeAuthExpired:          "存储的登录已失效，请重新登录该存储",
	CodeNotSupported:         "该存储不支持此操作",
	CodeUnavailable:          "存储暂时不可用，请稍后重试",
	CodeSharePassword:        "需要提取码，或提取码不正确",
	CodeShareUnavailable:     "分享已失效（过期、被取消或被屏蔽）",
	CodeVerificationRequired: "网盘要求人工验证，请在浏览器里打开该链接完成验证后重试",
	CodeSetupRequired:        "Web 端尚未完成初始化",
	CodeServerDisabled:       "Web 端未开启",
	CodeTimeout:              "操作超时",
	CodeCanceled:             "操作已取消",
	CodeInternal:             "服务器内部错误",
}

// Error 是可以直接给调用方看的错误。
type Error struct {
	Status  int            `json:"-"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Detail  map[string]any `json:"detail,omitempty"`
	// RetryAfter 非零时写 Retry-After 头（限流、锁定、后端暂时不可用）。
	RetryAfter time.Duration `json:"-"`
	// cause 是底层错误，只给本机日志用，不会输出给调用方。
	cause error
}

func (e *Error) Error() string { return e.Message }

// Unwrap 返回底层错误（日志用）。
func (e *Error) Unwrap() error { return e.cause }

// Internal 表示这是内部错误（调用方应记录 Cause 到日志）。
func (e *Error) Internal() bool { return e.Status >= 500 && e.Code == CodeInternal }

// Cause 返回底层错误（可能为 nil）。只用于本机日志。
func (e *Error) Cause() error { return e.cause }

// New 用错误码创建错误；msg 为空时用默认说明。
func New(code, msg string) *Error {
	st, ok := statusOf[code]
	if !ok {
		st = http.StatusBadRequest
	}
	if msg == "" {
		msg = defaultMessage[code]
	}
	return &Error{Status: st, Code: code, Message: msg}
}

// Newf 用错误码与格式化说明创建错误。
func Newf(code, format string, args ...any) *Error { return New(code, fmt.Sprintf(format, args...)) }

// WithDetail 附加结构化细节（不得含凭据）。
func (e *Error) WithDetail(k string, v any) *Error {
	c := *e
	c.Detail = make(map[string]any, len(e.Detail)+1)
	for kk, vv := range e.Detail {
		c.Detail[kk] = vv
	}
	c.Detail[k] = v
	return &c
}

// WithRetry 设置建议的重试间隔。
func (e *Error) WithRetry(d time.Duration) *Error {
	c := *e
	c.RetryAfter = d
	if d > 0 {
		c.Detail = make(map[string]any, len(e.Detail)+1)
		for kk, vv := range e.Detail {
			c.Detail[kk] = vv
		}
		c.Detail["retry_after"] = int64((d + time.Second - 1) / time.Second)
	}
	return &c
}

// WithCause 记录底层错误（只进本机日志）。
func (e *Error) WithCause(err error) *Error {
	c := *e
	c.cause = err
	return &c
}

// Status 返回错误码对应的 HTTP 状态。
func Status(code string) int {
	if st, ok := statusOf[code]; ok {
		return st
	}
	return http.StatusInternalServerError
}

// 便捷构造。
func BadRequest(format string, args ...any) *Error { return Newf(CodeBadRequest, format, args...) }
func NotFound(what string) *Error                  { return New(CodeNotFound, what+"不存在") }
func Forbidden(msg string) *Error                  { return New(CodeForbidden, msg) }
func Conflict(msg string) *Error                   { return New(CodeConflict, msg) }

// vfsCodes 是 vfs 统一错误到错误码的映射。
var vfsCodes = []struct {
	err  error
	code string
}{
	{vfs.ErrNotExist, CodeNotFound},
	{vfs.ErrExist, CodeExists},
	{vfs.ErrNotDir, CodeNotDir},
	{vfs.ErrIsDir, CodeIsDir},
	{vfs.ErrNotEmpty, CodeNotEmpty},
	{vfs.ErrPermission, CodePermission},
	{vfs.ErrAuthExpired, CodeAuthExpired},
	{vfs.ErrRateLimited, CodeRateLimited},
	{vfs.ErrQuotaExceeded, CodeQuotaExceeded},
	{vfs.ErrNotSupported, CodeNotSupported},
	{vfs.ErrInvalidPath, CodeInvalidPath},
	{vfs.ErrInvalidConfig, CodeInvalidConfig},
	{vfs.ErrInvalidArgument, CodeBadRequest},
	{vfs.ErrTooLarge, CodeTooLarge},
	{vfs.ErrSizeMismatch, CodeSizeMismatch},
	{vfs.ErrConflict, CodeConflict},
	{vfs.ErrUnavailable, CodeUnavailable},
	{vfs.ErrSharePassword, CodeSharePassword},
	{vfs.ErrShareUnavailable, CodeShareUnavailable},
	{vfs.ErrVerificationRequired, CodeVerificationRequired},
}

// From 把任意错误转换成 *Error。nil 返回 nil。
//   - *Error 原样返回；
//   - vfs 统一错误：取对应错误码，说明用 vfs.Error.Message（驱动保证不含凭据），没有则用默认说明；
//   - store.ErrNotFound / store.ErrDuplicate；netsafe.ErrBlocked；context 取消 / 超时；
//   - 其余一律是内部错误，说明固定为「服务器内部错误」，原错误放在 Cause 里供日志使用。
func From(err error) *Error {
	if err == nil {
		return nil
	}
	var ae *Error
	if errors.As(err, &ae) {
		return ae
	}
	for _, m := range vfsCodes {
		if errors.Is(err, m.err) {
			e := New(m.code, "").WithCause(err)
			var ve *vfs.Error
			if errors.As(err, &ve) {
				if ve.Message != "" {
					e.Message = ve.Message
				}
				if ve.Retry > 0 {
					e = e.WithRetry(ve.Retry)
				}
			}
			return e
		}
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return New(CodeNotFound, "").WithCause(err)
	case errors.Is(err, store.ErrDuplicate):
		return New(CodeExists, "").WithCause(err)
	case errors.Is(err, netsafe.ErrBlocked):
		return New(CodeBlockedAddress, "").WithCause(err)
	case errors.Is(err, context.DeadlineExceeded):
		return New(CodeTimeout, "").WithCause(err)
	case errors.Is(err, context.Canceled):
		return New(CodeCanceled, "").WithCause(err)
	}
	return New(CodeInternal, "").WithCause(err)
}

// Body 是错误响应体：{"error": {...}}。
type Body struct {
	Error *Error `json:"error"`
}

// Write 把错误写成 JSON 响应。返回转换后的 *Error（调用方据 Internal() 决定是否记日志）。
func Write(w http.ResponseWriter, err error) *Error {
	e := From(err)
	if e == nil {
		e = New(CodeInternal, "")
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if e.RetryAfter > 0 {
		h.Set("Retry-After", strconv.FormatInt(int64((e.RetryAfter+time.Second-1)/time.Second), 10))
	}
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(Body{Error: e})
	return e
}

// ExitCode 把错误映射为命令行退出码（spec §5）：1 一般错误；2 参数错误；4 权限不足；5 未找到。
// 「守护进程未运行」（3）由命令行自己判断。
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	e := From(err)
	switch e.Code {
	case CodeBadRequest, CodeInvalidPath, CodeInvalidConfig:
		return 2
	case CodeForbidden, CodePermission, CodeUnauthorized, CodeReauthRequired, CodeBlockedAddress:
		return 4
	case CodeNotFound:
		return 5
	}
	return 1
}
