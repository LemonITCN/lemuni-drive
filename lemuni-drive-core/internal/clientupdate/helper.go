package clientupdate

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/selfupdate"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

// 替换程序 `lemuni-drive-core desktop-update`（docs/desktop.md §10）：由 apply 拷到数据目录里独立启动，
// 等界面与守护进程退出 → 再核对一次安装包 → 按安装方式安装 → 写下结果（新守护进程启动时读走）→ 重新打开界面
// （界面启动时按 docs/desktop.md §3 拉起新内核的守护进程）。
//
//   - app_bundle（macOS）：hdiutil 挂载 DMG（不出现在 Finder）→ ditto 拷出 LemuniDrive.app 到同一卷上的临时目录 →
//     codesign 校验签名完整、且满足当前 .app 的签名要求（同一张证书）→ 新内核能运行且版本对 → 与当前 .app 原子交换
//     （renamex_np RENAME_SWAP）→ 卸载 DMG → open 重新打开。File Provider 扩展随 .app 一起换。
//   - installer（Windows）：静默运行安装程序（Inno Setup：/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /CLOSEAPPLICATIONS），
//     不重复安装 WinFsp（/MERGETASKS=!winfsp），再打开 LemuniDrive.exe。
//   - portable（Windows zip）：解压到程序目录旁边的临时目录 → 检查界面与内核都在、新内核版本对 → 整目录换掉 → 打开界面。
//   - appimage（Linux）：新 AppImage 拷到原文件旁边的临时目录 → --appimage-extract 解出内核确认版本对 → 改名替换原文件 → 打开。
//
// 任何一步失败都保留原来的程序（检查都在临时目录里做，换目录失败时改回去），原因写进 <数据目录>/logs/update.log 与
// <数据目录>/update/last.json，并照样重新打开（旧的）LemuniDrive。

const waitTimeout = 10 * time.Minute

type pidList []int

func (p *pidList) String() string {
	s := make([]string, len(*p))
	for i, v := range *p {
		s[i] = strconv.Itoa(v)
	}
	return strings.Join(s, ",")
}

func (p *pidList) Set(v string) error {
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fmt.Errorf("进程号不正确：%s", v)
	}
	*p = append(*p, n)
	return nil
}

type helper struct {
	data, kind, pkg, sum, ver, from, target, relaunch string
	pids                                              pidList
	// noRelaunch 测试用：装完不重新打开
	noRelaunch bool

	logMu sync.Mutex
	log   *os.File
}

// RunHelper 是 `lemuni-drive-core desktop-update` 子命令（只由 apply 启动）。
func RunHelper(args []string) error {
	h, err := parseHelperArgs(args)
	if err != nil {
		return err
	}
	return h.run()
}

func parseHelperArgs(args []string) (*helper, error) {
	fs := flag.NewFlagSet("desktop-update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	h := &helper{}
	fs.StringVar(&h.data, "data", "", "数据目录")
	fs.StringVar(&h.kind, "kind", "", "安装方式：app_bundle | installer | portable | appimage")
	fs.StringVar(&h.pkg, "package", "", "已下载并校验过的安装包")
	fs.StringVar(&h.sum, "sha256", "", "安装包的 SHA-256")
	fs.StringVar(&h.ver, "version", "", "新版本号")
	fs.StringVar(&h.from, "from", "", "当前版本号")
	fs.StringVar(&h.target, "target", "", "要替换的 LemuniDrive.app、程序目录或 .AppImage 文件")
	fs.StringVar(&h.relaunch, "relaunch", "", "装好后打开的程序（不给就不打开）")
	fs.Var(&h.pids, "wait-pid", "先等这个进程退出（可以写多次）")
	usage := errors.New("用法：lemuni-drive-core desktop-update --data <目录> --kind <安装方式> --package <安装包> --sha256 <哈希> --version <版本> --target <位置> [--from <当前版本>] [--wait-pid <进程号>]… [--relaunch <程序>]（由客户端升级接口启动）")
	if err := fs.Parse(args); err != nil {
		return nil, fmt.Errorf("%v\n%w", err, usage)
	}
	if fs.NArg() > 0 || h.data == "" || h.kind == "" || h.pkg == "" || h.sum == "" || h.ver == "" || h.target == "" {
		return nil, usage
	}
	for _, p := range []string{h.data, h.pkg, h.target} {
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("路径必须是绝对路径：%s", p)
		}
	}
	if h.relaunch != "" && !filepath.IsAbs(h.relaunch) {
		return nil, fmt.Errorf("路径必须是绝对路径：%s", h.relaunch)
	}
	if h.from == "" {
		h.from = version.Version
	}
	return h, nil
}

func (h *helper) run() error {
	h.openLog()
	defer h.closeLog()
	dir := filepath.Join(h.data, dirName)
	_ = os.MkdirAll(dir, 0o700)
	lock := flock.New(filepath.Join(dir, lockName))
	if ok, err := lock.TryLock(); err != nil || !ok {
		h.logf("另一个替换程序正在运行，这一个退出")
		return errors.New("另一个替换程序正在运行")
	}
	defer func() { _ = lock.Unlock() }()
	h.logf("替换程序启动：%s → %s，安装方式 %s，位置 %s", h.from, h.ver, h.kind, h.target)
	if err := h.waitPIDs(time.Now().Add(waitTimeout)); err != nil {
		// 界面或守护进程没有退出：不安装，也不重新打开（它还开着）
		h.logf("没有安装：%v", err)
		h.record(err)
		return err
	}
	err := h.install()
	if err != nil {
		h.logf("没有安装，保留原来的程序：%v", err)
	} else {
		h.logf("已安装 %s", h.ver)
		_ = os.Remove(h.pkg)
		_ = os.Remove(filepath.Join(dir, manifestName))
	}
	h.record(err)
	if h.relaunch != "" && !h.noRelaunch {
		if rerr := relaunchApp(h.kind, h.relaunch); rerr != nil {
			h.logf("重新打开 %s 失败：%v", h.relaunch, rerr)
		} else {
			h.logf("已重新打开 %s", h.relaunch)
		}
	}
	h.removeSelf()
	return err
}

func (h *helper) openLog() {
	dir := filepath.Join(h.data, "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	if f, err := os.OpenFile(filepath.Join(dir, "update.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		h.log = f
	}
}

func (h *helper) closeLog() {
	if h.log != nil {
		_ = h.log.Close()
	}
}

func (h *helper) logf(format string, a ...any) {
	line := time.Now().Format(time.RFC3339) + " " + fmt.Sprintf(format, a...) + "\n"
	h.logMu.Lock()
	defer h.logMu.Unlock()
	if h.log != nil {
		_, _ = h.log.WriteString(line)
	}
	_, _ = os.Stderr.WriteString(line)
}

// waitPIDs 等界面与守护进程退出（最多到 deadline）。
func (h *helper) waitPIDs(deadline time.Time) error {
	for _, pid := range h.pids {
		if pid == os.Getpid() {
			continue
		}
		if !waitProcessExit(pid, deadline) {
			return fmt.Errorf("等 LemuniDrive 退出超时（进程 %d 还在运行），没有安装", pid)
		}
	}
	return nil
}

// record 写下结果（<数据目录>/update/last.json）。
func (h *helper) record(err error) {
	r := api.ClientUpdateResult{OK: err == nil, From: h.from, To: h.ver, At: time.Now().UTC()}
	if err != nil {
		r.Message = err.Error()
	}
	b, _ := json.Marshal(r)
	if werr := writeFileAtomic(filepath.Join(h.data, dirName, resultName), b); werr != nil {
		h.logf("写结果失败：%v", werr)
	}
}

// removeSelf 删掉 apply 拷出来的替换程序（Windows 上运行中的程序删不掉，留给守护进程下次启动时清理）。
func (h *helper) removeSelf() {
	if runtime.GOOS == "windows" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	dir := realPath(filepath.Dir(exe))
	if filepath.Dir(dir) == realPath(filepath.Join(h.data, dirName)) && strings.HasPrefix(filepath.Base(dir), helperPrefix) {
		_ = os.RemoveAll(dir)
	}
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

func (h *helper) install() error {
	if selfupdate.Compare(h.ver, h.from) <= 0 {
		return fmt.Errorf("不接受降级或重复安装（当前 %s，安装包 %s）", h.from, h.ver)
	}
	got, _, err := sha256File(h.pkg)
	if err != nil {
		return fmt.Errorf("读取安装包失败：%v", err)
	}
	if !strings.EqualFold(got, h.sum) {
		return errors.New("安装包的 SHA-256 与校验过的不一致（文件被改动过），拒绝安装")
	}
	switch h.kind {
	case KindAppBundle:
		return h.installApp()
	case KindInstaller:
		return h.runInstaller()
	case KindPortable:
		return h.replaceDir()
	case KindAppImage:
		return h.installAppImage()
	}
	return fmt.Errorf("替换程序不支持安装方式 %s", h.kind)
}

// installerArgs 静默运行安装程序（lemuni-drive-windows/installer/LemuniDrive.iss）的参数：不显示界面与提示框、不重启系统、
// 用重启管理器关掉还开着的 LemuniDrive、不重复安装 WinFsp（需要管理员，会弹 UAC），安装日志写到 logFile。
func installerArgs(logFile string) []string {
	return []string{"/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/CLOSEAPPLICATIONS", "/SP-", "/MERGETASKS=!winfsp", "/LOG=" + logFile}
}

// replaceDir 免安装 zip（Windows）：解压到程序目录旁边的临时目录（同一个卷，换目录是改名），检查后整目录换掉。
func (h *helper) replaceDir() error {
	ui, core := UIName+".exe", CoreName+".exe"
	parent := filepath.Dir(h.target)
	stage, err := os.MkdirTemp(parent, stagePrefix)
	if err != nil {
		return fmt.Errorf("没有权限写入 %s：%v", parent, err)
	}
	keep := false
	defer func() {
		if !keep {
			if err := os.RemoveAll(stage); err != nil {
				h.logf("清理临时目录 %s 失败：%v", stage, err)
			}
		}
	}()
	unpacked := filepath.Join(stage, "new")
	if err := extractZip(h.pkg, unpacked); err != nil {
		return err
	}
	root := singleRoot(unpacked)
	for _, name := range []string{ui, core} {
		st, err := os.Lstat(filepath.Join(root, name))
		if err != nil || !st.Mode().IsRegular() {
			return fmt.Errorf("安装包里没有 %s", name)
		}
	}
	if err := checkCoreVersion(filepath.Join(root, core), h.ver); err != nil {
		return err
	}
	stranded, err := swapIn(root, h.target)
	if stranded != "" {
		keep = true
		h.logf("旧程序留在 %s，请手动移回 %s", stranded, h.target)
	}
	return err
}

// installAppImage 先解出新 AppImage 里的内核确认能运行、版本对，再改名替换原来的 .AppImage 文件。
func (h *helper) installAppImage() error {
	parent := filepath.Dir(h.target)
	stage, err := os.MkdirTemp(parent, stagePrefix)
	if err != nil {
		return fmt.Errorf("没有权限写入 %s：%v", parent, err)
	}
	defer func() {
		if err := os.RemoveAll(stage); err != nil {
			h.logf("清理临时目录 %s 失败：%v", stage, err)
		}
	}()
	img := filepath.Join(stage, filepath.Base(h.target))
	if err := copyExec(h.pkg, img); err != nil {
		return fmt.Errorf("拷贝新的 AppImage 失败：%v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, img, "--appimage-extract", appImageCore)
	cmd.Dir = stage
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("从新的 AppImage 里解出内核失败：%v %s", err, strings.TrimSpace(string(out)))
	}
	core := filepath.Join(stage, "squashfs-root", filepath.FromSlash(appImageCore))
	if st, err := os.Lstat(core); err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("新的 AppImage 里没有 %s", appImageCore)
	}
	if err := checkCoreVersion(core, h.ver); err != nil {
		return err
	}
	if err := selfupdate.ReplaceExecutable(h.target, img); err != nil {
		return fmt.Errorf("替换 AppImage 失败（旧程序没有改动）：%v", err)
	}
	return nil
}

// swapIn 把 newPath（与 target 在同一个目录下的临时目录里）换到 target：能原子交换的文件系统直接交换（交换后 newPath 是旧的，
// 随临时目录删掉）；否则先把 target 改名移开、再把新的改名过去，第二步失败时改回去。stranded 不为空表示改回也失败了，
// 旧程序还在那个位置，调用方不能删它。
func swapIn(newPath, target string) (stranded string, err error) {
	if exchangePaths(newPath, target) == nil {
		return "", nil
	}
	old := newPath + ".old"
	if err := os.Rename(target, old); err != nil {
		return "", fmt.Errorf("移开旧程序失败（旧程序没有改动）：%v", err)
	}
	if err := os.Rename(newPath, target); err != nil {
		if rerr := os.Rename(old, target); rerr != nil {
			return old, fmt.Errorf("放入新程序失败：%v；改回旧程序也失败：%v", err, rerr)
		}
		return "", fmt.Errorf("放入新程序失败（已改回旧程序）：%v", err)
	}
	return "", nil
}

// parseDesignatedRequirement 从 codesign -d -r- 的输出里取 designated 要求（隐式生成的那一行前面带「# 」）。
func parseDesignatedRequirement(out string) string {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "# ")
		if r, ok := strings.CutPrefix(line, "designated => "); ok {
			return strings.TrimSpace(r)
		}
	}
	return ""
}

// singleRoot 解压出来只有一个目录时用它（安装包里带一层同名目录）。
func singleRoot(dir string) string {
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) == 1 && entries[0].IsDir() {
		return filepath.Join(dir, entries[0].Name())
	}
	return dir
}

// checkCoreVersion 运行新内核的 version：确认它能在这台电脑上运行，且版本号对得上（输出「LemuniDrive <版本> …」）。
func checkCoreVersion(core, want string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, core, "version")
	hideConsole(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("新版本的内核无法在这台电脑上运行：%v", err)
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	f := strings.Fields(line)
	if len(f) < 2 || f[0] != version.Product || strings.TrimPrefix(f[1], "v") != strings.TrimPrefix(want, "v") {
		return fmt.Errorf("新版本的内核报告的版本与 %s 不符：%s", want, line)
	}
	return nil
}

const (
	maxUnpackSize  = 4 << 30
	maxUnpackFiles = 20000
)

// extractZip 解压免安装包到 dest：只接受普通文件与目录（链接等一律拒绝），路径不能是绝对路径或跳出 dest，总大小与文件数有上限。
func extractZip(pkg, dest string) error {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	zr, err := zip.OpenReader(pkg)
	if err != nil {
		return fmt.Errorf("安装包不是有效的 zip：%v", err)
	}
	defer zr.Close()
	var total int64
	files := 0
	for _, f := range zr.File {
		n := path.Clean(strings.ReplaceAll(f.Name, `\`, "/"))
		if n == "." || n == "/" {
			continue
		}
		if path.IsAbs(n) || n == ".." || strings.HasPrefix(n, "../") || strings.ContainsAny(n, ":\x00") {
			return fmt.Errorf("安装包里有不安全的路径：%s", f.Name)
		}
		p := filepath.Join(dest, filepath.FromSlash(n))
		mode := f.Mode()
		switch {
		case mode.IsDir() || strings.HasSuffix(f.Name, "/"):
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
		case mode.IsRegular():
			files++
			if files > maxUnpackFiles {
				return errors.New("安装包里的文件太多")
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("安装包已损坏：%v", err)
			}
			perm := os.FileMode(0o755) // Windows 上打的 zip 不带权限；测试在其他系统上也要能运行解出的内核
			out, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
			if err != nil {
				rc.Close()
				return fmt.Errorf("解压失败：%v", err)
			}
			n, err := io.Copy(out, io.LimitReader(rc, maxUnpackSize-total+1))
			rc.Close()
			total += n
			if err == nil && total > maxUnpackSize {
				err = errors.New("安装包解压后超过大小上限")
			}
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("安装包里有不支持的文件类型：%s", f.Name)
		}
	}
	return nil
}
