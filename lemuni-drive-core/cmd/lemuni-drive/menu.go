package main

import (
	"context"

	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/localctl"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

func init() {
	register(command{Name: "menu", Usage: "menu                                        交互式菜单（终端里直接运行 lemuni-drive 也会进入）", Hidden: true, Run: cmdMenu})
}

func cmdMenu(name string, args []string) int {
	data := ""
	for i := 0; i < len(args); i++ {
		if (args[i] == "--data" || args[i] == "-data") && i+1 < len(args) {
			data = args[i+1]
		}
	}
	c, err := newClient(data)
	if err != nil {
		return fail(err)
	}
	u := newUI()
	h := tui.Hooks{
		Exe:         exePath(),
		DataDir:     dataArg(c),
		StartDaemon: func() error { return startDaemon(c.dir) },
		StopDaemon:  func() error { return stopDaemon(c) },
		Service: func(action string, system bool) (string, error) {
			return serviceAction(c, action, system, "")
		},
		LogTail: func(n int) ([]string, error) {
			p := latestLog(c.dir, false)
			if p == "" {
				return nil, nil
			}
			return tailLines(p, n)
		},
	}
	if err := tui.RunMenu(context.Background(), u, c.Client, h); err != nil {
		return fail(err)
	}
	return 0
}

// stopDaemon 经本机控制通道让守护进程正常退出并等待（最多 40 秒）。
func stopDaemon(c *daemonClient) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.call(ctx, "POST", "/api/v1/daemon/stop", map[string]any{}, nil); err != nil {
		return err
	}
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) {
		if !localctl.Running(c.dir) && !c.dir.Locked() {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errStillStopping
}

type stillStopping struct{}

func (stillStopping) Error() string {
	return "已请求停止，守护进程仍在退出（可能在等待挂载里的文件上传完）"
}

var errStillStopping error = stillStopping{}
