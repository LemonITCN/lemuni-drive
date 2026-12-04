//go:build windows

package local

import (
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// checkPlatformPath 拒绝 Windows 上有歧义或危险的文件名：
//   - 含 <>:"|?* 的名字（冒号还会被解释成 NTFS 备用数据流）；
//   - 以点或空格结尾的名字（Win32 会悄悄去掉，导致写到另一个文件）；
//   - 设备保留名 CON、PRN、AUX、NUL、COM1-9、LPT1-9（含带扩展名的形式）。
func checkPlatformPath(op, p string) error {
	if p == "/" {
		return nil
	}
	for _, seg := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if strings.ContainsAny(seg, `<>:"|?*`) {
			return vfs.Errorf(op, p, vfs.ErrInvalidPath, "Windows 文件名不能包含 < > : \" | ? *")
		}
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return vfs.Errorf(op, p, vfs.ErrInvalidPath, "Windows 文件名不能以点或空格结尾")
		}
		base := seg
		if i := strings.IndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		base = strings.ToUpper(strings.TrimRight(base, " "))
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return vfs.Errorf(op, p, vfs.ErrInvalidPath, "不能使用 Windows 设备保留名")
		}
		if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) {
			c := base[3]
			if c >= '0' && c <= '9' {
				return vfs.Errorf(op, p, vfs.ErrInvalidPath, "不能使用 Windows 设备保留名")
			}
		}
		if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
			// COM¹ COM² COM³ 等上标数字形式。
			rest := strings.TrimPrefix(strings.TrimPrefix(base, "COM"), "LPT")
			if rest == "¹" || rest == "²" || rest == "³" {
				return vfs.Errorf(op, p, vfs.ErrInvalidPath, "不能使用 Windows 设备保留名")
			}
		}
	}
	return nil
}
