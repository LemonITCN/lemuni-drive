// Package mobile 是手机端绑定层（spec §14.3）：把内核以进程内嵌入的方式跑在 App 进程里，
// 手机界面经 Call / OpenStream / OpenUpload / SubscribeEvents 调用与桌面端完全相同的 /api/v1 接口（spec §15）。
//
//   - 身份：每个请求都是本机所有者（与本机控制通道相同），不监听任何端口、不建 Unix socket；
//     Web 端（spec §10）仍可经 PATCH /api/v1/server 在 App 里打开，打开后才监听网络。
//   - 手机端关闭：挂载、开机自启、自升级、本机文件桥（/host/*、MCP host_* 工具、本机路径的传输与定时任务）。
//   - Android 与 iOS 由 gomobile bind 生成 AAR / XCFramework；HarmonyOS 由 harmony 子包编译成 c-shared，
//     再由 harmony-napi 的 NAPI 适配层暴露给 ArkTS。
//
// 导出的函数与类型只用 gomobile 支持的类型（string、[]byte、int、int64、bool、error、导出结构体指针）。
// 所有函数都可以在任意线程并发调用；Call 等会阻塞，界面线程里请放到后台执行。
package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/config"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/daemon"
	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/all"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/mcpserver"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/remote"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

// Options 是 Start 的 optionsJSON（全部可选）。
//
//	{
//	  "log_level": "info",            // debug / info / warn / error
//	  "timezone": "Asia/Shanghai",    // 定时任务时区，默认系统时区
//	  "master_key": "<base64 32 字节>", // 主密钥；给了就不读写数据目录里的 master.key（iOS 可放钥匙串）
//	  "temp_dir": "<可写目录>",         // 临时目录；默认 <数据目录>/tmp
//	  "server_enabled": false,        // 启动时打开 Web 端（不填以数据库里的开关为准）
//	  "listen": "0.0.0.0:7800",       // Web 端监听地址
//	  "public_url": "https://…",
//	  "trusted_proxies": "10.0.0.0/8",
//	  "allow_plain_http": false,
//	  "plain_http_private_only": true
//	}
type Options struct {
	LogLevel             string  `json:"log_level"`
	Timezone             string  `json:"timezone"`
	MasterKey            string  `json:"master_key"`
	TempDir              string  `json:"temp_dir"`
	ServerEnabled        *bool   `json:"server_enabled"`
	Listen               *string `json:"listen"`
	PublicURL            *string `json:"public_url"`
	TrustedProxies       *string `json:"trusted_proxies"`
	AllowPlainHTTP       *bool   `json:"allow_plain_http"`
	PlainHTTPPrivateOnly *bool   `json:"plain_http_private_only"`
}

// 错误。
var (
	ErrRunning    = errors.New("内核已经在运行")
	ErrNotRunning = errors.New("内核没有运行，请先调用 Start")
)

// startTimeout 是等待内核就绪的时限（首次启动要建库、生成主密钥）。
const startTimeout = 60 * time.Second

// stopTimeout 是 Stop 等待进行中请求与内核退出的总时限。
const stopTimeout = 40 * time.Second

// instance 是一次 Start 到 Stop 之间的内核。
type instance struct {
	handler http.Handler
	dataDir string

	// reqCtx 是所有进程内请求的上级 ctx；Stop 时先取消它，让事件流、下载等长请求退出。
	reqCtx    context.Context
	reqCancel context.CancelFunc
	// coreCancel 停止内核（daemon.Run 收到后正常退出）。
	coreCancel context.CancelFunc
	done       chan struct{}
	runErr     error

	mu       sync.Mutex
	stopping bool
	inflight sync.WaitGroup
	streams  map[closer]struct{}
}

// closer 是进行中的流（Stop 时强制关闭）。
type closer interface{ abort(err error) }

var (
	mu  sync.Mutex
	cur *instance
)

// Version 返回内核版本号。
func Version() string { return version.Version }

// IsRunning 判断内核是否在运行。
func IsRunning() bool {
	mu.Lock()
	defer mu.Unlock()
	return cur != nil && !cur.finished()
}

// Start 在本进程里启动内核。dataDir 是 App 私有目录下的数据目录（不存在会创建，0700）；
// optionsJSON 见 Options，可以为空字符串。同一时间只能有一个内核在运行；Stop 之后可以再次 Start（可换目录）。
func Start(dataDir, optionsJSON string) error {
	mu.Lock()
	defer mu.Unlock()
	if cur != nil {
		if !cur.finished() {
			return ErrRunning
		}
		cur = nil
	}
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" || !filepath.IsAbs(dataDir) {
		return errors.New("数据目录必须是绝对路径")
	}
	var opt Options
	if s := strings.TrimSpace(optionsJSON); s != "" {
		if err := json.Unmarshal([]byte(s), &opt); err != nil {
			return fmt.Errorf("启动参数不是合法的 JSON：%w", err)
		}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("创建数据目录失败：%w", err)
	}
	if err := setupTempDir(dataDir, opt.TempDir); err != nil {
		return err
	}

	flags := config.Flags{DataDir: &dataDir, ServerEnabled: opt.ServerEnabled, Listen: opt.Listen, PublicURL: opt.PublicURL,
		TrustedProxies: opt.TrustedProxies, AllowPlainHTTP: opt.AllowPlainHTTP, PlainHTTPPrivateOnly: opt.PlainHTTPPrivateOnly}
	if opt.LogLevel != "" {
		flags.LogLevel = &opt.LogLevel
	}
	if opt.Timezone != "" {
		flags.Timezone = &opt.Timezone
	}
	off := false
	flags.UpdateCheck = &off
	// 不读进程环境变量：手机端的配置只来自 optionsJSON 与数据目录里的配置文件
	env := func(key string) (string, bool) {
		if key == "LEMUNI_MASTER_KEY" && opt.MasterKey != "" {
			return opt.MasterKey, true
		}
		return "", false
	}
	cfg, err := config.Load(flags, env)
	if err != nil {
		return fmt.Errorf("配置错误：%w", err)
	}

	// 手机上没有「本机文件」的概念（App 沙盒之外不可访问），本机文件桥整个关闭
	engine.DisableHostBridge()

	in := &instance{dataDir: dataDir, done: make(chan struct{}), streams: map[closer]struct{}{}}
	in.reqCtx, in.reqCancel = context.WithCancel(context.Background())
	coreCtx, coreCancel := context.WithCancel(context.Background())
	in.coreCancel = coreCancel
	ready := make(chan *daemon.Core, 1)
	go func() {
		defer close(in.done)
		in.runErr = daemon.Run(coreCtx, cfg, daemon.Options{
			Flags:    flags,
			Embedded: true,
			Hooks:    hooks(),
			Ready:    func(c *daemon.Core) { ready <- c },
		})
		// 内核自己退出（例如经接口 POST /daemon/stop）：让进行中的请求与流也结束
		in.reqCancel()
		in.abortStreams(ErrNotRunning)
	}()

	t := time.NewTimer(startTimeout)
	defer t.Stop()
	select {
	case c := <-ready:
		in.handler = c.API.LocalHandler()
		cur = in
		return nil
	case <-in.done:
		coreCancel()
		if in.runErr != nil {
			return in.runErr
		}
		return errors.New("内核启动后立即退出")
	case <-t.C:
		coreCancel()
		<-in.done
		return errors.New("等待内核就绪超时")
	}
}

// Stop 停止内核：先结束进行中的请求与流，再停止传输与定时任务、关闭 Web 端与元数据库。
// 没有运行时直接返回 nil。返回的错误是内核运行期间的异常退出原因（正常停止为 nil）。
func Stop() error {
	mu.Lock()
	in := cur
	cur = nil
	mu.Unlock()
	if in == nil {
		return nil
	}
	in.mu.Lock()
	in.stopping = true
	in.mu.Unlock()

	deadline := time.Now().Add(stopTimeout)
	in.reqCancel()
	in.abortStreams(ErrNotRunning)
	waited := make(chan struct{})
	go func() { in.inflight.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(time.Until(deadline) / 2):
		// 个别请求没有及时退出（例如卡在驱动的网络调用上）：不再等，内核退出时会关闭它们用到的资源
	}
	in.coreCancel()
	select {
	case <-in.done:
		return in.runErr
	case <-time.After(time.Until(deadline)):
		return errors.New("等待内核退出超时")
	}
}

// finished 判断内核是否已经退出。
func (in *instance) finished() bool {
	select {
	case <-in.done:
		return true
	default:
		return false
	}
}

// begin 登记一个进行中的请求；内核没有运行或正在停止时返回错误。
func begin() (*instance, error) {
	mu.Lock()
	in := cur
	mu.Unlock()
	if in == nil || in.finished() {
		return nil, ErrNotRunning
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.stopping {
		return nil, ErrNotRunning
	}
	in.inflight.Add(1)
	return in, nil
}

func (in *instance) end() { in.inflight.Done() }

func (in *instance) track(c closer) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.stopping {
		return false
	}
	in.streams[c] = struct{}{}
	return true
}

func (in *instance) untrack(c closer) {
	in.mu.Lock()
	delete(in.streams, c)
	in.mu.Unlock()
}

func (in *instance) abortStreams(err error) {
	in.mu.Lock()
	list := make([]closer, 0, len(in.streams))
	for c := range in.streams {
		list = append(list, c)
	}
	in.mu.Unlock()
	for _, c := range list {
		c.abort(err)
	}
}

// setupTempDir 把临时目录指到可写位置：Android 的默认 /data/local/tmp 对 App 不可写。
func setupTempDir(dataDir, want string) error {
	dir := strings.TrimSpace(want)
	if dir == "" {
		if t := os.Getenv("TMPDIR"); t != "" && writable(t) {
			return nil
		}
		dir = filepath.Join(dataDir, "tmp")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建临时目录失败：%w", err)
	}
	return os.Setenv("TMPDIR", dir)
}

func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".lemuni-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// hooks 接入 MCP 与远程服务器（同桌面守护进程）；不接自升级。
func hooks() daemon.Hooks {
	return daemon.Hooks{
		MCP: func(c *daemon.Core) http.Handler {
			cfg := mcpserver.Config{Engine: c.Engine, Store: c.Store, Log: c.Log.With("mod", "mcp")}
			if c.Transfer != nil {
				cfg.Tasks = c.Transfer
			}
			if c.Jobs != nil {
				cfg.Jobs = c.Jobs
			}
			return mcpserver.Handler(cfg)
		},
		Remotes: func(c *daemon.Core) (api.RemoteManager, engine.RemoteProvider) {
			m := remote.New(remote.Options{Store: c.Store, Log: c.Log.With("mod", "remote"), Engine: func() *engine.Engine { return c.Engine }})
			return m, m
		},
	}
}
