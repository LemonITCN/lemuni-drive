package clientupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/selfupdate"
)

// TestMain 让测试程序自己充当「新版本的内核」：设置了 LEMUNI_CU_FAKE_VERSION 且参数是 version 时打印版本号后退出。
func TestMain(m *testing.M) {
	if v := os.Getenv("LEMUNI_CU_FAKE_VERSION"); v != "" && len(os.Args) > 1 && os.Args[1] == "version" {
		_, _ = os.Stdout.WriteString("LemuniDrive " + v + " test " + runtime.GOOS + "/" + runtime.GOARCH + "\n")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestPackageName(t *testing.T) {
	cases := map[[3]string]string{
		{KindAppBundle, "1.2.3", "arm64"}:  "LemuniDrive-1.2.3-macos-universal.dmg",
		{KindAppBundle, "v1.2.3", "amd64"}: "LemuniDrive-1.2.3-macos-universal.dmg",
		{KindInstaller, "1.2.3", "amd64"}:  "LemuniDrive-1.2.3-windows-x64-setup.exe",
		{KindInstaller, "1.2.3", "arm64"}:  "LemuniDrive-1.2.3-windows-arm64-setup.exe",
		{KindPortable, "1.2.3", "amd64"}:   "LemuniDrive-1.2.3-windows-x64-portable.zip",
		{KindDeb, "1.2.3", "amd64"}:        "lemuni-drive_1.2.3_amd64.deb",
		{KindDeb, "1.2.3-rc.1", "arm64"}:   "lemuni-drive_1.2.3~rc.1_arm64.deb",
		{KindRPM, "1.2.3", "arm64"}:        "lemuni-drive-1.2.3-1.aarch64.rpm",
		{KindAppImage, "1.2.3", "amd64"}:   "LemuniDrive-1.2.3-linux-x86_64.AppImage",
		{KindAppImage, "1.2.3", "386"}:     "",
		{"tarball", "1.2.3", "amd64"}:      "",
	}
	for in, want := range cases {
		if got := PackageName(in[0], in[1], in[2]); got != want {
			t.Errorf("PackageName%v = %q，期望 %q", in, got, want)
		}
	}
}

// ---------- 假的发布源（GitHub 与官网镜像） ----------

type source struct {
	srv         *httptest.Server
	ver         string
	files       map[string][]byte // GitHub 上的文件
	portalFiles map[string][]byte // 官网镜像上的文件（nil 表示官网 404）
	ghHits      atomic.Int64
	portalHits  atomic.Int64
	fetched     sync.Map // 被下载过的文件名
}

func newSource(t *testing.T, ver string, files map[string][]byte) *source {
	t.Helper()
	s := &source{ver: ver, files: files}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api":
			var as []map[string]any
			for n, b := range s.files {
				as = append(as, map[string]any{"name": n, "size": len(b), "browser_download_url": s.srv.URL + "/gh/" + n})
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{{"tag_name": "v" + s.ver, "body": "说明", "html_url": s.srv.URL + "/tag",
				"published_at": "2026-12-05T00:00:00Z", "assets": as}})
		case strings.HasPrefix(r.URL.Path, "/gh/"):
			s.ghHits.Add(1)
			s.fetched.Store(strings.TrimPrefix(r.URL.Path, "/gh/"), true)
			if b, ok := s.files[strings.TrimPrefix(r.URL.Path, "/gh/")]; ok {
				_, _ = w.Write(b)
				return
			}
			http.NotFound(w, r)
		case r.URL.Path == "/releases/current.json":
			if s.portalFiles == nil {
				http.NotFound(w, r)
				return
			}
			var fs []map[string]any
			for n, b := range s.files { // current.json 列的是完整清单，镜像上的文件可能缺
				fs = append(fs, map[string]any{"name": n, "size": len(b)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"version": s.ver, "tag": "v" + s.ver, "dir": s.ver + "/", "notes": "官网说明", "files": fs})
		case strings.HasPrefix(r.URL.Path, "/releases/"+s.ver+"/"):
			s.portalHits.Add(1)
			if b, ok := s.portalFiles[strings.TrimPrefix(r.URL.Path, "/releases/"+s.ver+"/")]; ok {
				_, _ = w.Write(b)
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

type keys struct {
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

func newKeys(t *testing.T) keys {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return keys{pub, priv}
}

func sumLine(name string, b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]) + "  " + name + "\n"
}

// signed 生成带签名清单的发布文件。
func (k keys) signed(pkgs map[string][]byte) map[string][]byte {
	files := map[string][]byte{}
	var sums string
	for n, b := range pkgs {
		files[n] = b
		sums += sumLine(n, b)
	}
	files[selfupdate.SumsName] = []byte(sums)
	files[selfupdate.SigName] = selfupdate.SignSums(k.priv, []byte(sums))
	return files
}

func zipOf(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(body)
	}
	_ = zw.Close()
	return buf.Bytes()
}

func selfBinary(t *testing.T) []byte {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// winInstall 在临时目录里摆出 Windows 免安装版的程序目录，返回内核路径。
func winInstall(t *testing.T, installer bool) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "LemuniDrive")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for n, body := range map[string]string{"LemuniDrive.exe": "old-ui", "lemuni-drive-core.exe": "old-core"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if installer {
		_ = os.WriteFile(filepath.Join(dir, "unins000.exe"), []byte("x"), 0o755)
	}
	return filepath.Join(dir, "lemuni-drive-core.exe")
}

type harness struct {
	svc      *Service
	src      *source
	data     string
	spawned  [][]string
	shutdown atomic.Int64
	mu       sync.Mutex
}

func newHarness(t *testing.T, src *source, pub ed25519.PublicKey, goos, exe string) *harness {
	t.Helper()
	h := &harness{src: src, data: t.TempDir()}
	u := &selfupdate.Updater{APIURL: src.srv.URL + "/api", PortalBase: src.srv.URL + "/releases/", Client: src.srv.Client(),
		PublicKey: pub, Current: "0.1.0", GOOS: goos, GOARCH: "amd64"}
	h.svc = New(Options{Updater: u, DataDir: h.data, Exe: exe, GOOS: goos, GOARCH: "amd64", ShutdownDelay: time.Millisecond,
		Shutdown: func() { h.shutdown.Add(1) },
		Spawn: func(exe string, args ...string) error {
			h.mu.Lock()
			h.spawned = append(h.spawned, append([]string{exe}, args...))
			h.mu.Unlock()
			return nil
		}})
	return h
}

func (h *harness) waitDownload(t *testing.T, req api.ClientUpdateRequest) api.ClientUpdateInfo {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		info := h.svc.Info(context.Background(), req)
		h.svc.mu.Lock()
		st := h.svc.dl
		h.svc.mu.Unlock()
		if st.State != "downloading" {
			info.Download = st
			return info
		}
		if time.Now().After(deadline) {
			t.Fatal("下载超时")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 免安装版（Windows zip）完整走一遍：检查 → 下载（官网缺文件回退 GitHub）→ 验签 → apply 启动替换程序 → 替换程序整目录换掉 → 结果回传。
// 替换逻辑与系统无关（只是解压、核对、改名），所以在任何系统上都能跑。
func TestPortableEndToEnd(t *testing.T) {
	k := newKeys(t)
	pkgName := PackageName(KindPortable, "0.2.0", "amd64")
	zipData := zipOf(t, map[string][]byte{
		"LemuniDrive-0.2.0-windows-x64/LemuniDrive.exe":       []byte("new-ui"),
		"LemuniDrive-0.2.0-windows-x64/lemuni-drive-core.exe": selfBinary(t),
		"LemuniDrive-0.2.0-windows-x64/bin/lemuni-drive.cmd":  []byte("@echo off"),
	})
	files := k.signed(map[string][]byte{pkgName: zipData, "lemuni-drive-0.2.0-linux-amd64.tar.gz": []byte("other")})
	src := newSource(t, "0.2.0", files)
	src.portalFiles = map[string][]byte{selfupdate.SumsName: files[selfupdate.SumsName], selfupdate.SigName: files[selfupdate.SigName]} // 镜像缺安装包
	exe := winInstall(t, false)
	h := newHarness(t, src, k.pub, "windows", exe)
	req := api.ClientUpdateRequest{PID: 0}

	info, err := h.svc.Check(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Available || !info.CanInstall || info.Kind != KindPortable || info.Asset != pkgName || info.Action != ActionRestart || info.Notes != "官网说明" {
		t.Fatalf("检查结果：%+v", info)
	}
	if _, err := h.svc.Download(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	info = h.waitDownload(t, req)
	if info.Download.State != "ready" || info.Download.Done != int64(len(zipData)) {
		t.Fatalf("下载状态：%+v", info.Download)
	}
	if src.portalHits.Load() < 3 || src.ghHits.Load() != 1 {
		t.Fatalf("清单从官网取、安装包回退 GitHub：官网 %d 次、GitHub %d 次", src.portalHits.Load(), src.ghHits.Load())
	}
	res, err := h.svc.Apply(context.Background(), req)
	if err != nil || res.Action != ActionQuit || res.Version != "0.2.0" {
		t.Fatalf("apply：%+v %v", res, err)
	}
	time.Sleep(50 * time.Millisecond)
	if h.shutdown.Load() != 1 || len(h.spawned) != 1 {
		t.Fatalf("应启动替换程序并让守护进程退出：%d %v", h.shutdown.Load(), h.spawned)
	}
	args := h.spawned[0]
	if !strings.HasPrefix(args[0], filepath.Join(h.data, "update", helperPrefix)) || args[1] != "desktop-update" {
		t.Fatalf("替换程序应拷到数据目录里：%v", args)
	}
	// 在本进程里按同样的参数跑替换程序
	t.Setenv("LEMUNI_CU_FAKE_VERSION", "0.2.0")
	hp, err := parseHelperArgs(args[2:])
	if err != nil {
		t.Fatal(err)
	}
	hp.noRelaunch = true
	if err := hp.run(); err != nil {
		t.Fatalf("替换程序：%v", err)
	}
	dir := filepath.Dir(exe)
	if b, _ := os.ReadFile(filepath.Join(dir, "LemuniDrive.exe")); string(b) != "new-ui" {
		t.Fatalf("程序目录没有换成新版本：%q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "bin", "lemuni-drive.cmd")); err != nil {
		t.Fatal("新版本的其他文件应在")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), stagePrefix+"*")); len(left) != 0 {
		t.Fatalf("留下了临时目录：%v", left)
	}
	if _, err := os.Stat(filepath.Join(h.data, "update", pkgName)); !os.IsNotExist(err) {
		t.Fatal("装好后应删掉安装包")
	}
	// 新守护进程启动时读走结果
	svc2 := New(Options{Updater: &selfupdate.Updater{Current: "0.2.0"}, DataDir: h.data, Exe: exe, GOOS: "windows", GOARCH: "amd64"})
	if r := svc2.Info(context.Background(), req).LastResult; r == nil || !r.OK || r.From != "0.1.0" || r.To != "0.2.0" {
		t.Fatalf("上次结果：%+v", r)
	}
	if _, err := os.Stat(filepath.Join(h.data, "update", resultName)); !os.IsNotExist(err) {
		t.Fatal("结果读走后应删除")
	}
}

// 新内核报告的版本号不对：不替换，旧程序原样保留，结果记失败。
func TestPortableWrongVersionKeepsOld(t *testing.T) {
	k := newKeys(t)
	pkgName := PackageName(KindPortable, "0.2.0", "amd64")
	zipData := zipOf(t, map[string][]byte{"LemuniDrive.exe": []byte("new-ui"), "lemuni-drive-core.exe": selfBinary(t)})
	src := newSource(t, "0.2.0", k.signed(map[string][]byte{pkgName: zipData}))
	exe := winInstall(t, false)
	h := newHarness(t, src, k.pub, "windows", exe)
	req := api.ClientUpdateRequest{}
	if _, err := h.svc.Download(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if info := h.waitDownload(t, req); info.Download.State != "ready" {
		t.Fatalf("%+v", info.Download)
	}
	if _, err := h.svc.Apply(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LEMUNI_CU_FAKE_VERSION", "0.1.9")
	hp, err := parseHelperArgs(h.spawned[0][2:])
	if err != nil {
		t.Fatal(err)
	}
	hp.noRelaunch = true
	if err := hp.run(); err == nil || !strings.Contains(err.Error(), "版本") {
		t.Fatalf("版本不对应拒绝：%v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(exe), "LemuniDrive.exe")); string(b) != "old-ui" {
		t.Fatal("失败时旧程序应原样保留")
	}
	b, _ := os.ReadFile(filepath.Join(h.data, "update", resultName))
	var r api.ClientUpdateResult
	if json.Unmarshal(b, &r) != nil || r.OK || r.Message == "" {
		t.Fatalf("应记下失败原因：%s", b)
	}
}

// 签名清单是别人签的：下载失败、不留下任何安装包，也不能 apply。
func TestDownloadRejectsBadSignature(t *testing.T) {
	k, other := newKeys(t), newKeys(t)
	pkgName := PackageName(KindPortable, "0.2.0", "amd64")
	files := other.signed(map[string][]byte{pkgName: []byte("evil")})
	src := newSource(t, "0.2.0", files)
	h := newHarness(t, src, k.pub, "windows", winInstall(t, false))
	req := api.ClientUpdateRequest{}
	if _, err := h.svc.Download(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	info := h.waitDownload(t, req)
	if info.Download.State != "failed" || !strings.Contains(info.Download.Error, "签名") {
		t.Fatalf("验签失败应拒绝：%+v", info.Download)
	}
	if _, err := os.Stat(filepath.Join(h.data, "update", pkgName)); !os.IsNotExist(err) {
		t.Fatal("验签失败不能留下安装包")
	}
	if _, err := h.svc.Apply(context.Background(), req); err == nil {
		t.Fatal("没有校验过的安装包不能 apply")
	}
	if _, ok := src.fetched.Load(pkgName); ok {
		t.Fatal("验签失败时不应下载安装包")
	}
}

// 清单与签名是真的，但安装包被换了：哈希不符，拒绝。
func TestDownloadRejectsHashMismatch(t *testing.T) {
	k := newKeys(t)
	pkgName := PackageName(KindPortable, "0.2.0", "amd64")
	files := k.signed(map[string][]byte{pkgName: []byte("good")})
	files[pkgName] = []byte("evil")
	src := newSource(t, "0.2.0", files)
	h := newHarness(t, src, k.pub, "windows", winInstall(t, false))
	req := api.ClientUpdateRequest{}
	if _, err := h.svc.Download(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if info := h.waitDownload(t, req); info.Download.State != "failed" || !strings.Contains(info.Download.Error, "SHA-256") {
		t.Fatalf("哈希不符应拒绝：%+v", info.Download)
	}
	if entries, _ := os.ReadDir(filepath.Join(h.data, "update")); len(entries) != 0 {
		t.Fatalf("不能留下文件：%v", entries)
	}
}

// 下载后安装包被改动：apply 时再核对一次，拒绝并删除。
func TestApplyRejectsTamperedPackage(t *testing.T) {
	k := newKeys(t)
	pkgName := PackageName(KindPortable, "0.2.0", "amd64")
	src := newSource(t, "0.2.0", k.signed(map[string][]byte{pkgName: []byte("good")}))
	h := newHarness(t, src, k.pub, "windows", winInstall(t, false))
	req := api.ClientUpdateRequest{}
	_, _ = h.svc.Download(context.Background(), req)
	h.waitDownload(t, req)
	if err := os.WriteFile(filepath.Join(h.data, "update", pkgName), []byte("evil"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Apply(context.Background(), req); err == nil || !strings.Contains(err.Error(), "改动") {
		t.Fatalf("应拒绝：%v", err)
	}
	if len(h.spawned) != 0 || h.shutdown.Load() != 0 {
		t.Fatal("拒绝时不能启动替换程序")
	}
}

// deb：下载校验后只给出包管理器命令，不启动替换程序，守护进程不退出。
func TestApplyDebIsManual(t *testing.T) {
	k := newKeys(t)
	pkgName := PackageName(KindDeb, "0.2.0", "amd64")
	src := newSource(t, "0.2.0", k.signed(map[string][]byte{pkgName: []byte("deb")}))
	exe := filepath.Join(t.TempDir(), "lemuni-drive-core")
	_ = os.WriteFile(exe, []byte("x"), 0o755)
	h := newHarness(t, src, k.pub, "linux", exe)
	req := api.ClientUpdateRequest{Kind: KindDeb}
	info, err := h.svc.Check(context.Background(), req)
	if err != nil || info.Action != ActionManual || !info.CanInstall {
		t.Fatalf("%+v %v", info, err)
	}
	_, _ = h.svc.Download(context.Background(), req)
	h.waitDownload(t, req)
	res, err := h.svc.Apply(context.Background(), req)
	if err != nil || res.Action != ActionManual || !strings.Contains(res.Command, pkgName) || !strings.HasPrefix(res.Command, "sudo ") {
		t.Fatalf("%+v %v", res, err)
	}
	if len(h.spawned) != 0 || h.shutdown.Load() != 0 {
		t.Fatal("deb 不启动替换程序")
	}
}

func TestPlanDetect(t *testing.T) {
	k := newKeys(t)
	src := newSource(t, "0.2.0", k.signed(map[string][]byte{}))
	ctx := context.Background()

	// macOS：.app 里的内核
	app := filepath.Join(t.TempDir(), "LemuniDrive.app")
	core := filepath.Join(app, "Contents", "Helpers", "lemuni-drive-core")
	_ = os.MkdirAll(filepath.Dir(core), 0o755)
	_ = os.WriteFile(core, []byte("x"), 0o755)
	h := newHarness(t, src, k.pub, "darwin", core)
	p := h.svc.plan(api.ClientUpdateRequest{}, "0.2.0")
	if p.reason != "" || p.kind != KindAppBundle || p.asset != "LemuniDrive-0.2.0-macos-universal.dmg" || realPath(p.target) != realPath(app) {
		t.Fatalf("macOS：%+v", p)
	}
	// 开发版：内核不在 .app 里
	dev := filepath.Join(t.TempDir(), "lemuni-drive-core")
	_ = os.WriteFile(dev, []byte("x"), 0o755)
	if p := newHarness(t, src, k.pub, "darwin", dev).svc.plan(api.ClientUpdateRequest{}, "0.2.0"); p.reason == "" {
		t.Fatal("开发版应给出原因")
	}
	// 另外安装的无头版
	cli := filepath.Join(t.TempDir(), "lemuni-drive")
	_ = os.WriteFile(cli, []byte("x"), 0o755)
	if p := newHarness(t, src, k.pub, "darwin", cli).svc.plan(api.ClientUpdateRequest{}, "0.2.0"); !strings.Contains(p.reason, "lemuni-drive update") {
		t.Fatalf("另外安装的内核：%+v", p)
	}
	// Windows：有 unins000.exe 是安装版
	if p := newHarness(t, src, k.pub, "windows", winInstall(t, true)).svc.plan(api.ClientUpdateRequest{}, "0.2.0"); p.kind != KindInstaller || p.reason != "" ||
		p.asset != "LemuniDrive-0.2.0-windows-x64-setup.exe" || !strings.HasSuffix(p.relaunch, "LemuniDrive.exe") {
		t.Fatalf("Windows 安装版：%+v", p)
	}
	if p := newHarness(t, src, k.pub, "windows", winInstall(t, false)).svc.plan(api.ClientUpdateRequest{}, "0.2.0"); p.kind != KindPortable {
		t.Fatalf("Windows 免安装版：%+v", p)
	}
	// Linux AppImage：界面传来 .AppImage 路径
	img := filepath.Join(t.TempDir(), "LemuniDrive-0.1.0-linux-x86_64.AppImage")
	_ = os.WriteFile(img, []byte("x"), 0o755)
	lcore := filepath.Join(t.TempDir(), "opt", "lemuni-drive", "lemuni-drive-core")
	_ = os.MkdirAll(filepath.Dir(lcore), 0o755)
	_ = os.WriteFile(lcore, []byte("x"), 0o755)
	lh := newHarness(t, src, k.pub, "linux", lcore)
	if p := lh.svc.plan(api.ClientUpdateRequest{AppImage: img}, "0.2.0"); p.kind != KindAppImage || p.reason != "" || realPath(p.target) != realPath(img) ||
		p.asset != "LemuniDrive-0.2.0-linux-x86_64.AppImage" {
		t.Fatalf("AppImage：%+v", p)
	}
	t.Setenv("APPIMAGE", "")
	if p := lh.svc.plan(api.ClientUpdateRequest{}, "0.2.0"); p.reason == "" {
		t.Fatal("不在 AppImage 里运行应给出原因")
	}
	// 安装方式与系统不符
	if p := lh.svc.plan(api.ClientUpdateRequest{Kind: KindAppBundle}, "0.2.0"); p.reason == "" {
		t.Fatal("安装方式与系统不符应给出原因")
	}
	// 发布里没有本机的安装包
	info, _ := h.svc.Check(ctx, api.ClientUpdateRequest{})
	if info.CanInstall || !strings.Contains(info.Reason, "安装包") {
		t.Fatalf("没有安装包：%+v", info)
	}
}

func TestHelperRejects(t *testing.T) {
	data := t.TempDir()
	pkg := filepath.Join(data, "p.zip")
	_ = os.WriteFile(pkg, []byte("x"), 0o600)
	target := filepath.Join(t.TempDir(), "app")
	base := []string{"--data", data, "--kind", KindPortable, "--package", pkg, "--target", target}
	h, err := parseHelperArgs(append(base, "--sha256", strings.Repeat("0", 64), "--version", "0.2.0", "--from", "0.1.0"))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.install(); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("哈希不对应拒绝：%v", err)
	}
	h, _ = parseHelperArgs(append(base, "--sha256", strings.Repeat("0", 64), "--version", "0.1.0", "--from", "0.1.0"))
	if err := h.install(); err == nil || !strings.Contains(err.Error(), "降级") {
		t.Fatalf("同版本应拒绝：%v", err)
	}
	if _, err := parseHelperArgs([]string{"--data", "rel", "--kind", "x", "--package", "/p", "--sha256", "x", "--version", "1", "--target", "/t"}); err == nil {
		t.Fatal("相对路径应拒绝")
	}
	if _, err := parseHelperArgs([]string{"--data", data}); err == nil {
		t.Fatal("缺参数应拒绝")
	}
}

func TestExtractZipRejectsUnsafe(t *testing.T) {
	for _, name := range []string{"../evil", "/abs", "a/../../evil"} {
		p := filepath.Join(t.TempDir(), "x.zip")
		_ = os.WriteFile(p, zipOf(t, map[string][]byte{name: []byte("x")}), 0o600)
		if err := extractZip(p, filepath.Join(t.TempDir(), "out")); err == nil {
			t.Errorf("应拒绝 %q", name)
		}
	}
}

func TestParseDesignatedRequirement(t *testing.T) {
	out := "Executable=/Applications/LemuniDrive.app/Contents/MacOS/LemuniDrive\n# designated => identifier \"cn.lemonit.lemunidrive\" and certificate leaf = H\"abc\"\n"
	if got := parseDesignatedRequirement(out); got != `identifier "cn.lemonit.lemunidrive" and certificate leaf = H"abc"` {
		t.Fatal(got)
	}
	if parseDesignatedRequirement("nothing") != "" {
		t.Fatal("没有要求时应为空")
	}
}

func TestInstallerArgs(t *testing.T) {
	a := strings.Join(installerArgs(`C:\x\update-setup.log`), " ")
	for _, want := range []string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/CLOSEAPPLICATIONS", "/MERGETASKS=!winfsp", `/LOG=C:\x\update-setup.log`} {
		if !strings.Contains(a, want) {
			t.Errorf("缺少 %s", want)
		}
	}
}
