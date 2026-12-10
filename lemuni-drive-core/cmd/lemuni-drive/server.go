package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

func init() {
	register(command{Name: "server", Usage: "server on|off|status|set [--listen …]          Web 端（首次打开走初始化：建管理员 + 绑定两步验证）", Run: cmdServer})
}

const serverHelp = `用法：
  lemuni-drive server status [--json]
  lemuni-drive server on [--listen 地址] [--trusted-proxies IP,网段] [--public-url https://…]
                         [--allow-plain-http] [--plain-http-private-only=true|false]
                         首次打开时在终端里创建管理员并绑定两步验证（非交互运行时打印一次性初始化令牌，到网页上完成初始化）
  lemuni-drive server off
  lemuni-drive server set [同 on 的设置选项]          只改设置，不改开关
  lemuni-drive server proxy-example                   Caddy / Nginx 反向代理示例
`

func cmdServer(name string, args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Fprint(stdout, serverHelp)
		return 0
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet(name+" "+sub, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	listen := fs.String("listen", "", "监听地址")
	trusted := fs.String("trusted-proxies", "", "受信任的反向代理 IP / 网段（逗号分隔；写 none 清空）")
	publicURL := fs.String("public-url", "", "对外地址 https://…（写 none 清空）")
	var plain, private optBool
	fs.Var(&plain, "allow-plain-http", "允许在非回环地址上明文 HTTP（强烈不建议）")
	fs.Var(&private, "plain-http-private-only", "明文时只接受私有网段来源")
	if _, err := parseFlags(fs, args); err != nil {
		return runCmd(err)
	}
	if sub == "proxy-example" {
		fmt.Fprint(stdout, tui.ProxyExamples(*listen))
		return 0
	}
	c, code := connect(*data)
	if code != 0 {
		return code
	}
	ctx, cancel := ctxTimeout(5 * time.Minute)
	defer cancel()
	patch := api.ServerPatch{AllowPlainHTTP: plain.ptr(), PrivateOnly: private.ptr()}
	changed := plain.set || private.set
	if *listen != "" {
		patch.Listen, changed = listen, true
	}
	if *trusted != "" {
		list := []string{}
		if *trusted != "none" {
			for _, x := range strings.Split(*trusted, ",") {
				if x = strings.TrimSpace(x); x != "" {
					list = append(list, x)
				}
			}
		}
		patch.TrustedProxies, changed = &list, true
	}
	if *publicURL != "" {
		v := *publicURL
		if v == "none" {
			v = ""
		}
		patch.PublicURL, changed = &v, true
	}
	show := func(st *api.ServerStatus) error {
		if *asJSON {
			return printJSON(st)
		}
		state := "关闭"
		if st.Running {
			state = "开启"
		} else if st.Enabled {
			state = "已打开但没有在监听"
		}
		rows := [][]string{{"状态", state}, {"监听", st.Listen}, {"对外地址", st.PublicURL}, {"受信任代理", strings.Join(st.TrustedProxies, ",")},
			{"明文 HTTP", fmt.Sprint(st.AllowPlainHTTP)}, {"明文只限私网", fmt.Sprint(st.PrivateOnly)}}
		if st.NeedsSetup {
			rows = append(rows, []string{"初始化", "尚未创建管理员"})
		}
		if st.SetupToken != "" {
			rows = append(rows, []string{"初始化令牌", st.SetupToken})
		}
		if len(st.Pinned) > 0 {
			rows = append(rows, []string{"由启动参数固定", strings.Join(st.Pinned, ",")})
		}
		if st.Error != "" {
			rows = append(rows, []string{"错误", st.Error})
		}
		fmt.Fprint(stdout, tui.Table(rows, 0))
		if st.AllowPlainHTTP {
			fmt.Fprintln(stderr, "警告：已允许明文 HTTP，密码与会话会以明文在网络上传输。")
		}
		return nil
	}
	err := func() error {
		switch sub {
		case "status":
			st, err := c.Server(ctx)
			if err != nil {
				return err
			}
			return show(st)
		case "set":
			if !changed {
				return usageErr("没有要修改的设置")
			}
			st, err := c.PatchServer(ctx, patch)
			if err != nil {
				return err
			}
			return show(st)
		case "off":
			off := false
			st, err := c.PatchServer(ctx, api.ServerPatch{Enabled: &off})
			if err != nil {
				return err
			}
			return show(st)
		case "on":
			if changed {
				if _, err := c.PatchServer(ctx, patch); err != nil {
					return err
				}
			}
			st, err := c.Server(ctx)
			if err != nil {
				return err
			}
			if st.NeedsSetup && interactive() {
				return tui.ServerOn(ctx, newUI(), c.Client)
			}
			on := true
			st, err = c.PatchServer(ctx, api.ServerPatch{Enabled: &on})
			if err != nil {
				return err
			}
			if err := show(st); err != nil {
				return err
			}
			if st.Error != "" {
				return errors.New(st.Error)
			}
			if st.NeedsSetup && !*asJSON {
				fmt.Fprintln(stdout, "还没有管理员：在浏览器打开对外地址，用上面的初始化令牌完成初始化；或在终端里运行 lemuni-drive server on 交互初始化。")
			}
			return nil
		}
		return usageErr("未知的 server 子命令：%s", sub)
	}()
	return runCmd(err)
}
