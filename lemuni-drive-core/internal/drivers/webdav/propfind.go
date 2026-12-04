package webdav

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const propfindBody = `<?xml version="1.0" encoding="utf-8"?>` +
	`<D:propfind xmlns:D="DAV:"><D:prop>` +
	`<D:resourcetype/><D:getcontentlength/><D:getlastmodified/><D:getetag/><D:getcontenttype/>` +
	`</D:prop></D:propfind>`

const quotaBody = `<?xml version="1.0" encoding="utf-8"?>` +
	`<D:propfind xmlns:D="DAV:"><D:prop>` +
	`<D:resourcetype/><D:quota-available-bytes/><D:quota-used-bytes/>` +
	`</D:prop></D:propfind>`

// maxPropfindBytes 限制单次 PROPFIND 响应大小，防止异常服务端撑爆内存。
const maxPropfindBytes = 512 << 20

type multistatus struct {
	Responses []davResponse `xml:"DAV: response"`
}

type davResponse struct {
	Href      []string   `xml:"DAV: href"`
	Propstats []propstat `xml:"DAV: propstat"`
	Status    string     `xml:"DAV: status"`
}

type propstat struct {
	Prop   davProp `xml:"DAV: prop"`
	Status string  `xml:"DAV: status"`
}

type davProp struct {
	ResourceType *struct {
		Collection *struct{} `xml:"DAV: collection"`
	} `xml:"DAV: resourcetype"`
	ContentLength string `xml:"DAV: getcontentlength"`
	LastModified  string `xml:"DAV: getlastmodified"`
	ETag          string `xml:"DAV: getetag"`
	ContentType   string `xml:"DAV: getcontenttype"`
	QuotaAvail    string `xml:"DAV: quota-available-bytes"`
	QuotaUsed     string `xml:"DAV: quota-used-bytes"`
}

// item 是解析后的一条 PROPFIND 结果。
type item struct {
	path  string // 规范路径；href 转换失败时为 ""
	href  string
	isDir bool
	size  int64
	mod   time.Time
	etag  string
	mime  string
	qa    int64
	qu    int64
}

// statusOK 判断 propstat 的状态行是否为 2xx（缺省视为成功）。
func statusOK(line string) bool {
	f := strings.Fields(line)
	if len(f) < 2 {
		return true
	}
	return strings.HasPrefix(f[1], "2")
}

func parseTime(v string) time.Time {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}
	}
	if t, err := http.ParseTime(v); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t
	}
	return time.Time{}
}

func parseInt(v string, def int64) int64 {
	if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
		return n
	}
	return def
}

func (s *Storage) parseMultistatus(r io.Reader) ([]item, error) {
	var ms multistatus
	dec := xml.NewDecoder(io.LimitReader(r, maxPropfindBytes))
	// 部分服务端声明 GBK 等编码；正文按 UTF-8 解析，其余编码原样透传。
	dec.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) { return input, nil }
	if err := dec.Decode(&ms); err != nil {
		return nil, err
	}
	out := make([]item, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		if len(r.Href) == 0 {
			continue
		}
		if r.Status != "" && !statusOK(r.Status) {
			continue
		}
		it := item{href: r.Href[0], size: -1, qa: -1, qu: -1}
		it.path = s.hrefPath(it.href)
		for _, ps := range r.Propstats {
			if !statusOK(ps.Status) {
				continue
			}
			p := ps.Prop
			if p.ResourceType != nil && p.ResourceType.Collection != nil {
				it.isDir = true
			}
			if p.ContentLength != "" {
				it.size = parseInt(p.ContentLength, -1)
			}
			if p.LastModified != "" {
				it.mod = parseTime(p.LastModified)
			}
			if p.ETag != "" {
				it.etag = strings.Trim(p.ETag, `"`)
			}
			if p.ContentType != "" {
				it.mime = p.ContentType
			}
			if p.QuotaAvail != "" {
				it.qa = parseInt(p.QuotaAvail, -1)
			}
			if p.QuotaUsed != "" {
				it.qu = parseInt(p.QuotaUsed, -1)
			}
		}
		// 有的服务端对目录不返回 resourcetype，只在 href 结尾加 /
		if !it.isDir && strings.HasSuffix(it.href, "/") && it.size <= 0 {
			it.isDir = true
		}
		out = append(out, it)
	}
	return out, nil
}

func (it item) entry(p string) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: it.isDir, ModTime: it.mod, MIME: it.mime}
	if it.isDir {
		e.MIME = ""
	} else {
		e.Size = it.size
	}
	if it.etag != "" {
		e.Extra = map[string]any{"etag": it.etag}
	}
	return e
}

// propfind 发送 PROPFIND，返回解析后的结果。
func (s *Storage) propfind(ctx context.Context, op, p string, depth string, dir bool, body string) ([]item, error) {
	hdr := http.Header{}
	hdr.Set("Depth", depth)
	hdr.Set("Content-Type", "application/xml; charset=utf-8")
	resp, err := s.do(ctx, "PROPFIND", s.urlFor(p, dir), hdr, func() (io.ReadCloser, int64, error) {
		return io.NopCloser(strings.NewReader(body)), int64(len(body)), nil
	}, true)
	if err != nil {
		return nil, netErr(op, p, err)
	}
	if resp.StatusCode != http.StatusMultiStatus {
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			drain(resp)
			return nil, vfs.Errorf(op, p, vfs.ErrUnavailable, "服务器不支持 PROPFIND（返回 %d），请检查地址是否为 WebDAV 地址", resp.StatusCode)
		}
		return nil, statusErr(op, p, resp)
	}
	defer drain(resp)
	items, err := s.parseMultistatus(resp.Body)
	if err != nil {
		return nil, &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "无法解析服务器返回的目录信息", Err: err}
	}
	return items, nil
}
