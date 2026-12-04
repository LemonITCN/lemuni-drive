//go:build !linux && !darwin && !freebsd && !windows

package local

import (
	"context"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Quota 在本平台不支持。
func (s *Storage) Quota(ctx context.Context) (vfs.Quota, error) {
	return vfs.Quota{}, vfs.Errorf("quota", "/", vfs.ErrNotSupported, "本平台不支持查询磁盘容量")
}
