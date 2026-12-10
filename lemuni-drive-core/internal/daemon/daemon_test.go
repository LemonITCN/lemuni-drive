//go:build unix

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/config"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/localctl"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func localCall(t *testing.T, hc *http.Client, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, localctl.BaseURL+path, rd)
	res, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(res.Body).Decode(&m)
	return res.StatusCode, m
}

func TestDaemonLifecycleAndServerSwitch(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "lmdd")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	env := func(string) (string, bool) { return "", false }
	cfg, err := config.Load(config.Flags{DataDir: &root}, env)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan *Core, 1)
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, cfg, Options{Stderr: io.Discard, Ready: func(c *Core) { ready <- c }})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("守护进程启动失败：%v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("守护进程启动超时")
	}
	dir := cfg.Dir()
	// 同一数据目录不能有第二个守护进程
	if err := Run(context.Background(), cfg, Options{Stderr: io.Discard}); err == nil || !strings.Contains(err.Error(), "占用") {
		t.Fatalf("第二个守护进程应被拒绝：%v", err)
	}

	hc := localctl.HTTPClient(dir)
	st, m := localCall(t, hc, "GET", "/api/v1/server", nil)
	if st != 200 || m["enabled"] != false || m["running"] != false {
		t.Fatalf("Web 端默认应关闭：%d %v", st, m)
	}
	port := freePort(t)
	listen := "127.0.0.1:" + strconv.Itoa(port)
	st, m = localCall(t, hc, "PATCH", "/api/v1/server", map[string]any{"enabled": true, "listen": listen})
	if st != 200 || m["running"] != true || m["needs_setup"] != true || m["setup_token"] == "" {
		t.Fatalf("打开 Web 端失败：%d %v", st, m)
	}
	if _, err := os.Stat(dir.SetupTokenPath()); err != nil {
		t.Fatal("打开 Web 端后应生成初始化令牌")
	}
	res, err := http.Get("http://" + listen + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(b) != "ok" {
		t.Fatalf("健康检查不对：%q", b)
	}
	res, err = http.Get("http://" + listen + "/api/v1/storages")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("初始化前应要求初始化：%d", res.StatusCode)
	}
	// 非回环监听没有反向代理也没有允许明文时拒绝
	st, m = localCall(t, hc, "PATCH", "/api/v1/server", map[string]any{"listen": "0.0.0.0:" + strconv.Itoa(port)})
	if st != 400 {
		t.Fatalf("非回环监听应被拒绝：%d %v", st, m)
	}
	// 关闭后立即停止监听
	st, _ = localCall(t, hc, "PATCH", "/api/v1/server", map[string]any{"enabled": false})
	if st != 200 {
		t.Fatalf("关闭 Web 端失败：%d", st)
	}
	if c, err := net.DialTimeout("tcp", listen, time.Second); err == nil {
		c.Close()
		t.Fatal("关闭后不应再监听")
	}
	// 经本机控制通道请求停止
	st, _ = localCall(t, hc, "POST", "/api/v1/daemon/stop", map[string]any{})
	if st != 202 {
		t.Fatalf("请求停止失败：%d", st)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("退出时出错：%v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("守护进程没有退出")
	}
	if localctl.Running(dir) || dir.Locked() {
		t.Fatal("退出后不应再持有通道与进程锁")
	}
	snaps, _ := os.ReadDir(dir.SnapshotsPath())
	if len(snaps) == 0 {
		t.Fatal("退出前应写快照")
	}
	if files := LogFiles(dir.LogsPath()); len(files) == 0 {
		t.Fatal("应写日志文件")
	}

	// 重新启动：Web 端的开关状态保存在数据库里（刚才关闭了，所以仍是关闭）
	ctx2, cancel2 := context.WithCancel(context.Background())
	ready2 := make(chan *Core, 1)
	done2 := make(chan error, 1)
	go func() { done2 <- Run(ctx2, cfg, Options{Stderr: io.Discard, Ready: func(c *Core) { ready2 <- c }}) }()
	select {
	case <-ready2:
	case err := <-done2:
		t.Fatalf("再次启动失败：%v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("再次启动超时")
	}
	st, m = localCall(t, hc, "GET", "/api/v1/server", nil)
	if st != 200 || m["enabled"] != false || m["listen"] != listen {
		t.Fatalf("设置没有保存：%v", m)
	}
	cancel2()
	if err := <-done2; err != nil {
		t.Fatal(err)
	}
}

func TestExtraSocket(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "lmdx")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	env := func(string) (string, bool) { return "", false }
	data := root + "/data"
	cfg, err := config.Load(config.Flags{DataDir: &data}, env)
	if err != nil {
		t.Fatal(err)
	}
	extra := root + "/grp/daemon.sock"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan *Core, 1)
	done := make(chan error, 1)
	go func() {
		// 重复的路径、主通道本身、监听不了的路径（相对路径）都不影响启动
		done <- Run(ctx, cfg, Options{Stderr: io.Discard, Ready: func(c *Core) { ready <- c },
			ExtraSockets: []string{extra, extra, cfg.Dir().SockPath(), "relative.sock"}})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("守护进程启动失败：%v", err)
	case <-time.After(15 * time.Second):
		t.Fatal("守护进程启动超时")
	}
	if di, err := os.Stat(root + "/grp"); err != nil || di.Mode().Perm() != 0o700 {
		t.Fatalf("额外 socket 的目录应为 0700：%v %v", di, err)
	}
	if fi, err := os.Stat(extra); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("额外 socket 应为 0600：%v %v", fi, err)
	}
	// 额外通道与主通道是同一套接口、同样是本机所有者身份
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", extra)
	}}}
	st, m := localCall(t, hc, "GET", "/api/v1/info", nil)
	if st != 200 || m["local_owner"] != true {
		t.Fatalf("经额外通道调用接口失败：%d %v", st, m)
	}
	st, _ = localCall(t, hc, "POST", "/api/v1/client/hello", map[string]any{"name": "test", "platform": "macos", "protocol": 1})
	if st != 200 {
		t.Fatalf("额外通道上应能握手：%d", st)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("退出时出错：%v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("守护进程没有退出")
	}
	if _, err := os.Stat(extra); !os.IsNotExist(err) {
		t.Fatal("退出后应删除额外的 socket")
	}
}

func TestValidateServer(t *testing.T) {
	cases := []struct {
		s  serverSettings
		ok bool
	}{
		{serverSettings{Listen: "127.0.0.1:7800"}, true},
		{serverSettings{Listen: "[::1]:7800"}, true},
		{serverSettings{Listen: "0.0.0.0:7800"}, false},
		{serverSettings{Listen: "0.0.0.0:7800", TrustedProxies: []string{"10.0.0.1"}}, true},
		{serverSettings{Listen: "0.0.0.0:7800", AllowPlainHTTP: true}, true},
		{serverSettings{Listen: "0.0.0.0:7800", TrustedProxies: []string{"bad"}}, false},
		{serverSettings{Listen: "127.0.0.1:0"}, false},
		{serverSettings{Listen: "example.com:7800", AllowPlainHTTP: true}, false},
		{serverSettings{Listen: "127.0.0.1:7800", PublicURL: "http://drive.example.com"}, false},
		{serverSettings{Listen: "127.0.0.1:7800", PublicURL: "https://drive.example.com/sub"}, false},
		{serverSettings{Listen: "127.0.0.1:7800", PublicURL: "https://drive.example.com"}, true},
	}
	for _, c := range cases {
		_, err := validateServer(c.s)
		if (err == nil) != c.ok {
			t.Errorf("%+v：期望 ok=%v，实际 %v", c.s, c.ok, err)
		}
	}
}

func TestDailyLogRotation(t *testing.T) {
	d := t.TempDir()
	f, err := newDailyFile(d)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	now := time.Date(2026, 12, 1, 23, 59, 0, 0, time.Local)
	// 留一个 20 天前的旧日志
	old := LogFileName(now.AddDate(0, 0, -20))
	_ = os.WriteFile(d+"/"+old, []byte("x"), 0o600)
	f.now = func() time.Time { return now }
	_, _ = f.Write([]byte("a\n"))
	now = now.Add(2 * time.Minute)
	_, _ = f.Write([]byte("b\n"))
	files := LogFiles(d)
	if len(files) < 2 {
		t.Fatalf("跨天应换文件：%v", files)
	}
	for _, p := range files {
		if strings.HasSuffix(p, old) {
			t.Fatal("超过 14 天的日志应被删除")
		}
		if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
			t.Fatalf("日志文件权限应为 0600：%o", fi.Mode().Perm())
		}
	}
}

var _ = api.SettingLogLevel
