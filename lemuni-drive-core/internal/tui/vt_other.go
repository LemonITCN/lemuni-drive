//go:build !windows

package tui

import "os"

func enableVT(*os.File) bool { return true }
