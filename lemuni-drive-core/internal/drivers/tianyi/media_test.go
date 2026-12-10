package tianyi

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestThumbnail(t *testing.T) {
	f := newFake(t)
	s := openTest(t, f, f.cookie())
	ctx := context.Background()
	for _, p := range []string{"/p.jpg", "/a.txt"} {
		if _, err := s.Put(ctx, p, strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
			t.Fatal(err)
		}
	}
	pe, _ := s.Stat(ctx, "/p.jpg")
	f.mu.Lock()
	f.icons = map[string]map[string]string{pe.ID: {"smallUrl": "https://thumb.cloud.189.cn/s.jpg", "mediumUrl": "https://thumb.cloud.189.cn/m.jpg",
		"largeUrl": "https://thumb.cloud.189.cn/l.jpg", "max600": "https://cdn.example.com/600.jpg"}}
	f.mu.Unlock()
	if _, err := s.List(ctx, "/", vfs.ListOptions{Refresh: true}); err != nil {
		t.Fatal(err)
	}
	tn := s.(vfs.Thumbnailer)
	l, err := tn.Thumbnail(ctx, "/p.jpg", 320)
	if err != nil || l.URL != "https://thumb.cloud.189.cn/m.jpg" || l.Header.Get("Cookie") == "" {
		t.Errorf("小缩略图 = %+v %v", l, err)
	}
	if l, err := tn.Thumbnail(ctx, "/p.jpg", 1280); err != nil || l.URL != "https://thumb.cloud.189.cn/l.jpg" {
		t.Errorf("大缩略图 = %+v %v", l, err)
	}
	f.mu.Lock()
	f.icons = map[string]map[string]string{pe.ID: {"max600": "https://cdn.example.com/600.jpg"}}
	f.mu.Unlock()
	_, _ = s.List(ctx, "/", vfs.ListOptions{Refresh: true})
	if l, err := tn.Thumbnail(ctx, "/p.jpg", 320); err != nil || l.URL != "https://cdn.example.com/600.jpg" || l.Header.Get("Cookie") != "" {
		t.Errorf("别的域名不应带 Cookie：%+v %v", l, err)
	}
	if _, err := tn.Thumbnail(ctx, "/a.txt", 320); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("没有缩略图应为 ErrNotSupported：%v", err)
	}
	// 没有实现在线播放（后端没有 PlayBackend）
	if _, err := s.(vfs.Player).Play(ctx, "/p.jpg", ""); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("天翼云盘在线播放应为 ErrNotSupported：%v", err)
	}
}
