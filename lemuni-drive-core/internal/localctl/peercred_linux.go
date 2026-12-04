//go:build linux || android

package localctl

import "golang.org/x/sys/unix"

// peerUIDFd 用 SO_PEERCRED 读取对端 UID。
func peerUIDFd(fd int) (int, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return -1, err
	}
	return int(cred.Uid), nil
}
