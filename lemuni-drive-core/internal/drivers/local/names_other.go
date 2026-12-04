//go:build !windows

package local

// checkPlatformPath 在非 Windows 平台上无额外限制（vfs.CleanPath 已经校验过）。
func checkPlatformPath(op, p string) error { return nil }
