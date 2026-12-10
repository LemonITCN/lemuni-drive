package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/config"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/daemon"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
)

func init() {
	register(command{Name: "daemon", Usage: "daemon [--detach] [--data 目录] [--extra-socket 路径] [选项]   运行守护进程（--detach 转后台并立即返回）", Run: cmdDaemon})
}

// detachTimeout 是 --detach 等待后台守护进程就绪的时间。
const detachTimeout = 30 * time.Second

// absPaths 把 --extra-socket 的路径转成绝对路径（去掉空值）。
func absPaths(ps []string) ([]string, error) {
	var out []string
	for _, p := range ps {
		if strings.TrimSpace(p) == "" {
			continue
		}
		a, err := filepath.Abs(p)
		if err != nil {
			return nil, fmt.Errorf("--extra-socket %s：%w", p, err)
		}
		out = append(out, a)
	}
	return out, nil
}

// cmdDaemon 运行守护进程（spec §3、§5）。
func cmdDaemon(name string, args []string) int {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	detach := fs.Bool("detach", false, "转到后台运行，就绪后立即返回")
	data := dataFlag(fs)
	server := fs.Bool("server", false, "启动时打开 Web 端（等同 LEMUNI_SERVER_ENABLED=true）")
	listen := fs.String("listen", "", "Web 端监听地址（默认 127.0.0.1:7800）")
	publicURL := fs.String("public-url", "", "对外地址（https://…，反向代理后的地址）")
	trusted := fs.String("trusted-proxies", "", "受信任的反向代理 IP / 网段，逗号分隔")
	plain := fs.Bool("allow-plain-http", false, "允许在非回环地址上以明文 HTTP 提供 Web 端（强烈不建议）")
	privateOnly := fs.Bool("plain-http-private-only", true, "Web 端走明文 HTTP 时只接受私有网段来源")
	cacheDir := fs.String("cache-dir", "", "挂载缓存目录")
	cacheMax := fs.String("cache-max-size", "", "挂载缓存上限，如 20GiB")
	logLevel := fs.String("log-level", "", "日志级别：debug、info、warn、error")
	tz := fs.String("timezone", "", "定时任务时区，如 Asia/Shanghai")
	updateCheck := fs.Bool("update-check", true, "每天检查新版本")
	var extra kvList
	fs.Var(&extra, "extra-socket", "另外监听的本机控制通道（Unix socket 绝对路径，可重复；macOS File Provider 扩展用 App Group 容器里的 daemon.sock）")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "用法：lemuni-drive daemon [--detach] [--data 目录] [选项]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "多余的参数：%v\n", fs.Args())
		return 2
	}
	// 只把命令行里出现过的选项交给配置（没写的不覆盖环境变量与配置文件）
	var flags config.Flags
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "data":
			flags.DataDir = data
		case "server":
			flags.ServerEnabled = server
		case "listen":
			flags.Listen = listen
		case "public-url":
			flags.PublicURL = publicURL
		case "trusted-proxies":
			flags.TrustedProxies = trusted
		case "allow-plain-http":
			flags.AllowPlainHTTP = plain
		case "plain-http-private-only":
			flags.PlainHTTPPrivateOnly = privateOnly
		case "cache-dir":
			flags.CacheDir = cacheDir
		case "cache-max-size":
			flags.CacheMaxSize = cacheMax
		case "log-level":
			flags.LogLevel = logLevel
		case "timezone":
			flags.Timezone = tz
		case "update-check":
			flags.UpdateCheck = updateCheck
		}
	})
	cfg, err := config.Load(flags, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "配置错误：", err)
		return 2
	}
	if *detach {
		pid, err := daemon.Detach(cfg.Dir(), daemon.StripDetach(append([]string{name}, args...)), detachTimeout)
		if errors.Is(err, daemon.ErrAlreadyRunning) {
			fmt.Println("守护进程已经在运行")
			return 0
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "错误：", err)
			return 1
		}
		fmt.Printf("守护进程已在后台运行（PID %d，数据目录 %s）\n", pid, cfg.DataDir)
		return 0
	}
	ignoreSIGPIPE()
	extraSockets, err := absPaths(extra)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		return 2
	}
	opt := daemon.Options{Flags: flags, Foreground: os.Getenv("LEMUNI_DETACHED") != "1", Hooks: daemonHooks(), ExtraSockets: extraSockets}
	if err := daemon.Run(context.Background(), cfg, opt); err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		if errors.Is(err, datadir.ErrLocked) {
			return 1
		}
		return 1
	}
	return 0
}
