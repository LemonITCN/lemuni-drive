//go:build linux && fuse_e2e

package mount

// 真实 FUSE 挂载测试，只在 CI（Linux runner，已安装 fuse3）里用 -tags fuse_e2e 运行：
//   go test -tags fuse_e2e -run FUSEMount ./internal/mount/

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache/fakefs"
)

func TestFUSEMountLinux(t *testing.T) {
	if ok, reason := fuseAvailable(); !ok {
		t.Skip(reason)
	}
	fs := fakefs.New()
	orig := randBytes(200 << 10)
	fs.PutFile("/s/doc/a.bin", orig)
	fs.PutFile("/s/readme.txt", []byte("hello fuse"))
	m := newTestManager(t, fs, nil)
	mp := filepath.Join(t.TempDir(), "mp")
	st, err := m.Mount(bg, admin(), Config{ID: "f1", Name: "f1", Source: "/s", Backend: BackendFUSE, MountPoint: mp})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(bg, 15*time.Second)
		defer cancel()
		m.Unmount(ctx, "f1", true)
	})
	if st.ActiveBackend != BackendFUSE {
		t.Fatalf("状态不对：%+v", st)
	}
	if b, err := os.ReadFile(filepath.Join(mp, "readme.txt")); err != nil || string(b) != "hello fuse" {
		t.Fatalf("读取：%q %v", b, err)
	}
	ents, err := os.ReadDir(mp)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "doc,readme.txt" {
		t.Fatalf("列目录：%v", names)
	}
	payload := randBytes(300 << 10)
	if err := os.WriteFile(filepath.Join(mp, "doc", "new.bin"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(mp, "doc", "new.bin")); err != nil || !bytes.Equal(b, payload) {
		t.Fatal("写入后读回不一致")
	}
	f, err := os.OpenFile(filepath.Join(mp, "doc", "a.bin"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteAt([]byte("MIDDLE"), 100<<10)
	f.Close()
	want := append([]byte(nil), orig...)
	copy(want[100<<10:], "MIDDLE")
	if err := os.Mkdir(filepath.Join(mp, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(mp, "readme.txt"), filepath.Join(mp, "sub", "r2.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(mp, "sub", "r2.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.ReadFile("/s/sub/r2.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatal("删除后存储里应不存在")
	}
	waitUntil(t, 10*time.Second, "上传", func() bool {
		a, err1 := fs.ReadFile("/s/doc/new.bin")
		b, err2 := fs.ReadFile("/s/doc/a.bin")
		return err1 == nil && err2 == nil && bytes.Equal(a, payload) && bytes.Equal(b, want)
	})
	ctx, cancel := context.WithTimeout(bg, 15*time.Second)
	defer cancel()
	if err := m.Unmount(ctx, "f1", false); err != nil {
		t.Fatal(err)
	}
}
