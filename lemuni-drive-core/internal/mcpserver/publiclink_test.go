package mcpserver_test

import (
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
)

func TestPublicLinkTools(t *testing.T) {
	x := setup(t)
	b := enginetest.UniqueBucket()
	x.env.Add(t, "ol", "memlink", map[string]any{"bucket": b})
	for _, n := range []string{"/ol/a.txt", "/ol/d/b.txt", "/ol/d/c.txt"} {
		x.env.Put(t, n, "x")
	}

	raw, _ := x.token(0, x.fullScope())
	s := x.connect(x.pub.URL, raw, nil, nil)
	r := mustOK(t, s, "get_public_link_info", map[string]any{"path": "/ol/a.txt"})
	if r.get("public") != false || r.get("max_expires_seconds") != float64(604800) || len(r.get("domains").([]any)) != 2 {
		t.Fatalf("get_public_link_info：%s", r.text)
	}
	r = mustOK(t, s, "create_public_link", map[string]any{"path": "/ol/a.txt", "signed": true, "expires_seconds": 2400})
	if !strings.Contains(r.str("link", "url"), "exp=2400") || r.get("link", "public") != false {
		t.Fatalf("create_public_link：%s", r.text)
	}
	auditIDs(t, r)
	mustErr(t, s, "create_public_link", map[string]any{"path": "/ol/a.txt", "signed": true}, "bad_request")
	r = mustOK(t, s, "export_public_links", map[string]any{"path": "/ol", "format": "csv"})
	if r.get("count") != float64(3) || r.get("truncated") != false || !strings.HasPrefix(r.str("text"), "path,name,size,url,expires\n") {
		t.Fatalf("export_public_links：%s", r.text)
	}
	r = mustOK(t, s, "export_public_links", map[string]any{"path": "/ol", "limit": 2})
	if r.get("count") != float64(2) || r.get("truncated") != true || strings.Count(r.str("text"), "\n") != 2 {
		t.Fatalf("截断：%s", r.text)
	}

	// 只读令牌：能看信息，不能生成、导出
	ro, _ := x.token(0, engine.TokenScope{Storages: []engine.PathGrant{{Path: "/ol", Perm: engine.PermRead}}})
	rs := x.connect(x.pub.URL, ro, nil, nil)
	mustOK(t, rs, "get_public_link_info", map[string]any{"path": "/ol/a.txt"})
	mustErr(t, rs, "create_public_link", map[string]any{"path": "/ol/a.txt"}, "permission_denied")
	mustErr(t, rs, "export_public_links", map[string]any{"path": "/ol"}, "permission_denied")
}
