// Package localctl 是本机控制通道（spec §3、§12.1、§14.1）：与 Web 端完全相同的 HTTP 接口，
// 跑在 Unix socket（类 Unix）或命名管道（Windows）上。
//
// 安全模型：
//   - Unix：socket 放在数据目录（0700）里，socket 本身 0600；每个连接用 SO_PEERCRED（Linux）/
//     LOCAL_PEERCRED（macOS、FreeBSD）核对对端 UID 必须等于守护进程 UID，不等就立即断开。
//   - Windows：命名管道的 DACL 只允许当前用户 SID 与 SYSTEM（拒绝网络登录、拒绝远程客户端），
//     每个连接再用 GetNamedPipeClientProcessId 取对端进程令牌的 SID 核对。
//
// 通过核对的连接即本机所有者：接口层对这个监听器上的请求一律按本机所有者处理，不需要登录、不需要 CSRF。
// 客户端（命令行、交互式菜单、MCP stdio 桥、桌面界面）用 Dial / HTTPClient 连接，拨号时同样核对服务端身份，
// 防止连到别人伪造的 socket / 管道。
package localctl

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
)

// Host 是经本机控制通道发请求时使用的 Host（只用于 HTTP 报文格式，不参与路由与鉴权）。
const Host = "lemuni-drive.local"

// BaseURL 是 HTTPClient 发请求时使用的地址前缀，例如 BaseURL + "/api/v1/info"。
const BaseURL = "http://" + Host

// ErrNotRunning 表示守护进程没有运行（通道不存在或拒绝连接）。命令行据此返回退出码 3（spec §5）。
var ErrNotRunning = errors.New("守护进程没有运行，请先执行 lemuni-drive daemon --detach")

// ErrPeerRejected 表示对端身份核对失败。
var ErrPeerRejected = errors.New("本机控制通道对端身份核对失败")

// Listener 是只接受已核对身份连接的监听器。
type Listener struct {
	net.Listener
	addr string
	log  *slog.Logger
	// verify 核对一个连接的对端身份；返回错误时连接被关闭。
	verify func(net.Conn) error
	close  func() error
	once   sync.Once
}

// Accept 只返回核对通过的连接；核对失败的连接直接关闭并记录警告（不含任何凭据）。
func (l *Listener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if err := l.verify(c); err != nil {
			if l.log != nil {
				l.log.Warn("拒绝本机控制通道连接：对端身份不符", "err", err.Error())
			}
			_ = c.Close()
			continue
		}
		return c, nil
	}
}

// Close 关闭监听器并清理 socket 文件。
func (l *Listener) Close() error {
	var err error
	l.once.Do(func() {
		err = l.Listener.Close()
		if l.close != nil {
			if e := l.close(); e != nil && err == nil {
				err = e
			}
		}
	})
	return err
}

// Address 返回 socket 路径或命名管道名。
func (l *Listener) Address() string { return l.addr }

// Listen 在数据目录对应的本机控制通道上监听。log 可为 nil。
// 已有守护进程在监听时返回错误；残留的 socket 文件会被清理。
func Listen(dir datadir.Dir, log *slog.Logger) (*Listener, error) {
	return listen(dir, log)
}

// ListenPath 在数据目录以外的路径上额外监听一个本机控制通道（只支持类 Unix）：
// 身份核对与主通道相同（socket 0600、对端 UID 必须是本用户），所在目录不存在时以 0700 创建、已存在时收紧到 0700。
// 用于 macOS File Provider 扩展：沙盒里的扩展只能连 App Group 容器里的 socket（docs/desktop.md §9.2）。
func ListenPath(path string, log *slog.Logger) (*Listener, error) {
	return listenPath(path, log)
}

// Address 返回数据目录对应的通道地址（Unix 为 socket 路径，Windows 为命名管道名）。
func Address(dir datadir.Dir) (string, error) { return address(dir) }

// Dial 连接数据目录对应的守护进程，并核对服务端身份。通道不存在时返回 ErrNotRunning。
func Dial(ctx context.Context, dir datadir.Dir) (net.Conn, error) {
	return dial(ctx, dir)
}

// HTTPClient 返回经本机控制通道发请求的 HTTP 客户端。请求地址用 BaseURL 开头。
// 客户端不设整体超时（事件流、上传下载都是长连接），调用方用 ctx 控制。
func HTTPClient(dir datadir.Dir) *http.Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return Dial(ctx, dir)
		},
		Proxy:                 nil,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 0,
		DisableCompression:    true,
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// Running 判断守护进程是否在运行（能连上通道）。
func Running(dir datadir.Dir) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := Dial(ctx, dir)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// WaitRunning 在 timeout 内轮询直到守护进程可连接。
func WaitRunning(ctx context.Context, dir datadir.Dir, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if Running(dir) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待守护进程启动超时（%s）", timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// NewServer 创建跑在本机控制通道上的 HTTP 服务器。
// 不设写超时（事件流、大文件下载需要长连接）；读请求头限时 10 秒，空闲连接 2 分钟。
func NewServer(h http.Handler, log *slog.Logger) *http.Server {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
	if log != nil {
		srv.ErrorLog = slog.NewLogLogger(log.Handler(), slog.LevelWarn)
	}
	return srv
}
