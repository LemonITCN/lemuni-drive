//go:build (!linux && !darwin && !windows) || android

package mount

import (
	"fmt"
	"log/slog"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

func autoBackend() string { return BackendWebDAV }

func isCaseInsensitiveOS() bool { return false }

// DefaultMountPoint 返回默认挂载点 ~/LemuniDrive/<名字>（本平台只有 WebDAV，实际不使用）。
func DefaultMountPoint(name string) (string, error) { return defaultUnixMountPoint(name) }

// Backends 返回本机可用的挂载方式。
func Backends() []BackendInfo {
	return []BackendInfo{{Kind: BackendWebDAV, Available: true, Default: true}}
}

func newBackend(kind string, cfg Config, c *vfscache.Cache, log *slog.Logger) (backend, error) {
	if kind == BackendWebDAV {
		return newWebDAVBackend(cfg, c, log), nil
	}
	return nil, fmt.Errorf("本平台只支持 WebDAV 挂载方式")
}
