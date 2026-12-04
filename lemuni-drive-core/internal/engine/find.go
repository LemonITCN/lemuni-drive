package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// errStop 让遍历提前结束。
var errStop = errors.New("stop")

// walk 广度优先遍历 root 以下（不含 root 本身），每层按列表顺序。fn 返回 false 表示不进入该目录。
// 权限过滤与 List 相同；遍历的条目总数受 maxEntries 限制（超出时 truncated 为真）。
func (e *Engine) walk(ctx context.Context, a *access, root string, maxDepth, maxEntries int, fn func(ent Entry, depth int) (bool, error)) (truncated bool, err error) {
	type item struct {
		path  string
		depth int
	}
	queue := []item{{root, 0}}
	seen := 0
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		cursor := ""
		for {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			res, err := e.list(ctx, a, cur.path, vfs.ListOptions{Cursor: cursor, Limit: 1000})
			if err != nil {
				if cur.path == root {
					return false, err
				}
				// 子目录读不了（被删除、无权限、存储离线）时跳过，不让整个遍历失败
				break
			}
			for _, ent := range res.Items {
				seen++
				if seen > maxEntries {
					return true, nil
				}
				descend, err := fn(ent, cur.depth+1)
				if err != nil {
					if err == errStop {
						return false, nil
					}
					return false, err
				}
				if ent.IsDir && descend && cur.depth+1 < maxDepth {
					queue = append(queue, item{ent.Path, cur.depth + 1})
				}
			}
			if res.NextCursor == "" || res.NextCursor == cursor {
				break
			}
			cursor = res.NextCursor
		}
	}
	return false, nil
}

func clampTree(depth, limit int) (int, int) {
	switch {
	case depth <= 0:
		depth = MaxTreeDepth
	case depth > MaxTreeDepth*4:
		depth = MaxTreeDepth * 4
	}
	if limit <= 0 || limit > MaxTreeEntries {
		limit = MaxTreeEntries
	}
	return depth, limit
}

// Tree 实现 FS：返回 path 以下 depth 层内的全部条目（扁平列表，广度优先）。
func (e *Engine) Tree(ctx context.Context, p *Principal, path string, depth int, limit int) ([]Entry, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return nil, err
	}
	depth, limit = clampTree(depth, limit)
	out := []Entry{}
	_, err = e.walk(ctx, a, path, depth, limit, func(ent Entry, d int) (bool, error) {
		out = append(out, ent)
		return true, nil
	})
	return out, err
}

// matcher 是 find 的过滤条件。
type matcher struct {
	q     FindQuery
	glob  string
	re    *regexp.Regexp
	lower bool
}

func newMatcher(q FindQuery) (*matcher, error) {
	m := &matcher{q: q}
	if q.Name != "" {
		m.glob = strings.ToLower(q.Name)
		if _, err := path.Match(m.glob, ""); err != nil {
			return nil, vfs.Errorf("find", q.Name, vfs.ErrInvalidPath, "名称通配写法不正确")
		}
	}
	if q.Regex != "" {
		if len(q.Regex) > 1024 {
			return nil, vfs.Errorf("find", "", vfs.ErrInvalidPath, "正则表达式过长")
		}
		re, err := regexp.Compile(q.Regex)
		if err != nil {
			return nil, vfs.Errorf("find", "", vfs.ErrInvalidPath, "正则表达式不正确")
		}
		m.re = re
	}
	switch q.Type {
	case "", "file", "dir":
	default:
		return nil, vfs.Errorf("find", "", vfs.ErrInvalidPath, "type 只能是 file 或 dir")
	}
	return m, nil
}

func (m *matcher) match(ent Entry) bool {
	q := m.q
	if q.Type == "file" && ent.IsDir || q.Type == "dir" && !ent.IsDir {
		return false
	}
	if m.glob != "" {
		name := strings.ToLower(ent.Name)
		ok, _ := path.Match(m.glob, name)
		if !ok && !strings.ContainsAny(m.glob, "*?[") {
			ok = strings.Contains(name, m.glob)
		}
		if !ok {
			return false
		}
	}
	if m.re != nil && !m.re.MatchString(ent.Name) && !m.re.MatchString(ent.Path) {
		return false
	}
	if !ent.IsDir {
		if q.MinSize > 0 && ent.Size < q.MinSize {
			return false
		}
		if q.MaxSize > 0 && ent.Size > q.MaxSize {
			return false
		}
	} else if q.MinSize > 0 || q.MaxSize > 0 {
		return false
	}
	if q.ModifiedAfter != nil && (ent.ModTime.IsZero() || ent.ModTime.Before(*q.ModifiedAfter)) {
		return false
	}
	if q.ModifiedBefore != nil && (ent.ModTime.IsZero() || !ent.ModTime.Before(*q.ModifiedBefore)) {
		return false
	}
	return true
}

// literal 从通配里取出最长的一段字面量（给服务端「名称包含」搜索用）。
func literal(glob string) string {
	best := ""
	for _, part := range strings.FieldsFunc(glob, func(r rune) bool { return r == '*' || r == '?' || r == '[' || r == ']' }) {
		if len(part) > len(best) {
			best = part
		}
	}
	return best
}

// findCursor 是 find 的分页游标：跳过前 Skip 个匹配（服务端搜索时另带驱动游标）。
type findCursor struct {
	Skip   int    `json:"s,omitempty"`
	Server string `json:"c,omitempty"`
	Mode   string `json:"m,omitempty"` // walk / search
}

func encodeCursor(c findCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (findCursor, error) {
	var c findCursor
	if s == "" {
		return c, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Skip < 0 {
		return c, vfs.Errorf("find", "", vfs.ErrInvalidPath, "游标不正确")
	}
	return c, nil
}

// Find 实现 FS：路径在单个存储内、给了名称条件且驱动支持服务端搜索时走服务端搜索，引擎再按其余条件过滤；
// 否则遍历（深度与条目数受 spec §12.5 上限约束）。
func (e *Engine) Find(ctx context.Context, p *Principal, q FindQuery) (ListResult, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return ListResult{}, err
	}
	m, err := newMatcher(q)
	if err != nil {
		return ListResult{}, err
	}
	cur, err := decodeCursor(q.Cursor)
	if err != nil {
		return ListResult{}, err
	}
	limit := q.Limit
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	depth, maxEntries := clampTree(q.MaxDepth, 0)
	if q.Path == "" {
		q.Path = "/"
	}
	if cur.Mode != "walk" && q.Name != "" {
		res, ok, err := e.findServer(ctx, a, q, m, cur, limit, depth)
		if ok || err != nil {
			return res, err
		}
	}
	out := ListResult{Items: []Entry{}}
	skip := cur.Skip
	matched := 0
	_, err = e.walk(ctx, a, q.Path, depth, maxEntries, func(ent Entry, d int) (bool, error) {
		if !m.match(ent) {
			return true, nil
		}
		matched++
		if matched <= skip {
			return true, nil
		}
		if len(out.Items) == limit {
			out.NextCursor = encodeCursor(findCursor{Skip: skip + limit, Mode: "walk"})
			return false, errStop
		}
		out.Items = append(out.Items, ent)
		return true, nil
	})
	return out, err
}

// findServer 用驱动的服务端搜索。返回 ok=false 表示不适用（改走遍历）。
func (e *Engine) findServer(ctx context.Context, a *access, q FindQuery, m *matcher, cur findCursor, limit, depth int) (ListResult, bool, error) {
	r, err := e.resolve(ctx, q.Path)
	if err != nil || r.loc == nil {
		return ListResult{}, false, nil
	}
	l := r.loc
	if a.perm(l.inst, r.path) < PermRead {
		return ListResult{}, false, nil
	}
	st, err := l.storage(ctx)
	if err != nil {
		return ListResult{}, false, err
	}
	s, ok := st.(vfs.Searcher)
	if !ok {
		return ListResult{}, false, nil
	}
	lit := literal(strings.ToLower(q.Name))
	if lit == "" {
		return ListResult{}, false, nil
	}
	out := ListResult{Items: []Entry{}}
	server := cur.Server
	baseDepth := strings.Count(strings.TrimSuffix(l.inner, "/"), "/")
	for rounds := 0; rounds < 50; rounds++ {
		page, err := s.Search(ctx, vfs.SearchQuery{Dir: l.inner, Name: lit, Recursive: true, Limit: limit, Cursor: server})
		l.inst.noteErr(err)
		if err != nil {
			if errors.Is(err, vfs.ErrNotSupported) && server == "" {
				return ListResult{}, false, nil
			}
			return ListResult{}, true, err
		}
		for _, ve := range page.Entries {
			if vfs.IsInternal(ve.Path) || !vfs.IsUnder(ve.Path, l.inner) || ve.Path == l.inner {
				continue
			}
			if strings.Count(ve.Path, "/")-baseDepth > depth {
				continue
			}
			ent := l.toEntry(ve)
			if a.perm(l.inst, ent.Path) < PermRead || !m.match(ent) {
				continue
			}
			out.Items = append(out.Items, ent)
		}
		server = page.Next
		if server == "" || len(out.Items) >= limit {
			break
		}
	}
	if server != "" {
		out.NextCursor = encodeCursor(findCursor{Server: server, Mode: "search"})
	}
	return out, true, nil
}
