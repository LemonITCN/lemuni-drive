package main

import (
	"flag"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

func init() {
	register(command{Name: "job", Usage: "job list|add|edit|remove|run|runs|enable|disable   定时任务", Run: cmdJob})
}

const jobHelp = `用法：
  lemuni-drive job list [--json]
  lemuni-drive job add <名称> --kind copy|sync|backup|upload --src <源> --dst <目标> (--cron "0 2 * * *" | --every 6h)
                       [--include 通配]… [--exclude 通配]… [--min-size 1MB] [--max-size …] [--modified-within 7d]
                       [--keep N] [--keep-days N] [--keep-extra] [--delete-source] [--conflict update] [--timezone Asia/Shanghai]
                       upload 的 --src 是本机目录；其他类型的 --src / --dst 是统一路径
  lemuni-drive job edit <名称|ID> [同上的选项]
  lemuni-drive job remove <名称|ID> [--yes]
  lemuni-drive job run <名称|ID>
  lemuni-drive job runs <名称|ID> [--json]
  lemuni-drive job enable|disable <名称|ID>
`

func cmdJob(name string, args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Fprint(stdout, jobHelp)
		return 0
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet(name+" "+sub, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	yes := fs.Bool("yes", false, "不再确认")
	kind := fs.String("kind", "", "copy、sync、backup、upload")
	src := fs.String("src", "", "源")
	dst := fs.String("dst", "", "目标")
	cron := fs.String("cron", "", "5 段 cron 表达式")
	every := fs.String("every", "", "固定间隔，如 30m、6h（至少 1 分钟）")
	var include, exclude kvList
	fs.Var(&include, "include", "包含通配（可重复）")
	fs.Var(&exclude, "exclude", "排除通配（可重复）")
	minSize := fs.String("min-size", "", "最小大小")
	maxSize := fs.String("max-size", "", "最大大小")
	within := fs.String("modified-within", "", "只处理最近修改的文件，如 24h、7d")
	keep := fs.Int("keep", -1, "backup 保留最近 N 份")
	keepDays := fs.Int("keep-days", -1, "backup 保留最近 N 天")
	var keepExtra, delSrc, enabled optBool
	fs.Var(&keepExtra, "keep-extra", "sync 时保留目标里多出的文件")
	fs.Var(&delSrc, "delete-source", "upload 成功后删除本机文件")
	fs.Var(&enabled, "enabled", "启用")
	conflict := fs.String("conflict", "", "冲突策略")
	tz := fs.String("timezone", "", "时区")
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
	findJob := func(key string) (*tui.JobView, error) {
		var pg cliclient.Page[tui.JobView]
		if err := c.Call(ctx, http.MethodGet, "/jobs", nil, nil, &pg); err != nil {
			return nil, err
		}
		for i := range pg.Items {
			if strings.EqualFold(pg.Items[i].Name, key) || strconv.FormatInt(pg.Items[i].ID, 10) == key {
				return &pg.Items[i], nil
			}
		}
		return nil, fmt.Errorf("没有定时任务 %s", key)
	}
	// body 从选项构造（只放写了的选项）；用接口的扁平字段，修改时只改写了的项。
	body := func(create bool) (map[string]any, error) {
		b := map[string]any{}
		if *kind != "" {
			b["kind"] = *kind
		}
		if *src != "" {
			s := *src
			if *kind == "upload" || strings.HasPrefix(s, "file:") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "~") {
				abs, err := filepath.Abs(tui.ExpandHome(strings.TrimPrefix(s, "file:")))
				if err != nil {
					return nil, err
				}
				s = abs
			}
			b["src"] = s
		}
		if *dst != "" {
			b["dst"] = *dst
		}
		if len(include) > 0 {
			b["include"] = []string(include)
		}
		if len(exclude) > 0 {
			b["exclude"] = []string(exclude)
		}
		for k, v := range map[string]string{"min_size": *minSize, "max_size": *maxSize} {
			if v != "" {
				n, err := parseSize(v)
				if err != nil {
					return nil, err
				}
				b[k] = n
			}
		}
		if *within != "" {
			d, err := parseDuration(*within)
			if err != nil {
				return nil, err
			}
			h := int64(d.Hours())
			if h < 1 {
				h = 1
			}
			b["modified_within_hours"] = h
		}
		if *keep >= 0 {
			b["keep_count"] = *keep
		}
		if *keepDays >= 0 {
			b["keep_days"] = *keepDays
		}
		if keepExtra.set {
			b["mirror"] = !keepExtra.v
		}
		if delSrc.set {
			b["delete_source"] = delSrc.v
		}
		if *conflict != "" {
			b["conflict"] = *conflict
		}
		switch {
		case *cron != "" && *every != "":
			return nil, usageErr("--cron 与 --every 只能写一个")
		case *cron != "":
			b["cron"] = *cron
		case *every != "":
			d, err := parseDuration(*every)
			if err != nil {
				return nil, err
			}
			b["interval"] = int64(d.Seconds())
		}
		if *tz != "" {
			b["timezone"] = *tz
		}
		if enabled.set {
			b["enabled"] = enabled.v
		}
		if create && (*kind == "" || *src == "" || *dst == "" || (*cron == "" && *every == "")) {
			return nil, usageErr("job add 需要 --kind、--src、--dst 以及 --cron 或 --every")
		}
		return b, nil
	}
	err = func() error {
		switch sub {
		case "list", "ls":
			if *asJSON {
				var raw cliclient.Page[map[string]any]
				if err := c.Call(ctx, http.MethodGet, "/jobs", nil, nil, &raw); err != nil {
					return err
				}
				return printJSON(raw.Items)
			}
			var pg cliclient.Page[tui.JobView]
			if err := c.Call(ctx, http.MethodGet, "/jobs", nil, nil, &pg); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(pg.Items)
			}
			rows := [][]string{{"ID", "名称", "类型", "计划", "启用", "下次运行", "上次结果", "源 → 目标"}}
			for _, j := range pg.Items {
				next := "-"
				if j.NextRun != nil {
					next = tui.Time(*j.NextRun)
				}
				rows = append(rows, []string{strconv.FormatInt(j.ID, 10), j.Name, j.Kind, j.Schedule, strconv.FormatBool(j.Enabled), next, j.LastState, j.Src + " → " + j.Dst})
			}
			fmt.Fprint(stdout, tui.Table(rows, 0))
			return nil
		case "add":
			if len(pos) != 1 {
				return usageErr("用法：job add <名称> …")
			}
			b, err := body(true)
			if err != nil {
				return err
			}
			b["name"] = pos[0]
			var out tui.JobView
			if err := c.Call(ctx, http.MethodPost, "/jobs", nil, b, &out); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(out)
			}
			fmt.Fprintf(stdout, "已创建定时任务 %s（ID %d）\n", out.Name, out.ID)
			return nil
		}
		if len(pos) != 1 {
			return usageErr("用法：job %s <名称|ID>", sub)
		}
		j, err := findJob(pos[0])
		if err != nil {
			return err
		}
		p := "/jobs/" + strconv.FormatInt(j.ID, 10)
		switch sub {
		case "edit":
			b, err := body(false)
			if err != nil {
				return err
			}
			if len(b) == 0 {
				return usageErr("没有要修改的内容")
			}
			return c.Call(ctx, http.MethodPatch, p, nil, b, nil)
		case "enable", "disable":
			return c.Call(ctx, http.MethodPatch, p, nil, map[string]any{"enabled": sub == "enable"}, nil)
		case "remove", "rm":
			if err := confirm(fmt.Sprintf("删除定时任务 %s？", j.Name), *yes); err != nil {
				return err
			}
			return c.Call(ctx, http.MethodDelete, p, nil, nil, nil)
		case "run":
			var out map[string]any
			if err := c.Call(ctx, http.MethodPost, p+"/run", nil, map[string]any{}, &out); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(out)
			}
			fmt.Fprintln(stdout, "已开始运行", j.Name)
			return nil
		case "runs":
			var pg cliclient.Page[store.JobRun]
			if err := c.Call(ctx, http.MethodGet, p+"/runs", queryN(50), nil, &pg); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(pg.Items)
			}
			rows := [][]string{{"开始", "结束", "触发", "状态", "文件", "大小", "失败", "错误"}}
			for _, r := range pg.Items {
				rows = append(rows, []string{tui.Time(r.Started), tui.Time(r.Finished), r.Trigger, r.State, strconv.FormatInt(r.Files, 10), tui.Size(r.Bytes), strconv.FormatInt(r.FilesFailed, 10), r.Error})
			}
			fmt.Fprint(stdout, tui.Table(rows, 0))
			return nil
		}
		return usageErr("未知的 job 子命令：%s", sub)
	}()
	return runCmd(err)
}
