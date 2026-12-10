package cloud115

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestPlayAndThumbnail(t *testing.T) {
	f := newFake(t)
	s, _ := openTest(t, f)
	ctx := context.Background()
	for _, p := range []string{"/movie.mkv", "/a.txt", "/p.jpg"} {
		if _, err := s.Put(ctx, p, strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
			t.Fatal(err)
		}
	}
	ve, _ := s.Stat(ctx, "/movie.mkv")
	pe, _ := s.Stat(ctx, "/p.jpg")
	mode := ""
	f.mu.Lock()
	f.play = func(pc string) (bool, int, string, any) {
		if pc != pickCode(ve.ID) {
			return false, 1, "文件不存在", nil
		}
		switch mode {
		case "empty":
			return true, 0, "", map[string]any{"file_id": ve.ID, "video_url": []any{}}
		case "transcoding":
			return false, 50028, "视频转码中，请稍后再试", nil
		}
		u := func(d int, w, h int) map[string]any {
			return map[string]any{"url": "https://cpats01.115.com/m3u8/x.m3u8?definition=" + string(rune('0'+d)) + "&rsa=abc",
				"width": w, "height": h, "definition": d, "definition_n": d, "title": "x"}
		}
		return true, 0, "", map[string]any{"file_id": ve.ID, "video_url": []any{u(2, 1280, 720), u(5, 3840, 2160), u(4, 1920, 1080), u(1, 640, 360)}}
	}
	f.mu.Unlock()

	pl := s.(vfs.Player)
	list, err := pl.Play(ctx, "/movie.mkv", "")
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
	if strings.Join(ids, ",") != "5:4K,4:1080P,2:高清,1:标清" || def != "4" {
		t.Errorf("清晰度 = %v 默认 %q", ids, def)
	}
	one, err := pl.Play(ctx, "/movie.mkv", "2")
	if err != nil || len(one) != 1 || !strings.Contains(one[0].URL, "definition=2") || one[0].Width != 1280 {
		t.Fatalf("Play(2) = %+v %v", one, err)
	}
	if h := one[0].HeaderFor(one[0].URL); h.Get("Authorization") != "" || h.Get("User-Agent") == "" {
		t.Errorf("播放地址不应带令牌：%v", h)
	}
	if _, err := pl.Play(ctx, "/movie.mkv", "3"); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("不存在的清晰度：%v", err)
	}
	mode = "empty"
	if _, err := pl.Play(ctx, "/movie.mkv", ""); !errors.Is(err, vfs.ErrUnavailable) {
		t.Errorf("没有播放地址应为 ErrUnavailable：%v", err)
	}
	mode = "transcoding"
	if _, err := pl.Play(ctx, "/movie.mkv", ""); !errors.Is(err, vfs.ErrUnavailable) {
		t.Errorf("转码中应为 ErrUnavailable：%v", err)
	}
	if _, err := pl.Play(ctx, "/a.txt", ""); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("非视频应为 ErrNotSupported：%v", err)
	}

	f.mu.Lock()
	f.thumbs = map[string]string{pe.ID: "https://thumb.115.com/thumb/p_200?s=1"}
	f.mu.Unlock()
	if _, err := s.List(ctx, "/", vfs.ListOptions{Refresh: true}); err != nil {
		t.Fatal(err)
	}
	// Stat 会按 ID 重新查询（详情接口没有 thumb），缩略图地址要保留
	if _, err := s.Stat(ctx, "/p.jpg"); err != nil {
		t.Fatal(err)
	}
	tn := s.(vfs.Thumbnailer)
	if l, err := tn.Thumbnail(ctx, "/p.jpg", 320); err != nil || l.URL != "https://thumb.115.com/thumb/p_200?s=1" {
		t.Errorf("Thumbnail = %+v %v", l, err)
	}
	if _, err := tn.Thumbnail(ctx, "/a.txt", 320); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("没有缩略图应为 ErrNotSupported：%v", err)
	}
}
