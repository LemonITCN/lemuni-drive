package tui

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	_ "image/gif" // 二维码图片格式
	_ "image/jpeg"
	_ "image/png"
	"strings"

	"rsc.io/qr"
)

// RenderQR 把文本编成二维码，用半块字符画出（一行字符表示两行模块），四周留 2 个模块的静区。
// ansi 为真时用显式的黑白前景 / 背景色画，深色浅色终端主题都能扫；否则用字符本身表示浅色模块
// （适合深色背景的终端，大部分扫码软件也能识别反色二维码）。
func RenderQR(text string, ansi bool) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	return renderGrid(code.Size, code.Black, ansi), nil
}

// renderGrid 画 size×size 的模块网格（black 判断是否深色模块）。
func renderGrid(size int, black func(x, y int) bool, ansi bool) string {
	const quiet = 2
	n := size + 2*quiet
	dark := func(x, y int) bool {
		x -= quiet
		y -= quiet
		if x < 0 || y < 0 || x >= size || y >= size {
			return false
		}
		return black(x, y)
	}
	var b strings.Builder
	for y := 0; y < n; y += 2 {
		last := ""
		for x := 0; x < n; x++ {
			top, bot := dark(x, y), y+1 < n && dark(x, y+1)
			if y+1 >= n {
				bot = false
			}
			if ansi {
				fg, bg := "97", "107"
				if top {
					fg = "30"
				}
				if bot {
					bg = "40"
				}
				if seq := "\x1b[" + fg + ";" + bg + "m"; seq != last {
					b.WriteString(seq)
					last = seq
				}
				b.WriteString("▀")
				continue
			}
			switch {
			case !top && !bot:
				b.WriteString("█")
			case !top:
				b.WriteString("▀")
			case !bot:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		if ansi {
			b.WriteString("\x1b[0m")
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// QRWidth 返回二维码画出来的宽度（字符数），用于判断终端放不放得下。
func QRWidth(text string) int {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return 0
	}
	return code.Size + 4
}

// ShowQR 在终端画二维码；终端太窄时只提示内容。
func (u *UI) ShowQR(text string) {
	if QRWidth(text) > u.Width()-1 {
		u.Println(u.Yellow(u.T("终端太窄，画不下二维码；请把窗口拉宽，或用下面的内容生成二维码。", "The terminal is too narrow for the QR code; widen it or use the content below.")))
		return
	}
	s, err := RenderQR(text, u.ansi)
	if err != nil {
		u.Error(err.Error())
		return
	}
	u.Printf("%s", s)
}

// 二维码图片上限。
const (
	maxQRImageBytes = 2 << 20
	maxQRImageSide  = 4096
)

// QRFromImage 从 data: 图片（PNG / JPEG / GIF）里识别出二维码模块网格（只处理干净的生成图，不做透视矫正）：
// 二值化后取深色区域的外框，用左上角定位图形的宽度（7 个模块）求模块大小，再取每个模块中心点。
func QRFromImage(dataURL string) (size int, black func(x, y int) bool, err error) {
	i := strings.Index(dataURL, ";base64,")
	if !strings.HasPrefix(dataURL, "data:image/") || i < 0 {
		return 0, nil, errors.New("不是 data: 图片")
	}
	raw := dataURL[i+len(";base64,"):]
	if len(raw) > maxQRImageBytes*4/3+4 {
		return 0, nil, errors.New("二维码图片过大")
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return 0, nil, errors.New("二维码图片格式不正确")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width > maxQRImageSide || cfg.Height > maxQRImageSide {
		return 0, nil, errors.New("二维码图片格式不正确")
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return 0, nil, errors.New("二维码图片格式不正确")
	}
	bd := img.Bounds()
	isDark := func(x, y int) bool {
		r, g, bl, a := img.At(x, y).RGBA()
		if a < 0x8000 {
			return false
		}
		return (299*r+587*g+114*bl)/1000 < 0x8000
	}
	minX, minY, maxX, maxY := bd.Max.X, bd.Max.Y, -1, -1
	for y := bd.Min.Y; y < bd.Max.Y; y++ {
		for x := bd.Min.X; x < bd.Max.X; x++ {
			if isDark(x, y) {
				minX, minY = min(minX, x), min(minY, y)
				maxX, maxY = max(maxX, x), max(maxY, y)
			}
		}
	}
	if maxX < 0 {
		return 0, nil, errors.New("图片里没有二维码")
	}
	// 左上角定位图形第一行：连续 7 个深色模块
	y0 := minY
	run := 0
	for x := minX; x <= maxX && isDark(x, y0); x++ {
		run++
	}
	mod := float64(run) / 7
	if mod < 1 {
		return 0, nil, errors.New("无法识别二维码")
	}
	n := int(float64(maxX-minX+1)/mod + 0.5)
	// 版本 v 的边长是 4v+17
	v := (n - 17 + 2) / 4
	if v < 1 || v > 40 {
		return 0, nil, errors.New("无法识别二维码")
	}
	n = 4*v + 17
	mod = float64(maxX-minX+1) / float64(n)
	modY := float64(maxY-minY+1) / float64(n)
	grid := make([]bool, n*n)
	for yy := 0; yy < n; yy++ {
		for xx := 0; xx < n; xx++ {
			px := minX + int((float64(xx)+0.5)*mod)
			py := minY + int((float64(yy)+0.5)*modY)
			grid[yy*n+xx] = isDark(px, py)
		}
	}
	return n, func(x, y int) bool { return grid[y*n+x] }, nil
}

// ShowQRImage 在终端画 data: 图片里的二维码；识别失败返回错误（调用方改为提示用户用其他方式）。
func (u *UI) ShowQRImage(dataURL string) error {
	size, black, err := QRFromImage(dataURL)
	if err != nil {
		return err
	}
	if size+4 > u.Width()-1 {
		return errors.New(u.T("终端太窄，画不下二维码，请把窗口拉宽", "the terminal is too narrow for the QR code"))
	}
	u.Printf("%s", renderGrid(size, black, u.ansi))
	return nil
}
