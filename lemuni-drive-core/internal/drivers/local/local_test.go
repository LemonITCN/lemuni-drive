package local

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func open(t *testing.T, dir string, deps vfs.Deps) *Storage {
	t.Helper()
	s, err := driver{}.Open(context.Background(), vfs.Config{"root": dir}, deps)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s.(*Storage)
}

func TestConformance(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir, vfs.Deps{AdminOwned: true})
	vfstest.Run(t, s, vfstest.Options{Features: driver{}.Features(nil)})
}

func TestRegistered(t *testing.T) {
	d, ok := vfs.Lookup("local")
	if !ok || !d.Info().AdminOnly {
		t.Fatalf("local driver not registered as admin-only")
	}
}

func TestOpenChecks(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if _, err := (driver{}).Open(ctx, vfs.Config{"root": dir}, vfs.Deps{}); !errors.Is(err, vfs.ErrPermission) {
		t.Errorf("non-admin: want ErrPermission, got %v", err)
	}
	if _, err := (driver{}).Open(ctx, vfs.Config{"root": "relative/dir"}, vfs.Deps{AdminOwned: true}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Errorf("relative root: want ErrInvalidConfig, got %v", err)
	}
	allowed := filepath.Join(dir, "allowed")
	other := filepath.Join(dir, "other")
	os.MkdirAll(allowed, 0o755)
	os.MkdirAll(other, 0o755)
	if _, err := (driver{}).Open(ctx, vfs.Config{"root": other}, vfs.Deps{AdminOwned: true, AllowedLocalRoots: []string{allowed}}); !errors.Is(err, vfs.ErrPermission) {
		t.Errorf("outside allowed roots: want ErrPermission, got %v", err)
	}
	// 前缀相同但不是子目录
	if _, err := (driver{}).Open(ctx, vfs.Config{"root": allowed + "x"}, vfs.Deps{AdminOwned: true, AllowedLocalRoots: []string{allowed}}); !errors.Is(err, vfs.ErrPermission) {
		t.Errorf("sibling with same prefix: want ErrPermission, got %v", err)
	}
	// 字面在白名单内、但是指向白名单外的符号链接
	link := filepath.Join(allowed, "link")
	if err := os.Symlink(other, link); err == nil {
		s, err := (driver{}).Open(ctx, vfs.Config{"root": link}, vfs.Deps{AdminOwned: true, AllowedLocalRoots: []string{allowed}})
		if err != nil {
			t.Fatalf("Open symlink root: %v", err)
		}
		if _, err := s.Stat(ctx, "/"); !errors.Is(err, vfs.ErrPermission) {
			t.Errorf("symlinked root escaping allowed roots: want ErrPermission, got %v", err)
		}
	}
	s := open(t, filepath.Join(allowed), vfs.Deps{AdminOwned: true, AllowedLocalRoots: []string{allowed}})
	if _, err := s.Stat(ctx, "/"); err != nil {
		t.Errorf("allowed root: %v", err)
	}
}

func TestSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink needs privilege on windows")
	}
	ctx := context.Background()
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	os.MkdirAll(root, 0o755)
	os.MkdirAll(outside, 0o755)
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600)
	os.WriteFile(filepath.Join(root, "inside.txt"), []byte("inside"), 0o644)
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Symlink(outside, filepath.Join(root, "evil-dir")))
	must(os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "evil-file")))
	must(os.Symlink("../outside/secret.txt", filepath.Join(root, "evil-rel")))
	must(os.Symlink("inside.txt", filepath.Join(root, "good-link")))
	s := open(t, root, vfs.Deps{AdminOwned: true})

	for _, p := range []string{"/evil-dir/secret.txt", "/evil-file", "/evil-rel"} {
		if _, err := s.Open(ctx, p, vfs.ReadOptions{Length: -1}); err == nil {
			t.Errorf("Open %s escaped root", p)
		}
		if _, err := s.Stat(ctx, p); err == nil {
			t.Errorf("Stat %s escaped root", p)
		}
	}
	if _, err := s.List(ctx, "/evil-dir", vfs.ListOptions{}); err == nil {
		t.Errorf("List through escaping symlink succeeded")
	}
	if _, err := s.Put(ctx, "/evil-dir/new.txt", bytes.NewReader([]byte("x")), vfs.PutOptions{Size: 1}); err == nil {
		t.Errorf("Put through escaping symlink succeeded")
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); err == nil {
		t.Errorf("file created outside root")
	}
	if _, err := s.Put(ctx, "/evil-file", bytes.NewReader([]byte("x")), vfs.PutOptions{Size: 1, Overwrite: true}); err != nil {
		// 覆盖符号链接本身（改名替换链接）是允许的，但不能写穿到外面
		t.Logf("overwrite symlink: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "secret.txt")); string(b) != "secret" {
		t.Errorf("outside file modified: %q", b)
	}
	if err := s.Remove(ctx, "/evil-dir"); err != nil {
		t.Errorf("Remove symlink: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "secret.txt")); err != nil {
		t.Errorf("Remove followed symlink: %v", err)
	}
	// 根目录内的符号链接正常工作
	rc, err := s.Open(ctx, "/good-link", vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatalf("Open good link: %v", err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "inside" {
		t.Errorf("good link content %q", b)
	}
	pg, err := s.List(ctx, "/", vfs.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range pg.Entries {
		if e.Name == "evil-rel" {
			t.Errorf("escaping symlink listed")
		}
	}
}

func TestMoveOverwriteDirAndCaseRename(t *testing.T) {
	ctx := context.Background()
	s := open(t, t.TempDir(), vfs.Deps{AdminOwned: true})
	put := func(p, data string) {
		if _, err := s.Put(ctx, p, bytes.NewReader([]byte(data)), vfs.PutOptions{Size: int64(len(data)), Overwrite: true}); err != nil {
			t.Fatal(err)
		}
	}
	put("/a/x.txt", "a")
	put("/b/y.txt", "b")
	if _, err := s.Move(ctx, "/a", "/b", false); !errors.Is(err, vfs.ErrExist) {
		t.Errorf("want ErrExist, got %v", err)
	}
	if _, err := s.Move(ctx, "/a", "/b", true); err != nil {
		t.Fatalf("Move overwrite dir: %v", err)
	}
	if _, err := s.Stat(ctx, "/b/x.txt"); err != nil {
		t.Errorf("moved content missing: %v", err)
	}
	if _, err := s.Stat(ctx, "/b/y.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("old target content should be gone: %v", err)
	}
	if _, err := s.Move(ctx, "/b", "/b/sub", false); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Errorf("move into itself: %v", err)
	}
	put("/case.txt", "c")
	if _, err := s.Move(ctx, "/case.txt", "/CASE.txt", false); err != nil {
		t.Fatalf("case rename: %v", err)
	}
	pg, _ := s.List(ctx, "/", vfs.ListOptions{})
	found := false
	for _, e := range pg.Entries {
		if e.Name == "CASE.txt" {
			found = true
		}
	}
	if !found {
		t.Errorf("case rename not visible: %+v", pg.Entries)
	}
	// 目录复制
	if _, err := s.Copy(ctx, "/b", "/c", false); err != nil {
		t.Fatalf("Copy dir: %v", err)
	}
	if _, err := s.Stat(ctx, "/c/x.txt"); err != nil {
		t.Errorf("copied dir content: %v", err)
	}
	if _, err := s.Copy(ctx, "/b", "/c", false); !errors.Is(err, vfs.ErrExist) {
		t.Errorf("copy onto existing: %v", err)
	}
	// 根目录不能删除
	if err := s.Remove(ctx, "/"); !errors.Is(err, vfs.ErrPermission) {
		t.Errorf("remove root: %v", err)
	}
}

func TestPutModTimeAndHiddenTemp(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := open(t, dir, vfs.Deps{AdminOwned: true})
	mt := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	e, err := s.Put(ctx, "/m.txt", bytes.NewReader([]byte("x")), vfs.PutOptions{Size: 1, ModTime: mt})
	if err != nil {
		t.Fatal(err)
	}
	if !e.ModTime.Equal(mt) {
		t.Errorf("modtime %v want %v", e.ModTime, mt)
	}
	os.WriteFile(filepath.Join(dir, tmpPrefix+"leftover"), []byte("x"), 0o644)
	pg, _ := s.List(ctx, "/", vfs.ListOptions{})
	for _, e := range pg.Entries {
		if e.Name != "m.txt" {
			t.Errorf("unexpected entry %q", e.Name)
		}
	}
	q, err := s.Quota(ctx)
	if err != nil && !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("Quota: %v", err)
	} else if err == nil && (q.Total <= 0 || q.Free < 0) {
		t.Errorf("Quota = %+v", q)
	}
}

func TestWatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := open(t, t.TempDir(), vfs.Deps{AdminOwned: true})
	s.watchEvery = 1
	ch, err := s.Watch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := s.Put(ctx, "/d/new.txt", bytes.NewReader([]byte("x")), vfs.PutOptions{Size: 1}); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	timeout := time.After(5 * time.Second)
	for !got["/d"] {
		select {
		case c := <-ch:
			got[c.Dir] = true
		case <-timeout:
			t.Fatalf("no change for /d, got %v", got)
		}
	}
	if !got["/"] {
		// 根目录多了子目录 d，也应该在同一轮里报告
		select {
		case c := <-ch:
			got[c.Dir] = true
		case <-time.After(2 * time.Second):
		}
		if !got["/"] {
			t.Errorf("root change missing: %v", got)
		}
	}
	cancel()
	for range ch {
	}
}
