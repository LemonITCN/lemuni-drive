package lemuni

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/remote"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

type fakeServer struct {
	mu        sync.Mutex
	srv       *httptest.Server
	mode      string // "" 正常；old 旧版服务器；transcoding 转码中；none 没有转码流
	playCalls int
}

func apiErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": msg}})
}

func newFakeServer(t *testing.T) (*fakeServer, *Storage) {
	f := &fakeServer{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer dev-token" {
			apiErr(w, 401, "unauthorized", "未登录")
			return
		}
		f.mu.Lock()
		mode := f.mode
		f.mu.Unlock()
		switch r.URL.Path {
		case "/prefix/api/v1/fs/stat":
			if r.URL.Query().Get("path") != "/data/movie.mkv" {
				apiErr(w, 404, "not_found", "文件不存在")
				return
			}
			_ = json.NewEncoder(w).Encode(vfs.Entry{Path: "/data/movie.mkv", Name: "movie.mkv", Size: 10})
		case "/prefix/api/v1/fs/play":
			if mode == "old" {
				apiErr(w, 404, "not_found", "接口不存在")
				return
			}
			var in struct{ Path string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Path != "/data/movie.mkv" {
				apiErr(w, 404, "not_found", "文件不存在")
				return
			}
			f.mu.Lock()
			f.playCalls++
			f.mu.Unlock()
			out := map[string]any{"name": "movie.mkv", "original": map[string]any{"path": "/play/tok0/movie.mkv"}, "streams": []any{}, "transcoding": mode == "transcoding"}
			if mode == "" {
				out["streams"] = []any{
					map[string]any{"id": "1080", "label": "1080P", "width": 1920, "height": 1080, "path": "/play/tok1/index.m3u8"},
					map[string]any{"id": "480", "label": "480P", "path": "/play/tok2/index.m3u8"},
				}
				out["default"] = "480"
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			apiErr(w, 404, "not_found", "接口不存在")
		}
	}))
	t.Cleanup(f.srv.Close)
	base, _ := url.Parse(f.srv.URL + "/prefix")
	return f, New(remote.NewClient(base, "dev-token", f.srv.Client()), "data")
}

func TestPlay(t *testing.T) {
	f, s := newFakeServer(t)
	ctx := context.Background()
	list, err := s.Play(ctx, "/movie.mkv", "")
	if err != nil || len(list) != 2 || list[0].ID != "1080" || list[0].Width != 1920 || list[0].Default || !list[1].Default || list[0].URL != "" {
		t.Fatalf("Play = %+v %v", list, err)
	}
	one, err := s.Play(ctx, "/movie.mkv", "480")
	if err != nil || len(one) != 1 || one[0].URL != f.srv.URL+"/prefix/play/tok2/index.m3u8" || one[0].HeaderFor != nil {
		t.Fatalf("Play(480) = %+v %v", one, err)
	}
	f.mu.Lock()
	calls := f.playCalls
	f.mu.Unlock()
	if calls != 1 {
		t.Errorf("换清晰度应复用缓存的签发结果，服务器被调用 %d 次", calls)
	}
	if _, err := s.Play(ctx, "/movie.mkv", "720"); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("没有的清晰度：%v", err)
	}
	if _, err := s.Play(ctx, "/nope.mkv", ""); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("文件不存在：%v", err)
	}

	s.dropPlay("/movie.mkv")
	f.mu.Lock()
	f.mode = "transcoding"
	f.mu.Unlock()
	if _, err := s.Play(ctx, "/movie.mkv", ""); !errors.Is(err, vfs.ErrUnavailable) {
		t.Errorf("转码中应为 ErrUnavailable：%v", err)
	}
	f.mu.Lock()
	f.mode = "none"
	f.mu.Unlock()
	if _, err := s.Play(ctx, "/movie.mkv", ""); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("没有转码流应为 ErrNotSupported：%v", err)
	}
	s.dropPlay("/movie.mkv")
	f.mu.Lock()
	f.mode = "old"
	f.mu.Unlock()
	if _, err := s.Play(ctx, "/movie.mkv", ""); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("旧版服务器应为 ErrNotSupported：%v", err)
	}
	if _, err := s.Play(ctx, "/nope.mkv", ""); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("旧版服务器上不存在的文件仍应为 ErrNotExist：%v", err)
	}
}

func TestThumbnail(t *testing.T) {
	f, s := newFakeServer(t)
	l, err := s.Thumbnail(context.Background(), "/相册/a b.jpg", 1280)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(l.URL)
	if !strings.HasPrefix(l.URL, f.srv.URL+"/prefix/api/v1/fs/thumb?") || u.Query().Get("path") != "/data/相册/a b.jpg" || u.Query().Get("size") != "large" {
		t.Errorf("缩略图地址 = %s", l.URL)
	}
	if l.Header.Get("Authorization") != "Bearer dev-token" || l.Header.Get("User-Agent") == "" {
		t.Errorf("缩略图请求头 = %v", l.Header)
	}
	if l, _ := s.Thumbnail(context.Background(), "/a.jpg", 320); !strings.Contains(l.URL, "size=small") {
		t.Errorf("小规格 = %s", l.URL)
	}
}
