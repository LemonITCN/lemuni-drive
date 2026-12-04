package service

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRunArgs(t *testing.T) {
	o := Options{System: true, DataDir: "/var/lib/x"}
	if got := strings.Join(o.RunArgs(), " "); got != "service run --system --data /var/lib/x" {
		t.Fatal(got)
	}
	o = Options{}
	if got := strings.Join(o.RunArgs(), " "); got != "service run" {
		t.Fatal(got)
	}
	// 额外的本机控制通道（macOS File Provider 扩展用）每个一次 --extra-socket，空值忽略
	o = Options{DataDir: "/d", ExtraSockets: []string{"/g/daemon.sock", "", "/h/x.sock"}}
	if got := strings.Join(o.RunArgs(), " "); got != "service run --data /d --extra-socket /g/daemon.sock --extra-socket /h/x.sock" {
		t.Fatal(got)
	}
	o.Exe = "/opt/lemuni-drive"
	c, err := o.config()
	if err != nil || strings.Join(c.Arguments, " ") != strings.Join(o.RunArgs(), " ") {
		t.Fatalf("服务启动参数应带上 --extra-socket：%v %v", c, err)
	}
}

func TestConfig(t *testing.T) {
	o := Options{Exe: "/opt/lemuni-drive"}
	c, err := o.config()
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != Name() || c.Executable != "/opt/lemuni-drive" || strings.Join(c.Arguments, " ") != "service run" {
		t.Fatalf("配置不对：%+v", c)
	}
	switch runtime.GOOS {
	case "darwin", "linux":
		if c.Option["UserService"] != true {
			t.Fatal("默认应是用户级服务")
		}
	}
	if runtime.GOOS == "linux" && !strings.Contains(c.Option["SystemdScript"].(string), "default.target") {
		t.Fatal("systemd --user 单元要挂在 default.target 上")
	}
	if runtime.GOOS == "darwin" && !strings.Contains(c.Option["LaunchdConfig"].(string), "SuccessfulExit") {
		t.Fatal("launchd 只应在异常退出时重新拉起")
	}
	if _, err := (&Options{Exe: "/x", User: "bob"}).config(); err == nil {
		t.Fatal("--user 只能和 --system 一起用")
	}
	sys := Options{Exe: "/x", System: true, User: "bob"}
	if runtime.GOOS != "windows" {
		c, err := sys.config()
		if err != nil || c.UserName != "bob" || c.Option["UserService"] == true {
			t.Fatalf("系统服务：%+v %v", c, err)
		}
	}
	if !strings.Contains(Describe(Options{}), Name()) && runtime.GOOS != "windows" {
		t.Fatal(Describe(Options{}))
	}
}

func TestProgramLifecycle(t *testing.T) {
	started := make(chan struct{})
	p := &program{exited: make(chan struct{}), run: func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}}
	if err := p.Start(nil); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := p.Stop(nil); err != nil {
		t.Fatalf("服务管理器停止时守护进程应正常退出：%v", err)
	}
	select {
	case <-p.exited:
		t.Fatal("服务管理器停止的不算守护进程自己退出")
	default:
	}
}

func TestProgramSelfExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 上自己退出会请求服务控制管理器停止服务")
	}
	p := &program{exited: make(chan struct{}), run: func(context.Context) error { return errors.New("启动失败") }}
	_ = p.Start(nil)
	select {
	case <-p.exited:
	case <-time.After(5 * time.Second):
		t.Fatal("守护进程自己退出后服务也应结束")
	}
	if err := p.Stop(nil); err == nil {
		t.Fatal("应返回守护进程的错误")
	}
}
