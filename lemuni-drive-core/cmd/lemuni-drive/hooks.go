package main

import (
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/daemon"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/remote"
)

// daemonHooks 返回守护进程的扩展钩子。MCP（internal/mcpserver）、OAuth（internal/oauth）、
// 远程服务器（internal/remote）、升级（internal/selfupdate）接入时在这里填对应字段，见 daemon.Hooks。
func daemonHooks() daemon.Hooks {
	return daemon.Hooks{MCP: mcpDaemonHook, Updater: updaterHook, Remotes: remotesHook}
}

// remotesHook 接入远程服务器（客户端模式，spec §11）。钩子在 engine.New 之前调用，
// 此时 c.Engine 还是 nil，所以引擎用函数延迟获取。
func remotesHook(c *daemon.Core) (api.RemoteManager, engine.RemoteProvider) {
	m := remote.New(remote.Options{Store: c.Store, Log: c.Log.With("mod", "remote"), Engine: func() *engine.Engine { return c.Engine }})
	return m, m
}
