package netdisk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Storage 把 Backend 包装成 vfs.Storage（不含 Copier；后端支持复制时 New 返回 *CopyStorage）。
type Storage struct {
	b     Backend
	o     Options
	cache *pathCache
	locks keyedMutex

	linkMu sync.Mutex
	links  map[string]DownloadLink
}

// CopyStorage 是后端支持服务端复制时的 Storage（多实现 vfs.Copier）。
type CopyStorage struct{ *Storage }

var (
	_ vfs.Storage  = (*Storage)(nil)
	_ vfs.Mover    = (*Storage)(nil)
	_ vfs.Linker   = (*Storage)(nil)
	_ vfs.Quotaer  = (*Storage)(nil)
	_ vfs.Searcher = (*Storage)(nil)
	_ vfs.Trasher  = (*Storage)(nil)
	_ vfs.Sharer   = (*Storage)(nil)
	_ vfs.Hasher   = (*Storage)(nil)
	_ vfs.Tester   = (*Storage)(nil)
	_ vfs.Copier   = (*CopyStorage)(nil)
)

// New 创建存储实例。后端实现 CopyBackend 时返回 *CopyStorage，否则返回 *Storage。
func New(b Backend, o Options) vfs.Storage {
	s := newStorage(b, o)
	if _, ok := b.(CopyBackend); ok {
		return &CopyStorage{s}
	}
	return s
}

func newStorage(b Backend, o Options) *Storage {
	if o.ListLimit <= 0 {
		o.ListLimit = 100
	}
	if o.Name == "" {
		o.Name = "网盘"
	}
	return &Storage{b: b, o: o, cache: newPathCache(o.CacheTTL), links: map[string]DownloadLink{}}
}

// Backend 返回后端（测试用）。
func (s *Storage) Backend() Backend { return s.b }

func (s *Storage) warn(msg string, args ...any) {
	if s.o.Log != nil {
		s.o.Log.Warn(msg, args...)
	}
}

// ---------- 寻址 ----------

func (s *Storage) root() Item { return Item{ID: s.b.RootID(), IsDir: true} }

// resolve 把路径解析成条目（优先用缓存）。
func (s *Storage) resolve(ctx context.Context, p string) (Item, error) {
	if p == "/" {
		return s.root(), nil
	}
	if it, ok := s.cache.get(p); ok {
		return it, nil
	}
	parent, err := s.resolve(ctx, vfs.Dir(p))
	if err != nil {
		if errors.Is(err, vfs.ErrNotExist) {
			return Item{}, vfs.Wrap("stat", p, vfs.ErrNotExist, nil)
		}
		return Item{}, err
	}
	if !parent.IsDir {
		return Item{}, vfs.Errorf("stat", p, vfs.ErrNotExist, "上级路径不是目录")
	}
	return s.findChild(ctx, vfs.Dir(p), parent.ID, vfs.Base(p))
}

// resolveFresh 与 resolve 相同，但缓存命中且后端能按 ID 查询时再确认一次（防止别的客户端改名 / 删除）。
func (s *Storage) resolveFresh(ctx context.Context, p string) (Item, error) {
	if p == "/" {
		return s.root(), nil
	}
	g, canGet := s.b.(Getter)
	if it, ok := s.cache.get(p); ok && canGet {
		cur, err := g.Get(ctx, it.ID)
		if err == nil && cur.Name == vfs.Base(p) && (it.ParentID == "" || cur.ParentID == "" || cur.ParentID == it.ParentID) {
			if cur.ParentID == "" {
				cur.ParentID = it.ParentID
			}
			// 按 ID 查询的接口字段往往比列表少（如缩略图地址）：保留列表里有、查询结果里没有的私有寻址信息
			for k, v := range it.Aux {
				if _, ok := cur.Aux[k]; !ok {
					if cur.Aux == nil {
						cur.Aux = map[string]string{}
					}
					cur.Aux[k] = v
				}
			}
			s.cache.put(p, cur)
			return cur, nil
		}
		if err != nil && !errors.Is(err, vfs.ErrNotExist) {
			return Item{}, Relabel(err, "stat", p)
		}
		s.cache.invalidate(p)
	}
	return s.resolve(ctx, p)
}

// findChild 在父目录里找名为 name 的子项，并把列到的子项都放进缓存。
func (s *Storage) findChild(ctx context.Context, dir, parentID, name string) (Item, error) {
	cursor := ""
	for i := 0; i < 100000; i++ {
		items, next, err := s.listPage(ctx, dir, parentID, cursor, s.o.ListLimit)
		if err != nil {
			return Item{}, err
		}
		for _, it := range items {
			if it.Name == name {
				return it, nil
			}
		}
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	return Item{}, vfs.Wrap("stat", vfs.Join(dir, name), vfs.ErrNotExist, nil)
}

// listPage 列一页并缓存子项（名字不能映射成合法路径的条目跳过）。
func (s *Storage) listPage(ctx context.Context, dir, parentID, cursor string, limit int) ([]Item, string, error) {
	items, next, err := s.b.List(ctx, parentID, cursor, limit)
	if err != nil {
		if errors.Is(err, vfs.ErrNotExist) {
			s.cache.invalidate(dir)
		}
		return nil, "", Relabel(err, "list", dir)
	}
	out := items[:0]
	for _, it := range items {
		if vfs.ValidName(it.Name) != nil {
			continue
		}
		if it.ParentID == "" {
			it.ParentID = parentID
		}
		s.cache.put(vfs.Join(dir, it.Name), it)
		out = append(out, it)
	}
	return out, next, nil
}

// scan 直接列目录 dirID（不缓存），返回第一个满足 match 的条目。
func (s *Storage) scan(ctx context.Context, dirID string, match func(Item) bool) (Item, error) {
	cursor := ""
	for i := 0; i < 100000; i++ {
		items, next, err := s.b.List(ctx, dirID, cursor, s.o.ListLimit)
		if err != nil {
			return Item{}, err
		}
		for _, it := range items {
			if match(it) {
				if it.ParentID == "" {
					it.ParentID = dirID
				}
				return it, nil
			}
		}
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	return Item{}, vfs.Wrap("stat", "", vfs.ErrNotExist, nil)
}

func toEntry(p string, it Item) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: it.IsDir, ID: it.ID, ModTime: it.ModTime, MIME: it.MIME}
	if !it.IsDir {
		e.Size = it.Size
		if len(it.Hashes) > 0 {
			e.Hashes = map[string]string{}
			for k, v := range it.Hashes {
				if v != "" {
					e.Hashes[k] = strings.ToLower(v)
				}
			}
		}
	}
	if len(it.Extra) > 0 {
		e.Extra = it.Extra
	}
	return e
}

// ---------- Storage ----------

func (s *Storage) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	var (
		it  Item
		err error
	)
	if opt.Refresh {
		it, err = s.resolveFresh(ctx, dir)
	} else {
		it, err = s.resolve(ctx, dir)
	}
	if err != nil {
		return vfs.ListPage{}, relabelNotExist(err, "list", dir)
	}
	if !it.IsDir {
		return vfs.ListPage{}, vfs.Wrap("list", dir, vfs.ErrNotDir, nil)
	}
	limit := opt.Limit
	if limit <= 0 || limit > s.o.ListLimit {
		limit = s.o.ListLimit
	}
	if opt.Refresh && opt.Cursor == "" {
		s.cache.invalidateChildrenOf(dir)
	}
	items, next, err := s.listPage(ctx, dir, it.ID, opt.Cursor, limit)
	if err != nil {
		return vfs.ListPage{}, err
	}
	pg := vfs.ListPage{Next: next, Entries: make([]vfs.Entry, 0, len(items))}
	for _, c := range items {
		pg.Entries = append(pg.Entries, toEntry(vfs.Join(dir, c.Name), c))
	}
	return pg, nil
}

func (s *Storage) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{Path: "/", IsDir: true, ID: s.b.RootID()}, nil
	}
	it, err := s.resolveFresh(ctx, p)
	if err != nil {
		return vfs.Entry{}, relabelNotExist(err, "stat", p)
	}
	return toEntry(p, it), nil
}

// relabelNotExist 把解析路径时产生的 ErrNotExist 改成调用方的操作名与路径。
func relabelNotExist(err error, op, p string) error {
	var ve *vfs.Error
	if errors.As(err, &ve) && ve.Kind == vfs.ErrNotExist {
		return &vfs.Error{Op: op, Path: p, Kind: ve.Kind, Message: ve.Message, Err: ve.Err}
	}
	return Relabel(err, op, p)
}

func (s *Storage) Mkdir(ctx context.Context, p string) error {
	_, err := s.mkdirAll(ctx, p)
	return err
}

func (s *Storage) mkdirAll(ctx context.Context, p string) (Item, error) {
	if p == "/" {
		return s.root(), nil
	}
	if it, ok := s.cache.get(p); ok {
		if !it.IsDir {
			return Item{}, vfs.Errorf("mkdir", p, vfs.ErrExist, "同名文件已存在")
		}
		return it, nil
	}
	parent, err := s.mkdirAll(ctx, vfs.Dir(p))
	if err != nil {
		return Item{}, err
	}
	unlock := s.locks.lock(p)
	defer unlock()
	if it, ok := s.cache.get(p); ok {
		if !it.IsDir {
			return Item{}, vfs.Errorf("mkdir", p, vfs.ErrExist, "同名文件已存在")
		}
		return it, nil
	}
	for attempt := 0; ; attempt++ {
		it, err := s.findChild(ctx, vfs.Dir(p), parent.ID, vfs.Base(p))
		if err == nil {
			if !it.IsDir {
				return Item{}, vfs.Errorf("mkdir", p, vfs.ErrExist, "同名文件已存在")
			}
			return it, nil
		}
		if !errors.Is(err, vfs.ErrNotExist) {
			return Item{}, err
		}
		nd, err := s.b.Mkdir(ctx, parent.ID, vfs.Base(p))
		if err != nil {
			// 别的客户端刚好建了同名条目：重新查一次
			if errors.Is(err, vfs.ErrExist) && attempt == 0 {
				continue
			}
			return Item{}, Relabel(err, "mkdir", p)
		}
		nd.IsDir = true
		if nd.Name == "" {
			nd.Name = vfs.Base(p)
		}
		if nd.ParentID == "" {
			nd.ParentID = parent.ID
		}
		if nd.ModTime.IsZero() {
			nd.ModTime = time.Now()
		}
		if nd.Name != vfs.Base(p) {
			// 网盘自动改了名（同名冲突时加了后缀）：删掉这个多出来的目录，按已存在处理
			_ = s.b.Delete(context.WithoutCancel(ctx), nd)
			if attempt == 0 {
				continue
			}
			return Item{}, vfs.Errorf("mkdir", p, vfs.ErrConflict, "%s：目录名冲突", s.o.Name)
		}
		s.cache.put(p, nd)
		return nd, nil
	}
}

func (s *Storage) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrIsDir, nil)
	}
	// 先完整暂存：读源失败、取消、长度不符都在碰网盘之前发现，网盘上不会留下半个文件。
	sp, err := spool(ctx, s.o.SpoolDir, r, opt.Size)
	if err != nil {
		return vfs.Entry{}, Relabel(err, "put", p)
	}
	defer sp.close()
	parent, err := s.mkdirAll(ctx, vfs.Dir(p))
	if err != nil {
		return vfs.Entry{}, err
	}
	unlock := s.locks.lock(p)
	defer unlock()
	name := vfs.Base(p)
	old, err := s.resolveFresh(ctx, p)
	exists := err == nil
	if err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return vfs.Entry{}, Relabel(err, "put", p)
	}
	if exists {
		if old.IsDir {
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrExist, "同名目录已存在")
		}
		if !opt.Overwrite {
			return vfs.Entry{}, vfs.Wrap("put", p, vfs.ErrExist, nil)
		}
	}
	upName := name
	if exists {
		// 覆盖：先以临时名上传，成功后删除旧文件再改名，上传失败时旧文件不受影响。
		upName = ".lemuni-" + RandHex(6) + ".tmp"
	}
	mod := opt.ModTime
	u := &Upload{ParentID: parent.ID, Name: upName, Size: sp.size, File: sp.f, MD5: sp.md5, SHA1: sp.sha1,
		MIME: opt.MIME, ModTime: mod, Progress: opt.Progress}
	it, err := s.b.Upload(ctx, u)
	if err != nil {
		s.cache.invalidateChildrenOf(vfs.Dir(p))
		return vfs.Entry{}, Relabel(err, "put", p)
	}
	if it.Name == "" {
		it.Name = upName
	}
	if it.ParentID == "" {
		it.ParentID = parent.ID
	}
	it.IsDir = false
	it.Size = sp.size
	if it.ModTime.IsZero() {
		it.ModTime = time.Now()
	}
	if it.Hashes == nil {
		it.Hashes = map[string]string{}
	}
	it.Hashes[vfs.HashMD5] = sp.md5
	it.Hashes[vfs.HashSHA1] = sp.sha1
	if it.Name != upName {
		// 网盘自动改了名（并发写入同名文件）：删掉多出来的这份，报冲突
		_ = s.b.Delete(context.WithoutCancel(ctx), it)
		s.cache.invalidateChildrenOf(vfs.Dir(p))
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrConflict, "%s：同名文件被同时写入，请重试", s.o.Name)
	}
	if exists {
		if err := s.b.Delete(ctx, old); err != nil && !errors.Is(err, vfs.ErrNotExist) {
			_ = s.b.Delete(context.WithoutCancel(ctx), it)
			return vfs.Entry{}, Relabel(err, "put", p)
		}
		s.dropLink(old.ID)
		s.cache.invalidate(p)
		if err := s.b.Rename(ctx, it, name); err != nil {
			s.cache.invalidateChildrenOf(vfs.Dir(p))
			return vfs.Entry{}, vfs.Errorf("put", p, vfs.KindOf(err), "%s：新内容已上传为 %s，但改回原名失败：%s",
				s.o.Name, upName, errText(err))
		}
		it.Name = name
	}
	if opt.Progress != nil {
		opt.Progress(sp.size)
	}
	s.cache.put(p, it)
	return toEntry(p, it), nil
}

func errText(err error) string {
	var ve *vfs.Error
	if errors.As(err, &ve) && ve.Message != "" {
		return ve.Message
	}
	return err.Error()
}

func (s *Storage) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除根目录")
	}
	it, err := s.resolveFresh(ctx, p)
	if err != nil {
		return relabelNotExist(err, "remove", p)
	}
	err = s.b.Delete(ctx, it)
	s.cache.invalidate(p)
	s.dropLink(it.ID)
	return Relabel(err, "remove", p)
}

func (s *Storage) Close() error { return nil }

// ---------- 移动 / 复制 ----------

// prepareDst 检查并准备目标：建好父目录；目标已存在时按 overwrite 处理（只允许文件覆盖文件）。
func (s *Storage) prepareDst(ctx context.Context, op, src, dst string, srcIt Item, overwrite bool) (Item, error) {
	if src == "/" || dst == "/" {
		return Item{}, vfs.Errorf(op, src, vfs.ErrPermission, "不能移动或复制根目录")
	}
	if vfs.IsUnder(dst, src) {
		return Item{}, vfs.Errorf(op, dst, vfs.ErrInvalidPath, "不能移动或复制到自身之下")
	}
	parent, err := s.mkdirAll(ctx, vfs.Dir(dst))
	if err != nil {
		return Item{}, err
	}
	ex, err := s.resolveFresh(ctx, dst)
	if err == nil {
		if !overwrite {
			return Item{}, vfs.Wrap(op, dst, vfs.ErrExist, nil)
		}
		if ex.IsDir || srcIt.IsDir {
			return Item{}, vfs.Errorf(op, dst, vfs.ErrExist, "目标已存在且是目录，不能覆盖")
		}
		if err := s.b.Delete(ctx, ex); err != nil && !errors.Is(err, vfs.ErrNotExist) {
			return Item{}, Relabel(err, op, dst)
		}
		s.cache.invalidate(dst)
		s.dropLink(ex.ID)
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return Item{}, err
	}
	return parent, nil
}

// parentOf 返回条目所在目录的 ID。
func (s *Storage) parentOf(ctx context.Context, p string, it Item) (string, error) {
	if it.ParentID != "" {
		return it.ParentID, nil
	}
	pi, err := s.resolve(ctx, vfs.Dir(p))
	if err != nil {
		return "", err
	}
	return pi.ID, nil
}

func (s *Storage) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	if src == dst {
		return s.Stat(ctx, src)
	}
	sit, err := s.resolveFresh(ctx, src)
	if err != nil {
		return vfs.Entry{}, relabelNotExist(err, "move", src)
	}
	unlock := s.locks.lock(dst)
	defer unlock()
	parent, err := s.prepareDst(ctx, "move", src, dst, sit, overwrite)
	if err != nil {
		return vfs.Entry{}, err
	}
	srcParent, err := s.parentOf(ctx, src, sit)
	if err != nil {
		return vfs.Entry{}, err
	}
	name := vfs.Base(dst)
	s.dropLink(sit.ID)
	switch {
	case srcParent == parent.ID:
		err = s.b.Rename(ctx, sit, name)
	case name == sit.Name:
		err = s.b.Move(ctx, sit, parent.ID)
	default:
		// 既换目录又改名：源目录里没有目标名时先改名再移动，否则先移动再改名（两步都不会撞名）。
		if _, e := s.resolveFresh(ctx, vfs.Join(vfs.Dir(src), name)); errors.Is(e, vfs.ErrNotExist) {
			if err = s.b.Rename(ctx, sit, name); err == nil {
				renamed := sit
				renamed.Name = name
				if err = s.b.Move(ctx, renamed, parent.ID); err != nil {
					_ = s.b.Rename(context.WithoutCancel(ctx), renamed, sit.Name)
				}
			}
		} else {
			if err = s.b.Move(ctx, sit, parent.ID); err == nil {
				moved := sit
				moved.ParentID = parent.ID
				if err = s.b.Rename(ctx, moved, name); err != nil {
					_ = s.b.Move(context.WithoutCancel(ctx), moved, srcParent)
				}
			}
		}
	}
	s.cache.invalidate(src)
	s.cache.invalidateChildrenOf(vfs.Dir(src))
	if err != nil {
		s.cache.invalidateChildrenOf(vfs.Dir(dst))
		return vfs.Entry{}, Relabel(err, "move", src)
	}
	it := sit
	it.Name, it.ParentID = name, parent.ID
	s.cache.invalidate(dst)
	s.cache.put(dst, it)
	return toEntry(dst, it), nil
}

// locate 找到刚复制出来的条目：有 ID 且能按 ID 查询时直接查，否则在目录里按名字找。
func (s *Storage) locate(ctx context.Context, newID, dirID, name string) (Item, error) {
	if newID != "" {
		if g, ok := s.b.(Getter); ok {
			it, err := g.Get(ctx, newID)
			if err == nil {
				if it.ParentID == "" {
					it.ParentID = dirID
				}
				return it, nil
			}
		}
		if it, err := s.scan(ctx, dirID, func(it Item) bool { return it.ID == newID }); err == nil {
			return it, nil
		}
	}
	return s.scan(ctx, dirID, func(it Item) bool { return it.Name == name })
}

func (s *CopyStorage) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	cb := s.b.(CopyBackend)
	if src == dst {
		return vfs.Entry{}, vfs.Wrap("copy", dst, vfs.ErrExist, nil)
	}
	sit, err := s.resolveFresh(ctx, src)
	if err != nil {
		return vfs.Entry{}, relabelNotExist(err, "copy", src)
	}
	unlock := s.locks.lock(dst)
	defer unlock()
	parent, err := s.prepareDst(ctx, "copy", src, dst, sit, overwrite)
	if err != nil {
		return vfs.Entry{}, err
	}
	srcParent, err := s.parentOf(ctx, src, sit)
	if err != nil {
		return vfs.Entry{}, err
	}
	name := vfs.Base(dst)
	var it Item
	if name == sit.Name && srcParent != parent.ID {
		// 复制不是幂等的（重试会多出一份），后端只在请求被拒绝时重试。
		newID, err := cb.Copy(ctx, sit, parent.ID)
		if err != nil {
			s.cache.invalidateChildrenOf(vfs.Dir(dst))
			return vfs.Entry{}, Relabel(err, "copy", src)
		}
		if it, err = s.locate(ctx, newID, parent.ID, name); err != nil {
			return vfs.Entry{}, vfs.Errorf("copy", dst, vfs.ErrUnavailable, "%s：复制已提交，但没有找到新条目", s.o.Name)
		}
	} else {
		// 目标名与源名不同（或同一目录内复制）：先复制进目标目录下的临时目录，在里面改名，再移出来。
		tmp, err := s.b.Mkdir(ctx, parent.ID, ".lemuni-copy-"+RandHex(6))
		if err != nil {
			return vfs.Entry{}, Relabel(err, "copy", dst)
		}
		defer func() { _ = s.b.Delete(context.WithoutCancel(ctx), tmp) }()
		newID, err := cb.Copy(ctx, sit, tmp.ID)
		if err != nil {
			return vfs.Entry{}, Relabel(err, "copy", src)
		}
		if it, err = s.locate(ctx, newID, tmp.ID, sit.Name); err != nil {
			return vfs.Entry{}, vfs.Errorf("copy", dst, vfs.ErrUnavailable, "%s：复制已提交，但没有找到新条目", s.o.Name)
		}
		if it.Name != name {
			if err := s.b.Rename(ctx, it, name); err != nil {
				return vfs.Entry{}, Relabel(err, "copy", dst)
			}
			it.Name = name
		}
		it.ParentID = tmp.ID
		if err := s.b.Move(ctx, it, parent.ID); err != nil {
			return vfs.Entry{}, Relabel(err, "copy", dst)
		}
	}
	it.Name, it.ParentID = name, parent.ID
	s.cache.invalidate(dst)
	s.cache.put(dst, it)
	return toEntry(dst, it), nil
}

// ---------- 读取 ----------

func (s *Storage) dropLink(id string) {
	s.linkMu.Lock()
	delete(s.links, id)
	s.linkMu.Unlock()
}

func (s *Storage) link(ctx context.Context, p string, it Item, fresh bool) (DownloadLink, error) {
	if !fresh {
		s.linkMu.Lock()
		l, ok := s.links[it.ID]
		s.linkMu.Unlock()
		if ok && time.Until(l.Expires) > time.Minute {
			return l, nil
		}
	}
	l, err := s.b.DownloadURL(ctx, it)
	if err != nil {
		return DownloadLink{}, Relabel(err, "open", p)
	}
	if l.URL == "" {
		return DownloadLink{}, vfs.Errorf("open", p, vfs.ErrUnavailable, "%s没有返回下载地址", s.o.Name)
	}
	if l.Expires.IsZero() {
		l.Expires = time.Now().Add(3 * time.Minute)
	}
	s.linkMu.Lock()
	s.links[it.ID] = l
	s.linkMu.Unlock()
	return l, nil
}

func (s *Storage) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	it, err := s.resolveFresh(ctx, p)
	if err != nil {
		return nil, relabelNotExist(err, "open", p)
	}
	if it.IsDir {
		return nil, vfs.Wrap("open", p, vfs.ErrIsDir, nil)
	}
	off := opt.Offset
	if off < 0 {
		off = 0
	}
	want := it.Size - off
	if opt.Length >= 0 && opt.Length < want {
		want = opt.Length
	}
	if want <= 0 {
		return io.NopCloser(strings.NewReader("")), nil
	}
	hc := s.o.HTTPClient
	if hc == nil {
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	expired := 0
	for attempt := 0; ; attempt++ {
		l, err := s.link(ctx, p, it, expired > 0)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.URL, nil)
		if err != nil {
			return nil, vfs.Errorf("open", p, vfs.ErrUnavailable, "%s返回的下载地址不正确", s.o.Name)
		}
		for k, vs := range l.Header {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+want-1))
		resp, err := hc.Do(req)
		if err != nil {
			if attempt < MaxAttempts-1 && ctx.Err() == nil && Backoff(ctx, attempt, 0) == nil {
				continue
			}
			return nil, NetErr("open", p, err)
		}
		switch {
		case resp.StatusCode == http.StatusPartialContent:
			return &exactReader{rc: resp.Body, left: want, p: p}, nil
		case resp.StatusCode == http.StatusOK:
			// 服务端忽略了 Range：跳过前 off 字节。
			if off > 0 {
				if _, err := io.CopyN(io.Discard, resp.Body, off); err != nil {
					resp.Body.Close()
					return nil, NetErr("open", p, err)
				}
			}
			return &exactReader{rc: resp.Body, left: want, p: p}, nil
		case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusUnauthorized:
			// 下载地址过期：换一个再试。
			resp.Body.Close()
			s.dropLink(it.ID)
			if expired < 2 {
				expired++
				continue
			}
			return nil, vfs.Errorf("open", p, vfs.ErrPermission, "%s拒绝了下载（HTTP %d）", s.o.Name, resp.StatusCode)
		case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
			resp.Body.Close()
			return io.NopCloser(strings.NewReader("")), nil
		case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
			ra := RetryAfter(resp.Header)
			resp.Body.Close()
			if attempt < MaxAttempts-1 && Backoff(ctx, attempt, ra) == nil {
				continue
			}
			if resp.StatusCode == http.StatusTooManyRequests {
				return nil, &vfs.Error{Op: "open", Path: p, Kind: vfs.ErrRateLimited, Message: s.o.Name + "下载被限流", Retry: 10 * time.Second}
			}
			return nil, vfs.Errorf("open", p, vfs.ErrUnavailable, "%s下载失败（HTTP %d）", s.o.Name, resp.StatusCode)
		default:
			resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound {
				s.cache.invalidate(p)
				return nil, vfs.Wrap("open", p, vfs.ErrNotExist, nil)
			}
			return nil, vfs.Errorf("open", p, vfs.ErrUnavailable, "%s下载失败（HTTP %d）", s.o.Name, resp.StatusCode)
		}
	}
}

// exactReader 读满 left 字节；提前结束返回错误。
type exactReader struct {
	rc   io.ReadCloser
	left int64
	p    string
}

func (r *exactReader) Read(b []byte) (int, error) {
	if r.left <= 0 {
		return 0, io.EOF
	}
	if int64(len(b)) > r.left {
		b = b[:r.left]
	}
	n, err := r.rc.Read(b)
	r.left -= int64(n)
	if err == io.EOF {
		if r.left > 0 {
			return n, vfs.Errorf("open", r.p, vfs.ErrUnavailable, "下载数据不完整")
		}
		return n, io.EOF
	}
	if err != nil {
		return n, NetErr("open", r.p, err)
	}
	if r.left == 0 {
		return n, io.EOF
	}
	return n, nil
}

func (r *exactReader) Close() error { return r.rc.Close() }

// ---------- 可选接口 ----------

func (s *Storage) Link(ctx context.Context, p string, opt vfs.LinkOptions) (vfs.Link, error) {
	it, err := s.resolveFresh(ctx, p)
	if err != nil {
		return vfs.Link{}, relabelNotExist(err, "link", p)
	}
	if it.IsDir {
		return vfs.Link{}, vfs.Wrap("link", p, vfs.ErrIsDir, nil)
	}
	l, err := s.link(ctx, p, it, true)
	if err != nil {
		return vfs.Link{}, err
	}
	if !l.Shareable {
		return vfs.Link{}, vfs.Errorf("link", p, vfs.ErrNotSupported, "%s的下载地址需要带账号凭据，不提供直链", s.o.Name)
	}
	// 有效期由网盘决定（地址本身无法缩短或延长），按网盘给出的过期时间返回。
	return vfs.Link{URL: l.URL, Header: l.Header, Expires: l.Expires}, nil
}

func (s *Storage) Quota(ctx context.Context) (vfs.Quota, error) {
	qb, ok := s.b.(QuotaBackend)
	if !ok {
		return vfs.Quota{Total: -1, Used: -1, Free: -1, Trash: -1}, vfs.Errorf("quota", "", vfs.ErrNotSupported, "%s不提供容量信息", s.o.Name)
	}
	q, err := qb.Quota(ctx)
	if err != nil {
		return vfs.Quota{Total: -1, Used: -1, Free: -1, Trash: -1}, Relabel(err, "quota", "")
	}
	if q.Free < 0 && q.Total > 0 && q.Used >= 0 {
		q.Free = max(q.Total-q.Used, 0)
	}
	return q, nil
}

func (s *Storage) Hash(ctx context.Context, p string, algo string) (string, error) {
	e, err := s.Stat(ctx, p)
	if err != nil {
		return "", err
	}
	if e.IsDir {
		return "", vfs.Wrap("hash", p, vfs.ErrIsDir, nil)
	}
	if h := e.Hashes[algo]; h != "" {
		return h, nil
	}
	return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "%s没有给出该文件的 %s", s.o.Name, algo)
}

func (s *Storage) Test(ctx context.Context) error {
	if cb, ok := s.b.(CheckBackend); ok {
		if err := cb.Check(ctx); err != nil {
			return Relabel(err, "test", "/")
		}
	}
	_, err := s.List(ctx, "/", vfs.ListOptions{Limit: 1})
	return err
}

// ---------- 回收站 ----------

func (s *Storage) Trash(ctx context.Context, p string) (string, error) {
	tb, ok := s.b.(TrashBackend)
	if !ok {
		return "", vfs.Errorf("trash", p, vfs.ErrNotSupported, "%s不支持回收站", s.o.Name)
	}
	if p == "/" {
		return "", vfs.Errorf("trash", p, vfs.ErrPermission, "不能删除根目录")
	}
	it, err := s.resolveFresh(ctx, p)
	if err != nil {
		return "", relabelNotExist(err, "trash", p)
	}
	tid, err := tb.Trash(ctx, it)
	s.cache.invalidate(p)
	s.dropLink(it.ID)
	if err != nil {
		return "", Relabel(err, "trash", p)
	}
	return tid, nil
}

func (s *Storage) Restore(ctx context.Context, trashID string) error {
	tb, ok := s.b.(TrashBackend)
	if !ok {
		return vfs.Errorf("restore", "", vfs.ErrNotSupported, "%s不支持回收站", s.o.Name)
	}
	if trashID == "" || len(trashID) > 512 {
		return vfs.Errorf("restore", "", vfs.ErrInvalidPath, "回收站标识格式不正确")
	}
	err := tb.Restore(ctx, trashID)
	s.cache.invalidate("/")
	return Relabel(err, "restore", "")
}

func (s *Storage) Purge(ctx context.Context, trashID string) error {
	tb, ok := s.b.(TrashBackend)
	if !ok {
		return vfs.Errorf("purge", "", vfs.ErrNotSupported, "%s不支持回收站", s.o.Name)
	}
	if trashID == "" || len(trashID) > 512 {
		return vfs.Errorf("purge", "", vfs.ErrInvalidPath, "回收站标识格式不正确")
	}
	return Relabel(tb.Purge(ctx, trashID), "purge", "")
}

// ---------- 搜索 ----------

func (s *Storage) Search(ctx context.Context, q vfs.SearchQuery) (vfs.ListPage, error) {
	sb, ok := s.b.(SearchBackend)
	if !ok {
		return vfs.ListPage{}, vfs.Errorf("search", q.Dir, vfs.ErrNotSupported, "%s不支持搜索", s.o.Name)
	}
	dir := q.Dir
	if dir == "" {
		dir = "/"
	}
	if strings.TrimSpace(q.Name) == "" {
		return vfs.ListPage{}, vfs.Errorf("search", dir, vfs.ErrNotSupported, "搜索需要名称条件")
	}
	df, err := s.resolve(ctx, dir)
	if err != nil {
		return vfs.ListPage{}, relabelNotExist(err, "search", dir)
	}
	if !df.IsDir {
		return vfs.ListPage{}, vfs.Wrap("search", dir, vfs.ErrNotDir, nil)
	}
	limit := q.Limit
	if limit <= 0 || limit > s.o.ListLimit {
		limit = s.o.ListLimit
	}
	items, next, err := sb.Search(ctx, df.ID, q.Name, q.Cursor, limit)
	if err != nil {
		return vfs.ListPage{}, Relabel(err, "search", dir)
	}
	pg := vfs.ListPage{Next: next}
	for _, it := range items {
		if vfs.ValidName(it.Name) != nil {
			continue
		}
		p, err := s.pathOf(ctx, it)
		if err != nil {
			continue // 不在本存储根目录之下，或已被删除
		}
		if !vfs.IsUnder(p, dir) || p == dir {
			continue
		}
		if !q.Recursive && vfs.Dir(p) != dir {
			continue
		}
		s.cache.put(p, it)
		pg.Entries = append(pg.Entries, toEntry(p, it))
	}
	return pg, nil
}

// pathOf 由条目的 ParentID 向上推出路径；到不了存储根目录返回 ErrNotExist。
func (s *Storage) pathOf(ctx context.Context, it Item) (string, error) {
	root := s.b.RootID()
	if it.ID == root {
		return "/", nil
	}
	if p, ok := s.cache.pathOf(it.ID); ok {
		return p, nil
	}
	g, canGet := s.b.(Getter)
	if (it.ParentID == "" || it.Name == "") && canGet {
		cur, err := g.Get(ctx, it.ID)
		if err != nil {
			return "", err
		}
		it = cur
	}
	segs := []string{it.Name}
	cur := it.ParentID
	for depth := 0; depth < 64; depth++ {
		if cur == root {
			return vfs.CleanPath("/" + joinRev(segs))
		}
		if p, ok := s.cache.pathOf(cur); ok {
			return vfs.CleanPath(strings.TrimSuffix(p, "/") + "/" + joinRev(segs))
		}
		if cur == "" || !canGet {
			break
		}
		f, err := g.Get(ctx, cur)
		if err != nil || f.ParentID == cur || vfs.ValidName(f.Name) != nil {
			break
		}
		segs = append(segs, f.Name)
		cur = f.ParentID
	}
	return "", vfs.Wrap("search", "", vfs.ErrNotExist, nil)
}

func joinRev(segs []string) string {
	out := make([]string, 0, len(segs))
	for i := len(segs) - 1; i >= 0; i-- {
		out = append(out, segs[i])
	}
	return strings.Join(out, "/")
}

// ---------- 分享 ----------

func (s *Storage) sharePaths(ctx context.Context, sh ShareInfo) []string {
	var out []string
	for _, id := range sh.FileIDs {
		if p, err := s.pathOf(ctx, Item{ID: id}); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func (s *Storage) CreateShare(ctx context.Context, paths []string, opt vfs.ShareOptions) (vfs.Share, error) {
	sb, ok := s.b.(ShareBackend)
	if !ok {
		return vfs.Share{}, vfs.Errorf("share", "", vfs.ErrNotSupported, "%s不支持分享", s.o.Name)
	}
	if len(paths) == 0 {
		return vfs.Share{}, vfs.Errorf("share", "", vfs.ErrInvalidPath, "没有要分享的文件")
	}
	var items []Item
	for _, p := range paths {
		if p == "/" {
			return vfs.Share{}, vfs.Errorf("share", p, vfs.ErrPermission, "不能分享根目录")
		}
		it, err := s.resolveFresh(ctx, p)
		if err != nil {
			return vfs.Share{}, relabelNotExist(err, "share", p)
		}
		items = append(items, it)
	}
	sh, err := sb.CreateShare(ctx, items, opt)
	if err != nil {
		return vfs.Share{}, Relabel(err, "share", paths[0])
	}
	out := sh.Share
	out.Paths = append([]string(nil), paths...)
	return out, nil
}

func (s *Storage) ListShares(ctx context.Context) ([]vfs.Share, error) {
	sb, ok := s.b.(ShareBackend)
	if !ok {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "%s不支持分享", s.o.Name)
	}
	list, err := sb.ListShares(ctx)
	if err != nil {
		return nil, Relabel(err, "share", "")
	}
	var out []vfs.Share
	for _, sh := range list {
		ps := s.sharePaths(ctx, sh)
		if len(ps) == 0 && !(len(sh.FileIDs) == 0 && s.o.AccountRoot) {
			continue // 分享的条目不在本存储根目录之下（或已删除）
		}
		v := sh.Share
		v.Paths = ps
		out = append(out, v)
	}
	return out, nil
}

func (s *Storage) CancelShare(ctx context.Context, id string) error {
	sb, ok := s.b.(ShareBackend)
	if !ok {
		return vfs.Errorf("share", "", vfs.ErrNotSupported, "%s不支持分享", s.o.Name)
	}
	if id == "" || len(id) > 256 || strings.ContainsAny(id, "/\\\"?&#") {
		return vfs.Errorf("share", "", vfs.ErrInvalidPath, "分享 ID 格式不正确")
	}
	return Relabel(sb.CancelShare(ctx, id), "share", "")
}

// NativeTrash 见 vfs.NativeTrashChecker：网盘后端实现了回收站接口时才用网盘自带回收站。
func (s *Storage) NativeTrash(context.Context, string) bool {
	_, ok := s.b.(TrashBackend)
	return ok
}
