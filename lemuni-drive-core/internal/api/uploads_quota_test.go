package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
)

// 断点续传暂存配额（spec §12.5）：每个账号未完成的会话个数与声明大小合计有上限；本机所有者不限合计大小；过期会话不计。
func TestUploadQuota(t *testing.T) {
	f := newFixture(t)
	f.env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.srv.opt.UploadQuota, f.srv.opt.UploadSessions = 100, 3
	u, _ := f.bindUser("admin", true)
	a := f.sessionFor(u)
	create := func(c *client, name string, size int) resp {
		return c.post("/api/v1/uploads", map[string]any{"path": "/s1/" + name, "size": size})
	}
	r := create(a, "a.bin", 60)
	want(t, r, 201, "")
	var first uploadView
	r.json(t, &first)
	r = create(a, "b.bin", 50)
	want(t, r, 507, "quota_exceeded")
	if !strings.Contains(string(r.body), "100 字节") {
		t.Fatalf("错误信息应说明配额：%s", r.body)
	}
	want(t, create(a, "c.bin", 40), 201, "")
	// 过期的会话不计入
	if err := f.env.Store.SaveUploadProgress(context.Background(), first.ID, 0, nil, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	want(t, create(a, "d.bin", 60), 201, "")
	r = create(a, "e.bin", 0)
	want(t, r, 201, "")
	var last uploadView
	r.json(t, &last)
	n, used, err := f.env.Store.UploadUsage(context.Background(), u.ID, time.Now())
	if err != nil || n != 3 || used != 100 {
		t.Fatalf("用量统计不对：%d %d %v", n, used, err)
	}
	// 个数上限（3 个未过期）
	r = create(a, "f.bin", 0)
	want(t, r, 507, "quota_exceeded")
	if !strings.Contains(string(r.body), "3 个") {
		t.Fatalf("错误信息应说明个数上限：%s", r.body)
	}
	// 取消一个后可以继续
	want(t, a.do(http.MethodDelete, "/api/v1/uploads/"+last.ID, nil, nil), 204, "")
	want(t, create(a, "f.bin", 0), 201, "")

	// 本机所有者不限合计大小，但个数上限同样适用；账号之间互不影响
	c := f.localClient()
	for _, nm := range []string{"big1.bin", "big2.bin", "big3.bin"} {
		want(t, create(c, nm, 1<<20), 201, "")
	}
	want(t, create(c, "big4.bin", 1), 507, "quota_exceeded")
}

func TestUploadQuotaDefaults(t *testing.T) {
	s := &Server{}
	if n, b := s.uploadQuota(5); n != DefaultUploadSessions || b != DefaultUploadQuota {
		t.Fatalf("默认配额不对：%d %d", n, b)
	}
	if _, b := s.uploadQuota(0); b != 0 {
		t.Fatal("本机所有者不限合计大小")
	}
	s.opt.UploadQuota = -1
	if _, b := s.uploadQuota(5); b != 0 {
		t.Fatal("负数表示不限")
	}
}
