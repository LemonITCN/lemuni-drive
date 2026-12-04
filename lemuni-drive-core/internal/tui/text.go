// Package tui 是 lemuni-drive 的交互式菜单（spec §5.1）与命令行共用的终端交互：
// 用 x/term 原始模式 + ANSI 自绘（上下键选择、回车确认、Esc 返回），终端不支持 ANSI 时退化为编号输入；
// 中英文跟随 LANG（可用 LEMUNI_LANG=zh|en 指定）。
package tui

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// Lang 是界面语言：zh 或 en。
type Lang string

const (
	LangZH Lang = "zh"
	LangEN Lang = "en"
)

// DetectLang 按 LEMUNI_LANG > LC_ALL > LC_MESSAGES > LANG 判断语言；都没有或是 C / POSIX 时用中文
// （Windows 上看系统界面语言）。
func DetectLang() Lang {
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("LEMUNI_LANG"))); v != "" {
		if strings.HasPrefix(v, "en") {
			return LangEN
		}
		return LangZH
	}
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		v := strings.ToLower(strings.TrimSpace(os.Getenv(k)))
		if v == "" || v == "c" || v == "posix" || strings.HasPrefix(v, "c.") {
			continue
		}
		if strings.HasPrefix(v, "zh") {
			return LangZH
		}
		return LangEN
	}
	if runtime.GOOS == "windows" {
		return systemLang()
	}
	return LangZH
}

// T 按语言二选一。
func (u *UI) T(zh, en string) string {
	if u.lang == LangEN {
		return en
	}
	return zh
}

// Lang 返回界面语言。
func (u *UI) Lang() Lang { return u.lang }

// RuneWidth 返回字符在终端里的显示宽度（东亚宽字符为 2，组合字符与控制字符为 0）。
func RuneWidth(r rune) int {
	switch {
	case r == 0 || r < 32 || (r >= 0x7f && r < 0xa0):
		return 0
	case r >= 0x300 && r <= 0x36f, r >= 0x200b && r <= 0x200f, r == 0xfe0f:
		return 0
	case r >= 0x1100 && (r <= 0x115f || r == 0x2329 || r == 0x232a ||
		(r >= 0x2e80 && r <= 0xa4cf && r != 0x303f) ||
		(r >= 0xac00 && r <= 0xd7a3) ||
		(r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe30 && r <= 0xfe6f) ||
		(r >= 0xff00 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6) ||
		(r >= 0x1f300 && r <= 0x1f64f) ||
		(r >= 0x1f900 && r <= 0x1f9ff) ||
		(r >= 0x20000 && r <= 0x3fffd)):
		return 2
	}
	return 1
}

// Width 返回字符串的显示宽度。
func Width(s string) int {
	n := 0
	for _, r := range s {
		n += RuneWidth(r)
	}
	return n
}

// Truncate 把字符串截到显示宽度 w 以内（超出时末尾用 …）。
func Truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if Width(s) <= w {
		return s
	}
	var b strings.Builder
	cur := 0
	for _, r := range s {
		rw := RuneWidth(r)
		if cur+rw > w-1 {
			break
		}
		b.WriteRune(r)
		cur += rw
	}
	b.WriteString("…")
	return b.String()
}

// Pad 在右侧补空格到显示宽度 w（超出时截断）。
func Pad(s string, w int) string {
	s = Truncate(s, w)
	if d := w - Width(s); d > 0 {
		return s + strings.Repeat(" ", d)
	}
	return s
}

// Sanitize 去掉控制字符（防止文件名、错误信息里的转义序列操纵终端）。
func Sanitize(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "?")
	}
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return '?'
		}
		return r
	}, s)
}

// Size 把字节数换成易读的大小。
func Size(n int64) string {
	if n < 0 {
		return "-"
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 5; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// Time 把时间换成本地短格式（零值为 -）。
func Time(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// Table 把行渲染成按列对齐的文本（每列宽度取内容最大宽度，最后一列不补空格），总宽度超过 max 时截断最后一列。
func Table(rows [][]string, max int) string {
	if len(rows) == 0 {
		return ""
	}
	cols := 0
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	w := make([]int, cols)
	for _, r := range rows {
		for i, c := range r {
			if i < cols-1 {
				if x := Width(c); x > w[i] {
					w[i] = x
				}
			}
		}
	}
	var b strings.Builder
	for _, r := range rows {
		var line strings.Builder
		for i, c := range r {
			c = Sanitize(c)
			if i < len(r)-1 {
				line.WriteString(Pad(c, w[i]))
				line.WriteString("  ")
			} else {
				line.WriteString(c)
			}
		}
		s := strings.TrimRight(line.String(), " ")
		if max > 0 {
			s = Truncate(s, max)
		}
		b.WriteString(s)
		b.WriteByte('\n')
	}
	return b.String()
}
