package onedrive

// 缩略图：Graph 的 GET <条目>/thumbnails?select=c<宽>x<高>（自定义规格，按比例缩放不裁剪），
// 返回 value[0].c<宽>x<高>.url；不支持自定义规格时退回不带 select 的请求，取 large / medium / small。
// 缩略图地址是预授权的临时地址（不需要令牌，不带 Authorization）。不做在线播放（OneDrive 不提供转码 HLS 接口）。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var _ vfs.Thumbnailer = (*Storage)(nil)

func (s *Storage) Thumbnail(ctx context.Context, p string, size int) (vfs.Link, error) {
	if p == "/" {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrIsDir, "是目录")
	}
	size = min(max(size, 32), 2048)
	custom := fmt.Sprintf("c%dx%d", size, size)
	var r struct {
		Value []map[string]any `json:"value"`
	}
	err := s.jsonCall(ctx, "thumbnail", p, http.MethodGet, s.sub(p, "thumbnails")+"?select="+url.QueryEscape(custom), nil, &r)
	if err != nil && !errors.Is(err, vfs.ErrNotExist) && !errors.Is(err, vfs.ErrAuthExpired) && !errors.Is(err, vfs.ErrRateLimited) {
		// 有的驱动器（如部分 SharePoint 文档库）不接受自定义规格：退回标准规格
		r.Value = nil
		err = s.jsonCall(ctx, "thumbnail", p, http.MethodGet, s.sub(p, "thumbnails"), nil, &r)
	}
	if err != nil {
		return vfs.Link{}, err
	}
	if len(r.Value) == 0 {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrNotSupported, "没有缩略图")
	}
	order := []string{custom, "large", "medium", "small"}
	if size <= 176 {
		order = []string{custom, "medium", "large", "small"}
	}
	for _, k := range order {
		m, _ := r.Value[0][k].(map[string]any)
		u, _ := m["url"].(string)
		if strings.HasPrefix(u, "https://") || (strings.HasPrefix(u, "http://") && s.trustedURL(u)) {
			return vfs.Link{URL: u, Expires: s.now().Add(30 * time.Minute)}, nil
		}
	}
	return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrNotSupported, "没有缩略图")
}
