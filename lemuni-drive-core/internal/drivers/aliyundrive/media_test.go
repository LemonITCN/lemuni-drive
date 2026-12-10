package aliyundrive

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func task(id, status, url string, w, h int) map[string]any {
	return map[string]any{"template_id": id, "status": status, "url": url, "template_width": w, "template_height": h}
}

func testMedia(t *testing.T, web bool) {
	f := newFake(t, web)
	s, _ := openTest(t, f, nil)
	ctx := context.Background()
	for _, p := range []string{"/v.mp4", "/p.jpg", "/a.txt"} {
		if _, err := s.Put(ctx, p, strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
			t.Fatal(err)
		}
	}
	ve, _ := s.Stat(ctx, "/v.mp4")
	mode := ""
	f.mu.Lock()
	f.playHook = func(id string) (int, any) {
		if id != ve.ID {
			return 404, map[string]any{"code": "NotFound.File", "message": "not found"}
		}
		switch mode {
		case "wait":
			return 202, map[string]any{"code": "VideoPreviewWaitAndRetry", "message": "wait"}
		case "running":
			return 200, map[string]any{"video_preview_play_info": map[string]any{"live_transcoding_task_list": []any{task("LD", "running", "", 0, 0)}}}
		case "vip":
			return 200, map[string]any{"video_preview_play_info": map[string]any{"live_transcoding_task_list": []any{task("FHD", "finished", "", 1920, 1080)}}}
		case "unsupported":
			return 404, map[string]any{"code": "NotFound.VideoPreviewInfo", "message": "cannot preview"}
		}
		return 200, map[string]any{"video_preview_play_info": map[string]any{"live_transcoding_task_list": []any{
			task("LD", "finished", "https://cn-beijing-data.aliyundrive.net/ld/media.m3u8?sig=1", 640, 360),
			task("QHD", "finished", "https://cn-beijing-data.aliyundrive.net/qhd/media.m3u8?sig=1", 2560, 1440),
			task("FHD", "finished", "https://cn-beijing-data.aliyundrive.net/fhd/media.m3u8?sig=1", 1920, 1080),
			task("HD", "finished", "", 1280, 720),
		}}}
	}
	f.mu.Unlock()

	pl := vfs.Storage(s).(vfs.Player)
	list, err := pl.Play(ctx, "/v.mp4", "")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	def := ""
	for _, ps := range list {
		ids = append(ids, ps.ID+":"+ps.Label)
		if ps.Default {
			def = ps.ID
		}
	}
	if strings.Join(ids, ",") != "QHD:2K,FHD:1080P,LD:360P" || def != "FHD" {
		t.Errorf("清晰度 = %v 默认 %q", ids, def)
	}
	one, err := pl.Play(ctx, "/v.mp4", "LD")
	if err != nil || len(one) != 1 || !strings.Contains(one[0].URL, "/ld/") || one[0].HeaderFor == nil {
		t.Fatalf("Play(LD) = %+v %v", one, err)
	}
	if h := one[0].HeaderFor(one[0].URL); h.Get("Authorization") != "" || h.Get("Referer") == "" {
		t.Errorf("播放地址请求头 = %v", h)
	}
	if _, err := pl.Play(ctx, "/v.mp4", "HD"); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("没有地址的档位不应能取到：%v", err)
	}
	for m, want := range map[string]error{"wait": vfs.ErrUnavailable, "running": vfs.ErrUnavailable, "vip": vfs.ErrPermission, "unsupported": vfs.ErrNotSupported} {
		mode = m
		if _, err := pl.Play(ctx, "/v.mp4", ""); !errors.Is(err, want) {
			t.Errorf("%s：应为 %v，得到 %v", m, want, err)
		}
	}
	if _, err := pl.Play(ctx, "/a.txt", ""); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("非视频应为 ErrNotSupported：%v", err)
	}

	tn := vfs.Storage(s).(vfs.Thumbnailer)
	l, err := tn.Thumbnail(ctx, "/p.jpg", 320)
	if err != nil || !strings.Contains(l.URL, "/thumb/") || l.Header.Get("Authorization") != "" {
		t.Fatalf("Thumbnail = %+v %v", l, err)
	}
	f.mu.Lock()
	last := f.thumbReqs[len(f.thumbReqs)-1]
	f.mu.Unlock()
	if web && last["image_thumbnail_process"] != "image/resize,w_320/format,jpeg" {
		t.Errorf("网页端缩略图参数 = %v", last)
	}
	if !web && num(last, "image_thumbnail_width") != 320 {
		t.Errorf("开放平台缩略图参数 = %v", last)
	}
	if _, err := tn.Thumbnail(ctx, "/v.mp4", 1280); err != nil {
		t.Errorf("视频封面：%v", err)
	}
	if _, err := tn.Thumbnail(ctx, "/a.txt", 320); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("没有缩略图应为 ErrNotSupported：%v", err)
	}
}

func TestMediaWeb(t *testing.T)  { testMedia(t, true) }
func TestMediaOpen(t *testing.T) { testMedia(t, false) }
