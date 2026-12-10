package dropbox

// 缩略图：/2/files/get_thumbnail_v2 是内容下载类接口，响应体就是图片。Dropbox 的内容下载类接口也接受 GET，
// 参数放在 arg 地址参数里（文档的「browser-based」用法），所以可以给出一个「地址 + Authorization 头」的 vfs.Link，
// 由内核直接取图片。令牌只放在发往 content.dropboxapi.com 的请求头里，Link 有效期按令牌的短时有效性设得很短。
// Dropbox 只为常见图片格式生成缩略图（jpg / jpeg / png / tiff / tif / gif / webp / ppm / bmp，20 MB 以内），其他类型返回 ErrNotSupported。
// 不做在线播放（Dropbox 不提供转码 HLS 接口）。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var _ vfs.Thumbnailer = (*Storage)(nil)

var thumbExts = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".tiff": true, ".tif": true, ".gif": true, ".webp": true, ".ppm": true, ".bmp": true}

// thumbSizes 是 Dropbox 支持的缩略图规格（长边从小到大）。
var thumbSizes = []struct {
	name string
	long int
}{{"w32h32", 32}, {"w64h64", 64}, {"w128h128", 128}, {"w256h256", 256}, {"w480h320", 480}, {"w640h480", 640},
	{"w960h640", 960}, {"w1024h768", 1024}, {"w2048h1536", 2048}}

const thumbMaxSource = 20 << 20

// thumbSizeFor 取长边不小于 size 的最小规格（都不够时取最大）。
func thumbSizeFor(size int) string {
	for _, t := range thumbSizes {
		if t.long >= size {
			return t.name
		}
	}
	return thumbSizes[len(thumbSizes)-1].name
}

func (s *Storage) Thumbnail(ctx context.Context, p string, size int) (vfs.Link, error) {
	if p == "/" {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrIsDir, "是目录")
	}
	ext := strings.ToLower(path.Ext(p))
	if !thumbExts[ext] {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrNotSupported, "没有缩略图")
	}
	e, err := s.Stat(ctx, p)
	if err != nil {
		return vfs.Link{}, err
	}
	if e.IsDir {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrIsDir, "是目录")
	}
	if e.Size > thumbMaxSource {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrNotSupported, "Dropbox 不为超过 20 MB 的图片生成缩略图")
	}
	format := "jpeg"
	if ext == ".png" || ext == ".gif" || ext == ".webp" {
		format = "png" // 可能有透明
	}
	arg, err := json.Marshal(map[string]any{
		"resource": map[string]any{".tag": "path", "path": s.dbxPath(p)},
		"format":   format, "size": thumbSizeFor(size), "mode": "bestfit",
	})
	if err != nil {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrInvalidPath, "请求无法编码")
	}
	tok, err := s.src.Token(ctx)
	if err != nil {
		return vfs.Link{}, err
	}
	u := s.ep.Content + "/2/files/get_thumbnail_v2?" + url.Values{"arg": {string(arg)}}.Encode()
	return vfs.Link{URL: u, Header: http.Header{"Authorization": {"Bearer " + tok}}, Expires: s.now().Add(5 * time.Minute)}, nil
}
