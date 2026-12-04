//go:build tools

// 本文件只为把 gomobile 的版本固定在 go.mod 里（scripts/build-mobile-*.sh 用同一版本编译 gomobile 与 gobind），
// 不参与任何构建。
package mobile

import (
	_ "golang.org/x/mobile/bind"
	_ "golang.org/x/mobile/cmd/gobind"
	_ "golang.org/x/mobile/cmd/gomobile"
)
