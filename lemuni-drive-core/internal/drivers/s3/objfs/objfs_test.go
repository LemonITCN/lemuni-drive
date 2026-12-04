package objfs

import (
	"errors"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestCleanPrefix(t *testing.T) {
	for in, want := range map[string]string{"": "", "/": "", " /a/b/ ": "a/b", "备份/2026": "备份/2026"} {
		if got, err := CleanPrefix(in); err != nil || got != want {
			t.Errorf("%q => %q %v", in, got, err)
		}
	}
	for _, in := range []string{"a/../b", "a//b", `a\b`, "a/./b"} {
		if _, err := CleanPrefix(in); !errors.Is(err, vfs.ErrInvalidConfig) {
			t.Errorf("%q 应报错：%v", in, err)
		}
	}
}

func TestKeysAndPartSize(t *testing.T) {
	f := New(nil, Options{Prefix: "p/q", PartSize: 16 << 20, MaxParts: 10000})
	if f.fileKey("/a/b") != "p/q/a/b" || f.dirKey("/a") != "p/q/a/" || f.dirKey("/") != "p/q/" {
		t.Fatal("键映射不对")
	}
	if g := New(nil, Options{}); g.dirKey("/") != "" || g.fileKey("/x") != "x" {
		t.Fatal("无前缀时键映射不对")
	}
	if ps := f.partSizeFor(1 << 30); ps != 16<<20 {
		t.Fatalf("1 GiB 分片 %d", ps)
	}
	ps := f.partSizeFor(1 << 40)
	if ps%(1<<20) != 0 || (int64(1<<40)+ps-1)/ps > 10000 {
		t.Fatalf("1 TiB 分片 %d", ps)
	}
}

func TestContentDisposition(t *testing.T) {
	got := ContentDisposition(`报告 "1".txt`)
	want := `attachment; filename="__ _1_.txt"; filename*=UTF-8''%E6%8A%A5%E5%91%8A%20%221%22.txt`
	if got != want {
		t.Fatalf("%s", got)
	}
}
