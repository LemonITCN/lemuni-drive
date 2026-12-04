package placeholder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// fakeFS 只实现 Stat：/存储/目录 为目录，其余不存在。
type fakeFS struct{ engine.FS }

func (fakeFS) Stat(_ context.Context, _ *engine.Principal, p string) (engine.Entry, error) {
	switch p {
	case "/Disk", "/Disk/Photos":
		return engine.Entry{Entry: vfs.Entry{Path: p, IsDir: true}}, nil
	case "/Disk/a.txt":
		return engine.Entry{Entry: vfs.Entry{Path: p}}, nil
	}
	return engine.Entry{}, vfs.ErrNotExist
}

type fakeRoot struct {
	mu       sync.Mutex
	opt      Options
	stopped  bool
	unreg    bool
	pins     []string
	frees    []string
	pinState map[string]bool
}

func (f *fakeRoot) Stop() error       { f.mu.Lock(); defer f.mu.Unlock(); f.stopped = true; return nil }
func (f *fakeRoot) Unregister() error { f.mu.Lock(); defer f.mu.Unlock(); f.unreg = true; return nil }
func (f *fakeRoot) Pin(rel string, pin bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pins = append(f.pins, rel)
	f.pinState[rel] = pin
	return nil
}
func (f *fakeRoot) Free(rel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frees = append(f.frees, rel)
	return nil
}
func (f *fakeRoot) Status() Status {
	return Status{ID: f.opt.ID, Path: f.opt.Path, Source: f.opt.Source, Connected: !f.stopped}
}

func testManager(t *testing.T, dir string, started map[string]*fakeRoot, failing map[string]bool) *Manager {
	t.Helper()
	m, err := OpenManager(context.Background(), ManagerOptions{
		File: filepath.Join(dir, "syncroots.json"), FS: fakeFS{}, Principal: &engine.Principal{LocalOwner: true},
		start: func(_ context.Context, o Options) (syncRoot, error) {
			if failing[o.Name] {
				return nil, errors.New("模拟连接失败")
			}
			r := &fakeRoot{opt: o, pinState: map[string]bool{}}
			started[o.ID] = r
			return r, nil
		},
		defaultPath: func(name string) (string, error) { return filepath.Join(dir, "home", "LemuniDrive", name), nil },
		supported:   func() error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestManagerLifecycle(t *testing.T) {
	dir := t.TempDir()
	started := map[string]*fakeRoot{}
	m := testManager(t, dir, started, nil)
	if got := m.List(); len(got) != 0 {
		t.Fatalf("新建的 Manager 应为空：%v", got)
	}
	ctx := context.Background()
	for _, bad := range []struct{ name, src string }{{"", "/Disk"}, {"a:b", "/Disk"}, {"ok.", "/Disk"}, {"x", "/"}, {"x", "/Disk/a.txt"}} {
		if _, err := m.Add(ctx, bad.name, bad.src, ""); err == nil {
			t.Fatalf("%q %q 应被拒绝", bad.name, bad.src)
		}
	}
	if _, err := m.Add(ctx, "x", "/Missing", ""); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("源不存在应返回 ErrNotFound：%v", err)
	}
	v, err := m.Add(ctx, "Photos", "/Disk/Photos", "")
	if err != nil {
		t.Fatal(err)
	}
	if v.ID == "" || !v.Connected || v.Path != filepath.Join(dir, "home", "LemuniDrive", "Photos") {
		t.Fatalf("新建结果不对：%+v", v)
	}
	if _, err := m.Add(ctx, "photos", "/Disk", filepath.Join(dir, "other")); err == nil {
		t.Fatal("同名（不区分大小写）应被拒绝")
	}
	if _, err := m.Add(ctx, "Inner", "/Disk", filepath.Join(v.Path, "sub")); err == nil {
		t.Fatal("目录重叠应被拒绝")
	}
	// 固定与释放：本机路径 → 同步根内的相对路径
	if err := m.Pin(filepath.Join(v.Path, "2025", "a.jpg"), true); err != nil {
		t.Fatal(err)
	}
	if err := m.Free(v.Path); err != nil {
		t.Fatal(err)
	}
	fr := started[v.ID]
	if len(fr.pins) != 1 || fr.pins[0] != "/2025/a.jpg" || !fr.pinState["/2025/a.jpg"] {
		t.Fatalf("Pin 的相对路径不对：%v", fr.pins)
	}
	if len(fr.frees) != 1 || fr.frees[0] != "/" {
		t.Fatalf("Free 的相对路径不对：%v", fr.frees)
	}
	if err := m.Pin(filepath.Join(dir, "elsewhere", "x"), true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不在同步根里的路径应返回 ErrNotFound：%v", err)
	}
	// 配置持久化，重新打开后按配置连接
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if !fr.stopped || fr.unreg {
		t.Fatal("Close 应只断开、不注销")
	}
	b, err := os.ReadFile(filepath.Join(dir, "syncroots.json"))
	if err != nil || !strings.Contains(string(b), "/Disk/Photos") {
		t.Fatalf("配置没有写入：%v %s", err, b)
	}
	started2 := map[string]*fakeRoot{}
	m2 := testManager(t, dir, started2, nil)
	if l := m2.List(); len(l) != 1 || l[0].ID != v.ID || !l[0].Connected || started2[v.ID] == nil {
		t.Fatalf("重新打开后应恢复：%+v", l)
	}
	if err := m2.Remove(v.ID); err != nil {
		t.Fatal(err)
	}
	if !started2[v.ID].unreg {
		t.Fatal("Remove 应注销同步根")
	}
	if err := m2.Remove(v.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("重复删除应返回 ErrNotFound：%v", err)
	}
	if l := m2.List(); len(l) != 0 {
		t.Fatalf("删除后应为空：%+v", l)
	}
}

func TestManagerConnectFailureKept(t *testing.T) {
	dir := t.TempDir()
	started := map[string]*fakeRoot{}
	m := testManager(t, dir, started, nil)
	v, err := m.Add(context.Background(), "Docs", "/Disk", "")
	if err != nil {
		t.Fatal(err)
	}
	_ = m.Close()
	// 重新打开时连接失败：配置保留，列表里带原因，可以重新连接
	m2 := testManager(t, dir, map[string]*fakeRoot{}, map[string]bool{"Docs": true})
	l := m2.List()
	if len(l) != 1 || l[0].Connected || l[0].Error == "" {
		t.Fatalf("连接失败应保留配置并给出原因：%+v", l)
	}
	if err := m2.Pin(filepath.Join(v.Path, "x"), true); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("没有连接的同步根应返回原因：%v", err)
	}
	// 新建时连接失败：不保存
	m3 := testManager(t, t.TempDir(), map[string]*fakeRoot{}, map[string]bool{"Bad": true})
	if _, err := m3.Add(context.Background(), "Bad", "/Disk", ""); err == nil {
		t.Fatal("连接失败的新建应报错")
	}
	if len(m3.List()) != 0 {
		t.Fatal("连接失败的新建不应保存")
	}
}

func TestManagerUnsupportedPlatform(t *testing.T) {
	if Supported() == nil {
		t.Skip("本平台支持同步根")
	}
	m, err := OpenManager(context.Background(), ManagerOptions{File: filepath.Join(t.TempDir(), "s.json"), FS: fakeFS{}, Principal: &engine.Principal{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Add(context.Background(), "x", "/Disk", ""); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("不支持的平台应返回 ErrUnsupported：%v", err)
	}
}
