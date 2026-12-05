package sharelink

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// InspectRequest 是 POST /shares/inspect 与 MCP inspect_share 的输入。
type InspectRequest struct {
	Text       string `json:"text"`
	Password   string `json:"password,omitempty"`
	Index      *int   `json:"index,omitempty"`
	Path       string `json:"path,omitempty"`
	Cursor     string `json:"cursor,omitempty"`
	Depth      int    `json:"depth,omitempty"`
	MaxEntries int    `json:"max_entries,omitempty"`
	ViaStorage string `json:"via_storage,omitempty"`
}

// Stats 是本次返回条目的统计。
type Stats struct {
	Files int64 `json:"files"`
	Dirs  int64 `json:"dirs"`
	Size  int64 `json:"size"`
}

// InspectResult 是浏览结果。
type InspectResult struct {
	Provider       string           `json:"provider"`
	ProviderName   string           `json:"provider_name"`
	ProviderNameEN string           `json:"provider_name_en"`
	Link           string           `json:"link"`
	Info           vfs.ShareInfo    `json:"info"`
	Path           string           `json:"path"`
	Entries        []vfs.ShareEntry `json:"entries"`
	NextCursor     string           `json:"next_cursor,omitempty"`
	Truncated      bool             `json:"truncated"`
	Stats          Stats            `json:"stats"`
	OpenedVia      string           `json:"opened_via"`
	CanSaveTo      []string         `json:"can_save_to"`
}

// frame 是深度优先遍历的一层：目录、所在层级（根的子项为 1）、当前页游标与页内偏移。
type frame struct {
	Dir  string `json:"d"`
	Lvl  int    `json:"v"`
	Page string `json:"p,omitempty"`
	Off  int    `json:"o,omitempty"`
}

// cursorState 是续读游标的内容（base64url JSON）。绑定网盘与分享 ID，换了链接不能用。
type cursorState struct {
	L     string  `json:"l"`
	Root  string  `json:"r"`
	Depth int     `json:"n"`
	Stack []frame `json:"s"`
}

func encodeCursor(c cursorState) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (cursorState, error) {
	var c cursorState
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) > 256<<10 || json.Unmarshal(b, &c) != nil || len(c.Stack) == 0 || len(c.Stack) > MaxDepth+1 {
		return c, apierr.BadRequest("cursor 不正确")
	}
	return c, nil
}

func linkKey(l Link) string { return l.Provider + ":" + l.ref.ID }

// Inspect 打开分享并列出内容（spec §8.4「浏览」）。
func (s *Service) Inspect(ctx context.Context, p *engine.Principal, req InspectRequest) (*InspectResult, error) {
	if p == nil {
		return nil, vfs.Errorf("share", "", vfs.ErrPermission, "缺少身份")
	}
	if ok, wait := s.inspect.allow(acctKey(p)); !ok {
		return nil, apierr.New(apierr.CodeRateLimited, "打开分享过于频繁（每分钟最多 30 次），请稍后再试").WithRetry(wait)
	}
	l, err := s.prepare(ctx, req.Text, req.Password, req.Index)
	if err != nil {
		return nil, err
	}
	res, err := s.inspect1(ctx, p, l, req)
	detail := map[string]any{"provider": l.Provider, "share_id": l.ref.ID}
	if res != nil {
		detail["opened_via"] = res.OpenedVia
		detail["path"] = res.Path
		detail["entries"] = len(res.Entries)
	}
	s.eng.Audit(ctx, p, actInspect, l.URL, "", 0, err, detail)
	return res, err
}

func (s *Service) inspect1(ctx context.Context, p *engine.Principal, l Link, req InspectRequest) (*InspectResult, error) {
	depth, max := req.Depth, req.MaxEntries
	if depth <= 0 {
		depth = DefaultDepth
	}
	if depth > MaxDepth {
		depth = MaxDepth
	}
	if max <= 0 {
		max = DefaultMaxEntries
	}
	if max > MaxEntries {
		max = MaxEntries
	}
	root := l.ref.SubPath
	if root == "" {
		root = "/"
	}
	if req.Path != "" {
		r, err := normSharePath(req.Path)
		if err != nil {
			return nil, err
		}
		root = r
	}
	var stack []frame
	if req.Cursor != "" {
		c, err := decodeCursor(req.Cursor)
		if err != nil {
			return nil, err
		}
		if c.L != linkKey(l) {
			return nil, apierr.BadRequest("cursor 不属于这个分享链接")
		}
		root, depth, stack = c.Root, c.Depth, c.Stack
	}

	sess, via, err := s.open(ctx, p, l, req.ViaStorage)
	if err != nil {
		return nil, err
	}
	// 链接指向子目录时，有的驱动（阿里云盘只给 file_id）要打开会话后才知道真实的分享内路径
	sub := l.ref.SubPath
	if sp := sess.Ref().SubPath; sp != "" {
		sub = sp
	}
	if req.Path == "" && req.Cursor == "" && sub != "" {
		root = cleanPath(sub)
	}
	// dir 必须是此前列出过的目录：不是根时先从根逐级找到它（同一会话里驱动有缓存，代价很小）
	lst := newLister(sess)
	listRoot := root
	if req.Cursor == "" && root != "/" && root != sub && root != l.ref.SubPath {
		e, err := s.find(ctx, lst, l, root)
		if err != nil {
			s.dropOnShareErr(p, l, via, err)
			return nil, err
		}
		if !e.IsDir {
			return nil, vfs.Errorf("share", root, vfs.ErrNotDir, "%s 不是目录", root)
		}
		listRoot = e.Path
	}
	if stack == nil {
		stack = []frame{{Dir: listRoot, Lvl: 1}}
	}

	out := &InspectResult{Provider: l.Provider, ProviderName: knownName(l.Provider), ProviderNameEN: knownNameEN(l.Provider), Link: l.URL, Info: cleanInfo(sess.Info()),
		Path: cleanPath(root), Entries: []vfs.ShareEntry{}, OpenedVia: via}
	unexpanded := 0
	for len(stack) > 0 {
		f := &stack[len(stack)-1]
		pg, err := lst.page(ctx, f.Dir, f.Page)
		if err != nil {
			s.dropOnShareErr(p, l, via, err)
			return nil, err
		}
		if f.Off >= len(pg.entries) {
			if pg.next == "" {
				stack = stack[:len(stack)-1]
				continue
			}
			f.Page, f.Off = pg.next, 0
			continue
		}
		if len(out.Entries) >= max {
			out.Truncated = true
			out.NextCursor = encodeCursor(cursorState{L: linkKey(l), Root: root, Depth: depth, Stack: stack})
			break
		}
		e := pg.entries[f.Off]
		f.Off++
		lvl := f.Lvl
		ce := cleanEntry(e)
		out.Entries = append(out.Entries, ce)
		if e.IsDir {
			out.Stats.Dirs++
			if lvl < depth {
				stack = append(stack, frame{Dir: e.Path, Lvl: lvl + 1})
			} else {
				unexpanded++
			}
		} else {
			out.Stats.Files++
			if e.Size > 0 {
				out.Stats.Size += e.Size
			}
		}
	}
	// 整个分享都列全了（从根开始、没有截断、没有没展开的目录）：网盘没给统计时用本次结果补上
	if req.Cursor == "" && !out.Truncated && unexpanded == 0 && (root == "/" || root == l.ref.SubPath || root == cleanPath(sub)) {
		if out.Info.FileCount < 0 {
			out.Info.FileCount = out.Stats.Files
		}
		if out.Info.TotalSize < 0 {
			out.Info.TotalSize = out.Stats.Size
		}
	}
	targets, err := s.saveTargets(ctx, p, l.Provider)
	if err != nil {
		return nil, err
	}
	out.CanSaveTo = targets
	return out, nil
}

// saveTargets 是调用者能直接（网盘服务端）转存到的存储：同网盘、有 write、实现 ShareSaver。
func (s *Service) saveTargets(ctx context.Context, p *engine.Principal, provider string) ([]string, error) {
	cands, err := s.candidates(ctx, p, provider, engine.PermWrite)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, si := range cands {
		_, st, err := s.storageOf(ctx, p, si.Name, engine.PermWrite)
		if err != nil {
			continue
		}
		if _, ok := st.(vfs.ShareSaver); ok {
			out = append(out, si.Name)
		}
	}
	return out, nil
}

// find 按分享内路径（对外展示的、已清理过的路径）找到条目：从根（或链接的子目录）逐级列出。
func (s *Service) find(ctx context.Context, lst *lister, l Link, want string) (vfs.ShareEntry, error) {
	start := "/"
	if sp := l.ref.SubPath; sp != "" && sp != "/" && vfs.IsUnder(want, cleanPath(sp)) {
		start = sp
	}
	if want == cleanPath(start) {
		return vfs.ShareEntry{Path: start, Name: vfs.Base(start), IsDir: true, Size: -1}, nil
	}
	dir := start
	for {
		kids, err := lst.all(ctx, dir)
		if err != nil {
			return vfs.ShareEntry{}, err
		}
		var hit *vfs.ShareEntry
		for i := range kids {
			cp := cleanPath(kids[i].Path)
			if cp == want || (kids[i].IsDir && vfs.IsUnder(want, cp)) {
				hit = &kids[i]
				break
			}
		}
		if hit == nil {
			return vfs.ShareEntry{}, vfs.Errorf("share", want, vfs.ErrNotExist, "分享里没有 %s", want)
		}
		if cleanPath(hit.Path) == want {
			return *hit, nil
		}
		dir = hit.Path
	}
}

// isShareErr 判断是不是分享本身的问题（提取码、失效、人工验证）。
func isShareErr(err error) bool {
	return errors.Is(err, vfs.ErrSharePassword) || errors.Is(err, vfs.ErrShareUnavailable) || errors.Is(err, vfs.ErrVerificationRequired)
}
