package main

import (
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

func init() {
	register(command{Name: "token", Usage: "token list|create|revoke                    MCP 令牌（create 输出各 AI 客户端的接入配置）", Run: cmdToken})
}

const tokenHelp = `用法：
  lemuni-drive token list [--all] [--json]          --all 列出全部账号的令牌（管理员）
  lemuni-drive token create --name 名称 [--path /存储/目录:权限]… [--manage] [--purge]
                            [--host-path 本机目录[:read|write]]… [--expires 90d|never] [--note 备注] [--json]
                            权限为 read、write、delete（默认 write）；不写 --path 时为 /:write。
                            终端里不带 --name 时逐项询问。
  lemuni-drive token revoke <ID|名称> [--yes]
`

// exePath 返回本程序的绝对路径（生成 MCP 接入配置用）。
func exePath() string {
	p, err := os.Executable()
	if err != nil {
		return "lemuni-drive"
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

// dataArg 返回非默认数据目录（默认时为空）。
func dataArg(c *daemonClient) string {
	if def, err := dataDir(""); err == nil && def.Root == c.dir.Root && os.Getenv("LEMUNI_DATA_DIR") == "" {
		return ""
	}
	return c.dir.Root
}

func parsePerm(s string) (engine.Perm, error) {
	var p engine.Perm
	if err := p.UnmarshalJSON([]byte(strconv.Quote(s))); err != nil {
		return 0, usageErr("权限 %q 不正确（read、write、delete、manage）", s)
	}
	return p, nil
}

func cmdToken(name string, args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Fprint(stdout, tokenHelp)
		return 0
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet(name+" "+sub, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	yes := fs.Bool("yes", false, "不再确认")
	all := fs.Bool("all", false, "全部账号的令牌")
	tname := fs.String("name", "", "令牌名称")
	note := fs.String("note", "", "备注")
	var paths, hosts kvList
	fs.Var(&paths, "path", "授权路径 /存储/目录:权限（可重复）")
	fs.Var(&hosts, "host-path", "本机文件桥目录[:read|write]（可重复）")
	manage := fs.Bool("manage", false, "允许管理存储、挂载、定时任务")
	purge := fs.Bool("purge", false, "允许永久删除")
	expires := fs.String("expires", "90d", "有效期，如 30d、1y 写 365d；never 为永不过期")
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
	err = func() error {
		switch sub {
		case "list", "ls":
			p := "/me/tokens"
			if *all {
				p = "/admin/tokens"
			}
			var pg cliclient.Page[cliclient.Token]
			if err := c.Call(ctx, http.MethodGet, p, nil, nil, &pg); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(pg.Items)
			}
			rows := [][]string{{"ID", "名称", "令牌", "授权", "到期", "最近使用", "状态"}}
			for _, t := range pg.Items {
				var sc []string
				for _, g := range t.Scope.Storages {
					b, _ := g.Perm.MarshalJSON()
					sc = append(sc, g.Path+":"+strings.Trim(string(b), `"`))
				}
				if t.Scope.Manage {
					sc = append(sc, "manage")
				}
				if t.Scope.Purge {
					sc = append(sc, "purge")
				}
				if len(t.Scope.HostPaths) > 0 {
					sc = append(sc, fmt.Sprintf("本机目录×%d", len(t.Scope.HostPaths)))
				}
				st := "有效"
				switch {
				case !t.Revoked.IsZero():
					st = "已吊销"
				case t.Expired:
					st = "已过期"
				}
				exp := "永不"
				if !t.Expires.IsZero() {
					exp = tui.Time(t.Expires)
				}
				rows = append(rows, []string{strconv.FormatInt(t.ID, 10), t.Name, t.TokenHint, strings.Join(sc, " "), exp, tui.Time(t.LastUsed), st})
			}
			fmt.Fprint(stdout, tui.Table(rows, 0))
			return nil
		case "create":
			if *tname == "" {
				if !interactive() {
					return usageErr("缺少 --name")
				}
				_, err := newUI().CreateToken(ctx, c.Client, exePath(), dataArg(c))
				return err
			}
			var sc engine.TokenScope
			sc.Manage, sc.Purge = *manage, *purge
			if len(paths) == 0 {
				paths = kvList{"/:write"}
			}
			for _, p := range paths {
				path, perm := p, "write"
				if i := strings.LastIndex(p, ":"); i > 0 {
					path, perm = p[:i], p[i+1:]
				}
				pp, err := parsePerm(perm)
				if err != nil {
					return err
				}
				sc.Storages = append(sc.Storages, engine.PathGrant{Path: path, Perm: pp})
			}
			for _, h := range hosts {
				path, perm := h, "write"
				if i := strings.LastIndex(h, ":"); i > 1 {
					if x := h[i+1:]; x == "read" || x == "write" {
						path, perm = h[:i], x
					}
				}
				abs, err := filepath.Abs(tui.ExpandHome(path))
				if err != nil {
					return err
				}
				pp, _ := parsePerm(perm)
				sc.HostPaths = append(sc.HostPaths, engine.PathGrant{Path: abs, Perm: pp})
			}
			in := map[string]any{"name": *tname, "note": *note, "scope": sc}
			if *expires == "never" {
				in["never_expire"] = true
			} else {
				d, err := parseDuration(*expires)
				if err != nil {
					return err
				}
				if d > 0 {
					in["expires_at"] = time.Now().Add(d).UTC()
				}
			}
			var out cliclient.CreatedToken
			if err := c.Call(ctx, http.MethodPost, "/me/tokens", nil, in, &out); err != nil {
				return err
			}
			public := ""
			if st, err := c.Server(ctx); err == nil && st.Running {
				public = st.PublicURL
			}
			if *asJSON {
				res := map[string]any{"token": out.Token, "item": out.Item,
					"snippets": cliclient.Snippets(cliclient.SnippetInput{Exe: exePath(), DataDir: dataArg(c), Token: out.Token})}
				if public != "" {
					res["remote_snippets"] = cliclient.Snippets(cliclient.SnippetInput{URL: strings.TrimRight(public, "/") + "/mcp", Token: out.Token})
				}
				return printJSON(res)
			}
			newUI().ShowToken(&out, exePath(), dataArg(c), public)
			return nil
		case "revoke":
			if len(pos) != 1 {
				return usageErr("用法：token revoke <ID|名称>")
			}
			var pg cliclient.Page[cliclient.Token]
			if err := c.Call(ctx, http.MethodGet, "/me/tokens", nil, nil, &pg); err != nil {
				return err
			}
			for _, t := range pg.Items {
				if strconv.FormatInt(t.ID, 10) == pos[0] || strings.EqualFold(t.Name, pos[0]) {
					if err := confirm(fmt.Sprintf("吊销令牌 %s？", t.Name), *yes); err != nil {
						return err
					}
					return c.Call(ctx, http.MethodDelete, "/me/tokens/"+url.PathEscape(strconv.FormatInt(t.ID, 10)), nil, nil, nil)
				}
			}
			return fmt.Errorf("没有令牌 %s", pos[0])
		}
		return usageErr("未知的 token 子命令：%s", sub)
	}()
	return runCmd(err)
}
