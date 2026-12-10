package onedrive

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestThumbnail(t *testing.T) {
	f, cfg := setup(t)
	st := openT(t, cfg, nil)
	ctx := context.Background()
	for _, p := range []string{"/相册/p.jpg", "/a.txt"} {
		if _, err := st.Put(ctx, p, strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
			t.Fatal(err)
		}
	}
	l, err := st.Thumbnail(ctx, "/相册/p.jpg", 320)
	if err != nil || !strings.HasSuffix(l.URL, "/c320x320") || l.Header.Get("Authorization") != "" {
		t.Fatalf("Thumbnail = %+v %v", l, err)
	}
	f.mu.Lock()
	f.noCustomThumb = true
	f.mu.Unlock()
	if l, err := st.Thumbnail(ctx, "/相册/p.jpg", 1280); err != nil || !strings.HasSuffix(l.URL, "/large") {
		t.Errorf("不支持自定义规格时应退回 large：%+v %v", l, err)
	}
	if l, err := st.Thumbnail(ctx, "/相册/p.jpg", 100); err != nil || !strings.HasSuffix(l.URL, "/medium") {
		t.Errorf("小规格应取 medium：%+v %v", l, err)
	}
	if _, err := st.Thumbnail(ctx, "/a.txt", 320); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("没有缩略图应为 ErrNotSupported：%v", err)
	}
	if _, err := st.Thumbnail(ctx, "/nope.jpg", 320); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("不存在应为 ErrNotExist：%v", err)
	}
}
