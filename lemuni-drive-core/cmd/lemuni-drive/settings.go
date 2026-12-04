package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func init() {
	register(command{Name: "settings", Usage: "settings [show|set 键=值…] [--json]          设置（回收站天数、时区、自动升级、本机目录白名单等）", Run: cmdSettings, order: 990})
}

const settingsHelp = `用法：
  lemuni-drive settings show [--json]
  lemuni-drive settings set 键=值 …       值按 JSON 解析，解析不了时当作字符串，例如：
      lemuni-drive settings set auto_update=true trash_retention_days=7 timezone=Asia/Shanghai
      lemuni-drive settings set 'local_allowed_roots=["/data","/srv/share"]'
  可设置的键：trash_retention_days、timezone、update_check、auto_update、allow_user_storages、
  local_allowed_roots、task_concurrency、log_level、cache_max_size、ai_default_scope
`

func cmdSettings(name string, args []string) int {
	if len(args) == 0 {
		args = []string{"show"}
	}
	if args[0] == "help" || args[0] == "--help" {
		fmt.Fprint(stdout, settingsHelp)
		return 0
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet(name+" "+sub, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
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
		var out map[string]any
		switch sub {
		case "show":
			if err := c.Call(ctx, http.MethodGet, "/settings", nil, nil, &out); err != nil {
				return err
			}
		case "set":
			if len(pos) == 0 {
				return usageErr("用法：settings set 键=值 …")
			}
			body := map[string]any{}
			for _, kv := range pos {
				k, v, ok := strings.Cut(kv, "=")
				if !ok {
					return usageErr("格式是 键=值：%s", kv)
				}
				var val any
				if json.Unmarshal([]byte(v), &val) != nil {
					val = v
				}
				body[strings.TrimSpace(k)] = val
			}
			if err := c.Call(ctx, http.MethodPatch, "/settings", nil, body, &out); err != nil {
				return err
			}
		default:
			return usageErr("未知的 settings 子命令：%s", sub)
		}
		_ = *asJSON // 设置一律以 JSON 输出
		return printJSON(out)
	}()
	return runCmd(err)
}
