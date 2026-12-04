package mobile

import (
	"os"
	"testing"
)

// TestMain 给整个测试进程固定一个长期有效的 TMPDIR。
// 内核启动时，TMPDIR 没设置就会把进程临时目录指到数据目录下（Android 默认的 /data/local/tmp 对 App 不可写，见 setupTempDir），
// 数据目录随用例结束被删除后，后面用例的 t.TempDir() 会找不到目录（CI 的 Linux 上没有 TMPDIR，macOS 本机有，所以只在 CI 出现）。
func TestMain(m *testing.M) {
	if os.Getenv("TMPDIR") == "" {
		dir, err := os.MkdirTemp("", "lemuni-mobile-test-")
		if err == nil {
			os.Setenv("TMPDIR", dir)
			code := m.Run()
			os.RemoveAll(dir)
			os.Exit(code)
		}
	}
	os.Exit(m.Run())
}
