package tui

import (
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 终端里看不到需要内嵌浏览器的登录方式；show_if 的数组条件任一相等即显示。
func TestTerminalOptionsHideWebViewModes(t *testing.T) {
	mode := vfs.Field{Key: "login_mode", Type: "select", Options: []vfs.Option{{Value: "qr"}, {Value: "web_login"}, {Value: "paste"}}}
	d := &vfs.DriverInfo{Auth: &vfs.AuthInfo{Modes: []string{"qr", "web_login", "paste"}, ModeField: "login_mode", WebViewModes: []string{"web_login"}},
		Fields: []vfs.Field{mode}}
	got := TerminalOptions(d, mode)
	if len(got) != 2 || got[0].Value != "qr" || got[1].Value != "paste" {
		t.Fatalf("%+v", got)
	}
	other := vfs.Field{Key: "drive", Options: []vfs.Option{{Value: "web_login"}}}
	if len(TerminalOptions(d, other)) != 1 {
		t.Fatal("别的字段不应过滤")
	}
	f := vfs.Field{Key: "cookie", ShowIf: map[string]any{"login_mode": []string{"qr", "paste"}}}
	if !FieldShown(f, map[string]any{"login_mode": "paste"}) || FieldShown(f, map[string]any{"login_mode": "openapi"}) {
		t.Fatal("FieldShown 数组条件")
	}
	f.ShowIf = map[string]any{"login_mode": []any{"qr"}}
	if !FieldShown(f, map[string]any{"login_mode": "qr"}) {
		t.Fatal("FieldShown []any 条件")
	}
}
