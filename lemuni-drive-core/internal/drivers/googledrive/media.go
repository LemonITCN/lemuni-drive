package googledrive

// 缩略图：files.get 取 hasThumbnail / thumbnailLink。thumbnailLink 形如 https://lh3.googleusercontent.com/…=s220，
// 末尾的 =s<像素> 是长边规格，换成需要的大小即可。地址是短时有效的，私有文件要带 Bearer 令牌访问；
// 令牌只发给 Google 自己的图片域名（*.googleusercontent.com），别的地址不带。不做在线播放。

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var _ vfs.Thumbnailer = (*Storage)(nil)

// thumbSizeRe 匹配 thumbnailLink 末尾的规格参数（=s220，偶尔带 -c 等后缀）。
var thumbSizeRe = regexp.MustCompile(`=s\d+(-[a-z0-9-]+)?$`)

func (s *Storage) Thumbnail(ctx context.Context, p string, size int) (vfs.Link, error) {
	var out vfs.Link
	err := s.withFile(ctx, "thumbnail", p, func(f *gfile) error {
		if f.isDir() {
			return vfs.Errorf("thumbnail", p, vfs.ErrIsDir, "是目录")
		}
		var r struct {
			HasThumbnail  bool   `json:"hasThumbnail"`
			ThumbnailLink string `json:"thumbnailLink"`
		}
		u := s.apiURL(s.ep.API, "/files/"+url.PathEscape(f.ID), url.Values{"fields": {"hasThumbnail,thumbnailLink"}})
		if err := s.jsonCall(ctx, "thumbnail", p, http.MethodGet, u, nil, &r); err != nil {
			return err
		}
		link := r.ThumbnailLink
		if !strings.HasPrefix(link, "https://") && !(strings.HasPrefix(link, "http://") && s.trustedURL(link)) {
			return vfs.Errorf("thumbnail", p, vfs.ErrNotSupported, "没有缩略图")
		}
		size = min(max(size, 32), 1600)
		if thumbSizeRe.MatchString(link) {
			link = thumbSizeRe.ReplaceAllString(link, fmt.Sprintf("=s%d", size))
		}
		h := http.Header{}
		if s.googleImageHost(link) {
			tok, err := s.src.Token(ctx)
			if err != nil {
				return err
			}
			h.Set("Authorization", "Bearer "+tok)
		}
		// 地址与令牌都是短时有效的，取到马上用
		out = vfs.Link{URL: link, Header: h, Expires: s.now().Add(5 * time.Minute)}
		return nil
	})
	return out, err
}

// googleImageHost 判断地址是不是 Google 的图片域名（测试里是本地模拟服务器）。
func (s *Storage) googleImageHost(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if u.Scheme == "https" && (h == "googleusercontent.com" || strings.HasSuffix(h, ".googleusercontent.com")) {
		return true
	}
	api, err := url.Parse(s.ep.API)
	return err == nil && u.Scheme == "http" && api.Scheme == "http" && u.Host == api.Host
}
