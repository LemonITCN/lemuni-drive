package quark

// 在线播放（网盘服务器转码后的 HLS）与缩略图（夸克 / UC 共用）。
//
// 在线播放：网页播放器用的 POST <API>/file/v2/play {"fid","resolutions","supports"}，返回 data.video_list[]：
//   resolution     清晰度档位：low / normal / high / super / 2k / 4k
//   trans_status   raw 表示原画条目（地址就是原文件，不是转码流，这里不列出：原画由内核直接按区段读原文件）；
//                  success 表示转码完成，其他值表示还在转码
//   accessable     false 表示当前账号不能播这一档（会员档）
//   video_info     url（m3u8 地址）、width、height、size
// 播放地址在 video-play-*.drive.quark.cn 一类的网盘域名上，取列表与分片时带网页端的 User-Agent / Referer，
// Cookie 只发给网盘自己的域名（Variant.CookieDomain 及其子域名）。
// 缩略图：网页端列表的 thumbnail / big_thumbnail 字段（图片与视频才有），在列表时记进条目的私有寻址信息。

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var (
	_ netdisk.PlayBackend  = (*backend)(nil)
	_ netdisk.ThumbBackend = (*backend)(nil)
)

// playResolutions 是请求的全部档位（网页播放器的写法）。
const playResolutions = "normal,low,high,super,2k,4k"

// resolutionRank 是档位从高到低的顺序；resolutionName 是没有给出宽高时的显示名。
var (
	resolutionRank = map[string]int{"4k": 6, "2k": 5, "super": 4, "high": 3, "normal": 2, "low": 1}
	resolutionName = map[string]string{"4k": "4K", "2k": "2K", "super": "超清", "high": "高清", "normal": "标清", "low": "流畅"}
)

type playEntry struct {
	Resolution  string `json:"resolution"`
	TransStatus string `json:"trans_status"`
	Accessable  *bool  `json:"accessable"`
	VideoInfo   struct {
		URL    string `json:"url"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	} `json:"video_info"`
}

func (e playEntry) accessible() bool { return e.Accessable == nil || *e.Accessable }

// heightLabel 按画面短边给出清晰度名称。
func heightLabel(w, h int) string {
	s := min(w, h)
	if s <= 0 {
		s = max(w, h)
	}
	switch {
	case s >= 2000:
		return "4K"
	case s >= 1400:
		return "2K"
	case s > 0:
		return strconv.Itoa(s) + "P"
	}
	return ""
}

func (b *backend) Play(ctx context.Context, it netdisk.Item, id string) ([]vfs.PlayStream, error) {
	if !netdisk.IsVideo(it.Name, it.MIME) {
		return nil, vfs.Errorf("play", "", vfs.ErrNotSupported, "不是视频")
	}
	var r struct {
		VideoList []playEntry `json:"video_list"`
	}
	body := map[string]any{"fid": it.ID, "resolutions": playResolutions, "supports": "fmp4"}
	if err := b.c.call(ctx, http.MethodPost, "/file/v2/play", nil, body, &r, nil, true); err != nil {
		var ve *vfs.Error
		if errors.As(err, &ve) && ve.Kind == vfs.ErrConflict {
			// 归不了类的业务错误（文件不能转码等）：当作不能在线播放
			return nil, vfs.Errorf("play", "", vfs.ErrNotSupported, "%s不能在线播放这个文件（%s）", b.name(), ve.Message)
		}
		return nil, err
	}
	var ready []playEntry
	pending, locked := false, false
	for _, e := range r.VideoList {
		if e.TransStatus == "raw" {
			continue
		}
		if e.TransStatus != "" && e.TransStatus != "success" {
			pending = true
			continue
		}
		if !e.accessible() {
			locked = true
			continue
		}
		if e.Resolution == "" || !strings.HasPrefix(e.VideoInfo.URL, "http") {
			continue
		}
		ready = append(ready, e)
	}
	if len(ready) == 0 {
		switch {
		case locked && !pending:
			return nil, vfs.Errorf("play", "", vfs.ErrPermission, "在线播放这个视频需要%s会员", b.name())
		case pending || len(r.VideoList) == 0:
			return nil, vfs.Errorf("play", "", vfs.ErrUnavailable, "%s正在转码这个视频，请稍后再试", b.name())
		}
		return nil, vfs.Errorf("play", "", vfs.ErrNotSupported, "%s没有给出这个视频的转码播放地址", b.name())
	}
	sort.SliceStable(ready, func(i, j int) bool {
		ri, rj := resolutionRank[ready[i].Resolution], resolutionRank[ready[j].Resolution]
		if ri != rj {
			return ri > rj
		}
		return ready[i].VideoInfo.Height > ready[j].VideoInfo.Height
	})
	// 默认清晰度：能播的里面不超过 1080P 的最高一档（4K / 2K 太占带宽），没有就取最高一档
	def := 0
	for i, e := range ready {
		if s := min(e.VideoInfo.Width, e.VideoInfo.Height); (s > 0 && s <= 1080) || (s <= 0 && resolutionRank[e.Resolution] <= resolutionRank["super"]) {
			def = i
			break
		}
	}
	out := make([]vfs.PlayStream, 0, len(ready))
	for i, e := range ready {
		label := heightLabel(e.VideoInfo.Width, e.VideoInfo.Height)
		if label == "" {
			label = resolutionName[e.Resolution]
		}
		if label == "" {
			label = e.Resolution
		}
		ps := vfs.PlayStream{ID: e.Resolution, Label: label, Width: e.VideoInfo.Width, Height: e.VideoInfo.Height, Default: i == def}
		if id == "" {
			out = append(out, ps)
			continue
		}
		if e.Resolution == id {
			ps.URL, ps.HeaderFor = e.VideoInfo.URL, b.mediaHeader
			return []vfs.PlayStream{ps}, nil
		}
	}
	if id != "" {
		return nil, vfs.Errorf("play", "", vfs.ErrNotExist, "没有这个清晰度")
	}
	return out, nil
}

// mediaHeader 是取播放列表、分片与缩略图时带的请求头：Cookie 只发给网盘自己的域名。
func (b *backend) mediaHeader(u string) http.Header {
	h := http.Header{}
	h.Set("User-Agent", b.c.v.UA)
	h.Set("Referer", b.c.v.Referer+"/")
	if netdisk.HostUnder(u, b.c.v.CookieDomain) {
		if ck := b.c.currentCookie(); ck != "" {
			h.Set("Cookie", ck)
		}
	}
	return h
}

func (b *backend) Thumbnail(ctx context.Context, it netdisk.Item, size int) (vfs.Link, error) {
	small, big := it.Aux["thumb"], it.Aux["big_thumb"]
	u := small
	if size > 400 && big != "" || u == "" {
		u = big
	}
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return vfs.Link{}, vfs.Errorf("thumbnail", "", vfs.ErrNotSupported, "没有缩略图")
	}
	return vfs.Link{URL: u, Header: b.mediaHeader(u), Expires: time.Now().Add(20 * time.Minute)}, nil
}
