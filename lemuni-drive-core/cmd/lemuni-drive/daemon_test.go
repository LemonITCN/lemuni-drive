package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/daemon"
)

func TestExtraSocketPaths(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "daemon.sock")
	got, err := absPaths([]string{"rel/daemon.sock", "", "  ", abs})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !filepath.IsAbs(got[0]) || !strings.HasSuffix(got[0], filepath.Join("rel", "daemon.sock")) || got[1] != abs {
		t.Fatalf("--extra-socket 应转成绝对路径并去掉空值：%v", got)
	}
	// --detach 转后台时 --extra-socket 原样交给后台进程
	args := daemon.StripDetach([]string{"daemon", "--detach", "--extra-socket", "/g/daemon.sock", "--data", "/d"})
	if strings.Join(args, " ") != "daemon --extra-socket /g/daemon.sock --data /d" {
		t.Fatal(args)
	}
}
