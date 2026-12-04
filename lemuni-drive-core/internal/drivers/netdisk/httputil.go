package netdisk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// MaxAttempts 是一次请求最多尝试的次数（docs/drivers.md §2：最多重试 5 次）。
const MaxAttempts = 5

// MaxBody 是读取接口响应的上限。
const MaxBody = 32 << 20

// Backoff 按第 attempt 次（从 0 开始）等待：500ms、1s、2s……；hint（如 Retry-After）在 1 分钟以内时优先。
func Backoff(ctx context.Context, attempt int, hint time.Duration) error {
	d := time.Duration(500<<attempt) * time.Millisecond
	if hint > 0 && hint < time.Minute {
		d = hint
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// RetryAfter 解析 Retry-After 头（秒）。
func RetryAfter(h http.Header) time.Duration {
	if v := h.Get("Retry-After"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 0
}

// SanitizeMsg 截断服务端说明：去掉其中的地址（可能带签名），限制长度。
func SanitizeMsg(s string) string {
	if i := strings.Index(s, "http"); i >= 0 {
		s = s[:i] + "…"
	}
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// NetErr 把网络错误包装成不含地址的 ErrUnavailable。
func NetErr(op, p string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: err}
	}
	return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "网络错误：" + SanitizeMsg(err.Error()), Err: err}
}

// RandHex 返回 n 字节随机数的十六进制。
func RandHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// UUID 返回随机 UUID（v4 形状）。
func UUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Response 是一次 HTTP 请求的结果（Body 已读完）。
type Response struct {
	Status int
	Header http.Header
	Body   []byte
	// Cookies 是响应里的 Set-Cookie（驱动用来更新会话 Cookie）。
	Cookies []*http.Cookie
}

// Do 发送请求，按 docs/drivers.md §2 重试：
//   - 网络错误与 5xx：idempotent 时指数退避重试（最多 MaxAttempts 次），否则直接返回；
//   - 429：总是重试（请求被拒绝、没有执行），用完次数返回 ErrRateLimited。
//
// build 每次尝试都会被调用（请求体要能重放）。返回的 Response 状态码可能是 4xx，由调用方解析。
func Do(ctx context.Context, hc *http.Client, op, name string, idempotent bool, build func() (*http.Request, error)) (*Response, error) {
	if hc == nil {
		return nil, vfs.Errorf(op, "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	for attempt := 0; ; attempt++ {
		req, err := build()
		if err != nil {
			return nil, vfs.Wrap(op, "", vfs.ErrInvalidConfig, err)
		}
		resp, err := hc.Do(req.WithContext(ctx))
		if err != nil {
			if idempotent && attempt < MaxAttempts-1 && ctx.Err() == nil && Backoff(ctx, attempt, 0) == nil {
				continue
			}
			return nil, NetErr(op, "", err)
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, MaxBody))
		resp.Body.Close()
		if rerr != nil {
			if idempotent && attempt < MaxAttempts-1 && ctx.Err() == nil && Backoff(ctx, attempt, 0) == nil {
				continue
			}
			return nil, NetErr(op, "", rerr)
		}
		switch {
		case resp.StatusCode == http.StatusTooManyRequests:
			ra := RetryAfter(resp.Header)
			if attempt < MaxAttempts-1 && Backoff(ctx, attempt, ra) == nil {
				continue
			}
			if ra <= 0 {
				ra = 10 * time.Second
			}
			return nil, &vfs.Error{Op: op, Kind: vfs.ErrRateLimited, Message: name + "：请求过于频繁，请稍后再试", Retry: ra}
		case resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout:
			if idempotent && attempt < MaxAttempts-1 && Backoff(ctx, attempt, RetryAfter(resp.Header)) == nil {
				continue
			}
			return nil, vfs.Errorf(op, "", vfs.ErrUnavailable, "%s：服务暂时不可用（HTTP %d）", name, resp.StatusCode)
		}
		return &Response{Status: resp.StatusCode, Header: resp.Header, Body: body, Cookies: resp.Cookies()}, nil
	}
}

// Relabel 给框架外产生的错误补上操作名与路径（已有路径的保留）。
func Relabel(err error, op, p string) error {
	if err == nil {
		return nil
	}
	var ve *vfs.Error
	if errors.As(err, &ve) {
		if ve.Path != "" {
			return err
		}
		cp := *ve
		cp.Path, cp.Op = p, op
		return &cp
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "操作已取消或超时", Err: err}
	}
	return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: SanitizeMsg(err.Error()), Err: err}
}

// APIError 构造一个网盘接口错误（Message 前缀网盘名）。
func APIError(name string, kind error, code any, msg string) error {
	msg = SanitizeMsg(msg)
	if msg == "" {
		msg = fmt.Sprintf("错误 %v", code)
	}
	return &vfs.Error{Op: "api", Kind: kind, Message: name + "：" + msg}
}

// FormatTime 把 Unix 秒 / 毫秒数转成时间（0 为零值）。
func UnixAuto(v int64) time.Time {
	if v <= 0 {
		return time.Time{}
	}
	if v > 1e11 {
		return time.UnixMilli(v)
	}
	return time.Unix(v, 0)
}
