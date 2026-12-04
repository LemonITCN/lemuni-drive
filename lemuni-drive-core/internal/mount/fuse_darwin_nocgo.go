//go:build darwin && !(cgo && cgofuse)

package mount

import (
	"errors"
	"log/slog"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

const cgofuseCompiled = false

func newDarwinFUSE(Config, *vfscache.Cache, *slog.Logger) (backend, error) {
	return nil, errors.New("本程序编译时没有启用 FUSE 支持（需要 cgo、-tags cgofuse 与 FUSE-T 或 macFUSE 的头文件）；请使用 nfs 挂载")
}
