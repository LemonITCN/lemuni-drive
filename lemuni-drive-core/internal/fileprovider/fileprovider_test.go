package fileprovider

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/memfs"
)

// ---------- 带驱动 ID 的测试驱动（模拟百度 fs_id / 阿里云盘 file_id：改名移动后 ID 不变） ----------

func init() { vfs.Register(idDriver{}) }

type idDriver struct{}

func (idDriver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: "fpidtest", Name: "测试（带 ID）", NameEN: "Test with IDs", Group: "object", Icon: "test",
		Fields: []vfs.Field{{Key: "bucket", Label: "桶", Type: "text", Required: true, Endpoint: true}}}
}
func (idDriver) Features(vfs.Config) vfs.Features { return vfs.Features{} }
func (idDriver) Open(_ context.Context, cfg vfs.Config, _ vfs.Deps) (vfs.Storage, error) {
	idMu.Lock()
	defer idMu.Unlock()
	b := cfg.String("bucket")
	st := idStores[b]
	if st == nil {
		st = &idFS{fs: memfs.New(), ids: map[string]string{}}
		idStores[b] = st
	}
	return st, nil
}

var (
	idMu     sync.Mutex
	idStores = map[string]*idFS{}
)

type idFS struct {
	fs  *memfs.FS
	mu  sync.Mutex
	ids map[string]string
	n   int
}

func (f *idFS) id(p string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.ids[p]; ok {
		return v
	}
	f.n++
	v := "fid" + strconv.Itoa(f.n)
	f.ids[p] = v
	return v
}

func (f *idFS) tag(e vfs.Entry) vfs.Entry {
	if e.Path != "/" {
		e.ID = f.id(e.Path)
	}
	return e
}

func (f *idFS) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	p, err := f.fs.List(ctx, dir, opt)
	for i := range p.Entries {
		p.Entries[i] = f.tag(p.Entries[i])
	}
	return p, err
}
func (f *idFS) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	e, err := f.fs.Stat(ctx, p)
	return f.tag(e), err
}
func (f *idFS) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	return f.fs.Open(ctx, p, opt)
}
func (f *idFS) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	e, err := f.fs.Put(ctx, p, r, opt)
	return f.tag(e), err
}
func (f *idFS) Mkdir(ctx context.Context, p string) error { return f.fs.Mkdir(ctx, p) }
func (f *idFS) Remove(ctx context.Context, p string) error {
	f.mu.Lock()
	for k := range f.ids {
		if vfs.IsUnder(k, p) {
			delete(f.ids, k)
		}
	}
	f.mu.Unlock()
	return f.fs.Remove(ctx, p)
}
func (f *idFS) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	e, err := vfs.Storage(f.fs).(vfs.Mover).Move(ctx, src, dst, overwrite)
	if err != nil {
		return e, err
	}
	f.mu.Lock()
	moved := map[string]string{}
	for k, v := range f.ids {
		if vfs.IsUnder(k, src) {
			moved[dst+strings.TrimPrefix(k, src)] = v
			delete(f.ids, k)
		}
	}
	for k, v := range moved {
		f.ids[k] = v
	}
	f.mu.Unlock()
	return f.tag(e), nil
}
func (f *idFS) Close() error { return nil }

// ---------- 环境 ----------

type fx struct {
	t   *testing.T
	env *enginetest.Env
	svc *Service
	ctx context.Context
}

func newFx(t *testing.T, events bool) *fx {
	t.Helper()
	env := enginetest.New(t)
	f := &fx{t: t, env: env, ctx: context.Background()}
	f.svc = f.open(events)
	return f
}

func (f *fx) open(events bool) *Service {
	f.t.Helper()
	opt := Options{Path: filepath.Join(f.env.Dir, "fileprovider.db"), FS: f.env.Engine, Principal: enginetest.Owner, Debounce: 10 * time.Millisecond}
	if events {
		opt.Events = f.env.Engine.Events()
	}
	svc, err := Open(f.ctx, opt)
	if err != nil {
		f.t.Fatal(err)
	}
	svc.Start()
	f.env.Engine.OnClose(func() { _ = svc.Close() })
	return svc
}

func (f *fx) list(root, path string) ListResult {
	f.t.Helper()
	res, err := f.svc.List(f.ctx, root, path, "", "", 0)
	if err != nil {
		f.t.Fatalf("列 %s：%v", path, err)
	}
	return res
}

func (f *fx) changes(root, anchor string) ChangesResult {
	f.t.Helper()
	res, err := f.svc.Changes(f.ctx, root, anchor, 0)
	if err != nil {
		f.t.Fatalf("取变更：%v", err)
	}
	return res
}

func names(items []Item) string {
	var s []string
	for _, it := range items {
		s = append(s, it.Name)
	}
	return strings.Join(s, ",")
}

func summary(cs []Change) string {
	var s []string
	for _, c := range cs {
		if c.Type == "update" {
			s = append(s, "+"+c.Item.Path)
		} else {
			s = append(s, "-"+c.Path)
		}
	}
	return strings.Join(s, " ")
}

// ---------- 测试 ----------

func TestListChangesAndVersions(t *testing.T) {
	f := newFx(t, true)
	f.env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Put(t, "/s1/docs/a.txt", "hello")
	f.env.Put(t, "/s1/docs/sub/b.txt", "world")

	root, err := f.svc.Register(f.ctx, "/s1/docs")
	if err != nil {
		t.Fatal(err)
	}
	if root.DomainID != DomainID("/s1/docs") || !strings.HasPrefix(root.Anchor, "v1.") {
		t.Fatalf("根信息不对：%+v", root)
	}
	// 根条目
	ri, err := f.svc.Item(f.ctx, "/s1/docs", "", RootID)
	if err != nil || ri.ID != RootID || !ri.IsDir || ri.Name != "docs" {
		t.Fatalf("根条目不对：%+v %v", ri, err)
	}
	// 根下列表（第一页给锚点）
	l := f.list("/s1/docs", "/s1/docs")
	if names(l.Items) != "a.txt,sub" || l.Anchor == "" {
		t.Fatalf("列表不对：%+v", l)
	}
	var a, sub Item
	for _, it := range l.Items {
		switch it.Name {
		case "a.txt":
			a = it
		case "sub":
			sub = it
		}
	}
	if a.ParentID != RootID || a.Size != 5 || a.ContentVersion == "" || a.MetadataVersion == "" || a.Path != "/s1/docs/a.txt" || !sub.IsDir {
		t.Fatalf("条目不对：%+v %+v", a, sub)
	}
	// 用 id 列子目录，父标识等于子目录条目标识
	sl, err := f.svc.List(f.ctx, "/s1/docs", "", sub.ID, "", 0)
	if err != nil || names(sl.Items) != "b.txt" || sl.Items[0].ParentID != sub.ID {
		t.Fatalf("子目录列表不对：%+v %v", sl, err)
	}
	// 同一条目再次查询标识与版本不变
	again, err := f.svc.Item(f.ctx, "/s1/docs", "/s1/docs/a.txt", "")
	if err != nil || again.ID != a.ID || again.ContentVersion != a.ContentVersion || again.MetadataVersion != a.MetadataVersion {
		t.Fatalf("重复查询版本变了：%+v vs %+v（%v）", again, a, err)
	}

	anchor := l.Anchor
	cur := f.changes("/s1/docs", "")
	// 列表之后没有新变更：从列表锚点取到的是列表本身产生的记录（同一条目，客户端按版本去重），再取一次为空
	c1 := f.changes("/s1/docs", anchor)
	c2 := f.changes("/s1/docs", c1.Anchor)
	if len(c2.Changes) != 0 || c2.Anchor != c1.Anchor || c1.Anchor != cur.Anchor {
		t.Fatalf("无变化时不该有变更：%s / %s，锚点 %s %s %s", summary(c1.Changes), summary(c2.Changes), c1.Anchor, c2.Anchor, cur.Anchor)
	}
	anchor = c2.Anchor

	// 经引擎写入：fs.changed 事件 → 扫描（Changes 先处理有变化的目录，不用等防抖）
	time.Sleep(2 * time.Millisecond)
	f.env.Put(t, "/s1/docs/a.txt", "hello again")
	f.env.Put(t, "/s1/docs/new.txt", "n")
	f.env.Put(t, "/s1/docs/sub/c.txt", "c")
	if err := f.env.Engine.Delete(f.ctx, enginetest.Owner, "/s1/docs/sub/b.txt", false); err != nil {
		t.Fatal(err)
	}
	c3 := f.changes("/s1/docs", anchor)
	got := summary(c3.Changes)
	for _, w := range []string{"+/s1/docs/a.txt", "+/s1/docs/new.txt", "+/s1/docs/sub/c.txt", "-/s1/docs/sub/b.txt"} {
		if !strings.Contains(got, w) {
			t.Fatalf("变更缺 %s：%s", w, got)
		}
	}
	for _, c := range c3.Changes {
		if c.Type == "update" && c.Item.Name == "a.txt" {
			if c.Item.ID != a.ID || c.Item.ContentVersion == a.ContentVersion || c.Item.Size != 11 {
				t.Fatalf("修改后的条目不对：%+v", c.Item)
			}
		}
	}
	// 删除目录：只给目录本身的删除
	anchor = c3.Anchor
	if err := f.env.Engine.Delete(f.ctx, enginetest.Owner, "/s1/docs/sub", false); err != nil {
		t.Fatal(err)
	}
	c4 := f.changes("/s1/docs", anchor)
	if summary(c4.Changes) != "-/s1/docs/sub" || c4.Changes[0].ID != sub.ID {
		t.Fatalf("删除目录的变更不对：%s", summary(c4.Changes))
	}
	// 改名（按路径标识）：旧删新增
	anchor = c4.Anchor
	if _, err := f.env.Engine.Rename(f.ctx, enginetest.Owner, "/s1/docs/new.txt", "renamed.txt"); err != nil {
		t.Fatal(err)
	}
	c5 := f.changes("/s1/docs", anchor)
	if s := summary(c5.Changes); !strings.Contains(s, "-/s1/docs/new.txt") || !strings.Contains(s, "+/s1/docs/renamed.txt") {
		t.Fatalf("改名的变更不对：%s", s)
	}

	// 锚点：纪元不符、格式错误
	if _, err := f.svc.Changes(f.ctx, "/s1/docs", "v1.ffff.1", 0); !errors.Is(err, ErrAnchorExpired) {
		t.Fatalf("纪元不符应失效：%v", err)
	}
	if _, err := f.svc.Changes(f.ctx, "/s1/docs", "garbage", 0); !errors.Is(err, ErrBadAnchor) {
		t.Fatalf("格式错误：%v", err)
	}
	// fp.changed 事件在 Events 上能收到
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	ch := f.env.Engine.Events().Subscribe(ctx, enginetest.Owner)
	f.env.Put(t, "/s1/docs/z.txt", "z")
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Type == EventChanged {
				if m, _ := ev.Data.(map[string]any); m["root"] != "/s1/docs" || m["domain_id"] != root.DomainID {
					t.Fatalf("fp.changed 内容不对：%+v", ev.Data)
				}
				return
			}
		case <-deadline:
			t.Fatal("没有收到 fp.changed")
		}
	}
}

func TestPagingAndRootValidation(t *testing.T) {
	f := newFx(t, false)
	f.env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	for i := 0; i < 7; i++ {
		f.env.Put(t, "/s1/d/f"+strconv.Itoa(i)+".txt", "x")
	}
	f.env.Put(t, "/s1/file.txt", "x")
	if _, err := f.svc.Register(f.ctx, "/s1/file.txt"); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Fatalf("文件不能当根：%v", err)
	}
	if _, err := f.svc.Register(f.ctx, "/nope"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("不存在的根：%v", err)
	}
	res, err := f.svc.List(f.ctx, "/s1", "/s1/d", "", "", 3)
	if err != nil {
		t.Fatal(err)
	}
	all := append([]Item(nil), res.Items...)
	for res.NextCursor != "" {
		if res, err = f.svc.List(f.ctx, "/s1", "/s1/d", "", res.NextCursor, 3); err != nil {
			t.Fatal(err)
		}
		if res.Anchor != "" {
			t.Fatal("后续页不该带锚点")
		}
		all = append(all, res.Items...)
	}
	if names(all) != "f0.txt,f1.txt,f2.txt,f3.txt,f4.txt,f5.txt,f6.txt" {
		t.Fatalf("分页结果不对：%s", names(all))
	}
	if _, err := f.svc.List(f.ctx, "/s1", "/other", "", "", 0); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Fatalf("根之外的路径：%v", err)
	}
	roots, err := f.svc.Roots(f.ctx)
	if err != nil || len(roots) != 1 || roots[0].Path != "/s1" || roots[0].TrackedDirs != 1 || roots[0].Items != 7 {
		t.Fatalf("根列表不对：%+v %v", roots, err)
	}
	if err := f.svc.Forget(f.ctx, "/s1"); err != nil {
		t.Fatal(err)
	}
	if roots, _ := f.svc.Roots(f.ctx); len(roots) != 0 {
		t.Fatalf("删除根后仍有：%+v", roots)
	}
}

// TestRescanDetectsOutsideChanges 模拟守护进程不在时（或在别处）发生的修改：没有事件，靠全量比对发现。
func TestRescanDetectsOutsideChanges(t *testing.T) {
	f := newFx(t, false)
	f.env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Put(t, "/s1/a.txt", "a")
	l := f.list("/s1", "/s1")
	if names(l.Items) != "a.txt" {
		t.Fatalf("列表不对：%s", names(l.Items))
	}
	base := f.changes("/s1", "").Anchor
	f.env.Put(t, "/s1/b.txt", "b") // 没有订阅事件：变更日志此时还不知道
	if c := f.changes("/s1", base); len(c.Changes) != 0 {
		t.Fatalf("没比对前不该有变更：%s", summary(c.Changes))
	}
	// 重开服务（数据库持久化）后全量比对
	_ = f.svc.Close()
	f.svc = f.open(false)
	n, err := f.svc.RescanAll(f.ctx)
	if err != nil || n != 1 {
		t.Fatalf("比对结果不对：%d %v", n, err)
	}
	c := f.changes("/s1", base)
	if summary(c.Changes) != "+/s1/b.txt" {
		t.Fatalf("比对后的变更不对：%s", summary(c.Changes))
	}
	// 定期维护：刚比对过的目录不会再比对
	if n, err := f.svc.Maintain(f.ctx); err != nil || n != 0 {
		t.Fatalf("维护：%d %v", n, err)
	}
}

func TestPruneAndUntrack(t *testing.T) {
	env := enginetest.New(t)
	env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Put(t, "/s1/d/a.txt", "a")
	now := time.Now()
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	svc, err := Open(context.Background(), Options{Path: filepath.Join(env.Dir, "fp.db"), FS: env.Engine, Principal: enginetest.Owner,
		Now: clock, Retention: time.Hour, TrackTTL: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx := context.Background()
	l, err := svc.List(ctx, "/s1", "/s1", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.List(ctx, "/s1", "/s1/d", "", "", 0); err != nil {
		t.Fatal(err)
	}
	old := l.Anchor
	mu.Lock()
	now = now.Add(90 * time.Minute)
	mu.Unlock()
	env.Put(t, "/s1/d/b.txt", "b")
	if _, err := svc.RescanAll(ctx); err != nil {
		t.Fatal(err)
	}
	// 早于保留期的变更已清理，旧锚点失效
	if _, err := svc.Changes(ctx, "/s1", old, 0); !errors.Is(err, ErrAnchorExpired) {
		t.Fatalf("旧锚点应失效：%v", err)
	}
	// 超过跟踪期没列过的目录不再跟踪（根目录除外）
	mu.Lock()
	now = now.Add(3 * time.Hour)
	mu.Unlock()
	if _, err := svc.Maintain(ctx); err != nil {
		t.Fatal(err)
	}
	roots, _ := svc.Roots(ctx)
	if len(roots) != 1 || roots[0].TrackedDirs != 1 {
		t.Fatalf("过期目录应不再跟踪：%+v", roots)
	}
}

func TestConditionalWrite(t *testing.T) {
	f := newFx(t, true)
	f.env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Put(t, "/s1/a.txt", "v1")
	l := f.list("/s1", "/s1")
	a := l.Items[0]

	// 新建：目标已存在时冲突
	var ce *ConflictError
	if _, err := f.svc.Write(f.ctx, "/s1", "/s1/a.txt", strings.NewReader("x"), WriteOptions{Size: 1, IfAbsent: true}); !errors.As(err, &ce) || ce.Current == nil {
		t.Fatalf("应冲突：%v", err)
	}
	it, err := f.svc.Write(f.ctx, "/s1", "/s1/b.txt", strings.NewReader("bb"), WriteOptions{Size: 2, IfAbsent: true})
	if err != nil || it.Size != 2 || it.ParentID != RootID {
		t.Fatalf("新建不对：%+v %v", it, err)
	}
	// 基于正确版本修改
	time.Sleep(2 * time.Millisecond)
	it, err = f.svc.Write(f.ctx, "/s1", "/s1/a.txt", strings.NewReader("v2-local"), WriteOptions{Size: 8, IfVersion: a.ContentVersion})
	if err != nil || it.ID != a.ID || it.ContentVersion == a.ContentVersion {
		t.Fatalf("修改不对：%+v %v", it, err)
	}
	// 用旧版本再改：云端已变 → 冲突并给出当前条目
	_, err = f.svc.Write(f.ctx, "/s1", "/s1/a.txt", strings.NewReader("stale"), WriteOptions{Size: 5, IfVersion: a.ContentVersion})
	if !errors.As(err, &ce) || ce.Current == nil || ce.Current.ContentVersion != it.ContentVersion {
		t.Fatalf("旧版本应冲突：%v", err)
	}
	if got := f.env.Get(t, "/s1/a.txt"); got != "v2-local" {
		t.Fatalf("冲突时不该写入：%q", got)
	}
	// 云端已删除 → 冲突（Current 为 nil）
	if err := f.env.Engine.Delete(f.ctx, enginetest.Owner, "/s1/b.txt", false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Write(f.ctx, "/s1", "/s1/b.txt", strings.NewReader("x"), WriteOptions{Size: 1, IfVersion: "cdeadbeef"}); !errors.As(err, &ce) || ce.Current != nil {
		t.Fatalf("已删除应冲突：%v", err)
	}
	if _, err := f.svc.Write(f.ctx, "/s1", "/s1", strings.NewReader("x"), WriteOptions{Size: 1}); !errors.Is(err, vfs.ErrIsDir) {
		t.Fatalf("不能写根：%v", err)
	}
}

// TestDriverIDMove 驱动给出 ID 时，移动后标识不变，客户端只看到一次「更新」（父目录变了），不会被删除。
func TestDriverIDMove(t *testing.T) {
	f := newFx(t, true)
	f.env.Add(t, "n1", "fpidtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	f.env.Put(t, "/n1/a/x.txt", "x")
	f.env.Put(t, "/n1/b/keep.txt", "k")
	f.list("/n1", "/n1")
	la := f.list("/n1", "/n1/a")
	f.list("/n1", "/n1/b")
	x := la.Items[0]
	if !strings.HasPrefix(x.ID, "i") || x.DriverID == "" {
		t.Fatalf("应按驱动 ID 标识：%+v", x)
	}
	anchor := f.changes("/n1", "").Anchor
	if _, _, err := f.env.Engine.Move(f.ctx, enginetest.Owner, "/n1/a/x.txt", "/n1/b/x.txt", engine.ConflictError); err != nil {
		t.Fatal(err)
	}
	c := f.changes("/n1", anchor)
	if len(c.Changes) != 1 || c.Changes[0].Type != "update" || c.Changes[0].Item.ID != x.ID || c.Changes[0].Item.Path != "/n1/b/x.txt" {
		t.Fatalf("移动的变更不对：%s", summary(c.Changes))
	}
	bdir, err := f.svc.Item(f.ctx, "/n1", "/n1/b", "")
	if err != nil || c.Changes[0].Item.ParentID != bdir.ID {
		t.Fatalf("移动后的父标识不对：%+v %+v %v", c.Changes[0].Item, bdir, err)
	}
	// 之后再比对旧目录，也不会补一条删除
	if _, err := f.svc.RescanAll(f.ctx); err != nil {
		t.Fatal(err)
	}
	if c2 := f.changes("/n1", c.Anchor); len(c2.Changes) != 0 {
		t.Fatalf("不该再有变更：%s", summary(c2.Changes))
	}
}
