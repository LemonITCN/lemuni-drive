package main

import (
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

func init() {
	register(command{Name: "task", Usage: "task list|show|cancel|retry|wait [ID]          传输任务", Run: cmdTask})
}

func cmdTask(name string, args []string) int {
	if len(args) == 0 {
		args = []string{"list"}
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet(name+" "+sub, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	state := fs.String("state", "", "只列出某状态：queued、running、done、failed、canceled")
	limit := fs.Int("limit", 50, "最多条数")
	timeout := fs.Int("timeout", 600, "wait 最多等多少秒")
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
	err = func() error {
		id := ""
		if sub != "list" && sub != "ls" {
			if len(pos) != 1 {
				return usageErr("用法：task %s <ID>", sub)
			}
			id = pos[0]
		}
		p := "/tasks/" + url.PathEscape(id)
		switch sub {
		case "list", "ls":
			q := url.Values{"limit": {strconv.Itoa(*limit)}}
			if *state != "" {
				q.Set("state", *state)
			}
			var pg cliclient.Page[engine.Task]
			if err := c.Call(ctx, http.MethodGet, "/tasks", q, nil, &pg); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(pg.Items)
			}
			rows := [][]string{{"ID", "类型", "状态", "进度", "源", "目标"}}
			for _, t := range pg.Items {
				prog := fmt.Sprintf("%d/%d", t.FilesDone, t.FilesTotal)
				if t.BytesTotal > 0 {
					prog += fmt.Sprintf(" %s/%s", tui.Size(t.BytesDone), tui.Size(t.BytesTotal))
				}
				rows = append(rows, []string{t.ID, t.Spec.Kind, t.State, prog, t.Spec.Src, t.Spec.Dst})
			}
			fmt.Fprint(stdout, tui.Table(rows, 0))
			return nil
		case "show":
			t, err := c.Task(ctx, id)
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(t)
			}
			fmt.Fprintln(stdout, tui.TaskLine(t))
			if t.Error != "" {
				fmt.Fprintln(stdout, "错误：", t.Error)
			}
			for _, f := range t.Failures {
				fmt.Fprintf(stdout, "  失败：%s：%s\n", f.Path, f.Error)
			}
			return nil
		case "cancel":
			return c.Call(ctx, http.MethodPost, p+"/cancel", nil, map[string]any{}, nil)
		case "retry":
			var t engine.Task
			if err := c.Call(ctx, http.MethodPost, p+"/retry", nil, map[string]any{}, &t); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(t)
			}
			fmt.Fprintln(stdout, "已重新开始", t.ID)
			return nil
		case "wait":
			t, err := c.Task(ctx, id)
			if err != nil {
				return err
			}
			wctx, wcancel := ctxTimeout(timeoutDur(*timeout))
			defer wcancel()
			return waitTask(wctx, c, t, *asJSON)
		}
		return usageErr("未知的 task 子命令：%s", sub)
	}()
	return runCmd(err)
}

func timeoutDur(sec int) (d time.Duration) {
	if sec <= 0 {
		return 0
	}
	return time.Duration(sec) * time.Second
}
