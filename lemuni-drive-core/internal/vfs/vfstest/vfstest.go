// Package vfstest 是存储驱动的一致性测试（spec §19）。每个驱动的测试里构造一个指向空目录 / 空前缀的
// Storage，然后调用 vfstest.Run(t, s, opts)。所有驱动必须通过同一套用例。
package vfstest

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Options 调整用例以适应后端限制。
type Options struct {
	// Root 是测试使用的目录（必须存在且为空，或不存在），默认 "/vfstest-<随机>"。
	Root string
	// BigSize 大文件用例的大小（默认 20 MiB，需要跨过驱动的分片阈值时调大）。
	BigSize int64
	// SkipEmptyFile 后端不支持空文件。
	SkipEmptyFile bool
	// SkipUnknownSize 不测未知大小写入（驱动声明 NeedSize 时引擎会暂存，可以跳过）。
	SkipUnknownSize bool
	// EventualConsistency 写入后列表可能短暂看不到（部分网盘），各检查前最多重试这么久。
	EventualConsistency time.Duration
	// Features 驱动特性（用于跳过不适用的用例）。
	Features vfs.Features
}

func randBytes(n int64) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func randName() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)
}

// Run 跑全部用例。
func Run(t *testing.T, s vfs.Storage, o Options) {
	t.Helper()
	if o.Root == "" {
		o.Root = "/vfstest-" + randName()
	}
	if o.BigSize == 0 {
		o.BigSize = 20 << 20
	}
	ctx := context.Background()
	if err := s.Mkdir(ctx, o.Root); err != nil {
		t.Fatalf("Mkdir root: %v", err)
	}
	t.Cleanup(func() { _ = s.Remove(context.Background(), o.Root) })

	r := &runner{s: s, o: o}
	t.Run("RootStat", r.rootStat)
	t.Run("PutGetStat", r.putGetStat)
	t.Run("RangeRead", r.rangeRead)
	t.Run("UnknownSize", r.unknownSize)
	t.Run("EmptyFile", r.emptyFile)
	t.Run("Overwrite", r.overwrite)
	t.Run("NotExist", r.notExist)
	t.Run("MkdirList", r.mkdirList)
	t.Run("Pagination", r.pagination)
	t.Run("SpecialNames", r.specialNames)
	t.Run("AbortedPut", r.abortedPut)
	t.Run("SizeMismatch", r.sizeMismatch)
	t.Run("Big", r.big)
	t.Run("MoveCopy", r.moveCopy)
	t.Run("RemoveDir", r.removeDir)
	t.Run("Concurrent", r.concurrent)
	t.Run("Optional", r.optional)
}

type runner struct {
	s vfs.Storage
	o Options
}

func (r *runner) path(elem ...string) string { return vfs.Join(r.o.Root, elem...) }

func (r *runner) put(t *testing.T, p string, data []byte) vfs.Entry {
	t.Helper()
	e, err := r.s.Put(context.Background(), p, bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data)), Overwrite: true})
	if err != nil {
		t.Fatalf("Put %s: %v", p, err)
	}
	return e
}

func (r *runner) read(t *testing.T, p string, off, n int64) []byte {
	t.Helper()
	rc, err := r.s.Open(context.Background(), p, vfs.ReadOptions{Offset: off, Length: n})
	if err != nil {
		t.Fatalf("Open %s: %v", p, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("Read %s: %v", p, err)
	}
	return b
}

// eventually 在 EventualConsistency 内重试 f 直到返回 nil。
func (r *runner) eventually(f func() error) error {
	deadline := time.Now().Add(r.o.EventualConsistency)
	for {
		err := f()
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (r *runner) listAll(t *testing.T, dir string) []vfs.Entry {
	t.Helper()
	var out []vfs.Entry
	cursor := ""
	for i := 0; i < 10000; i++ {
		pg, err := r.s.List(context.Background(), dir, vfs.ListOptions{Cursor: cursor, Refresh: true})
		if err != nil {
			t.Fatalf("List %s: %v", dir, err)
		}
		out = append(out, pg.Entries...)
		if pg.Next == "" {
			return out
		}
		cursor = pg.Next
	}
	t.Fatalf("List %s: too many pages", dir)
	return nil
}

func names(es []vfs.Entry) []string {
	var n []string
	for _, e := range es {
		n = append(n, e.Name)
	}
	sort.Strings(n)
	return n
}

func (r *runner) rootStat(t *testing.T) {
	e, err := r.s.Stat(context.Background(), "/")
	if err != nil {
		t.Fatalf("Stat /: %v", err)
	}
	if !e.IsDir {
		t.Fatalf("Stat / is not dir")
	}
}

func (r *runner) putGetStat(t *testing.T) {
	data := randBytes(100_003)
	p := r.path("a.bin")
	e := r.put(t, p, data)
	if e.Size != int64(len(data)) {
		t.Errorf("Put returned size %d, want %d", e.Size, len(data))
	}
	if e.Path != p || e.Name != "a.bin" || e.IsDir {
		t.Errorf("Put returned entry %+v", e)
	}
	var st vfs.Entry
	if err := r.eventually(func() (err error) { st, err = r.s.Stat(context.Background(), p); return }); err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if st.Size != int64(len(data)) || st.IsDir || st.Name != "a.bin" {
		t.Errorf("Stat = %+v", st)
	}
	if got := r.read(t, p, 0, -1); !bytes.Equal(got, data) {
		t.Errorf("content mismatch")
	}
	if _, err := r.s.Open(context.Background(), r.o.Root, vfs.ReadOptions{Length: -1}); !errors.Is(err, vfs.ErrIsDir) {
		t.Errorf("Open dir: want ErrIsDir, got %v", err)
	}
}

func (r *runner) rangeRead(t *testing.T) {
	data := randBytes(1 << 20)
	p := r.path("range.bin")
	r.put(t, p, data)
	cases := [][2]int64{{0, 1}, {1, 100}, {12345, 54321}, {int64(len(data)) - 10, 10}, {int64(len(data)) - 10, -1}, {500_000, -1}}
	for _, c := range cases {
		got := r.read(t, p, c[0], c[1])
		end := int64(len(data))
		if c[1] >= 0 {
			end = c[0] + c[1]
		}
		if !bytes.Equal(got, data[c[0]:end]) {
			t.Errorf("range %v: got %d bytes, mismatch", c, len(got))
		}
	}
}

func (r *runner) unknownSize(t *testing.T) {
	if r.o.SkipUnknownSize {
		t.Skip("driver needs size")
	}
	data := randBytes(3_000_001)
	p := r.path("unknown.bin")
	_, err := r.s.Put(context.Background(), p, io.MultiReader(bytes.NewReader(data)), vfs.PutOptions{Size: -1, Overwrite: true})
	if err != nil {
		t.Fatalf("Put unknown size: %v", err)
	}
	if got := r.read(t, p, 0, -1); !bytes.Equal(got, data) {
		t.Errorf("content mismatch")
	}
}

func (r *runner) emptyFile(t *testing.T) {
	if r.o.SkipEmptyFile || r.o.Features.NoEmptyFile {
		t.Skip("no empty files")
	}
	p := r.path("empty.txt")
	r.put(t, p, nil)
	st, err := r.s.Stat(context.Background(), p)
	if err != nil || st.Size != 0 || st.IsDir {
		t.Fatalf("Stat empty: %+v %v", st, err)
	}
	if got := r.read(t, p, 0, -1); len(got) != 0 {
		t.Errorf("empty file read %d bytes", len(got))
	}
}

func (r *runner) overwrite(t *testing.T) {
	p := r.path("ow.txt")
	r.put(t, p, []byte("first version"))
	_, err := r.s.Put(context.Background(), p, strings.NewReader("x"), vfs.PutOptions{Size: 1, Overwrite: false})
	if !errors.Is(err, vfs.ErrExist) {
		t.Errorf("Put without overwrite: want ErrExist, got %v", err)
	}
	r.put(t, p, []byte("second"))
	if got := string(r.read(t, p, 0, -1)); got != "second" {
		t.Errorf("after overwrite got %q", got)
	}
}

func (r *runner) notExist(t *testing.T) {
	ctx := context.Background()
	p := r.path("nope", "missing.txt")
	if _, err := r.s.Stat(ctx, p); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("Stat missing: want ErrNotExist, got %v", err)
	}
	if _, err := r.s.Open(ctx, p, vfs.ReadOptions{Length: -1}); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("Open missing: want ErrNotExist, got %v", err)
	}
	if _, err := r.s.List(ctx, r.path("nope"), vfs.ListOptions{}); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("List missing: want ErrNotExist, got %v", err)
	}
	if err := r.s.Remove(ctx, p); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("Remove missing: want ErrNotExist, got %v", err)
	}
}

func (r *runner) mkdirList(t *testing.T) {
	ctx := context.Background()
	d := r.path("dir1", "sub")
	if err := r.s.Mkdir(ctx, d); err != nil {
		t.Fatalf("Mkdir nested: %v", err)
	}
	if err := r.s.Mkdir(ctx, d); err != nil {
		t.Errorf("Mkdir existing dir should succeed: %v", err)
	}
	r.put(t, vfs.Join(d, "f1.txt"), []byte("1"))
	r.put(t, vfs.Join(d, "f2.txt"), []byte("22"))
	if err := r.s.Mkdir(ctx, vfs.Join(d, "f1.txt")); !errors.Is(err, vfs.ErrExist) {
		t.Errorf("Mkdir over file: want ErrExist, got %v", err)
	}
	if _, err := r.s.List(ctx, vfs.Join(d, "f1.txt"), vfs.ListOptions{}); !errors.Is(err, vfs.ErrNotDir) {
		t.Errorf("List file: want ErrNotDir, got %v", err)
	}
	var es []vfs.Entry
	_ = r.eventually(func() error {
		es = r.listAll(t, d)
		if len(es) != 2 {
			return errors.New("not yet")
		}
		return nil
	})
	if got := names(es); strings.Join(got, ",") != "f1.txt,f2.txt" {
		t.Errorf("List = %v", got)
	}
	for _, e := range es {
		if e.Path != vfs.Join(d, e.Name) {
			t.Errorf("entry path %q for name %q", e.Path, e.Name)
		}
	}
	parent := r.listAll(t, r.path("dir1"))
	if len(parent) != 1 || !parent[0].IsDir || parent[0].Name != "sub" {
		t.Errorf("parent list = %+v", parent)
	}
	st, err := r.s.Stat(ctx, d)
	if err != nil || !st.IsDir {
		t.Errorf("Stat dir: %+v %v", st, err)
	}
}

func (r *runner) pagination(t *testing.T) {
	d := r.path("many")
	const n = 25
	for i := 0; i < n; i++ {
		r.put(t, vfs.Join(d, fmt.Sprintf("f%02d", i)), []byte{byte(i)})
	}
	seen := map[string]bool{}
	cursor := ""
	for i := 0; i < 100; i++ {
		pg, err := r.s.List(context.Background(), d, vfs.ListOptions{Cursor: cursor, Limit: 7, Refresh: true})
		if err != nil {
			t.Fatalf("List page: %v", err)
		}
		for _, e := range pg.Entries {
			if seen[e.Name] {
				t.Errorf("duplicate entry %s across pages", e.Name)
			}
			seen[e.Name] = true
		}
		if pg.Next == "" {
			break
		}
		cursor = pg.Next
	}
	if len(seen) != n {
		_ = r.eventually(func() error {
			if len(r.listAll(t, d)) == n {
				return nil
			}
			return errors.New("missing")
		})
		if got := len(r.listAll(t, d)); got != n {
			t.Errorf("paginated list saw %d entries, want %d", len(seen), n)
		}
	}
}

func (r *runner) specialNames(t *testing.T) {
	ns := []string{"空 格 中文.txt", "emoji-😀.txt", "a+b=c&d%20e#f?.txt", "UPPER.TXT", "quote'\".txt", "日本語ファイル.txt", "trailing.dot."}
	for _, n := range ns {
		if r.skipName(n) {
			continue
		}
		p := r.path("names", n)
		data := []byte("name:" + n)
		r.put(t, p, data)
		if got := r.read(t, p, 0, -1); !bytes.Equal(got, data) {
			t.Errorf("%q content mismatch", n)
		}
		st, err := r.s.Stat(context.Background(), p)
		if err != nil || st.Name != n {
			t.Errorf("Stat %q = %+v %v", n, st, err)
		}
	}
	es := r.listAll(t, r.path("names"))
	got := map[string]bool{}
	for _, e := range es {
		got[e.Name] = true
	}
	for _, n := range ns {
		if r.skipName(n) {
			continue
		}
		if !got[n] {
			t.Errorf("List missing %q (got %v)", n, names(es))
		}
	}
}

// skipName 驱动声明不支持的名字跳过。
func (r *runner) skipName(n string) bool {
	f := r.o.Features
	if f.ForbiddenChars != "" && strings.ContainsAny(n, f.ForbiddenChars) {
		return true
	}
	if f.NoSupplementaryChars && vfs.HasSupplementary(n) {
		return true
	}
	return f.NoTrailingDotSpace && (strings.HasSuffix(n, ".") || strings.HasSuffix(n, " "))
}

type failingReader struct {
	data []byte
	n    int
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.n >= len(f.data) {
		return 0, errors.New("source broke")
	}
	k := copy(p, f.data[f.n:])
	f.n += k
	return k, nil
}

func (r *runner) abortedPut(t *testing.T) {
	p := r.path("aborted.bin")
	_, err := r.s.Put(context.Background(), p, &failingReader{data: randBytes(5 << 20)}, vfs.PutOptions{Size: 10 << 20, Overwrite: true})
	if err == nil {
		t.Fatalf("Put with failing reader succeeded")
	}
	if _, err := r.s.Stat(context.Background(), p); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("aborted Put left a file behind: %v", err)
	}
	for _, e := range r.listAll(t, r.o.Root) {
		if strings.Contains(e.Name, "aborted") {
			t.Errorf("aborted Put left %q", e.Name)
		}
	}
}

func (r *runner) sizeMismatch(t *testing.T) {
	p := r.path("mismatch.bin")
	_, err := r.s.Put(context.Background(), p, bytes.NewReader(randBytes(1000)), vfs.PutOptions{Size: 2000, Overwrite: true})
	if !errors.Is(err, vfs.ErrSizeMismatch) {
		t.Errorf("short data: want ErrSizeMismatch, got %v", err)
	}
	if _, err := r.s.Stat(context.Background(), p); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("mismatched Put left a file: %v", err)
	}
}

func (r *runner) big(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	data := randBytes(r.o.BigSize)
	p := r.path("big.bin")
	var last int64
	_, err := r.s.Put(context.Background(), p, bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data)), Overwrite: true,
		Progress: func(n int64) { last = n }})
	if err != nil {
		t.Fatalf("Put big: %v", err)
	}
	if last != 0 && last != int64(len(data)) {
		t.Errorf("progress ended at %d, want %d", last, len(data))
	}
	if got := r.read(t, p, 0, -1); !bytes.Equal(got, data) {
		t.Errorf("big content mismatch")
	}
	mid := int64(len(data)) / 2
	if got := r.read(t, p, mid, 4096); !bytes.Equal(got, data[mid:mid+4096]) {
		t.Errorf("big range mismatch")
	}
}

func (r *runner) moveCopy(t *testing.T) {
	ctx := context.Background()
	if m, ok := r.s.(vfs.Mover); ok {
		src := r.path("mv", "src.txt")
		r.put(t, src, []byte("move me"))
		dst := r.path("mv", "sub", "dst.txt")
		e, err := m.Move(ctx, src, dst, false)
		if err != nil {
			t.Fatalf("Move: %v", err)
		}
		if e.Path != dst {
			t.Errorf("Move returned %q", e.Path)
		}
		if _, err := r.s.Stat(ctx, src); !errors.Is(err, vfs.ErrNotExist) {
			t.Errorf("source still exists after move: %v", err)
		}
		if got := string(r.read(t, dst, 0, -1)); got != "move me" {
			t.Errorf("moved content %q", got)
		}
		// 目录移动
		r.put(t, r.path("mvd", "a", "x.txt"), []byte("x"))
		if _, err := m.Move(ctx, r.path("mvd", "a"), r.path("mvd", "b"), false); err != nil {
			t.Fatalf("Move dir: %v", err)
		}
		if got := string(r.read(t, r.path("mvd", "b", "x.txt"), 0, -1)); got != "x" {
			t.Errorf("moved dir content %q", got)
		}
		// 覆盖保护
		r.put(t, r.path("mv", "o1"), []byte("1"))
		r.put(t, r.path("mv", "o2"), []byte("2"))
		if _, err := m.Move(ctx, r.path("mv", "o1"), r.path("mv", "o2"), false); !errors.Is(err, vfs.ErrExist) {
			t.Errorf("Move onto existing without overwrite: want ErrExist, got %v", err)
		}
	}
	if c, ok := r.s.(vfs.Copier); ok {
		src := r.path("cp", "src.txt")
		r.put(t, src, []byte("copy me"))
		dst := r.path("cp", "dst.txt")
		if _, err := c.Copy(ctx, src, dst, false); err != nil {
			t.Fatalf("Copy: %v", err)
		}
		for _, p := range []string{src, dst} {
			if got := string(r.read(t, p, 0, -1)); got != "copy me" {
				t.Errorf("%s content %q", p, got)
			}
		}
	}
}

func (r *runner) removeDir(t *testing.T) {
	ctx := context.Background()
	d := r.path("rm")
	r.put(t, vfs.Join(d, "a", "1.txt"), []byte("1"))
	r.put(t, vfs.Join(d, "b.txt"), []byte("2"))
	if err := r.s.Remove(ctx, vfs.Join(d, "b.txt")); err != nil {
		t.Fatalf("Remove file: %v", err)
	}
	if err := r.s.Remove(ctx, d); err != nil {
		t.Fatalf("Remove dir: %v", err)
	}
	if err := r.eventually(func() error {
		if _, err := r.s.Stat(ctx, d); !errors.Is(err, vfs.ErrNotExist) {
			return fmt.Errorf("still exists: %v", err)
		}
		return nil
	}); err != nil {
		t.Errorf("dir after Remove: %v", err)
	}
}

func (r *runner) concurrent(t *testing.T) {
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p := r.path("conc", fmt.Sprintf("f%d.bin", i))
			data := randBytes(int64(50_000 + i))
			if _, err := r.s.Put(context.Background(), p, bytes.NewReader(data), vfs.PutOptions{Size: int64(len(data)), Overwrite: true}); err != nil {
				errs <- err
				return
			}
			rc, err := r.s.Open(context.Background(), p, vfs.ReadOptions{Length: -1})
			if err != nil {
				errs <- err
				return
			}
			got, err := io.ReadAll(rc)
			rc.Close()
			if err != nil || !bytes.Equal(got, data) {
				errs <- fmt.Errorf("f%d mismatch: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func (r *runner) optional(t *testing.T) {
	ctx := context.Background()
	p := r.path("opt.txt")
	r.put(t, p, []byte("hello"))
	if q, ok := r.s.(vfs.Quotaer); ok {
		if _, err := q.Quota(ctx); err != nil && !errors.Is(err, vfs.ErrNotSupported) {
			t.Errorf("Quota: %v", err)
		}
	}
	if h, ok := r.s.(vfs.Hasher); ok {
		for _, algo := range []string{vfs.HashMD5, vfs.HashSHA1, vfs.HashSHA256} {
			v, err := h.Hash(ctx, p, algo)
			if errors.Is(err, vfs.ErrNotSupported) {
				continue
			}
			if err != nil {
				t.Errorf("Hash %s: %v", algo, err)
				continue
			}
			want := map[string]string{
				vfs.HashMD5:    "5d41402abc4b2a76b9719d911017c592",
				vfs.HashSHA1:   "aaf4c61ddcc5e8a2dabede0f3b482cd9aea9434d",
				vfs.HashSHA256: "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824",
			}[algo]
			if v != want {
				t.Errorf("Hash %s = %s, want %s", algo, v, want)
			}
		}
	}
	if l, ok := r.s.(vfs.Linker); ok {
		lk, err := l.Link(ctx, p, vfs.LinkOptions{Expires: time.Minute})
		if err != nil && !errors.Is(err, vfs.ErrNotSupported) {
			t.Errorf("Link: %v", err)
		} else if err == nil && lk.URL == "" {
			t.Errorf("Link returned empty URL")
		}
	}
	if tst, ok := r.s.(vfs.Tester); ok {
		if err := tst.Test(ctx); err != nil {
			t.Errorf("Test: %v", err)
		}
	}
}
