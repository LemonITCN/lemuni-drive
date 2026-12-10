package cloud115

// 在线播放（115 服务器转码后的 HLS）与缩略图（开放平台接口）。
//
// 在线播放：GET /open/video/play?pick_code=…，返回 data.video_url[]：url（m3u8，带签名，不需要令牌）、
// width、height、definition / definition_n（1 标清，2 高清，3 超清，4 1080P，5 4K，100 原画）。
// 开放平台文档注明：年费 VIP 以下的账号切到 4K 时播放的是引导升级的视频，所以默认清晰度不选 4K。
// 没有任何播放地址时一般是还在转码。
// 缩略图：列表接口的 thumb 字段（图片才有），列目录时记进条目的私有寻址信息。

import (
	"context"
	"errors"
	"net/http"
	"net/url"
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

// definitionName 是 115 清晰度编号的显示名。
var definitionName = map[int]string{1: "标清", 2: "高清", 3: "超清", 4: "1080P", 5: "4K", 100: "原画"}

type videoURL struct {
	URL         string  `json:"url"`
	Width       flexInt `json:"width"`
	Height      flexInt `json:"height"`
	Definition  flexInt `json:"definition"`
	DefinitionN flexInt `json:"definition_n"`
	Title       string  `json:"title"`
}

func (v videoURL) def() int {
	if v.DefinitionN > 0 {
		return int(v.DefinitionN)
	}
	return int(v.Definition)
}

// rank 是排序用的清晰度高低：原画最高，其余按编号。
func defRank(d int) int {
	if d == 100 {
		return 1000
	}
	return d
}

func (b *backend) Play(ctx context.Context, it netdisk.Item, id string) ([]vfs.PlayStream, error) {
	if it.Aux["video"] != "1" && !netdisk.IsVideo(it.Name, it.MIME) {
		return nil, vfs.Errorf("play", "", vfs.ErrNotSupported, "不是视频")
	}
	pc, err := b.pickCode(ctx, it)
	if err != nil {
		return nil, err
	}
	var data struct {
		VideoURL []videoURL `json:"video_url"`
	}
	if err := b.c.call(ctx, http.MethodGet, "/open/video/play", url.Values{"pick_code": {pc}}, &data, true); err != nil {
		var ve *vfs.Error
		if errors.As(err, &ve) && ve.Kind == vfs.ErrConflict {
			msg := ve.Message
			if strings.Contains(msg, "转码") {
				return nil, vfs.Errorf("play", "", vfs.ErrUnavailable, "%s正在转码这个视频，请稍后再试", name)
			}
			if strings.Contains(msg, "VIP") || strings.Contains(msg, "会员") {
				return nil, vfs.Errorf("play", "", vfs.ErrPermission, "在线播放这个视频需要%s会员", name)
			}
			return nil, vfs.Errorf("play", "", vfs.ErrNotSupported, "%s不能在线播放这个文件（%s）", name, msg)
		}
		return nil, err
	}
	var list []videoURL
	seen := map[int]bool{}
	for _, v := range data.VideoURL {
		d := v.def()
		if d <= 0 || seen[d] || (!strings.HasPrefix(v.URL, "https://") && !strings.HasPrefix(v.URL, "http://")) {
			continue
		}
		seen[d] = true
		list = append(list, v)
	}
	if len(list) == 0 {
		return nil, vfs.Errorf("play", "", vfs.ErrUnavailable, "%s正在转码这个视频，请稍后再试", name)
	}
	sort.SliceStable(list, func(i, j int) bool { return defRank(list[i].def()) > defRank(list[j].def()) })
	// 默认清晰度：1080P 及以下最高的一档（4K 需要年费 VIP，原画码率高）；都没有时取第一项
	def := 0
	for i, v := range list {
		if d := v.def(); d >= 1 && d <= 4 {
			def = i
			break
		}
	}
	out := make([]vfs.PlayStream, 0, len(list))
	for i, v := range list {
		d := v.def()
		label := definitionName[d]
		if label == "" {
			label = v.Title
		}
		if label == "" {
			label = strconv.Itoa(d)
		}
		ps := vfs.PlayStream{ID: strconv.Itoa(d), Label: label, Width: int(v.Width), Height: int(v.Height), Default: i == def}
		if id == "" {
			out = append(out, ps)
			continue
		}
		if ps.ID == id {
			ps.URL, ps.HeaderFor = v.URL, mediaHeader
			return []vfs.PlayStream{ps}, nil
		}
	}
	if id != "" {
		return nil, vfs.Errorf("play", "", vfs.ErrNotExist, "没有这个清晰度")
	}
	return out, nil
}

// mediaHeader：播放地址与缩略图地址自带签名，只带浏览器 User-Agent（不带开放平台令牌）。
func mediaHeader(string) http.Header {
	return http.Header{"User-Agent": {downloadUA}}
}

func (b *backend) Thumbnail(ctx context.Context, it netdisk.Item, size int) (vfs.Link, error) {
	u := it.Aux["thumb"]
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return vfs.Link{}, vfs.Errorf("thumbnail", "", vfs.ErrNotSupported, "没有缩略图")
	}
	return vfs.Link{URL: u, Header: mediaHeader(u), Expires: time.Now().Add(20 * time.Minute)}, nil
}
