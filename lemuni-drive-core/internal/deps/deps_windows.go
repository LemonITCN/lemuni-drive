//go:build tools && windows

package deps

// Windows 虚拟盘（WinFsp，cgofuse 在 Windows 上不需要 cgo）。
import _ "github.com/winfsp/cgofuse/fuse"
