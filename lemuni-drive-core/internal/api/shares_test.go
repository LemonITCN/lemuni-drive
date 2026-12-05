package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink/sharetest"
)

func TestShareEndpoints(t *testing.T) {
	f := newFixture(t)
	f.env.Add(t, "ms", "memshare", map[string]any{"bucket": enginetest.UniqueBucket()})
	s := sharetest.Add("memshare", enginetest.UniqueBucket(), "q1q1", "接口测试")
	s.Put("/a.txt", "1").Put("/dir/b.txt", "22")
	text := "链接 https://pan.share.test/s/" + s.ID + " 提取码：q1q1 以及 https://pan.xunlei.com/s/x"
	c := f.localClient()

	// parse：只解析，不返回提取码
	r := c.do(http.MethodPost, "/api/v1/shares/parse", map[string]any{"text": text}, nil)
	var parsed struct {
		Links []sharelink.Link `json:"links"`
	}
	r.json(t, &parsed)
	if r.status != http.StatusOK || len(parsed.Links) != 2 || !parsed.Links[0].HasPassword || parsed.Links[1].Supported ||
		strings.Contains(string(r.body), "q1q1") {
		t.Fatalf("parse：%d %s", r.status, r.body)
	}

	// inspect
	r = c.do(http.MethodPost, "/api/v1/shares/inspect", map[string]any{"text": text, "depth": 2}, nil)
	var res sharelink.InspectResult
	r.json(t, &res)
	if r.status != http.StatusOK || res.Provider != "memshare" || len(res.Entries) != 3 || res.OpenedVia != "ms" ||
		len(res.CanSaveTo) != 1 || strings.Contains(string(r.body), "q1q1") {
		t.Fatalf("inspect：%d %s", r.status, r.body)
	}
	r = c.do(http.MethodPost, "/api/v1/shares/inspect", map[string]any{"text": "https://pan.share.test/s/" + s.ID}, nil)
	if r.status != http.StatusForbidden || r.code() != "share_password_required" {
		t.Fatalf("缺提取码：%d %s", r.status, r.body)
	}

	// save → {task}，进度走现有任务接口
	r = c.do(http.MethodPost, "/api/v1/shares/save", map[string]any{"text": text, "paths": []string{"/dir"}, "target": "/ms/got"}, nil)
	var out struct {
		Task engine.Task `json:"task"`
	}
	r.json(t, &out)
	if r.status != http.StatusOK || out.Task.ID == "" || out.Task.Spec.Kind != "share_save" || strings.Contains(string(r.body), "q1q1") {
		t.Fatalf("save：%d %s", r.status, r.body)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		r = c.do(http.MethodGet, "/api/v1/tasks/"+out.Task.ID, nil, nil)
		var task engine.Task
		r.json(t, &task)
		if task.State == "done" {
			if task.Share == nil || len(task.Share.Saved) != 1 {
				t.Fatalf("任务结果：%s", r.body)
			}
			break
		}
		if task.State == "failed" || time.Now().After(deadline) {
			t.Fatalf("任务：%s", r.body)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if f.env.Get(t, "/ms/got/dir/b.txt") != "22" {
		t.Fatal("转存内容不对")
	}
	// 任务接口不能直接创建 share_save
	r = c.do(http.MethodPost, "/api/v1/tasks", map[string]any{"kind": "share_save", "src": "https://pan.share.test/s/" + s.ID, "dst": "/ms/x"}, nil)
	if r.status != http.StatusBadRequest {
		t.Fatalf("任务接口创建 share_save：%d %s", r.status, r.body)
	}
}
