package main

import (
	"bufio"
	"flag"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

func init() {
	register(command{Name: "user", Usage: "user list|add|edit|remove|reset-password|reset-totp|unlock|grant|revoke|grants   账号", Run: cmdUser})
}

const userHelp = `用法：
  lemuni-drive user list [--json]
  lemuni-drive user add <用户名> [--admin] [--display-name 名称] [--password-stdin]
  lemuni-drive user edit <用户名> [--admin=true|false] [--disabled=true|false] [--display-name 名称] [--can-add-storage=true|false]
  lemuni-drive user remove <用户名> [--yes]
  lemuni-drive user reset-password <用户名> [--password-stdin]     会注销该账号全部会话、设备与令牌
  lemuni-drive user reset-totp <用户名>                             下次登录时重新绑定两步验证
  lemuni-drive user unlock <用户名>
  lemuni-drive user grants <用户名> [--json]
  lemuni-drive user grant <用户名> <路径> <read|write|delete|manage>
  lemuni-drive user revoke <用户名> <路径>
密码在终端里隐藏输入两次；脚本里用 --password-stdin 从标准输入读一行。
`

func cmdUser(name string, args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Fprint(stdout, userHelp)
		return 0
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet(name+" "+sub, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	yes := fs.Bool("yes", false, "不再确认")
	pwStdin := fs.Bool("password-stdin", false, "从标准输入读密码")
	display := fs.String("display-name", "", "显示名称")
	var admin, disabled, canAdd optBool
	fs.Var(&admin, "admin", "管理员")
	fs.Var(&disabled, "disabled", "停用")
	fs.Var(&canAdd, "can-add-storage", "可以添加自己的存储")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return runCmd(err)
	}
	c, code := connect(*data)
	if code != 0 {
		return code
	}
	ctx, cancel := ctxTimeout(time.Minute)
	defer cancel()
	readPassword := func() (string, error) {
		if *pwStdin {
			line, err := bufio.NewReader(stdin).ReadString('\n')
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				return "", fmt.Errorf("标准输入里没有密码：%v", err)
			}
			return line, nil
		}
		if !interactive() {
			return "", usageErr("非交互运行时用 --password-stdin 提供密码")
		}
		u := newUI()
		for {
			p1, err := u.Input("密码（至少 10 位）", tui.InputOptions{Secret: true, Required: true})
			if err != nil {
				return "", err
			}
			p2, err := u.Input("再输入一次", tui.InputOptions{Secret: true, Required: true})
			if err != nil {
				return "", err
			}
			if p1 == p2 {
				return p1, nil
			}
			fmt.Fprintln(stderr, "两次输入不一致，请重新输入。")
		}
	}
	err = func() error {
		if sub == "list" || sub == "ls" {
			list, err := c.Users(ctx)
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(list)
			}
			rows := [][]string{{"ID", "用户名", "管理员", "状态", "两步验证", "最近登录"}}
			for _, x := range list {
				st := "正常"
				switch {
				case x.Disabled:
					st = "已停用"
				case x.Locked:
					st = "已锁定"
				}
				rows = append(rows, []string{strconv.FormatInt(x.ID, 10), x.Username, strconv.FormatBool(x.IsAdmin), st, strconv.FormatBool(x.TOTPEnabled), tui.Time(x.LastLoginAt)})
			}
			fmt.Fprint(stdout, tui.Table(rows, 0))
			return nil
		}
		if len(pos) < 1 {
			return usageErr("用法：user %s <用户名> …", sub)
		}
		if sub == "add" {
			if len(pos) != 1 {
				return usageErr("用法：user add <用户名>")
			}
			pw, err := readPassword()
			if err != nil {
				return err
			}
			body := map[string]any{"username": pos[0], "password": pw, "display_name": *display, "is_admin": admin.v, "must_change_password": !*pwStdin}
			if canAdd.set {
				body["can_add_storage"] = canAdd.v
			}
			var out map[string]any
			if err := c.Call(ctx, http.MethodPost, "/admin/users", nil, body, &out); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(out)
			}
			fmt.Fprintf(stdout, "已创建账号 %s；首次登录时绑定两步验证。用 user grant 授权可用的存储。\n", pos[0])
			return nil
		}
		u, err := c.FindUser(ctx, pos[0])
		if err != nil {
			return err
		}
		p := "/admin/users/" + strconv.FormatInt(u.ID, 10)
		type grant struct {
			Path string `json:"path"`
			Perm string `json:"perm"`
		}
		getGrants := func() ([]grant, error) {
			var g struct {
				Items []grant `json:"items"`
			}
			err := c.Call(ctx, http.MethodGet, p+"/grants", nil, nil, &g)
			return g.Items, err
		}
		switch sub {
		case "edit":
			body := map[string]any{}
			if admin.set {
				body["is_admin"] = admin.v
			}
			if disabled.set {
				body["disabled"] = disabled.v
			}
			if canAdd.set {
				body["can_add_storage"] = canAdd.v
			}
			if *display != "" {
				body["display_name"] = *display
			}
			if len(body) == 0 {
				return usageErr("没有要修改的内容")
			}
			return c.Call(ctx, http.MethodPatch, p, nil, body, nil)
		case "remove", "rm":
			if err := confirm(fmt.Sprintf("删除账号 %s？", u.Username), *yes); err != nil {
				return err
			}
			return c.Call(ctx, http.MethodDelete, p, nil, nil, nil)
		case "reset-password":
			pw, err := readPassword()
			if err != nil {
				return err
			}
			return c.Call(ctx, http.MethodPost, p+"/reset-password", nil, map[string]any{"password": pw, "must_change_password": !*pwStdin}, nil)
		case "reset-totp":
			return c.Call(ctx, http.MethodPost, p+"/reset-totp", nil, map[string]any{}, nil)
		case "unlock":
			return c.Call(ctx, http.MethodPost, p+"/unlock", nil, map[string]any{}, nil)
		case "grants":
			gs, err := getGrants()
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(gs)
			}
			rows := [][]string{{"路径", "权限"}}
			for _, g := range gs {
				rows = append(rows, []string{g.Path, g.Perm})
			}
			fmt.Fprint(stdout, tui.Table(rows, 0))
			return nil
		case "grant", "revoke":
			want := 3
			if sub == "revoke" {
				want = 2
			}
			if len(pos) != want {
				return usageErr("用法：user grant <用户名> <路径> <权限> / user revoke <用户名> <路径>")
			}
			gs, err := getGrants()
			if err != nil {
				return err
			}
			out := []grant{}
			found := false
			for _, g := range gs {
				if g.Path == pos[1] {
					found = true
					if sub == "grant" {
						out = append(out, grant{Path: pos[1], Perm: pos[2]})
					}
					continue
				}
				out = append(out, g)
			}
			if sub == "grant" && !found {
				if _, err := parsePerm(pos[2]); err != nil {
					return err
				}
				out = append(out, grant{Path: pos[1], Perm: pos[2]})
			}
			if sub == "revoke" && !found {
				return fmt.Errorf("%s 没有 %s 的授权", u.Username, pos[1])
			}
			return c.Call(ctx, http.MethodPut, p+"/grants", nil, map[string]any{"items": out}, nil)
		}
		return usageErr("未知的 user 子命令：%s", sub)
	}()
	return runCmd(err)
}
