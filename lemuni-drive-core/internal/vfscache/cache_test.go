package vfscache

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfscache/fakefs"
)

const tbs = 64 << 10 // 测试用块大小

var bg = context.Background()

func pattern(n int, seed int64) []byte {
	b := make([]byte, n)
	r := rand.New(rand.NewSource(seed))
	r.Read(b)
	return b
}

type tcOpt func(*Options)

func newCache(t *testing.T, fs *fakefs.FS, dir string, opts ...tcOpt) *Cache {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	o := Options{
		FS: fs, Root: "/s", Dir: dir, BlockSize: tbs, MaxSize: 1 << 30,
		WriteBackDelay: 50 * time.Millisecond, RetryMin: 30 * time.Millisecond, RetryMax: 100 * time.Millisecond,
		NoReadAhead: true,
	}
	for _, f := range opts {
		f(&o)
	}
	c, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func newFS(t *testing.T) *fakefs.FS {
	fs := fakefs.New()
	if err := fs.Mem.Mkdir(bg, "/s"); err != nil {
		t.Fatal(err)
	}
	return fs
}

func readAll(t *testing.T, c *Cache, rel string) []byte {
	t.Helper()
	h, err := c.Open(bg, rel, os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	var out []byte
	buf := make([]byte, 37<<10)
	var off int64
	for {
		n, err := h.ReadAt(buf, off)
		out = append(out, buf[:n]...)
		off += int64(n)
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func writeFile(t *testing.T, c *Cache, rel string, data []byte) {
	t.Helper()
	h, err := c.Open(bg, rel, os.O_RDWR|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.WriteAt(data, 0); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("超时：%s", what)
}

func backendEquals(fs *fakefs.FS, p string, want []byte) func() bool {
	return func() bool {
		got, err := fs.ReadFile(p)
		return err == nil && bytes.Equal(got, want)
	}
}

func TestRangeReadFetchesOnlyNeededBlocks(t *testing.T) {
	fs := newFS(t)
	data := pattern(10*tbs+123, 1)
	fs.PutFile("/s/big.bin", data)
	c := newCache(t, fs, "")

	h, err := c.Open(bg, "/big.bin", os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	buf := make([]byte, 100)
	// 第 3 块中间
	if n, err := h.ReadAt(buf, 3*tbs+500); err != nil || n != 100 || !bytes.Equal(buf, data[3*tbs+500:3*tbs+600]) {
		t.Fatalf("读取不对 n=%d err=%v", n, err)
	}
	if got := fs.OpenCalls.Load(); got != 1 {
		t.Fatalf("应只下载 1 块，实际 %d 次", got)
	}
	if got := fs.BytesRead.Load(); got != tbs {
		t.Fatalf("应只读 %d 字节，实际 %d", tbs, got)
	}
	// 同一块再读不再下载
	if _, err := h.ReadAt(buf, 3*tbs+10); err != nil {
		t.Fatal(err)
	}
	if fs.OpenCalls.Load() != 1 {
		t.Fatal("命中缓存时不应再下载")
	}
	// 跨块读取：第 5 块末尾到第 6 块开头
	big := make([]byte, 200)
	if _, err := h.ReadAt(big, 6*tbs-100); err != nil || !bytes.Equal(big, data[6*tbs-100:6*tbs+100]) {
		t.Fatal("跨块读取不对")
	}
	if fs.OpenCalls.Load() != 3 {
		t.Fatalf("跨块应再下载 2 块，实际总计 %d", fs.OpenCalls.Load())
	}
	// 读到末尾（最后一块不满）
	tail := make([]byte, 1000)
	n, err := h.ReadAt(tail, int64(len(data))-123)
	if n != 123 || err != io.EOF || !bytes.Equal(tail[:n], data[len(data)-123:]) {
		t.Fatalf("末尾读取 n=%d err=%v", n, err)
	}
	if n, err := h.ReadAt(tail, int64(len(data))); n != 0 || err != io.EOF {
		t.Fatalf("越过末尾应返回 EOF，n=%d err=%v", n, err)
	}
	if st := c.Stats(); st.Used != 3*tbs+123 {
		t.Fatalf("占用统计不对：%d", st.Used)
	}
	// 完整读取一遍内容一致
	if got := readAll(t, c, "/big.bin"); !bytes.Equal(got, data) {
		t.Fatal("完整读取内容不一致")
	}
}

func TestReadAhead(t *testing.T) {
	fs := newFS(t)
	data := pattern(4*tbs, 2)
	fs.PutFile("/s/a.bin", data)
	c := newCache(t, fs, "", func(o *Options) { o.NoReadAhead = false })
	h, err := c.Open(bg, "/a.bin", os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	buf := make([]byte, tbs/2)
	h.ReadAt(buf, 0)
	h.ReadAt(buf, tbs/2) // 顺序读到块尾，应预取第 1 块
	waitFor(t, 2*time.Second, "预读下一块", func() bool { return fs.OpenCalls.Load() >= 2 })
	n0 := fs.OpenCalls.Load()
	// 从第 1 块中间非顺序地读：顺序读会正常地再预读第 2 块，计数会变，和「第 1 块不再下载」无关
	h.ReadAt(buf[:tbs/4], tbs+1)
	if fs.OpenCalls.Load() != n0 {
		t.Fatal("预读过的块不应再下载")
	}
}

func TestSingleflightConcurrentReads(t *testing.T) {
	fs := newFS(t)
	data := pattern(8*tbs, 3)
	fs.PutFile("/s/f.bin", data)
	fs.SetReadDelay(20 * time.Millisecond)
	c := newCache(t, fs, "")
	var wg sync.WaitGroup
	var bad atomic.Int32
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			h, err := c.Open(bg, "/f.bin", os.O_RDONLY)
			if err != nil {
				bad.Add(1)
				return
			}
			defer h.Close()
			r := rand.New(rand.NewSource(int64(g)))
			buf := make([]byte, 4096)
			for i := 0; i < 50; i++ {
				off := r.Int63n(int64(len(data) - len(buf)))
				if n, err := h.ReadAt(buf, off); err != nil || n != len(buf) || !bytes.Equal(buf, data[off:off+int64(n)]) {
					bad.Add(1)
				}
			}
		}(g)
	}
	wg.Wait()
	if bad.Load() != 0 {
		t.Fatalf("并发读取出错 %d 次", bad.Load())
	}
	if got := fs.OpenCalls.Load(); got != 8 {
		t.Fatalf("8 块应恰好下载 8 次，实际 %d", got)
	}
}

func TestWriteBackAfterCloseDelay(t *testing.T) {
	fs := newFS(t)
	var events sync.Map
	c := newCache(t, fs, "", func(o *Options) {
		o.WriteBackDelay = 300 * time.Millisecond
		o.OnEvent = func(e Event) { events.Store(e.Type, true) }
	})
	if err := c.Mkdir(bg, "/dir"); err != nil {
		t.Fatal(err)
	}
	data := pattern(3*tbs+7, 4)
	h, err := c.Open(bg, "/dir/new.bin", os.O_RDWR|os.O_CREATE|os.O_EXCL)
	if err != nil {
		t.Fatal(err)
	}
	// 分多次写
	for off := 0; off < len(data); off += 10000 {
		end := off + 10000
		if end > len(data) {
			end = len(data)
		}
		if _, err := h.WriteAt(data[off:end], int64(off)); err != nil {
			t.Fatal(err)
		}
	}
	// 写句柄打开期间不上传
	time.Sleep(400 * time.Millisecond)
	if _, err := fs.ReadFile("/s/dir/new.bin"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatal("写句柄打开期间不应上传")
	}
	// 本地可见：Stat 与 List
	a, err := c.Stat(bg, "/dir/new.bin")
	if err != nil || a.Size != int64(len(data)) || !a.Dirty {
		t.Fatalf("本地属性不对 %+v %v", a, err)
	}
	list, err := c.List(bg, "/dir")
	if err != nil || len(list) != 1 || list[0].Name != "new.bin" || list[0].Size != int64(len(data)) {
		t.Fatalf("列表里应看到本地新文件：%+v %v", list, err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	closed := time.Now()
	waitFor(t, 3*time.Second, "上传完成", backendEquals(fs, "/s/dir/new.bin", data))
	if el := time.Since(closed); el < 250*time.Millisecond {
		t.Fatalf("关闭后应等待约 300ms 再上传，实际 %v", el)
	}
	waitFor(t, time.Second, "状态变为已上传", func() bool {
		a, _ := c.Stat(bg, "/dir/new.bin")
		return !a.Dirty && !a.Uploading
	})
	// 状态先更新、事件随后发出，等事件到达
	waitFor(t, time.Second, "收到 upload.done 事件", func() bool { _, ok := events.Load("upload.done"); return ok })
	// 上传后读取走缓存，不访问远端
	n0 := fs.OpenCalls.Load()
	if got := readAll(t, c, "/dir/new.bin"); !bytes.Equal(got, data) {
		t.Fatal("读回内容不一致")
	}
	if fs.OpenCalls.Load() != n0 {
		t.Fatal("刚上传的文件应完全命中缓存")
	}
}

func TestNewWritesDelayUpload(t *testing.T) {
	fs := newFS(t)
	c := newCache(t, fs, "", func(o *Options) { o.WriteBackDelay = 300 * time.Millisecond })
	writeFile(t, c, "/x.txt", []byte("one"))
	time.Sleep(150 * time.Millisecond)
	writeFile(t, c, "/x.txt", []byte("two-two"))
	time.Sleep(200 * time.Millisecond)
	// 第二次关闭后还没满 300ms，不应已经上传了第一版
	if got, err := fs.ReadFile("/s/x.txt"); err == nil {
		t.Fatalf("不应过早上传：%q", got)
	}
	waitFor(t, 3*time.Second, "上传最终版本", backendEquals(fs, "/s/x.txt", []byte("two-two")))
	if fs.WriteCalls.Load() != 1 {
		t.Fatalf("应只上传一次，实际 %d", fs.WriteCalls.Load())
	}
}

func TestPartialWriteOverRemote(t *testing.T) {
	fs := newFS(t)
	orig := pattern(3*tbs+50, 5)
	fs.PutFile("/s/f.bin", orig)
	c := newCache(t, fs, "")
	h, err := c.Open(bg, "/f.bin", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	patch := []byte("PATCHED-DATA")
	if _, err := h.WriteAt(patch, tbs+100); err != nil {
		t.Fatal(err)
	}
	// 只下载了被部分覆盖的那一块
	if fs.OpenCalls.Load() != 1 {
		t.Fatalf("部分写只应下载 1 块，实际 %d", fs.OpenCalls.Load())
	}
	// 整块覆盖第 2 块不需要下载
	full := pattern(tbs, 6)
	if _, err := h.WriteAt(full, 2*tbs); err != nil {
		t.Fatal(err)
	}
	if fs.OpenCalls.Load() != 1 {
		t.Fatal("整块覆盖不应下载")
	}
	// 追加超过末尾
	tail := []byte("TAIL")
	if _, err := h.WriteAt(tail, int64(len(orig))+10); err != nil {
		t.Fatal(err)
	}
	h.Close()
	want := append([]byte(nil), orig...)
	copy(want[tbs+100:], patch)
	copy(want[2*tbs:], full)
	want = append(want, make([]byte, 10)...)
	want = append(want, tail...)
	waitFor(t, 3*time.Second, "上传", backendEquals(fs, "/s/f.bin", want))
	if got := readAll(t, c, "/f.bin"); !bytes.Equal(got, want) {
		t.Fatal("读回内容不一致")
	}
}

func TestTruncateShrinkThenExtend(t *testing.T) {
	fs := newFS(t)
	orig := pattern(3*tbs, 7)
	fs.PutFile("/s/t.bin", orig)
	c := newCache(t, fs, "")
	h, err := c.Open(bg, "/t.bin", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	cut := int64(tbs + tbs/2)
	if err := h.Truncate(cut); err != nil {
		t.Fatal(err)
	}
	if err := h.Truncate(3 * tbs); err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte(nil), orig[:cut]...), make([]byte, 3*tbs-cut)...)
	buf := make([]byte, 3*tbs)
	if n, err := h.ReadAt(buf, 0); n != len(buf) || (err != nil && err != io.EOF) || !bytes.Equal(buf, want) {
		t.Fatalf("截断再扩展后内容不对 n=%d err=%v", n, err)
	}
	h.Close()
	waitFor(t, 3*time.Second, "上传", backendEquals(fs, "/s/t.bin", want))
	// O_TRUNC 打开
	writeFile(t, c, "/t.bin", []byte("short"))
	waitFor(t, 3*time.Second, "上传", backendEquals(fs, "/s/t.bin", []byte("short")))
}

func TestUploadRetryAndStatus(t *testing.T) {
	fs := newFS(t)
	var failed atomic.Int32
	c := newCache(t, fs, "", func(o *Options) {
		o.OnEvent = func(e Event) {
			if e.Type == "upload.failed" {
				failed.Add(1)
			}
		}
	})
	fs.FailWrites(2)
	writeFile(t, c, "/r.txt", []byte("retry me"))
	waitFor(t, 2*time.Second, "出现失败状态", func() bool {
		for _, s := range c.Items("") {
			if s.Path == "/r.txt" && s.Error != "" && s.Dirty {
				return true
			}
		}
		return false
	})
	if st := c.Stats(); st.Dirty != 1 {
		t.Fatalf("失败期间应显示待上传：%+v", st)
	}
	waitFor(t, 3*time.Second, "重试成功", backendEquals(fs, "/s/r.txt", []byte("retry me")))
	waitFor(t, time.Second, "状态清空", func() bool {
		st := c.Stats()
		return st.Dirty == 0 && st.Failed == 0
	})
	if failed.Load() != 2 {
		t.Fatalf("应失败 2 次，实际 %d", failed.Load())
	}
}

func TestEvictionLRUPinDirtyOpen(t *testing.T) {
	fs := newFS(t)
	for i := 0; i < 6; i++ {
		fs.PutFile(fmt.Sprintf("/s/f%d", i), pattern(2*tbs, int64(10+i)))
	}
	c := newCache(t, fs, "", func(o *Options) { o.MaxSize = 9 * tbs; o.WriteBackDelay = time.Hour })
	bud := c.Budget()
	// f0 固定；f1 保持打开；f2 有本地修改（不会上传，因为延迟 1 小时）
	if err := c.SetPinned("/f0", true); err != nil {
		t.Fatal(err)
	}
	readAll(t, c, "/f0")
	time.Sleep(5 * time.Millisecond)
	h1, _ := c.Open(bg, "/f1", os.O_RDONLY)
	buf := make([]byte, 2*tbs)
	h1.ReadAt(buf, 0)
	defer h1.Close()
	time.Sleep(5 * time.Millisecond)
	h2, _ := c.Open(bg, "/f2", os.O_RDWR)
	h2.WriteAt([]byte("x"), 0)
	h2.ReadAt(buf, 0)
	h2.Close()
	time.Sleep(5 * time.Millisecond)
	readAll(t, c, "/f3")
	time.Sleep(5 * time.Millisecond)
	readAll(t, c, "/f4")
	time.Sleep(5 * time.Millisecond)
	readAll(t, c, "/f5")
	bud.Evict()
	if bud.Used() > 9*tbs {
		t.Fatalf("淘汰后仍超出上限：%d", bud.Used())
	}
	cached := map[string]bool{}
	for _, s := range c.Items("") {
		if s.Cached > 0 {
			cached[s.Path] = true
		}
	}
	for _, p := range []string{"/f0", "/f1", "/f2"} {
		if !cached[p] {
			t.Fatalf("%s 不应被淘汰（固定 / 打开 / 待上传）", p)
		}
	}
	if cached["/f3"] {
		t.Fatal("最久未访问的 /f3 应被淘汰")
	}
	if !cached["/f5"] {
		t.Fatal("最近访问的 /f5 应保留")
	}
}

func TestDirCacheTTLAndLocalVisibility(t *testing.T) {
	fs := newFS(t)
	fs.PutFile("/s/d/a.txt", []byte("a"))
	c := newCache(t, fs, "", func(o *Options) { o.DirCacheTTL = 200 * time.Millisecond })
	if _, err := c.List(bg, "/d"); err != nil {
		t.Fatal(err)
	}
	c.List(bg, "/d")
	if fs.ListCalls.Load() != 1 {
		t.Fatalf("TTL 内应命中缓存，实际 List %d 次", fs.ListCalls.Load())
	}
	// 别处新建的文件在 TTL 内看不到，过期后看到
	fs.PutFile("/s/d/b.txt", []byte("b"))
	l, _ := c.List(bg, "/d")
	if len(l) != 1 {
		t.Fatal("TTL 内应仍是旧列表")
	}
	if _, err := c.Stat(bg, "/d/b.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatal("父目录列表有效时应直接判定不存在")
	}
	time.Sleep(250 * time.Millisecond)
	l, _ = c.List(bg, "/d")
	if len(l) != 2 {
		t.Fatalf("过期后应看到新文件：%+v", l)
	}
	// Invalidate 立即生效
	fs.PutFile("/s/d/c.txt", []byte("c"))
	c.Invalidate("/d")
	l, _ = c.List(bg, "/d")
	if len(l) != 3 {
		t.Fatal("Invalidate 后应重新列目录")
	}
	// 本地删除立即生效
	if err := c.Remove(bg, "/d/a.txt"); err != nil {
		t.Fatal(err)
	}
	l, _ = c.List(bg, "/d")
	if len(l) != 2 {
		t.Fatalf("删除后列表应立即更新：%+v", l)
	}
}

func TestCrashRecoveryUploadsPending(t *testing.T) {
	fs := newFS(t)
	orig := pattern(4*tbs, 20)
	fs.PutFile("/s/remote.bin", orig)
	dir := t.TempDir()
	c1, err := New(Options{FS: fs, Root: "/s", Dir: dir, BlockSize: tbs, WriteBackDelay: time.Hour, NoReadAhead: true})
	if err != nil {
		t.Fatal(err)
	}
	// 新文件：先写一段（持久化），再追加（扩展不单独持久化元数据）
	h, err := c1.Open(bg, "/new.bin", os.O_RDWR|os.O_CREATE)
	if err != nil {
		t.Fatal(err)
	}
	newData := pattern(2*tbs+33, 21)
	h.WriteAt(newData[:100], 0)
	h.WriteAt(newData[100:], 100)
	h.Close()
	// 已有远端文件：部分修改第 2 块
	h2, err := c1.Open(bg, "/remote.bin", os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	h2.WriteAt([]byte("MODIFIED"), 2*tbs+5)
	h2.Close()
	c1.crash()

	if _, err := fs.ReadFile("/s/new.bin"); err == nil {
		t.Fatal("崩溃前不应已上传")
	}
	c2 := newCache(t, fs, dir)
	st := c2.Stats()
	if st.Dirty != 2 {
		t.Fatalf("恢复后应有 2 个待上传文件：%+v", st)
	}
	want := append([]byte(nil), orig...)
	copy(want[2*tbs+5:], "MODIFIED")
	waitFor(t, 3*time.Second, "恢复后上传新文件", backendEquals(fs, "/s/new.bin", newData))
	waitFor(t, 3*time.Second, "恢复后上传修改", backendEquals(fs, "/s/remote.bin", want))
}

func TestCrashRecoveryCleanCacheReused(t *testing.T) {
	fs := newFS(t)
	data := pattern(3*tbs, 22)
	fs.PutFile("/s/a.bin", data)
	dir := t.TempDir()
	c1 := newCache(t, fs, dir)
	readAll(t, c1, "/a.bin")
	c1.Close()
	n0 := fs.OpenCalls.Load()
	c2 := newCache(t, fs, dir)
	if got := readAll(t, c2, "/a.bin"); !bytes.Equal(got, data) {
		t.Fatal("内容不一致")
	}
	if fs.OpenCalls.Load() != n0 {
		t.Fatal("正常关闭后重开应复用已缓存的块")
	}
	if c2.Used() != int64(len(data)) {
		t.Fatalf("恢复后的占用不对：%d", c2.Used())
	}
}

func TestCorruptMetaDiscarded(t *testing.T) {
	fs := newFS(t)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "items"), 0o700)
	os.WriteFile(filepath.Join(dir, "items", "abc.json"), []byte("{bad"), 0o600)
	os.WriteFile(filepath.Join(dir, "items", "abc.data"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(dir, "items", "orphan.data"), []byte("x"), 0o600)
	c := newCache(t, fs, dir)
	if len(c.Items("")) != 0 {
		t.Fatal("损坏的条目应被丢弃")
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "items"))
	if len(ents) != 0 {
		t.Fatalf("应清理损坏与孤立的文件，剩余 %d", len(ents))
	}
}

func TestRemoteChangeInvalidatesCleanCache(t *testing.T) {
	fs := newFS(t)
	fs.PutFile("/s/c.txt", []byte("version-1"))
	c := newCache(t, fs, "", func(o *Options) { o.DirCacheTTL = -1 })
	if got := readAll(t, c, "/c.txt"); string(got) != "version-1" {
		t.Fatal(string(got))
	}
	fs.PutFile("/s/c.txt", []byte("version-two"))
	if got := readAll(t, c, "/c.txt"); string(got) != "version-two" {
		t.Fatalf("远端修改后应读到新内容：%q", got)
	}
}

func TestConcurrentReadWriteStress(t *testing.T) {
	fs := newFS(t)
	data := pattern(6*tbs, 30)
	fs.PutFile("/s/r.bin", data)
	fs.SetReadDelay(2 * time.Millisecond)
	c := newCache(t, fs, "", func(o *Options) { o.MaxSize = 3 * tbs; o.NoReadAhead = false })
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var bad atomic.Int32
	// 读者：不断读随机区间并核对
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(g)))
			for {
				select {
				case <-stop:
					return
				default:
				}
				h, err := c.Open(bg, "/r.bin", os.O_RDONLY)
				if err != nil {
					bad.Add(1)
					return
				}
				buf := make([]byte, 1+r.Intn(3*tbs))
				off := r.Int63n(int64(len(data)))
				n, err := h.ReadAt(buf, off)
				if (err != nil && err != io.EOF) || !bytes.Equal(buf[:n], data[off:off+int64(n)]) {
					bad.Add(1)
				}
				h.Close()
				c.Budget().Kick()
			}
		}(g)
	}
	// 写者：每个写自己的文件的不同区域，同时也写同一个共享文件的不同区段
	shared, err := c.Open(bg, "/shared.bin", os.O_RDWR|os.O_CREATE)
	if err != nil {
		t.Fatal(err)
	}
	want := make([]byte, 4*tbs)
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			seg := pattern(tbs, int64(100+g))
			for off := 0; off < tbs; off += 1000 {
				end := off + 1000
				if end > tbs {
					end = tbs
				}
				if _, err := shared.WriteAt(seg[off:end], int64(g*tbs+off)); err != nil {
					bad.Add(1)
				}
			}
			copy(want[g*tbs:], seg)
		}(g)
	}
	time.Sleep(300 * time.Millisecond)
	close(stop)
	wg.Wait()
	shared.Close()
	if bad.Load() != 0 {
		t.Fatalf("并发读写出错 %d 次", bad.Load())
	}
	waitFor(t, 3*time.Second, "共享文件上传", backendEquals(fs, "/s/shared.bin", want))
	c.Budget().Evict()
	if c.Budget().Used() > 3*tbs {
		t.Fatalf("淘汰后仍超上限：%d", c.Budget().Used())
	}
}

func TestRenameAndRemove(t *testing.T) {
	fs := newFS(t)
	fs.PutFile("/s/d1/remote.txt", []byte("remote"))
	c := newCache(t, fs, "", func(o *Options) { o.WriteBackDelay = 200 * time.Millisecond })
	// 远端文件改名：缓存跟着走
	readAll(t, c, "/d1/remote.txt")
	if err := c.Rename(bg, "/d1/remote.txt", "/d1/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.ReadFile("/s/d1/renamed.txt"); err != nil {
		t.Fatal("远端应已改名")
	}
	if items := c.Items("/d1/renamed.txt"); len(items) != 1 || items[0].Cached != 6 {
		t.Fatalf("缓存条目应随改名迁移：%+v", items)
	}
	// 还没上传的新文件改名：只上传到新位置
	writeFile(t, c, "/d1/tmp.part", []byte("payload"))
	if err := c.Rename(bg, "/d1/tmp.part", "/d1/final.bin"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "上传到新名字", backendEquals(fs, "/s/d1/final.bin", []byte("payload")))
	if _, err := fs.ReadFile("/s/d1/tmp.part"); err == nil {
		t.Fatal("旧名字不应出现在远端")
	}
	// 目录改名，目录里有待上传的修改
	writeFile(t, c, "/d1/inner.txt", []byte("inner"))
	if err := c.Rename(bg, "/d1", "/d2"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "目录改名后上传", backendEquals(fs, "/s/d2/inner.txt", []byte("inner")))
	if _, err := fs.ReadFile("/s/d1/inner.txt"); err == nil {
		t.Fatal("不应上传到旧目录")
	}
	// 覆盖已有文件
	writeFile(t, c, "/d2/x", []byte("x"))
	writeFile(t, c, "/d2/y", []byte("y"))
	c.Flush(bg)
	if err := c.Rename(bg, "/d2/x", "/d2/y"); err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, c, "/d2/y"); string(got) != "x" {
		t.Fatalf("覆盖改名后内容应为 x：%q", got)
	}
	// 跨存储
	c2 := newCache(t, fs, "", func(o *Options) { o.Root = "/" })
	if err := c2.Rename(bg, "/s/d2/y", "/other/y"); !errors.Is(err, ErrCrossDevice) {
		t.Fatalf("跨存储应返回 ErrCrossDevice：%v", err)
	}
	// 删除只在本地的新文件
	writeFile(t, c, "/d2/local", []byte("l"))
	if err := c.Remove(bg, "/d2/local"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := fs.ReadFile("/s/d2/local"); err == nil {
		t.Fatal("删除后不应再上传")
	}
	// 删除非空目录失败，空目录成功
	if err := c.Rmdir(bg, "/d2"); !errors.Is(err, vfs.ErrNotEmpty) {
		t.Fatalf("非空目录应返回 ErrNotEmpty：%v", err)
	}
	c.Mkdir(bg, "/empty")
	if err := c.Rmdir(bg, "/empty"); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveAll(bg, "/d2"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(bg, nil, "/s/d2"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatal("RemoveAll 后目录应不存在")
	}
	if len(c.Items("/d2")) != 0 {
		t.Fatal("RemoveAll 后缓存条目应清掉")
	}
}

func TestModeOff(t *testing.T) {
	fs := newFS(t)
	fs.PutFile("/s/a.txt", []byte("hello world"))
	c := newCache(t, fs, "", func(o *Options) { o.Mode = ModeOff })
	if got := readAll(t, c, "/a.txt"); string(got) != "hello world" {
		t.Fatal(string(got))
	}
	h, err := c.Open(bg, "/new.txt", os.O_WRONLY|os.O_CREATE)
	if err != nil {
		t.Fatal(err)
	}
	h.WriteAt([]byte("abc"), 0)
	if a, err := c.Stat(bg, "/new.txt"); err != nil || a.Size != 3 {
		t.Fatalf("写入中的文件应可 Stat：%+v %v", a, err)
	}
	if _, err := h.WriteAt([]byte("x"), 10); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("off 模式随机写应报不支持：%v", err)
	}
	h.WriteAt([]byte("def"), 3)
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if got, _ := fs.ReadFile("/s/new.txt"); string(got) != "abcdef" {
		t.Fatalf("关闭即提交：%q", got)
	}
	if _, err := c.Open(bg, "/a.txt", os.O_RDWR); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("off 模式不截断地改写已有文件应报不支持：%v", err)
	}
	if len(c.Items("")) != 0 {
		t.Fatal("off 模式不应产生缓存条目")
	}
}

func TestModeWritesOnlyCachesWrites(t *testing.T) {
	fs := newFS(t)
	fs.PutFile("/s/a.txt", []byte("read only"))
	c := newCache(t, fs, "", func(o *Options) { o.Mode = ModeWrites })
	if got := readAll(t, c, "/a.txt"); string(got) != "read only" {
		t.Fatal(string(got))
	}
	if len(c.Items("")) != 0 {
		t.Fatal("writes 模式只读不应进缓存")
	}
	writeFile(t, c, "/b.txt", []byte("written"))
	if len(c.Items("")) != 1 {
		t.Fatal("写过的文件应进缓存")
	}
	waitFor(t, 3*time.Second, "上传", backendEquals(fs, "/s/b.txt", []byte("written")))
}

func TestReadOnlyMount(t *testing.T) {
	fs := newFS(t)
	fs.PutFile("/s/a.txt", []byte("a"))
	c := newCache(t, fs, "", func(o *Options) { o.ReadOnly = true })
	if _, err := c.Open(bg, "/a.txt", os.O_RDWR); !errors.Is(err, ErrReadOnly) {
		t.Fatal(err)
	}
	if _, err := c.Open(bg, "/b.txt", os.O_RDONLY|os.O_CREATE); !errors.Is(err, ErrReadOnly) {
		t.Fatal(err)
	}
	for _, err := range []error{c.Mkdir(bg, "/d"), c.Remove(bg, "/a.txt"), c.Rename(bg, "/a.txt", "/b.txt")} {
		if !errors.Is(err, ErrReadOnly) {
			t.Fatal(err)
		}
	}
	if got := readAll(t, c, "/a.txt"); string(got) != "a" {
		t.Fatal("只读挂载应能读")
	}
}

func TestPinPrefetchFreeFlush(t *testing.T) {
	fs := newFS(t)
	fs.PutFile("/s/p/a.bin", pattern(2*tbs, 40))
	fs.PutFile("/s/p/sub/b.bin", pattern(tbs+1, 41))
	c := newCache(t, fs, "", func(o *Options) { o.WriteBackDelay = time.Hour })
	if err := c.SetPinned("/p", true); err != nil {
		t.Fatal(err)
	}
	if err := c.Prefetch(bg, "/p"); err != nil {
		t.Fatal(err)
	}
	if c.Used() != 3*tbs+1 {
		t.Fatalf("预取后应全部在本地：%d", c.Used())
	}
	a, _ := c.Stat(bg, "/p/sub/b.bin")
	if !a.Pinned || a.Cached != tbs+1 {
		t.Fatalf("属性里应显示已固定、已缓存：%+v", a)
	}
	// 固定的不淘汰
	c.Budget().SetMax(1)
	c.Budget().Evict()
	if c.Used() != 3*tbs+1 {
		t.Fatal("固定的文件不应被淘汰")
	}
	c.Budget().SetMax(1 << 30)
	// 待上传的不释放
	writeFile(t, c, "/p/dirty.txt", []byte("d"))
	res, err := c.Free("/p")
	if err != nil {
		t.Fatal(err)
	}
	if res.Items != 2 || res.Freed != 3*tbs+1 || res.Skipped != 1 {
		t.Fatalf("释放结果不对：%+v", res)
	}
	if len(c.Pins()) != 0 {
		t.Fatal("释放应同时取消固定")
	}
	// Flush 立即上传
	n, err := c.Flush(bg)
	if err != nil || n != 0 {
		t.Fatalf("Flush：%d %v", n, err)
	}
	if got, _ := fs.ReadFile("/s/p/dirty.txt"); string(got) != "d" {
		t.Fatal("Flush 后应已上传")
	}
	// Flush 遇到失败返回错误
	writeFile(t, c, "/p/fail.txt", []byte("f"))
	fs.FailWrites(1)
	if n, err := c.Flush(bg); err == nil || n != 1 {
		t.Fatalf("失败时 Flush 应返回错误：%d %v", n, err)
	}
}

func TestCreateExclAndParentChecks(t *testing.T) {
	fs := newFS(t)
	fs.PutFile("/s/a.txt", []byte("a"))
	c := newCache(t, fs, "")
	if _, err := c.Open(bg, "/a.txt", os.O_RDWR|os.O_CREATE|os.O_EXCL); !errors.Is(err, vfs.ErrExist) {
		t.Fatal(err)
	}
	if _, err := c.Open(bg, "/nodir/x", os.O_RDWR|os.O_CREATE); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := c.Open(bg, "/a.txt/x", os.O_RDWR|os.O_CREATE); !errors.Is(err, vfs.ErrNotDir) {
		t.Fatal(err)
	}
	if _, err := c.Open(bg, "/missing", os.O_RDONLY); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := c.Mkdir(bg, "/a.txt"); !errors.Is(err, vfs.ErrExist) {
		t.Fatal(err)
	}
	if _, err := c.Open(bg, "/../etc/passwd", os.O_RDONLY); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Fatal(err)
	}
}

func TestSharedBudgetAcrossCaches(t *testing.T) {
	fs := newFS(t)
	fs.PutFile("/s/a", pattern(2*tbs, 50))
	fs.PutFile("/s/b", pattern(2*tbs, 51))
	bud := NewBudget(3 * tbs)
	defer bud.Close()
	c1 := newCache(t, fs, "", func(o *Options) { o.Budget = bud })
	c2 := newCache(t, fs, "", func(o *Options) { o.Budget = bud })
	readAll(t, c1, "/a")
	time.Sleep(5 * time.Millisecond)
	readAll(t, c2, "/b")
	bud.Evict()
	if c1.Used() != 0 || c2.Used() != 2*tbs {
		t.Fatalf("共享上限应淘汰较早访问的挂载里的文件：c1=%d c2=%d", c1.Used(), c2.Used())
	}
}

// offlineFS 在 offline 为 true 时让 Stat / List 返回 ErrUnavailable（模拟断网）。
type offlineFS struct {
	*fakefs.FS
	offline atomic.Bool
}

func (o *offlineFS) Stat(ctx context.Context, p *engine.Principal, path string) (engine.Entry, error) {
	if o.offline.Load() {
		return engine.Entry{}, vfs.Errorf("stat", path, vfs.ErrUnavailable, "断网")
	}
	return o.FS.Stat(ctx, p, path)
}

func (o *offlineFS) Open(ctx context.Context, p *engine.Principal, path string, opt vfs.ReadOptions) (io.ReadCloser, engine.Entry, error) {
	if o.offline.Load() {
		return nil, engine.Entry{}, vfs.Errorf("open", path, vfs.ErrUnavailable, "断网")
	}
	return o.FS.Open(ctx, p, path, opt)
}

func TestOfflineReadsFromCache(t *testing.T) {
	base := newFS(t)
	data := pattern(2*tbs, 60)
	base.PutFile("/s/o.bin", data)
	ofs := &offlineFS{FS: base}
	c, err := New(Options{FS: ofs, Root: "/s", Dir: t.TempDir(), BlockSize: tbs, DirCacheTTL: -1, NoReadAhead: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Prefetch(bg, "/o.bin"); err != nil {
		t.Fatal(err)
	}
	ofs.offline.Store(true)
	if got := readAll(t, c, "/o.bin"); !bytes.Equal(got, data) {
		t.Fatal("断网时应能读取已缓存的文件")
	}
	if a, err := c.Stat(bg, "/o.bin"); err != nil || a.Size != int64(len(data)) {
		t.Fatalf("断网时 Stat 应使用缓存属性：%+v %v", a, err)
	}
	if _, err := c.Open(bg, "/never.bin", os.O_RDONLY); !errors.Is(err, vfs.ErrUnavailable) {
		t.Fatalf("没缓存的文件应报不可用：%v", err)
	}
}
