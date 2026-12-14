package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// ---------- 访问链接（docs/spec.md §8.5） ----------

// 导出访问链接的响应头。
const (
	HeaderExportTruncated = "X-Lemuni-Truncated"
	HeaderExportCount     = "X-Lemuni-Count"
)

// PublicLinkInfoView 是 POST /fs/public-link/info 的返回：public 为 null 表示判断不了；max_expires_seconds 为 0 表示不限。
type PublicLinkInfoView struct {
	vfs.PublicLinkInfo
	MaxExpiresSeconds int64 `json:"max_expires_seconds"`
}

// NewPublicLinkInfoView 把驱动的信息换成接口返回（MCP 也用）。
func NewPublicLinkInfoView(info vfs.PublicLinkInfo) PublicLinkInfoView {
	if info.Domains == nil {
		info.Domains = []vfs.LinkDomain{}
	}
	return PublicLinkInfoView{PublicLinkInfo: info, MaxExpiresSeconds: int64(info.MaxExpires / time.Second)}
}

// PublicLinkView 是 POST /fs/public-link 的返回：expires 只在带签名时有；public 为这次顺带判断的结果（null 表示判断不了）。
type PublicLinkView struct {
	URL     string     `json:"url"`
	Domain  string     `json:"domain"`
	Signed  bool       `json:"signed"`
	Expires *time.Time `json:"expires,omitempty"`
	Public  *bool      `json:"public"`
}

// NewPublicLinkView 把引擎结果换成接口返回（MCP 也用）。
func NewPublicLinkView(r engine.PublicLinkResult) PublicLinkView {
	v := PublicLinkView{URL: r.URL, Domain: r.Domain, Signed: r.Signed, Public: r.Public}
	if !r.Expires.IsZero() {
		t := r.Expires
		v.Expires = &t
	}
	return v
}

// PublicLinkRequest 是生成 / 导出访问链接的公共参数。
type PublicLinkRequest struct {
	Path           string `json:"path"`
	Domain         string `json:"domain"`
	Signed         bool   `json:"signed"`
	ExpiresSeconds int64  `json:"expires_seconds"`
	Download       bool   `json:"download"`
	Filename       string `json:"filename"`
}

// Options 换成驱动选项并做基本校验。
func (in PublicLinkRequest) Options() (vfs.PublicLinkOptions, error) {
	if in.ExpiresSeconds < 0 {
		return vfs.PublicLinkOptions{}, apierr.BadRequest("expires_seconds 不能为负数")
	}
	if in.Signed && in.ExpiresSeconds == 0 {
		return vfs.PublicLinkOptions{}, apierr.BadRequest("带签名的地址需要 expires_seconds")
	}
	return vfs.PublicLinkOptions{Domain: in.Domain, Signed: in.Signed, Expires: time.Duration(in.ExpiresSeconds) * time.Second,
		Download: in.Download, Filename: in.Filename}, nil
}

// hPublicLinkInfo：POST /fs/public-link/info {path} → PublicLinkInfoView。需要 read。
func (s *Server) hPublicLinkInfo(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	info, err := s.eng.PublicLinkInfo(r.Context(), principal(r), in.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, NewPublicLinkInfoView(info))
}

// hPublicLink：POST /fs/public-link → PublicLinkView。需要 write，记审计 link.public。
func (s *Server) hPublicLink(w http.ResponseWriter, r *http.Request) {
	var in PublicLinkRequest
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	opt, err := in.Options()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.eng.PublicLink(r.Context(), principal(r), in.Path, opt)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, NewPublicLinkView(res))
}

// hPublicLinkExport：POST /fs/public-link/export → 流式文本（txt 每行一个地址；csv 带 BOM 与表头）。
// 超过 limit 时 X-Lemuni-Truncated: true；X-Lemuni-Count 为导出的地址数。需要 write，记审计 link.public_export。
func (s *Server) hPublicLinkExport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PublicLinkRequest
		Format    string `json:"format"`
		Recursive *bool  `json:"recursive"`
		Limit     int    `json:"limit"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	opt, err := in.Options()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Filename != "" {
		s.fail(w, r, apierr.BadRequest("导出时不能指定 filename（每个文件用自己的名字）"))
		return
	}
	if in.Format == "" {
		in.Format = engine.ExportTXT
	}
	if in.Format != engine.ExportTXT && in.Format != engine.ExportCSV {
		s.fail(w, r, apierr.BadRequest("format 只能是 txt 或 csv"))
		return
	}
	if in.Limit < 0 {
		s.fail(w, r, apierr.BadRequest("limit 不能为负数"))
		return
	}
	if in.Limit == 0 || in.Limit > engine.MaxPublicLinkExport {
		in.Limit = engine.MaxPublicLinkExport
	}
	recursive := in.Recursive == nil || *in.Recursive
	name := vfs.Base(in.Path)
	if c, err := vfs.CleanPath(in.Path); err == nil {
		name = vfs.Base(c)
	}
	if name == "" || name == "/" {
		name = "links"
	}
	started := false
	exp := engine.PublicLinkExport{Link: opt, Format: in.Format, Recursive: recursive, Limit: in.Limit,
		Ready: func(count int, truncated bool) {
			started = true
			h := w.Header()
			if in.Format == engine.ExportCSV {
				h.Set("Content-Type", "text/csv; charset=utf-8")
			} else {
				h.Set("Content-Type", "text/plain; charset=utf-8")
			}
			h.Set("Content-Disposition", contentDisposition("attachment", name+"-links."+in.Format))
			h.Set("Cache-Control", "no-store")
			h.Set(HeaderExportCount, strconv.Itoa(count))
			if truncated {
				h.Set(HeaderExportTruncated, "true")
			}
			w.WriteHeader(http.StatusOK)
		}}
	if _, err := s.eng.ExportPublicLinks(r.Context(), principal(r), in.Path, exp, w); err != nil {
		if !started {
			s.fail(w, r, err)
			return
		}
		// 已经开始写了，只能中断（客户端会收到不完整的内容）
		s.log.Warn("导出访问链接中途失败", "err", errString(err))
		panic(http.ErrAbortHandler)
	}
}
