package dropbox

import (
	"context"
	"errors"
	"image"
	_ "image/png"
	"net/http"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestThumbnail(t *testing.T) {
	_, cfg := setup(t)
	st := openT(t, cfg, nil)
	ctx := context.Background()
	for _, p := range []string{"/相册/p.JPG", "/a.txt"} {
		if _, err := st.Put(ctx, p, strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
			t.Fatal(err)
		}
	}
	l, err := st.Thumbnail(ctx, "/相册/p.JPG", 320)
	if err != nil || !strings.Contains(l.URL, "/2/files/get_thumbnail_v2?arg=") || !strings.Contains(l.URL, "w480h320") {
		t.Fatalf("Thumbnail = %+v %v", l, err)
	}
	// 按内核的方式（GET + Link 里的请求头）取图片
	req, _ := http.NewRequest(http.MethodGet, l.URL, nil)
	req.Header = l.Header.Clone()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("取缩略图返回 %d", resp.StatusCode)
	}
	if _, _, err := image.Decode(resp.Body); err != nil {
		t.Errorf("缩略图不是图片：%v", err)
	}
	if _, err := st.Thumbnail(ctx, "/a.txt", 320); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("非图片应为 ErrNotSupported：%v", err)
	}
	if _, err := st.Thumbnail(ctx, "/nope.jpg", 320); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("不存在应为 ErrNotExist：%v", err)
	}
	if thumbSizeFor(1280) != "w2048h1536" || thumbSizeFor(5000) != "w2048h1536" || thumbSizeFor(64) != "w64h64" {
		t.Errorf("规格选择不正确")
	}
}
