//go:build darwin || freebsd

package localctl

import "golang.org/x/sys/unix"

// peerUIDFd 用 LOCAL_PEERCRED 读取对端 UID（macOS、iOS、FreeBSD）。
func peerUIDFd(fd int) (int, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return -1, err
	}
	return int(cred.Uid), nil
}
