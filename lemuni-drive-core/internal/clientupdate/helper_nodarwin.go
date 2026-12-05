//go:build !darwin

package clientupdate

import (
	"errors"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/selfupdate"
)

func (h *helper) installApp() error { return errors.New("LemuniDrive.app 只能在 macOS 上安装") }

// relaunchApp 重新打开 LemuniDrive（界面程序或 AppImage 独立启动，不随替换程序退出）。
func relaunchApp(_, p string) error { return selfupdate.SpawnDetached(p) }
