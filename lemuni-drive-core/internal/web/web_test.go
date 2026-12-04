package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSPAFallbackAndPlaceholder(t *testing.T) {
	h := Handler()
	for _, p := range []string{"/", "/files/s1/a", "/settings"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s：应回退到 index.html（或占位页），实际 %d %v", p, rec.Code, rec.Header())
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/assets/missing-abc.js", nil))
	if rec.Code != 404 {
		t.Fatalf("不存在的静态资源不应回退到 index.html：%d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/.gitkeep", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "LemuniDrive") {
		t.Fatalf("隐藏文件不应直接返回：%d %q", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("非 GET 请求应拒绝：%d", rec.Code)
	}
}

func TestSafeInlineType(t *testing.T) {
	cases := map[string]string{
		"text/html; charset=gbk": "text/plain; charset=utf-8",
		"application/xhtml+xml":  "text/plain; charset=utf-8",
		"application/javascript": "text/plain; charset=utf-8",
		"image/svg+xml":          "image/svg+xml",
		"image/png":              "image/png",
		"text/markdown":          "text/markdown; charset=utf-8",
		"":                       "application/octet-stream",
	}
	for in, want := range cases {
		if got := SafeInlineType(in); got != want {
			t.Errorf("%q：期望 %q，实际 %q", in, want, got)
		}
	}
}

func TestIsAppPath(t *testing.T) {
	for p, want := range map[string]bool{"/": true, "/files": true, "/api/v1/x": false, "/mcp": false, "/mcp/x": false,
		"/oauth/authorize": false, "/.well-known/oauth-authorization-server": false, "/healthz": false} {
		if IsAppPath(p) != want {
			t.Errorf("%s 期望 %v", p, want)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	h := http.Header{}
	SetSecurityHeaders(h, true)
	if h.Get("Strict-Transport-Security") == "" || strings.Contains(h.Get("Content-Security-Policy"), "unsafe-eval") {
		t.Fatalf("安全响应头不对：%v", h)
	}
	SetPreviewHeaders(h, "text/plain")
	if !strings.HasPrefix(h.Get("Content-Security-Policy"), "sandbox") || h.Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("预览响应头不对：%v", h)
	}
}
