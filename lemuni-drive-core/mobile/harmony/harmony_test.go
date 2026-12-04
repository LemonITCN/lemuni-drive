package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestCABI 在本机把本包编译成共享库，用 testdata/smoke.c 走一遍 C 接口（启动、普通请求、流式上传下载、事件流、
// 停止后再启动）。HarmonyOS 上用的是同一份代码，只是换了交叉编译器。
func TestCABI(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过（需要编译共享库）")
	}
	if runtime.GOOS == "windows" {
		t.Skip("Windows 上不跑 C 接口冒烟测试")
	}
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	if _, err := exec.LookPath(cc); err != nil {
		t.Skip("没有 C 编译器")
	}
	tmp := t.TempDir()
	lib := filepath.Join(tmp, "libLemuniDriveCore.so")
	build := exec.Command("go", "build", "-buildmode=c-shared", "-o", lib, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=1")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("编译共享库失败：%v\n%s", err, out)
	}
	exe := filepath.Join(tmp, "smoke")
	args := []string{"-std=c11", "-D_GNU_SOURCE", "-Wall", "-Werror", "-I../harmony-napi/include", "testdata/smoke.c",
		"-L" + tmp, "-lLemuniDriveCore", "-lpthread", "-o", exe}
	args = append(args, "-Wl,-rpath,"+tmp)
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("编译冒烟程序失败：%v\n%s", err, out)
	}
	root := filepath.Join(tmp, "root")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	run := exec.Command(exe, filepath.Join(tmp, "data"), real)
	// macOS 上 c-shared 的安装名不带路径，靠环境变量找库
	run.Env = append(os.Environ(), "DYLD_LIBRARY_PATH="+tmp, "LD_LIBRARY_PATH="+tmp)
	out, err := run.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "OK") {
		t.Fatalf("C 接口冒烟测试失败：%v\n%s", err, out)
	}
}
