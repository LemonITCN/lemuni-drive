// Package clientupdate 实现桌面客户端（macOS / Windows / Linux 图形版）的整包升级（docs/desktop.md §10，spec §16）。
//
// 守护进程（客户端安装包里的 lemuni-drive-core）负责检查、下载、验签与核对 SHA-256，界面只显示进度与按钮：
//
//   - 检查：与无头版共用同一个 selfupdate.Updater（官网镜像与 GitHub 两边都查、取较新，结果缓存，每天自动检查一次并发
//     update.available）；再按这台电脑的安装方式与架构算出要用哪个安装包（PackageName，与 release.yml 发布的文件名一致）。
//   - 下载：先取 SHA256SUMS 与 SHA256SUMS.sig 用内置 Ed25519 公钥验签，再在后台下载安装包到 <数据目录>/update/，
//     边下边算 SHA-256，与签名清单一致才留下（verified.json 记下文件名、版本与哈希）。官网的文件下载失败时改从 GitHub 下载。
//   - 安装：再核对一次安装包，把自己（内核）拷到 <数据目录>/update/helper-*/ 当替换程序独立启动，告诉界面立即退出，
//     守护进程随后正常退出（卸载挂载、停任务）；替换程序等两者退出后安装并重新打开界面（helper.go），界面再拉起新内核的守护进程。
//     deb / rpm 只下载校验，给出包管理器命令。
//
// 不接受降级与同版本；任何一步失败都保留原程序，结果写 <数据目录>/update/last.json，新守护进程启动时读走并在接口里带回。
package clientupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/selfupdate"
)

// 安装方式。
const (
	KindAppBundle = "app_bundle" // macOS：LemuniDrive.app（DMG 里拖进「应用程序」）
	KindInstaller = "installer"  // Windows：安装程序装的（程序目录里有 Inno Setup 的 unins000.exe）
	KindPortable  = "portable"   // Windows：免安装 zip 解压的
	KindDeb       = "deb"        // Linux：deb 包（/opt/lemuni-drive，给出包管理器命令）
	KindRPM       = "rpm"        // Linux：rpm 包（同上）
	KindAppImage  = "appimage"   // Linux：AppImage（替换 .AppImage 文件）
)

// 安装动作。
const (
	ActionRestart = "restart" // 自动替换后重新打开
	ActionManual  = "manual"  // 下载校验后给出命令，用户自己用包管理器安装
	ActionQuit    = "quit"    // apply 的返回：替换程序已启动，界面立即退出
)

// EventClientUpdate 是下载状态变化时发的事件（数据为 api.ClientUpdateDownload）。
const EventClientUpdate = "client.update"

const (
	dirName      = "update"
	manifestName = "verified.json" // 已下载并校验过的安装包
	resultName   = "last.json"     // 替换程序写下的结果，守护进程下次启动时读走
	lockName     = "helper.lock"   // 同一时间只运行一个替换程序
	helperPrefix = "helper-"

	maxPackage = 2 << 30
	maxSums    = 1 << 20
	maxSig     = 4 << 10

	// CoreName 是客户端安装包里内核的程序名（Windows 加 .exe）。
	CoreName = "lemuni-drive-core"
	// UIName 是界面程序名（Windows 加 .exe）。
	UIName        = "LemuniDrive"
	appBundleName = "LemuniDrive.app"
	// appImageCore 是 AppImage 里内核的相对路径（scripts/build-linux-gui.sh 的 /opt/lemuni-drive 布局）。
	appImageCore = "opt/lemuni-drive/" + CoreName
	// linuxOptDir 是 deb / rpm 的安装目录。
	linuxOptDir = "/opt/lemuni-drive"
	stagePrefix = ".LemuniDrive-update-"
)

// PackageName 返回某个安装方式、版本、架构的客户端安装包文件名（与 .github/workflows/release.yml 发布、并进签名清单
// SHA256SUMS 的文件名一致，docs/desktop.md §10）；没有这种安装包或这个架构时为空。
func PackageName(kind, ver, goarch string) string {
	ver = strings.TrimPrefix(ver, "v")
	if ver == "" || (goarch != "amd64" && goarch != "arm64") {
		return ""
	}
	win := map[string]string{"amd64": "x64", "arm64": "arm64"}[goarch]
	lin := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[goarch]
	deb := goarch
	pkgv := strings.ReplaceAll(ver, "-", "~") // deb / rpm 的版本号不能带 -（scripts/build-linux-gui.sh）
	switch kind {
	case KindAppBundle:
		return "LemuniDrive-" + ver + "-macos-universal.dmg"
	case KindInstaller:
		return "LemuniDrive-" + ver + "-windows-" + win + "-setup.exe"
	case KindPortable:
		return "LemuniDrive-" + ver + "-windows-" + win + "-portable.zip"
	case KindDeb:
		return "lemuni-drive_" + pkgv + "_" + deb + ".deb"
	case KindRPM:
		return "lemuni-drive-" + pkgv + "-1." + lin + ".rpm"
	case KindAppImage:
		return "LemuniDrive-" + ver + "-linux-" + lin + ".AppImage"
	}
	return ""
}

// kindFits 安装方式与系统相符。
func kindFits(kind, goos string) bool {
	switch goos {
	case "darwin":
		return kind == KindAppBundle
	case "windows":
		return kind == KindInstaller || kind == KindPortable
	case "linux":
		return kind == KindDeb || kind == KindRPM || kind == KindAppImage
	}
	return false
}

// Options 是 Service 的依赖。测试可换掉平台、程序路径与重新打开等行为。
type Options struct {
	// Updater 与无头版升级共用（检查结果缓存在它里面）。
	Updater *selfupdate.Updater
	// Check 立即联网检查（selfupdate.Manager.Check，会发 update.available）；为 nil 时直接调 Updater.Check。
	Check func(ctx context.Context) error
	// DataDir 数据目录（下载到 <数据目录>/update/）。
	DataDir string
	Events  engine.Events
	// Shutdown 让守护进程正常退出（apply 启动替换程序后调用）。
	Shutdown func()
	Log      *slog.Logger
	// Exe 内核程序路径（空为本进程的可执行文件），据此推出安装位置。
	Exe string
	// GOOS、GOARCH 平台（空为本机）。
	GOOS, GOARCH string
	// DpkgList deb 安装的标志文件（空为 /var/lib/dpkg/info/lemuni-drive.list）。
	DpkgList string
	// ShutdownDelay apply 返回后多久让守护进程退出（让响应先送达），默认 1.5 秒。
	ShutdownDelay time.Duration
	// Spawn 启动替换程序（空为 selfupdate.SpawnDetached）。
	Spawn func(exe string, args ...string) error
}

// Service 实现 api.ClientUpdater 里的方法（由 selfupdate.Manager 的包装类型转调）。
type Service struct {
	o   Options
	dir string

	mu       sync.Mutex
	dl       api.ClientUpdateDownload
	cancel   context.CancelFunc
	lastEmit time.Time
	last     *api.ClientUpdateResult
	applying bool
}

// New 创建 Service，并读走替换程序上次留下的结果、清理用过的替换程序与过期的安装包。
func New(o Options) *Service {
	if o.Updater == nil {
		o.Updater = selfupdate.New()
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.GOARCH == "" {
		o.GOARCH = runtime.GOARCH
	}
	if o.DpkgList == "" {
		o.DpkgList = "/var/lib/dpkg/info/lemuni-drive.list"
	}
	if o.ShutdownDelay <= 0 {
		o.ShutdownDelay = 1500 * time.Millisecond
	}
	if o.Spawn == nil {
		o.Spawn = selfupdate.SpawnDetached
	}
	s := &Service{o: o, dir: filepath.Join(o.DataDir, dirName), dl: api.ClientUpdateDownload{State: "idle"}}
	s.startup()
	return s
}

func (s *Service) current() string { return s.o.Updater.Current }

// startup 读走替换程序上次留下的结果；清理用过的替换程序、没下完的文件与不再需要的安装包。
func (s *Service) startup() {
	if s.o.DataDir == "" {
		return
	}
	p := filepath.Join(s.dir, resultName)
	if b, err := os.ReadFile(p); err == nil {
		var r api.ClientUpdateResult
		if json.Unmarshal(b, &r) == nil && r.To != "" {
			s.last = &r
			if r.OK {
				s.o.Log.Info("客户端已更新", "from", r.From, "to", r.To)
			} else {
				s.o.Log.Warn("上次客户端更新没有完成", "version", r.To, "err", r.Message)
			}
		}
		_ = os.Remove(p)
	}
	m := s.manifest()
	if m != nil && selfupdate.Compare(m.Version, s.current()) <= 0 {
		m = nil
		_ = os.Remove(filepath.Join(s.dir, manifestName))
	}
	keep := ""
	if m != nil {
		keep = m.Name
		s.dl = api.ClientUpdateDownload{State: "ready", Version: m.Version, Name: m.Name, Done: m.Size, Total: m.Size}
	}
	s.prune(keep)
}

// prune 删掉更新目录里除 keep（已校验的安装包）、清单、结果与锁以外的东西。删不掉的（Windows 上还在运行的替换程序）留到下次。
func (s *Service) prune(keep string) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if name == manifestName || name == resultName || name == lockName || (keep != "" && name == keep) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(s.dir, name))
	}
}

// manifest 已下载并校验过的安装包（<数据目录>/update/verified.json）。
type manifest struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	At      int64  `json:"at"`
}

func (s *Service) manifest() *manifest {
	b, err := os.ReadFile(filepath.Join(s.dir, manifestName))
	if err != nil {
		return nil
	}
	var m manifest
	if json.Unmarshal(b, &m) != nil || m.Name == "" || m.Name != filepath.Base(m.Name) || strings.ContainsAny(m.Name, `/\`) || len(m.SHA256) != 64 {
		return nil
	}
	return &m
}

func (s *Service) dropDownload(m *manifest) {
	_ = os.Remove(filepath.Join(s.dir, manifestName))
	if m != nil {
		_ = os.Remove(filepath.Join(s.dir, m.Name))
	}
}

// ---------- 安装方式与位置 ----------

// plan 是这台电脑怎么在线安装。
type plan struct {
	kind     string
	asset    string // 安装包文件名（还不知道版本时为空）
	target   string // 要替换的：LemuniDrive.app、程序目录或 .AppImage 文件
	relaunch string // 装好后打开的：LemuniDrive.app、LemuniDrive.exe 或 .AppImage 文件
	action   string
	reason   string // 不能在线安装的原因（空表示可以）
}

func (s *Service) exe() (string, error) {
	exe := s.o.Exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return "", err
		}
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return filepath.Abs(exe)
}

func exeName(goos, base string) string {
	if goos == "windows" {
		return base + ".exe"
	}
	return base
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// detect 按内核程序的位置判断安装方式（req.Kind 不为空时以它为准，但必须与系统相符）。
func (s *Service) detect(req api.ClientUpdateRequest, exe string) string {
	if req.Kind != "" {
		return req.Kind
	}
	dir := filepath.Dir(exe)
	switch s.o.GOOS {
	case "darwin":
		return KindAppBundle
	case "windows":
		if m, _ := filepath.Glob(filepath.Join(dir, "unins*.exe")); len(m) > 0 {
			return KindInstaller
		}
		return KindPortable
	case "linux":
		if s.appImage(req) != "" {
			return KindAppImage
		}
		if dir == linuxOptDir {
			if isFile(s.o.DpkgList) {
				return KindDeb
			}
			return KindRPM
		}
		return KindAppImage // 其他位置：只可能是 AppImage（没有 APPIMAGE 时 locate 会给出原因）
	}
	return ""
}

// appImage 正在运行的 .AppImage 文件：界面传来的，或本进程继承的 APPIMAGE 环境变量。
func (s *Service) appImage(req api.ClientUpdateRequest) string {
	if req.AppImage != "" {
		return req.AppImage
	}
	return os.Getenv("APPIMAGE")
}

func (s *Service) plan(req api.ClientUpdateRequest, ver string) plan {
	p := plan{action: ActionRestart}
	exe, err := s.exe()
	if err != nil {
		p.reason = "找不到内核程序：" + err.Error()
		return p
	}
	p.kind = s.detect(req, exe)
	if p.kind == KindDeb || p.kind == KindRPM {
		p.action = ActionManual
	}
	switch {
	case p.kind == "":
		p.reason = "当前系统没有图形客户端安装包"
		return p
	case !kindFits(p.kind, s.o.GOOS):
		p.reason = fmt.Sprintf("安装方式 %s 与系统不符", p.kind)
		return p
	}
	if base := filepath.Base(exe); !strings.EqualFold(base, exeName(s.o.GOOS, CoreName)) {
		p.reason = "后台服务不是本客户端自带的内核（另外安装的 lemuni-drive），请用 lemuni-drive update 升级它，客户端到官网下载新版本"
		return p
	}
	p.asset = PackageName(p.kind, ver, s.o.GOARCH)
	if ver != "" && p.asset == "" {
		p.reason = fmt.Sprintf("没有 %s 架构的安装包", s.o.GOARCH)
		return p
	}
	if p.action == ActionManual {
		return p
	}
	target, relaunch, err := s.locate(p.kind, exe, req)
	if err != nil {
		p.reason = err.Error()
		return p
	}
	p.target, p.relaunch = target, relaunch
	if p.kind != KindInstaller { // 安装程序按用户安装，自己处理位置与权限
		if err := canWriteDir(filepath.Dir(target)); err != nil {
			p.reason = err.Error()
		}
	}
	return p
}

// locate 按内核程序的位置推出要替换的东西（docs/desktop.md §5）。
func (s *Service) locate(kind, exe string, req api.ClientUpdateRequest) (target, relaunch string, err error) {
	dir := filepath.Dir(exe)
	switch kind {
	case KindAppBundle:
		// <X>.app/Contents/Helpers/lemuni-drive-core
		app := filepath.Dir(filepath.Dir(dir))
		if filepath.Base(dir) != "Helpers" || filepath.Base(filepath.Dir(dir)) != "Contents" || !strings.HasSuffix(app, ".app") {
			return "", "", fmt.Errorf("内核不在 %s 里运行（开发版），不能在线升级", appBundleName)
		}
		if strings.Contains(app, "/AppTranslocation/") || strings.HasPrefix(app, "/Volumes/") {
			return "", "", fmt.Errorf("LemuniDrive 是直接从下载位置或 DMG 里运行的，请先把 %s 拖进「应用程序」文件夹再升级", appBundleName)
		}
		return app, app, nil
	case KindInstaller, KindPortable:
		ui := filepath.Join(dir, UIName+".exe")
		if !isFile(ui) {
			return "", "", fmt.Errorf("程序目录里没有 %s.exe（开发版不能在线升级）", UIName)
		}
		return dir, ui, nil
	case KindAppImage:
		img := s.appImage(req)
		if img == "" || !filepath.IsAbs(img) {
			return "", "", errors.New("内核不在 AppImage 里运行（开发版），不能在线升级")
		}
		if r, err := filepath.EvalSymlinks(img); err == nil {
			img = r
		}
		if !isFile(img) || !strings.HasSuffix(strings.ToLower(img), ".appimage") {
			return "", "", fmt.Errorf("找不到正在运行的 AppImage 文件 %s", img)
		}
		return img, img, nil
	}
	return "", "", fmt.Errorf("安装方式 %s 不能自动替换", kind)
}

// canWriteDir 能在 dir 里建文件（替换时在旁边建临时目录再改名）。
func canWriteDir(dir string) error {
	f, err := os.CreateTemp(dir, ".lemuni-drive-write-test-*")
	if err != nil {
		return fmt.Errorf("没有权限写入 %s（用安装 LemuniDrive 的账号运行，或者到官网下载新版本安装）", dir)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

// ---------- 检查与状态 ----------

// Info 返回最近一次检查的结果与下载状态（不联网）。
func (s *Service) Info(_ context.Context, req api.ClientUpdateRequest) api.ClientUpdateInfo {
	rel, at, cerr := s.o.Updater.Cached()
	info := api.ClientUpdateInfo{Current: s.current(), Action: ActionRestart}
	if !at.IsZero() {
		t := at.UTC()
		info.CheckedAt = &t
	}
	if cerr != nil {
		info.Error = cerr.Error()
	}
	ver := ""
	if rel != nil {
		ver = rel.Version
		info.Latest, info.Notes, info.URL = rel.Version, rel.Notes, rel.URL
		if !rel.PublishedAt.IsZero() {
			t := rel.PublishedAt.UTC()
			info.PublishedAt = &t
		}
		info.Available = selfupdate.Compare(rel.Version, s.current()) > 0
	}
	p := s.plan(req, ver)
	info.Kind, info.Action = p.kind, p.action
	reason := ""
	switch {
	case rel == nil && cerr != nil:
		reason = cerr.Error()
	case rel == nil && at.IsZero():
		reason = "还没有检查过更新"
	case rel == nil:
		reason = "还没有发布任何正式版"
	case !info.Available:
		reason = "已是最新版本"
	case p.reason != "":
		reason = p.reason
	default:
		if a := rel.Asset(p.asset); a != nil {
			info.Asset, info.Size = a.Name, a.Size
		} else {
			reason = fmt.Sprintf("这个版本没有本机的安装包（%s）", p.asset)
		}
		if reason == "" && (rel.Asset(selfupdate.SumsName) == nil || rel.Asset(selfupdate.SigName) == nil) {
			reason = "这个版本缺少签名清单（SHA256SUMS、SHA256SUMS.sig），不能在线安装"
		}
	}
	info.CanInstall, info.Reason = reason == "", reason
	s.mu.Lock()
	info.Download = s.dl
	info.LastResult = s.last
	s.mu.Unlock()
	if info.Download.State == "ready" && (rel == nil || info.Download.Version != rel.Version || info.Download.Name != p.asset) {
		info.Download = api.ClientUpdateDownload{State: "idle"} // 下载好的不是现在要装的（又出了新版本，或换了安装方式）
	}
	return info
}

// Check 立即联网检查（官网与 GitHub 两边都查）。
func (s *Service) Check(ctx context.Context, req api.ClientUpdateRequest) (api.ClientUpdateInfo, error) {
	var err error
	if s.o.Check != nil {
		err = s.o.Check(ctx)
	} else {
		_, err = s.o.Updater.Check(ctx)
	}
	info := s.Info(ctx, req)
	if err != nil {
		return info, apierr.New(apierr.CodeUnavailable, apierr.From(err).Message)
	}
	return info, nil
}

// ---------- 下载 ----------

// Download 在后台下载并校验安装包，立即返回当前状态。已在下载时直接返回；已下载好同一个包时不重下。
func (s *Service) Download(ctx context.Context, req api.ClientUpdateRequest) (api.ClientUpdateInfo, error) {
	rel, _, _ := s.o.Updater.Cached()
	if rel == nil {
		// 还没查过：用户主动要下载，联网查一次
		if _, err := s.Check(ctx, req); err != nil {
			return s.Info(ctx, req), err
		}
		rel, _, _ = s.o.Updater.Cached()
	}
	info := s.Info(ctx, req)
	if rel == nil {
		return info, apierr.New(apierr.CodeNotFound, "还没有发布任何正式版")
	}
	if !info.Available {
		return info, apierr.New(apierr.CodeConflict, "已是最新版本（不接受降级或重复安装）")
	}
	if !info.CanInstall {
		return info, apierr.New(apierr.CodeNotSupported, info.Reason)
	}
	pkg, sumsA, sigA := rel.Asset(info.Asset), rel.Asset(selfupdate.SumsName), rel.Asset(selfupdate.SigName)
	s.mu.Lock()
	if s.dl.State == "downloading" {
		s.mu.Unlock()
		return s.Info(ctx, req), nil
	}
	if s.dl.State == "ready" && s.dl.Version == rel.Version && s.dl.Name == pkg.Name {
		if m := s.manifest(); m != nil && m.Name == pkg.Name && m.Version == rel.Version {
			s.mu.Unlock()
			return s.Info(ctx, req), nil
		}
	}
	dctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	s.cancel = cancel
	s.dl = api.ClientUpdateDownload{State: "downloading", Version: rel.Version, Name: pkg.Name, Total: pkg.Size}
	s.mu.Unlock()
	s.emit(true)
	go func() {
		defer cancel()
		err := s.download(dctx, rel.Version, pkg, sumsA, sigA)
		s.mu.Lock()
		s.cancel = nil
		if err != nil {
			msg := apierr.From(err).Message
			if errors.Is(err, context.Canceled) {
				msg = "已取消下载"
			}
			s.dl.State, s.dl.Error = "failed", msg
		} else {
			s.dl.State, s.dl.Error = "ready", ""
			s.dl.Total = s.dl.Done
		}
		s.mu.Unlock()
		if err != nil {
			s.o.Log.Warn("下载客户端新版本失败", "version", rel.Version, "err", fmt.Sprint(err))
		}
		s.emit(true)
	}()
	return s.Info(ctx, req), nil
}

// Cancel 取消正在进行的下载。
func (s *Service) Cancel(ctx context.Context, req api.ClientUpdateRequest) api.ClientUpdateInfo {
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	return s.Info(ctx, req)
}

// emit 发下载状态事件（进度最多每 300 毫秒一次；force 时立即发）。
func (s *Service) emit(force bool) {
	if s.o.Events == nil {
		return
	}
	s.mu.Lock()
	if !force && time.Since(s.lastEmit) < 300*time.Millisecond {
		s.mu.Unlock()
		return
	}
	s.lastEmit = time.Now()
	d := s.dl
	s.mu.Unlock()
	s.o.Events.Publish(engine.Event{Type: EventClientUpdate, Data: d})
}

// download 先验签名清单，再下载安装包、边下边算 SHA-256，对上了才留下。
func (s *Service) download(ctx context.Context, ver string, pkg, sumsA, sigA *selfupdate.Asset) error {
	u := s.o.Updater
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return apierr.Newf(apierr.CodeUnavailable, "无法创建 %s：%v", s.dir, err)
	}
	sums, err := u.FetchAsset(ctx, sumsA, maxSums)
	if err != nil {
		return err
	}
	sig, err := u.FetchAsset(ctx, sigA, maxSig)
	if err != nil {
		return err
	}
	if err := selfupdate.VerifySums(u.PublicKey, sums, sig); err != nil {
		s.o.Log.Error("客户端新版本的签名清单验签失败，已拒绝", "version", ver)
		return apierr.New(apierr.CodeForbidden, selfupdate.ErrBadSignature.Error())
	}
	list, err := selfupdate.ParseSums(sums)
	if err != nil {
		return apierr.New(apierr.CodeForbidden, err.Error())
	}
	want, ok := list[pkg.Name]
	if !ok {
		return apierr.Newf(apierr.CodeForbidden, "签名清单里没有 %s（清单与版本 %s 不符），拒绝升级", pkg.Name, ver)
	}
	dest := filepath.Join(s.dir, pkg.Name)
	// 已经下载并校验过同一个包
	if m := s.manifest(); m != nil && m.Name == pkg.Name && m.Version == ver && m.SHA256 == want {
		if got, n, err := sha256File(dest); err == nil && got == want {
			s.mu.Lock()
			s.dl.Done, s.dl.Total = n, n
			s.mu.Unlock()
			return nil
		}
	}
	s.dropDownload(s.manifest())
	part := dest + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return apierr.Newf(apierr.CodeUnavailable, "无法写入 %s：%v", s.dir, err)
	}
	saved := false
	defer func() {
		if !saved {
			_ = f.Close()
			_ = os.Remove(part)
		}
	}()
	got, n, err := u.DownloadAssetTo(ctx, pkg, f, maxPackage, func(done int64) {
		s.mu.Lock()
		s.dl.Done = done
		s.mu.Unlock()
		s.emit(false)
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return apierr.New(apierr.CodeUnavailable, err.Error())
	}
	if got != want {
		s.o.Log.Error("客户端安装包与签名清单不一致，已删除", "name", pkg.Name)
		return apierr.Newf(apierr.CodeForbidden, "安装包 %s 的 SHA-256 与签名清单不一致，已删除", pkg.Name)
	}
	if err := f.Sync(); err != nil {
		return apierr.Newf(apierr.CodeUnavailable, "写入失败：%v", err)
	}
	if err := f.Close(); err != nil {
		return apierr.Newf(apierr.CodeUnavailable, "写入失败：%v", err)
	}
	if err := os.Rename(part, dest); err != nil {
		return apierr.Newf(apierr.CodeUnavailable, "保存失败：%v", err)
	}
	saved = true
	b, _ := json.Marshal(manifest{Name: pkg.Name, Version: ver, SHA256: want, Size: n, At: time.Now().UnixMilli()})
	if err := writeFileAtomic(filepath.Join(s.dir, manifestName), b); err != nil {
		_ = os.Remove(dest)
		return apierr.Newf(apierr.CodeUnavailable, "保存失败：%v", err)
	}
	s.prune(pkg.Name)
	s.mu.Lock()
	s.dl.Done = n
	s.mu.Unlock()
	s.o.Log.Info("已下载并校验客户端新版本", "version", ver, "name", pkg.Name, "size", n)
	return nil
}

// ---------- 安装 ----------

// Apply 再核对一次已下载的安装包，启动替换程序并安排守护进程退出（deb / rpm 只返回安装命令）。
func (s *Service) Apply(ctx context.Context, req api.ClientUpdateRequest) (api.ClientUpdateApply, error) {
	m := s.manifest()
	if m == nil {
		return api.ClientUpdateApply{}, apierr.New(apierr.CodeNotFound, "还没有下载新版本")
	}
	res := api.ClientUpdateApply{Version: m.Version}
	pkg := filepath.Join(s.dir, m.Name)
	if selfupdate.Compare(m.Version, s.current()) <= 0 {
		return res, apierr.Newf(apierr.CodeConflict, "不接受降级或重复安装（当前 %s，安装包 %s）", s.current(), m.Version)
	}
	p := s.plan(req, m.Version)
	if p.reason != "" {
		return res, apierr.New(apierr.CodeNotSupported, p.reason)
	}
	if p.asset != m.Name {
		return res, apierr.Newf(apierr.CodeNotSupported, "安装包 %s 不适用于这台电脑（应为 %s）", m.Name, p.asset)
	}
	// 再核对一次：下载之后文件不能被动过
	if got, _, err := sha256File(pkg); err != nil || got != m.SHA256 {
		s.dropDownload(m)
		s.mu.Lock()
		s.dl = api.ClientUpdateDownload{State: "idle"}
		s.mu.Unlock()
		return res, apierr.New(apierr.CodeForbidden, "安装包已损坏或被改动，已删除，请重新下载")
	}
	if p.action == ActionManual {
		res.Action, res.Path, res.Command = ActionManual, pkg, manualCommand(p.kind, pkg)
		res.Message = fmt.Sprintf("LemuniDrive %s 的安装包已下载并校验。它是用包管理器安装的，请在终端里运行下面的命令完成升级，然后重新打开 LemuniDrive。", m.Version)
		return res, nil
	}
	s.mu.Lock()
	if s.applying {
		s.mu.Unlock()
		return res, apierr.New(apierr.CodeConflict, "已经在安装了")
	}
	s.applying = true
	s.mu.Unlock()
	fail := func(err error) (api.ClientUpdateApply, error) {
		s.mu.Lock()
		s.applying = false
		s.mu.Unlock()
		return res, err
	}
	helper, err := s.prepareHelper()
	if err != nil {
		return fail(err)
	}
	var pids []int
	if req.PID > 1 && req.PID != os.Getpid() {
		pids = append(pids, req.PID)
	}
	pids = append(pids, os.Getpid())
	args := helperArgs(helperParams{data: s.o.DataDir, kind: p.kind, pkg: pkg, sum: m.SHA256, ver: m.Version, from: s.current(),
		target: p.target, relaunch: p.relaunch, pids: pids})
	if err := s.o.Spawn(helper, args...); err != nil {
		_ = os.RemoveAll(filepath.Dir(helper))
		return fail(apierr.Newf(apierr.CodeUnavailable, "启动替换程序失败：%v", err))
	}
	s.o.Log.Info("已启动替换程序，等界面与守护进程退出后安装", "version", m.Version, "kind", p.kind, "target", p.target)
	if s.o.Shutdown != nil {
		go func() {
			time.Sleep(s.o.ShutdownDelay)
			s.o.Shutdown()
		}()
	}
	res.Action = ActionQuit
	return res, nil
}

// prepareHelper 把内核拷到 <数据目录>/update/helper-*/ 当替换程序：Windows 上运行中的 exe 不能被覆盖，
// 替换程序也不能在要替换的目录（或 AppImage 的挂载点）里运行。
func (s *Service) prepareHelper() (string, error) {
	exe, err := s.exe()
	if err != nil {
		return "", apierr.Newf(apierr.CodeUnavailable, "找不到内核程序：%v", err)
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return "", apierr.Newf(apierr.CodeUnavailable, "无法创建 %s：%v", s.dir, err)
	}
	dir, err := os.MkdirTemp(s.dir, helperPrefix)
	if err != nil {
		return "", apierr.Newf(apierr.CodeUnavailable, "无法创建替换程序目录：%v", err)
	}
	dst := filepath.Join(dir, exeName(runtime.GOOS, CoreName))
	if err := copyExec(exe, dst); err != nil {
		_ = os.RemoveAll(dir)
		return "", apierr.Newf(apierr.CodeUnavailable, "准备替换程序失败：%v", err)
	}
	return dst, nil
}

// helperParams 是替换程序的参数。
type helperParams struct {
	data, kind, pkg, sum, ver, from, target, relaunch string
	pids                                              []int
}

// helperArgs 替换程序的命令行（lemuni-drive-core desktop-update …，见 RunHelper）。
func helperArgs(p helperParams) []string {
	args := []string{"desktop-update", "--data", p.data, "--kind", p.kind, "--package", p.pkg, "--sha256", p.sum,
		"--version", p.ver, "--from", p.from, "--target", p.target}
	for _, pid := range p.pids {
		args = append(args, "--wait-pid", strconv.Itoa(pid))
	}
	if p.relaunch != "" {
		args = append(args, "--relaunch", p.relaunch)
	}
	return args
}

// manualCommand deb / rpm 的安装命令：用这台电脑上有的包管理器装刚下载并校验过的包。
func manualCommand(kind, pkg string) string {
	q := shellQuote(pkg)
	has := func(bin string) bool {
		_, err := exec.LookPath(bin)
		return err == nil
	}
	switch kind {
	case KindDeb:
		if has("apt") {
			return "sudo apt install " + q
		}
		return "sudo dpkg -i " + q
	case KindRPM:
		switch {
		case has("dnf"):
			return "sudo dnf install " + q
		case has("zypper"):
			return "sudo zypper install " + q
		case has("yum"):
			return "sudo yum install " + q
		}
		return "sudo rpm -U " + q
	}
	return ""
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// ---------- 小工具 ----------

func sha256File(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func copyExec(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func writeFileAtomic(p string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

// withClient 把无头版升级（api.Updater）与客户端整包升级合在一起：接口层发现它实现了 api.ClientUpdater 时开放 /client/update*。
type withClient struct {
	api.Updater
	s *Service
}

// Combine 返回同时实现 api.Updater 与 api.ClientUpdater 的升级器。
func Combine(u api.Updater, s *Service) api.Updater { return withClient{Updater: u, s: s} }

func (w withClient) ClientInfo(ctx context.Context, req api.ClientUpdateRequest) api.ClientUpdateInfo {
	return w.s.Info(ctx, req)
}

func (w withClient) ClientCheck(ctx context.Context, req api.ClientUpdateRequest) (api.ClientUpdateInfo, error) {
	return w.s.Check(ctx, req)
}

func (w withClient) ClientDownload(ctx context.Context, req api.ClientUpdateRequest) (api.ClientUpdateInfo, error) {
	return w.s.Download(ctx, req)
}

func (w withClient) ClientCancel(ctx context.Context, req api.ClientUpdateRequest) api.ClientUpdateInfo {
	return w.s.Cancel(ctx, req)
}

func (w withClient) ClientApply(ctx context.Context, req api.ClientUpdateRequest) (api.ClientUpdateApply, error) {
	return w.s.Apply(ctx, req)
}
