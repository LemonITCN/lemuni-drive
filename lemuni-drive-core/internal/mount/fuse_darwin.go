//go:build darwin && cgo && cgofuse

package mount

import (
	"log/slog"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache"
)

const cgofuseCompiled = true

func newDarwinFUSE(cfg Config, c *vfscache.Cache, log *slog.Logger) (backend, error) {
	opts := []string{"-o", "volname=" + cfg.Name, "-o", "fsname=lemuni-drive", "-o", "noappledouble"}
	if c.ReadOnly() {
		opts = append(opts, "-o", "rdonly")
	}
	return newCgofuseBackend(BackendFUSE, cfg, c, log, cfg.MountPoint, opts), nil
}
