package main

import (
	"flag"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

func init() {
	register(command{Name: "status", Usage: "status [--json]                             守护进程、存储、挂载、Web 端、任务概况", Run: cmdStatus})
}

// cmdStatus 输出概况。守护进程没运行时仍输出（running=false），退出码 3。
func cmdStatus(name string, args []string) int {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	if _, err := parseFlags(fs, args); err != nil {
		return runCmd(err)
	}
	c, err := newClient(*data)
	if err != nil {
		return fail(err)
	}
	ctx, cancel := ctxTimeout(30 * time.Second)
	defer cancel()
	st, err := tui.CollectStatus(ctx, c.Client)
	if err != nil {
		return fail(err)
	}
	if *asJSON {
		if err := printJSON(st); err != nil {
			return fail(err)
		}
	} else {
		newUI().PrintStatus(st)
	}
	if !st.Running {
		return 3
	}
	return 0
}
