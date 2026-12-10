package googledrive

import (
	"errors"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestThumbnail(t *testing.T) {
	_, cfg := setup(t)
	st := openT(t, cfg, nil)
	for _, p := range []string{"/p.jpg", "/q.png", "/a.txt"} {
		if _, err := st.Put(bg, p, strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
			t.Fatal(err)
		}
	}
	l, err := st.Thumbnail(bg, "/p.jpg", 1280)
	if err != nil || !strings.HasPrefix(l.URL, "https://lh3.googleusercontent.com/") || !strings.HasSuffix(l.URL, "=s1280") {
		t.Fatalf("Thumbnail = %+v %v", l, err)
	}
	if !strings.HasPrefix(l.Header.Get("Authorization"), "Bearer ") {
		t.Errorf("Google 图片域名应带令牌：%v", l.Header)
	}
	if l, err := st.Thumbnail(bg, "/q.png", 320); err != nil || !strings.HasSuffix(l.URL, "=s320") || l.Header.Get("Authorization") != "" {
		t.Errorf("别的域名不应带令牌：%+v %v", l, err)
	}
	if _, err := st.Thumbnail(bg, "/a.txt", 320); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("没有缩略图应为 ErrNotSupported：%v", err)
	}
	if _, err := st.Thumbnail(bg, "/", 320); !errors.Is(err, vfs.ErrIsDir) {
		t.Errorf("目录应为 ErrIsDir：%v", err)
	}
	if thumbSizeRe.ReplaceAllString("https://x/a=s220-c", "=s99") != "https://x/a=s99" {
		t.Errorf("规格替换不正确")
	}
}
