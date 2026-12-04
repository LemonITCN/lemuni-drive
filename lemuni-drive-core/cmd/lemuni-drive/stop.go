package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/localctl"
)

func init() {
	register(command{Name: "stop", Usage: "stop [--data 目录]                          正常停止守护进程", Run: cmdStop})
}

// cmdStop 经本机控制通道请求守护进程正常退出，并等待它退出（最多 40 秒）。
func cmdStop(name string, args []string) int {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	data := dataFlag(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	c, err := newClient(*data)
	if err != nil {
		return fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.call(ctx, "POST", "/api/v1/daemon/stop", map[string]any{}, nil); err != nil {
		return fail(err)
	}
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) {
		if !localctl.Running(c.dir) && !c.dir.Locked() {
			fmt.Println("守护进程已停止")
			return 0
		}
		time.Sleep(200 * time.Millisecond)
	}
	fmt.Fprintln(os.Stderr, "已请求停止，守护进程仍在退出（可能在等待挂载里的文件上传完）")
	return 1
}
