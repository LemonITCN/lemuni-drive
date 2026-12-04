//go:build windows

package datadir

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func sddlOf(t *testing.T, p string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

func noBroadAccess(t *testing.T, p, s string) {
	t.Helper()
	for _, bad := range []string{";;;WD)", ";;;BU)", ";;;AU)", ";;;IU)"} {
		if strings.Contains(s, bad) {
			t.Fatalf("%s 不应允许 %s：%s", p, bad, s)
		}
	}
}

// 数据目录与已有的敏感文件设为受保护的 DACL：只有当前用户与 SYSTEM；之后新建的文件继承同样的 ACE。
func TestEnsureSetsProtectedDACL(t *testing.T) {
	d := Dir{Root: filepath.Join(t.TempDir(), "data")}
	if err := os.MkdirAll(d.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	// 升级前就存在的主密钥
	if err := os.WriteFile(d.MasterKeyPath(), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.Ensure(); err != nil {
		t.Fatal(err)
	}
	sid, err := CurrentSID()
	if err != nil {
		t.Fatal(err)
	}
	root := sddlOf(t, d.Root)
	if !strings.Contains(root, "D:P") || !strings.Contains(root, "(A;OICI;FA;;;"+sid+")") || !strings.Contains(root, "(A;OICI;FA;;;SY)") {
		t.Fatalf("数据目录 DACL 不对：%s", root)
	}
	noBroadAccess(t, d.Root, root)
	for _, p := range []string{d.MasterKeyPath(), d.LogsPath()} {
		s := sddlOf(t, p)
		if !strings.Contains(s, sid) || !strings.Contains(s, ";;;SY)") {
			t.Fatalf("%s 的 DACL 不对：%s", p, s)
		}
		noBroadAccess(t, p, s)
	}
	// 之后新建的文件继承
	nf := filepath.Join(d.Root, DBFile)
	if err := os.WriteFile(nf, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := sddlOf(t, nf)
	if !strings.Contains(s, sid) {
		t.Fatalf("新文件应继承数据目录的 ACE：%s", s)
	}
	noBroadAccess(t, nf, s)
	if err := d.SecureFile(nf); err != nil {
		t.Fatal(err)
	}
	// 再次 Ensure 幂等
	if err := d.Ensure(); err != nil {
		t.Fatal(err)
	}
}
