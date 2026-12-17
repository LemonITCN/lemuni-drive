package transfer_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/transfer"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func resetHook() { enginetest.PartHook.Store(func(context.Context, string, int) error { return nil }) }

// 本机文件上传：同时传满 PartConcurrency 片，途中进度按已发送的字节更新。
func TestParallelPartsUpload(t *testing.T) {
	env := enginetest.New(t)
	m := newManager(t, env)
	bucket := enginetest.UniqueBucket()
	env.Add(t, "p", "memparallel", map[string]any{"bucket": bucket, "part_size": 4})
	content := strings.Repeat("0123456789", 10) // 100 字节 = 25 片
	src := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(src, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	active, peak := 0, 0
	release := make(chan struct{})
	enginetest.PartHook.Store(func(c context.Context, b string, n int) error {
		if b != bucket {
			return nil
		}
		mu.Lock()
		active++
		peak = max(peak, active)
		mu.Unlock()
		defer func() { mu.Lock(); active--; mu.Unlock() }()
		select {
		case <-release:
		case <-c.Done():
			return c.Err()
		}
		return nil
	})
	defer resetHook()
	tk, err := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "upload", Src: src, Dst: "/p/big.bin"})
	if err != nil {
		t.Fatal(err)
	}
	// 界面只靠推送刷新：没有任何一片完成时也要收到带进度的事件
	evs := env.Engine.Events().Subscribe(t.Context(), enginetest.Owner)
	// 8 片各报告了一半（2 字节），一片都还没完成
	want := int64(transfer.PartConcurrency * 2)
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, err := m.Get(ctx, enginetest.Owner, tk.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.BytesDone == want {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("途中进度 %d，应为 %d", got.BytesDone, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
	timeout := time.After(5 * time.Second)
	for pushed := false; !pushed; {
		select {
		case ev := <-evs:
			d, _ := ev.Data.(map[string]any)
			pushed = ev.Type == "task.progress" && d["bytes_done"] == want
		case <-timeout:
			t.Fatal("传单个文件途中没有推送进度事件")
		}
	}
	close(release)
	done := wait(t, m, tk.ID)
	if done.BytesDone != 100 || env.Get(t, "/p/big.bin") != content {
		t.Fatalf("上传结果：%+v", done)
	}
	if peak != transfer.PartConcurrency {
		t.Fatalf("最多同时传 %d 片，应为 %d", peak, transfer.PartConcurrency)
	}
}

// 某一片失败：只重传这一片，进度不多算。
func TestParallelPartRetry(t *testing.T) {
	env := enginetest.New(t)
	m := newManager(t, env)
	bucket := enginetest.UniqueBucket()
	env.Add(t, "s", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "p", "memparallel", map[string]any{"bucket": bucket, "part_size": 4})
	content := strings.Repeat("abcdefghij", 4) // 10 片
	env.Put(t, "/s/big.bin", content)
	var mu sync.Mutex
	tries := map[int]int{}
	enginetest.PartHook.Store(func(_ context.Context, b string, n int) error {
		if b != bucket {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		tries[n]++
		if n == 3 && tries[n] == 1 {
			return vfs.Errorf("put", "", vfs.ErrUnavailable, "连接中断")
		}
		return nil
	})
	defer resetHook()
	tk, err := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "copy", Src: "/s/big.bin", Dst: "/p/big.bin"})
	if err != nil {
		t.Fatal(err)
	}
	done := wait(t, m, tk.ID)
	if done.BytesDone != 40 || env.Get(t, "/p/big.bin") != content {
		t.Fatalf("结果：%+v", done)
	}
	mu.Lock()
	defer mu.Unlock()
	for n := 1; n <= 10; n++ {
		want := 1
		if n == 3 {
			want = 2
		}
		if tries[n] != want {
			t.Fatalf("第 %d 片传了 %d 次，应为 %d", n, tries[n], want)
		}
	}
}

// 不可重试的错误：任务失败，已计的进度全部退回，其余分片停下。
func TestParallelPartFatal(t *testing.T) {
	env := enginetest.New(t)
	m := newManager(t, env)
	bucket := enginetest.UniqueBucket()
	env.Add(t, "s", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "p", "memparallel", map[string]any{"bucket": bucket, "part_size": 4})
	env.Put(t, "/s/big.bin", strings.Repeat("x", 40))
	enginetest.PartHook.Store(func(c context.Context, b string, n int) error {
		if b != bucket {
			return nil
		}
		if n == 2 {
			return vfs.Errorf("put", "", vfs.ErrPermission, "没有权限")
		}
		<-c.Done()
		return c.Err()
	})
	defer resetHook()
	tk, err := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "copy", Src: "/s/big.bin", Dst: "/p/big.bin"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.Wait(ctx, enginetest.Owner, tk.ID, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != transfer.StateFailed || got.BytesDone != 0 || len(got.Failures) != 1 || !strings.Contains(got.Failures[0].Error, "没有权限") {
		t.Fatalf("结果：%+v", got)
	}
}

// 已知大小的大文件 URL 下载：不能按区间读取，走整体写入。
func TestFetchURLLargeToMultipart(t *testing.T) {
	content := strings.Repeat("u", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "40")
		_, _ = w.Write([]byte(content))
	}))
	defer srv.Close()
	env := enginetest.New(t)
	m := transfer.New(transfer.Options{Engine: env.Engine, PartThreshold: 8, HTTPClient: srv.Client()})
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	env.Add(t, "p", "memparallel", map[string]any{"bucket": enginetest.UniqueBucket(), "part_size": 4})
	tk, err := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "fetch_url", Src: srv.URL + "/f.bin", Dst: "/p/f.bin"})
	if err != nil {
		t.Fatal(err)
	}
	wait(t, m, tk.ID)
	if env.Get(t, "/p/f.bin") != content {
		t.Fatal("下载内容不对")
	}
}
