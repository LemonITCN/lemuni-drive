package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/localctl"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tui"
)

// req 是假守护进程收到的一个请求。
type req struct {
	Method, Path string
	Query        string
	Body         []byte
}

// fake 是假守护进程：按「方法 路径」返回固定响应，记录全部请求。
type fake struct {
	mu     sync.Mutex
	reqs   []req
	routes map[string]func(w http.ResponseWriter, r *http.Request, body []byte)
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.reqs = append(f.reqs, req{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body})
	h := f.routes[r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v1")]
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if h == nil {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"路径不存在"}}`))
		return
	}
	h(w, r, body)
}

func (f *fake) on(route, resp string) {
	f.routes[route] = func(w http.ResponseWriter, _ *http.Request, _ []byte) { _, _ = w.Write([]byte(resp)) }
}

func (f *fake) find(method, path string) *req {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.reqs {
		if f.reqs[i].Method == method && strings.TrimPrefix(f.reqs[i].Path, "/api/v1") == path {
			return &f.reqs[i]
		}
	}
	return nil
}

// setup 把命令行接到假守护进程，返回标准输出与标准错误。
func setup(t *testing.T, input string, tty bool) (*fake, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	f := &fake{routes: map[string]func(http.ResponseWriter, *http.Request, []byte){}}
	f.on("GET /info", `{"version":"1.0.0","os":"linux","arch":"amd64","capabilities":["mounts","update"]}`)
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	oldOut, oldErr, oldIn, oldOpen, oldInter, oldUI := stdout, stderr, stdin, openClient, interactive, newUI
	stdout, stderr, stdin = out, errOut, strings.NewReader(input)
	openClient = func(datadir.Dir) *cliclient.Client { return cliclient.NewHTTP(srv.Client(), srv.URL) }
	interactive = func() bool { return tty }
	newUI = func() *tui.UI {
		return tui.New(tui.Options{In: stdin, Out: stdout, Mode: tui.ModePlain, Lang: tui.LangZH})
	}
	t.Setenv("LEMUNI_DATA_DIR", t.TempDir())
	t.Cleanup(func() {
		stdout, stderr, stdin, openClient, interactive, newUI = oldOut, oldErr, oldIn, oldOpen, oldInter, oldUI
	})
	return f, out, errOut
}

func TestStatusJSON(t *testing.T) {
	f, out, _ := setup(t, "", false)
	f.on("GET /storages", `{"items":[{"id":1,"name":"oss-prod","driver":"oss","status":"auth_expired"}]}`)
	f.on("GET /server", `{"enabled":true,"running":true,"listen":"127.0.0.1:7800","setup_token":"SECRET-TOKEN"}`)
	f.on("GET /tasks", `{"items":[{"id":"t1","state":"running"},{"id":"t2","state":"failed"}]}`)
	if code := run([]string{"status", "--json"}); code != 0 {
		t.Fatalf("退出码 %d", code)
	}
	var st tui.Status
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatalf("不是 JSON：%v\n%s", err, out)
	}
	if !st.Running || st.Version != "1.0.0" || len(st.Storages) != 1 || st.Tasks["failed"] != 1 {
		t.Fatalf("概况不对：%+v", st)
	}
	if strings.Contains(out.String(), "SECRET-TOKEN") {
		t.Fatal("概况里不能出现初始化令牌")
	}
}

func TestNotRunningExit3(t *testing.T) {
	_, _, errOut := setup(t, "", false)
	openClient = func(datadir.Dir) *cliclient.Client {
		hc := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, localctl.ErrNotRunning
		}}}
		return cliclient.NewHTTP(hc, "http://lemuni-drive.local")
	}
	if code := run([]string{"ls", "/"}); code != 3 {
		t.Fatalf("守护进程没运行时退出码应为 3，实际 %d", code)
	}
	if !strings.Contains(errOut.String(), "daemon --detach") {
		t.Fatalf("应提示启动方法：%s", errOut)
	}
	// 交互终端：询问后启动
	interactive = func() bool { return true }
	stdin = strings.NewReader("y\n")
	started := false
	old := startDaemon
	startDaemon = func(datadir.Dir) error { started = true; return nil }
	defer func() { startDaemon = old }()
	run([]string{"ls", "/"})
	if !started {
		t.Fatal("交互时回答 y 应在后台启动守护进程")
	}
	if code := run([]string{"status"}); code != 3 {
		t.Fatalf("status 在守护进程没运行时退出码应为 3，实际 %d", code)
	}
}

func TestExitCodes(t *testing.T) {
	f, _, _ := setup(t, "", false)
	f.on("GET /fs/stat", `x`)
	f.routes["GET /fs/stat"] = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"error":{"code":"permission_denied","message":"没有权限"}}`))
	}
	if code := run([]string{"stat", "/a/b"}); code != 4 {
		t.Fatalf("权限不足应为 4，实际 %d", code)
	}
	if code := run([]string{"cat", "/nope"}); code != 5 {
		t.Fatalf("未找到应为 5，实际 %d", code)
	}
	if code := run([]string{"ls", "relative"}); code != 2 {
		t.Fatalf("参数错误应为 2，实际 %d", code)
	}
	if code := run([]string{"storage", "frob"}); code != 2 {
		t.Fatalf("未知子命令应为 2，实际 %d", code)
	}
	if code := run([]string{"nosuch"}); code != 2 {
		t.Fatalf("未知命令应为 2，实际 %d", code)
	}
}

func TestLsCatPut(t *testing.T) {
	f, out, _ := setup(t, "", false)
	f.on("GET /fs/list", `{"items":[{"path":"/s/a.txt","name":"a.txt","size":5},{"path":"/s/d","name":"d","is_dir":true}]}`)
	f.routes["GET /fs/content"] = func(w http.ResponseWriter, r *http.Request, _ []byte) {
		if r.Header.Get("Range") != "bytes=1-3" {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("ell"))
	}
	f.routes["PUT /fs/content"] = func(w http.ResponseWriter, r *http.Request, b []byte) {
		_, _ = w.Write([]byte(`{"path":"/s/up/x.bin","name":"x.bin","size":` + itoa(len(b)) + `}`))
	}
	f.on("GET /fs/stat", `{"path":"/s/up","name":"up","is_dir":true}`)
	if code := run([]string{"ls", "/s", "--data", t.TempDir()}); code != 0 {
		t.Fatal(code)
	}
	if out.String() != "a.txt\nd/\n" {
		t.Fatalf("ls 输出：%q", out)
	}
	out.Reset()
	if code := run([]string{"cat", "/s/a.txt", "--offset", "1", "--length", "3"}); code != 0 || out.String() != "ell" {
		t.Fatalf("cat 区间读：%d %q", code, out)
	}
	local := filepath.Join(t.TempDir(), "x.bin")
	_ = os.WriteFile(local, []byte("payload-123"), 0o600)
	if code := run([]string{"put", local, "/s/up"}); code != 0 {
		t.Fatal(code)
	}
	r := f.find("PUT", "/fs/content")
	if r == nil || string(r.Body) != "payload-123" || !strings.Contains(r.Query, "path=%2Fs%2Fup%2Fx.bin") || !strings.Contains(r.Query, "mod_time=") {
		t.Fatalf("上传请求不对：%+v", r)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestCpIntoDirAndTask(t *testing.T) {
	f, out, _ := setup(t, "", false)
	f.on("GET /fs/stat", `{"path":"/b/dir","name":"dir","is_dir":true}`)
	f.on("POST /fs/copy", `{"task":{"id":"T1","state":"queued","spec":{"kind":"copy","src":"/a/x","dst":"/b/dir/x"}}}`)
	f.on("GET /tasks/T1/wait", `{"id":"T1","state":"done","files_total":1,"files_done":1,"spec":{"kind":"copy","src":"/a/x","dst":"/b/dir/x"}}`)
	if code := run([]string{"cp", "/a/x", "/b/dir", "--conflict", "rename"}); code != 0 {
		t.Fatalf("cp 退出码 %d", code)
	}
	r := f.find("POST", "/fs/copy")
	var body map[string]string
	_ = json.Unmarshal(r.Body, &body)
	if body["dst"] != "/b/dir/x" || body["conflict"] != "rename" {
		t.Fatalf("目标是目录时应放进目录：%v", body)
	}
	if !strings.Contains(out.String(), "done") {
		t.Fatalf("应等任务完成并输出结果：%q", out)
	}
	// 失败的任务返回非 0
	f.on("GET /tasks/T1/wait", `{"id":"T1","state":"failed","error":"出错了","spec":{"kind":"copy"}}`)
	if code := run([]string{"mv", "/a/x", "/b/dir"}); code == 0 {
		t.Fatal("任务失败时应返回非 0")
	}
	// 本机目录上传建任务
	dir := t.TempDir()
	f.on("POST /tasks", `{"id":"T2","state":"done","spec":{"kind":"upload"}}`)
	if code := run([]string{"cp", "file:" + dir, "/b/dir/", "--no-wait"}); code != 0 {
		t.Fatal(code)
	}
	var spec map[string]any
	_ = json.Unmarshal(f.find("POST", "/tasks").Body, &spec)
	if spec["kind"] != "upload" || spec["src"] != dir || spec["dst"] != "/b/dir/"+filepath.Base(dir) {
		t.Fatalf("上传任务不对：%v", spec)
	}
}

func TestGetDownloadsAtomically(t *testing.T) {
	f, _, _ := setup(t, "", false)
	f.on("GET /fs/stat", `{"path":"/s/f.txt","name":"f.txt","size":3}`)
	f.routes["GET /fs/content"] = func(w http.ResponseWriter, _ *http.Request, _ []byte) { _, _ = w.Write([]byte("abc")) }
	dir := t.TempDir()
	if code := run([]string{"get", "/s/f.txt", dir}); code != 0 {
		t.Fatal(code)
	}
	b, err := os.ReadFile(filepath.Join(dir, "f.txt"))
	if err != nil || string(b) != "abc" {
		t.Fatalf("下载结果：%q %v", b, err)
	}
	if code := run([]string{"get", "/s/f.txt", dir}); code == 0 {
		t.Fatal("本机文件已存在时不加 --force 应报错")
	}
	if code := run([]string{"get", "/s/f.txt", dir, "--force"}); code != 0 {
		t.Fatal("--force 应覆盖")
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Fatalf("不应留下临时文件：%v", ents)
	}
}

func TestStorageAddNonInteractive(t *testing.T) {
	f, out, _ := setup(t, "", false)
	f.on("GET /drivers", `{"items":[{"id":"s3","name":"S3","fields":[
		{"key":"endpoint","label":"端点","type":"text","required":true},
		{"key":"secret_key","label":"密钥","type":"password","secret":true,"required":true},
		{"key":"path_style","label":"路径寻址","type":"bool"}]},
		{"id":"baidu","name":"百度网盘","fields":[],"auth":{"modes":["web_qrcode"]}}]}`)
	f.routes["POST /storages"] = func(w http.ResponseWriter, _ *http.Request, b []byte) {
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":7,"name":"minio","driver":"s3"}`))
	}
	if code := run([]string{"storage", "add", "minio", "--driver", "s3", "--set", "endpoint=https://m.local"}); code != 2 {
		t.Fatalf("缺少必填项应为 2，实际 %d", code)
	}
	keyFile := filepath.Join(t.TempDir(), "k")
	_ = os.WriteFile(keyFile, []byte("very-secret\n"), 0o600)
	code := run([]string{"storage", "add", "minio", "--driver", "s3", "--set", "endpoint=https://m.local", "--set", "path_style=true",
		"--set-file", "secret_key=" + keyFile, "--read-only"})
	if code != 0 {
		t.Fatalf("退出码 %d", code)
	}
	var body map[string]any
	_ = json.Unmarshal(f.find("POST", "/storages").Body, &body)
	cfg, _ := body["config"].(map[string]any)
	if body["name"] != "minio" || body["driver"] != "s3" || body["read_only"] != true || cfg["secret_key"] != "very-secret" || cfg["path_style"] != true {
		t.Fatalf("添加请求不对：%v", body)
	}
	if strings.Contains(out.String(), "very-secret") {
		t.Fatal("输出里不能有密钥")
	}
	if code := run([]string{"storage", "add", "x", "--driver", "s3", "--set", "nope=1"}); code != 2 {
		t.Fatalf("未知配置项应为 2，实际 %d", code)
	}
	if code := run([]string{"storage", "add", "bd", "--driver", "baidu"}); code != 2 {
		t.Fatalf("非交互时扫码类存储应提示交互运行，实际 %d", code)
	}
}

// 需要内嵌浏览器的登录方式（webview_modes）在命令行添加 / 修改时就拦截，不发添加请求。
func TestStorageAddRejectsWebViewMode(t *testing.T) {
	f, _, errOut := setup(t, "", false)
	f.on("GET /drivers", `{"items":[{"id":"baidu","name":"百度网盘","auth":{"modes":["web_qrcode","web_login","paste_cookie"],"mode_field":"login_mode","webview_modes":["web_login"]},
		"fields":[{"key":"login_mode","label":"登录方式","type":"select","options":[{"value":"web_qrcode","label":"扫码"},{"value":"web_login","label":"官方登录页"},{"value":"paste_cookie","label":"粘贴 Cookie"}]},
		{"key":"cookie","label":"Cookie","type":"password","secret":true}]}]}`)
	f.on("GET /storages", `{"items":[{"id":5,"name":"bd","driver":"baidu","config":{"login_mode":"web_qrcode"}}]}`)
	added := false
	f.routes["POST /storages"] = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		added = true
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":7,"name":"bd2","driver":"baidu"}`))
	}
	if code := run([]string{"storage", "add", "bd2", "--driver", "baidu", "--set", "login_mode=web_login", "--no-login"}); code != 2 {
		t.Fatalf("web_login 应在添加时被拦截（退出码 2），实际 %d", code)
	}
	if added {
		t.Fatal("被拦截时不应发出添加请求")
	}
	if s := errOut.String(); !strings.Contains(s, "web_login") || !strings.Contains(s, "web_qrcode") || !strings.Contains(s, "paste_cookie") {
		t.Fatalf("错误信息应说明原因并列出可用方式：%s", s)
	}
	if code := run([]string{"storage", "edit", "bd", "--set", "login_mode=web_login"}); code != 2 {
		t.Fatalf("修改为 web_login 也应被拦截，实际 %d", code)
	}
	// 其他方式照常
	if code := run([]string{"storage", "add", "bd2", "--driver", "baidu", "--set", "login_mode=paste_cookie", "--no-login"}); code != 0 || !added {
		t.Fatalf("paste_cookie 应能添加，退出码 %d", code)
	}
}

func TestStorageAddInteractiveWithLogin(t *testing.T) {
	f, out, _ := setup(t, "", true)
	f.on("GET /drivers", `{"items":[{"id":"aliyundrive","name":"阿里云盘","auth":{"modes":["web_qrcode"]},"fields":[
		{"key":"refresh_token","label":"令牌","type":"password","secret":true,"from_auth":true}]}]}`)
	f.on("POST /storages/login/start", `{"session":"S1","step":{"kind":"qrcode","qr_content":"https://qr.example/x","poll_after":1000000}}`)
	f.on("POST /storages/login/poll", `{"session":"S1","step":{"kind":"done"}}`)
	f.routes["POST /storages"] = func(w http.ResponseWriter, _ *http.Request, b []byte) {
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":3,"name":"pan","driver":"aliyundrive"}`))
	}
	if code := run([]string{"storage", "add", "pan", "--driver", "aliyundrive"}); code != 0 {
		t.Fatalf("退出码 %d：%s", code, out)
	}
	var body map[string]any
	_ = json.Unmarshal(f.find("POST", "/storages").Body, &body)
	if body["auth_session"] != "S1" {
		t.Fatalf("应带上扫码会话：%v", body)
	}
	if !strings.Contains(out.String(), "█") {
		t.Fatal("终端里应画出二维码")
	}
}

func TestServerOnSetupFlow(t *testing.T) {
	f, out, _ := setup(t, "admin\npassword-123456\npassword-123456\n000000\n123456\n", true)
	needs := true
	f.routes["GET /server"] = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		_ = json.NewEncoder(w).Encode(map[string]any{"enabled": false, "listen": "127.0.0.1:7800", "needs_setup": needs})
	}
	f.routes["POST /setup"] = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		needs = false
		_, _ = w.Write([]byte(`{"state":"totp_setup_required","user_id":1,"secret":"JBSWY3DPEHPK3PXP","otpauth_uri":"otpauth://totp/LemuniDrive:admin?secret=JBSWY3DPEHPK3PXP"}`))
	}
	f.routes["POST /setup/confirm"] = func(w http.ResponseWriter, _ *http.Request, b []byte) {
		if !strings.Contains(string(b), "123456") {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"code":"bad_code","message":"验证码不正确"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"recovery_codes":["aaaa-bbbb","cccc-dddd"]}`))
	}
	f.on("PATCH /server", `{"enabled":true,"running":true,"listen":"127.0.0.1:7800"}`)
	if code := run([]string{"server", "on"}); code != 0 {
		t.Fatalf("退出码 %d：%s", code, out)
	}
	s := out.String()
	for _, want := range []string{"JBSW Y3DP EHPK 3PXP", "验证码不正确", "aaaa-bbbb", "Web 端已打开"} {
		if !strings.Contains(s, want) {
			t.Errorf("输出缺少 %q", want)
		}
	}
	if strings.Contains(s, "password-123456") {
		t.Fatal("密码不能回显")
	}
	var body map[string]string
	_ = json.Unmarshal(f.find("POST", "/setup").Body, &body)
	if body["username"] != "admin" || body["password"] != "password-123456" {
		t.Fatalf("初始化请求不对：%v", body)
	}
}

func TestServerOnNonInteractivePrintsToken(t *testing.T) {
	f, out, _ := setup(t, "", false)
	f.on("GET /server", `{"enabled":false,"needs_setup":true}`)
	f.on("PATCH /server", `{"enabled":true,"running":true,"listen":"0.0.0.0:7800","needs_setup":true,"setup_token":"TOK"}`)
	if code := run([]string{"server", "on", "--listen", "0.0.0.0:7800", "--trusted-proxies", "10.0.0.1"}); code != 0 {
		t.Fatal(code)
	}
	if !strings.Contains(out.String(), "TOK") {
		t.Fatalf("应输出初始化令牌：%s", out)
	}
	var p map[string]any
	_ = json.Unmarshal(f.find("PATCH", "/server").Body, &p)
	if p["listen"] != "0.0.0.0:7800" || p["trusted_proxies"].([]any)[0] != "10.0.0.1" {
		t.Fatalf("先保存设置：%v", p)
	}
}

func TestTokenCreateJSON(t *testing.T) {
	f, out, _ := setup(t, "", false)
	f.routes["POST /me/tokens"] = func(w http.ResponseWriter, _ *http.Request, b []byte) {
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"token":"lmd_secret","item":{"id":4,"name":"ci"}}`))
	}
	f.on("GET /server", `{"running":true,"public_url":"https://drive.example.com"}`)
	code := run([]string{"token", "create", "--name", "ci", "--path", "/oss/releases:write", "--path", "/logs:read", "--manage", "--expires", "never", "--json"})
	if code != 0 {
		t.Fatal(code)
	}
	var res map[string]any
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res["token"] != "lmd_secret" || res["snippets"] == nil || res["remote_snippets"] == nil {
		t.Fatalf("输出不对：%v", res)
	}
	if !strings.Contains(out.String(), "LEMUNI_MCP_TOKEN") || !strings.Contains(out.String(), "https://drive.example.com/mcp") {
		t.Fatal("接入片段应经环境变量传令牌，并给出远程地址")
	}
	var body struct {
		Scope struct {
			Storages []struct{ Path, Perm string }
			Manage   bool
		}
		NeverExpire bool `json:"never_expire"`
	}
	_ = json.Unmarshal(f.find("POST", "/me/tokens").Body, &body)
	if len(body.Scope.Storages) != 2 || body.Scope.Storages[0].Perm != "write" || body.Scope.Storages[1].Perm != "read" || !body.Scope.Manage || !body.NeverExpire {
		t.Fatalf("令牌请求不对：%+v", body)
	}
}

func TestJobAddEdit(t *testing.T) {
	f, _, _ := setup(t, "", false)
	f.on("POST /jobs", `{"id":2,"name":"logs"}`)
	f.on("GET /jobs", `{"items":[{"id":2,"name":"logs","kind":"upload","src":"/var/log","dst":"/bd/logs"}]}`)
	f.on("PATCH /jobs/2", `{"id":2}`)
	code := run([]string{"job", "add", "logs", "--kind", "upload", "--src", "/var/log/app", "--dst", "/bd/备份/日志", "--cron", "0 2 * * *",
		"--include", "*.log", "--delete-source"})
	if code != 0 {
		t.Fatal(code)
	}
	var body map[string]any
	_ = json.Unmarshal(f.find("POST", "/jobs").Body, &body)
	if body["kind"] != "upload" || body["cron"] != "0 2 * * *" || body["src"] != absPath(t, "/var/log/app") || body["delete_source"] != true {
		t.Fatalf("新建请求不对：%v", body)
	}
	if code := run([]string{"job", "edit", "logs", "--every", "6h", "--enabled=false"}); code != 0 {
		t.Fatal(code)
	}
	body = map[string]any{}
	_ = json.Unmarshal(f.find("PATCH", "/jobs/2").Body, &body)
	if body["interval"] != float64(21600) || body["enabled"] != false || body["src"] != nil {
		t.Fatalf("修改只发改动的字段：%v", body)
	}
	if code := run([]string{"job", "add", "x", "--kind", "copy"}); code != 2 {
		t.Fatalf("缺少参数应为 2，实际 %d", code)
	}
}

func TestUnmountByMountpoint(t *testing.T) {
	f, _, _ := setup(t, "", false)
	mp := filepath.Join(t.TempDir(), "mnt")
	b, _ := json.Marshal(map[string]any{"items": []map[string]any{{"id": 9, "mountpoint": mp, "source": "/s"}}})
	f.on("GET /mounts", string(b))
	f.routes["DELETE /mounts/9"] = func(w http.ResponseWriter, _ *http.Request, _ []byte) { w.WriteHeader(204) }
	if code := run([]string{"unmount", mp}); code != 0 {
		t.Fatal(code)
	}
	if f.find("DELETE", "/mounts/9") == nil {
		t.Fatal("应删除挂载 9")
	}
	if code := run([]string{"unmount", "/nope"}); code == 0 {
		t.Fatal("没有的挂载点应报错")
	}
}

func TestUserGrantRevoke(t *testing.T) {
	f, _, _ := setup(t, "pw-from-stdin-1234\n", false)
	f.on("GET /admin/users", `{"items":[{"id":5,"username":"bob"}]}`)
	f.on("GET /admin/users/5/grants", `{"items":[{"path":"/a","perm":"read"}]}`)
	f.routes["PUT /admin/users/5/grants"] = func(w http.ResponseWriter, _ *http.Request, _ []byte) { w.WriteHeader(204) }
	f.on("POST /admin/users/5/reset-password", `{}`)
	if code := run([]string{"user", "grant", "bob", "/b", "write"}); code != 0 {
		t.Fatal(code)
	}
	var g map[string][]map[string]string
	_ = json.Unmarshal(f.find("PUT", "/admin/users/5/grants").Body, &g)
	if len(g["items"]) != 2 || g["items"][1]["path"] != "/b" {
		t.Fatalf("授权请求不对：%v", g)
	}
	if code := run([]string{"user", "grant", "bob", "/c", "superuser"}); code != 2 {
		t.Fatal("非法权限应为参数错误")
	}
	if code := run([]string{"user", "reset-password", "bob"}); code != 2 {
		t.Fatal("非交互且没有 --password-stdin 时应为参数错误")
	}
	if code := run([]string{"user", "reset-password", "bob", "--password-stdin"}); code != 0 {
		t.Fatal(code)
	}
	if !strings.Contains(string(f.find("POST", "/admin/users/5/reset-password").Body), "pw-from-stdin-1234") {
		t.Fatal("应使用标准输入的密码")
	}
}

func TestRmPermanentNeedsYes(t *testing.T) {
	f, _, _ := setup(t, "", false)
	f.routes["POST /fs/delete"] = func(w http.ResponseWriter, _ *http.Request, _ []byte) { w.WriteHeader(204) }
	if code := run([]string{"rm", "/s/x"}); code != 0 {
		t.Fatal(code)
	}
	if code := run([]string{"rm", "/s/x", "--permanent"}); code != 2 {
		t.Fatalf("非交互永久删除没有 --yes 应为参数错误，实际 %d", code)
	}
	if code := run([]string{"rm", "/s/x", "--permanent", "--yes"}); code != 0 {
		t.Fatal(code)
	}
}

func TestParseHelpers(t *testing.T) {
	for in, want := range map[string]int64{"10": 10, "1KB": 1024, "1.5M": 3 << 19, "2GiB": 2 << 30} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d %v", in, got, err)
		}
	}
	if d, _ := parseDuration("7d"); d.Hours() != 168 {
		t.Fatal(d)
	}
	if _, err := parseDuration("x"); !errors.Is(err, errUsage) {
		t.Fatal("非法时长应为参数错误")
	}
	l, err := parseLoc("./a/b")
	if err != nil || !l.local || !filepath.IsAbs(l.path) {
		t.Fatalf("相对本机路径：%+v %v", l, err)
	}
	l, _ = parseLoc("file:/tmp/x")
	if !l.local || l.path != absPath(t, "/tmp/x") {
		t.Fatalf("file: 路径：%+v", l)
	}
	l, _ = parseLoc("/oss/x")
	if l.local || l.path != "/oss/x" {
		t.Fatalf("统一路径：%+v", l)
	}
	pos, err := parseFlagsFor([]string{"/a", "--json", "/b", "--", "--weird"})
	if err != nil || strings.Join(pos, ",") != "/a,/b,--weird" {
		t.Fatalf("选项与位置参数交错：%v %v", pos, err)
	}
}

func parseFlagsFor(args []string) ([]string, error) {
	fs := newFlagSet()
	fs.Bool("json", false, "")
	return parseFlags(fs, args)
}

// TestLocalctlEndToEnd 走真实的本机控制通道（Unix socket / 命名管道）连一个假守护进程。
func TestLocalctlEndToEnd(t *testing.T) {
	dir, err := os.MkdirTemp("", "ldt")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	d, _ := datadir.New(dir)
	if err := d.Ensure(); err != nil {
		t.Fatal(err)
	}
	ln, err := localctl.Listen(d, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Skipf("本机控制通道不可用：%v", err)
	}
	f := &fake{routes: map[string]func(http.ResponseWriter, *http.Request, []byte){}}
	f.on("GET /info", `{"version":"9.9.9"}`)
	f.on("GET /fs/list", `{"items":[{"name":"via-socket","is_dir":true}]}`)
	srv := localctl.NewServer(f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	out := &bytes.Buffer{}
	oldOut, oldInter := stdout, interactive
	stdout, interactive = out, func() bool { return false }
	defer func() { stdout, interactive = oldOut, oldInter }()
	if code := run([]string{"ls", "/", "--data", dir}); code != 0 {
		t.Fatalf("退出码 %d", code)
	}
	if out.String() != "via-socket/\n" {
		t.Fatalf("输出：%q", out)
	}
}

func newFlagSet() *flag.FlagSet { return flag.NewFlagSet("t", flag.ContinueOnError) }

// absPath 是本机路径在当前平台上的绝对形式（Windows 上 /tmp/x 会补上当前盘符，如 D:\tmp\x）。
func absPath(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}
