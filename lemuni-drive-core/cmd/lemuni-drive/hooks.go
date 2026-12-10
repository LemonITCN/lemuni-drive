package main

import (
	"context"
	"net/http"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/daemon"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/oauth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/remote"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
)

// daemonHooks 返回守护进程的扩展钩子。MCP（internal/mcpserver）、OAuth（internal/oauth）、
// 远程服务器（internal/remote）、升级（internal/selfupdate）接入时在这里填对应字段，见 daemon.Hooks。
func daemonHooks() daemon.Hooks {
	return daemon.Hooks{MCP: mcpDaemonHook, OAuth: oauthHook, Updater: updaterHook, Remotes: remotesHook}
}

// oauthHook 接入 /mcp 的 OAuth 2.1 授权服务器（spec §13.1）：/oauth/*、/.well-known/* 只在 Web 端上提供，
// Web 授权页接口由 internal/api 经 api.OAuthConsent 调用同一个服务。
func oauthHook(c *daemon.Core) (http.Handler, func(ctx context.Context, raw, ip string) (*tokens.Token, error)) {
	s := oauth.New(oauth.Options{Store: c.Store, Tokens: c.Tokens, Log: c.Log.With("mod", "oauth")})
	return s, s.Bearer
}

// remotesHook 接入远程服务器（客户端模式，spec §11）。钩子在 engine.New 之前调用，
// 此时 c.Engine 还是 nil，所以引擎用函数延迟获取。
func remotesHook(c *daemon.Core) (api.RemoteManager, engine.RemoteProvider) {
	m := remote.New(remote.Options{Store: c.Store, Log: c.Log.With("mod", "remote"), Engine: func() *engine.Engine { return c.Engine }})
	return m, m
}
