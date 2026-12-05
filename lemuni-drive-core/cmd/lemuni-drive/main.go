// lemuni-drive：LemuniDrive 的守护进程、命令行工具与交互式菜单（spec §5）。
//
// 子命令按文件拆分，每个文件在 init 里用 register 注册自己（见 commands.go 里的文件约定）。
package main

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"golang.org/x/term"

	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/all"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

// command 是一个子命令。Run 返回退出码（spec §5：0 成功；1 一般错误；2 参数错误；3 守护进程未运行；4 权限不足；5 未找到）。
type command struct {
	Name string
	// Usage 是帮助里的一行用法（不含程序名）。
	Usage string
	// Aliases 是同一实现的其他名字（如文件操作的 ls、cat、cp …）。
	Aliases []string
	Run     func(name string, args []string) int
	// Hidden 不出现在帮助里。
	Hidden bool
	// order 决定帮助里的顺序（按 spec §5 的顺序）。
	order int
}

var commands = map[string]*command{}

// register 注册子命令（在各文件的 init 里调用）。同名重复注册时后注册的覆盖前面的（便于用真实实现替换占位）。
func register(c command) {
	cc := c
	if cc.order == 0 {
		cc.order = helpOrder(cc.Name)
	}
	commands[cc.Name] = &cc
	for _, a := range cc.Aliases {
		commands[a] = &cc
	}
}

// helpOrderList 是帮助里命令的顺序（spec §5）。
var helpOrderList = []string{"daemon", "stop", "status", "service", "update", "storage", "ls", "share", "mount", "unmount", "task", "job",
	"server", "user", "token", "remote", "mcp", "logs", "version"}

func helpOrder(name string) int {
	for i, n := range helpOrderList {
		if n == name {
			return i + 1
		}
	}
	return 1000
}

func usage(w io.Writer) {
	fmt.Fprintf(w, "%s %s\n\n用法：lemuni-drive <命令> [选项]\n      在终端里直接运行 lemuni-drive 进入交互式菜单\n\n", version.Product, version.Version)
	seen := map[*command]bool{}
	var list []*command
	for _, c := range commands {
		if !seen[c] && !c.Hidden {
			seen[c] = true
			list = append(list, c)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].order != list[j].order {
			return list[i].order < list[j].order
		}
		return list[i].Name < list[j].Name
	})
	for _, c := range list {
		fmt.Fprintf(w, "  lemuni-drive %s\n", c.Usage)
	}
	fmt.Fprintf(w, "\n所有子命令都支持 --data <数据目录>（也可以用环境变量 LEMUNI_DATA_DIR）。\n"+
		"退出码：0 成功；1 一般错误；2 参数错误；3 守护进程未运行；4 权限不足；5 未找到。\n")
}

func isTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

func run(args []string) int {
	if len(args) == 0 {
		if m, ok := commands["menu"]; ok && isTerminal() {
			return m.Run("menu", nil)
		}
		usage(os.Stdout)
		return 0
	}
	name := args[0]
	switch name {
	case "help", "-h", "--help":
		usage(stdout)
		return 0
	case "-v", "--version":
		name = "version"
	}
	c, ok := commands[name]
	if !ok {
		if strings.HasPrefix(name, "-") {
			fmt.Fprintf(stderr, "请先写子命令，再写选项：%s\n\n", name)
		} else {
			fmt.Fprintf(stderr, "未知命令：%s\n\n", name)
		}
		usage(stderr)
		return 2
	}
	return c.Run(name, args[1:])
}

func main() {
	os.Exit(run(os.Args[1:]))
}
