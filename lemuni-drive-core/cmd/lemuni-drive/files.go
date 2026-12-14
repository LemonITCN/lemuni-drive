package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func init() {
	register(command{Name: "ls", Usage: "ls|tree|stat|cat|get|put|cp|mv|rm|mkdir|find|link|share|quota <路径…>   文件操作（lemuni-drive ls --help 查看）",
		Aliases: []string{"tree", "stat", "cat", "get", "put", "cp", "mv", "rm", "mkdir", "find", "link", "share", "quota"}, Run: cmdFiles})
}

const filesHelp = `文件操作。路径是统一命名空间路径（/<存储>/…，远程服务器为 /<服务器>/<存储>/…）；
本机路径写成 file:/绝对路径、./相对路径、../相对路径 或 ~/…。

  lemuni-drive ls [路径] [--long] [--json] [--limit N]
  lemuni-drive tree [路径] [--depth N] [--json]
  lemuni-drive stat <路径> [--json]
  lemuni-drive cat <路径> [--offset N] [--length N]            输出到标准输出
  lemuni-drive get <路径> [本机路径] [--force] [--no-wait]      下载（目录建传输任务）
  lemuni-drive put <本机路径> [路径] [--conflict 策略] [--no-wait]   上传（目录建传输任务）；本机路径为 - 时读标准输入
  lemuni-drive cp|mv <源> <目标> [--conflict error|overwrite|skip|rename|update] [--no-wait]
                     任意两处之间复制 / 移动（本机 ↔ 存储、存储 ↔ 存储）；目标是已存在的目录时放进目录里
  lemuni-drive rm <路径>… [--permanent] [--yes]                 默认进回收站
  lemuni-drive mkdir <路径>…
  lemuni-drive find [路径] [--name 通配] [--regex 正则] [--type file|dir] [--min-size 10MB] [--max-size …]
                    [--after 2026-01-01] [--before …] [--depth N] [--limit N] [--json]
  lemuni-drive link <路径> [--expires 1h] [--download]          直链 / 预签名地址（内核自己下载用，短时）
  lemuni-drive link info|create|export <路径> …                访问链接（给别人用的地址，lemuni-drive link --help）
  lemuni-drive share <路径>… [--expires 7d] [--password 提取码]  原生分享
  lemuni-drive share list [--storage 名称] | share cancel <ID> --storage 名称
  lemuni-drive quota <路径>
`

// loc 是命令行里的一个位置：本机路径或统一路径。
type loc struct {
	local bool
	path  string
}

// parseLoc 区分本机路径与统一路径（spec §5）。
func parseLoc(s string) (loc, error) {
	switch {
	case strings.HasPrefix(s, "file:"):
		p := strings.TrimPrefix(s, "file:")
		p = strings.TrimPrefix(p, "//")
		if runtime.GOOS == "windows" && len(p) > 2 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		if p == "" {
			return loc{}, usageErr("file: 后面要写本机路径")
		}
		abs, err := filepath.Abs(tui.ExpandHome(p))
		return loc{local: true, path: abs}, err
	case s == "-":
		return loc{local: true, path: "-"}, nil
	case s == "." || s == ".." || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || s == "~" || strings.HasPrefix(s, "~/") ||
		strings.HasPrefix(s, `.\`) || strings.HasPrefix(s, `..\`) || strings.HasPrefix(s, `~\`) || isWinAbs(s):
		abs, err := filepath.Abs(tui.ExpandHome(s))
		return loc{local: true, path: abs}, err
	}
	if !strings.HasPrefix(s, "/") {
		return loc{}, usageErr("路径 %q 不是统一路径（以 / 开头）；本机路径请写成 ./%s 或 file:/绝对路径", s, s)
	}
	return loc{path: s}, nil
}

// localLoc 把一定是本机路径的参数（get 的目标、put 的源）解析成本机位置：可以不写 ./ 或 file:。
func localLoc(s string) (loc, error) {
	if s == "-" {
		return loc{local: true, path: "-"}, nil
	}
	if strings.HasPrefix(s, "file:") {
		return parseLoc(s)
	}
	abs, err := filepath.Abs(tui.ExpandHome(s))
	return loc{local: true, path: abs}, err
}

func isWinAbs(s string) bool {
	return runtime.GOOS == "windows" && len(s) >= 3 && s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}

func uniJoin(dir, name string) string {
	if strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return dir + "/" + name
}

func uniBase(p string) string {
	p = strings.TrimRight(p, "/")
	return p[strings.LastIndex(p, "/")+1:]
}

// parseSize 解析大小：数字（字节）或带单位 KB/MB/GB/TB（1024 进制，KiB 等同）。
func parseSize(s string) (int64, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		return 0, nil
	}
	mult := int64(1)
	for _, u := range []struct {
		suf string
		m   int64
	}{{"TIB", 1 << 40}, {"GIB", 1 << 30}, {"MIB", 1 << 20}, {"KIB", 1 << 10}, {"TB", 1 << 40}, {"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10},
		{"T", 1 << 40}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}, {"B", 1}} {
		if strings.HasSuffix(s, u.suf) {
			s, mult = strings.TrimSpace(strings.TrimSuffix(s, u.suf)), u.m
			break
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return 0, usageErr("大小 %q 不正确", s)
	}
	return int64(f * float64(mult)), nil
}

// parseDuration 解析时长：Go 写法（90m、1h30m）或天数（7d）。
func parseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	if n, ok := strings.CutSuffix(s, "d"); ok {
		d, err := strconv.Atoi(n)
		if err != nil || d < 0 {
			return 0, usageErr("时长 %q 不正确", s)
		}
		return time.Duration(d) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, usageErr("时长 %q 不正确（如 30m、2h、7d）", s)
	}
	return d, nil
}

// parseWhen 解析时间：RFC 3339 或 2006-01-02 / 2006-01-02 15:04（本地时区）。
func parseWhen(s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return &t, nil
		}
	}
	return nil, usageErr("时间 %q 不正确（如 2026-12-01 或 2026-12-01T08:00:00+08:00）", s)
}

func cmdFiles(name string, args []string) int {
	if name == "link" && (isPublicLinkSub(args) || (len(args) > 0 && (args[0] == "--help" || args[0] == "-h"))) {
		if !isPublicLinkSub(args) {
			fmt.Fprint(stdout, filesHelp+"\n"+linkHelp)
			return 0
		}
		return cmdPublicLink(args)
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	long := fs.Bool("long", false, "详细列表")
	fs.BoolVar(long, "l", false, "详细列表")
	limit := fs.Int("limit", 0, "最多条数")
	depth := fs.Int("depth", 0, "最大深度")
	offset := fs.Int64("offset", 0, "从第几个字节开始")
	length := fs.Int64("length", 0, "读多少字节（0 表示到末尾）")
	force := fs.Bool("force", false, "本机目标已存在时覆盖")
	noWait := fs.Bool("no-wait", false, "建了传输任务时不等待完成")
	conflict := fs.String("conflict", "", "冲突策略：error、overwrite、skip、rename、update")
	permanent := fs.Bool("permanent", false, "永久删除（不进回收站，需要权限）")
	yes := fs.Bool("yes", false, "不再确认")
	nameQ := fs.String("name", "", "名称通配（* ?，不区分大小写）")
	regex := fs.String("regex", "", "名称正则（RE2）")
	typ := fs.String("type", "", "file 或 dir")
	minSize := fs.String("min-size", "", "最小大小，如 10MB")
	maxSize := fs.String("max-size", "", "最大大小")
	after := fs.String("after", "", "修改时间晚于")
	before := fs.String("before", "", "修改时间早于")
	expires := fs.String("expires", "", "有效期，如 1h、7d")
	download := fs.Bool("download", false, "直链带附件下载头")
	password := fs.String("password", "", "分享提取码")
	storage := fs.String("storage", "", "存储名称")
	help := fs.Bool("help", false, "帮助")
	pos, err := parseFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, filesHelp)
		}
		return runCmd(err)
	}
	if *help {
		fmt.Fprint(stdout, filesHelp)
		return 0
	}
	c, code := connect(*data)
	if code != 0 {
		return code
	}
	ctx, cancel := ctxTimeout(0)
	defer cancel()
	f := &fileCmd{c: c, ctx: ctx, json: *asJSON, noWait: *noWait, conflict: *conflict}
	arg := func(i int, def string) string {
		if i < len(pos) {
			return pos[i]
		}
		return def
	}
	uni := func(s string) (string, error) {
		l, err := parseLoc(s)
		if err != nil {
			return "", err
		}
		if l.local {
			return "", usageErr("%s 只接受统一路径（/<存储>/…）", name)
		}
		return l.path, nil
	}
	err = func() error {
		switch name {
		case "ls":
			p, err := uni(arg(0, "/"))
			if err != nil {
				return err
			}
			return f.ls(p, *long, *limit)
		case "tree":
			p, err := uni(arg(0, "/"))
			if err != nil {
				return err
			}
			return f.tree(p, *depth, *limit)
		case "stat":
			p, err := uni(arg(0, ""))
			if err != nil {
				return err
			}
			e, err := c.Stat(ctx, p)
			if err != nil {
				return err
			}
			if f.json {
				return printJSON(e)
			}
			printEntry(e, p)
			return nil
		case "cat":
			p, err := uni(arg(0, ""))
			if err != nil {
				return err
			}
			rc, _, err := c.Read(ctx, p, *offset, *length)
			if err != nil {
				return err
			}
			defer rc.Close()
			_, err = io.Copy(stdout, rc)
			return err
		case "get":
			if len(pos) < 1 || len(pos) > 2 {
				return usageErr("用法：get <路径> [本机路径]")
			}
			src, err := uni(pos[0])
			if err != nil {
				return err
			}
			l, err := localLoc(arg(1, "."))
			if err != nil {
				return err
			}
			return f.transfer(false, loc{path: src}, l, *force)
		case "put":
			if len(pos) < 1 || len(pos) > 2 {
				return usageErr("用法：put <本机路径> [路径]")
			}
			src, err := localLoc(pos[0])
			if err != nil {
				return err
			}
			dst, err := uni(arg(1, "/"))
			if err != nil {
				return err
			}
			return f.transfer(false, src, loc{path: dst}, *force)
		case "cp", "mv":
			if len(pos) != 2 {
				return usageErr("用法：%s <源> <目标>", name)
			}
			src, err := parseLoc(pos[0])
			if err != nil {
				return err
			}
			dst, err := parseLoc(pos[1])
			if err != nil {
				return err
			}
			return f.transfer(name == "mv", src, dst, *force)
		case "rm":
			if len(pos) == 0 {
				return usageErr("用法：rm <路径>…")
			}
			if *permanent {
				if err := confirm(fmt.Sprintf("永久删除 %s？删除后无法恢复", strings.Join(pos, "、")), *yes); err != nil {
					return err
				}
			}
			for _, a := range pos {
				p, err := uni(a)
				if err != nil {
					return err
				}
				if err := c.Delete(ctx, p, *permanent); err != nil {
					return fmt.Errorf("%s：%w", p, err)
				}
			}
			return nil
		case "mkdir":
			if len(pos) == 0 {
				return usageErr("用法：mkdir <路径>…")
			}
			for _, a := range pos {
				p, err := uni(a)
				if err != nil {
					return err
				}
				if _, err := c.Mkdir(ctx, p); err != nil {
					return fmt.Errorf("%s：%w", p, err)
				}
			}
			return nil
		case "find":
			p, err := uni(arg(0, "/"))
			if err != nil {
				return err
			}
			q := url.Values{"path": {p}}
			set := func(k, v string) {
				if v != "" {
					q.Set(k, v)
				}
			}
			set("name", *nameQ)
			set("regex", *regex)
			set("type", *typ)
			for k, v := range map[string]string{"min_size": *minSize, "max_size": *maxSize} {
				if v != "" {
					n, err := parseSize(v)
					if err != nil {
						return err
					}
					q.Set(k, strconv.FormatInt(n, 10))
				}
			}
			for k, v := range map[string]string{"modified_after": *after, "modified_before": *before} {
				t, err := parseWhen(v)
				if err != nil {
					return err
				}
				if t != nil {
					q.Set(k, t.UTC().Format(time.RFC3339))
				}
			}
			if *depth > 0 {
				q.Set("max_depth", strconv.Itoa(*depth))
			}
			return f.find(q, *limit)
		case "link":
			p, err := uni(arg(0, ""))
			if err != nil {
				return err
			}
			d, err := parseDuration(*expires)
			if err != nil {
				return err
			}
			var out vfs.Link
			if err := c.Call(ctx, http.MethodPost, "/fs/link", nil, map[string]any{"path": p, "expires_seconds": int64(d / time.Second), "download": *download}, &out); err != nil {
				return err
			}
			if f.json {
				return printJSON(out)
			}
			fmt.Fprintln(stdout, out.URL)
			if !out.Expires.IsZero() {
				fmt.Fprintln(stderr, "有效期至", tui.Time(out.Expires))
			}
			if len(out.Header) > 0 {
				fmt.Fprintln(stderr, "下载时需要带请求头：")
				for k, v := range out.Header {
					fmt.Fprintf(stderr, "  %s: %s\n", k, strings.Join(v, ", "))
				}
			}
			return nil
		case "share":
			return f.share(pos, *expires, *password, *storage)
		case "quota":
			p, err := uni(arg(0, ""))
			if err != nil {
				return err
			}
			var q vfs.Quota
			if err := c.Call(ctx, http.MethodGet, "/quota", url.Values{"path": {p}}, nil, &q); err != nil {
				return err
			}
			if f.json {
				return printJSON(q)
			}
			fmt.Fprintf(stdout, "总量 %s  已用 %s  可用 %s\n", tui.Size(q.Total), tui.Size(q.Used), tui.Size(q.Free))
			return nil
		}
		return usageErr("未知命令 %s", name)
	}()
	return runCmd(err)
}

type fileCmd struct {
	c        *daemonClient
	ctx      context.Context
	json     bool
	noWait   bool
	conflict string
}

func printEntry(e *engine.Entry, p string) {
	typ := "文件"
	if e.IsDir {
		typ = "目录"
	}
	rows := [][]string{{"路径", p}, {"类型", typ}, {"大小", fmt.Sprintf("%s (%d)", tui.Size(e.Size), e.Size)}, {"修改时间", tui.Time(e.ModTime)}}
	if e.MIME != "" {
		rows = append(rows, []string{"MIME", e.MIME})
	}
	for k, v := range e.Hashes {
		rows = append(rows, []string{k, v})
	}
	fmt.Fprint(stdout, tui.Table(rows, 0))
}

func (f *fileCmd) ls(p string, long bool, limit int) error {
	list, truncated, err := f.c.ListAll(f.ctx, p, limit)
	if err != nil {
		return err
	}
	if f.json {
		return printJSON(map[string]any{"items": list, "truncated": truncated})
	}
	if long {
		rows := make([][]string, 0, len(list))
		for _, e := range list {
			size := tui.Size(e.Size)
			n := e.Name
			if e.IsDir {
				size, n = "-", n+"/"
			}
			extra := e.Driver
			if e.Status != "" && e.Status != "ok" {
				extra += " " + e.Status
			}
			rows = append(rows, []string{size, tui.Time(e.ModTime), n, extra})
		}
		fmt.Fprint(stdout, tui.Table(rows, 0))
	} else {
		for _, e := range list {
			n := tui.Sanitize(e.Name)
			if e.IsDir {
				n += "/"
			}
			fmt.Fprintln(stdout, n)
		}
	}
	if truncated {
		fmt.Fprintf(stderr, "只列出了前 %d 项\n", len(list))
	}
	return nil
}

func (f *fileCmd) tree(p string, depth, limit int) error {
	q := url.Values{"path": {p}}
	if depth > 0 {
		q.Set("depth", strconv.Itoa(depth))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var pg cliclient.Page[engine.Entry]
	if err := f.c.Call(f.ctx, http.MethodGet, "/fs/tree", q, nil, &pg); err != nil {
		return err
	}
	if f.json {
		return printJSON(pg.Items)
	}
	printTree(p, pg.Items)
	return nil
}

// printTree 按路径深度优先缩进显示。接口返回的顺序是逐层的，而且不含起点下一级之外的祖先
// （例如从根目录看时不含存储本身），所以先按路径排序，缺失的祖先目录补一行。
func printTree(p string, items []engine.Entry) {
	base := strings.TrimRight(p, "/")
	sort.SliceStable(items, func(i, j int) bool {
		return lessPath(items[i].Path, items[j].Path)
	})
	printed := map[string]bool{}
	for _, e := range items {
		rel := strings.Trim(strings.TrimPrefix(e.Path, base), "/")
		segs := strings.Split(rel, "/")
		for i := 0; i < len(segs)-1; i++ {
			anc := strings.Join(segs[:i+1], "/")
			if !printed[anc] {
				printed[anc] = true
				fmt.Fprintln(stdout, strings.Repeat("  ", i)+tui.Sanitize(segs[i])+"/")
			}
		}
		n := tui.Sanitize(e.Name)
		if e.IsDir {
			if printed[rel] {
				continue
			}
			printed[rel] = true
			n += "/"
		} else {
			n += "  " + tui.Size(e.Size)
		}
		fmt.Fprintln(stdout, strings.Repeat("  ", len(segs)-1)+n)
	}
}

// lessPath 逐段比较路径，保证目录紧跟在其子项之前。
func lessPath(a, b string) bool {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] != bs[i] {
			return as[i] < bs[i]
		}
	}
	return len(as) < len(bs)
}

func (f *fileCmd) find(q url.Values, limit int) error {
	var all []engine.Entry
	for {
		if limit > 0 {
			q.Set("limit", strconv.Itoa(min(limit-len(all), 1000)))
		}
		var pg cliclient.Page[engine.Entry]
		if err := f.c.Call(f.ctx, http.MethodGet, "/fs/find", q, nil, &pg); err != nil {
			return err
		}
		all = append(all, pg.Items...)
		if !f.json {
			for _, e := range pg.Items {
				fmt.Fprintln(stdout, tui.Sanitize(e.Path))
			}
		}
		if pg.NextCursor == "" || (limit > 0 && len(all) >= limit) {
			break
		}
		q.Set("cursor", pg.NextCursor)
	}
	if f.json {
		return printJSON(all)
	}
	return nil
}

func (f *fileCmd) share(pos []string, expires, password, storage string) error {
	c, ctx := f.c, f.ctx
	if len(pos) > 0 && pos[0] == "list" {
		q := url.Values{}
		if storage != "" {
			q.Set("storage", storage)
		}
		var pg struct {
			Items []map[string]any `json:"items"`
			// Errors 是不带 --storage 时某些存储列不出来的说明（其他存储照常列出）
			Errors []struct {
				Storage string `json:"storage"`
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := c.Call(ctx, http.MethodGet, "/shares", q, nil, &pg); err != nil {
			return err
		}
		for _, e := range pg.Errors {
			fmt.Fprintf(stderr, "存储 %s 的分享列不出来：%s\n", e.Storage, e.Message)
		}
		if f.json {
			if pg.Items == nil {
				pg.Items = []map[string]any{}
			}
			return printJSON(pg.Items)
		}
		rows := [][]string{{"ID", "存储", "地址", "提取码", "路径"}}
		for _, s := range pg.Items {
			rows = append(rows, []string{fmt.Sprint(s["id"]), fmt.Sprint(s["storage"]), fmt.Sprint(s["url"]), fmt.Sprint(s["password"]), fmt.Sprint(s["paths"])})
		}
		fmt.Fprint(stdout, tui.Table(rows, 0))
		return nil
	}
	if len(pos) > 0 && pos[0] == "cancel" {
		if len(pos) != 2 || storage == "" {
			return usageErr("用法：share cancel <ID> --storage 名称")
		}
		return c.Call(ctx, http.MethodDelete, "/shares/"+url.PathEscape(pos[1]), url.Values{"storage": {storage}}, nil, nil)
	}
	if len(pos) == 0 {
		return usageErr("用法：share <路径>…")
	}
	d, err := parseDuration(expires)
	if err != nil {
		return err
	}
	var out map[string]any
	if err := c.Call(ctx, http.MethodPost, "/shares", nil, map[string]any{"paths": pos, "expires_seconds": int64(d / time.Second), "password": password}, &out); err != nil {
		return err
	}
	if f.json {
		return printJSON(out)
	}
	fmt.Fprintln(stdout, out["url"])
	if pw, _ := out["password"].(string); pw != "" {
		fmt.Fprintln(stdout, "提取码：", pw)
	}
	return nil
}

// transfer 在任意两处之间复制 / 移动（spec §5 cp/mv/get/put）。
func (f *fileCmd) transfer(move bool, src, dst loc, force bool) error {
	c, ctx := f.c, f.ctx
	conflict := f.conflict
	switch {
	case src.local && dst.local:
		return usageErr("源和目标都是本机路径，请直接用系统命令")
	case !src.local && !dst.local:
		// 存储之间：目标是已存在的目录（或以 / 结尾）时放进去
		target := dst.path
		if strings.HasSuffix(target, "/") && target != "/" {
			target = uniJoin(target, uniBase(src.path))
		} else if e, err := c.Stat(ctx, target); err == nil && e.IsDir {
			target = uniJoin(target, uniBase(src.path))
		}
		res, err := c.MoveCopy(ctx, move, src.path, target, conflict)
		if err != nil {
			return err
		}
		if res.Task != nil {
			return f.followTask(res.Task)
		}
		if f.json {
			return printJSON(res.Entry)
		}
		return nil
	case src.local:
		// 本机 → 存储
		if src.path == "-" {
			target := dst.path
			e, err := c.Write(ctx, target, stdin, cliclient.WriteOptions{Size: -1, Conflict: conflict})
			if err != nil {
				return err
			}
			if f.json {
				return printJSON(e)
			}
			return nil
		}
		fi, err := os.Stat(src.path)
		if err != nil {
			return err
		}
		target := dst.path
		if strings.HasSuffix(target, "/") || target == "/" {
			target = uniJoin(target, filepath.Base(src.path))
		} else if e, err := c.Stat(ctx, target); err == nil && e.IsDir {
			target = uniJoin(target, filepath.Base(src.path))
		}
		if fi.IsDir() || move {
			spec := engine.TaskSpec{Kind: "upload", Src: src.path, Dst: target, Conflict: engine.Conflict(conflict), DeleteSource: move}
			t, err := c.CreateTask(ctx, spec)
			if err != nil {
				return err
			}
			return f.followTask(t)
		}
		fh, err := os.Open(src.path)
		if err != nil {
			return err
		}
		defer fh.Close()
		r := io.Reader(fh)
		if interactive() && !f.json && fi.Size() > 8<<20 {
			r = &progressReader{r: fh, total: fi.Size(), name: filepath.Base(src.path)}
			defer fmt.Fprintln(stderr)
		}
		e, err := c.Write(ctx, target, r, cliclient.WriteOptions{Size: fi.Size(), Conflict: conflict, ModTime: fi.ModTime()})
		if err != nil {
			return err
		}
		if f.json {
			return printJSON(e)
		}
		return nil
	default:
		// 存储 → 本机
		e, err := c.Stat(ctx, src.path)
		if err != nil {
			return err
		}
		target := dst.path
		if fi, err := os.Stat(target); err == nil && fi.IsDir() {
			target = filepath.Join(target, uniBase(src.path))
		}
		if e.IsDir || move {
			if conflict == "" && force {
				conflict = string(engine.ConflictOverwrite)
			}
			t, err := c.CreateTask(ctx, engine.TaskSpec{Kind: "download", Src: src.path, Dst: target, Conflict: engine.Conflict(conflict), DeleteSource: move})
			if err != nil {
				return err
			}
			return f.followTask(t)
		}
		n, err := tui.Download(ctx, c.Client, src.path, target, force)
		if err != nil {
			return err
		}
		if f.json {
			return printJSON(map[string]any{"path": target, "size": n})
		}
		return nil
	}
}

// followTask 输出任务编号，并（除非 --no-wait）等它结束，终端里显示进度。
func (f *fileCmd) followTask(t *engine.Task) error {
	if f.noWait {
		if f.json {
			return printJSON(t)
		}
		fmt.Fprintf(stdout, "已创建传输任务 %s（lemuni-drive task show %s 查看进度）\n", t.ID, t.ID)
		return nil
	}
	return waitTask(f.ctx, f.c, t, f.json)
}

// waitTask 等待任务结束；失败时返回错误。
func waitTask(ctx context.Context, c *daemonClient, t *engine.Task, asJSON bool) error {
	tty := interactive() && !asJSON
	cur := t
	for !cliclient.TaskFinished(cur) {
		if tty {
			fmt.Fprintf(stderr, "\r\x1b[K%s", tui.Truncate(tui.TaskLine(cur), 100))
		}
		nt, err := c.WaitTask(ctx, cur.ID, 2)
		if err != nil {
			return err
		}
		cur = nt
	}
	if tty {
		fmt.Fprint(stderr, "\r\x1b[K")
	}
	if asJSON {
		if err := printJSON(cur); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(stdout, tui.TaskLine(cur))
		for _, fl := range cur.Failures {
			fmt.Fprintf(stderr, "  失败：%s：%s\n", tui.Sanitize(fl.Path), tui.Sanitize(fl.Error))
		}
	}
	switch cur.State {
	case "done":
		if cur.FilesFail > 0 {
			return fmt.Errorf("有 %d 个文件失败", cur.FilesFail)
		}
		return nil
	case "canceled":
		return errors.New("任务已取消")
	}
	msg := cur.Error
	if msg == "" {
		msg = "任务失败"
	}
	return errors.New(msg)
}

// progressReader 在标准错误上显示上传进度。
type progressReader struct {
	r     io.Reader
	total int64
	done  int64
	last  time.Time
	name  string
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if time.Since(p.last) > 200*time.Millisecond || err != nil {
		p.last = time.Now()
		pct := int64(100)
		if p.total > 0 {
			pct = p.done * 100 / p.total
		}
		fmt.Fprintf(stderr, "\r\x1b[K%s  %s / %s  %d%%", tui.Truncate(p.name, 40), tui.Size(p.done), tui.Size(p.total), pct)
	}
	return n, err
}
