// Package web 提供嵌入的 Web 界面（lemuni-drive-web 的构建产物）与安全响应头（spec §10.4、§12.2）。
//
// 嵌入目录约定：lemuni-drive-web 执行 npm run build:embed 后把 dist 复制到本包的 dist/（只提交 dist/.gitkeep），
// CI 先构建前端再编译内核。dist 里没有 index.html 时（只编译内核的开发环境）返回一个占位页。
package web

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// AppCSP 是 Web 界面页面的内容安全策略：只允许同源脚本，无 unsafe-eval、无内联脚本。
// 样式允许内联（组件库运行时写 style 属性）；图片允许 data:（网盘扫码二维码）与 blob:（本地预览）；
// frame-src 'self' 给 PDF 预览（预览响应自带 sandbox，见 PreviewCSP）。
const AppCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; media-src 'self' blob:; connect-src 'self'; font-src 'self' data:; " +
	"worker-src 'self' blob:; frame-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// PreviewCSP 是以内联方式返回用户文件（预览）时的策略：sandbox 让文件处在不透明的源里，
// 不能执行脚本、不能读写本站 Cookie 与接口；只允许被本站页面嵌入（PDF 预览）。
const PreviewCSP = "sandbox; default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'self'"

// PDFPreviewCSP 是 PDF 预览的策略。浏览器的 PDF 阅读器在 sandbox 里无法工作，PDF 本身也不能在本站源里执行脚本，
// 因此只限制嵌入方与插件以外的一切加载。
const PDFPreviewCSP = "default-src 'none'; object-src 'self'; frame-ancestors 'self'"

// SetSecurityHeaders 写入通用安全响应头（spec §12.2）。https 为真时加 HSTS。
func SetSecurityHeaders(h http.Header, https bool) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), interest-cohort=()")
	h.Set("Content-Security-Policy", AppCSP)
	if https {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
}

// SetPreviewHeaders 把响应改成可被同源页面嵌入的隔离预览（覆盖 SetSecurityHeaders 里的 CSP 与 X-Frame-Options）。
func SetPreviewHeaders(h http.Header, contentType string) {
	if strings.HasPrefix(strings.ToLower(contentType), "application/pdf") {
		h.Set("Content-Security-Policy", PDFPreviewCSP)
	} else {
		h.Set("Content-Security-Policy", PreviewCSP)
	}
	h.Set("X-Frame-Options", "SAMEORIGIN")
}

// SafeInlineType 返回以内联方式预览时使用的 Content-Type：HTML、XHTML、XML 一律当纯文本返回，
// 永远不以文档方式在本站渲染（spec §12.2）。SVG 保留类型（<img> 里不执行脚本，直接打开时有 sandbox）。
func SafeInlineType(ct string) string {
	base := strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
	switch {
	case base == "":
		return "application/octet-stream"
	case base == "text/html", base == "application/xhtml+xml", base == "text/xml", base == "application/xml",
		strings.HasSuffix(base, "+xml") && base != "image/svg+xml", base == "text/javascript", base == "application/javascript",
		base == "text/css":
		return "text/plain; charset=utf-8"
	case strings.HasPrefix(base, "text/"):
		return base + "; charset=utf-8"
	}
	return base
}

// MIMEOf 按扩展名猜内容类型（不读文件内容，不嗅探）。
func MIMEOf(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".md", ".markdown", ".log", ".go", ".rs", ".py", ".ts", ".tsx", ".vue", ".sh", ".toml", ".yaml", ".yml", ".ini", ".conf", ".c", ".h", ".cpp", ".java", ".kt", ".swift", ".sql":
		return "text/plain; charset=utf-8"
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

// apiPrefixes 是不回退到单页应用的路径前缀。
var apiPrefixes = []string{"/api/", "/mcp", "/oauth", "/.well-known/", "/healthz"}

// IsAppPath 判断路径是否属于单页应用（非接口、非 MCP、非 OAuth）。
func IsAppPath(p string) bool {
	for _, pre := range apiPrefixes {
		if p == strings.TrimSuffix(pre, "/") || strings.HasPrefix(p, pre) {
			return false
		}
	}
	return true
}

// placeholder 是没有嵌入前端构建产物时的占位页（无脚本、无外部资源）。
const placeholder = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>LemuniDrive</title>` +
	`<style>body{font:15px/1.6 system-ui,sans-serif;max-width:560px;margin:15vh auto;padding:0 16px;color:#222}@media(prefers-color-scheme:dark){body{background:#111;color:#ddd}}code{font-size:13px}</style></head>` +
	`<body><h1>LemuniDrive</h1><p>此版本的程序没有包含 Web 界面。接口（/api/v1）与 MCP（/mcp）可以正常使用。</p>` +
	`<p>从源码构建时，请先在 lemuni-drive-web 目录执行 <code>npm run build:embed</code>，再编译内核。</p></body></html>`

// Handler 返回单页应用的静态文件处理器：真实文件按原样返回（assets/ 下的带哈希文件长期缓存），
// 其余 GET 路径回退到 index.html（前端路由）。只处理 GET / HEAD。
// 调用方负责安全响应头（SetSecurityHeaders）。
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	index, idxErr := fs.ReadFile(sub, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "不支持的请求方法", http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if p != "" && p != "index.html" && !hasHiddenSegment(p) {
			if st, err := fs.Stat(sub, p); err == nil && !st.IsDir() {
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				http.ServeFileFS(w, r, sub, p)
				return
			}
			// assets 下不存在的文件不回退到 index.html（避免把 HTML 当脚本返回）
			if strings.HasPrefix(p, "assets/") {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		if idxErr != nil {
			_, _ = w.Write([]byte(placeholder))
			return
		}
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(index)
	})
}

// HasUI 判断是否嵌入了前端构建产物。
func HasUI() bool {
	_, err := fs.Stat(distFS, "dist/index.html")
	return err == nil
}

func hasHiddenSegment(p string) bool {
	for _, s := range strings.Split(p, "/") {
		if strings.HasPrefix(s, ".") {
			return true
		}
	}
	return false
}
