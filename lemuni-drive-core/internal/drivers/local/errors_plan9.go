//go:build plan9

package local

import "syscall"

func classifyErrno(e syscall.Errno) (error, string) { return nil, "" }
