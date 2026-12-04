//go:build windows

package datadir

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// CurrentSID 返回当前进程令牌的用户 SID。
func CurrentSID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("读取当前用户 SID 失败：%w", err)
	}
	return u.User.Sid.String(), nil
}

// ServiceMode 判断数据目录是否按系统服务模式保护：本进程是 Windows 服务，或者目录就是 %ProgramData%\LemuniDrive。
func (d Dir) ServiceMode() bool {
	return isWindowsService() || IsServiceDir(d.Root, os.Getenv("ProgramData"))
}

// secureTree 给数据目录设受保护的显式 DACL（向下继承，系统会把可继承的 ACE 传播到已有的子目录与文件），
// 再单独收紧已存在的敏感文件。
func (d Dir) secureTree() error {
	sid, err := CurrentSID()
	if err != nil {
		return err
	}
	sddl := FileSDDL(sid, d.ServiceMode())
	if err := applySDDL(d.Root, sddl); err != nil {
		if aclUnsupported(err) {
			return nil // FAT32、部分网络盘不支持 ACL：没有可设的，保持原样
		}
		return fmt.Errorf("设置数据目录 %s 的访问控制失败：%w", d.Root, err)
	}
	for _, p := range d.sensitiveFiles() {
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		if err := applySDDL(p, sddl); err != nil {
			return fmt.Errorf("设置 %s 的访问控制失败：%w", p, err)
		}
	}
	return nil
}

// SecureFile 给数据目录里新建的敏感文件设与数据目录相同的显式 DACL（文件在别处创建再移进来时用）。
func (d Dir) SecureFile(p string) error {
	sid, err := CurrentSID()
	if err != nil {
		return err
	}
	return applySDDL(p, FileSDDL(sid, d.ServiceMode()))
}

// aclUnsupported 判断错误是否表示文件系统不支持 ACL。
func aclUnsupported(err error) bool {
	return errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION)
}

func applySDDL(path, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return errors.New("安全描述符没有 DACL")
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
