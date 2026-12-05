package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

// 打开别人分享的网盘链接（spec §8.4）：share parse / inspect / save。
// 「share <路径>…」「share list」「share cancel」仍是自己存储的原生分享（files.go）。

func init() {
	register(command{Name: "share", Usage: "share inspect|save <链接或文本> …           打开别人分享的网盘链接、转存（share --help）", Run: cmdShare})
}

const shareHelp = `打开别人分享的网盘链接（百度网盘、阿里云盘、夸克、UC、115、123 云盘、天翼云盘）。
<链接或文本> 可以是整段分享文字（带「提取码：xxxx」也行）；写 - 表示从标准输入读。

  lemuni-drive share parse <文本>                                   只识别链接，不联网
  lemuni-drive share inspect <链接或文本> [--pwd 提取码] [--path /] [--depth N] [--max N]
                             [--cursor 续读游标] [--via 存储] [--index N] [--json]
  lemuni-drive share save <链接或文本> --to /<存储>/<目录> [--pwd 提取码] [--path 分享内路径]… [--all]
                          [--include 通配]… [--exclude 通配]… [--via 中转存储] [--conflict rename|skip|overwrite|error]
                          [--index N] [--no-wait] [--json]

自己存储的原生分享仍是：lemuni-drive share <路径>… / share list / share cancel <ID>（lemuni-drive ls --help）。
`

// multiFlag 是可重复的字符串选项。
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func cmdShare(name string, args []string) int {
	if len(args) == 0 || (args[0] != "parse" && args[0] != "inspect" && args[0] != "save" && args[0] != "--help" && args[0] != "-h") {
		// 原生分享（share <路径>… / list / cancel）
		return cmdFiles(name, args)
	}
	if args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(stdout, shareHelp)
		return 0
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet("share "+sub, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	pwd := fs.String("pwd", "", "提取码")
	via := fs.String("via", "", "打开分享 / 跨网盘中转所用的存储名")
	index := fs.Int("index", -1, "文本里有多个链接时选第几个（从 0 开始）")
	var paths, include, exclude multiFlag
	path := new(string)
	if sub == "save" {
		fs.Var(&paths, "path", "要转存的分享内路径（可重复）")
	} else {
		fs.StringVar(path, "path", "", "inspect：要列出的分享内目录")
	}
	fs.Var(&include, "include", "save：只转存匹配的文件（可重复，支持 * ? **）")
	fs.Var(&exclude, "exclude", "save：排除匹配的文件（可重复）")
	depth := fs.Int("depth", 1, "inspect：递归层数（最多 10）")
	max := fs.Int("max", 500, "inspect：最多列出多少条（最多 5000）")
	cursor := fs.String("cursor", "", "inspect：上次输出的续读游标")
	to := fs.String("to", "", "save：目标目录 /<存储>/<目录>")
	all := fs.Bool("all", false, "save：转存全部")
	conflict := fs.String("conflict", "rename", "save：目标已有同名时 rename|skip|overwrite|error")
	noWait := fs.Bool("no-wait", false, "save：创建任务后立即返回")
	pos, err := parseFlags(fs, args)
	if err != nil {
		if err == flag.ErrHelp {
			fmt.Fprint(stdout, shareHelp)
		}
		return runCmd(err)
	}
	text, err := shareText(pos)
	if err != nil {
		return runCmd(err)
	}
	if sub == "parse" {
		links := sharelink.Parse(text)
		if *asJSON {
			return runCmd(printJSON(map[string]any{"links": links}))
		}
		if len(links) == 0 {
			fmt.Fprintln(stdout, "没有识别出网盘分享链接")
			return 0
		}
		rows := [][]string{{"#", "网盘", "支持", "提取码", "地址"}}
		for i, l := range links {
			rows = append(rows, []string{fmt.Sprint(i), l.ProviderName, yesNo(l.Supported), yesNo(l.HasPassword), tui.Sanitize(l.URL)})
		}
		fmt.Fprint(stdout, tui.Table(rows, 0))
		return 0
	}
	c, code := connect(*data)
	if code != 0 {
		return code
	}
	ctx, cancel := ctxTimeout(0)
	defer cancel()
	var idx *int
	if *index >= 0 {
		idx = index
	}
	err = func() error {
		switch sub {
		case "inspect":
			req := sharelink.InspectRequest{Text: text, Password: *pwd, Index: idx, Path: *path, Cursor: *cursor, Depth: *depth,
				MaxEntries: *max, ViaStorage: *via}
			var res sharelink.InspectResult
			if err := c.Call(ctx, http.MethodPost, "/shares/inspect", nil, req, &res); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(res)
			}
			printShare(&res)
			return nil
		case "save":
			if *to == "" {
				return usageErr("请用 --to 指定目标目录，例如 --to /百度网盘/转存")
			}
			req := sharelink.SaveRequest{Text: text, Password: *pwd, Index: idx, Paths: paths, All: *all, Include: include, Exclude: exclude,
				Target: *to, Conflict: *conflict, ViaStorage: *via}
			var out struct {
				Task engine.Task `json:"task"`
			}
			if err := c.Call(ctx, http.MethodPost, "/shares/save", nil, req, &out); err != nil {
				return err
			}
			if *noWait {
				if *asJSON {
					return printJSON(out)
				}
				fmt.Fprintln(stdout, "已开始转存，任务", out.Task.ID, "（lemuni-drive task wait", out.Task.ID+"）")
				return nil
			}
			if !*asJSON {
				via := "网盘服务端转存"
				if out.Task.Spec.Share != nil && out.Task.Spec.Share.Staged {
					via = "经 " + out.Task.Spec.Share.Opener + " 中转后复制（会产生本机流量）"
				}
				fmt.Fprintln(stdout, "转存任务", out.Task.ID, "："+via)
			}
			if err := waitTask(ctx, c, &out.Task, *asJSON); err != nil {
				return err
			}
			if !*asJSON {
				if t, err := c.Task(ctx, out.Task.ID); err == nil && t.Share != nil {
					for _, p := range t.Share.Saved {
						fmt.Fprintln(stdout, "  已保存：", tui.Sanitize(p))
					}
					for _, n := range t.Share.Notes {
						fmt.Fprintln(stdout, "  说明：", tui.Sanitize(n))
					}
				}
			}
			return nil
		}
		return usageErr("未知的 share 子命令：%s", sub)
	}()
	return runCmd(err)
}

func yesNo(b bool) string {
	if b {
		return "是"
	}
	return "否"
}

// shareText 取链接文本：位置参数拼起来；只有一个「-」时读标准输入。
func shareText(pos []string) (string, error) {
	if len(pos) == 1 && pos[0] == "-" {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, sharelink.MaxTextLen))
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	if len(pos) == 0 {
		return "", usageErr("请给出分享链接或包含链接的文字")
	}
	return strings.Join(pos, " "), nil
}

// printShare 以树状列表显示分享内容。
func printShare(res *sharelink.InspectResult) {
	fmt.Fprint(stdout, tui.ShareText(res, tui.LangZH))
}
