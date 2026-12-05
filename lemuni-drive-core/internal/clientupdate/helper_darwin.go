//go:build darwin

package clientupdate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/selfupdate"
)

// installApp macOS：从 DMG 里拿出 LemuniDrive.app，校验后与当前 .app 原子交换。
func (h *helper) installApp() error {
	req, err := designatedRequirement(h.target)
	if err != nil {
		return err
	}
	mnt, err := os.MkdirTemp("", "lemuni-drive-update-mnt-")
	if err != nil {
		return err
	}
	defer os.Remove(mnt)
	// -nobrowse：不出现在 Finder 与桌面；安装包的 SHA-256 已经核对过，不再让 hdiutil 校验一遍
	out, err := exec.Command("/usr/bin/hdiutil", "attach", "-nobrowse", "-noautoopen", "-noverify", "-readonly",
		"-mountpoint", mnt, "-quiet", h.pkg).CombinedOutput()
	if err != nil {
		return fmt.Errorf("挂载 DMG 失败：%v %s", err, strings.TrimSpace(string(out)))
	}
	defer h.detachDMG(mnt)
	src := filepath.Join(mnt, appBundleName)
	if st, err := os.Lstat(src); err != nil || !st.IsDir() {
		return fmt.Errorf("DMG 里没有 %s", appBundleName)
	}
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
	newApp := filepath.Join(stage, filepath.Base(h.target))
	if out, err := exec.Command("/usr/bin/ditto", src, newApp).CombinedOutput(); err != nil {
		return fmt.Errorf("拷出 %s 失败：%v %s", appBundleName, err, strings.TrimSpace(string(out)))
	}
	// 先验签名（完整，且满足当前 .app 的签名要求 = 同一张证书），再运行里面的任何程序
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", "-R", "="+req, newApp).CombinedOutput(); err != nil {
		return fmt.Errorf("新版本的代码签名不完整或与当前程序不是同一签名身份，拒绝安装：%s", strings.TrimSpace(string(out)))
	}
	if err := checkCoreVersion(filepath.Join(newApp, "Contents", "Helpers", CoreName), h.ver); err != nil {
		return err
	}
	stranded, err := swapIn(newApp, h.target)
	if stranded != "" {
		keep = true
		h.logf("旧程序留在 %s，请手动移回 %s", stranded, h.target)
	}
	return err
}

// designatedRequirement 当前 .app 的签名要求（codesign -d -r- 的 designated => …）。
// 正式签名的是「标识符 + 证书」，新版本必须由同一张证书签名；临时签名的是 cdhash，只有一模一样的程序才满足（开发版不能在线升级）。
func designatedRequirement(app string) (string, error) {
	out, err := exec.Command("/usr/bin/codesign", "-d", "-r-", app).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("读取当前程序的代码签名失败（没有签名的程序不能在线升级）：%v", err)
	}
	if r := parseDesignatedRequirement(string(out)); r != "" {
		return r, nil
	}
	return "", fmt.Errorf("当前程序没有代码签名要求，不能在线升级")
}

func (h *helper) detachDMG(mnt string) {
	if err := exec.Command("/usr/bin/hdiutil", "detach", mnt, "-quiet").Run(); err != nil {
		if err := exec.Command("/usr/bin/hdiutil", "detach", mnt, "-force", "-quiet").Run(); err != nil {
			h.logf("卸载 DMG 失败：%v", err)
		}
	}
}

// exchangePaths 原子交换两个路径（APFS / HFS+ 支持；其他文件系统返回错误，由调用方改用两次改名）。
func exchangePaths(a, b string) error { return unix.RenamexNp(a, b, unix.RENAME_SWAP) }

// relaunchApp 重新打开 LemuniDrive：.app 交给 LaunchServices（open），其他直接启动。
func relaunchApp(kind, p string) error {
	if kind == KindAppBundle {
		return exec.Command("/usr/bin/open", p).Run()
	}
	return selfupdate.SpawnDetached(p)
}
