//go:build !windows

package datadir

// 类 Unix 上数据目录用权限位保护（目录 0700、敏感文件 0600，见 EnsureDir 与各文件的创建处）。

// ServiceMode 只在 Windows 上有意义。
func (d Dir) ServiceMode() bool { return false }

func (d Dir) secureTree() error { return nil }

// SecureFile 在类 Unix 上不需要额外处理（文件创建时已是 0600）。
func (d Dir) SecureFile(string) error { return nil }
