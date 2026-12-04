package service

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

// Windows 用户级开机自启：登录时以当前用户运行「lemuni-drive daemon --detach」。
// 优先用计划任务（登录触发、仅当前用户、最低权限）；当前账号没有权限建计划任务时退回 HKCU\…\Run。

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func (o *Options) detachCommand() (exe string, args []string, err error) {
	exe, err = o.exe()
	if err != nil {
		return "", nil, err
	}
	args = []string{"daemon", "--detach"}
	if o.DataDir != "" {
		args = append(args, "--data", o.DataDir)
	}
	return exe, args, nil
}

// winQuote 按 Windows 命令行规则给参数加引号。
func winQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func taskXML(userID, exe string, args []string) string {
	q := make([]string, 0, len(args))
	for _, a := range args {
		q = append(q, winQuote(a))
	}
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>LemuniDrive 守护进程（登录时启动）</Description></RegistrationInfo>
  <Triggers><LogonTrigger><Enabled>true</Enabled><UserId>` + xmlEscape(userID) + `</UserId><Delay>PT10S</Delay></LogonTrigger></Triggers>
  <Principals><Principal id="Author"><UserId>` + xmlEscape(userID) + `</UserId><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author"><Exec><Command>` + xmlEscape(exe) + `</Command><Arguments>` + xmlEscape(strings.Join(q, " ")) + `</Arguments></Exec></Actions>
</Task>
`
}

// utf16File 把文本写成带 BOM 的 UTF-16LE（schtasks /XML 要求）。
func utf16File(path, text string) error {
	u := utf16.Encode([]rune(text))
	b := make([]byte, 2, 2+2*len(u))
	b[0], b[1] = 0xFF, 0xFE
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return os.WriteFile(path, b, 0o600)
}

func installWindowsUser(o *Options) error {
	exe, args, err := o.detachCommand()
	if err != nil {
		return err
	}
	u, err := user.Current()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "lemuni-drive-task-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	xmlPath := filepath.Join(dir, "task.xml")
	if err := utf16File(xmlPath, taskXML(u.Username, exe, args)); err != nil {
		return err
	}
	out, err := exec.Command("schtasks", "/Create", "/TN", nameWindows, "/XML", xmlPath, "/F").CombinedOutput()
	if err == nil {
		_ = deleteRunValue()
		return nil
	}
	// 退回注册表 Run 键（不需要任何特殊权限）
	k, _, kerr := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if kerr != nil {
		return fmt.Errorf("建计划任务失败（%s），写注册表也失败：%w", strings.TrimSpace(string(out)), kerr)
	}
	defer k.Close()
	q := []string{winQuote(exe)}
	for _, a := range args {
		q = append(q, winQuote(a))
	}
	return k.SetStringValue(nameWindows, strings.Join(q, " "))
}

func deleteRunValue() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.DeleteValue(nameWindows)
}

func hasRunValue() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(nameWindows)
	return err == nil
}

func hasTask() bool {
	return exec.Command("schtasks", "/Query", "/TN", nameWindows).Run() == nil
}

func uninstallWindowsUser(o *Options) error {
	if o.StopDaemon != nil {
		_ = o.StopDaemon()
	}
	removed := false
	if hasTask() {
		if out, err := exec.Command("schtasks", "/Delete", "/TN", nameWindows, "/F").CombinedOutput(); err != nil {
			return fmt.Errorf("删除计划任务失败：%s", strings.TrimSpace(string(out)))
		}
		removed = true
	}
	if hasRunValue() {
		if err := deleteRunValue(); err != nil {
			return err
		}
		removed = true
	}
	if !removed {
		return errors.New("还没有安装开机自启")
	}
	return nil
}

func statusWindowsUser(o *Options) (State, error) {
	if !hasTask() && !hasRunValue() {
		return StateNotInstalled, nil
	}
	if o.Running != nil && o.Running() {
		return StateRunning, nil
	}
	return StateStopped, nil
}
