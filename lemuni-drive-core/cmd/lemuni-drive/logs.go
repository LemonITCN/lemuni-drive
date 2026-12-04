package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/daemon"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
)

func init() {
	register(command{Name: "logs", Usage: "logs [-f] [-n 行数] [--console]              查看日志", Run: cmdLogs})
}

// latestLog 返回最新的日志文件（console 为真时是后台守护进程的控制台输出）。
func latestLog(d datadir.Dir, console bool) string {
	if console {
		return filepath.Join(d.LogsPath(), daemon.ConsoleLog)
	}
	files := daemon.LogFiles(d.LogsPath())
	if len(files) == 0 {
		return ""
	}
	return files[len(files)-1]
}

// tailLines 返回文件最后 n 行（最多读最后 4 MiB）。
func tailLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > 4<<20 {
		_, _ = f.Seek(-4<<20, io.SeekEnd)
	}
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > n {
			lines = lines[1:]
		}
	}
	return lines, sc.Err()
}

func cmdLogs(name string, args []string) int {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	data := dataFlag(fs)
	follow := fs.Bool("f", false, "持续输出新日志")
	n := fs.Int("n", 100, "显示最后多少行")
	console := fs.Bool("console", false, "查看后台守护进程的控制台输出（启动失败时看这里）")
	if _, err := parseFlags(fs, args); err != nil {
		return runCmd(err)
	}
	d, err := dataDir(*data)
	if err != nil {
		return fail(err)
	}
	path := latestLog(d, *console)
	if path == "" {
		fmt.Fprintln(stderr, "还没有日志（", d.LogsPath(), "）")
		if !*follow {
			return 0
		}
	}
	if path != "" {
		lines, err := tailLines(path, *n)
		if err != nil && !os.IsNotExist(err) {
			return fail(err)
		}
		for _, l := range lines {
			fmt.Fprintln(stdout, l)
		}
	}
	if !*follow {
		return 0
	}
	var f *os.File
	var off int64
	open := func(p string, fromEnd bool) {
		if f != nil {
			f.Close()
		}
		f, off = nil, 0
		if p == "" {
			return
		}
		if nf, err := os.Open(p); err == nil {
			f = nf
			if fromEnd {
				off, _ = f.Seek(0, io.SeekEnd)
			}
		}
	}
	open(path, true)
	buf := make([]byte, 32<<10)
	for {
		time.Sleep(500 * time.Millisecond)
		if np := latestLog(d, *console); np != path {
			path = np
			open(path, false) // 新的一天：从头输出
		}
		if f == nil {
			open(path, false)
			continue
		}
		if fi, err := f.Stat(); err == nil && fi.Size() < off {
			_, _ = f.Seek(0, io.SeekStart)
			off = 0
		}
		for {
			k, err := f.Read(buf)
			if k > 0 {
				_, _ = stdout.Write(buf[:k])
				off += int64(k)
			}
			if err != nil || k == 0 {
				break
			}
		}
	}
}
