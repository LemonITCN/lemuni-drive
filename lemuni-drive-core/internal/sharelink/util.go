package sharelink

import (
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// clean 去掉外部文本里的控制字符与双向文本控制符（防止伪造显示、终端转义注入），并去掉首尾空白。
func clean(s string) string {
	if s == "" {
		return s
	}
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return ' '
		case unicode.IsControl(r):
			return -1
		case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069, r == 0x200E, r == 0x200F, r == 0x2028, r == 0x2029, r == 0xFEFF:
			return -1
		}
		return r
	}, s))
}

// cleanPath 逐段清理分享内路径（保留 / 分隔）。
func cleanPath(p string) string {
	if p == "" || p == "/" {
		return "/"
	}
	segs := strings.Split(strings.Trim(p, "/"), "/")
	for i, s := range segs {
		s = clean(s)
		if s == "" {
			s = "_"
		}
		segs[i] = s
	}
	return "/" + strings.Join(segs, "/")
}

// cleanEntry 返回对外展示用的条目副本。
func cleanEntry(e vfs.ShareEntry) vfs.ShareEntry {
	e.Name = clean(e.Name)
	if e.Name == "" {
		e.Name = "_"
	}
	e.Path = cleanPath(e.Path)
	if e.Thumb != "" && !strings.HasPrefix(e.Thumb, "https://") {
		e.Thumb = ""
	}
	if e.IsDir {
		e.Size = -1
	}
	return e
}

func cleanInfo(i vfs.ShareInfo) vfs.ShareInfo {
	i.Title, i.Owner = clean(i.Title), clean(i.Owner)
	return i
}

// normSharePath 规范化调用方给出的分享内路径。
func normSharePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/", nil
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	c, err := vfs.CleanPath(p)
	if err != nil {
		return "", vfs.Errorf("share", p, vfs.ErrInvalidPath, "分享内路径 %q 不正确", p)
	}
	return c, nil
}

// limiter 是按账号的每分钟次数限制（滑动窗口）。
type limiter struct {
	mu    sync.Mutex
	max   int
	win   time.Duration
	now   func() time.Time
	calls map[string][]time.Time
}

func newLimiter(max int, now func() time.Time) *limiter {
	return &limiter{max: max, win: time.Minute, now: now, calls: map[string][]time.Time{}}
}

// allow 记一次调用；超出时返回建议的等待时间。
func (l *limiter) allow(key string) (bool, time.Duration) {
	if l.max <= 0 {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cut := now.Add(-l.win)
	q := l.calls[key]
	i := 0
	for i < len(q) && !q[i].After(cut) {
		i++
	}
	q = q[i:]
	if len(q) >= l.max {
		l.calls[key] = q
		return false, q[0].Add(l.win).Sub(now)
	}
	l.calls[key] = append(q, now)
	if len(l.calls) > 10000 {
		for k, v := range l.calls {
			if len(v) == 0 || !v[len(v)-1].After(cut) {
				delete(l.calls, k)
			}
		}
	}
	return true, 0
}
