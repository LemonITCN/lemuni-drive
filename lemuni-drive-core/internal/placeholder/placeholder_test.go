package placeholder

import (
	"context"
	"errors"
	"runtime"
	"testing"
)

func TestStartValidatesID(t *testing.T) {
	if _, err := Start(context.Background(), Options{ID: "../bad"}); err == nil || errors.Is(err, ErrUnsupported) {
		t.Fatalf("非法 ID 应先被拒绝：%v", err)
	}
}

func TestUnsupportedOutsideWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 上需要真实同步根环境，在 Windows 客户端阶段实测")
	}
	if err := Supported(); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := Start(context.Background(), Options{ID: "ok"}); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
}
