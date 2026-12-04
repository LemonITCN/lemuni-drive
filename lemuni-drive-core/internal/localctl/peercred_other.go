//go:build unix && !linux && !android && !darwin && !freebsd

package localctl

// peerUIDFd 在取不到对端凭据的平台上返回 errPeerCredUnsupported，
// 此时只依靠数据目录 0700 + socket 0600 的文件权限保护。
func peerUIDFd(int) (int, error) { return -1, errPeerCredUnsupported }
