package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

// 访问链接（docs/spec.md §8.5）：link info / create / export。「link <路径>」仍是内核自己用的短时直链（files.go）。

const linkHelp = `访问链接（对象存储：交给别人用的地址，仿 COSBrowser）。

  lemuni-drive link info <路径> [--json]
        是否公共读、可选的访问域名、签名有效期上限
  lemuni-drive link create <路径> [--domain 主机] [--signed] [--expires 40m|2h|7d] [--download] [--json]
        生成访问地址：默认不带签名（永久，只有公共读的文件别人才打得开）；--signed 生成限时的签名地址（默认 1 小时）
  lemuni-drive link export <目录> [--domain 主机] [--signed] [--expires …] [--download] [--csv] [--no-recursive]
                           [--limit N] [-o 文件]
        导出目录里全部文件的地址（默认包括子文件夹，最多 100000 个）；不给 -o 时写到标准输出

内核自己下载用的短时直链仍是：lemuni-drive link <路径> [--expires 1h] [--download]
`

// defaultSignedExpiry 是 --signed 没给 --expires 时的有效期（与界面默认一致）。
const defaultSignedExpiry = time.Hour

func isPublicLinkSub(args []string) bool {
	return len(args) > 0 && (args[0] == "info" || args[0] == "create" || args[0] == "export")
}

func cmdPublicLink(args []string) int {
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet("link "+sub, flag.ContinueOnError)
	data := dataFlag(fs)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	domain := fs.String("domain", "", "访问域名（link info 列出的主机；默认为默认域名）")
	signed := fs.Bool("signed", false, "生成带签名的限时地址")
	expires := fs.String("expires", "", "签名地址的有效期，如 40m、2h、7d（默认 1h）")
	download := fs.Bool("download", false, "签名地址让浏览器按附件下载")
	asCSV := fs.Bool("csv", false, "export：导出 CSV（path,name,size,url,expires）")
	noRec := fs.Bool("no-recursive", false, "export：不包括子文件夹")
	limit := fs.Int("limit", 0, "export：最多导出多少个文件（默认与最大 100000）")
	output := fs.String("o", "", "export：写到这个本机文件")
	help := fs.Bool("help", false, "帮助")
	pos, err := parseFlags(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, linkHelp)
		}
		return runCmd(err)
	}
	if *help {
		fmt.Fprint(stdout, linkHelp)
		return 0
	}
	if len(pos) != 1 {
		return runCmd(usageErr("用法：link %s <路径>（lemuni-drive link --help）", sub))
	}
	p, err := parseLoc(pos[0])
	if err != nil {
		return runCmd(err)
	}
	if p.local {
		return runCmd(usageErr("link %s 只接受统一路径（/<存储>/…）", sub))
	}
	d, err := parseDuration(*expires)
	if err != nil {
		return runCmd(err)
	}
	if d > 0 && !*signed {
		return runCmd(usageErr("--expires 只用于带签名的地址，请同时加 --signed"))
	}
	if *signed && d == 0 {
		d = defaultSignedExpiry
	}
	c, code := connect(*data)
	if code != 0 {
		return code
	}
	ctx, cancel := ctxTimeout(0)
	defer cancel()
	body := map[string]any{"path": p.path, "domain": *domain, "signed": *signed, "expires_seconds": int64(d / time.Second), "download": *download}

	err = func() error {
		switch sub {
		case "info":
			var info api.PublicLinkInfoView
			if err := c.Call(ctx, http.MethodPost, "/fs/public-link/info", nil, map[string]any{"path": p.path}, &info); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(info)
			}
			printPublicLinkInfo(info)
			return nil
		case "create":
			var out api.PublicLinkView
			if err := c.Call(ctx, http.MethodPost, "/fs/public-link", nil, body, &out); err != nil {
				return err
			}
			if *asJSON {
				return printJSON(out)
			}
			fmt.Fprintln(stdout, out.URL)
			if out.Expires != nil {
				fmt.Fprintln(stderr, "将于", tui.Time(*out.Expires), "过期")
			}
			if !out.Signed && out.Public != nil && !*out.Public {
				fmt.Fprintln(stderr, "注意：这个文件是私有读，不带签名的地址别人打不开（加 --signed 生成限时地址）")
			}
			return nil
		case "export":
			body["format"] = "txt"
			if *asCSV {
				body["format"] = "csv"
			}
			body["recursive"] = !*noRec
			if *limit < 0 {
				return usageErr("--limit 不能为负数")
			}
			if *limit > 0 {
				body["limit"] = *limit
			}
			return exportPublicLinks(ctx, c, body, *output, *asJSON)
		}
		return usageErr("未知命令 link %s", sub)
	}()
	return runCmd(err)
}

func printPublicLinkInfo(info api.PublicLinkInfoView) {
	perm := "权限未知"
	if info.Public != nil {
		perm = "私有读"
		if *info.Public {
			perm = "公共读"
		}
	}
	fmt.Fprintln(stdout, "权限：", perm)
	if info.MaxExpiresSeconds > 0 {
		fmt.Fprintln(stdout, "签名最长有效期：", (time.Duration(info.MaxExpiresSeconds) * time.Second).String())
	} else {
		fmt.Fprintln(stdout, "签名最长有效期：不限")
	}
	rows := [][]string{{"域名", "类别", "能否签名", "说明"}}
	for _, d := range info.Domains {
		host := d.Scheme + "://" + d.Host
		if d.Default {
			host += "（默认）"
		}
		sign := "否"
		if d.Signable {
			sign = "能"
		}
		rows = append(rows, []string{host, linkKindName(d.Kind), sign, d.Note})
	}
	fmt.Fprint(stdout, tui.Table(rows, 0))
	for _, w := range info.Warnings {
		fmt.Fprintln(stderr, "提示：", w)
	}
}

func linkKindName(k string) string {
	switch k {
	case "default":
		return "默认域名"
	case "accelerate":
		return "全球加速域名"
	case "custom_origin":
		return "自定义源站域名"
	case "website":
		return "静态网站域名"
	case "cdn":
		return "CDN 加速域名"
	case "manual":
		return "手填域名"
	}
	return k
}

// exportPublicLinks 流式下载导出结果到文件或标准输出。
func exportPublicLinks(ctx context.Context, c *daemonClient, body map[string]any, output string, asJSON bool) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	h := http.Header{"Content-Type": {"application/json"}}
	resp, err := c.Do(ctx, http.MethodPost, "/fs/public-link/export", nil, bytes.NewReader(b), h)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var w io.Writer = stdout
	var f *os.File
	if output != "" {
		f, err = os.Create(tui.ExpandHome(output))
		if err != nil {
			return err
		}
		w = f
	}
	_, err = io.Copy(w, resp.Body)
	if f != nil {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}
	if err != nil {
		return fmt.Errorf("导出中断：%w", err)
	}
	count := resp.Header.Get(api.HeaderExportCount)
	truncated := strings.EqualFold(resp.Header.Get(api.HeaderExportTruncated), "true")
	if asJSON {
		out := map[string]any{"count": count, "truncated": truncated}
		if output != "" {
			out["file"] = output
		}
		// 地址写到标准输出时 JSON 摘要写到标准错误，避免混在一起
		if output == "" {
			enc := json.NewEncoder(stderr)
			return enc.Encode(out)
		}
		return printJSON(out)
	}
	msg := "已导出 " + count + " 个地址"
	if output != "" {
		msg += "到 " + output
	}
	fmt.Fprintln(stderr, msg)
	if truncated {
		fmt.Fprintln(stderr, "文件太多，只导出了前", count, "个（--limit 最大 100000）")
	}
	return nil
}
