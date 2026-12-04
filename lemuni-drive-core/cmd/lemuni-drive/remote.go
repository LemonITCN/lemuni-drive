package main

import (
	"bufio"
	"flag"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

func init() {
	register(command{Name: "remote", Usage: "remote list|add|remove|login                远程 LemuniDrive 服务器", Run: cmdRemote})
}

const remoteHelp = `用法：
  lemuni-drive remote list [--json]
  lemuni-drive remote add [--name 名称] [--url https://…] [--username 用户名] [--code 验证码] [--password-stdin] [--confirm-plain-http]
                          缺少的项在终端里询问（密码隐藏输入）
  lemuni-drive remote login <名称> [--code 验证码] [--password-stdin]
  lemuni-drive remote remove <名称> [--yes]
`

func cmdRemote(name string, args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Fprint(stdout, remoteHelp)
		return 0
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet(name+" "+sub, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	yes := fs.Bool("yes", false, "不再确认")
	rname := fs.String("name", "", "名称")
	rurl := fs.String("url", "", "服务器地址")
	username := fs.String("username", "", "用户名")
	code := fs.String("code", "", "两步验证码")
	pwStdin := fs.Bool("password-stdin", false, "从标准输入读密码")
	plain := fs.Bool("confirm-plain-http", false, "确认使用明文 http 地址（只允许回环与私有网段）")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return runCmd(err)
	}
	c, ec := connect(*data)
	if ec != 0 {
		return ec
	}
	ctx, cancel := ctxTimeout(2 * time.Minute)
	defer cancel()
	password := ""
	if *pwStdin {
		line, _ := bufio.NewReader(stdin).ReadString('\n')
		password = strings.TrimRight(line, "\r\n")
	}
	err = func() error {
		switch sub {
		case "list", "ls":
			list, err := c.Remotes(ctx)
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(list)
			}
			rows := [][]string{{"ID", "名称", "地址", "用户名", "状态", "版本"}}
			for _, r := range list {
				st := r.Status
				if r.StatusMsg != "" {
					st += "：" + r.StatusMsg
				}
				rows = append(rows, []string{strconv.FormatInt(r.ID, 10), r.Name, r.URL, r.Username, st, r.ServerVersion})
			}
			fmt.Fprint(stdout, tui.Table(rows, 0))
			return nil
		case "add":
			in := api.RemoteInput{Name: *rname, URL: *rurl, Username: *username, Password: password, Code: *code, ConfirmPlainHTTP: *plain}
			if interactive() {
				r, err := newUI().AddRemote(ctx, c.Client, in)
				if err != nil {
					return err
				}
				if *asJSON {
					return printJSON(r)
				}
				return nil
			}
			if in.Name == "" || in.URL == "" || in.Username == "" || in.Password == "" || in.Code == "" {
				return usageErr("非交互运行时需要 --name、--url、--username、--code 与 --password-stdin")
			}
			var out map[string]any
			if err := c.Call(ctx, http.MethodPost, "/remotes", nil, in, &out); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(out)
			}
			fmt.Fprintf(stdout, "已添加服务器 %s\n", in.Name)
			return nil
		}
		if len(pos) != 1 {
			return usageErr("用法：remote %s <名称>", sub)
		}
		list, err := c.Remotes(ctx)
		if err != nil {
			return err
		}
		var id int64
		for _, r := range list {
			if strings.EqualFold(r.Name, pos[0]) || strconv.FormatInt(r.ID, 10) == pos[0] {
				id = r.ID
			}
		}
		if id == 0 {
			return fmt.Errorf("没有远程服务器 %s", pos[0])
		}
		p := "/remotes/" + strconv.FormatInt(id, 10)
		switch sub {
		case "remove", "rm":
			if err := confirm(fmt.Sprintf("删除远程服务器 %s？（只删除本机的连接）", pos[0]), *yes); err != nil {
				return err
			}
			return c.Call(ctx, http.MethodDelete, p, nil, nil, nil)
		case "login":
			if password == "" || *code == "" {
				if !interactive() {
					return usageErr("非交互运行时需要 --code 与 --password-stdin")
				}
				u := newUI()
				if password == "" {
					if password, err = u.Input("密码", tui.InputOptions{Secret: true, Required: true}); err != nil {
						return err
					}
				}
				if *code == "" {
					if *code, err = u.Input("两步验证码", tui.InputOptions{Required: true}); err != nil {
						return err
					}
				}
			}
			if err := c.Call(ctx, http.MethodPost, p+"/login", nil, map[string]any{"password": password, "code": *code}, nil); err != nil {
				return err
			}
			fmt.Fprintln(stdout, "已重新登录")
			return nil
		}
		return usageErr("未知的 remote 子命令：%s", sub)
	}()
	return runCmd(err)
}
