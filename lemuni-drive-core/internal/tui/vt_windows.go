package tui

import (
	"os"

	"golang.org/x/sys/windows"
)

// enableVT 打开 Windows 控制台的虚拟终端（ANSI）输出；Windows 10 1709 之前的控制台不支持，返回 false 后退化为编号输入。
func enableVT(f *os.File) bool {
	h := windows.Handle(f.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return false
	}
	if mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING != 0 {
		return true
	}
	return windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) == nil
}
