package datadir

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
)

// 本文件是 Windows 上数据目录与本机控制通道访问控制的纯函数部分（spec §4.1、§12.1、§14.1），
// 不调系统接口，所以在所有平台上都能单元测试；真正设置 ACL 的代码在 acl_windows.go 与 localctl。
//
// 两种运行方式：
//   - 用户模式（默认）：守护进程以当前用户运行，数据目录在 %LOCALAPPDATA%\LemuniDrive。
//     数据目录 DACL = 当前用户 + SYSTEM（完全控制，向子目录与文件继承），不继承上级目录的 ACE；
//     命名管道 \\.\pipe\lemuni-drive-<用户 SID>，DACL = 当前用户 + SYSTEM，拒绝网络登录。
//   - 系统服务模式：守护进程以 LocalSystem 运行，数据目录在 %ProgramData%\LemuniDrive。
//     %ProgramData% 默认给 Users 读与新建的权限，所以必须设受保护的 DACL：SYSTEM + Administrators；
//     命名管道 \\.\pipe\lemuni-drive-service（固定名字，普通进程据此找到服务），DACL = SYSTEM + Administrators，
//     拒绝网络登录；每个连接再核对对端令牌：SYSTEM，或已提升（以管理员身份运行）且属于 Administrators 组。
//     普通用户（以及没有提升的管理员）连不上控制通道，应当用桌面客户端或浏览器经回环地址上的 Web 端
//     以账号登录（密码 + 两步验证），按账号授权行事，见 spec §14.1。

// 常用的 SID。
const (
	SIDSystem         = "S-1-5-18"     // LocalSystem
	SIDAdministrators = "S-1-5-32-544" // BUILTIN\Administrators
)

// ServicePipeBase 是系统服务模式的命名管道名（默认数据目录）。
const ServicePipeBase = `\\.\pipe\lemuni-drive-service`

// UserPipeBase 是用户模式命名管道名的前缀，后接用户 SID。
const UserPipeBase = `\\.\pipe\lemuni-drive-`

// FileSDDL 返回数据目录的安全描述符（SDDL）：受保护的 DACL（P：不继承上级目录），
// 每条 ACE 带 OICI（向子目录与文件继承），FA = 完全控制。
// service 为真时为 SYSTEM + Administrators，否则为 ownerSID + SYSTEM。
func FileSDDL(ownerSID string, service bool) string {
	if service || ownerSID == "" || ownerSID == SIDSystem {
		return "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	}
	return "D:P(A;OICI;FA;;;" + ownerSID + ")(A;OICI;FA;;;SY)"
}

// PipeSDDL 返回本机控制通道命名管道的安全描述符：先拒绝网络登录（NU），再允许本机的所有者。
func PipeSDDL(ownerSID string, service bool) string {
	if service || ownerSID == "" || ownerSID == SIDSystem {
		return "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GA;;;BA)"
	}
	return "D:P(D;;GA;;;NU)(A;;GA;;;" + ownerSID + ")(A;;GA;;;SY)"
}

// PipeName 返回数据目录对应的命名管道名。
// root 为数据目录；def 为这种模式下的默认数据目录（用户模式为当前用户的 %LOCALAPPDATA%\LemuniDrive，
// 系统服务模式为 %ProgramData%\LemuniDrive）。不是默认目录时在后面加目录路径的短哈希，
// 避免两个守护进程抢同一个管道。
func PipeName(root, def, userSID string, service bool) string {
	name := ServicePipeBase
	if !service {
		name = UserPipeBase + userSID
	}
	if def == "" || !samePath(root, def) {
		sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(root))))
		name += "-" + hex.EncodeToString(sum[:4])
	}
	return name
}

// ServiceDefault 返回系统服务模式的默认数据目录（programData 为 %ProgramData%，为空时返回空）。
func ServiceDefault(programData string) string {
	if programData == "" {
		return ""
	}
	return filepath.Join(programData, "LemuniDrive")
}

// IsServiceDir 判断 root 是否是系统服务模式的默认数据目录。普通进程（例如管理员在终端里运行命令行）
// 指定这个目录时也按系统服务模式处理：ACL 保持 SYSTEM + Administrators，连服务的命名管道。
func IsServiceDir(root, programData string) bool {
	def := ServiceDefault(programData)
	return def != "" && samePath(root, def)
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// sensitiveFiles 是数据目录里需要单独收紧 ACL 的文件（已存在时）：主密钥、初始化令牌、数据库与其日志文件、进程锁。
// 新建的文件从数据目录继承 ACL；这里处理升级前就存在、可能带着显式 ACE 的旧文件。
func (d Dir) sensitiveFiles() []string {
	db := d.DBPath()
	return []string{d.MasterKeyPath(), d.SetupTokenPath(), db, db + "-wal", db + "-shm", d.LockPath(), d.ConfigPath()}
}
