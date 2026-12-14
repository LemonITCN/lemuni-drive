package mcpserver

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 访问链接工具（docs/spec.md §8.5）：get_public_link_info、create_public_link、export_public_links。

const (
	mcpExportDefault = 1000
	mcpExportMax     = 10000
)

func publicLinkTools() []*tool {
	pDomain := str(d("访问域名（get_public_link_info 返回的 domains[].host；不传为默认域名）", "access domain (domains[].host from get_public_link_info; default domain when omitted)"))
	pSigned := boolean(d("生成带签名（限时）的地址；默认 false：不带签名的永久地址，只有公共读的文件别人才打得开", "create a signed, time-limited URL; default false: a permanent unsigned URL that only works for public-read files"))
	pExpires := integer(d("带签名时的有效期秒数（必填；不能超过 max_expires_seconds，0 表示不限）", "lifetime in seconds for signed URLs (required when signed; at most max_expires_seconds, 0 = no limit)"), 1, 0)
	pDownload := boolean(d("带签名时让浏览器按附件下载", "signed URLs only: make browsers download as an attachment"))
	return []*tool{
		{
			name: "get_public_link_info", title: "查看访问链接选项", readOnly: true,
			zh: "生成访问链接前查看对象存储文件（或目录所在存储桶）的信息：是否公共读（public 为 null 表示判断不了）、可选的访问域名" +
				"（默认、全球加速、自定义源站、静态网站、CDN、手填，signable 表示能否生成带签名的地址）、签名有效期上限 max_expires_seconds（0 不限）与提示。只有对象存储支持。",
			en: "Before creating an access link, show an object-storage file's (or its bucket's) info: whether it is public-read (public null = unknown), " +
				"the access domains (default, acceleration, custom origin, static website, CDN, manual; signable says whether signed URLs work there), " +
				"the signed-URL lifetime limit max_expires_seconds (0 = none) and warnings. Object storages only.",
			schema: obj(props{"path": pPath("文件或目录")}, "path"),
			run:    publicLinkInfoTool,
		},
		{
			name: "create_public_link", title: "生成访问链接", write: true,
			zh: "为对象存储里的文件生成交给别人用的访问地址（仿 COSBrowser）：公共读文件可以生成不带签名的永久地址并切换域名；任何文件都能生成带有效期的签名地址" +
				"（如只让别人看 40 分钟：signed=true、expires_seconds=2400）。返回 url、domain、signed、expires 与 public（这次判断的公共读状态）。" +
				"不带签名且 public=false 时别人打不开，请提醒用户。地址等同于文件的访问权，执行前请确认用户确实要公开它。",
			en: "Create a URL for others to access a file in object storage (like COSBrowser): public-read files can get a permanent unsigned URL on any bound domain; " +
				"any file can get a signed, time-limited URL (e.g. 40 minutes: signed=true, expires_seconds=2400). Returns url, domain, signed, expires and public. " +
				"An unsigned URL with public=false will not open for others; tell the user. The URL grants access to the file; confirm the user wants it shared.",
			schema: obj(props{
				"path":            pPath("文件"),
				"domain":          pDomain,
				"signed":          pSigned,
				"expires_seconds": pExpires,
				"download":        pDownload,
			}, "path"),
			run: createPublicLinkTool,
		},
		{
			name: "export_public_links", title: "导出访问链接", write: true,
			zh: "导出目录里全部文件的访问地址（默认包括子目录），直接返回文本：txt 每行一个地址；csv 表头 path,name,size,url,expires。" +
				"limit 默认 1000、最多 10000，超过时 truncated=true（更多请让用户在界面或命令行导出，最多 10 万个）。参数同 create_public_link。",
			en: "Export the access URLs of every file under a directory (recursive by default) and return the text: txt has one URL per line; csv has the header path,name,size,url,expires. " +
				"limit defaults to 1000, max 10000; truncated=true when there are more (ask the user to export from the app or CLI, up to 100k). Same options as create_public_link.",
			schema: obj(props{
				"path":            pPath("目录"),
				"domain":          pDomain,
				"signed":          pSigned,
				"expires_seconds": pExpires,
				"download":        pDownload,
				"format":          enum(d("格式（默认 txt）", "format (default txt)"), engine.ExportTXT, engine.ExportCSV),
				"recursive":       boolean(d("包括子目录（默认 true）", "include subdirectories (default true)")),
				"limit":           integer(d("最多导出多少个文件（默认 1000，最多 10000）", "max files to export (default 1000, max 10000)"), 1, mcpExportMax),
			}, "path"),
			run: exportPublicLinksTool,
		},
	}
}

func publicLinkInfoTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	info, err := c.cfg.Engine.PublicLinkInfo(c.ctx, c.p, in.Path)
	if err != nil {
		return nil, err
	}
	return ok(api.NewPublicLinkInfoView(info))
}

type publicLinkArgs struct {
	Path           string `json:"path"`
	Domain         string `json:"domain"`
	Signed         bool   `json:"signed"`
	ExpiresSeconds int64  `json:"expires_seconds"`
	Download       bool   `json:"download"`
}

func (in publicLinkArgs) options() (vfs.PublicLinkOptions, error) {
	if in.ExpiresSeconds < 0 {
		return vfs.PublicLinkOptions{}, apierr.BadRequest("expires_seconds 不能为负数")
	}
	if in.Signed && in.ExpiresSeconds == 0 {
		return vfs.PublicLinkOptions{}, apierr.BadRequest("signed=true 时需要 expires_seconds")
	}
	return vfs.PublicLinkOptions{Domain: in.Domain, Signed: in.Signed, Expires: time.Duration(in.ExpiresSeconds) * time.Second, Download: in.Download}, nil
}

func createPublicLinkTool(c *call, args json.RawMessage) (*result, error) {
	var in publicLinkArgs
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	opt, err := in.options()
	if err != nil {
		return nil, err
	}
	res, err := c.cfg.Engine.PublicLink(c.ctx, c.p, in.Path, opt)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"path": in.Path, "link": api.NewPublicLinkView(res)})
}

func exportPublicLinksTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		publicLinkArgs
		Format    string `json:"format"`
		Recursive *bool  `json:"recursive"`
		Limit     int    `json:"limit"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	opt, err := in.options()
	if err != nil {
		return nil, err
	}
	if in.Format == "" {
		in.Format = engine.ExportTXT
	}
	if in.Format != engine.ExportTXT && in.Format != engine.ExportCSV {
		return nil, apierr.BadRequest("format 只能是 txt 或 csv")
	}
	limit := clampLimit(in.Limit, mcpExportDefault, mcpExportMax)
	var buf bytes.Buffer
	res, err := c.cfg.Engine.ExportPublicLinks(c.ctx, c.p, in.Path, engine.PublicLinkExport{Link: opt, Format: in.Format,
		Recursive: in.Recursive == nil || *in.Recursive, Limit: limit}, &buf)
	if err != nil {
		return nil, err
	}
	return ok(map[string]any{"path": in.Path, "format": in.Format, "count": res.Count, "truncated": res.Truncated, "text": strings.TrimPrefix(buf.String(), "\uFEFF")})
}
