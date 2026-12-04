package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

// stdio 桥（lemuni-drive mcp，spec §13.1）：AI 客户端把它当作 stdio MCP 服务器启动，
// 它把每次工具调用经本机控制通道转发给守护进程上的 /mcp。
//
// 身份完全由守护进程决定：本机控制通道核对对端 UID / SID 后即本机所有者，再按「本机默认 AI 权限」
// 或 --token 指定的令牌收窄；--scope 只能在此基础上进一步收窄（ScopeHeader）。桥本身不做任何授权判断。
//
// 工具清单：连得上守护进程时用守护进程的清单（版本不一致时以守护进程为准）；连不上时用本程序内置的
// 同一份定义，调用时再连接，守护进程没运行就返回可读的错误，AI 客户端不会因此整个启动失败。

// BridgeOptions 是 RunBridge 的参数。
type BridgeOptions struct {
	// HTTPClient 连守护进程（本机控制通道）的客户端；请求头由 Header 补充。
	HTTPClient *http.Client
	// Endpoint 守护进程 MCP 地址（localctl.BaseURL + "/mcp"）。
	Endpoint string
	// Header 每个请求都带的头（Authorization: Bearer lmd_…、X-Lemuni-Scope）。
	Header http.Header
	// Transport 面向 AI 客户端的传输（通常是 &mcp.StdioTransport{}）。
	Transport mcp.Transport
	// NotRunning 判断错误是否表示守护进程没有运行（用于给出提示）；可为 nil。
	NotRunning func(error) bool
	Log        *slog.Logger
}

// headerTransport 给每个请求加上固定的头。
type headerTransport struct {
	base http.RoundTripper
	h    http.Header
}

func (t headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, vs := range t.h {
		r.Header.Del(k)
		for _, v := range vs {
			r.Header.Add(k, v)
		}
	}
	return t.base.RoundTrip(r)
}

type upstream struct {
	opt BridgeOptions
	hc  *http.Client

	mu   sync.Mutex
	sess *mcp.ClientSession
}

func (u *upstream) session(ctx context.Context) (*mcp.ClientSession, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sess != nil {
		return u.sess, nil
	}
	cl := mcp.NewClient(&mcp.Implementation{Name: "lemuni-drive-mcp-bridge", Version: version.Version}, nil)
	s, err := cl.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: u.opt.Endpoint, HTTPClient: u.hc}, nil)
	if err != nil {
		return nil, err
	}
	u.sess = s
	return s, nil
}

func (u *upstream) reset(s *mcp.ClientSession) {
	u.mu.Lock()
	if u.sess == s {
		u.sess = nil
	}
	u.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

func (u *upstream) close() {
	u.mu.Lock()
	s := u.sess
	u.sess = nil
	u.mu.Unlock()
	if s != nil {
		_ = s.Close()
	}
}

// bridgeErr 把连接守护进程时的错误写成工具错误（不含请求头里的令牌）。
func (u *upstream) bridgeErr(err error) *mcp.CallToolResult {
	if u.opt.NotRunning != nil && u.opt.NotRunning(err) {
		return errResult(apierr.New(apierr.CodeUnavailable, "LemuniDrive 守护进程没有运行，请让用户执行 lemuni-drive daemon --detach（或打开 LemuniDrive 客户端）后重试"))
	}
	return errResult(apierr.New(apierr.CodeUnavailable, "调用 LemuniDrive 守护进程失败："+err.Error()))
}

func (u *upstream) call(ctx context.Context, name string, args json.RawMessage) *mcp.CallToolResult {
	for attempt := 0; ; attempt++ {
		s, err := u.session(ctx)
		if err != nil {
			return u.bridgeErr(err)
		}
		var a any
		if len(args) > 0 {
			a = args
		}
		res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: a})
		if err == nil {
			return res
		}
		u.reset(s)
		// 只有确定请求没有被处理（会话已不存在）时才重试一次，避免写类工具重复执行
		if attempt == 0 && errors.Is(err, mcp.ErrSessionMissing) {
			continue
		}
		return u.bridgeErr(err)
	}
}

// RunBridge 运行 stdio 桥，直到 AI 客户端断开或 ctx 结束。
func RunBridge(ctx context.Context, opt BridgeOptions) error {
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	base := http.DefaultTransport
	if opt.HTTPClient != nil && opt.HTTPClient.Transport != nil {
		base = opt.HTTPClient.Transport
	}
	hc := &http.Client{Transport: headerTransport{base: base, h: opt.Header.Clone()}}
	if opt.HTTPClient != nil {
		hc.CheckRedirect = opt.HTTPClient.CheckRedirect
	}
	up := &upstream{opt: opt, hc: hc}
	defer up.close()

	tools := []*mcp.Tool{}
	instr := instructions
	if s, err := up.session(ctx); err == nil {
		if ir := s.InitializeResult(); ir != nil && ir.Instructions != "" {
			instr = ir.Instructions
		}
		for t, err := range s.Tools(ctx, nil) {
			if err != nil {
				tools = nil
				break
			}
			tools = append(tools, t)
		}
	} else {
		opt.Log.Warn("暂时连不上守护进程，先使用内置的工具清单", "err", err)
	}
	if len(tools) == 0 {
		tools = localToolDefs()
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "lemuni-drive", Title: version.Product, Version: version.Version},
		&mcp.ServerOptions{Instructions: instr, Logger: opt.Log, Capabilities: &mcp.ServerCapabilities{}})
	for _, t := range tools {
		name := t.Name
		srv.AddTool(t, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args json.RawMessage
			if req.Params != nil {
				args = req.Params.Arguments
			}
			return up.call(ctx, name, args), nil
		})
	}
	err := srv.Run(ctx, opt.Transport)
	if errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// localToolDefs 返回内置的工具定义（与守护进程同一份）。
func localToolDefs() []*mcp.Tool {
	var out []*mcp.Tool
	for _, t := range allTools() {
		out = append(out, toolDef(t))
	}
	return out
}
