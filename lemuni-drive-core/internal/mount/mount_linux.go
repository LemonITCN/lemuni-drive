//go:build linux && !android

package mount

import (
	"fmt"
	"log/slog"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

func autoBackend() string { return BackendFUSE }

func isCaseInsensitiveOS() bool { return false }

// DefaultMountPoint 返回默认挂载点 ~/LemuniDrive/<名字>。
func DefaultMountPoint(name string) (string, error) { return defaultUnixMountPoint(name) }

// Backends 返回本机可用的挂载方式。Linux 的 NFS 挂载需要 root，因此不提供。
func Backends() []BackendInfo {
	ok, reason := fuseAvailable()
	return []BackendInfo{
		{Kind: BackendFUSE, Available: ok, Default: true, Reason: reason},
		{Kind: BackendWebDAV, Available: true},
	}
}

func newBackend(kind string, cfg Config, c *vfscache.Cache, log *slog.Logger) (backend, error) {
	switch kind {
	case BackendFUSE:
		return newFUSEBackend(cfg, c, log), nil
	case BackendWebDAV:
		return newWebDAVBackend(cfg, c, log), nil
	}
	return nil, fmt.Errorf("Linux 不支持挂载方式 %s（可选 fuse、webdav）", kind)
}
