//go:build unix

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// ignoreSIGPIPE 守护进程的标准输出 / 标准错误接在管道上、而读端先退出时，写入会收到 SIGPIPE；
// 接住它让写操作返回 EPIPE，守护进程照常运行并能走正常的退出流程，而不是被信号直接杀掉。
func ignoreSIGPIPE() { signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE) }
