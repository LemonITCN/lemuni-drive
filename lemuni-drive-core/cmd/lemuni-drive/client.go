package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/daemon"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/localctl"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

// 输入输出（测试替换）。
var (
	stdout io.Writer = os.Stdout
	stderr io.Writer = os.Stderr
	stdin  io.Reader = os.Stdin
	// interactive 判断能不能和用户交互（标准输入输出都是终端）。
	interactive = isTerminal
	// openClient 创建守护进程客户端（测试替换为 httptest 地址）。
	openClient = func(d datadir.Dir) *cliclient.Client { return cliclient.New(d) }
	// startDaemon 在后台启动守护进程（测试替换）。
	startDaemon = func(d datadir.Dir) error {
		_, err := daemon.Detach(d, []string{"daemon", "--data", d.Root}, detachTimeout)
		if errors.Is(err, daemon.ErrAlreadyRunning) {
			return nil
		}
		return err
	}
	// newUI 创建终端交互（测试替换为按键脚本）。
	newUI = func() *tui.UI {
		if stdin == os.Stdin && stdout == os.Stdout {
			return tui.New(tui.Options{})
		}
		return tui.New(tui.Options{In: stdin, Out: stdout, Mode: tui.ModePlain})
	}
)

// dataFlag 给子命令加上 --data 选项。
func dataFlag(fs *flag.FlagSet) *string {
	return fs.String("data", "", "数据目录（默认按平台，见 docs/spec.md §4.1；也可以用 LEMUNI_DATA_DIR）")
}

// dataDir 解析数据目录：--data > LEMUNI_DATA_DIR > 默认。
func dataDir(flagVal string) (datadir.Dir, error) {
	v := strings.TrimSpace(flagVal)
	if v == "" {
		v = strings.TrimSpace(os.Getenv("LEMUNI_DATA_DIR"))
	}
	return datadir.New(v)
}

// daemonClient 经本机控制通道调用守护进程的 HTTP 接口（spec §14.1）。
type daemonClient struct {
	*cliclient.Client
	dir datadir.Dir
}

func newClient(flagVal string) (*daemonClient, error) {
	d, err := dataDir(flagVal)
	if err != nil {
		return nil, err
	}
	c := openClient(d)
	c.Dir = d
	return &daemonClient{Client: c, dir: d}, nil
}

// call 发 JSON 请求（path 带 /api/v1 前缀，可带查询串）：body 为 nil 时不带请求体；out 为 nil 时丢弃响应。
// 接口返回错误时得到 *apierr.Error；守护进程没运行时得到 localctl.ErrNotRunning。
func (c *daemonClient) call(ctx context.Context, method, path string, body, out any) error {
	path = strings.TrimPrefix(path, "/api/v1")
	var q url.Values
	if i := strings.IndexByte(path, '?'); i >= 0 {
		q, _ = url.ParseQuery(path[i+1:])
		path = path[:i]
	}
	return c.Call(ctx, method, path, q, body, out)
}

// connect 打开客户端并确认守护进程在运行；没有运行时，交互式终端询问是否在后台启动，非交互时报错（spec §5）。
// 返回非 0 退出码时调用方直接返回它。
func connect(data string) (*daemonClient, int) {
	c, err := newClient(data)
	if err != nil {
		return nil, fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, err = c.Info(ctx)
	cancel()
	if err == nil {
		return c, 0
	}
	if !errors.Is(err, localctl.ErrNotRunning) {
		return nil, fail(err)
	}
	if !interactive() {
		return nil, fail(localctl.ErrNotRunning)
	}
	u := newUI()
	ok, aerr := u.Confirm("守护进程没有运行，现在在后台启动它吗？", true)
	if aerr != nil || !ok {
		return nil, fail(localctl.ErrNotRunning)
	}
	if err := startDaemon(c.dir); err != nil {
		fmt.Fprintln(stderr, "启动守护进程失败：", err)
		return nil, 3
	}
	fmt.Fprintln(stderr, "守护进程已在后台启动。")
	return c, 0
}

// decodeAPIError 把错误响应解析成 *apierr.Error。
func decodeAPIError(resp *http.Response) error { return cliclient.DecodeError(resp) }

// exitCode 把错误换成退出码（spec §5）。
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, localctl.ErrNotRunning) {
		return 3
	}
	if errors.Is(err, errUsage) {
		return 2
	}
	return apierr.ExitCode(err)
}

// fail 打印错误并返回退出码。
func fail(err error) int {
	if errors.Is(err, localctl.ErrNotRunning) {
		fmt.Fprintln(stderr, "错误：守护进程没有运行。请先执行：lemuni-drive daemon --detach")
		return 3
	}
	if errors.Is(err, tui.ErrBack) || errors.Is(err, tui.ErrInterrupt) {
		fmt.Fprintln(stderr, "已取消")
		return 1
	}
	var ae *apierr.Error
	if errors.As(err, &ae) {
		msg := tui.Sanitize(ae.Message)
		if msg == "" {
			msg = ae.Code
		}
		fmt.Fprintf(stderr, "错误：%s（%s）\n", msg, ae.Code)
		if ae.Code == apierr.CodeAuthExpired {
			fmt.Fprintln(stderr, "提示：存储的登录已失效，用 lemuni-drive storage login <名称> 重新登录")
		}
	} else {
		fmt.Fprintln(stderr, "错误：", tui.Sanitize(err.Error()))
	}
	return exitCode(err)
}

// errUsage 是参数错误（退出码 2）。
var errUsage = errors.New("参数错误")

// usageErr 返回参数错误。
func usageErr(format string, a ...any) error {
	return fmt.Errorf("%w：%s", errUsage, fmt.Sprintf(format, a...))
}

// parseFlags 解析选项，允许选项和位置参数交错（如 ls /x --json）；「--」之后全部是位置参数。
func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fs.SetOutput(stdout)
				fs.PrintDefaults()
				return nil, flag.ErrHelp
			}
			return nil, usageErr("%v", err)
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		// flag 包在「--」处停下时已经吃掉了它；判断是不是因此停下
		consumed := len(args) - len(rest)
		if consumed > 0 && args[consumed-1] == "--" {
			return append(pos, rest...), nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

// runCmd 包装子命令：处理 --help、参数错误与退出码。
func runCmd(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		fmt.Fprintln(stderr, "错误：", strings.TrimPrefix(err.Error(), errUsage.Error()+"："))
		return 2
	}
	return fail(err)
}

// printJSON 输出缩进 JSON。
func printJSON(v any) error {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// queryN 构造 limit 查询参数。
func queryN(n int) url.Values { return url.Values{"limit": {fmt.Sprint(n)}} }

// ctxTimeout 返回带超时的 ctx（0 表示不限时）。
func ctxTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	if d <= 0 {
		return context.WithCancel(context.Background())
	}
	return context.WithTimeout(context.Background(), d)
}

// confirm 在交互终端里确认；非交互时返回 yes（调用方已用 --yes 表明意图）或报错。
func confirm(prompt string, yes bool) error {
	if yes {
		return nil
	}
	if !interactive() {
		return usageErr("非交互运行时需要加 --yes 确认：%s", prompt)
	}
	ok, err := newUI().Confirm(prompt, false)
	if err != nil {
		return err
	}
	if !ok {
		return tui.ErrBack
	}
	return nil
}
