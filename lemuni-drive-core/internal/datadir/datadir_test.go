package datadir

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestEnsureCreatesPrivateDirs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	d, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{d.Root, d.SnapshotsPath(), d.CachePath(), d.SpoolPath(), d.TrashMetaPath(), d.LogsPath()} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatalf("%s 未创建：%v", p, err)
		}
		if runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
			t.Fatalf("%s 权限是 %v，应为 0700", p, st.Mode().Perm())
		}
	}
	// 已存在但权限过宽的目录要收紧
	if runtime.GOOS != "windows" {
		if err := os.Chmod(d.CachePath(), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := d.Ensure(); err != nil {
			t.Fatal(err)
		}
		st, _ := os.Stat(d.CachePath())
		if st.Mode().Perm() != 0o700 {
			t.Fatalf("权限没有收紧：%v", st.Mode().Perm())
		}
	}
}

func TestLockIsExclusive(t *testing.T) {
	d, _ := New(t.TempDir())
	l1, err := d.AcquireLock()
	if err != nil {
		t.Fatal(err)
	}
	if !d.Locked() {
		t.Fatal("持有锁时 Locked 应为真")
	}
	if _, err := d.AcquireLock(); !errors.Is(err, ErrLocked) {
		t.Fatalf("第二次获取锁应失败，得到 %v", err)
	}
	if err := l1.Release(); err != nil {
		t.Fatal(err)
	}
	if d.Locked() {
		t.Fatal("释放后 Locked 应为假")
	}
	l2, err := d.AcquireLock()
	if err != nil {
		t.Fatalf("释放后应能重新获取：%v", err)
	}
	_ = l2.Release()
}

func TestDefaultIsAbsoluteOrDocker(t *testing.T) {
	t.Setenv(EnvInDocker, "1")
	if Default() != "/data" {
		t.Fatalf("Docker 默认应为 /data，得到 %s", Default())
	}
	t.Setenv(EnvInDocker, "")
	if p := Default(); !filepath.IsAbs(p) {
		t.Fatalf("默认数据目录应为绝对路径：%s", p)
	}
}
