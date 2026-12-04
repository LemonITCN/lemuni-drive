//go:build darwin

package mount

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

// TestNFSMountDarwin 真实挂载一次本机 NFS（不需要 sudo），用普通文件操作验证读写。
// 设置 LEMUNI_SKIP_NFS_MOUNT=1 或 -short 时跳过。
func TestNFSMountDarwin(t *testing.T) {
	if testing.Short() || os.Getenv("LEMUNI_SKIP_NFS_MOUNT") != "" {
		t.Skip("跳过真实 NFS 挂载")
	}
	fs := fakefs.New()
	orig := randBytes(200 << 10)
	fs.PutFile("/s/doc/a.bin", orig)
	fs.PutFile("/s/readme.txt", []byte("hello nfs"))
	m := newTestManager(t, fs, nil)
	mp := filepath.Join(t.TempDir(), "mp")
	st, err := m.Mount(bg, admin(), Config{ID: "nfs1", Name: "nfs1", Source: "/s", Backend: BackendNFS, MountPoint: mp})
	if err != nil {
		if strings.Contains(err.Error(), "Operation not permitted") || strings.Contains(err.Error(), "Permission denied") {
			t.Skipf("当前环境不允许普通用户挂载 NFS：%v", err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(bg, 15*time.Second)
		defer cancel()
		m.Unmount(ctx, "nfs1", true)
	})
	if st.ActiveBackend != BackendNFS || st.MountPoint != mp {
		t.Fatalf("状态不对：%+v", st)
	}

	// 读
	if b, err := os.ReadFile(filepath.Join(mp, "readme.txt")); err != nil || string(b) != "hello nfs" {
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
	if b, err := os.ReadFile(filepath.Join(mp, "doc", "a.bin")); err != nil || !bytes.Equal(b, orig) {
		t.Fatalf("读取大文件不一致：%v", err)
	}

	// 写新文件
	payload := randBytes(300 << 10)
	if err := os.WriteFile(filepath.Join(mp, "doc", "new.bin"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(mp, "doc", "new.bin")); err != nil || !bytes.Equal(b, payload) {
		t.Fatalf("写入后读回不一致：%v", err)
	}
	// 修改已有文件的中间部分
	f, err := os.OpenFile(filepath.Join(mp, "doc", "a.bin"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("MIDDLE"), 100<<10); err != nil {
		t.Fatal(err)
	}
	f.Close()
	want := append([]byte(nil), orig...)
	copy(want[100<<10:], "MIDDLE")

	// 目录、改名、删除
	if err := os.Mkdir(filepath.Join(mp, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(mp, "readme.txt"), filepath.Join(mp, "sub", "readme2.txt")); err != nil {
		t.Fatal(err)
	}
	if b, _ := fs.ReadFile("/s/sub/readme2.txt"); string(b) != "hello nfs" {
		t.Fatal("改名后存储里应在新位置")
	}
	if err := os.Remove(filepath.Join(mp, "sub", "readme2.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.ReadFile("/s/sub/readme2.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatal("删除后存储里应不存在")
	}

	waitUntil(t, 10*time.Second, "新文件上传", func() bool {
		b, err := fs.ReadFile("/s/doc/new.bin")
		return err == nil && bytes.Equal(b, payload)
	})
	waitUntil(t, 10*time.Second, "修改上传", func() bool {
		b, err := fs.ReadFile("/s/doc/a.bin")
		return err == nil && bytes.Equal(b, want)
	})

	ctx, cancel := context.WithTimeout(bg, 15*time.Second)
	defer cancel()
	if err := m.Unmount(ctx, "nfs1", false); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(mp); len(ents) != 0 {
		t.Fatal("卸载后挂载点应为空目录")
	}
}
