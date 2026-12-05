package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/clientupdate"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/daemon"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/localctl"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/selfupdate"
)

func init() {
	register(command{Name: "update", Usage: "update [--check] [--yes] [--json]            检查并升级到最新正式版（校验发布签名，守护进程平滑重启）", Run: cmdUpdate})
	// 桌面客户端整包升级的替换程序（只由 /api/v1/client/update/apply 拷出并启动，docs/desktop.md §10）
	register(command{Name: "desktop-update", Hidden: true, Run: func(_ string, args []string) int {
		if err := clientupdate.RunHelper(args); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}})
}

// updaterHook 把在线升级接进守护进程（daemon.Hooks.Updater）：每天检查（官网与 GitHub 两边都查）、发 update.available 事件、
// /api/v1/update 接口、升级后平滑重启；桌面客户端整包升级（/api/v1/client/update*，internal/clientupdate）共用同一份检查结果。
func updaterHook(c *daemon.Core) api.Updater {
	u := selfupdate.New()
	m := selfupdate.NewManager(selfupdate.ManagerOptions{
		Updater:      u,
		Settings:     c.Store,
		Events:       c.Engine.Events(),
		CheckEnabled: c.Config.UpdateCheck(),
		InDocker:     c.Config.InDocker,
		DataDir:      c.Dir.Root,
		DaemonArgs:   daemon.StripDetach(os.Args[1:]),
		Shutdown:     c.Stop,
		Log:          c.Log.With("mod", "update"),
	})
	go m.Run(context.Background())
	cu := clientupdate.New(clientupdate.Options{
		Updater: u,
		Check: func(ctx context.Context) error {
			_, err := m.Check(ctx)
			return err
		},
		DataDir:  c.Dir.Root,
		Events:   c.Engine.Events(),
		Shutdown: c.Stop,
		Log:      c.Log.With("mod", "client-update"),
	})
	return clientupdate.Combine(m, cu)
}

func printUpdate(info *api.UpdateInfo, asJSON bool) error {
	if asJSON {
		return printJSON(info)
	}
	fmt.Fprintln(stdout, "当前版本：", info.Current)
	switch {
	case info.Error != "":
		fmt.Fprintln(stdout, "检查失败：", info.Error)
	case info.Available:
		fmt.Fprintln(stdout, "最新版本：", info.Latest, "（可以升级）")
		if info.URL != "" {
			fmt.Fprintln(stdout, "发布说明：", info.URL)
		}
	case info.Latest != "":
		fmt.Fprintln(stdout, "已是最新版本")
	default:
		fmt.Fprintln(stdout, "还没有发布正式版")
	}
	return nil
}

func cmdUpdate(name string, args []string) int {
	if len(args) > 0 && args[0] == "relaunch" {
		return cmdRelaunch(args[1:])
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	data := dataFlag(fs)
	check := fs.Bool("check", false, "只检查，不升级")
	yes := fs.Bool("yes", false, "不再确认")
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	if _, err := parseFlags(fs, args); err != nil {
		return runCmd(err)
	}
	c, err := newClient(*data)
	if err != nil {
		return fail(err)
	}
	ctx, cancel := ctxTimeout(30 * time.Minute)
	defer cancel()
	// 守护进程在运行：交给它升级（它负责替换程序并平滑重启）
	if _, err := c.Info(ctx); err == nil {
		err := func() error {
			info, err := c.Update(ctx, true)
			if err != nil {
				return err
			}
			if err := printUpdate(info, *asJSON && *check); err != nil {
				return err
			}
			if *check || !info.Available {
				return nil
			}
			if err := confirm(fmt.Sprintf("升级到 %s 并重启守护进程？", info.Latest), *yes); err != nil {
				return err
			}
			res, err := c.ApplyUpdate(ctx)
			if err != nil {
				return err
			}
			fmt.Fprintln(stdout, "新版本已安装，守护进程正在重启 …")
			want := res.Latest
			deadline := time.Now().Add(2 * time.Minute)
			time.Sleep(2 * time.Second)
			for time.Now().Before(deadline) {
				ictx, icancel := context.WithTimeout(ctx, 3*time.Second)
				in, err := c.Info(ictx)
				icancel()
				if err == nil && in.Version == want {
					fmt.Fprintln(stdout, "已升级到", want)
					if *asJSON {
						return printJSON(map[string]any{"version": want, "restarted": true})
					}
					return nil
				}
				time.Sleep(time.Second)
			}
			return errors.New("新版本已安装，但守护进程没有在 2 分钟内以新版本运行；用 lemuni-drive status 查看，必要时手动启动")
		}()
		return runCmd(err)
	} else if !errors.Is(err, localctl.ErrNotRunning) {
		return fail(err)
	}
	// 守护进程没运行：直接升级本程序
	err = func() error {
		u := selfupdate.New()
		m := selfupdate.NewManager(selfupdate.ManagerOptions{Updater: u, InDocker: datadir.InDocker()})
		info, err := m.Check(ctx)
		if err != nil {
			return err
		}
		if err := printUpdate(&info, *asJSON && *check); err != nil {
			return err
		}
		if *check || !info.Available {
			return nil
		}
		if err := m.Preflight(); err != nil {
			return err
		}
		if err := confirm(fmt.Sprintf("升级到 %s？", info.Latest), *yes); err != nil {
			return err
		}
		rel, _, _ := u.Cached()
		res, err := u.Apply(ctx, rel)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已升级：%s → %s（%s）\n", res.From, res.To, res.Exe)
		return nil
	}()
	return runCmd(err)
}

// cmdRelaunch 是升级后由旧守护进程拉起的独立进程（selfupdate.ModeDetach）：等旧守护进程释放数据目录锁，
// 再以原参数在后台启动新守护进程。参数：--data 目录 -- daemon …
func cmdRelaunch(args []string) int {
	fs := flag.NewFlagSet("update relaunch", flag.ContinueOnError)
	data := dataFlag(fs)
	wait := fs.Duration("wait", 2*time.Minute, "最多等旧守护进程退出多久")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return runCmd(err)
	}
	d, err := dataDir(*data)
	if err != nil {
		return fail(err)
	}
	logf := func(format string, a ...any) {
		f, err := os.OpenFile(filepath.Join(d.LogsPath(), daemon.ConsoleLog), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		defer f.Close()
		fmt.Fprintf(f, "%s 升级重启：%s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, a...))
	}
	if len(pos) == 0 || pos[0] != "daemon" {
		pos = []string{"daemon", "--data", d.Root}
	}
	deadline := time.Now().Add(*wait)
	for d.Locked() || localctl.Running(d) {
		if time.Now().After(deadline) {
			logf("旧守护进程 %s 内没有退出，放弃自动重启", *wait)
			return 1
		}
		time.Sleep(300 * time.Millisecond)
	}
	pid, err := daemon.Detach(d, daemon.StripDetach(pos), detachTimeout)
	if errors.Is(err, daemon.ErrAlreadyRunning) {
		return 0
	}
	if err != nil {
		logf("启动新守护进程失败：%v", err)
		return 1
	}
	logf("新守护进程已启动（PID %d）", pid)
	return 0
}
