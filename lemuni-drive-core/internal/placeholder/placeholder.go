// Package placeholder 是系统级占位文件（docs/spec.md §9.2）：像 OneDrive 那样在本机目录里放「占位文件」，
// 打开时按需下载（hydration），可以「释放空间」（只保留占位）或「始终保留在此设备上」（固定）。
//
//   - Windows：Cloud Files API（cfapi）同步根，实现在 cfapi_windows.go（仅 amd64 / arm64），无头 Windows 也能用。
//     资源管理器导航窗格入口、右键菜单与状态图标由 Windows 客户端通过 StorageProviderSyncRootManager 注册，不在内核里。
//   - macOS：File Provider 扩展，在 macOS 客户端里实现（经本机控制通道调用守护进程），不在本包。
//   - 其他平台：没有系统级占位，Start 返回 ErrUnsupported；用虚拟盘 + 缓存上限 + 释放缓存代替。
package placeholder

import (
	"errors"
	"log/slog"
	"regexp"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
)

// ErrUnsupported 表示本平台没有系统级占位。
var ErrUnsupported = errors.New("本平台不支持系统级占位文件（仅 Windows 10 1709 及以上）")

// Options 是 Start 的参数。
type Options struct {
	// ID 同步根标识（[A-Za-z0-9_-]{1,64}），与挂载 ID 同一命名规则。
	ID string
	// Name 显示名。
	Name string
	// Path 本机同步根目录；空表示默认 %USERPROFILE%\LemuniDrive\<名字>。
	Path string
	// Source 统一命名空间里的源目录。
	Source string

	FS        engine.FS
	Principal *engine.Principal

	ProviderName    string // 默认 LemuniDrive
	ProviderVersion string // 默认 1.0
	Logger          *slog.Logger
	// OnEvent 状态变化回调（不得阻塞）。
	OnEvent func(Event)
	// UploadDelay 本地修改后多久上传（默认 2 秒，与挂载缓存一致）。
	UploadDelay time.Duration
}

// Event 是占位同步事件。
type Event struct {
	Type  string `json:"type"` // hydrate.done / hydrate.failed / upload.done / upload.failed / delete.failed / rename.failed
	Path  string `json:"path"` // 相对同步根
	Error string `json:"error,omitempty"`
}

// Status 是同步根状态。
type Status struct {
	ID         string    `json:"id"`
	Path       string    `json:"path"`
	Source     string    `json:"source"`
	Connected  bool      `json:"connected"`
	Hydrations int64     `json:"hydrations"`
	Uploads    int64     `json:"uploads"`
	Pending    int       `json:"pending"`
	LastError  string    `json:"last_error,omitempty"`
	Since      time.Time `json:"since"`
}

var idRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func validateID(id string) error {
	if !idRE.MatchString(id) {
		return errors.New("同步根 ID 只能包含字母、数字、下划线与连字符（1 到 64 个字符）")
	}
	return nil
}
