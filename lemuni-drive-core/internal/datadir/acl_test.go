package datadir

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestFileAndPipeSDDL(t *testing.T) {
	const user = "S-1-5-21-1-2-3-1001"
	cases := []struct {
		got, want string
	}{
		{FileSDDL(user, false), "D:P(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)"},
		{FileSDDL(user, true), "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"},
		// 以 SYSTEM 身份运行（即使不是服务）也按服务处理，免得只剩 SYSTEM 一条
		{FileSDDL(SIDSystem, false), "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"},
		{PipeSDDL(user, false), "D:P(D;;GA;;;NU)(A;;GA;;;" + user + ")(A;;GA;;;SY)"},
		{PipeSDDL(user, true), "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GA;;;BA)"},
	}
	for i, c := range cases {
		if c.got != c.want {
			t.Errorf("第 %d 条：得到 %s，应为 %s", i, c.got, c.want)
		}
	}
	for _, s := range []string{FileSDDL(user, false), FileSDDL(user, true), PipeSDDL(user, false), PipeSDDL(user, true)} {
		if !strings.HasPrefix(s, "D:P") {
			t.Errorf("DACL 必须受保护（不继承上级目录）：%s", s)
		}
		// 不允许 Everyone、Users、Authenticated Users、Interactive
		for _, bad := range []string{";;;WD)", ";;;BU)", ";;;AU)", ";;;IU)"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s 不应包含 %s", s, bad)
			}
		}
	}
}

func TestPipeName(t *testing.T) {
	const user = "S-1-5-21-9-1001"
	base := t.TempDir()
	userDef := filepath.Join(base, "Local", "LemuniDrive")
	svcDef := ServiceDefault(filepath.Join(base, "ProgramData"))

	if got := PipeName(userDef, userDef, user, false); got != UserPipeBase+user {
		t.Fatalf("默认目录的用户模式管道名不对：%s", got)
	}
	other := PipeName(filepath.Join(base, "other"), userDef, user, false)
	if !strings.HasPrefix(other, UserPipeBase+user+"-") || len(other) != len(UserPipeBase+user)+9 {
		t.Fatalf("非默认目录应加 8 位哈希：%s", other)
	}
	if got := PipeName(svcDef, svcDef, "", true); got != ServicePipeBase {
		t.Fatalf("默认服务目录的管道名不对：%s", got)
	}
	if got := PipeName(filepath.Join(base, "svc2"), svcDef, "", true); !strings.HasPrefix(got, ServicePipeBase+"-") {
		t.Fatalf("非默认服务目录应加哈希：%s", got)
	}
	// 同一目录（大小写不同）得到同一个名字
	if PipeName(filepath.Join(base, "Other"), userDef, user, false) != PipeName(filepath.Join(base, "other"), userDef, user, false) {
		t.Fatal("目录比较应不区分大小写")
	}
}

func TestIsServiceDir(t *testing.T) {
	pd := filepath.Join(t.TempDir(), "ProgramData")
	if !IsServiceDir(filepath.Join(pd, "LemuniDrive"), pd) || !IsServiceDir(filepath.Join(pd, "lemunidrive")+string(filepath.Separator), pd) {
		t.Fatal("ProgramData 下的 LemuniDrive 应识别为服务目录")
	}
	if IsServiceDir(filepath.Join(pd, "Other"), pd) || IsServiceDir(filepath.Join(pd, "LemuniDrive"), "") {
		t.Fatal("其他目录不是服务目录")
	}
	d := Dir{Root: t.TempDir()}
	if d.ServiceMode() {
		t.Fatal("临时目录不应是服务模式")
	}
	if len(d.sensitiveFiles()) == 0 {
		t.Fatal("应列出敏感文件")
	}
}
