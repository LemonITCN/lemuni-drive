package mobile

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// startT 在临时目录启动内核，测试结束时停止。
func startT(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	if err := Start(dir, `{"log_level":"warn","timezone":"UTC"}`); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := Stop(); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	return dir
}

func callJSON(t *testing.T, method, path string, body any) (*Response, map[string]any) {
	t.Helper()
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	r, err := Call(method, path, `{"Content-Type":"application/json"}`, b)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	var m map[string]any
	_ = json.Unmarshal(r.Body, &m)
	return r, m
}

func mustStatus(t *testing.T, r *Response, want int) {
	t.Helper()
	if r.Status != want {
		t.Fatalf("状态码 %d，期望 %d：%s", r.Status, want, r.Body)
	}
}

// addLocalStorage 建一个本地目录存储，返回它在统一命名空间里的根路径。
func addLocalStorage(t *testing.T, name string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	r, _ := callJSON(t, "PATCH", "/api/v1/settings", map[string]any{"local_allowed_roots": []string{filepath.Dir(root)}})
	mustStatus(t, r, 200)
	r, _ = callJSON(t, "POST", "/api/v1/storages", map[string]any{"name": name, "driver": "local", "config": map[string]any{"root": root}})
	mustStatus(t, r, 201)
	return "/" + name
}

func q(p string) string { return url.QueryEscape(p) }

func TestLifecycle(t *testing.T) {
	if _, err := Call("GET", "/api/v1/info", "", nil); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("未启动时 Call 应返回 ErrNotRunning，实际 %v", err)
	}
	if err := Stop(); err != nil {
		t.Fatalf("未启动时 Stop 应返回 nil：%v", err)
	}
	if err := Start("relative/dir", ""); err == nil {
		t.Fatal("相对路径应被拒绝")
	}
	dir := filepath.Join(t.TempDir(), "data")
	if err := Start(dir, "{bad"); err == nil {
		t.Fatal("非法 JSON 应被拒绝")
	}
	for round := 0; round < 3; round++ {
		if err := Start(dir, ""); err != nil {
			t.Fatalf("第 %d 次 Start：%v", round+1, err)
		}
		if !IsRunning() {
			t.Fatal("IsRunning 应为 true")
		}
		if err := Start(dir, ""); !errors.Is(err, ErrRunning) {
			t.Fatalf("重复 Start 应返回 ErrRunning，实际 %v", err)
		}
		r, m := callJSON(t, "GET", "/api/v1/info", nil)
		mustStatus(t, r, 200)
		if m["local_owner"] != true {
			t.Fatalf("进程内调用应是本机所有者：%s", r.Body)
		}
		caps, _ := m["capabilities"].([]any)
		for _, c := range caps {
			if c == "mounts" || c == "update" {
				t.Fatalf("手机端不应提供 %v：%s", c, r.Body)
			}
		}
		if err := Stop(); err != nil {
			t.Fatalf("Stop：%v", err)
		}
		if IsRunning() {
			t.Fatal("Stop 后 IsRunning 应为 false")
		}
		if _, err := Call("GET", "/api/v1/info", "", nil); !errors.Is(err, ErrNotRunning) {
			t.Fatalf("Stop 后 Call 应返回 ErrNotRunning，实际 %v", err)
		}
	}
	// 换一个数据目录再启动
	other := filepath.Join(t.TempDir(), "other")
	if err := Start(other, `{"master_key":""}`); err != nil {
		t.Fatalf("换目录 Start：%v", err)
	}
	if _, err := os.Stat(filepath.Join(other, "lemuni-drive.db")); err != nil {
		t.Fatalf("新目录里应有元数据库：%v", err)
	}
	if _, err := os.Stat(filepath.Join(other, "daemon.sock")); err == nil {
		t.Fatal("嵌入模式不应创建本机控制通道 socket")
	}
	if err := Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestCallRoundTrip(t *testing.T) {
	startT(t)
	base := addLocalStorage(t, "phone")

	r, _ := callJSON(t, "POST", "/api/v1/fs/mkdir", map[string]any{"path": base + "/文档"})
	mustStatus(t, r, 200)

	content := []byte("你好，LemuniDrive\n")
	r, err := Call("PUT", "/api/v1/fs/content?path="+q(base+"/文档/a.txt"), `{"Content-Type":"application/octet-stream"}`, content)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status/100 != 2 {
		t.Fatalf("上传失败 %d：%s", r.Status, r.Body)
	}
	r, err = Call("GET", "/api/v1/fs/content?path="+q(base+"/文档/a.txt"), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	mustStatus(t, r, 200)
	if !bytes.Equal(r.Body, content) {
		t.Fatalf("内容不一致：%q", r.Body)
	}
	var hdr map[string][]string
	if err := json.Unmarshal([]byte(r.HeadersJSON), &hdr); err != nil {
		t.Fatalf("响应头不是 JSON：%v", err)
	}
	if len(hdr["Content-Length"]) == 0 && len(hdr["Content-Type"]) == 0 {
		t.Fatalf("响应头缺少内容信息：%s", r.HeadersJSON)
	}

	r, m := callJSON(t, "GET", "/api/v1/fs/list?path="+q(base+"/文档"), nil)
	mustStatus(t, r, 200)
	items, _ := m["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("列表应有 1 项：%s", r.Body)
	}

	// 接口层错误照常以状态码返回
	r, m = callJSON(t, "GET", "/api/v1/fs/stat?path="+q(base+"/不存在"), nil)
	mustStatus(t, r, 404)
	if e, _ := m["error"].(map[string]any); e == nil || e["code"] != "not_found" {
		t.Fatalf("错误格式不对：%s", r.Body)
	}

	// 本机文件桥在手机上关闭
	r, _ = callJSON(t, "GET", "/api/v1/host/list?path="+q(os.TempDir()), nil)
	mustStatus(t, r, 403)

	// 挂载不提供
	r, _ = callJSON(t, "POST", "/api/v1/mounts", map[string]any{"path": base, "mount_point": filepath.Join(os.TempDir(), "m")})
	if r.Status != 501 {
		t.Fatalf("挂载接口应返回 501，实际 %d：%s", r.Status, r.Body)
	}

	// 参数检查
	for _, bad := range []struct{ m, p, h string }{
		{"GET", "api/v1/info", ""},
		{"GET", "//evil/api", ""},
		{"G ET", "/api/v1/info", ""},
		{"GET", "/api/v1/info", "[1]"},
		{"GET", "/api/v1/info", `{"X-A":"a\r\nb"}`},
		{"GET", "/api/v1/events", ""},
	} {
		if _, err := Call(bad.m, bad.p, bad.h, nil); err == nil {
			t.Fatalf("应拒绝 %q %q %q", bad.m, bad.p, bad.h)
		}
	}
	// 请求头可以是字符串数组
	r, err = Call("GET", "/api/v1/info", `{"Accept":["application/json"],"Accept-Language":"en"}`, nil)
	if err != nil || r.Status != 200 {
		t.Fatalf("数组请求头：%v %v", err, r)
	}
}

func TestStreamUploadDownload(t *testing.T) {
	startT(t)
	base := addLocalStorage(t, "big")
	const size = 9<<20 + 12345
	data := make([]byte, size)
	_, _ = rand.Read(data)
	want := sha256.Sum256(data)

	path := "/api/v1/fs/content?path=" + q(base+"/big.bin")
	u, err := OpenUpload("PUT", path, `{"Content-Type":"application/octet-stream"}`, size)
	if err != nil {
		t.Fatal(err)
	}
	for off := 0; off < size; off += 256 << 10 {
		end := min(off+256<<10, size)
		if err := u.Write(data[off:end]); err != nil {
			t.Fatalf("Write @%d：%v", off, err)
		}
	}
	r, err := u.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if r.Status/100 != 2 {
		t.Fatalf("上传失败 %d：%s", r.Status, r.Body)
	}

	s, err := OpenStream("GET", path, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != 200 {
		t.Fatalf("下载状态 %d", s.Status)
	}
	h := sha256.New()
	total := 0
	for {
		b, err := s.Read(1 << 20)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) == 0 {
			break
		}
		total += len(b)
		h.Write(b)
	}
	_ = s.Close()
	_ = s.Close()
	if total != size || !bytes.Equal(h.Sum(nil), want[:]) {
		t.Fatalf("下载内容不一致：%d 字节", total)
	}

	// Range
	s, err = OpenStream("GET", path, `{"Range":"bytes=100-199"}`)
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != 206 {
		t.Fatalf("Range 应返回 206，实际 %d", s.Status)
	}
	var part []byte
	for {
		b, err := s.Read(0)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) == 0 {
			break
		}
		part = append(part, b...)
	}
	s.Close()
	if !bytes.Equal(part, data[100:200]) {
		t.Fatalf("Range 内容不一致（%d 字节）", len(part))
	}

	// 中途关闭下载不应卡住
	s, err = OpenStream("GET", path, "")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := s.Read(1024); err != nil || len(b) == 0 {
		t.Fatalf("读第一块：%v", err)
	}
	s.Close()
	if _, err := s.Read(10); !errors.Is(err, ErrClosed) {
		t.Fatalf("关闭后 Read 应返回 ErrClosed，实际 %v", err)
	}

	// 放弃上传：文件不应被写成半截
	u, err = OpenUpload("PUT", "/api/v1/fs/content?path="+q(base+"/half.bin"), "", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := u.Write(data[:1000]); err != nil {
		t.Fatal(err)
	}
	u.Abort()
	u.Abort()
	r, _ = callJSON(t, "GET", "/api/v1/fs/stat?path="+q(base+"/half.bin"), nil)
	if r.Status == 200 {
		var m map[string]any
		_ = json.Unmarshal(r.Body, &m)
		if sz, _ := m["size"].(float64); sz == 1000 {
			t.Fatalf("放弃的上传留下了半截文件：%s", r.Body)
		}
	}

	// 服务端提前拒绝：Write 不应永远阻塞，Finish 拿到错误响应
	u, err = OpenUpload("PUT", "/api/v1/fs/content?path="+q("/不存在的存储/x.bin"), "", -1)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 64; i++ {
			if u.Write(data[:64<<10]) != nil {
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("服务端拒绝后 Write 卡住")
	}
	r, err = u.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if r.Status/100 == 2 {
		t.Fatalf("写入不存在的存储应失败：%d %s", r.Status, r.Body)
	}
}

// nextWithin 在时限内取下一条事件。
func nextWithin(t *testing.T, e *Events, d time.Duration) string {
	t.Helper()
	ch := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		s, err := e.Next()
		if err != nil {
			errCh <- err
			return
		}
		ch <- s
	}()
	select {
	case s := <-ch:
		return s
	case err := <-errCh:
		t.Fatalf("Next：%v", err)
	case <-time.After(d):
		t.Fatal("等待事件超时")
	}
	return ""
}

func TestEvents(t *testing.T) {
	startT(t)
	base := addLocalStorage(t, "ev")
	e, err := SubscribeEvents("")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	r, _ := callJSON(t, "POST", "/api/v1/fs/mkdir", map[string]any{"path": base + "/新目录"})
	mustStatus(t, r, 200)
	deadline := time.Now().Add(15 * time.Second)
	for {
		s := nextWithin(t, e, time.Until(deadline))
		if s == "" {
			t.Fatal("事件流意外结束")
		}
		var ev struct {
			Event string         `json:"event"`
			Data  map[string]any `json:"data"`
		}
		if err := json.Unmarshal([]byte(s), &ev); err != nil {
			t.Fatalf("事件不是 JSON：%s", s)
		}
		if ev.Event == "fs.changed" && ev.Data["path"] == base {
			break
		}
	}
	// Close 让阻塞中的 Next 返回空
	got := make(chan string, 1)
	go func() { s, _ := e.Next(); got <- s }()
	time.Sleep(50 * time.Millisecond)
	_ = e.Close()
	select {
	case s := <-got:
		if s != "" {
			t.Fatalf("Close 后 Next 应返回空，实际 %s", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close 没有唤醒 Next")
	}
}

func TestStopEndsStreams(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := Start(dir, ""); err != nil {
		t.Fatal(err)
	}
	e, err := SubscribeEvents("")
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	go func() { s, _ := e.Next(); got <- s }()
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	if err := Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-got:
		if s != "" {
			t.Fatalf("Stop 后 Next 应返回空，实际 %s", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop 没有结束事件流")
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Fatalf("Stop 太慢：%v", d)
	}
	if _, err := SubscribeEvents(""); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("Stop 后订阅应返回 ErrNotRunning，实际 %v", err)
	}
	// 内核经接口自行停止后可以再 Start
	if err := Start(dir, ""); err != nil {
		t.Fatal(err)
	}
	r, err := Call("POST", "/api/v1/daemon/stop", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status/100 != 2 {
		t.Fatalf("daemon/stop：%d %s", r.Status, r.Body)
	}
	for i := 0; i < 200 && IsRunning(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if IsRunning() {
		t.Fatal("经接口停止后 IsRunning 仍为 true")
	}
	if err := Start(dir, ""); err != nil {
		t.Fatalf("自行停止后再次 Start：%v", err)
	}
	if err := Stop(); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentCalls(t *testing.T) {
	startT(t)
	base := addLocalStorage(t, "con")
	e, err := SubscribeEvents("")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	go func() {
		for {
			if s, _ := e.Next(); s == "" {
				return
			}
		}
	}()
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 8; j++ {
				name := fmt.Sprintf("%s/f-%d-%d.txt", base, i, j)
				body := []byte(strings.Repeat(fmt.Sprintf("%d-%d;", i, j), 100))
				r, err := Call("PUT", "/api/v1/fs/content?path="+q(name), "", body)
				if err != nil || r.Status/100 != 2 {
					errs <- fmt.Errorf("写 %s：%v %v", name, err, r)
					return
				}
				if j%2 == 0 {
					s, err := OpenStream("GET", "/api/v1/fs/content?path="+q(name), "")
					if err != nil {
						errs <- err
						return
					}
					var got []byte
					for {
						b, err := s.Read(7)
						if err != nil {
							errs <- err
							s.Close()
							return
						}
						if len(b) == 0 {
							break
						}
						got = append(got, b...)
					}
					s.Close()
					if !bytes.Equal(got, body) {
						errs <- fmt.Errorf("流式读 %s 内容不一致", name)
						return
					}
				} else {
					r, err := Call("GET", "/api/v1/fs/content?path="+q(name), "", nil)
					if err != nil || !bytes.Equal(r.Body, body) {
						errs <- fmt.Errorf("读 %s 内容不一致：%v", name, err)
						return
					}
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	r, m := callJSON(t, "GET", "/api/v1/fs/list?path="+q(base)+"&limit=500", nil)
	mustStatus(t, r, 200)
	if items, _ := m["items"].([]any); len(items) != 16*8 {
		t.Fatalf("应有 %d 个文件，实际 %d", 16*8, len(items))
	}
}
