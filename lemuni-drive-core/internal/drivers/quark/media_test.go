package quark_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark/quarkfake"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func playEntry(res, status string, ok bool, url string, w, h int) map[string]any {
	return map[string]any{"resolution": res, "trans_status": status, "accessable": ok,
		"video_info": map[string]any{"url": url, "width": w, "height": h, "size": 1}}
}

func TestPlayAndThumbnail(t *testing.T) {
	f, v := quarkfake.New(t, quark.Quark())
	s, _ := open(t, f, quark.NewDriver(v), f.NewSession())
	ctx := context.Background()
	for _, p := range []string{"/v.mp4", "/doc.txt", "/p.jpg"} {
		if _, err := s.Put(ctx, p, strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
			t.Fatal(err)
		}
	}
	ve, _ := s.Stat(ctx, "/v.mp4")
	pe, _ := s.Stat(ctx, "/p.jpg")
	var mode string
	f.Play = func(fid string) (int, string, any) {
		if fid != ve.ID {
			return 41005, "file not exist", nil
		}
		switch mode {
		case "pending":
			return 0, "", map[string]any{"video_list": []any{playEntry("low", "transcoding", true, "", 0, 0)}}
		case "locked":
			return 0, "", map[string]any{"video_list": []any{playEntry("super", "success", false, "", 1920, 1080),
				playEntry("raw", "raw", true, "https://video-play.drive.quark.cn/raw.mp4", 1920, 1080)}}
		case "bad":
			return 23009, "video not support", nil
		}
		return 0, "", map[string]any{"video_list": []any{
			playEntry("raw", "raw", true, "https://video-play.drive.quark.cn/raw.mp4", 3840, 2160),
			playEntry("low", "success", true, "https://video-play-c.drive.quark.cn/low.m3u8", 960, 540),
			playEntry("4k", "success", true, "https://video-play-c.drive.quark.cn/4k.m3u8", 3840, 2160),
			playEntry("super", "success", true, "https://video-play-c.drive.quark.cn/super.m3u8", 1920, 1080),
			playEntry("2k", "success", false, "", 2560, 1440),
		}}
	}
	pl := s.(vfs.Player)
	list, err := pl.Play(ctx, "/v.mp4", "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	def := ""
	for _, ps := range list {
		got = append(got, ps.ID+":"+ps.Label)
		if ps.Default {
			def = ps.ID
		}
		if ps.URL != "" {
			t.Errorf("只列清晰度时不应带地址")
		}
	}
	if strings.Join(got, ",") != "4k:4K,super:1080P,low:540P" || def != "super" {
		t.Errorf("清晰度 = %v 默认 %q", got, def)
	}
	one, err := pl.Play(ctx, "/v.mp4", "super")
	if err != nil || len(one) != 1 || one[0].URL != "https://video-play-c.drive.quark.cn/super.m3u8" || one[0].HeaderFor == nil {
		t.Fatalf("Play(super) = %+v %v", one, err)
	}
	h := one[0].HeaderFor(one[0].URL)
	if !strings.Contains(h.Get("Cookie"), "__pus=") || h.Get("Referer") != v.Referer+"/" || h.Get("User-Agent") == "" {
		t.Errorf("网盘域名应带 Cookie / Referer / UA：%v", h)
	}
	if h := one[0].HeaderFor("https://cdn.example.com/a.ts"); h.Get("Cookie") != "" || h.Get("User-Agent") == "" {
		t.Errorf("别的域名不应带 Cookie：%v", h)
	}
	if h := one[0].HeaderFor("https://evilquark.cn/a.ts"); h.Get("Cookie") != "" {
		t.Errorf("形似的域名不应带 Cookie")
	}
	if _, err := pl.Play(ctx, "/v.mp4", "2k"); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("会员档不应能取到：%v", err)
	}
	mode = "pending"
	if _, err := pl.Play(ctx, "/v.mp4", ""); !errors.Is(err, vfs.ErrUnavailable) {
		t.Errorf("转码中应为 ErrUnavailable：%v", err)
	}
	mode = "locked"
	if _, err := pl.Play(ctx, "/v.mp4", ""); !errors.Is(err, vfs.ErrPermission) {
		t.Errorf("只有会员档应为 ErrPermission：%v", err)
	}
	mode = "bad"
	if _, err := pl.Play(ctx, "/v.mp4", ""); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("不能转码应为 ErrNotSupported：%v", err)
	}
	if _, err := pl.Play(ctx, "/doc.txt", ""); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("非视频应为 ErrNotSupported：%v", err)
	}

	// 缩略图：列表字段；大图要大规格
	f.Thumbs = map[string][2]string{pe.ID: {"https://image.quark.cn/s.jpg", "https://image.quark.cn/b.jpg"}}
	if _, err := s.List(ctx, "/", vfs.ListOptions{Refresh: true}); err != nil {
		t.Fatal(err)
	}
	tn := s.(vfs.Thumbnailer)
	if l, err := tn.Thumbnail(ctx, "/p.jpg", 320); err != nil || l.URL != "https://image.quark.cn/s.jpg" || l.Header.Get("Cookie") == "" {
		t.Errorf("小缩略图 = %+v %v", l, err)
	}
	if l, err := tn.Thumbnail(ctx, "/p.jpg", 1280); err != nil || l.URL != "https://image.quark.cn/b.jpg" {
		t.Errorf("大缩略图 = %+v %v", l, err)
	}
	if _, err := tn.Thumbnail(ctx, "/doc.txt", 320); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("没有缩略图应为 ErrNotSupported：%v", err)
	}
}
