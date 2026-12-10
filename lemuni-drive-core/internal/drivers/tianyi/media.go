package tianyi

// 缩略图：网页端列表接口带 iconOption=5 时，图片与视频条目返回 icon.smallUrl / mediumUrl / largeUrl / max600
// （不同规格的缩略图 / 视频封面），列目录时记进条目的私有寻址信息。
//
// 在线播放没有实现：网页端的 getNewVlcVideoPlayUrl 只返回一个「normal」地址，查不实它是 HLS 转码流还是原文件直链、
// 也查不实各个参数的取值，按约定不瞎写；视频照样可以由内核按区段读原文件播放。

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var _ netdisk.ThumbBackend = (*backend)(nil)

// cookieDomain 是天翼云盘自己的域名：只有这些地址才带账号 Cookie。
const cookieDomain = "189.cn"

func (b *backend) Thumbnail(ctx context.Context, it netdisk.Item, size int) (vfs.Link, error) {
	order := []string{"icon_medium", "icon_600", "icon_large", "icon_small"}
	if size > 600 {
		order = []string{"icon_large", "icon_600", "icon_medium", "icon_small"}
	}
	u := ""
	for _, k := range order {
		if v := it.Aux[k]; v != "" {
			u = v
			break
		}
	}
	if strings.HasPrefix(u, "//") {
		u = "https:" + u
	}
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return vfs.Link{}, vfs.Errorf("thumbnail", "", vfs.ErrNotSupported, "没有缩略图")
	}
	h := http.Header{"User-Agent": {webUA}}
	if netdisk.HostUnder(u, cookieDomain) {
		if ck := b.c.currentCookie(); ck != "" {
			h.Set("Cookie", ck)
		}
	}
	return vfs.Link{URL: u, Header: h, Expires: time.Now().Add(20 * time.Minute)}, nil
}
