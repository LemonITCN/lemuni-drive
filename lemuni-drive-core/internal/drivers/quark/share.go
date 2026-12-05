package quark

// 分享链接：识别、打开（匿名 / 以本账号身份）、按分享内路径浏览、转存到本账号（docs/drivers.md §5，docs/drivers/quark.md「分享链接」）。
//
// 网页端接口（夸克与 UC 相同，只是接口根地址与 pr 参数不同）：
//   - POST /share/sharepage/token  {pwd_id, passcode} → stoken（分享令牌）、标题、分享者、过期时间；
//   - GET  /share/sharepage/detail pwd_id、stoken、pdir_fid（分享根为 0）、_page、_size → 条目列表（每项带 share_fid_token）；
//   - POST /share/sharepage/save   {fid_list, fid_token_list, to_pdir_fid, pwd_id, stoken, pdir_fid, scene} → task_id；
//   - GET  /task task_id → status 2 为完成，save_as.save_as_top_fids 是新条目在本账号里的 fid。
//
// 只用账号自身权益：验证码 / 风控、非会员单次转存上限、限速一律原样报告，不重试绕过。
// 提取码与 stoken 只在内存里，不进日志、不进错误信息。

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	// shareListSize 是分享目录每页条数（网页版用 50）。
	shareListSize = 50
	// shareSaveBatch 是一次转存请求最多带的条目数（网页端接口单次上限）。
	shareSaveBatch = 100
	// shareTaskPolls 是等待一次转存任务完成的最多轮询次数（约 10 分钟）。
	shareTaskPolls = 600
)

var (
	reShareID = regexp.MustCompile(`^[0-9A-Za-z]{4,48}$`)
	// errStoken 表示分享令牌失效（需要用提取码重新换取）。
	errStoken = errors.New("stoken expired")
)

// Storage 是夸克 / UC 网盘的存储实例：框架存储加上分享链接的打开与转存。
type Storage struct {
	*netdisk.Storage
	c *client
}

var (
	_ vfs.ShareOpener = (*Storage)(nil)
	_ vfs.ShareSaver  = (*Storage)(nil)
)

// ---------- 识别 ----------

// ShareProvider 返回本网盘的分享链接能力（夸克在本包 init 注册，UC 在 uc 包注册）。
func ShareProvider(v Variant) vfs.ShareProvider {
	return vfs.ShareProvider{
		ID: v.ID, Name: v.Name, NameEN: v.NameEN, Hosts: v.ShareHosts,
		Parse: func(u *url.URL, password string) (vfs.ShareRef, bool) { return parseShareURL(v, u, password) },
		OpenAnonymous: func(ctx context.Context, ref vfs.ShareRef, deps vfs.Deps) (vfs.ShareSession, error) {
			if deps.HTTPClient == nil {
				return nil, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
			}
			// 匿名客户端不带 Cookie，也不保存任何东西
			c := &client{v: v, hc: deps.HTTPClient, deps: vfs.Deps{HTTPClient: deps.HTTPClient, Log: deps.Log}}
			return openShare(ctx, c, true, ref)
		},
	}
}

// fragSeg 是地址 #/list/share/ 后面的一段：<fid>-<名字>（名字里的 - 写成 *101）。
type fragSeg struct{ fid, name string }

// parseFragment 解析 #/list/share/<fid>-<名字>/<fid>-<名字>…（网页版进入子目录后的地址）。
func parseFragment(u *url.URL) []fragSeg {
	raw := u.EscapedFragment()
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		raw = raw[:i]
	}
	raw = strings.TrimPrefix(raw, "/")
	if !strings.HasPrefix(raw, "list/share") {
		return nil
	}
	raw = strings.TrimPrefix(raw, "list/share")
	var out []fragSeg
	for _, part := range strings.Split(raw, "/") {
		if part == "" {
			continue
		}
		dec, err := url.PathUnescape(part)
		if err != nil {
			dec = part
		}
		fid, name, _ := strings.Cut(dec, "-")
		if !validFid(fid) || fid == "0" {
			return out
		}
		name = strings.ReplaceAll(name, "*101", "-")
		out = append(out, fragSeg{fid: fid, name: name})
	}
	return out
}

func encodeFragment(segs []fragSeg) string {
	var b strings.Builder
	b.WriteString("#/list/share")
	for _, s := range segs {
		b.WriteString("/")
		b.WriteString(s.fid)
		if s.name != "" {
			b.WriteString("-")
			// 与网页版一致：名字里的 - 写成 *101（* 保持原样不转义）
			b.WriteString(strings.ReplaceAll(url.PathEscape(strings.ReplaceAll(s.name, "-", "*101")), "%2A", "*"))
		}
	}
	return b.String()
}

// parseShareURL 只认 /s/<pwd_id> 形式的分享地址。
func parseShareURL(v Variant, u *url.URL, password string) (vfs.ShareRef, bool) {
	if u == nil || !vfs.HostMatches(v.ShareHosts, strings.ToLower(u.Hostname())) {
		return vfs.ShareRef{}, false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 || parts[0] != "s" || !reShareID.MatchString(parts[1]) {
		return vfs.ShareRef{}, false
	}
	id := parts[1]
	q := u.Query()
	for _, k := range []string{"pwd", "passcode", "password", "pass"} {
		if p := strings.TrimSpace(q.Get(k)); p != "" {
			password = p
			break
		}
	}
	ref := vfs.ShareRef{Provider: v.ID, ID: id, Password: strings.TrimSpace(password), URL: v.ShareBase + "/s/" + id}
	if segs := parseFragment(u); len(segs) > 0 {
		// 子目录的 fid 链留在规范化地址里，打开会话时据此直接定位（不用从根逐级找）
		ref.URL += encodeFragment(segs)
		sub := "/"
		for _, s := range segs {
			if s.name == "" {
				sub = ""
				break
			}
			sub = vfs.Join(sub, cleanName(s.name, s.fid))
		}
		if sub != "/" {
			ref.SubPath = sub
		}
	}
	return ref, true
}

// cleanName 把分享里的文件名整理成合法的路径段（去控制字符，斜杠换成全角）；整理不出时用 fid。
func cleanName(name, fid string) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case r == '/':
			return '／'
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || vfs.ValidName(name) != nil {
		return fid
	}
	return name
}

// dupName 给同目录第 n 个重名条目起名：文件加在扩展名前（「a (2).txt」），目录加在末尾（「a (2)」）。
func dupName(name string, n int, dir bool) string {
	suffix := " (" + strconv.Itoa(n) + ")"
	if !dir {
		if ext := path.Ext(name); ext != "" && ext != name {
			return strings.TrimSuffix(name, ext) + suffix + ext
		}
	}
	return name + suffix
}

// ---------- 错误 ----------

// shareClassify 返回分享接口的错误归类：save 为 true 时是转存（多了容量与单次上限）。
func (c *client) shareClassify(save bool) func(status, code int, msg string) error {
	return func(status, code int, msg string) error {
		low := strings.ToLower(msg)
		has := func(keys ...string) bool {
			for _, k := range keys {
				if strings.Contains(low, k) {
					return true
				}
			}
			return false
		}
		name := c.v.Name
		detail := netdisk.SanitizeMsg(msg)
		if detail == "" {
			detail = "错误 " + strconv.Itoa(code)
		}
		mk := func(kind error, text string) error {
			return &vfs.Error{Op: "share", Kind: kind, Message: name + "：" + text + "（" + detail + "）"}
		}
		switch {
		case status == http.StatusUnauthorized || code == 31001 || has("require login", "未登录", "请先登录"):
			if c.currentCookie() == "" {
				return mk(vfs.ErrNotSupported, "这个分享需要登录后才能查看，请先添加一个已登录的"+name+"存储")
			}
			return c.classify(status, code, msg)
		case has("验证码", "安全验证", "人机验证", "滑块", "风控", "captcha", "risk", "环境异常", "访问异常"):
			return mk(vfs.ErrVerificationRequired, "网盘要求人工验证，请在浏览器里打开这个分享链接完成验证后重试")
		case status == http.StatusTooManyRequests || has("频繁", "too many", "rate limit", "稍后再试"):
			return &vfs.Error{Op: "share", Kind: vfs.ErrRateLimited, Message: name + "：请求过于频繁，请稍后再试（" + detail + "）", Retry: 30 * time.Second}
		case has("stoken", "token"):
			return &vfs.Error{Op: "share", Kind: vfs.ErrShareUnavailable, Message: name + "：分享访问令牌已失效，请重新打开分享", Err: errStoken}
		case save && has("上限", "超出", "超过", "会员", "容量", "空间不足", "limit", "capacity", "exceed"):
			return mk(vfs.ErrQuotaExceeded, "超过了账号的转存权益（单次转存数量或容量），可以减少所选条目或扩容后重试")
		case has("提取码", "passcode", "密码", "访问码"):
			if has("错误", "不正确", "不对", "wrong", "invalid", "error", "incorrect") {
				return mk(vfs.ErrSharePassword, "提取码不正确")
			}
			return mk(vfs.ErrSharePassword, "这个分享需要提取码")
		case has("失效", "过期", "取消", "违规", "屏蔽", "封禁", "不存在", "删除", "审核", "expired", "cancel", "not exist", "not found", "deleted", "banned", "illegal"):
			return mk(vfs.ErrShareUnavailable, "分享已失效（过期、被取消、被删除或被屏蔽）")
		}
		return c.classify(status, code, msg)
	}
}

// ---------- 会话 ----------

// shareNode 是会话里已经见过的一个条目。
type shareNode struct {
	path, name, token, parent string
	dir                       bool
}

type shareSession struct {
	c    *client
	anon bool
	ref  vfs.ShareRef

	mu     sync.Mutex
	info   vfs.ShareInfo
	stoken string
	byPath map[string]string // 分享内路径 → fid（根为 "0"）
	byFid  map[string]*shareNode
	tokMu  sync.Mutex // 串行换取 stoken
}

var _ vfs.ShareSession = (*shareSession)(nil)

func (s *shareSession) Ref() vfs.ShareRef { return s.ref }
func (s *shareSession) Anonymous() bool   { return s.anon }
func (s *shareSession) Info() vfs.ShareInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info
}

// OpenShare 以本账号身份打开同一网盘的分享。
func (s *Storage) OpenShare(ctx context.Context, ref vfs.ShareRef) (vfs.ShareSession, error) {
	return openShare(ctx, s.c, false, ref)
}

type tokenResp struct {
	Stoken      string `json:"stoken"`
	Title       string `json:"title"`
	ExpiredAt   int64  `json:"expired_at"`
	ExpiredType int    `json:"expired_type"`
	Author      struct {
		NickName string `json:"nick_name"`
	} `json:"author"`
}

// shareMeta 是 detail 带 _fetch_share=1 时返回的分享信息（字段没有时保持未知）。
type shareMeta struct {
	Title     string `json:"title"`
	CreatedAt int64  `json:"created_at"`
	ExpiredAt int64  `json:"expired_at"`
	FileNum   *int64 `json:"file_num"`
	Size      *int64 `json:"size"`
}

type shareFile struct {
	qfile
	ShareFidToken string `json:"share_fid_token"`
	Thumbnail     string `json:"thumbnail"`
}

func openShare(ctx context.Context, c *client, anon bool, ref vfs.ShareRef) (*shareSession, error) {
	if ref.Provider != c.v.ID {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "这不是%s的分享链接", c.v.Name)
	}
	if !reShareID.MatchString(ref.ID) {
		return nil, vfs.Errorf("share", "", vfs.ErrInvalidPath, "分享链接格式不正确")
	}
	s := &shareSession{c: c, anon: anon, ref: ref, byPath: map[string]string{"/": "0"}, byFid: map[string]*shareNode{},
		info: vfs.ShareInfo{FileCount: -1, TotalSize: -1}}
	if _, err := s.refreshToken(ctx, ""); err != nil {
		return nil, err
	}
	// 链接指向子目录时，按地址里的 fid 链直接登记路径
	if u, err := url.Parse(ref.URL); err == nil {
		p := "/"
		for _, seg := range parseFragment(u) {
			if seg.name == "" {
				break
			}
			name := cleanName(seg.name, seg.fid)
			np := vfs.Join(p, name)
			s.byPath[np] = seg.fid
			s.byFid[seg.fid] = &shareNode{path: np, name: seg.name, parent: s.byPath[p], dir: true}
			p = np
		}
	}
	// 取一次根目录第一页：校验令牌，并拿到创建时间、文件数等分享信息
	if _, _, err := s.detail(ctx, "0", 1, true); err != nil {
		return nil, err
	}
	return s, nil
}

// refreshToken 用提取码换取 stoken。old 不是当前令牌时说明别的调用已经换过，直接返回当前的。
func (s *shareSession) refreshToken(ctx context.Context, old string) (string, error) {
	s.tokMu.Lock()
	defer s.tokMu.Unlock()
	s.mu.Lock()
	cur := s.stoken
	s.mu.Unlock()
	if cur != "" && cur != old {
		return cur, nil
	}
	var r tokenResp
	body := map[string]any{"pwd_id": s.ref.ID, "passcode": s.ref.Password}
	if err := s.c.callAs(ctx, http.MethodPost, "/share/sharepage/token", nil, body, &r, nil, false, s.c.shareClassify(false)); err != nil {
		if errors.Is(err, errStoken) {
			return "", vfs.Errorf("share", "", vfs.ErrShareUnavailable, "%s：无法取得分享访问令牌", s.c.v.Name)
		}
		return "", err
	}
	if r.Stoken == "" {
		return "", vfs.Errorf("share", "", vfs.ErrUnavailable, "%s：没有返回分享访问令牌", s.c.v.Name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stoken = r.Stoken
	if t := strings.TrimSpace(html.UnescapeString(r.Title)); t != "" {
		s.info.Title = t
	}
	if n := strings.TrimSpace(r.Author.NickName); n != "" {
		s.info.Owner = n
	}
	setExpiry(&s.info, r.ExpiredAt)
	return r.Stoken, nil
}

// setExpiry 记录过期时间（0 或远于 50 年的视为永久）。
func setExpiry(info *vfs.ShareInfo, v int64) {
	t := netdisk.UnixAuto(v)
	if t.IsZero() || t.After(time.Now().AddDate(50, 0, 0)) {
		return
	}
	info.Expires = &t
}

// withToken 带着当前 stoken 调用 fn；令牌失效时换一次新令牌重试。
func (s *shareSession) withToken(ctx context.Context, fn func(stoken string) error) error {
	s.mu.Lock()
	tok := s.stoken
	s.mu.Unlock()
	err := fn(tok)
	if !errors.Is(err, errStoken) {
		return err
	}
	tok, rerr := s.refreshToken(ctx, tok)
	if rerr != nil {
		return rerr
	}
	return fn(tok)
}

// detail 列分享里 pdir（"0" 为根）的第 page 页，并把条目登记到会话。
func (s *shareSession) detail(ctx context.Context, pdir string, page int, fetchShare bool) ([]shareFile, pageMeta, error) {
	var r struct {
		List  []shareFile `json:"list"`
		Share *shareMeta  `json:"share"`
	}
	var m pageMeta
	fs := "0"
	if fetchShare {
		fs = "1"
	}
	err := s.withToken(ctx, func(tok string) error {
		r.List, r.Share, m = nil, nil, pageMeta{}
		q := url.Values{"pwd_id": {s.ref.ID}, "stoken": {tok}, "pdir_fid": {pdir}, "force": {"0"},
			"_page": {strconv.Itoa(page)}, "_size": {strconv.Itoa(shareListSize)}, "_fetch_banner": {"0"},
			"_fetch_share": {fs}, "_fetch_total": {"1"}, "_sort": {"file_type:asc,file_name:asc"}}
		return s.c.callAs(ctx, http.MethodGet, "/share/sharepage/detail", q, nil, &r, &m, true, s.c.shareClassify(false))
	})
	if err != nil {
		return nil, m, err
	}
	if r.Share != nil {
		s.mu.Lock()
		if t := strings.TrimSpace(html.UnescapeString(r.Share.Title)); t != "" && s.info.Title == "" {
			s.info.Title = t
		}
		if t := netdisk.UnixAuto(r.Share.CreatedAt); !t.IsZero() {
			s.info.Created = &t
		}
		if s.info.Expires == nil {
			setExpiry(&s.info, r.Share.ExpiredAt)
		}
		if r.Share.FileNum != nil && *r.Share.FileNum >= 0 {
			s.info.FileCount = *r.Share.FileNum
		}
		if r.Share.Size != nil && *r.Share.Size >= 0 {
			s.info.TotalSize = *r.Share.Size
		}
		s.mu.Unlock()
	}
	return r.List, m, nil
}

// absorb 把 dir（fid 为 pdir）下列到的条目登记到会话并转成 ShareEntry；同名的第二个起加「 (2)」。
func (s *shareSession) absorb(dir, pdir string, list []shareFile) []vfs.ShareEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]vfs.ShareEntry, 0, len(list))
	for _, f := range list {
		if !validFid(f.Fid) {
			continue
		}
		it := f.item()
		n := s.byFid[f.Fid]
		if n == nil || vfs.Dir(n.path) != dir {
			if n != nil {
				// 同一 fid 换了位置（理论上不会发生）：按新位置重新登记
				delete(s.byPath, n.path)
			}
			base := cleanName(it.Name, f.Fid)
			p := vfs.Join(dir, base)
			for i := 2; ; i++ {
				if _, taken := s.byPath[p]; !taken {
					break
				}
				p = vfs.Join(dir, dupName(base, i, it.IsDir))
			}
			n = &shareNode{path: p}
			s.byPath[p] = f.Fid
			s.byFid[f.Fid] = n
		}
		n.name, n.dir, n.parent = it.Name, it.IsDir, pdir
		if f.ShareFidToken != "" {
			n.token = f.ShareFidToken
		}
		e := vfs.ShareEntry{Path: n.path, Name: vfs.Base(n.path), IsDir: it.IsDir, Size: it.Size, ModTime: it.ModTime, ID: f.Fid}
		if it.IsDir {
			e.Size = -1
		}
		if strings.HasPrefix(f.Thumbnail, "https://") {
			e.Thumb = f.Thumbnail
		}
		out = append(out, e)
	}
	return out
}

func cleanSharePath(p string) (string, error) {
	if p == "" {
		return "/", nil
	}
	c, err := vfs.CleanPath(p)
	if err != nil {
		return "", vfs.Errorf("share", p, vfs.ErrInvalidPath, "分享内路径不正确")
	}
	return c, nil
}

// resolve 把分享内目录路径换成 fid：会话里没有时从上级目录逐页查找。
func (s *shareSession) resolve(ctx context.Context, dir string) (string, error) {
	s.mu.Lock()
	fid, ok := s.byPath[dir]
	var isDir bool
	if ok {
		isDir = dir == "/" || s.byFid[fid] != nil && s.byFid[fid].dir
	}
	s.mu.Unlock()
	if ok {
		if !isDir {
			return "", vfs.Errorf("share", dir, vfs.ErrNotDir, "这不是文件夹")
		}
		return fid, nil
	}
	if dir == "/" {
		return "0", nil
	}
	parent := vfs.Dir(dir)
	pfid, err := s.resolve(ctx, parent)
	if err != nil {
		return "", err
	}
	if err := s.scan(ctx, parent, pfid, func() bool {
		_, found := s.byPath[dir]
		return found
	}); err != nil {
		return "", err
	}
	s.mu.Lock()
	_, found := s.byPath[dir]
	s.mu.Unlock()
	if !found {
		return "", vfs.Errorf("share", dir, vfs.ErrNotExist, "分享里没有这个文件夹")
	}
	return s.resolve(ctx, dir)
}

// scan 逐页列 dir，直到 done（在持有 s.mu 时调用）返回 true 或列完。
func (s *shareSession) scan(ctx context.Context, dir, fid string, done func() bool) error {
	for page := 1; page <= 100000; page++ {
		list, m, err := s.detail(ctx, fid, page, false)
		if err != nil {
			return err
		}
		s.absorb(dir, fid, list)
		s.mu.Lock()
		stop := done()
		s.mu.Unlock()
		if stop || nextPage(page, shareListSize, len(list), m) == "" {
			return nil
		}
	}
	return nil
}

// List 列出分享内目录 dir 的一页（cursor 是页码）。
func (s *shareSession) List(ctx context.Context, dir string, cursor string) ([]vfs.ShareEntry, string, error) {
	dir, err := cleanSharePath(dir)
	if err != nil {
		return nil, "", err
	}
	page, err := parsePage(cursor)
	if err != nil {
		return nil, "", err
	}
	fid, err := s.resolve(ctx, dir)
	if err != nil {
		return nil, "", err
	}
	list, m, err := s.detail(ctx, fid, page, false)
	if err != nil {
		return nil, "", err
	}
	return s.absorb(dir, fid, list), nextPage(page, shareListSize, len(list), m), nil
}

// node 找到条目对应的会话节点（先按 ID，再按分享内路径从上级目录查找）。
func (s *shareSession) node(ctx context.Context, e vfs.ShareEntry) (string, shareNode, error) {
	look := func() (string, shareNode, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if n := s.byFid[e.ID]; n != nil && n.token != "" {
			return e.ID, *n, true
		}
		if fid, ok := s.byPath[e.Path]; ok && (e.ID == "" || fid == e.ID) {
			if n := s.byFid[fid]; n != nil && n.token != "" {
				return fid, *n, true
			}
		}
		return "", shareNode{}, false
	}
	if fid, n, ok := look(); ok {
		return fid, n, nil
	}
	p, err := cleanSharePath(e.Path)
	if err != nil || p == "/" {
		return "", shareNode{}, vfs.Errorf("share", e.Path, vfs.ErrInvalidPath, "要转存的条目不正确")
	}
	parent := vfs.Dir(p)
	pfid, err := s.resolve(ctx, parent)
	if err != nil {
		return "", shareNode{}, err
	}
	if err := s.scan(ctx, parent, pfid, func() bool {
		n := s.byFid[e.ID]
		return n != nil && n.token != ""
	}); err != nil {
		return "", shareNode{}, err
	}
	if fid, n, ok := look(); ok {
		return fid, n, nil
	}
	return "", shareNode{}, vfs.Errorf("share", e.Path, vfs.ErrNotExist, "分享里找不到这个条目")
}

// ---------- 转存 ----------

type savePick struct {
	e    vfs.ShareEntry
	fid  string
	node shareNode
}

// SaveShare 把分享里的条目转存到本账号（网盘服务端完成，不经本机流量）。
func (s *Storage) SaveShare(ctx context.Context, sess vfs.ShareSession, opt vfs.ShareSaveOptions) (vfs.ShareSaveResult, error) {
	res := vfs.ShareSaveResult{Saved: []string{}}
	ss, ok := sess.(*shareSession)
	if !ok || ss.c.v.ID != s.c.v.ID {
		return res, vfs.Errorf("share_save", "", vfs.ErrNotSupported, "这不是%s的分享会话", s.c.v.Name)
	}
	conflict := opt.Conflict
	if conflict == "" {
		conflict = "rename"
	}
	switch conflict {
	case "rename", "skip", "overwrite", "error":
	default:
		return res, vfs.Errorf("share_save", "", vfs.ErrNotSupported, "不支持的冲突策略：%s", conflict)
	}
	if len(opt.Entries) == 0 {
		return res, nil
	}
	// 匿名会话或别的账号打开的会话：用本账号重新打开（令牌与本账号一起使用）
	work := ss
	if ss.c != s.c {
		w, err := openShare(ctx, s.c, false, ss.ref)
		if err != nil {
			return res, err
		}
		work = w
	}
	dstDir, err := cleanSharePath(opt.DstDir)
	if err != nil {
		return res, err
	}
	dst, err := s.Storage.Stat(ctx, dstDir)
	if err != nil {
		return res, err
	}
	if !dst.IsDir || !validFid(dst.ID) {
		return res, vfs.Errorf("share_save", dstDir, vfs.ErrNotDir, "目标不是文件夹")
	}

	// 条目去重；选了文件夹又选了它里面的条目时只转存文件夹
	var picks []savePick
	seen := map[string]bool{}
	for _, e := range opt.Entries {
		fid, n, err := work.node(ctx, e)
		if err != nil {
			if errors.Is(err, vfs.ErrNotExist) || errors.Is(err, vfs.ErrInvalidPath) {
				if res.Failed == nil {
					res.Failed = map[string]string{}
				}
				res.Failed[e.Path] = "分享里找不到这个条目"
				continue
			}
			return res, err
		}
		if seen[fid] {
			continue
		}
		seen[fid] = true
		picks = append(picks, savePick{e: e, fid: fid, node: n})
	}
	kept := picks[:0]
	for _, p := range picks {
		nested := false
		for _, q := range picks {
			if q.fid != p.fid && q.node.dir && vfs.IsUnder(p.node.path, q.node.path) {
				nested = true
				break
			}
		}
		if !nested {
			kept = append(kept, p)
		}
	}
	picks = kept

	// 冲突策略：rename 交给网盘（同名时网盘自动改名）；其他策略先看目标目录里已有的名字
	if conflict != "rename" && len(picks) > 0 {
		existing, err := s.names(ctx, dstDir)
		if err != nil {
			return res, err
		}
		kept := picks[:0]
		for _, p := range picks {
			ex, clash := existing[p.node.name]
			if !clash {
				kept = append(kept, p)
				continue
			}
			target := vfs.Join(dstDir, p.node.name)
			switch conflict {
			case "skip":
				res.Skipped = append(res.Skipped, p.node.path)
			case "error":
				return res, vfs.Errorf("share_save", target, vfs.ErrExist, "目标文件夹里已有同名条目：%s", p.node.name)
			case "overwrite":
				if ex.IsDir || p.node.dir {
					if res.Failed == nil {
						res.Failed = map[string]string{}
					}
					res.Failed[p.node.path] = "目标已有同名文件夹，覆盖不会合并文件夹内容；请改用自动改名或跳过"
					continue
				}
				// 删除进网盘回收站（可以从回收站找回）
				if err := s.Storage.Remove(ctx, target); err != nil && !errors.Is(err, vfs.ErrNotExist) {
					return res, err
				}
				kept = append(kept, p)
			}
		}
		picks = kept
	}
	if len(picks) == 0 {
		return res, nil
	}

	// 按分享里的上级目录分组，每组每 shareSaveBatch 个一次请求
	type batch struct {
		pdir  string
		items []savePick
	}
	var batches []batch
	idx := map[string]int{}
	for _, p := range picks {
		i, ok := idx[p.node.parent]
		if !ok || len(batches[i].items) >= shareSaveBatch {
			batches = append(batches, batch{pdir: p.node.parent})
			i = len(batches) - 1
			idx[p.node.parent] = i
		}
		batches[i].items = append(batches[i].items, p)
	}
	total, done := len(picks), 0
	topOf := map[string]string{} // 分享 fid → 本账号新 fid
	var saved []savePick
	for _, b := range batches {
		tops, err := work.save(ctx, dst.ID, b.pdir, b.items)
		if err != nil {
			s.fillSaved(ctx, dstDir, saved, topOf, &res)
			return res, err
		}
		for i, p := range b.items {
			if len(tops) == len(b.items) {
				topOf[p.fid] = tops[i]
			}
		}
		saved = append(saved, b.items...)
		done += len(b.items)
		if opt.Progress != nil {
			opt.Progress(done, total)
		}
	}
	s.fillSaved(ctx, dstDir, saved, topOf, &res)
	return res, nil
}

// names 列出目标目录里已有的名字。
func (s *Storage) names(ctx context.Context, dir string) (map[string]vfs.Entry, error) {
	out := map[string]vfs.Entry{}
	cursor := ""
	for i := 0; i < 100000; i++ {
		pg, err := s.Storage.List(ctx, dir, vfs.ListOptions{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, e := range pg.Entries {
			out[e.Name] = e
		}
		if pg.Next == "" || pg.Next == cursor {
			break
		}
		cursor = pg.Next
	}
	return out, nil
}

// fillSaved 写出已保存条目在本存储里的路径：网盘给了新 fid 时按目标目录列表找到实际名字（可能被自动改名）。
func (s *Storage) fillSaved(ctx context.Context, dstDir string, saved []savePick, topOf map[string]string, res *vfs.ShareSaveResult) {
	if len(saved) == 0 {
		return
	}
	byID := map[string]string{}
	if len(topOf) > 0 {
		if ents, err := s.names(ctx, dstDir); err == nil {
			for _, e := range ents {
				byID[e.ID] = e.Path
			}
		}
	}
	renamed := 0
	for _, p := range saved {
		want := vfs.Join(dstDir, p.node.name)
		if got, ok := byID[topOf[p.fid]]; ok && topOf[p.fid] != "" {
			if got != want {
				renamed++
			}
			res.Saved = append(res.Saved, got)
			continue
		}
		res.Saved = append(res.Saved, want)
	}
	if renamed > 0 {
		res.Note = s.c.v.Name + "自动重命名了 " + strconv.Itoa(renamed) + " 个与目标文件夹里同名的条目"
	}
}

// save 发起一次转存并等待任务完成，返回新条目在本账号里的 fid（与 items 顺序一致，拿不到时为空）。
func (s *shareSession) save(ctx context.Context, toFid, pdir string, items []savePick) ([]string, error) {
	fids := make([]string, len(items))
	toks := make([]string, len(items))
	for i, p := range items {
		fids[i], toks[i] = p.fid, p.node.token
	}
	var r struct {
		TaskID string `json:"task_id"`
	}
	err := s.withToken(ctx, func(tok string) error {
		body := map[string]any{"fid_list": fids, "fid_token_list": toks, "to_pdir_fid": toFid, "pwd_id": s.ref.ID,
			"stoken": tok, "pdir_fid": pdir, "scene": "link"}
		return s.c.callAs(ctx, http.MethodPost, "/share/sharepage/save", url.Values{"app": {"clouddrive"}}, body, &r, nil, false, s.c.shareClassify(true))
	})
	if err != nil {
		return nil, err
	}
	if r.TaskID == "" {
		return nil, nil
	}
	return s.c.waitSave(ctx, r.TaskID)
}

// waitSave 轮询转存任务：status 2 完成；3 失败（按任务里的说明归类）。
func (c *client) waitSave(ctx context.Context, taskID string) ([]string, error) {
	cls := c.shareClassify(true)
	for i := 0; i < shareTaskPolls; i++ {
		var r struct {
			Status  int    `json:"status"`
			Message string `json:"message"`
			ErrMsg  string `json:"err_msg"`
			SaveAs  struct {
				Top []string `json:"save_as_top_fids"`
			} `json:"save_as"`
		}
		if err := c.callAs(ctx, http.MethodGet, "/task", url.Values{"task_id": {taskID}, "retry_index": {itoa(i)}}, nil, &r, nil, true, cls); err != nil {
			return nil, err
		}
		switch r.Status {
		case 2:
			return r.SaveAs.Top, nil
		case 3:
			msg := r.ErrMsg
			if msg == "" {
				msg = r.Message
			}
			if msg == "" {
				msg = "转存任务失败"
			}
			return nil, cls(http.StatusOK, 1, msg)
		}
		d := 300 * time.Millisecond
		if i > 10 {
			d = time.Second
		}
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, netdisk.NetErr("share_save", "", ctx.Err())
		case <-t.C:
		}
	}
	return nil, vfs.Errorf("share_save", "", vfs.ErrUnavailable, "%s：转存任务超时，稍后到网盘里查看是否已完成", c.v.Name)
}
