package main

import (
	"flag"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

func init() {
	register(command{Name: "mount", Usage: "mount <路径> <挂载点> [--cache full|writes|off] [--read-only]   挂载（交给守护进程）；mount list 列出", Run: cmdMount})
	register(command{Name: "unmount", Usage: "unmount <挂载点|ID> [--force]               卸载", Run: cmdUnmount})
}

func cmdMount(name string, args []string) int {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	cache := fs.String("cache", "full", "缓存方式：full、writes、off")
	ro := fs.Bool("read-only", false, "只读挂载")
	backend := fs.String("backend", "", "挂载方式：fuse、nfs、winfsp、webdav（默认自动）")
	label := fs.String("name", "", "挂载名称")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return runCmd(err)
	}
	c, code := connect(*data)
	if code != 0 {
		return code
	}
	ctx, cancel := ctxTimeout(2 * time.Minute)
	defer cancel()
	err = func() error {
		if len(pos) == 0 || pos[0] == "list" || pos[0] == "ls" {
			list, err := c.Mounts(ctx)
			if err != nil {
				return err
			}
			if *asJSON {
				return printJSON(list)
			}
			rows := [][]string{{"ID", "挂载点", "来源", "状态", "方式", "缓存", "待上传"}}
			for _, m := range list {
				st := m.State
				if m.Error != "" {
					st += "：" + m.Error
				}
				rows = append(rows, []string{strconv.FormatInt(m.ID, 10), m.Mountpoint, m.Source, st, m.Backend, m.CacheMode + " " + tui.Size(m.CacheUsed), strconv.Itoa(m.PendingUploads)})
			}
			fmt.Fprint(stdout, tui.Table(rows, 0))
			return nil
		}
		if len(pos) > 2 {
			return usageErr("用法：mount <路径> [挂载点]")
		}
		src := pos[0]
		if !strings.HasPrefix(src, "/") {
			return usageErr("挂载源要写统一路径（以 / 开头）")
		}
		mp := ""
		if len(pos) == 2 {
			mp = pos[1]
			if len(mp) != 2 || mp[1] != ':' {
				abs, err := filepath.Abs(tui.ExpandHome(mp))
				if err != nil {
					return err
				}
				mp = abs
			}
		} else {
			mp = tui.DefaultMountPoint(uniBase(src))
		}
		switch *cache {
		case "full", "writes", "off":
		default:
			return usageErr("--cache 只能是 full、writes、off")
		}
		var out cliclient.Mount
		body := map[string]any{"name": *label, "source": src, "mountpoint": mp, "cache_mode": *cache, "read_only": *ro, "backend": *backend}
		if err := c.Call(ctx, http.MethodPost, "/mounts", nil, body, &out); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(out)
		}
		fmt.Fprintf(stdout, "已挂载 %s 到 %s（%s）\n", out.Source, out.Mountpoint, out.Backend)
		if out.WebDAV != nil {
			fmt.Fprintf(stdout, "WebDAV 地址 %s，用户名 %s，密码 %s\n", out.WebDAV.URL, out.WebDAV.Username, out.WebDAV.Password)
		}
		return nil
	}()
	return runCmd(err)
}

func cmdUnmount(name string, args []string) int {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	data := dataFlag(fs)
	force := fs.Bool("force", false, "挂载点忙时强制卸载")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return runCmd(err)
	}
	if len(pos) != 1 {
		return runCmd(usageErr("用法：unmount <挂载点|ID>"))
	}
	c, code := connect(*data)
	if code != 0 {
		return code
	}
	ctx, cancel := ctxTimeout(2 * time.Minute)
	defer cancel()
	err = func() error {
		list, err := c.Mounts(ctx)
		if err != nil {
			return err
		}
		want := pos[0]
		abs, _ := filepath.Abs(tui.ExpandHome(want))
		for _, m := range list {
			if strconv.FormatInt(m.ID, 10) == want || m.Mountpoint == want || m.Mountpoint == abs || strings.EqualFold(m.Mountpoint, strings.TrimRight(want, `\/`)) {
				p := "/mounts/" + strconv.FormatInt(m.ID, 10)
				if *force {
					p += "?force=1"
				}
				if err := c.call(ctx, http.MethodDelete, p, nil, nil); err != nil {
					return err
				}
				fmt.Fprintln(stdout, "已卸载", m.Mountpoint)
				return nil
			}
		}
		return fmt.Errorf("没有挂载在 %s 的存储（mount list 查看）", want)
	}()
	return runCmd(err)
}
