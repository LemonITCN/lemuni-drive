package selfupdate

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
)

type fakeEvents struct {
	mu  sync.Mutex
	got []engine.Event
}

func (f *fakeEvents) Publish(e engine.Event) {
	f.mu.Lock()
	f.got = append(f.got, e)
	f.mu.Unlock()
}

func (f *fakeEvents) Subscribe(context.Context, *engine.Principal) <-chan engine.Event { return nil }

func (f *fakeEvents) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.got)
}

type fakeSettings map[string]bool

func (s fakeSettings) GetSetting(_ context.Context, key string, out any) error {
	v, ok := s[key]
	if !ok {
		return errors.New("未设置")
	}
	*(out.(*bool)) = v
	return nil
}

func TestManagerCheckPublishesOnce(t *testing.T) {
	k := newKit(t, "linux")
	srv := fakeGitHub(t, k.release(t, "0.2.0", "linux", "amd64", "x"))
	ev := &fakeEvents{}
	m := NewManager(ManagerOptions{Updater: k.updater(srv, "0.1.0", "linux", "amd64"), Events: ev, Settings: fakeSettings{api.SettingAutoUpdate: true}})
	if info := m.Info(context.Background()); info.CheckedAt != nil || info.Available {
		t.Fatalf("没检查过时不应有结果：%+v", info)
	}
	for i := 0; i < 3; i++ {
		info, err := m.Check(context.Background())
		if err != nil || !info.Available || info.Latest != "0.2.0" || info.Current != "0.1.0" || !info.AutoUpdate || info.CheckedAt == nil {
			t.Fatalf("检查结果不对：%+v %v", info, err)
		}
	}
	if ev.count() != 1 || ev.got[0].Type != EventUpdateAvailable {
		t.Fatalf("同一个版本只发一次 update.available，实际 %d 次", ev.count())
	}
	if info := m.Info(context.Background()); info.Latest != "0.2.0" {
		t.Fatalf("Info 应返回缓存结果：%+v", info)
	}
}

func TestManagerApplyRestartsDetached(t *testing.T) {
	k := newKit(t, "linux")
	srv := fakeGitHub(t, k.release(t, "0.2.0", "linux", "amd64", "new-binary"))
	var mu sync.Mutex
	var spawned []string
	spawnMu.Lock()
	old := spawn
	spawn = func(exe string, args ...string) error {
		mu.Lock()
		spawned = append([]string{exe}, args...)
		mu.Unlock()
		return nil
	}
	spawnMu.Unlock()
	t.Cleanup(func() { spawnMu.Lock(); spawn = old; spawnMu.Unlock(); SetMode(ModeDetach) })
	SetMode(ModeDetach)
	stopped := make(chan struct{})
	m := NewManager(ManagerOptions{Updater: k.updater(srv, "0.1.0", "linux", "amd64"), DataDir: "/d",
		DaemonArgs: []string{"daemon", "--data", "/d", "--server"}, Shutdown: func() { close(stopped) }, RestartDelay: time.Millisecond})
	info, err := m.Apply(context.Background())
	if err != nil || !info.Applying {
		t.Fatalf("升级应成功：%+v %v", info, err)
	}
	if k.content(t) != "new-binary" {
		t.Fatal("可执行文件没有被替换")
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("升级后守护进程应当正常退出")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(spawned) == 0 || filepath.Base(spawned[0]) != filepath.Base(k.exe) {
		t.Fatalf("应以新程序启动 relaunch：%q", spawned)
	}
	spawned[0] = k.exe
	want := []string{k.exe, "update", "relaunch", "--data", "/d", "--", "daemon", "--data", "/d", "--server"}
	if len(spawned) != len(want) {
		t.Fatalf("relaunch 参数不对：%q", spawned)
	}
	for i := range want {
		if spawned[i] != want[i] {
			t.Fatalf("relaunch 参数不对：%q", spawned)
		}
	}
	// 再次升级：已是最新
	if _, err := m.Apply(context.Background()); err == nil {
		t.Fatal("没有更新版本时应拒绝")
	}
}

func TestManagerApplyServiceExec(t *testing.T) {
	k := newKit(t, "linux")
	srv := fakeGitHub(t, k.release(t, "0.2.0", "linux", "amd64", "new"))
	SetMode(ModeServiceExec)
	t.Cleanup(func() { SetMode(ModeDetach); pending.Store(false) })
	stopped := make(chan struct{})
	m := NewManager(ManagerOptions{Updater: k.updater(srv, "0.1.0", "linux", "amd64"), Shutdown: func() { close(stopped) }, RestartDelay: time.Millisecond})
	if _, err := m.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("应当请求退出")
	}
	if !RestartPending() {
		t.Fatal("服务方式下应标记退出后原地重启")
	}
}

func TestManagerBadSignatureRefused(t *testing.T) {
	k := newKit(t, "linux")
	rel := k.release(t, "0.2.0", "linux", "amd64", "evil")
	other := newKit(t, "linux")
	rel.files[SigName] = SignSums(other.priv, rel.files[SumsName])
	srv := fakeGitHub(t, rel)
	called := false
	m := NewManager(ManagerOptions{Updater: k.updater(srv, "0.1.0", "linux", "amd64"), Shutdown: func() { called = true }})
	_, err := m.Apply(context.Background())
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != apierr.CodeForbidden {
		t.Fatalf("签名不对应当拒绝：%v", err)
	}
	if k.content(t) != "old-binary" || called {
		t.Fatal("签名不对时不能替换程序或重启")
	}
}

func TestManagerPreflight(t *testing.T) {
	k := newKit(t, "linux")
	m := NewManager(ManagerOptions{Updater: &Updater{GOOS: "linux", GOARCH: "amd64", ExePath: k.exe}, InDocker: true})
	if err := m.Preflight(); err == nil {
		t.Fatal("Docker 里不应自升级")
	}
	m = NewManager(ManagerOptions{Updater: &Updater{GOOS: "linux", GOARCH: "riscv64", ExePath: k.exe}})
	if err := m.Preflight(); err == nil {
		t.Fatal("没有发布包的平台不应自升级")
	}
	m = NewManager(ManagerOptions{Updater: &Updater{GOOS: "linux", GOARCH: "amd64", ExePath: k.exe}})
	if err := m.Preflight(); err != nil {
		t.Fatalf("普通安装应当可以升级：%v", err)
	}
}

func TestManagerTickRespectsSettings(t *testing.T) {
	k := newKit(t, "linux")
	srv := fakeGitHub(t, k.release(t, "0.2.0", "linux", "amd64", "x"))
	ev := &fakeEvents{}
	m := NewManager(ManagerOptions{Updater: k.updater(srv, "0.1.0", "linux", "amd64"), Events: ev, Settings: fakeSettings{api.SettingUpdateCheck: false}})
	m.tick(context.Background())
	if ev.count() != 0 {
		t.Fatal("关闭检查时不应联网检查")
	}
	m.opt.Settings = fakeSettings{}
	m.tick(context.Background())
	if ev.count() != 1 {
		t.Fatal("默认应检查并发事件")
	}
	if k.content(t) != "old-binary" {
		t.Fatal("默认不自动升级")
	}
}
