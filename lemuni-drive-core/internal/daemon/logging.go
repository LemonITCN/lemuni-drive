package daemon

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// 运行日志（spec §4.1）：<数据目录>/logs/lemuni-drive-YYYY-MM-DD.log，按天轮转（本地时区），保留 14 天，文件 0600。
const (
	logPrefix   = "lemuni-drive-"
	logSuffix   = ".log"
	logKeepDays = 14
)

// LogFileName 返回某天的日志文件名（lemuni-drive logs 命令按它查找）。
func LogFileName(t time.Time) string { return logPrefix + t.Format("2006-01-02") + logSuffix }

// LogFiles 列出日志目录里的日志文件（按日期从旧到新）。
func LogFiles(dir string) []string {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range des {
		n := d.Name()
		if !d.IsDir() && strings.HasPrefix(n, logPrefix) && strings.HasSuffix(n, logSuffix) {
			out = append(out, filepath.Join(dir, n))
		}
	}
	sort.Strings(out)
	return out
}

// dailyFile 是按天轮转的日志文件。
type dailyFile struct {
	mu   sync.Mutex
	dir  string
	day  string
	f    *os.File
	now  func() time.Time
	keep int
}

func newDailyFile(dir string) (*dailyFile, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	d := &dailyFile{dir: dir, now: time.Now, keep: logKeepDays}
	if err := d.rotate(d.now()); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *dailyFile) rotate(now time.Time) error {
	day := now.Format("2006-01-02")
	if d.f != nil && day == d.day {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(d.dir, LogFileName(now)), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if d.f != nil {
		_ = d.f.Close()
	}
	d.f, d.day = f, day
	d.prune(now)
	return nil
}

// prune 删除超过保留天数的日志。
func (d *dailyFile) prune(now time.Time) {
	cut := now.AddDate(0, 0, -d.keep).Format("2006-01-02")
	for _, p := range LogFiles(d.dir) {
		day := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), logPrefix), logSuffix)
		if day < cut {
			_ = os.Remove(p)
		}
	}
}

func (d *dailyFile) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.rotate(d.now()); err != nil && d.f == nil {
		return 0, err
	}
	return d.f.Write(p)
}

func (d *dailyFile) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.f == nil {
		return nil
	}
	err := d.f.Close()
	d.f = nil
	return err
}

// parseLevel 把 debug / info / warn / error 换成 slog 级别。
func parseLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}

// newLogger 创建同时写日志文件与（前台运行时）标准错误的日志器。
func newLogger(logsDir string, level *slog.LevelVar, toStderr bool) (*slog.Logger, io.Closer, error) {
	f, err := newDailyFile(logsDir)
	if err != nil {
		return nil, nil, err
	}
	var w io.Writer = f
	if toStderr {
		w = io.MultiWriter(f, os.Stderr)
	}
	h := slog.NewTextHandler(w, &slog.HandlerOptions{Level: level})
	return slog.New(h), f, nil
}
