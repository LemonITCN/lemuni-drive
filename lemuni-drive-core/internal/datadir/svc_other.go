//go:build !windows

package datadir

func isWindowsService() bool { return false }
