package uc

import (
	"context"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark/quarkfake"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// UC 网盘的在线播放与缩略图复用夸克的实现，这里确认走的是 UC 的参数，且 Cookie 只发给 uc.cn。
func TestPlayAndThumbnail(t *testing.T) {
	f, v := quarkfake.New(t, Variant())
	s, err := quark.NewDriver(v).Open(context.Background(), vfs.Config{"cookie": f.NewSession()},
		vfs.Deps{HTTPClient: f.Srv.Client(), SaveConfig: func(context.Context, map[string]any) error { return nil }, SpoolDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.Put(ctx, "/a.mkv", strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
		t.Fatal(err)
	}
	e, _ := s.Stat(ctx, "/a.mkv")
	f.Play = func(fid string) (int, string, any) {
		return 0, "", map[string]any{"video_list": []any{map[string]any{"resolution": "high", "trans_status": "success", "accessable": true,
			"video_info": map[string]any{"url": "https://video.drive.uc.cn/h.m3u8", "width": 1280, "height": 720}}}}
	}
	list, err := s.(vfs.Player).Play(ctx, "/a.mkv", "high")
	if err != nil || len(list) != 1 || list[0].Label != "720P" {
		t.Fatalf("Play = %+v %v", list, err)
	}
	h := list[0].HeaderFor(list[0].URL)
	if h.Get("Cookie") == "" || h.Get("Referer") != "https://drive.uc.cn/" {
		t.Errorf("UC 域名应带 Cookie 与 UC 的 Referer：%v", h)
	}
	if list[0].HeaderFor("https://video.drive.quark.cn/x.ts").Get("Cookie") != "" {
		t.Errorf("UC 的 Cookie 不应发给夸克域名")
	}
	f.Thumbs = map[string][2]string{e.ID: {"https://img.uc.cn/s.jpg", ""}}
	_, _ = s.List(ctx, "/", vfs.ListOptions{Refresh: true})
	if l, err := s.(vfs.Thumbnailer).Thumbnail(ctx, "/a.mkv", 1280); err != nil || l.URL != "https://img.uc.cn/s.jpg" {
		t.Errorf("没有大图时应退回小图：%+v %v", l, err)
	}
}
