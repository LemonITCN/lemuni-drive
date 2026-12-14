package lemuni

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/remote"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestPublicLinkForward(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewDecoder(r.Body).Decode(&got)
		switch r.URL.Path {
		case "/api/v1/fs/public-link/info":
			if got["path"] != "/data/a.txt" {
				apiErr(w, 404, "not_found", "文件不存在")
				return
			}
			_, _ = w.Write([]byte(`{"public":true,"public_source":"bucket_acl","domains":[{"host":"b.example.com","scheme":"https","kind":"default","signable":true,"default":true}],"max_expires_seconds":604800}`))
		case "/api/v1/fs/public-link":
			if got["signed"] != true || got["expires_seconds"] != float64(2400) || got["domain"] != "b.example.com" {
				apiErr(w, 400, "bad_request", "参数不对")
				return
			}
			_, _ = w.Write([]byte(`{"url":"https://b.example.com/a.txt?sig=x","domain":"b.example.com","signed":true,"expires":"2026-12-14T08:00:00Z","public":true}`))
		default:
			apiErr(w, 404, "not_found", "接口不存在")
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	s := New(remote.NewClient(base, "dev-token", srv.Client()), "data")
	ctx := context.Background()

	info, err := s.PublicLinkInfo(ctx, "/a.txt")
	if err != nil || info.Public == nil || !*info.Public || info.MaxExpires != 7*24*time.Hour || len(info.Domains) != 1 || !info.Domains[0].Signable {
		t.Fatalf("info：%+v %v", info, err)
	}
	if _, err := s.PublicLinkInfo(ctx, "/nope"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("不存在：%v", err)
	}
	l, err := s.PublicLink(ctx, "/a.txt", vfs.PublicLinkOptions{Domain: "b.example.com", Signed: true, Expires: 40 * time.Minute})
	if err != nil || l.URL == "" || !l.Signed || l.Expires.IsZero() || got["path"] != "/data/a.txt" {
		t.Fatalf("link：%+v %v %v", l, err, got)
	}
	if _, err := s.PublicLink(ctx, "/a.txt", vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("参数错误应透传：%v", err)
	}
}
