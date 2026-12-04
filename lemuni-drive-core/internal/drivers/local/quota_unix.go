//go:build linux || darwin || freebsd

package local

import (
	"context"

	"golang.org/x/sys/unix"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Quota 实现 vfs.Quotaer：根目录所在文件系统的容量（statfs）。
func (s *Storage) Quota(ctx context.Context) (vfs.Quota, error) {
	root, err := s.getRoot()
	if err != nil {
		return vfs.Quota{}, err
	}
	var st unix.Statfs_t
	if err := unix.Statfs(root.Name(), &st); err != nil {
		return vfs.Quota{}, mapErr("quota", "/", err)
	}
	bs := int64(st.Bsize)
	total := int64(st.Blocks) * bs
	free := int64(st.Bavail) * bs
	used := total - int64(st.Bfree)*bs
	return vfs.Quota{Total: total, Used: used, Free: free, Trash: -1}, nil
}
