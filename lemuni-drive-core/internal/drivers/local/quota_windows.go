//go:build windows

package local

import (
	"context"

	"golang.org/x/sys/windows"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Quota 实现 vfs.Quotaer：根目录所在磁盘的容量（GetDiskFreeSpaceEx，已考虑用户配额）。
func (s *Storage) Quota(ctx context.Context) (vfs.Quota, error) {
	root, err := s.getRoot()
	if err != nil {
		return vfs.Quota{}, err
	}
	p, err := windows.UTF16PtrFromString(root.Name())
	if err != nil {
		return vfs.Quota{}, vfs.Errorf("quota", "/", vfs.ErrInvalidConfig, "根目录路径不合法")
	}
	var freeAvail, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeAvail, &total, &totalFree); err != nil {
		return vfs.Quota{}, mapErr("quota", "/", err)
	}
	return vfs.Quota{Total: int64(total), Used: int64(total - totalFree), Free: int64(freeAvail), Trash: -1}, nil
}
