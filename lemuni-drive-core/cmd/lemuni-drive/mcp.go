package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/daemon"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/localctl"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/mcpserver"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
)

// mcp 子命令：stdio 桥（spec §13.1）。守护进程侧的 MCP 处理器由 mcpDaemonHook 接入（hooks.go）。
func init() {
	register(command{Name: "mcp", Usage: "mcp [--token 令牌|--scope 文件]              MCP stdio 桥（给 Claude Code、Cursor、Codex 等 AI 客户端）", Run: runMCP})
}

// mcpDaemonHook 在守护进程里创建 /mcp 处理器（本机控制通道与 Web 端共用；身份由 internal/api 核对）。
func mcpDaemonHook(c *daemon.Core) http.Handler {
	cfg := mcpserver.Config{Engine: c.Engine, Store: c.Store, Log: c.Log.With("mod", "mcp")}
	if c.Transfer != nil {
		cfg.Tasks = c.Transfer
	}
	if c.Jobs != nil {
		cfg.Jobs = c.Jobs
	}
	if c.Mounts != nil {
		cfg.Mounts = c.Mounts
	}
	cfg.Home, _ = os.UserHomeDir()
	return mcpserver.Handler(cfg)
}

const mcpHelp = `用法：lemuni-drive mcp [--token 令牌] [--scope 授权范围文件] [--data 数据目录]

把 LemuniDrive 作为 stdio MCP 服务器提供给 AI 客户端。它经本机控制通道连接守护进程（需要先运行
lemuni-drive daemon --detach 或打开 LemuniDrive 客户端）。

权限：
  默认以本机所有者身份 + 「本机默认 AI 权限」行事（在设置里修改；出厂为全部存储读写删、本机文件限主目录、
  没有 manage 与 purge）。
  --token lmd_…   以该 MCP 令牌的权限行事。建议用环境变量 LEMUNI_MCP_TOKEN 传令牌，避免出现在进程列表里。
  --scope 文件    在上述权限基础上再收窄（JSON，格式同令牌授权范围），只能缩小不能放大，例如：
                  {"storages":[{"path":"/oss-prod/releases","perm":"write"}],"host_paths":[],"manage":false,"purge":false}

接入示例（Claude Code）：
  claude mcp add lemuni-drive -- lemuni-drive mcp
`

func runMCP(_ string, args []string) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	data := dataFlag(fs)
	token := fs.String("token", "", "MCP 令牌（lmd_…）；也可以用环境变量 LEMUNI_MCP_TOKEN")
	scopeFile := fs.String("scope", "", "进一步收窄权限的授权范围 JSON 文件")
	help := fs.Bool("help", false, "显示帮助")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		fmt.Fprint(os.Stderr, mcpHelp)
		return 2
	}
	if *help {
		fmt.Fprint(os.Stdout, mcpHelp)
		return 0
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "错误：mcp 不接受位置参数")
		fmt.Fprint(os.Stderr, mcpHelp)
		return 2
	}
	hdr := http.Header{}
	tok := strings.TrimSpace(*token)
	if tok == "" {
		tok = strings.TrimSpace(os.Getenv("LEMUNI_MCP_TOKEN"))
	}
	if tok != "" {
		if !strings.HasPrefix(tok, tokens.Prefix) {
			fmt.Fprintln(os.Stderr, "错误：令牌格式不正确（应以 lmd_ 开头）")
			return 2
		}
		hdr.Set("Authorization", "Bearer "+tok)
	}
	if *scopeFile != "" {
		v, err := readScopeFile(*scopeFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "错误：", err)
			return 2
		}
		hdr.Set(mcpserver.ScopeHeader, v)
	}
	dir, err := dataDir(*data)
	if err != nil {
		return fail(err)
	}
	// 标准输出是 MCP 协议通道，日志只写标准错误
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	if !localctl.Running(dir) {
		fmt.Fprintln(os.Stderr, "提示：LemuniDrive 守护进程没有运行，工具调用会失败。请先执行：lemuni-drive daemon --detach")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = mcpserver.RunBridge(ctx, mcpserver.BridgeOptions{
		HTTPClient: localctl.HTTPClient(dir),
		Endpoint:   localctl.BaseURL + "/mcp",
		Header:     hdr,
		Transport:  &mcp.StdioTransport{MaxLineLength: 32 << 20},
		NotRunning: func(err error) bool { return errors.Is(err, localctl.ErrNotRunning) },
		Log:        log,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		return 1
	}
	return 0
}

// readScopeFile 读授权范围文件并编码成请求头。
func readScopeFile(name string) (string, error) {
	f, err := os.Open(name)
	if err != nil {
		return "", fmt.Errorf("读取授权范围文件失败：%v", err)
	}
	defer f.Close()
	var sc engine.TokenScope
	dec := json.NewDecoder(io.LimitReader(f, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sc); err != nil {
		return "", fmt.Errorf("授权范围文件不是合法的 JSON：%v", err)
	}
	v, err := mcpserver.EncodeScopeHeader(sc)
	if err != nil {
		return "", fmt.Errorf("授权范围不正确：%v", err)
	}
	return v, nil
}
