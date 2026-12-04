package api

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/mount"
)

// TestMountsWebDAV 用 WebDAV 兜底后端（只监听回环，任何平台都能跑）走一遍挂载接口与启动恢复。
func TestMountsWebDAV(t *testing.T) {
	f := newFixture(t)
	f.env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Put(t, "/s1/docs/a.txt", "hello mount")
	mgr, err := mount.NewManager(mount.Options{FS: f.env.Engine, CacheDir: filepath.Join(f.env.Dir, "mcache")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	f.srv.opt.Mounts = mgr
	c := f.localClient()

	want(t, c.post("/api/v1/mounts", map[string]any{"source": "/s1/nope", "backend": "webdav"}), 404, "not_found")
	r := c.post("/api/v1/mounts", map[string]any{"source": "/s1/docs", "backend": "webdav", "name": "docs"})
	want(t, r, 201, "")
	var mv struct {
		ID     int64             `json:"id"`
		State  string            `json:"state"`
		WebDAV *mount.WebDAVInfo `json:"webdav"`
	}
	r.json(t, &mv)
	if mv.State != mount.StateMounted || mv.WebDAV == nil || mv.WebDAV.URL == "" {
		t.Fatalf("挂载结果不对：%s", r.body)
	}
	// 经 WebDAV 读到存储里的文件
	req, _ := http.NewRequest("GET", mv.WebDAV.URL+"a.txt", nil)
	req.SetBasicAuth(mv.WebDAV.Username, mv.WebDAV.Password)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(b) != "hello mount" {
		t.Fatalf("经挂载读到的内容不对：%d %q", res.StatusCode, b)
	}
	id := strconv.FormatInt(mv.ID, 10)
	want(t, c.post("/api/v1/mounts/"+id+"/pin", map[string]any{"path": "/a.txt", "pinned": true}), 200, "")
	want(t, c.post("/api/v1/mounts/"+id+"/free", map[string]any{"path": "/s1/docs/a.txt"}), 200, "")
	var list page[mountView]
	c.get("/api/v1/mounts").json(t, &list)
	if len(list.Items) != 1 || list.Items[0].State != mount.StateMounted {
		t.Fatalf("挂载列表不对：%+v", list.Items)
	}

	// 模拟守护进程重启：卸载运行中的挂载后按数据库恢复
	uctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := mgr.Unmount(uctx, id, true); err != nil {
		t.Fatal(err)
	}
	cancel()
	f.srv.RestoreMounts(context.Background())
	if st, ok := mgr.Get(id); !ok || st.State != mount.StateMounted {
		t.Fatalf("启动时应恢复挂载：%+v", st)
	}
	want(t, c.do(http.MethodDelete, "/api/v1/mounts/"+id, nil, nil), 204, "")
	if _, ok := mgr.Get(id); ok {
		t.Fatal("删除后应已卸载")
	}
	want(t, c.get("/api/v1/mounts/"+id), 404, "not_found")
}
