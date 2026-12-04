package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func init() {
	register(command{Name: "storage", Usage: "storage list|drivers|show|add|edit|remove|test|login <名称>   存储管理（add/login 对扫码类存储在终端画二维码）", Run: cmdStorage})
}

const storageHelp = `用法：
  lemuni-drive storage list [--json]
  lemuni-drive storage drivers [--json]                 可用的存储类型与配置项
  lemuni-drive storage show <名称> [--json]
  lemuni-drive storage add <名称> --driver <类型> [--set 键=值]… [--set-file 键=文件]… [--config 文件|-]
                           [--read-only] [--hidden-from-ai] [--no-login] [--json]
                           终端里缺少的配置项会逐项询问（密码类隐藏输入）；需要扫码的存储在终端画二维码。
                           密钥不要写在 --set 里（会进 shell 历史），用 --set-file 或 --config - 从标准输入读。
  lemuni-drive storage edit <名称> [--set 键=值]… [--set-file 键=文件]… [--config 文件|-] [--rename 新名称]
                           [--read-only=true|false] [--hidden-from-ai=true|false] [--disabled=true|false]
                           不带任何选项时在终端里逐项修改（密钥留空保持原值）。
  lemuni-drive storage remove <名称> [--yes]           只删除连接配置，不删除存储里的文件
  lemuni-drive storage test <名称>
  lemuni-drive storage login <名称>                    重新登录（扫码 / 设备码）
`

// kvList 是可重复的「键=值」选项。
type kvList []string

func (k *kvList) String() string     { return strings.Join(*k, ",") }
func (k *kvList) Set(v string) error { *k = append(*k, v); return nil }

// optBool 是可选的布尔选项（区分「没写」与 false）。
type optBool struct {
	set bool
	v   bool
}

func (o *optBool) String() string { return strconv.FormatBool(o.v) }
func (o *optBool) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	o.set, o.v = true, v
	return nil
}
func (o *optBool) IsBoolFlag() bool { return true }
func (o *optBool) ptr() *bool {
	if !o.set {
		return nil
	}
	v := o.v
	return &v
}

func cmdStorage(name string, args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, storageHelp)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet(name+" "+sub, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	yes := fs.Bool("yes", false, "不再确认")
	driver := fs.String("driver", "", "存储类型（storage drivers 查看）")
	var sets, setFiles kvList
	fs.Var(&sets, "set", "配置项 键=值（可重复）")
	fs.Var(&setFiles, "set-file", "从文件读取配置项 键=文件（可重复，适合密钥）")
	cfgFile := fs.String("config", "", "配置 JSON 文件，- 表示标准输入")
	rename := fs.String("rename", "", "新名称")
	noLogin := fs.Bool("no-login", false, "添加时不走扫码 / 授权登录（例如已经在配置里填了 Cookie）")
	advanced := fs.Bool("advanced", false, "交互填写时也询问高级选项")
	var ro, hid, dis optBool
	fs.Var(&ro, "read-only", "只读")
	fs.Var(&hid, "hidden-from-ai", "对 AI 隐藏")
	fs.Var(&dis, "disabled", "停用")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return runCmd(err)
	}
	c, code := connect(*data)
	if code != 0 {
		return code
	}
	ctx, cancel := ctxTimeout(0)
	defer cancel()
	need := func(n int) error {
		if len(pos) != n {
			return usageErr("storage %s 需要 %d 个参数", sub, n)
		}
		return nil
	}
	var cfgFromFlags = func(d *vfs.DriverInfo) (map[string]any, error) {
		cfg := map[string]any{}
		if *cfgFile != "" {
			var r io.Reader
			if *cfgFile == "-" {
				r = stdin
			} else {
				f, err := os.Open(*cfgFile)
				if err != nil {
					return nil, err
				}
				defer f.Close()
				r = f
			}
			dec := json.NewDecoder(io.LimitReader(r, 1<<20))
			dec.UseNumber()
			if err := dec.Decode(&cfg); err != nil {
				return nil, usageErr("配置文件不是合法的 JSON 对象：%v", err)
			}
		}
		fields := map[string]vfs.Field{}
		if d != nil {
			for _, f := range d.Fields {
				fields[f.Key] = f
			}
		}
		put := func(k, v string) error {
			k = strings.TrimSpace(k)
			f, ok := fields[k]
			if d != nil && !ok {
				return usageErr("驱动 %s 没有配置项 %s（storage drivers --json 查看）", d.ID, k)
			}
			switch f.Type {
			case "bool":
				b, err := strconv.ParseBool(v)
				if err != nil {
					return usageErr("配置项 %s 应为 true 或 false", k)
				}
				cfg[k] = b
			case "number":
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					cfg[k] = n
				} else if fv, err := strconv.ParseFloat(v, 64); err == nil {
					cfg[k] = fv
				} else {
					return usageErr("配置项 %s 应为数字", k)
				}
			default:
				cfg[k] = v
			}
			return nil
		}
		for _, kv := range sets {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				return nil, usageErr("--set 的格式是 键=值：%s", kv)
			}
			if err := put(k, v); err != nil {
				return nil, err
			}
		}
		for _, kv := range setFiles {
			k, p, ok := strings.Cut(kv, "=")
			if !ok {
				return nil, usageErr("--set-file 的格式是 键=文件")
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil, err
			}
			if err := put(k, strings.TrimRight(string(b), "\r\n")); err != nil {
				return nil, err
			}
		}
		return cfg, nil
	}
	err = func() error {
		switch sub {
		case "list", "ls":
			list, err := c.Storages(ctx)
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(list)
			}
			rows := [][]string{{"名称", "类型", "状态", "权限", "说明"}}
			for _, s := range list {
				note := ""
				if s.ReadOnly {
					note += "只读 "
				}
				if s.HiddenAI {
					note += "对AI隐藏 "
				}
				if s.Disabled {
					note += "已停用 "
				}
				if s.Remote != 0 {
					note += "远程 "
				}
				st := s.Status
				if s.StatusMsg != "" {
					st += "：" + s.StatusMsg
				}
				rows = append(rows, []string{s.Name, s.Driver, st, s.MyPerm, strings.TrimSpace(note)})
			}
			fmt.Fprint(stdout, tui.Table(rows, 0))
			return nil
		case "drivers":
			ds, err := c.Drivers(ctx)
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(ds)
			}
			for _, d := range ds {
				fmt.Fprintf(stdout, "%s  %s\n", d.ID, d.Name)
				for _, f := range d.Fields {
					flags := []string{f.Type}
					if f.Required {
						flags = append(flags, "必填")
					}
					if f.Secret {
						flags = append(flags, "密钥")
					}
					if f.FromAuth {
						flags = append(flags, "登录后自动填写")
					}
					if f.Advanced {
						flags = append(flags, "高级")
					}
					fmt.Fprintf(stdout, "    %-24s %s（%s）\n", f.Key, f.Label, strings.Join(flags, "，"))
				}
			}
			return nil
		case "show":
			if err := need(1); err != nil {
				return err
			}
			s, err := c.FindStorage(ctx, pos[0])
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(s)
			}
			rows := [][]string{{"ID", strconv.FormatInt(s.ID, 10)}, {"名称", s.Name}, {"类型", s.Driver}, {"状态", s.Status + " " + s.StatusMsg},
				{"只读", strconv.FormatBool(s.ReadOnly)}, {"对 AI 隐藏", strconv.FormatBool(s.HiddenAI)}, {"创建", tui.Time(s.Created)}}
			keys := make([]string, 0, len(s.Config))
			for k := range s.Config {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				v := s.Config[k]
				if m, ok := v.(map[string]any); ok && m["set"] != nil {
					v = "（已设置）"
				}
				rows = append(rows, []string{"config." + k, fmt.Sprint(v)})
			}
			fmt.Fprint(stdout, tui.Table(rows, 0))
			return nil
		case "add":
			if err := need(1); err != nil {
				return err
			}
			var d *vfs.DriverInfo
			if *driver != "" {
				if d, err = c.Driver(ctx, *driver); err != nil {
					return err
				}
			} else if !interactive() {
				return usageErr("缺少 --driver")
			}
			preset, err := cfgFromFlags(d)
			if err != nil {
				return err
			}
			if err := rejectWebViewMode(d, preset); err != nil {
				return err
			}
			in := engine.StorageInput{ReadOnly: ro.ptr(), HiddenAI: hid.ptr(), Disabled: dis.ptr()}
			if interactive() {
				info, err := newUI().AddStorage(ctx, c.Client, *driver, pos[0], preset, in, !*noLogin)
				if err != nil {
					return err
				}
				if *asJSON {
					return printJSON(info)
				}
				return nil
			}
			// 非交互：检查必填项（登录后自动填写的除外）
			for _, f := range d.Fields {
				if f.Required && !f.FromAuth && tui.FieldShown(f, preset) {
					if _, ok := preset[f.Key]; !ok && f.Default == nil {
						return usageErr("缺少必填配置项 %s（%s）", f.Key, f.Label)
					}
				}
			}
			if d.Auth != nil && !*noLogin {
				return usageErr("存储类型 %s 需要扫码 / 授权登录，请在终端里交互运行，或加 --no-login 后用 storage login 登录", d.ID)
			}
			nm := pos[0]
			in.Name, in.Driver, in.Config = &nm, d.ID, preset
			info, err := c.AddStorage(ctx, in)
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(info)
			}
			fmt.Fprintf(stdout, "已添加存储 %s（路径 /%s）\n", info.Name, info.Name)
			return nil
		case "edit":
			if err := need(1); err != nil {
				return err
			}
			s, err := c.FindStorage(ctx, pos[0])
			if err != nil {
				return err
			}
			d, err := c.Driver(ctx, s.Driver)
			if err != nil {
				return err
			}
			cfg, err := cfgFromFlags(d)
			if err != nil {
				return err
			}
			if err := rejectWebViewMode(d, cfg); err != nil {
				return err
			}
			in := engine.StorageInput{ReadOnly: ro.ptr(), HiddenAI: hid.ptr(), Disabled: dis.ptr()}
			if *rename != "" {
				in.Name = rename
			}
			noFlags := len(cfg) == 0 && *rename == "" && !ro.set && !hid.set && !dis.set
			if noFlags {
				if !interactive() {
					return usageErr("没有要修改的内容（--set、--rename 等）")
				}
				if cfg, err = newUI().DriverForm(d, tui.FormOptions{Existing: s.Config, Advanced: *advanced}); err != nil {
					return err
				}
			}
			if len(cfg) > 0 {
				in.Config = cfg
			}
			info, err := c.UpdateStorage(ctx, s.ID, in)
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(info)
			}
			fmt.Fprintln(stdout, "已保存")
			return nil
		case "remove", "rm":
			if err := need(1); err != nil {
				return err
			}
			s, err := c.FindStorage(ctx, pos[0])
			if err != nil {
				return err
			}
			if err := confirm(fmt.Sprintf("删除存储 %s？（只删除连接配置，不删除存储里的文件）", s.Name), *yes); err != nil {
				return err
			}
			if err := c.RemoveStorage(ctx, s.ID); err != nil {
				return err
			}
			fmt.Fprintln(stdout, "已删除")
			return nil
		case "test":
			if err := need(1); err != nil {
				return err
			}
			s, err := c.FindStorage(ctx, pos[0])
			if err != nil {
				return err
			}
			tctx, tcancel := ctxTimeout(2 * time.Minute)
			defer tcancel()
			if err := c.TestStorage(tctx, s.ID); err != nil {
				return err
			}
			fmt.Fprintln(stdout, "连接正常")
			return nil
		case "login":
			if err := need(1); err != nil {
				return err
			}
			s, err := c.FindStorage(ctx, pos[0])
			if err != nil {
				return err
			}
			if !interactive() {
				return usageErr("登录需要在终端里交互运行（扫码或输入验证码）")
			}
			_, err = newUI().RunLogin(ctx, c.Client, s.ID, "", nil)
			return err
		}
		return usageErr("未知的 storage 子命令：%s", sub)
	}()
	return runCmd(err)
}

// rejectWebViewMode 拦截命令行里指定的「需要内嵌浏览器」的登录方式（如 --set login_mode=web_login）：
// 终端没法内嵌官方登录页，这类存储加上后也无法登录（docs/drivers.md §3.2）。在添加 / 修改时就报错，并列出可用的方式。
func rejectWebViewMode(d *vfs.DriverInfo, cfg map[string]any) error {
	if d == nil || d.Auth == nil || d.Auth.ModeField == "" {
		return nil
	}
	v, ok := cfg[d.Auth.ModeField]
	if !ok {
		return nil
	}
	mode := fmt.Sprint(v)
	if !d.Auth.IsWebViewMode(mode) {
		return nil
	}
	var usable []string
	for _, m := range d.Auth.Modes {
		if !d.Auth.IsWebViewMode(m) {
			usable = append(usable, m)
		}
	}
	return usageErr("登录方式 %s=%s 需要图形客户端（Mac / Windows / Linux 桌面端、手机端）内嵌官方登录页，命令行无法使用；可用的方式：%s",
		d.Auth.ModeField, mode, strings.Join(usable, "、"))
}
