package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/config"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/daemon"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/localctl"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/service"
)

func init() {
	register(command{Name: "service", Usage: "service install|uninstall|start|stop|restart|status [--system] [--user 用户]   开机自启（默认当前用户级）", Run: cmdService})
}

const serviceHelp = `用法：lemuni-drive service install|uninstall|start|stop|restart|status [--system] [--user 用户] [--data 目录] [--extra-socket 路径]

  默认装成当前用户的开机自启：macOS launchd agent、Linux systemd --user、Windows 登录时启动；
  挂载依赖用户会话，桌面电脑用这种。
  --system 装成系统服务（Linux systemd、macOS LaunchDaemon、Windows 服务），无人登录也运行，
  用于服务器；需要 root / 管理员身份。--user 指定系统服务以哪个系统账号运行（Linux / macOS）。
  Linux 用户级服务默认只在登录期间运行；要开机即运行请执行 loginctl enable-linger $USER，或用 --system。
  --extra-socket（install 时，可重复）让服务里的守护进程另外监听这个 Unix socket（同 daemon --extra-socket）；
  macOS 客户端用它让 File Provider 扩展连上 App Group 容器里的 daemon.sock。
`

// svcOptions 生成开机自启参数。data 为空时只有显式指定了数据目录（--data / LEMUNI_DATA_DIR）才写进启动参数。
func svcOptions(c *daemonClient, system bool, user, data string) service.Options {
	o := service.Options{System: system, User: user}
	if data != "" || os.Getenv("LEMUNI_DATA_DIR") != "" {
		o.DataDir = c.dir.Root
	}
	o.StartDaemon = func() error { return startDaemon(c.dir) }
	o.StopDaemon = func() error { return stopDaemon(c) }
	o.Running = func() bool { return localctl.Running(c.dir) }
	return o
}

func stateText(s service.State) string {
	switch s {
	case service.StateRunning:
		return "运行中"
	case service.StateStopped:
		return "已安装，未运行"
	case service.StateNotInstalled:
		return "未安装"
	}
	return "未知"
}

// serviceAction 执行一个开机自启操作（命令与菜单共用），返回给人看的结果。
func serviceAction(c *daemonClient, action string, system bool, user string) (string, error) {
	o := svcOptions(c, system, user, "")
	switch action {
	case "status":
		st, err := service.Status(o)
		if err != nil {
			return stateText(service.StateUnknown), err
		}
		return stateText(st), nil
	case "install":
		if err := service.Install(o); err != nil {
			return "", err
		}
		return "已安装：" + service.Describe(o), nil
	case "uninstall":
		if err := service.Uninstall(o); err != nil {
			return "", err
		}
		return "已卸载", nil
	case "start", "restart":
		// 已有不是由服务管理器启动的守护进程时先停掉它，否则服务里的守护进程会因数据目录被占用而反复退出
		if st, _ := service.Status(o); st != service.StateRunning && localctl.Running(c.dir) && !(runtime.GOOS == "windows" && !system) {
			if err := stopDaemon(c); err != nil {
				return "", fmt.Errorf("先停止已在运行的守护进程失败：%w", err)
			}
		}
		var err error
		if action == "start" {
			err = service.Start(o)
		} else {
			err = service.Restart(o)
		}
		if err != nil {
			return "", err
		}
		return "已启动", nil
	case "stop":
		if err := service.Stop(o); err != nil {
			return "", err
		}
		return "已停止", nil
	}
	return "", usageErr("未知的 service 子命令：%s", action)
}

func cmdService(name string, args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Fprint(stdout, serviceHelp)
		return 0
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet(name+" "+sub, flag.ContinueOnError)
	data := dataFlag(fs)
	system := fs.Bool("system", false, "系统级服务")
	user := fs.String("user", "", "系统服务以哪个系统账号运行")
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	var extra kvList
	fs.Var(&extra, "extra-socket", "守护进程另外监听的 Unix socket（可重复）")
	if _, err := parseFlags(fs, args); err != nil {
		return runCmd(err)
	}
	extraSockets, err := absPaths(extra)
	if err != nil {
		return runCmd(usageErr("%v", err))
	}
	if sub == "run" {
		return serviceRun(*data, *system, extraSockets)
	}
	c, err := newClient(*data)
	if err != nil {
		return fail(err)
	}
	if sub == "status" {
		res := map[string]any{"daemon_running": localctl.Running(c.dir), "data_dir": c.dir.Root}
		for _, sys := range []bool{false, true} {
			key := "user"
			if sys {
				key = "system"
			}
			st, err := serviceAction(c, "status", sys, *user)
			res[key] = st
			if err != nil {
				res[key+"_error"] = err.Error()
			}
		}
		if *asJSON {
			return runCmd(printJSON(res))
		}
		running := "未运行"
		if res["daemon_running"] == true {
			running = "运行中"
		}
		fmt.Fprintf(stdout, "守护进程：%s\n开机自启（当前用户）：%s\n系统服务：%s\n", running, res["user"], res["system"])
		return 0
	}
	if *data != "" {
		abs, _ := filepath.Abs(*data)
		c.dir.Root = abs
	}
	o := svcOptions(c, *system, *user, *data)
	o.ExtraSockets = extraSockets
	msg, err := func() (string, error) {
		if sub == "install" {
			if err := service.Install(o); err != nil {
				return "", err
			}
			if _, err := serviceAction(c, "start", *system, *user); err != nil {
				return "已安装：" + service.Describe(o) + "（启动失败，可稍后执行 lemuni-drive service start）", err
			}
			tip := ""
			if runtime.GOOS == "linux" && !*system {
				tip = "\n提示：用户级服务默认只在登录期间运行；要开机即运行执行 loginctl enable-linger " + os.Getenv("USER")
			}
			return "已安装并启动：" + service.Describe(o) + tip, nil
		}
		return serviceAction(c, sub, *system, *user)
	}()
	if msg != "" {
		fmt.Fprintln(stdout, msg)
	}
	return runCmd(err)
}

// serviceRun 由服务管理器调用：运行守护进程，升级后原地重启（spec §16）。
func serviceRun(data string, system bool, extraSockets []string) int {
	var flags config.Flags
	if data != "" {
		flags.DataDir = &data
	}
	cfg, err := config.Load(flags, nil)
	if err != nil {
		fmt.Fprintln(stderr, "配置错误：", err)
		return 2
	}
	ignoreSIGPIPE()
	o := service.Options{System: system, DataDir: data, ExtraSockets: extraSockets}
	err = service.Run(o, func(ctx context.Context) error {
		return daemon.Run(ctx, cfg, daemon.Options{Flags: flags, Foreground: false, Hooks: daemonHooks(), ExtraSockets: extraSockets})
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(stderr, "错误：", err)
		if strings.Contains(err.Error(), "lock") || strings.Contains(err.Error(), "已经在运行") {
			time.Sleep(5 * time.Second) // 避免服务管理器高频重启
		}
		return 1
	}
	return 0
}
