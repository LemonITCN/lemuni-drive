package apierr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/netsafe"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestFromVFS(t *testing.T) {
	cases := []struct {
		err    error
		code   string
		status int
	}{
		{vfs.Wrap("stat", "/a", vfs.ErrNotExist, nil), CodeNotFound, 404},
		{vfs.ErrExist, CodeExists, 409},
		{vfs.ErrPermission, CodePermission, 403},
		{vfs.ErrAuthExpired, CodeAuthExpired, 424},
		{vfs.ErrRateLimited, CodeRateLimited, 429},
		{vfs.ErrQuotaExceeded, CodeQuotaExceeded, 507},
		{vfs.ErrNotSupported, CodeNotSupported, 501},
		{vfs.ErrInvalidPath, CodeInvalidPath, 400},
		{vfs.ErrTooLarge, CodeTooLarge, 413},
		{vfs.ErrConflict, CodeConflict, 409},
		{vfs.ErrUnavailable, CodeUnavailable, 503},
		{fmt.Errorf("包装：%w", vfs.ErrNotEmpty), CodeNotEmpty, 409},
		{store.ErrNotFound, CodeNotFound, 404},
		{fmt.Errorf("%w（x）", store.ErrDuplicate), CodeExists, 409},
		{fmt.Errorf("dial: %w", netsafe.ErrBlocked), CodeBlockedAddress, 403},
		{context.DeadlineExceeded, CodeTimeout, 504},
	}
	for _, c := range cases {
		e := From(c.err)
		if e.Code != c.code || e.Status != c.status {
			t.Errorf("%v → %s/%d，期望 %s/%d", c.err, e.Code, e.Status, c.code, c.status)
		}
	}
	if From(nil) != nil {
		t.Fatal("nil 应返回 nil")
	}
}

func TestVFSMessageAndRetry(t *testing.T) {
	err := &vfs.Error{Op: "put", Path: "/x", Kind: vfs.ErrRateLimited, Message: "百度网盘限流", Err: errors.New("secret=abc"), Retry: 3 * time.Second}
	e := From(err)
	if e.Message != "百度网盘限流" || e.RetryAfter != 3*time.Second || e.Detail["retry_after"] != int64(3) {
		t.Fatalf("%+v", e)
	}
	// 没有 Message 时不能把底层错误原样给出去
	e = From(vfs.Wrap("get", "/x", vfs.ErrNotExist, errors.New("https://host/?Signature=abc")))
	if strings.Contains(e.Message, "Signature") {
		t.Fatal("底层错误泄露到了说明里")
	}
}

func TestInternalHidden(t *testing.T) {
	e := From(errors.New("open /var/lib/x: password=hunter2"))
	if e.Code != CodeInternal || e.Status != 500 || strings.Contains(e.Message, "hunter2") || !e.Internal() || e.Cause() == nil {
		t.Fatalf("%+v", e)
	}
}

func TestWrite(t *testing.T) {
	rec := httptest.NewRecorder()
	Write(rec, New(CodeRateLimited, "").WithRetry(1500*time.Millisecond))
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	var body struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Detail  map[string]any `json:"detail"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code != CodeRateLimited || body.Error.Message == "" {
		t.Fatalf("%s %v", rec.Body.String(), err)
	}
	rec = httptest.NewRecorder()
	Write(rec, errors.New("boom"))
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "boom") {
		t.Fatalf("内部错误不应泄露细节：%s", rec.Body.String())
	}
}

func TestWithDoesNotMutateShared(t *testing.T) {
	base := New(CodeBadRequest, "x")
	_ = base.WithDetail("a", 1).WithRetry(time.Second)
	if base.Detail != nil || base.RetryAfter != 0 {
		t.Fatal("With* 不应修改原错误")
	}
}

func TestExitCode(t *testing.T) {
	if ExitCode(nil) != 0 || ExitCode(vfs.ErrNotExist) != 5 || ExitCode(vfs.ErrPermission) != 4 || ExitCode(vfs.ErrInvalidPath) != 2 || ExitCode(errors.New("x")) != 1 {
		t.Fatal("退出码映射不对")
	}
}

func TestAllCodesHaveStatusAndMessage(t *testing.T) {
	for code := range statusOf {
		if defaultMessage[code] == "" {
			t.Errorf("%s 缺少默认说明", code)
		}
	}
}
