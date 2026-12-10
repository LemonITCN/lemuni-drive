package aliyundrive

// 在线播放（阿里云盘服务器转码后的 HLS）与缩略图。
//
// 在线播放：网页端 POST /v2/file/get_video_preview_play_info，开放平台 POST /adrive/v1.0/openFile/getVideoPreviewPlayInfo，
// 请求 {"drive_id","file_id","category":"live_transcoding","url_expire_sec":…}，返回
// video_preview_play_info.live_transcoding_task_list[]：template_id（UHD / QHD / FHD / HD / SD / LD）、
// template_width / template_height、status（finished 为转码完成）、url（m3u8，带签名，不需要令牌）。
// 转码还没完成时接口返回 202 VideoPreviewWaitAndRetry；不能转码时返回 NotFound.VideoPreviewInfo；
// 账号不能播的档位（会员档）status 为 finished 但没有 url。
// 取列表与分片时带网页版的 Referer（阿里云盘的 CDN 校验来源）。
//
// 缩略图：按 file_id 查询文件详情，同时要求网盘按需要的宽度生成缩略图：
// 网页端用 image_thumbnail_process / video_thumbnail_process（图片缩放、视频截帧），开放平台用 image_thumbnail_width /
// video_thumbnail_width；返回的 thumbnail 字段即缩略图地址（带签名）。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var (
	_ vfs.Player      = (*storage)(nil)
	_ vfs.Thumbnailer = (*storage)(nil)
)

// 转码档位从高到低；label 是没有给出宽高时的显示名。
var templateRank = map[string]int{"UHD": 6, "QHD": 5, "FHD": 4, "HD": 3, "SD": 2, "LD": 1}
var templateName = map[string]string{"UHD": "4K", "QHD": "2K", "FHD": "1080P", "HD": "720P", "SD": "540P", "LD": "360P"}

const playURLExpire = 14400 // 秒，接口允许的上限

type transTask struct {
	TemplateID     string `json:"template_id"`
	TemplateWidth  int    `json:"template_width"`
	TemplateHeight int    `json:"template_height"`
	Status         string `json:"status"`
	URL            string `json:"url"`
}

type playInfoResp struct {
	Code                 string `json:"code"`
	Message              string `json:"message"`
	VideoPreviewPlayInfo struct {
		LiveTranscodingTaskList []transTask `json:"live_transcoding_task_list"`
	} `json:"video_preview_play_info"`
}

func (s *storage) isVideo(f afile, p string) bool {
	return f.Category == "video" || netdisk.IsVideo(p, f.MimeType)
}

func (s *storage) Play(ctx context.Context, p string, id string) ([]vfs.PlayStream, error) {
	f, err := s.resolve(ctx, p)
	if err != nil {
		return nil, relabel(err, "play", p)
	}
	if f.isDir() {
		return nil, vfs.Errorf("play", p, vfs.ErrIsDir, "是目录")
	}
	if !s.isVideo(f, p) {
		return nil, vfs.Errorf("play", p, vfs.ErrNotSupported, "不是视频")
	}
	d, err := s.drive(ctx)
	if err != nil {
		return nil, relabel(err, "play", p)
	}
	body := map[string]any{"drive_id": d, "file_id": f.FileID, "category": "live_transcoding", "template_id": "",
		"url_expire_sec": playURLExpire, "get_subtitle_info": false}
	var r playInfoResp
	if err := s.call(ctx, "play", p, s.path(opVideoPlay), body, &r, true); err != nil {
		return nil, playErr(p, err)
	}
	if r.Code != "" {
		return nil, playErr(p, classify("play", p, &apiError{Status: http.StatusAccepted, Code: r.Code, Message: r.Message}))
	}
	var ready []transTask
	pending, locked := false, false
	for _, t := range r.VideoPreviewPlayInfo.LiveTranscodingTaskList {
		if t.TemplateID == "" {
			continue
		}
		switch {
		case t.Status != "" && t.Status != "finished":
			if t.Status != "failed" {
				pending = true
			}
		case !strings.HasPrefix(t.URL, "https://") && !strings.HasPrefix(t.URL, "http://"):
			locked = true
		default:
			ready = append(ready, t)
		}
	}
	if len(ready) == 0 {
		switch {
		case pending:
			return nil, vfs.Errorf("play", p, vfs.ErrUnavailable, "阿里云盘正在转码这个视频，请稍后再试")
		case locked:
			return nil, vfs.Errorf("play", p, vfs.ErrPermission, "在线播放这个视频需要阿里云盘会员")
		}
		return nil, vfs.Errorf("play", p, vfs.ErrNotSupported, "阿里云盘没有给出这个视频的转码播放地址")
	}
	sort.SliceStable(ready, func(i, j int) bool {
		ri, rj := templateRank[ready[i].TemplateID], templateRank[ready[j].TemplateID]
		if ri != rj {
			return ri > rj
		}
		return ready[i].TemplateHeight > ready[j].TemplateHeight
	})
	// 默认清晰度：能播的里面不超过 1080P 的最高一档；都超过时取第一项
	def := 0
	for i, t := range ready {
		if r := templateRank[t.TemplateID]; r > 0 && r <= templateRank["FHD"] {
			def = i
			break
		}
	}
	out := make([]vfs.PlayStream, 0, len(ready))
	for i, t := range ready {
		label := templateName[t.TemplateID]
		if sh := min(t.TemplateWidth, t.TemplateHeight); sh > 0 && sh < 1400 {
			label = fmt.Sprintf("%dP", sh)
		}
		if label == "" {
			label = t.TemplateID
		}
		ps := vfs.PlayStream{ID: t.TemplateID, Label: label, Width: t.TemplateWidth, Height: t.TemplateHeight, Default: i == def}
		if id == "" {
			out = append(out, ps)
			continue
		}
		if t.TemplateID == id {
			ps.URL, ps.HeaderFor = t.URL, mediaHeader
			return []vfs.PlayStream{ps}, nil
		}
	}
	if id != "" {
		return nil, vfs.Errorf("play", p, vfs.ErrNotExist, "没有这个清晰度")
	}
	return out, nil
}

// mediaHeader：播放地址与缩略图地址自带签名，只带网页版的来源（不带令牌）。
func mediaHeader(string) http.Header {
	return http.Header{"Referer": {"https://www.alipan.com/"}}
}

// playErr 把转码接口的错误换成调用方能区分的类型。
func playErr(p string, err error) error {
	var ae *apiError
	if errors.As(err, &ae) {
		switch {
		case ae.Code == "VideoPreviewWaitAndRetry":
			return vfs.Errorf("play", p, vfs.ErrUnavailable, "阿里云盘正在转码这个视频，请稍后再试")
		case strings.HasPrefix(ae.Code, "NotFound.VideoPreview") || strings.Contains(ae.Code, "NotSupport"):
			return vfs.Errorf("play", p, vfs.ErrNotSupported, "阿里云盘不能在线播放这个文件")
		case strings.HasPrefix(ae.Code, "Forbidden") && !strings.Contains(ae.Code, "Token"):
			return vfs.Errorf("play", p, vfs.ErrPermission, "在线播放这个视频需要阿里云盘会员")
		}
	}
	return err
}

func (s *storage) Thumbnail(ctx context.Context, p string, size int) (vfs.Link, error) {
	f, err := s.resolve(ctx, p)
	if err != nil {
		return vfs.Link{}, relabel(err, "thumbnail", p)
	}
	if f.isDir() {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrIsDir, "是目录")
	}
	if f.Category != "" && f.Category != "image" && f.Category != "video" {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrNotSupported, "没有缩略图")
	}
	d, err := s.drive(ctx)
	if err != nil {
		return vfs.Link{}, relabel(err, "thumbnail", p)
	}
	w := min(max(size, 64), 1920)
	body := map[string]any{"drive_id": d, "file_id": f.FileID}
	if s.isWeb() {
		body["image_thumbnail_process"] = fmt.Sprintf("image/resize,w_%d/format,jpeg", w)
		body["video_thumbnail_process"] = fmt.Sprintf("video/snapshot,t_1000,f_jpg,ar_auto,w_%d", w)
	} else {
		body["image_thumbnail_width"] = w
		body["video_thumbnail_width"] = w
	}
	var g afile
	if err := s.call(ctx, "thumbnail", p, s.path(opGet), body, &g, true); err != nil {
		return vfs.Link{}, err
	}
	u := g.Thumbnail
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrNotSupported, "没有缩略图")
	}
	return vfs.Link{URL: u, Header: mediaHeader(u), Expires: time.Now().Add(10 * time.Minute)}, nil
}
