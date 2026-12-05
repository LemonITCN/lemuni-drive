package tui

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"rsc.io/qr"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/cliclient"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink/sharetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var _ = sharetest.Add // 注册测试网盘 memshare（pan.share.test）

// TestMenuOpenShare 菜单「打开分享链接」：粘贴 → 要提取码 → 看树 → 转存全部到默认目标。
func TestMenuOpenShare(t *testing.T) {
	srv, calls := fakeDaemon(t)
	c := cliclient.NewHTTP(srv.Client(), srv.URL)
	out := &bytes.Buffer{}
	in := "4\n" + "看这个 https://pan.share.test/s/abc\n" + "abcd\n" + "1\n" + "\n" + "\n" + "13\n"
	u := New(Options{In: strings.NewReader(in), Out: out, Mode: ModePlain, Lang: LangZH})
	if err := RunMenu(context.Background(), u, c, Hooks{}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"打开分享链接", "百度网盘  资料", "视频/", "a.pdf", "可直接转存到：bd", "T9"} {
		if !strings.Contains(s, want) {
			t.Fatalf("菜单输出缺少 %q：\n%s", want, s)
		}
	}
	joined := strings.Join(*calls, "\n")
	if !strings.Contains(joined, `"all":true`) || !strings.Contains(joined, `"target":"/bd/转存"`) || !strings.Contains(joined, `"password":"abcd"`) {
		t.Fatalf("转存请求：%s", joined)
	}
}

// script 创建一个读按键脚本的 UI。
func script(keys string, mode Mode) (*UI, *bytes.Buffer) {
	out := &bytes.Buffer{}
	u := New(Options{In: strings.NewReader(keys), Out: out, Mode: mode, Lang: LangZH,
		MakeRaw: func() (func(), error) { return func() {}, nil }, Size: func() (int, int) { return 80, 24 }, EscWait: 20 * time.Millisecond})
	return u, out
}

const (
	up    = "\x1b[A"
	down  = "\x1b[B"
	enter = "\r"
	esc   = "\x1b"
)

func items(n int) []Item {
	out := make([]Item, n)
	for i := range out {
		out[i] = Item{Label: "项" + string(rune('A'+i)), Hint: "说明"}
	}
	return out
}

func TestSelectKeys(t *testing.T) {
	cases := []struct {
		keys string
		want int
		err  error
	}{
		{down + down + enter, 2, nil},
		{down + down + up + enter, 1, nil},
		{"jjk" + enter, 1, nil},
		{"3" + enter, 2, nil},
		{"\x1b[F" + enter, 4, nil}, // End
		{"\x1b[F\x1b[H" + enter, 0, nil},
		{"\x1bOB" + enter, 1, nil}, // SS3 方向键
		{esc, -1, ErrBack},
		{"q", -1, ErrBack},
		{"\x03", -1, ErrInterrupt},
		{"", -1, ErrInterrupt}, // 输入结束
		{down + down + down + down + down + down + enter, 4, nil},
	}
	for _, c := range cases {
		u, out := script(c.keys, ModeANSI)
		got, err := u.Select("标题", items(5), 0)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("按键 %q：得到 (%d, %v)，期望 (%d, %v)", c.keys, got, err, c.want, c.err)
		}
		if !strings.Contains(out.String(), "标题") {
			t.Errorf("没有画出标题：%q", out.String())
		}
	}
}

func TestSelectSkipsDisabled(t *testing.T) {
	list := []Item{{Label: "a"}, {Label: "b", Disabled: true}, {Label: "c"}}
	u, _ := script(down+enter, ModeANSI)
	if got, _ := u.Select("", list, 0); got != 2 {
		t.Fatalf("应跳过不可用项，得到 %d", got)
	}
	u, _ = script("2"+enter+down+enter, ModeANSI)
	if got, _ := u.Select("", list, 0); got != 2 {
		t.Fatalf("回车不可用项不应生效，得到 %d", got)
	}
}

func TestSelectPlain(t *testing.T) {
	u, out := script("9\nx\n2\n", ModePlain)
	got, err := u.Select("标题", items(3), 0)
	if err != nil || got != 1 {
		t.Fatalf("得到 (%d, %v)", got, err)
	}
	if !strings.Contains(out.String(), "1) 项A") || !strings.Contains(out.String(), "编号不正确") {
		t.Fatalf("编号模式输出不对：%q", out.String())
	}
	if strings.Contains(out.String(), "\x1b[") {
		t.Fatal("编号模式不能输出 ANSI 序列")
	}
	u, _ = script("0\n", ModePlain)
	if _, err := u.Select("", items(3), 0); !errors.Is(err, ErrBack) {
		t.Fatalf("0 应返回上一级：%v", err)
	}
}

func TestInputEditing(t *testing.T) {
	u, _ := script("ab\x7fc"+enter, ModeANSI)
	if s, err := u.Input("名字", InputOptions{}); err != nil || s != "ac" {
		t.Fatalf("退格编辑：%q %v", s, err)
	}
	u, _ = script("xyz\x15中文"+enter, ModeANSI)
	if s, _ := u.Input("名字", InputOptions{}); s != "中文" {
		t.Fatalf("Ctrl+U 清空与中文输入：%q", s)
	}
	u, _ = script(enter, ModeANSI)
	if s, _ := u.Input("名字", InputOptions{Default: "admin"}); s != "admin" {
		t.Fatalf("默认值：%q", s)
	}
	u, out := script(enter+"v"+enter, ModeANSI)
	if s, _ := u.Input("名字", InputOptions{Required: true}); s != "v" || !strings.Contains(out.String(), "此项必填") {
		t.Fatalf("必填：%q %q", s, out.String())
	}
	u, _ = script("abc"+esc, ModeANSI)
	if _, err := u.Input("名字", InputOptions{}); !errors.Is(err, ErrBack) {
		t.Fatalf("Esc 应返回：%v", err)
	}
	u, out = script("s3cr3t-value"+enter, ModeANSI)
	if s, _ := u.Input("密码", InputOptions{Secret: true}); s != "s3cr3t-value" || strings.Contains(out.String(), "s3cr3t") {
		t.Fatalf("隐藏输入不能回显：%q", out.String())
	}
	u, out = script("bad\n12\n", ModePlain)
	s, err := u.Input("数字", InputOptions{Validate: func(s string) error {
		if s != "12" {
			return errors.New("要 12")
		}
		return nil
	}})
	if err != nil || s != "12" || !strings.Contains(out.String(), "要 12") {
		t.Fatalf("校验：%q %v %q", s, err, out.String())
	}
}

func TestConfirm(t *testing.T) {
	for keys, want := range map[string]bool{"y": true, "N": false, enter: true} {
		u, _ := script(keys, ModeANSI)
		if got, err := u.Confirm("继续？", true); err != nil || got != want {
			t.Errorf("%q：%v %v", keys, got, err)
		}
	}
	u, _ := script("\nyes\n", ModePlain)
	if got, _ := u.Confirm("继续？", false); got {
		t.Fatal("编号模式回车取默认值")
	}
	if got, _ := u.Confirm("继续？", false); !got {
		t.Fatal("yes 应为是")
	}
}

func TestWidth(t *testing.T) {
	if Width("中文ab") != 6 {
		t.Fatal(Width("中文ab"))
	}
	if s := Truncate("中文中文中文", 7); Width(s) > 7 || !strings.HasSuffix(s, "…") {
		t.Fatalf("截断：%q", s)
	}
	if Pad("中", 4) != "中  " {
		t.Fatalf("补齐：%q", Pad("中", 4))
	}
	if Sanitize("a\x1b[31mb\n") != "a?[31mb?" {
		t.Fatalf("控制字符：%q", Sanitize("a\x1b[31mb\n"))
	}
	if Size(1536) != "1.5 KiB" || Size(10) != "10 B" {
		t.Fatal(Size(1536))
	}
	tbl := Table([][]string{{"名称", "x"}, {"a", "y"}}, 0)
	if tbl != "名称  x\na     y\n" {
		t.Fatalf("表格：%q", tbl)
	}
}

func TestLangDetect(t *testing.T) {
	t.Setenv("LEMUNI_LANG", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "en_US.UTF-8")
	if DetectLang() != LangEN {
		t.Fatal("en_US 应为英文")
	}
	t.Setenv("LANG", "zh_CN.UTF-8")
	if DetectLang() != LangZH {
		t.Fatal("zh_CN 应为中文")
	}
	t.Setenv("LC_ALL", "C")
	if DetectLang() != LangZH {
		t.Fatal("C 时跳过，取 LANG")
	}
	t.Setenv("LEMUNI_LANG", "en")
	if DetectLang() != LangEN {
		t.Fatal("LEMUNI_LANG 优先")
	}
	u, _ := script("", ModePlain)
	u.lang = LangEN
	if u.T("中", "en") != "en" {
		t.Fatal("T")
	}
}

func TestQRRenderAndImageRoundTrip(t *testing.T) {
	text := "otpauth://totp/LemuniDrive:admin?secret=JBSWY3DPEHPK3PXP&issuer=LemuniDrive"
	s, err := RenderQR(text, false)
	if err != nil {
		t.Fatal(err)
	}
	code, _ := qr.Encode(text, qr.M)
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) != (code.Size+4+1)/2 || Width(lines[0]) != code.Size+4 {
		t.Fatalf("尺寸不对：%d 行，宽 %d，模块 %d", len(lines), Width(lines[0]), code.Size)
	}
	ansi, _ := RenderQR(text, true)
	if !strings.Contains(ansi, "\x1b[") || !strings.Contains(ansi, "▀") {
		t.Fatal("ANSI 二维码应使用颜色与半块字符")
	}
	// 生成 PNG 再识别回来，模块必须完全一致
	png := code.PNG()
	url := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	size, black, err := QRFromImage(url)
	if err != nil || size != code.Size {
		t.Fatalf("识别失败：%d %v（期望 %d）", size, err, code.Size)
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if black(x, y) != code.Black(x, y) {
				t.Fatalf("模块 (%d,%d) 不一致", x, y)
			}
		}
	}
	if _, _, err := QRFromImage("data:text/html;base64,PGI+"); err == nil {
		t.Fatal("非图片应拒绝")
	}
	if _, _, err := QRFromImage("https://example.com/a.png"); err == nil {
		t.Fatal("非 data: 地址应拒绝")
	}
}

func TestDriverForm(t *testing.T) {
	d := &vfs.DriverInfo{ID: "x", Fields: []vfs.Field{
		{Key: "mode", Label: "方式", Type: "select", Options: []vfs.Option{{Value: "a", Label: "甲"}, {Value: "b", Label: "乙"}}},
		{Key: "host", Label: "地址", Type: "text", Required: true, ShowIf: map[string]any{"mode": "b"}, Endpoint: true},
		{Key: "secret", Label: "密钥", Type: "password", Secret: true, Required: true},
		{Key: "tls", Label: "TLS", Type: "bool", Default: true},
		{Key: "cookie", Label: "Cookie", Type: "text", FromAuth: true},
		{Key: "port", Label: "端口", Type: "number", Advanced: true},
	}}
	// 选「乙」→ 显示 host；密钥；TLS 回车取默认；问高级选项 → 是；端口 22
	u, out := script(down+enter+"h.example.com"+enter+"k3y"+enter+enter+"y"+"22"+enter, ModeANSI)
	cfg, err := u.DriverForm(d, FormOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"mode": "b", "host": "h.example.com", "secret": "k3y", "tls": true, "port": int64(22)}
	b1, _ := json.Marshal(cfg)
	b2, _ := json.Marshal(want)
	if string(b1) != string(b2) {
		t.Fatalf("表单结果 %s，期望 %s", b1, b2)
	}
	if strings.Contains(out.String(), "k3y") {
		t.Fatal("密钥不能回显")
	}
	// 编辑：只返回改动的字段；密钥留空保持
	existing := map[string]any{"mode": "a", "secret": map[string]any{"set": true}, "tls": true}
	u, _ = script(enter+enter+"n"+"n", ModeANSI)
	cfg, err = u.DriverForm(d, FormOptions{Existing: existing})
	if err != nil || len(cfg) != 1 || cfg["tls"] != false {
		t.Fatalf("编辑应只返回改动的 tls：%v %v", cfg, err)
	}
	// 编辑时改了端点字段，密钥必须重新输入
	existing = map[string]any{"mode": "b", "host": "old", "secret": map[string]any{"set": true}, "tls": true}
	u, out = script(enter+"new"+enter+enter+"k2"+enter+enter+"n", ModeANSI)
	cfg, err = u.DriverForm(d, FormOptions{Existing: existing})
	if err != nil || cfg["host"] != "new" || cfg["secret"] != "k2" || !strings.Contains(out.String(), "地址已修改") {
		t.Fatalf("端点变更：%v %v", cfg, err)
	}
}

// fakeLogin 是交互授权的假接口：第一次轮询「已扫码」，第二次完成。
func fakeLogin(t *testing.T, img bool) *httptest.Server {
	var mu sync.Mutex
	polls := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		step := vfs.AuthStep{Kind: "qrcode", QRContent: "https://example.com/qr?x=1", Status: "waiting_scan", PollAfter: time.Millisecond}
		if img {
			code, _ := qr.Encode("hello", qr.M)
			step.QRContent, step.QRImage = "", "data:image/png;base64,"+base64.StdEncoding.EncodeToString(code.PNG())
		}
		switch r.URL.Path {
		case "/api/v1/storages/login/start":
		case "/api/v1/storages/login/poll":
			polls++
			if polls == 1 {
				step.Status = "scanned"
			} else {
				step = vfs.AuthStep{Kind: "done"}
			}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"session": "sess-1", "step": step})
	}))
}

func TestRunLogin(t *testing.T) {
	for _, img := range []bool{false, true} {
		srv := fakeLogin(t, img)
		c := cliclient.NewHTTP(srv.Client(), srv.URL)
		u, out := script("", ModePlain)
		sess, err := u.RunLogin(context.Background(), c, 0, "baidu", map[string]any{})
		srv.Close()
		if err != nil || sess != "sess-1" {
			t.Fatalf("授权：%q %v", sess, err)
		}
		if !strings.Contains(out.String(), "█") || !strings.Contains(out.String(), "已扫码") || !strings.Contains(out.String(), "授权成功") {
			t.Fatalf("输出不对：%q", out.String())
		}
	}
}

func TestWaitOrCancel(t *testing.T) {
	u, _ := script(esc, ModeANSI)
	if err := u.WaitOrCancel(context.Background(), time.Second); !errors.Is(err, ErrBack) {
		t.Fatalf("Esc 应取消：%v", err)
	}
	u, _ = script("", ModeANSI)
	start := time.Now()
	if err := u.WaitOrCancel(context.Background(), 50*time.Millisecond); !errors.Is(err, ErrInterrupt) && err != nil {
		t.Fatal(err)
	}
	_ = start
}

// fakeDaemon 是菜单测试用的假接口。
func fakeDaemon(t *testing.T) (*httptest.Server, *[]string) {
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/info":
			_, _ = w.Write([]byte(`{"version":"1.2.3","os":"linux","arch":"amd64","capabilities":["mounts"]}`))
		case "/api/v1/storages":
			_, _ = w.Write([]byte(`{"items":[{"id":1,"name":"oss-prod","driver":"oss","status":"ok"}]}`))
		case "/api/v1/remotes", "/api/v1/mounts", "/api/v1/tasks", "/api/v1/me/tokens":
			_, _ = w.Write([]byte(`{"items":[]}`))
		case "/api/v1/server":
			_, _ = w.Write([]byte(`{"enabled":false,"running":false,"listen":"127.0.0.1:7800","trusted_proxies":[]}`))
		case "/api/v1/update":
			_, _ = w.Write([]byte(`{"current":"1.2.3","latest":"1.3.0","available":true}`))
		case "/api/v1/shares/inspect":
			var in struct {
				Password string `json:"password"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in.Password != "abcd" {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"error":{"code":"share_password_required","message":"请输入提取码"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"provider":"baidu","provider_name":"百度网盘","link":"https://pan.baidu.com/s/1x","info":{"title":"资料","file_count":-1,"total_size":-1},
"path":"/","entries":[{"path":"/视频","name":"视频","is_dir":true,"size":-1},{"path":"/a.pdf","name":"a.pdf","size":100}],"stats":{"files":1,"dirs":1,"size":100},
"opened_via":"bd","can_save_to":["bd"]}`))
		case "/api/v1/shares/save":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			calls = append(calls, "BODY "+string(body))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"task":{"id":"T9","state":"queued","spec":{"kind":"share_save"}}}`))
		case "/api/v1/fs/list":
			if r.URL.Query().Get("path") == "/" {
				_, _ = w.Write([]byte(`{"items":[{"path":"/oss-prod","name":"oss-prod","is_dir":true,"kind":"storage","driver":"oss"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"items":[{"path":"/oss-prod/a.zip","name":"a.zip","is_dir":false,"size":2048}]}`))
			}
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"不存在"}}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestMenuScript(t *testing.T) {
	srv, calls := fakeDaemon(t)
	c := cliclient.NewHTTP(srv.Client(), srv.URL)
	// 概况 → 回车继续 → 浏览文件（第 3 项）→ 进入 oss-prod → Esc 返回上级 → Esc 回主菜单 → 退出（End + 回车）
	keys := enter + enter + "3" + enter + down + down + down + enter + esc + esc + "\x1b[F" + enter
	u, out := script(keys, ModeANSI)
	if err := RunMenu(context.Background(), u, c, Hooks{}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"运行中", "1.2.3", "有新版本", "存储：1 个", "/oss-prod", "a.zip"} {
		if !strings.Contains(s, want) {
			t.Errorf("菜单输出缺少 %q", want)
		}
	}
	joined := strings.Join(*calls, "\n")
	if !strings.Contains(joined, "GET /api/v1/fs/list") {
		t.Errorf("应列目录：%s", joined)
	}
}

func TestMenuPlainNarrow(t *testing.T) {
	srv, _ := fakeDaemon(t)
	c := cliclient.NewHTTP(srv.Client(), srv.URL)
	out := &bytes.Buffer{}
	u := New(Options{In: strings.NewReader("1\n\n13\n"), Out: out, Mode: ModePlain, Lang: LangEN, Size: func() (int, int) { return 60, 20 }})
	if err := RunMenu(context.Background(), u, c, Hooks{}); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if Width(line) > 60 {
			t.Errorf("60 列终端里有超宽的行：%q", line)
		}
	}
	if !strings.Contains(out.String(), "Overview") || !strings.Contains(out.String(), "Daemon: running") {
		t.Fatalf("英文菜单输出不对：%q", out.String())
	}
}
