package lemuni

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"testing/iotest"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestRel(t *testing.T) {
	cases := map[string]string{"/data": "/", "/data/": "/", "/data/a/b.txt": "/a/b.txt", "": "/", "x": "/"}
	for in, want := range cases {
		if got := rel(in); got != want {
			t.Errorf("rel(%q) = %q, want %q", in, got, want)
		}
	}
	s := New(nil, "data")
	if s.uni("/") != "/data" || s.uni("/a b") != "/data/a b" {
		t.Errorf("uni 不对：%q %q", s.uni("/"), s.uni("/a b"))
	}
}

func TestSizedReader(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 1000)
	// 恰好
	r := &sizedReader{src: iotest.OneByteReader(bytes.NewReader(data)), size: 1000}
	got, err := io.ReadAll(r)
	if err != nil || len(got) != 1000 {
		t.Fatalf("恰好：%d %v", len(got), err)
	}
	// 长了：最后一段交出之前就报错（服务器收不全）
	r = &sizedReader{src: bytes.NewReader(append(data, 'y')), size: 1000}
	got, err = io.ReadAll(r)
	if !errors.Is(err, vfs.ErrSizeMismatch) || len(got) >= 1000 {
		t.Fatalf("长了：%d %v", len(got), err)
	}
	// 短了
	r = &sizedReader{src: bytes.NewReader(data[:10]), size: 1000}
	if _, err = io.ReadAll(r); !errors.Is(err, vfs.ErrSizeMismatch) {
		t.Fatalf("短了：%v", err)
	}
	// 未知大小
	r = &sizedReader{src: bytes.NewReader(data), size: -1}
	if got, err = io.ReadAll(r); err != nil || len(got) != 1000 {
		t.Fatalf("未知大小：%d %v", len(got), err)
	}
}

func TestDriverNotAddable(t *testing.T) {
	d, ok := vfs.Lookup("lemuni")
	if !ok || !d.Info().Hidden {
		t.Fatal("lemuni 驱动应注册且隐藏")
	}
	if _, err := d.Open(context.Background(), vfs.Config{}, vfs.Deps{}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("手动添加应被拒绝：%v", err)
	}
}
