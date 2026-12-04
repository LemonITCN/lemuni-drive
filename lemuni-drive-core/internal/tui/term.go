package tui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

// 交互结果。
var (
	// ErrBack 用户按了 Esc（或在编号输入里选了 0），返回上一级。
	ErrBack = errors.New("返回")
	// ErrInterrupt 用户按了 Ctrl+C，或输入已结束。
	ErrInterrupt = errors.New("已中断")
)

// Mode 是终端交互方式。
type Mode int

const (
	// ModeAuto 自动判断：输入输出都是终端且支持 ANSI 时用 ModeANSI，否则 ModePlain。
	ModeAuto Mode = iota
	// ModeANSI 原始模式按键 + ANSI 自绘。
	ModeANSI
	// ModePlain 编号输入（逐行读取）。
	ModePlain
)

// Options 是 UI 的参数（测试用；正常使用零值即可）。
type Options struct {
	In   io.Reader // 默认 os.Stdin
	Out  io.Writer // 默认 os.Stdout
	Mode Mode
	// MakeRaw 进入原始模式并返回恢复函数；为 nil 时对终端自动用 x/term。
	MakeRaw func() (restore func(), err error)
	// Size 返回终端宽高；为 nil 时自动获取（取不到时 80×24）。
	Size func() (w, h int)
	Lang Lang
	// EscWait 是区分单独 Esc 与方向键序列的等待时间（默认 30ms）。
	EscWait time.Duration
}

// UI 是终端交互。
type UI struct {
	in      io.Reader
	out     io.Writer
	ansi    bool
	makeRaw func() (func(), error)
	size    func() (int, int)
	lang    Lang
	escWait time.Duration

	// ANSI 模式：后台逐字节读取
	once    sync.Once
	ch      chan byte
	eof     chan struct{}
	pending []byte
	raw     bool

	// 编号模式：逐行读取
	lines *bufio.Reader
	inFD  int
	isTTY bool
}

// New 创建 UI。
func New(o Options) *UI {
	u := &UI{in: o.In, out: o.Out, makeRaw: o.MakeRaw, size: o.Size, lang: o.Lang, escWait: o.EscWait, inFD: -1}
	if u.in == nil {
		u.in = os.Stdin
	}
	if u.out == nil {
		u.out = os.Stdout
	}
	if u.lang == "" {
		u.lang = DetectLang()
	}
	if u.escWait <= 0 {
		u.escWait = 30 * time.Millisecond
	}
	inF, inOK := u.in.(*os.File)
	outF, outOK := u.out.(*os.File)
	if inOK && term.IsTerminal(int(inF.Fd())) {
		u.inFD, u.isTTY = int(inF.Fd()), true
	}
	switch o.Mode {
	case ModeANSI:
		u.ansi = true
	case ModePlain:
		u.ansi = false
	default:
		u.ansi = u.isTTY && outOK && term.IsTerminal(int(outF.Fd())) && os.Getenv("TERM") != "dumb" &&
			os.Getenv("LEMUNI_PLAIN") == "" && enableVT(outF)
	}
	if u.makeRaw == nil && u.isTTY {
		fd := u.inFD
		u.makeRaw = func() (func(), error) {
			st, err := term.MakeRaw(fd)
			if err != nil {
				return nil, err
			}
			return func() { _ = term.Restore(fd, st) }, nil
		}
	}
	if u.size == nil {
		u.size = func() (int, int) {
			if outOK {
				if w, h, err := term.GetSize(int(outF.Fd())); err == nil && w > 0 && h > 0 {
					return w, h
				}
			}
			return 80, 24
		}
	}
	return u
}

// ANSI 是否在用 ANSI 自绘。
func (u *UI) ANSI() bool { return u.ansi }

// Out 返回输出。
func (u *UI) Out() io.Writer { return u.out }

// Width 返回终端宽度（至少 40）。
func (u *UI) Width() int {
	w, _ := u.size()
	if w < 40 {
		w = 40
	}
	return w
}

func (u *UI) height() int {
	_, h := u.size()
	if h < 8 {
		h = 8
	}
	return h
}

// Printf 输出（原始模式下把换行换成回车换行）。
func (u *UI) Printf(format string, a ...any) {
	s := fmt.Sprintf(format, a...)
	if u.raw {
		s = strings.ReplaceAll(s, "\n", "\r\n")
	}
	_, _ = io.WriteString(u.out, s)
}

// Println 输出一行。
func (u *UI) Println(a ...any) { u.Printf("%s\n", fmt.Sprint(a...)) }

// 样式（只在 ANSI 模式下生效）。
func (u *UI) style(code, s string) string {
	if !u.ansi {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// Bold 粗体。
func (u *UI) Bold(s string) string { return u.style("1", s) }

// Dim 暗色。
func (u *UI) Dim(s string) string { return u.style("2", s) }

// Red 红色（错误、危险操作）。
func (u *UI) Red(s string) string { return u.style("31", s) }

// Green 绿色（成功）。
func (u *UI) Green(s string) string { return u.style("32", s) }

// Yellow 黄色（警告）。
func (u *UI) Yellow(s string) string { return u.style("33", s) }

// Error 输出错误。
func (u *UI) Error(msg string) { u.Println(u.Red(u.T("错误：", "Error: ") + Sanitize(msg))) }

// OK 输出成功信息。
func (u *UI) OK(msg string) { u.Println(u.Green(Sanitize(msg))) }

// ---------- 原始模式与按键 ----------

func (u *UI) enterRaw() func() {
	if !u.ansi || u.makeRaw == nil {
		return func() {}
	}
	restore, err := u.makeRaw()
	if err != nil {
		return func() {}
	}
	u.raw = true
	return func() {
		u.raw = false
		restore()
	}
}

func (u *UI) startReader() {
	u.once.Do(func() {
		u.ch = make(chan byte, 256)
		u.eof = make(chan struct{})
		go func() {
			buf := make([]byte, 256)
			for {
				n, err := u.in.Read(buf)
				for i := 0; i < n; i++ {
					u.ch <- buf[i]
				}
				if err != nil {
					close(u.eof)
					return
				}
			}
		}()
	})
}

// readByte 读一个字节；wait < 0 时一直等，否则最多等 wait。ok=false 表示超时，eof=true 表示输入结束。
func (u *UI) readByte(wait time.Duration) (b byte, ok, eof bool) {
	if len(u.pending) > 0 {
		b = u.pending[0]
		u.pending = u.pending[1:]
		return b, true, false
	}
	u.startReader()
	if wait < 0 {
		select {
		case b = <-u.ch:
			return b, true, false
		case <-u.eof:
			select {
			case b = <-u.ch:
				return b, true, false
			default:
				return 0, false, true
			}
		}
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case b = <-u.ch:
		return b, true, false
	case <-u.eof:
		select {
		case b = <-u.ch:
			return b, true, false
		default:
			return 0, false, true
		}
	case <-t.C:
		return 0, false, false
	}
}

type keyKind int

const (
	kRune keyKind = iota
	kUp
	kDown
	kLeft
	kRight
	kHome
	kEnd
	kPgUp
	kPgDn
	kEnter
	kEsc
	kBackspace
	kCtrlC
	kCtrlU
	kEOF
	kOther
)

type key struct {
	kind keyKind
	r    rune
}

func (u *UI) readKey() key {
	b, _, eof := u.readByte(-1)
	if eof {
		return key{kind: kEOF}
	}
	switch b {
	case 0x1b:
		n, ok, _ := u.readByte(u.escWait)
		if !ok {
			return key{kind: kEsc}
		}
		if n != '[' && n != 'O' {
			return key{kind: kEsc}
		}
		var params []byte
		for i := 0; i < 16; i++ {
			c, ok, _ := u.readByte(u.escWait)
			if !ok {
				return key{kind: kOther}
			}
			if c >= 0x40 && c <= 0x7e {
				switch c {
				case 'A':
					return key{kind: kUp}
				case 'B':
					return key{kind: kDown}
				case 'C':
					return key{kind: kRight}
				case 'D':
					return key{kind: kLeft}
				case 'H':
					return key{kind: kHome}
				case 'F':
					return key{kind: kEnd}
				case '~':
					switch string(params) {
					case "1", "7":
						return key{kind: kHome}
					case "4", "8":
						return key{kind: kEnd}
					case "5":
						return key{kind: kPgUp}
					case "6":
						return key{kind: kPgDn}
					}
				}
				return key{kind: kOther}
			}
			params = append(params, c)
		}
		return key{kind: kOther}
	case '\r':
		if n, ok, _ := u.readByte(time.Millisecond); ok && n != '\n' {
			u.pending = append([]byte{n}, u.pending...)
		}
		return key{kind: kEnter}
	case '\n':
		return key{kind: kEnter}
	case 3:
		return key{kind: kCtrlC}
	case 4:
		return key{kind: kEOF}
	case 0x7f, 8:
		return key{kind: kBackspace}
	case 21:
		return key{kind: kCtrlU}
	}
	if b < 0x20 {
		return key{kind: kOther}
	}
	if b < 0x80 {
		return key{kind: kRune, r: rune(b)}
	}
	buf := []byte{b}
	need := 0
	switch {
	case b&0xe0 == 0xc0:
		need = 1
	case b&0xf0 == 0xe0:
		need = 2
	case b&0xf8 == 0xf0:
		need = 3
	}
	for i := 0; i < need; i++ {
		c, ok, _ := u.readByte(50 * time.Millisecond)
		if !ok {
			break
		}
		buf = append(buf, c)
	}
	r, _ := utf8.DecodeRune(buf)
	if r == utf8.RuneError {
		return key{kind: kOther}
	}
	return key{kind: kRune, r: r}
}

// readLine 在编号模式下读一行。
func (u *UI) readLine() (string, error) {
	if u.lines == nil {
		u.lines = bufio.NewReader(u.in)
	}
	s, err := u.lines.ReadString('\n')
	if err != nil && (s == "" || !errors.Is(err, io.EOF)) {
		return "", ErrInterrupt
	}
	return strings.TrimRight(s, "\r\n"), nil
}

// ---------- 选择 ----------

// Item 是选择列表的一项。
type Item struct {
	Label string
	// Hint 是灰色的补充说明（状态、大小等）。
	Hint string
	// Disabled 的项不可选。
	Disabled bool
}

// Select 让用户从 items 里选一项，返回下标。Esc 返回 ErrBack，Ctrl+C 返回 ErrInterrupt。
func (u *UI) Select(title string, items []Item, def int) (int, error) {
	if len(items) == 0 {
		return -1, ErrBack
	}
	if def < 0 || def >= len(items) {
		def = 0
	}
	if !u.ansi {
		return u.selectPlain(title, items)
	}
	restore := u.enterRaw()
	defer restore()
	_, _ = io.WriteString(u.out, "\x1b[?25l")
	defer func() { _, _ = io.WriteString(u.out, "\x1b[?25h") }()
	cur, top, drawn := def, 0, 0
	for items[cur].Disabled && cur < len(items)-1 {
		cur++
	}
	var digits string
	var digitAt time.Time
	draw := func() {
		w := u.Width()
		view := u.height() - 5
		if view < 3 {
			view = 3
		}
		if cur < top {
			top = cur
		}
		if cur >= top+view {
			top = cur - view + 1
		}
		var b strings.Builder
		if drawn > 0 {
			fmt.Fprintf(&b, "\x1b[%dF\x1b[J", drawn)
		}
		lines := 0
		if title != "" {
			b.WriteString(u.Bold(Truncate(Sanitize(title), w-1)) + "\r\n")
			lines++
		}
		end := top + view
		if end > len(items) {
			end = len(items)
		}
		numW := len(strconv.Itoa(len(items)))
		for i := top; i < end; i++ {
			it := items[i]
			num := fmt.Sprintf("%*d ", numW, i+1)
			label := Sanitize(it.Label)
			avail := w - 3 - len(num)
			line := Truncate(label, avail)
			if it.Hint != "" && Width(line)+2 < avail {
				line += "  " + u.Dim(Truncate(Sanitize(it.Hint), avail-Width(line)-2))
			}
			switch {
			case i == cur:
				// 选中行反色显示（反色里不再嵌暗色）
				text := label
				if it.Hint != "" {
					text += "  " + Sanitize(it.Hint)
				}
				b.WriteString("\x1b[7m> " + num + Pad(text, avail) + "\x1b[0m")
			case it.Disabled:
				b.WriteString("  " + u.Dim(num+line))
			default:
				b.WriteString("  " + num + line)
			}
			b.WriteString("\r\n")
			lines++
		}
		more := ""
		if len(items) > view {
			more = fmt.Sprintf("  %d/%d", cur+1, len(items))
		}
		b.WriteString(u.Dim(Truncate(u.T("↑↓ 选择  回车 确认  Esc 返回", "Up/Down select  Enter confirm  Esc back")+more, w-1)) + "\r\n")
		lines++
		drawn = lines
		_, _ = io.WriteString(u.out, b.String())
	}
	clear := func() {
		if drawn > 0 {
			fmt.Fprintf(u.out, "\x1b[%dF\x1b[J", drawn)
			drawn = 0
		}
	}
	move := func(d int) {
		n := cur
		for i := 0; i < len(items); i++ {
			n += d
			if n < 0 {
				n = 0
				break
			}
			if n >= len(items) {
				n = len(items) - 1
				break
			}
			if !items[n].Disabled {
				cur = n
				return
			}
		}
	}
	draw()
	for {
		k := u.readKey()
		switch k.kind {
		case kUp:
			move(-1)
		case kDown:
			move(1)
		case kPgUp:
			move(-(u.height() - 6))
		case kPgDn:
			move(u.height() - 6)
		case kHome:
			cur = 0
			move(0)
		case kEnd:
			cur = len(items) - 1
		case kEnter:
			if items[cur].Disabled {
				continue
			}
			clear()
			if title != "" {
				u.Printf("%s %s\n", u.Dim(Truncate(Sanitize(title), u.Width()/2)+" >"), Sanitize(items[cur].Label))
			}
			return cur, nil
		case kEsc, kLeft:
			clear()
			return -1, ErrBack
		case kCtrlC, kEOF:
			clear()
			return -1, ErrInterrupt
		case kRune:
			switch {
			case k.r == 'k':
				move(-1)
			case k.r == 'j':
				move(1)
			case k.r == 'q':
				clear()
				return -1, ErrBack
			case k.r >= '0' && k.r <= '9':
				if time.Since(digitAt) > time.Second {
					digits = ""
				}
				digits += string(k.r)
				digitAt = time.Now()
				if n, err := strconv.Atoi(digits); err == nil && n >= 1 && n <= len(items) && !items[n-1].Disabled {
					cur = n - 1
				} else if n, err := strconv.Atoi(string(k.r)); err == nil && n >= 1 && n <= len(items) {
					digits = string(k.r)
					cur = n - 1
				}
			}
		}
		draw()
	}
}

func (u *UI) selectPlain(title string, items []Item) (int, error) {
	for {
		if title != "" {
			u.Println(Sanitize(title))
		}
		for i, it := range items {
			line := fmt.Sprintf("  %d) %s", i+1, Sanitize(it.Label))
			if it.Hint != "" {
				line += "  (" + Sanitize(it.Hint) + ")"
			}
			if it.Disabled {
				line += " " + u.T("[不可用]", "[unavailable]")
			}
			u.Println(Truncate(line, u.Width()-1))
		}
		u.Println("  0) " + u.T("返回", "Back"))
		u.Printf("%s [1-%d]: ", u.T("请输入编号", "Enter a number"), len(items))
		s, err := u.readLine()
		if err != nil {
			return -1, err
		}
		s = strings.TrimSpace(s)
		if s == "0" || strings.EqualFold(s, "q") {
			return -1, ErrBack
		}
		n, err := strconv.Atoi(s)
		if err == nil && n >= 1 && n <= len(items) && !items[n-1].Disabled {
			return n - 1, nil
		}
		u.Println(u.T("编号不正确，请重新输入。", "Invalid number, try again."))
	}
}

// ---------- 输入 ----------

// InputOptions 是输入框选项。
type InputOptions struct {
	// Default 直接回车时使用的值。
	Default string
	// Secret 隐藏输入（密码、密钥）。
	Secret bool
	// Required 不允许空值。
	Required bool
	// Validate 校验输入，返回的错误说明会显示后让用户重输。
	Validate func(string) error
}

// Input 读取一行输入。Esc 返回 ErrBack，Ctrl+C 返回 ErrInterrupt。
func (u *UI) Input(prompt string, o InputOptions) (string, error) {
	for {
		p := Sanitize(prompt)
		if o.Default != "" && !o.Secret {
			p += " " + u.Dim("["+Sanitize(o.Default)+"]")
		}
		p += ": "
		var s string
		var err error
		if u.ansi {
			s, err = u.editLine(p, o.Secret)
		} else {
			u.Printf("%s", p)
			if o.Secret && u.isTTY {
				var b []byte
				b, err = term.ReadPassword(u.inFD)
				u.Println()
				if err != nil {
					err = ErrInterrupt
				}
				s = string(b)
			} else {
				s, err = u.readLine()
			}
		}
		if err != nil {
			return "", err
		}
		if !o.Secret {
			s = strings.TrimSpace(s)
		}
		if s == "" {
			s = o.Default
		}
		if s == "" && o.Required {
			u.Println(u.Yellow(u.T("此项必填。", "This field is required.")))
			continue
		}
		if o.Validate != nil {
			if verr := o.Validate(s); verr != nil {
				u.Println(u.Yellow(Sanitize(verr.Error())))
				continue
			}
		}
		return s, nil
	}
}

// editLine 是原始模式下的单行编辑：可打印字符、退格、Ctrl+U 清空、回车确认、Esc 取消。
func (u *UI) editLine(prompt string, secret bool) (string, error) {
	restore := u.enterRaw()
	defer restore()
	var buf []rune
	redraw := func() {
		shown := string(buf)
		if secret {
			shown = ""
		}
		w := u.Width() - Width(prompt) - 1
		if w < 8 {
			w = 8
		}
		if Width(shown) > w {
			// 只显示末尾
			rs := []rune(shown)
			for Width(string(rs)) > w-1 {
				rs = rs[1:]
			}
			shown = "…" + string(rs)
		}
		fmt.Fprintf(u.out, "\r\x1b[K%s%s", prompt, shown)
	}
	redraw()
	for {
		k := u.readKey()
		switch k.kind {
		case kEnter:
			_, _ = io.WriteString(u.out, "\r\n")
			return string(buf), nil
		case kEsc:
			_, _ = io.WriteString(u.out, "\r\n")
			return "", ErrBack
		case kCtrlC, kEOF:
			_, _ = io.WriteString(u.out, "\r\n")
			return "", ErrInterrupt
		case kBackspace:
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
			}
		case kCtrlU:
			buf = buf[:0]
		case kRune:
			if len(buf) < 4096 {
				buf = append(buf, k.r)
			}
		default:
			continue
		}
		redraw()
	}
}

// Confirm 询问是 / 否。Esc 返回 ErrBack。
func (u *UI) Confirm(prompt string, def bool) (bool, error) {
	hint := "[y/N]"
	if def {
		hint = "[Y/n]"
	}
	if !u.ansi {
		for {
			u.Printf("%s %s: ", Sanitize(prompt), hint)
			s, err := u.readLine()
			if err != nil {
				return false, err
			}
			switch strings.ToLower(strings.TrimSpace(s)) {
			case "":
				return def, nil
			case "y", "yes", "是":
				return true, nil
			case "n", "no", "否":
				return false, nil
			}
		}
	}
	restore := u.enterRaw()
	defer restore()
	fmt.Fprintf(u.out, "%s %s ", Sanitize(prompt), hint)
	for {
		k := u.readKey()
		switch {
		case k.kind == kEnter:
			u.Printf("%s\n", map[bool]string{true: "y", false: "n"}[def])
			return def, nil
		case k.kind == kRune && (k.r == 'y' || k.r == 'Y'):
			u.Printf("y\n")
			return true, nil
		case k.kind == kRune && (k.r == 'n' || k.r == 'N'):
			u.Printf("n\n")
			return false, nil
		case k.kind == kEsc:
			u.Printf("\n")
			return false, ErrBack
		case k.kind == kCtrlC || k.kind == kEOF:
			u.Printf("\n")
			return false, ErrInterrupt
		}
	}
}

// Pause 等用户按回车（或任意键）继续。
func (u *UI) Pause() error {
	msg := u.Dim(u.T("按回车继续", "Press Enter to continue"))
	if !u.ansi {
		u.Printf("%s", msg)
		_, err := u.readLine()
		return err
	}
	restore := u.enterRaw()
	defer restore()
	fmt.Fprintf(u.out, "%s", msg)
	k := u.readKey()
	_, _ = io.WriteString(u.out, "\r\x1b[K")
	if k.kind == kCtrlC || k.kind == kEOF {
		return ErrInterrupt
	}
	return nil
}

// Clear 清屏（只在 ANSI 模式下）。
func (u *UI) Clear() {
	if u.ansi {
		_, _ = io.WriteString(u.out, "\x1b[H\x1b[2J")
	}
}
