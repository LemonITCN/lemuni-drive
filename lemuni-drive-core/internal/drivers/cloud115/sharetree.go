package cloud115

// 分享会话的公共部分：分享内路径 ↔ 条目 ID 的映射（同目录重名加「 (2)」）与转存前的准备（目标目录、冲突策略）。
// 115、123 云盘、天翼云盘三个驱动各有一份（互不依赖，docs/drivers.md §5）。

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// shareTree 记录本会话列出过的条目。并发安全。
type shareTree struct {
	mu   sync.Mutex
	dirs map[string]string            // 目录的分享内路径 → 目录 ID（根为 "/"）
	ids  map[string]map[string]string // 目录路径 → 条目 ID → 分享内路径
	used map[string]map[string]bool   // 目录路径 → 已用掉的名字
	ents map[string]vfs.ShareEntry    // 条目 ID → 条目（转存时核对条目来自本会话）
}

func newShareTree(rootID string) shareTree {
	return shareTree{dirs: map[string]string{"/": rootID}, ids: map[string]map[string]string{},
		used: map[string]map[string]bool{}, ents: map[string]vfs.ShareEntry{}}
}

// cleanShareName 把分享里的名字变成合法的路径段（去控制字符，/ 换成 _）。名字是外部数据。
func cleanShareName(n string) string {
	n = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\':
			return '_'
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, n)
	n = strings.TrimSpace(n)
	if n == "" || n == "." || n == ".." {
		n = "_"
	}
	return n
}

// dirID 返回分享内目录路径对应的 ID。
func (t *shareTree) dirID(dir string) (string, string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = "/"
	}
	if len(dir) > 1 {
		dir = strings.TrimRight(dir, "/")
	}
	if !strings.HasPrefix(dir, "/") {
		dir = "/" + dir
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	id, ok := t.dirs[dir]
	if !ok {
		return dir, "", vfs.Errorf("share", dir, vfs.ErrNotExist, "分享里没有这个目录（请先列出它的上级目录）")
	}
	return dir, id, nil
}

// add 给条目分配分享内路径（同一条目重复列出时路径不变），返回补全了 Path 的条目。
func (t *shareTree) add(dir string, e vfs.ShareEntry) vfs.ShareEntry {
	e.Name = cleanShareName(e.Name)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ids[dir] == nil {
		t.ids[dir], t.used[dir] = map[string]string{}, map[string]bool{}
	}
	p, ok := t.ids[dir][e.ID]
	if !ok {
		n := e.Name
		for i := 2; t.used[dir][n]; i++ {
			n = e.Name + " (" + strconv.Itoa(i) + ")"
		}
		t.used[dir][n] = true
		p = vfs.Join(dir, n)
		t.ids[dir][e.ID] = p
	}
	e.Path = p
	if e.IsDir {
		t.dirs[p] = e.ID
	}
	t.ents[e.ID] = e
	return e
}

// entry 返回本会话列出过的条目。
func (t *shareTree) entry(id string) (vfs.ShareEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.ents[id]
	return e, ok
}

// savePlan 是转存前整理好的条目。
type savePlan struct {
	st        vfs.Storage
	dstDir    string
	dstID     string
	items     []vfs.ShareEntry // 要提交的条目（已去掉被选中目录下的重复条目与跳过的条目）
	conflicts int              // 目标目录里已有同名的条目数（rename 策略下由网盘处理）
	res       vfs.ShareSaveResult
}

// prepareSave 核对条目、解析目标目录、按冲突策略预检。nativeOverwrite 表示网盘自己支持覆盖。
func prepareSave(ctx context.Context, st vfs.Storage, tree *shareTree, opt vfs.ShareSaveOptions, nativeOverwrite bool) (*savePlan, error) {
	pl := &savePlan{st: st, dstDir: opt.DstDir}
	switch opt.Conflict {
	case "", "rename", "skip", "error":
	case "overwrite":
		if !nativeOverwrite {
			return pl, vfs.Errorf("share_save", opt.DstDir, vfs.ErrNotSupported, "%s转存不支持覆盖同名条目", name)
		}
	default:
		return pl, vfs.Errorf("share_save", opt.DstDir, vfs.ErrNotSupported, "不认识的冲突策略")
	}
	if len(opt.Entries) == 0 {
		return pl, vfs.Errorf("share_save", opt.DstDir, vfs.ErrInvalidPath, "没有要转存的条目")
	}
	// 条目必须是本会话列出过的；被选中目录下的条目随目录一起转存，不重复提交。
	var sel []vfs.ShareEntry
	seen := map[string]bool{}
	for _, e := range opt.Entries {
		got, ok := tree.entry(e.ID)
		if !ok || got.Path != e.Path {
			return pl, vfs.Errorf("share_save", e.Path, vfs.ErrNotExist, "条目不在这个分享里（请先列出它所在的目录）")
		}
		if !seen[got.ID] {
			seen[got.ID] = true
			sel = append(sel, got)
		}
	}
	for _, e := range sel {
		covered := false
		for _, d := range sel {
			if d.IsDir && d.ID != e.ID && vfs.IsUnder(e.Path, d.Path) {
				covered = true
				break
			}
		}
		if !covered {
			pl.items = append(pl.items, e)
		}
	}
	dst, err := st.Stat(ctx, opt.DstDir)
	if err != nil {
		return pl, err
	}
	if !dst.IsDir {
		return pl, vfs.Wrap("share_save", opt.DstDir, vfs.ErrNotDir, nil)
	}
	if dst.ID == "" {
		return pl, vfs.Errorf("share_save", opt.DstDir, vfs.ErrUnavailable, "拿不到目标目录的 ID")
	}
	pl.dstID = dst.ID
	// 目标目录里已有的名字
	exist := map[string]bool{}
	cursor := ""
	for i := 0; i < 10000; i++ {
		pg, err := st.List(ctx, opt.DstDir, vfs.ListOptions{Cursor: cursor, Refresh: cursor == ""})
		if err != nil {
			return pl, err
		}
		for _, e := range pg.Entries {
			exist[e.Name] = true
		}
		if pg.Next == "" || pg.Next == cursor {
			break
		}
		cursor = pg.Next
	}
	kept := pl.items[:0]
	for _, e := range pl.items {
		if !exist[e.Name] {
			kept = append(kept, e)
			continue
		}
		switch opt.Conflict {
		case "error":
			return pl, vfs.Errorf("share_save", vfs.Join(opt.DstDir, e.Name), vfs.ErrExist, "目标目录里已有同名条目")
		case "skip":
			pl.res.Skipped = append(pl.res.Skipped, e.Path)
			continue
		}
		pl.conflicts++
		kept = append(kept, e)
	}
	pl.items = kept
	return pl, nil
}

// finish 让目标目录的列表缓存失效（与 Put / Mkdir 相同，下次列出时重新读取）。
func (pl *savePlan) finish(ctx context.Context) {
	_, _ = pl.st.List(context.WithoutCancel(ctx), pl.dstDir, vfs.ListOptions{Refresh: true, Limit: 1})
}
