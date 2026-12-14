package tui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func linkDaemon(t *testing.T) (*httptest.Server, *[]map[string]any) {
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/drivers":
			_, _ = w.Write([]byte(`{"items":[{"id":"cos","name":"腾讯云 COS","links":["public_link"]},{"id":"baidu","name":"百度网盘","links":["share"]}]}`))
		case "/api/v1/fs/public-link/info":
			_, _ = w.Write([]byte(`{"public":false,"domains":[{"host":"b.cos.test","scheme":"https","kind":"default","signable":true,"default":true},{"host":"cdn.test","scheme":"https","kind":"cdn","signable":false}],"max_expires_seconds":0}`))
		case "/api/v1/fs/public-link":
			_, _ = w.Write([]byte(`{"url":"https://b.cos.test/a.txt?sign=x","domain":"b.cos.test","signed":true,"expires":"2026-12-14T08:00:00Z","public":false}`))
		case "/api/v1/fs/public-link/export":
			w.Header().Set("X-Lemuni-Count", "2")
			_, _ = w.Write([]byte("https://b.cos.test/1\nhttps://b.cos.test/2\n"))
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"不存在"}}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &bodies
}

func TestMenuPublicLink(t *testing.T) {
	srv, bodies := linkDaemon(t)
	c := cliclient.NewHTTP(srv.Client(), srv.URL)
	// 域名默认 → 类型默认（私有读 → 带签名）→ 有效期 40m → 不作为附件
	u, out := script(enter+enter+"\x15"+"40m"+enter+enter, ModeANSI)
	m := &Menu{u: u, c: c, ctx: context.Background()}
	m.noteStorages("/", []engine.Entry{{Kind: "storage", Driver: "cos", Entry: vfs.Entry{Name: "cos", IsDir: true}}, {Kind: "storage", Driver: "baidu", Entry: vfs.Entry{Name: "bd", IsDir: true}}})
	if !m.linkCap("/cos/a.txt", "public_link") || m.linkCap("/bd/a.txt", "public_link") || !m.linkCap("/bd", "share") || m.linkCap("/cosx/a", "public_link") {
		t.Fatal("链接能力判断不对")
	}
	if err := m.publicLink("/cos/a.txt"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "https://b.cos.test/a.txt?sign=x") || !strings.Contains(out.String(), "私有读") {
		t.Fatalf("输出：%s", out)
	}
	last := (*bodies)[len(*bodies)-1]
	if last["signed"] != true || last["expires_seconds"] != float64(2400) || last["domain"] != "b.cos.test" {
		t.Fatalf("请求体：%v", last)
	}

	// 导出：默认域名、带签名 1h、CSV、包括子文件夹、保存到临时文件
	dst := filepath.Join(t.TempDir(), "out.csv")
	u, out = script(enter+enter+enter+enter+down+enter+enter+"\x15"+dst+enter, ModeANSI)
	m.u = u
	if err := m.exportLinks("/cos/dir"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dst)
	if !strings.Contains(string(b), "https://b.cos.test/2") || !strings.Contains(out.String(), "已导出 2 个地址") {
		t.Fatalf("导出：%q %s", b, out)
	}
	last = (*bodies)[len(*bodies)-1]
	if last["format"] != "csv" || last["recursive"] != true || last["expires_seconds"] != float64(3600) {
		t.Fatalf("导出请求体：%v", last)
	}
}
