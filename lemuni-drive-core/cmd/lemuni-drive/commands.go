package main

// 子命令文件约定（每个文件在 init 里 register 自己；占位实现返回「尚未实现」，由负责的模块替换整个文件）：
//
//	main.go       分发与帮助
//	client.go     本机控制通道客户端（所有经守护进程的子命令共用：dataDir、newClient、call、exitCode、fail）
//	daemon.go     daemon [--detach]（守护进程）
//	stop.go       stop
//	version.go    version
//	hooks.go      守护进程的扩展钩子（MCP、OAuth、远程服务器、升级各模块在这里接入）
//	status.go     status [--json]
//	service.go    service install|uninstall|start|stop|status
//	update.go     update [--check] [--yes]
//	storage.go    storage list|add|edit|remove|test|login
//	files.go      ls|tree|stat|cat|get|put|cp|mv|rm|mkdir|find|link|share|quota
//	mount.go      mount、unmount
//	task.go       task list|show|cancel|retry|wait
//	job.go        job list|add|edit|remove|run
//	server.go     server on|off|status
//	user.go       user …
//	token.go      token list|create|revoke
//	remote.go     remote list|add|remove|login
//	mcp.go        mcp [--token 令牌|--scope 文件]（stdio 桥）
//	logs.go       logs [-f]
//	settings.go   settings show|set（设置，无头部署用）
//	menu.go       交互式菜单（无参数且在终端里运行时进入；界面在 internal/tui）
//	cli_test.go   命令行对假守护进程（httptest / 本机控制通道）的测试
//
// 隐藏子命令：service run（由 launchd / systemd / Windows 服务调用）、update relaunch（升级后重启守护进程）。

import (
	"fmt"
	"os"
)

// stub 返回占位实现：提示尚未实现。
func stub(full string) func(string, []string) int {
	return func(name string, _ []string) int {
		fmt.Fprintf(os.Stderr, "lemuni-drive %s 尚未实现（%s）\n", name, full)
		return 1
	}
}
