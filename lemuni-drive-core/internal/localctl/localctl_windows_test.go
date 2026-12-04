//go:build windows

package localctl

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
)

func TestAdminGroupEnabled(t *testing.T) {
	cases := []struct {
		sid   string
		attrs uint32
		want  bool
	}{
		{datadir.SIDAdministrators, windows.SE_GROUP_ENABLED | windows.SE_GROUP_ENABLED_BY_DEFAULT, true},
		// 没有提升的管理员：Administrators 只用于拒绝
		{datadir.SIDAdministrators, windows.SE_GROUP_USE_FOR_DENY_ONLY, false},
		{datadir.SIDAdministrators, windows.SE_GROUP_ENABLED | windows.SE_GROUP_USE_FOR_DENY_ONLY, false},
		{"S-1-5-32-545", windows.SE_GROUP_ENABLED, false},
	}
	for i, c := range cases {
		if got := adminGroupEnabled(c.sid, c.attrs); got != c.want {
			t.Errorf("第 %d 条：得到 %v", i, got)
		}
	}
}

// 用户模式：管道名带当前用户 SID（非默认目录再加哈希），能监听、能连、能走 HTTP。
func TestWindowsPipeRoundTrip(t *testing.T) {
	dir := datadir.Dir{Root: filepath.Join(t.TempDir(), "d")}
	if err := dir.Ensure(); err != nil {
		t.Fatal(err)
	}
	sid, err := currentSID()
	if err != nil {
		t.Fatal(err)
	}
	name, err := Address(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(name, datadir.UserPipeBase+sid.String()+"-") {
		t.Fatalf("管道名不对：%s", name)
	}
	if _, err := Dial(context.Background(), dir); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("没有守护进程时应返回 ErrNotRunning，实际 %v", err)
	}
	ln, err := Listen(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	// 同一个管道不能再监听一次（防抢注）
	if ln2, err := Listen(dir, nil); err == nil {
		_ = ln2.Close()
		t.Fatal("同名管道不应能再次监听")
	}
	res, err := HTTPClient(dir).Get(BaseURL + "/x")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if string(b) != "ok" {
		t.Fatalf("响应不对：%s", b)
	}
}
