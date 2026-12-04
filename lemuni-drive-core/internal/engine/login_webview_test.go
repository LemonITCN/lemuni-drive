package engine_test

import (
	"context"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 需要内嵌浏览器的登录方式：发起方没有声明 webview 能力时拒绝（Web 界面、命令行、MCP），
// 已保存的存储重新登录时按保存的登录方式判断。
func TestWebViewModeNeedsClientCap(t *testing.T) {
	env := enginetest.New(t)
	st := env.Engine.Storages()
	ctx := context.Background()
	bucket := enginetest.UniqueBucket()
	cfg := map[string]any{"bucket": bucket, "login_mode": "web_login"}
	_, _, err := st.StartLogin(ctx, enginetest.Owner, 0, "memwebview", cfg)
	is(t, err, vfs.ErrNotSupported, "未声明能力")
	// 默认方式（扫码）不受影响
	if _, step, err := st.StartLogin(ctx, enginetest.Owner, 0, "memwebview", map[string]any{"bucket": bucket}); err != nil || step.Kind != "qrcode" {
		t.Fatalf("扫码：%v %+v", err, step)
	}
	wctx := vfs.WithClientCaps(ctx, []string{vfs.ClientCapWebView})
	sid, step, err := st.StartLogin(wctx, enginetest.Owner, 0, "memwebview", cfg)
	if err != nil || step.Kind != "webview" {
		t.Fatalf("声明能力后：%v %+v", err, step)
	}
	step, err = st.PollLogin(ctx, enginetest.Owner, sid, map[string]string{
		vfs.InputWebViewCookies: `[{"name":"SID","value":"s1","domain":"example.test"}]`, vfs.InputWebViewResult: "x"})
	if err != nil || step.Kind != "done" {
		t.Fatalf("提交：%v %+v", err, step)
	}
	name := "wv1"
	info, err := st.Add(ctx, enginetest.Owner, engine.StorageInput{Name: &name, Driver: "memwebview", Config: cfg, AuthSession: sid})
	if err != nil {
		t.Fatal(err)
	}
	// 已保存的 web_login 存储重新登录：同样需要能力
	_, _, err = st.StartLogin(ctx, enginetest.Owner, info.ID, "", nil)
	is(t, err, vfs.ErrNotSupported, "重新登录未声明能力")
	if _, step, err := st.StartLogin(wctx, enginetest.Owner, info.ID, "", nil); err != nil || step.Kind != "webview" {
		t.Fatalf("重新登录：%v %+v", err, step)
	}
}
