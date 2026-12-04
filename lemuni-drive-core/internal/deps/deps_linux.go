//go:build tools && linux

package deps

// Linux 虚拟盘（go-fuse，纯 Go）。
import (
	_ "github.com/hanwen/go-fuse/v2/fs"
	_ "golang.org/x/sys/unix"
)
