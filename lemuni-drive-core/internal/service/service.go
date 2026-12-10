// Package service 把守护进程装成开机自启（spec §16，参考同作者 MIT 仓库 Lemi 的 cmd/lemi/service.go）：
//
//   - 默认当前用户级：macOS launchd agent（~/Library/LaunchAgents）、Linux systemd --user、
//     Windows 登录时启动（计划任务，建不了时退回 HKCU\…\Run）。挂载依赖用户会话，所以用户级是默认。
//   - --system 系统级：Linux systemd 系统服务、macOS LaunchDaemon、Windows 服务，用于无人登录的服务器。
//
// launchd / systemd / Windows 服务运行的是「lemuni-drive service run」，由它启动守护进程，
// 并在升级后原地重启（见 internal/selfupdate 的 Mode）。
package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	ks "github.com/kardianos/service"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/selfupdate"
)

// State 是开机自启的状态。
type State string

const (
	StateNotInstalled State = "not_installed"
	StateRunning      State = "running"
	StateStopped      State = "stopped"
	StateUnknown      State = "unknown"
)

// Options 描述要安装 / 控制的开机自启。
type Options struct {
	// System 为真时是系统级服务，否则是当前用户级。
	System bool
	// User 系统级服务以哪个系统账号运行（Linux / macOS；空为 root）。
	User string
	// DataDir 非空时在启动参数里带 --data（绝对路径）。
	DataDir string
	// Exe 是要运行的程序，空时取当前程序。
	Exe string
	// ExtraSockets 非空时在启动参数里带 --extra-socket（每个一次，绝对路径）：守护进程另外监听这些本机控制通道
	// （macOS File Provider 扩展连 App Group 容器里的 socket，docs/desktop.md §9.2）。
	ExtraSockets []string

	// 以下只用于 Windows 用户级（登录时启动 daemon --detach，没有服务管理器）：
	// StartDaemon 在后台启动守护进程；StopDaemon 正常停止它；Running 判断它是否在运行。
	StartDaemon func() error
	StopDaemon  func() error
	Running     func() bool
}

// 服务名。macOS 用反向域名作 launchd Label。
const (
	nameDarwin  = "cn.lemonit.lemunidrive"
	nameWindows = "LemuniDrive"
	nameOther   = "lemuni-drive"
)

// Name 返回服务名（launchd Label / systemd 单元名 / Windows 服务名）。
func Name() string {
	switch runtime.GOOS {
	case "darwin":
		return nameDarwin
	case "windows":
		return nameWindows
	}
	return nameOther
}

func (o *Options) exe() (string, error) {
	if o.Exe != "" {
		return o.Exe, nil
	}
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Abs(p)
}

// RunArgs 是服务管理器启动程序时的参数（不含程序名）。
func (o *Options) RunArgs() []string {
	args := []string{"service", "run"}
	if o.System {
		args = append(args, "--system")
	}
	if o.DataDir != "" {
		args = append(args, "--data", o.DataDir)
	}
	for _, p := range o.ExtraSockets {
		if p != "" {
			args = append(args, "--extra-socket", p)
		}
	}
	return args
}

func (o *Options) config() (*ks.Config, error) {
	exe, err := o.exe()
	if err != nil {
		return nil, fmt.Errorf("找不到程序路径：%w", err)
	}
	c := &ks.Config{
		Name:        Name(),
		DisplayName: "LemuniDrive",
		Description: "LemuniDrive 聚合存储守护进程（挂载、传输、定时任务、Web 端、MCP）",
		Executable:  exe,
		Arguments:   o.RunArgs(),
		Option:      ks.KeyValue{},
	}
	if o.User != "" {
		if !o.System {
			return nil, errors.New("--user 只能和 --system 一起使用")
		}
		if runtime.GOOS == "windows" {
			return nil, errors.New("Windows 服务以 LocalSystem 运行，不支持 --user")
		}
		c.UserName = o.User
	}
	switch runtime.GOOS {
	case "darwin":
		c.Option["UserService"] = !o.System
		c.Option["RunAtLoad"] = true
		c.Option["LaunchdConfig"] = launchdConfig
	case "linux":
		c.Option["UserService"] = !o.System
		c.Option["Restart"] = "on-failure"
		c.Option["LimitNOFILE"] = 65536
		if !o.System {
			c.Option["SystemdScript"] = systemdUserScript
		}
	case "windows":
		c.Option["OnFailure"] = "restart"
		c.Option["OnFailureDelayDuration"] = "10s"
		c.Option["DelayedAutoStart"] = true
	default:
		if !o.System {
			c.Option["UserService"] = true
		}
	}
	return c, nil
}

func (o *Options) service(p ks.Interface) (ks.Service, error) {
	c, err := o.config()
	if err != nil {
		return nil, err
	}
	if p == nil {
		p = &program{}
	}
	s, err := ks.New(p, c)
	if err != nil {
		if errors.Is(err, ks.ErrNoServiceSystemDetected) {
			return nil, errors.New("没有检测到可用的服务管理器（需要 systemd、launchd 或 Windows 服务）；也可以用 lemuni-drive daemon --detach 在后台运行")
		}
		return nil, err
	}
	return s, nil
}

// windowsUser 是否走 Windows 用户级（登录启动，不是 Windows 服务）。
func (o *Options) windowsUser() bool { return runtime.GOOS == "windows" && !o.System }

// Install 安装开机自启。
func Install(o Options) error {
	if o.windowsUser() {
		return installWindowsUser(&o)
	}
	s, err := o.service(nil)
	if err != nil {
		return err
	}
	if err := s.Install(); err != nil {
		return explain("安装", o, err)
	}
	return nil
}

// Uninstall 卸载开机自启（先停止）。
func Uninstall(o Options) error {
	if o.windowsUser() {
		return uninstallWindowsUser(&o)
	}
	s, err := o.service(nil)
	if err != nil {
		return err
	}
	_ = s.Stop()
	if err := s.Uninstall(); err != nil {
		return explain("卸载", o, err)
	}
	return nil
}

// Start 启动服务。
func Start(o Options) error {
	if o.windowsUser() {
		if o.StartDaemon == nil {
			return errors.New("缺少启动方法")
		}
		return o.StartDaemon()
	}
	s, err := o.service(nil)
	if err != nil {
		return err
	}
	if err := s.Start(); err != nil {
		return explain("启动", o, err)
	}
	return nil
}

// Stop 停止服务。
func Stop(o Options) error {
	if o.windowsUser() {
		if o.StopDaemon == nil {
			return errors.New("缺少停止方法")
		}
		return o.StopDaemon()
	}
	s, err := o.service(nil)
	if err != nil {
		return err
	}
	if err := s.Stop(); err != nil {
		return explain("停止", o, err)
	}
	return nil
}

// Restart 重启服务（升级后 Windows 服务由独立进程调用它）。
func Restart(o Options) error {
	if o.windowsUser() {
		if o.StopDaemon != nil {
			_ = o.StopDaemon()
		}
		return Start(o)
	}
	s, err := o.service(nil)
	if err != nil {
		return err
	}
	if err := s.Restart(); err != nil {
		return explain("重启", o, err)
	}
	return nil
}

// Status 返回开机自启的状态。
func Status(o Options) (State, error) {
	if o.windowsUser() {
		return statusWindowsUser(&o)
	}
	s, err := o.service(nil)
	if err != nil {
		return StateUnknown, err
	}
	st, err := s.Status()
	if err != nil {
		if errors.Is(err, ks.ErrNotInstalled) || strings.Contains(strings.ToLower(err.Error()), "not installed") {
			return StateNotInstalled, nil
		}
		return StateUnknown, err
	}
	switch st {
	case ks.StatusRunning:
		return StateRunning, nil
	case ks.StatusStopped:
		return StateStopped, nil
	}
	return StateUnknown, nil
}

// Describe 返回给人看的安装位置说明。
func Describe(o Options) string {
	switch runtime.GOOS {
	case "darwin":
		if o.System {
			return "/Library/LaunchDaemons/" + nameDarwin + ".plist"
		}
		return "~/Library/LaunchAgents/" + nameDarwin + ".plist"
	case "linux":
		if o.System {
			return "systemd 系统服务 /etc/systemd/system/" + nameOther + ".service"
		}
		return "systemd 用户服务 ~/.config/systemd/user/" + nameOther + ".service"
	case "windows":
		if o.System {
			return "Windows 服务 " + nameWindows
		}
		return "登录时启动（计划任务 " + nameWindows + "，或 HKCU\\…\\Run）"
	}
	return Name()
}

func explain(action string, o Options, err error) error {
	msg := err.Error()
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "permission denied") || strings.Contains(low, "access is denied") || strings.Contains(low, "operation not permitted"):
		if o.System {
			return fmt.Errorf("%s失败：权限不足，系统级服务需要以 root / 管理员身份运行（%s）", action, msg)
		}
		return fmt.Errorf("%s失败：权限不足（%s）", action, msg)
	case strings.Contains(low, "already exists"):
		return fmt.Errorf("%s失败：已经安装过了（先 lemuni-drive service uninstall 再安装）", action)
	case strings.Contains(low, "not installed") || strings.Contains(low, "does not exist"):
		return fmt.Errorf("%s失败：还没有安装开机自启（lemuni-drive service install）", action)
	}
	return fmt.Errorf("%s失败：%s", action, msg)
}

// ---------- service run ----------

// program 是服务管理器看到的程序：Start 时在后台运行守护进程，Stop 时让它正常退出。
type program struct {
	run func(ctx context.Context) error
	o   Options

	mu       sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}
	err      error
	exited   chan struct{} // 守护进程自己退出（不是服务管理器要求的）
	stopping bool
}

func (p *program) Start(ks.Service) error {
	ctx, cancel := context.WithCancel(context.Background())
	p.mu.Lock()
	p.cancel = cancel
	p.done = make(chan struct{})
	p.mu.Unlock()
	go func() {
		err := p.run(ctx)
		p.mu.Lock()
		p.err = err
		stopping := p.stopping
		p.mu.Unlock()
		close(p.done)
		if stopping {
			return
		}
		// 守护进程自己退出了（lemuni-drive stop、升级、启动失败）
		if selfupdate.RestartPending() {
			if err := selfupdate.Reexec(); err != nil {
				fmt.Fprintln(os.Stderr, "新版本已安装，但重新启动失败：", err)
			}
		}
		p.selfExit(err)
	}()
	return nil
}

// selfExit 在守护进程自己退出后让服务也结束。
func (p *program) selfExit(err error) {
	if runtime.GOOS == "windows" {
		// Windows 服务：升级时已有独立进程经服务控制管理器重启；其他情况请服务控制管理器停止本服务。
		if selfupdate.CurrentMode() == selfupdate.ModeServiceSCM && selfupdate.RestartPending() {
			return
		}
		if exe, e := p.o.exe(); e == nil {
			args := []string{"service", "stop", "--system"}
			if p.o.DataDir != "" {
				args = append(args, "--data", p.o.DataDir)
			}
			if selfupdate.SpawnDetached(exe, args...) == nil {
				return
			}
		}
		code := 0
		if err != nil {
			code = 1
		}
		os.Exit(code)
	}
	close(p.exited)
}

func (p *program) Stop(ks.Service) error {
	p.mu.Lock()
	p.stopping = true
	cancel, done := p.cancel, p.done
	p.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		return errors.New("守护进程 60 秒内没有退出")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil && !errors.Is(p.err, context.Canceled) {
		return p.err
	}
	return nil
}

// Run 以服务方式运行守护进程（lemuni-drive service run）。run 运行守护进程直到 ctx 结束。
// 不是由服务管理器启动时（在终端里手动执行）直接前台运行。
func Run(o Options, run func(ctx context.Context) error) error {
	p := &program{run: run, o: o, exited: make(chan struct{})}
	if runtime.GOOS == "windows" {
		selfupdate.SetMode(selfupdate.ModeServiceSCM)
		if o.windowsUser() || ks.Interactive() {
			selfupdate.SetMode(selfupdate.ModeDetach)
		}
	} else {
		selfupdate.SetMode(selfupdate.ModeServiceExec)
	}
	c, err := o.config()
	if err != nil {
		return err
	}
	// Unix：不让服务库自己装信号处理（守护进程会处理 SIGTERM），改为等「收到信号或守护进程自己退出」。
	c.Option["RunWait"] = func() { waitSignalOr(p.exited) }
	s, err := ks.New(p, c)
	if err != nil || (runtime.GOOS == "windows" && ks.Interactive()) {
		// 没有服务管理器或在终端里手动运行：直接前台运行
		err := run(context.Background())
		if err == nil && selfupdate.RestartPending() {
			return selfupdate.Reexec()
		}
		return err
	}
	if err := s.Run(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil && !errors.Is(p.err, context.Canceled) {
		return p.err
	}
	return nil
}
