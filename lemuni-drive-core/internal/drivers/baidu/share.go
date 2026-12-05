package baidu

// 分享链接：识别、打开（匿名 / 以本账号身份）、浏览、转存到本账号（docs/drivers.md §5，docs/drivers/baidu.md §6）。
//
// 网页端接口（2026-12-05 用公开分享匿名实测，转存接口未用真实账号验证）：
//   - POST /share/verify?surl=<短链去掉开头的 1>&t=<毫秒>，表单 pwd、vcode、vcode_str → randsk（即 Cookie BDCLND 的值）；
//   - GET  /api/shorturlinfo?shorturl=<短链>&root=1（带 BDCLND）→ shareid、uk、title、ctime、share_username；
//   - GET  /share/list?shorturl=<短链去掉 1>&root=1 或 &dir=<分享者网盘里的真实路径>，page / num 分页；
//   - POST /share/transfer?shareid&from=<uk>&sekey=<randsk>&ondup&async=1（带 bdstoken、BDCLND），表单 fsidlist、path；
//     返回 task_id 非 0 时轮询 GET /share/taskquery?taskid=。
//
// 不登录也能看分享（匿名实测可以），所以注册了 OpenAnonymous；转存必须用网页登录的账号。
// 只使用账号本身的权益：不绕过提取码、验证码、风控、非会员单次转存上限与限速。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// shareHosts 是百度网盘分享链接用过的域名（2026-12-05 实测这三个都能打开 /s/ 链接；移动端链接也在 pan.baidu.com 的 /wap/ 下）。
var shareHosts = []string{"pan.baidu.com", "yun.baidu.com", "wangpan.baidu.com"}

// 可在测试里替换的参数。
var (
	shareListNum      = 100              // 分享列表每页条数（网页端用 100）
	shareSaveBatch    = 100              // 每次转存请求最多的条目数（百度批量操作上限 999，网页端一次也只能选一屏）
	shareTaskInterval = 1 * time.Second  // 异步转存任务轮询间隔
	shareTaskTimeout  = 30 * time.Minute // 异步转存任务最长等待
	shareNow          = func() time.Time { return time.Now() }
)

func init() {
	vfs.RegisterShareProvider(vfs.ShareProvider{
		ID: driverID, Name: "百度网盘", NameEN: "Baidu Netdisk",
		Hosts: shareHosts, Parse: parseShareURL, OpenAnonymous: openShareAnonymous,
	})
}

var (
	shareIDRe  = regexp.MustCompile(`^1[A-Za-z0-9_-]{4,64}$`)
	sharePwdRe = regexp.MustCompile(`^[A-Za-z0-9]{4,8}$`)
)

// parseShareURL 识别百度网盘分享地址。认识的形态：
//
//	/s/1xxxx[?pwd=abcd][#list/path=...]   电脑端分享链接（最常见）
//	/e/1xxxx                              另一种分享入口，与 /s/ 相同
//	/share/init?surl=xxxx[&pwd=abcd]      输入提取码的页面，surl 是短链去掉开头的 1
//	/wap/init?surl=xxxx                   移动端输入提取码页面，同上
//	/wap/link?surl=1xxxx                  移动端分享链接，surl 带开头的 1
//
// 旧的 /share/link?shareid=&uk= 形态百度已经下线（2026-12-05 实测 404），不再识别。
func parseShareURL(u *url.URL, password string) (vfs.ShareRef, bool) {
	if u == nil {
		return vfs.ShareRef{}, false
	}
	p := strings.TrimRight(u.Path, "/")
	q := u.Query()
	var id string
	switch {
	case strings.HasPrefix(p, "/s/"), strings.HasPrefix(p, "/e/"):
		id = p[3:]
	case p == "/share/init", p == "/wap/init":
		if s := q.Get("surl"); s != "" {
			id = "1" + s
		}
	case p == "/wap/link":
		id = q.Get("surl")
	}
	if !shareIDRe.MatchString(id) {
		return vfs.ShareRef{}, false
	}
	ref := vfs.ShareRef{Provider: driverID, URL: "https://pan.baidu.com/s/" + id, ID: id}
	for _, k := range []string{"pwd", "password"} {
		if v := strings.TrimSpace(q.Get(k)); sharePwdRe.MatchString(v) {
			ref.Password = v
			break
		}
	}
	if ref.Password == "" {
		ref.Password = strings.TrimSpace(password)
	}
	return ref, true
}

// shareReq 是分享接口请求级的附加 Cookie 与 Referer（client.authorize 读取）。
type shareReq struct{ cookie, referer string }
type shareReqKey struct{}

func withShareReq(ctx context.Context, randsk, referer string) context.Context {
	x := shareReq{referer: referer}
	if randsk != "" {
		x.cookie = "BDCLND=" + randsk
	}
	return context.WithValue(ctx, shareReqKey{}, x)
}

// openShareAnonymous 不登录打开分享：只用 deps.HTTPClient，不带任何账号 Cookie。
func openShareAnonymous(ctx context.Context, ref vfs.ShareRef, deps vfs.Deps) (vfs.ShareSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "缺少网络客户端")
	}
	c := &client{web: true, ep: defaultEndpoints, hc: deps.HTTPClient, log: deps.Log}
	return openShare(ctx, c, ref, true)
}

// OpenShare 以本账号身份打开分享（vfs.ShareOpener）。只有网页登录模式可用。
func (s *storage) OpenShare(ctx context.Context, ref vfs.ShareRef) (vfs.ShareSession, error) {
	if ref.Provider != driverID {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "这不是百度网盘的分享链接")
	}
	if !s.c.web {
		return nil, errOpenAPIShare()
	}
	return openShare(ctx, s.c, ref, false)
}

func errOpenAPIShare() error {
	return vfs.Errorf("share", "", vfs.ErrNotSupported,
		"百度网盘开放平台授权不能打开或转存别人的分享，请改用网页登录（扫码 / 内嵌登录页 / 粘贴 Cookie）")
}

// shareSession 是一个已通过提取码校验的分享会话。
type shareSession struct {
	c    *client
	ref  vfs.ShareRef
	anon bool

	shareID int64
	uk      int64
	info    vfs.ShareInfo

	vmu    sync.Mutex // 串行化「令牌过期重新校验」，并发请求只校验一次
	mu     sync.Mutex
	randsk string               // 提取码校验得到的令牌（不落盘、不进日志）
	dirs   map[string]string    // 分享内目录路径 → 分享者网盘里的真实路径
	names  map[string]*dirNames // 分享内目录路径 → 该目录的命名表
	byID   map[int64]sharedItem // fs_id → 条目（转存时查真实名字）
}

// dirNames 记录一个目录里已分配的名字，保证翻页、重复列出时同一条目名字不变。
type dirNames struct {
	byID map[int64]string
	used map[string]bool
}

type sharedItem struct {
	name  string // 网盘里的真实名字
	isDir bool
}

var (
	_ vfs.ShareSession = (*shareSession)(nil)
	_ vfs.ShareOpener  = (*storage)(nil)
	_ vfs.ShareSaver   = (*storage)(nil)
)

func (ss *shareSession) Ref() vfs.ShareRef   { return ss.ref }
func (ss *shareSession) Info() vfs.ShareInfo { return ss.info }
func (ss *shareSession) Anonymous() bool     { return ss.anon }

func (ss *shareSession) token() string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.randsk
}

func (ss *shareSession) referer() string { return "https://pan.baidu.com/s/" + ss.ref.ID }

// shareInfoResp 是 /api/shorturlinfo 的返回。
type shareInfoResp struct {
	ShareID  bdInt  `json:"shareid"`
	UK       bdInt  `json:"uk"`
	Title    string `json:"title"`
	Ctime    bdInt  `json:"ctime"`
	Username string `json:"share_username"`
}

func openShare(ctx context.Context, c *client, ref vfs.ShareRef, anon bool) (*shareSession, error) {
	if !shareIDRe.MatchString(ref.ID) {
		return nil, vfs.Errorf("share", "", vfs.ErrInvalidPath, "百度网盘分享链接不正确")
	}
	ss := &shareSession{c: c, ref: ref, anon: anon, dirs: map[string]string{"/": ""},
		names: map[string]*dirNames{}, byID: map[int64]sharedItem{}}
	ss.ref.Password = strings.TrimSpace(ref.Password)
	if ss.ref.Password != "" {
		if err := ss.verify(ctx); err != nil {
			return nil, err
		}
	}
	var res shareInfoResp
	q := url.Values{"shorturl": {ref.ID}, "root": {"1"}}
	err := c.call(withShareReq(ctx, ss.token(), ss.referer()), http.MethodGet, c.ep.Pan+"/api/shorturlinfo", q, nil, false, &res)
	if err != nil {
		return nil, ss.mapErr("info", "", err)
	}
	if res.ShareID == 0 || res.UK == 0 {
		return nil, vfs.Errorf("share", "", vfs.ErrShareUnavailable, "百度网盘没有返回分享信息，分享可能已失效")
	}
	ss.shareID, ss.uk = int64(res.ShareID), int64(res.UK)
	ss.info = vfs.ShareInfo{Title: cleanText(res.Title), Owner: cleanText(res.Username), FileCount: -1, TotalSize: -1}
	if res.Ctime > 0 {
		t := unixTime(res.Ctime)
		ss.info.Created = &t
	}
	return ss, nil
}

// verify 用提取码换取 randsk。
func (ss *shareSession) verify(ctx context.Context) error {
	var res struct {
		Randsk string `json:"randsk"`
	}
	q := url.Values{"surl": {ss.ref.ID[1:]}, "t": {strconv.FormatInt(shareNow().UnixMilli(), 10)}}
	form := url.Values{"pwd": {ss.ref.Password}, "vcode": {""}, "vcode_str": {""}}
	rctx := withShareReq(ctx, "", "https://pan.baidu.com/share/init?surl="+url.QueryEscape(ss.ref.ID[1:]))
	if err := ss.c.call(rctx, http.MethodPost, ss.c.ep.Pan+"/share/verify", q, &body{form: form}, false, &res); err != nil {
		return ss.mapErr("verify", "", err)
	}
	if res.Randsk == "" || strings.ContainsAny(res.Randsk, ";\r\n ") {
		return vfs.Errorf("share", "", vfs.ErrUnavailable, "百度网盘没有返回提取码校验结果，请稍后重试")
	}
	ss.mu.Lock()
	ss.randsk = res.Randsk
	ss.mu.Unlock()
	return nil
}

// withReverify 调用 fn；分享令牌过期（网盘报提取码校验失败）且有提取码时重新校验一次再试。
func (ss *shareSession) withReverify(ctx context.Context, fn func(randsk string) error) error {
	used := ss.token()
	err := fn(used)
	var ae *apiError
	if err == nil || ss.ref.Password == "" || !errors.As(err, &ae) || !sharePwdErr(ae.Code) {
		return err
	}
	ss.vmu.Lock()
	if ss.token() == used { // 别的调用还没换过：自己换
		if verr := ss.verify(ctx); verr != nil {
			ss.vmu.Unlock()
			return verr
		}
	}
	ss.vmu.Unlock()
	return fn(ss.token())
}

// shareFile 是分享列表里的一项。
type shareFile struct {
	FsID           bdInt           `json:"fs_id"`
	Path           string          `json:"path"`
	ServerFilename string          `json:"server_filename"`
	Size           bdInt           `json:"size"`
	IsDir          bdInt           `json:"isdir"`
	ServerMtime    bdInt           `json:"server_mtime"`
	MD5            string          `json:"md5"`
	Thumbs         json.RawMessage `json:"thumbs"`
}

func (f shareFile) name() string {
	if f.ServerFilename != "" {
		return f.ServerFilename
	}
	return path.Base(f.Path)
}

// thumb 取 https 缩略图地址（thumbs 有时是对象、有时是空数组）。
func (f shareFile) thumb() string {
	var t map[string]string
	if len(f.Thumbs) == 0 || json.Unmarshal(f.Thumbs, &t) != nil {
		return ""
	}
	for _, k := range []string{"url3", "url2", "url1"} {
		if v := t[k]; strings.HasPrefix(v, "https://") {
			return v
		}
	}
	return ""
}

// List 列出分享内目录的一页（vfs.ShareSession）。cursor 是页码。
func (ss *shareSession) List(ctx context.Context, dir string, cursor string) ([]vfs.ShareEntry, string, error) {
	dir, err := vfs.CleanPath(dir)
	if err != nil {
		return nil, "", vfs.Errorf("share", dir, vfs.ErrInvalidPath, "分享内路径不正确")
	}
	page := 1
	if cursor != "" {
		if page, err = strconv.Atoi(cursor); err != nil || page < 1 {
			return nil, "", vfs.Errorf("share", dir, vfs.ErrInvalidPath, "分页标记不正确")
		}
	}
	ss.mu.Lock()
	real, ok := ss.dirs[dir]
	ss.mu.Unlock()
	if !ok {
		return nil, "", vfs.Errorf("share", dir, vfs.ErrNotExist, "分享里没有这个目录（请先列出它的上级目录）")
	}
	q := url.Values{"shorturl": {ss.ref.ID[1:]}, "page": {strconv.Itoa(page)}, "num": {strconv.Itoa(shareListNum)},
		"order": {"name"}, "desc": {"0"}, "showempty": {"0"}}
	if dir == "/" {
		q.Set("root", "1")
	} else {
		q.Set("dir", real)
	}
	var res struct {
		List []shareFile `json:"list"`
	}
	err = ss.withReverify(ctx, func(randsk string) error {
		res.List = nil
		return ss.c.call(withShareReq(ctx, randsk, ss.referer()), http.MethodGet, ss.c.ep.Pan+"/share/list", q, nil, false, &res)
	})
	if err != nil {
		return nil, "", ss.mapErr("list", dir, err)
	}
	out := make([]vfs.ShareEntry, 0, len(res.List))
	ss.mu.Lock()
	dn := ss.names[dir]
	if dn == nil {
		dn = &dirNames{byID: map[int64]string{}, used: map[string]bool{}}
		ss.names[dir] = dn
	}
	for _, f := range res.List {
		id := int64(f.FsID)
		raw := cleanText(f.name())
		if id == 0 || vfs.ValidName(raw) != nil {
			continue
		}
		isDir := f.IsDir != 0
		name, seen := dn.byID[id]
		if !seen {
			name = uniqueName(dn.used, raw, isDir)
			dn.byID[id], dn.used[name] = name, true
		}
		p := vfs.Join(dir, name)
		ss.byID[id] = sharedItem{name: f.name(), isDir: isDir}
		e := vfs.ShareEntry{Path: p, Name: name, IsDir: isDir, ModTime: unixTime(f.ServerMtime), ID: strconv.FormatInt(id, 10)}
		if isDir {
			e.Size = -1
			if f.Path != "" {
				ss.dirs[p] = f.Path
			}
		} else {
			e.Size = int64(f.Size)
			if f.MD5 != "" {
				// 分享列表里的 md5 是百度变换过的（实测含非十六进制字符），只作为驱动私有哈希。
				e.Hashes = map[string]string{"baidu_md5": strings.ToLower(f.MD5)}
			}
			e.Thumb = f.thumb()
		}
		out = append(out, e)
	}
	ss.mu.Unlock()
	next := ""
	if len(res.List) >= shareListNum {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

// uniqueName 同目录重名时第二个起加 " (2)"、" (3)"……（文件加在扩展名之前）。
func uniqueName(used map[string]bool, name string, isDir bool) string {
	if !used[name] {
		return name
	}
	base, ext := name, ""
	if !isDir {
		if e := path.Ext(name); e != "" && e != name {
			base, ext = strings.TrimSuffix(name, e), e
		}
	}
	for i := 2; ; i++ {
		n := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if !used[n] {
			return n
		}
	}
}

// cleanText 去掉外部文本里的控制字符。
func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
}

// SaveShare 把分享里的条目转存到本账号（vfs.ShareSaver），由百度服务端完成。
func (s *storage) SaveShare(ctx context.Context, sess vfs.ShareSession, opt vfs.ShareSaveOptions) (vfs.ShareSaveResult, error) {
	var res vfs.ShareSaveResult
	if !s.c.web {
		return res, errOpenAPIShare()
	}
	src, ok := sess.(*shareSession)
	if !ok || src.ref.Provider != driverID {
		return res, vfs.Errorf("share", "", vfs.ErrNotSupported, "这不是百度网盘的分享")
	}
	dst, err := vfs.CleanPath(opt.DstDir)
	if err != nil {
		return res, vfs.Errorf("share", opt.DstDir, vfs.ErrInvalidPath, "目标目录不正确")
	}
	ondup := ""
	switch opt.Conflict {
	case "", "rename":
		ondup = "newcopy"
	case "overwrite":
		ondup = "overwrite"
	case "skip", "error":
	default:
		return res, vfs.Errorf("share", dst, vfs.ErrNotSupported, "不支持的冲突策略")
	}
	// 转存要用本账号校验过的会话（匿名会话或别的账号打开的会话重新校验一次）。
	own := src
	if src.c != s.c {
		if own, err = openShare(ctx, s.c, src.ref, false); err != nil {
			return res, err
		}
	}
	type item struct {
		e    vfs.ShareEntry
		id   int64
		name string // 网盘里的真实名字
	}
	var items []item
	for _, e := range opt.Entries {
		id, perr := strconv.ParseInt(e.ID, 10, 64)
		if perr != nil || id <= 0 {
			if res.Failed == nil {
				res.Failed = map[string]string{}
			}
			res.Failed[e.Path] = "条目标识不正确"
			continue
		}
		name := e.Name
		src.mu.Lock()
		if r, ok := src.byID[id]; ok {
			name = r.name
		}
		src.mu.Unlock()
		items = append(items, item{e: e, id: id, name: name})
	}
	dstFull := s.full(dst)
	defer s.forget(dstFull) // 转存后目标目录的缓存一律作废
	if opt.Conflict == "skip" || opt.Conflict == "error" {
		existing, lerr := s.childNames(ctx, dstFull)
		if lerr != nil {
			return res, wrapErr("share", dst, lerr)
		}
		kept := items[:0]
		for _, it := range items {
			if existing[it.name] {
				if opt.Conflict == "error" {
					return res, vfs.Errorf("share", vfs.Join(dst, it.name), vfs.ErrExist, "目标目录里已有同名的「%s」", it.name)
				}
				res.Skipped = append(res.Skipped, it.e.Path)
				continue
			}
			kept = append(kept, it)
		}
		items = kept
	}
	total := len(items)
	if opt.Progress != nil {
		opt.Progress(0, total)
	}
	renamed := false
	for start := 0; start < total; start += shareSaveBatch {
		end := min(start+shareSaveBatch, total)
		batch := items[start:end]
		ids := make([]int64, len(batch))
		for i, it := range batch {
			ids[i] = it.id
		}
		tos, terr := own.transfer(ctx, s.c, ids, dstFull, ondup)
		if terr != nil {
			if start > 0 {
				res.Note = fmt.Sprintf("前 %d 项已转存，其余未完成", start)
			}
			return res, terr
		}
		for _, it := range batch {
			// 拿不到网盘返回的新路径时按「目标目录/名字」给出（docs/drivers.md §5）。
			p := vfs.Join(dst, it.name)
			if to, ok := tos[it.id]; ok {
				if rp, ok := s.rel(to); ok {
					p = rp
				}
				if path.Base(to) != it.name {
					renamed = true
				}
			}
			res.Saved = append(res.Saved, p)
		}
		if opt.Progress != nil {
			opt.Progress(end, total)
		}
	}
	if renamed {
		res.Note = "目标目录里有同名条目，百度网盘自动给转存的条目改了名"
	}
	return res, nil
}

// childNames 列出目标目录里已有的名字（网盘完整路径）。目录不存在时为空。
func (s *storage) childNames(ctx context.Context, full string) (map[string]bool, error) {
	names := map[string]bool{}
	for start := 0; ; start += listLimitMax {
		files, err := s.c.listDir(ctx, full, start, listLimitMax)
		if err != nil {
			var ae *apiError
			if errors.As(err, &ae) && ae.notFound() {
				return names, nil
			}
			return nil, err
		}
		for _, f := range files {
			names[f.name()] = true
		}
		if len(files) < listLimitMax {
			return names, nil
		}
	}
}

// transferResp 是 /share/transfer 与 /share/taskquery 的返回。
type transferResp struct {
	TaskID bdInt  `json:"task_id"`
	Status string `json:"status"`
	TaskNo bdInt  `json:"task_errno"`
	Extra  struct {
		List []transferItem `json:"list"`
	} `json:"extra"`
	List []transferItem `json:"list"`
	Info []struct {
		Path  string `json:"path"`
		Errno bdInt  `json:"errno"`
	} `json:"info"`
	TargetNums  bdInt `json:"target_file_nums"`
	TargetLimit bdInt `json:"target_file_nums_limit"`
}

type transferItem struct {
	From     string `json:"from"`
	To       string `json:"to"`
	FromFsID bdInt  `json:"from_fs_id"`
}

// transfer 转存一批条目到 dstFull，返回 fs_id → 网盘里的新路径（拿得到时）。as 是转存所用账号的 client。
func (ss *shareSession) transfer(ctx context.Context, as *client, ids []int64, dstFull, ondup string) (map[int64]string, error) {
	fl, _ := json.Marshal(ids)
	form := url.Values{"fsidlist": {string(fl)}, "path": {dstFull}}
	var res transferResp
	err := ss.withReverify(ctx, func(randsk string) error {
		res = transferResp{}
		sekey, _ := url.QueryUnescape(randsk)
		q := url.Values{"shareid": {itoa(ss.shareID)}, "from": {itoa(ss.uk)}, "sekey": {sekey}, "async": {"1"}}
		if ondup != "" {
			q.Set("ondup", ondup)
		}
		return as.call(withShareReq(ctx, randsk, ss.referer()), http.MethodPost, as.ep.Pan+"/share/transfer", q, &body{form: form}, true, &res)
	})
	if err != nil {
		return nil, ss.saveErr(dstFull, err, res)
	}
	items := res.Extra.List
	if res.TaskID != 0 && len(items) == 0 {
		if items, err = ss.waitTask(ctx, as, int64(res.TaskID)); err != nil {
			return nil, err
		}
	}
	out := map[int64]string{}
	for _, it := range items {
		if it.FromFsID != 0 && it.To != "" {
			out[int64(it.FromFsID)] = it.To
		}
	}
	return out, nil
}

// waitTask 轮询异步转存任务直到完成。
func (ss *shareSession) waitTask(ctx context.Context, as *client, taskID int64) ([]transferItem, error) {
	deadline := shareNow().Add(shareTaskTimeout)
	for {
		if err := sleepCtx(ctx, shareTaskInterval); err != nil {
			return nil, wrapErr("share", "", err)
		}
		var res transferResp
		q := url.Values{"taskid": {itoa(taskID)}}
		if err := as.call(withShareReq(ctx, "", ss.referer()), http.MethodGet, as.ep.Pan+"/share/taskquery", q, nil, false, &res); err != nil {
			return nil, ss.saveErr("", err, res)
		}
		switch res.Status {
		case "success":
			if len(res.List) > 0 {
				return res.List, nil
			}
			return res.Extra.List, nil
		case "failed":
			code := int64(res.TaskNo)
			if code == 0 {
				code = 31
			}
			return nil, ss.saveErr("", &apiError{Code: code}, res)
		}
		if shareNow().After(deadline) {
			return nil, vfs.Errorf("share", "", vfs.ErrUnavailable, "百度网盘的转存任务长时间没有完成，请稍后到网盘里查看结果")
		}
	}
}

// 分享相关的错误码（与文件接口的 errno 含义不同，单独映射）。
func sharePwdErr(code int64) bool { return code == -9 || code == -12 }

var shareVerifyCodes = map[int64]bool{-62: true, -19: true, -20: true, 9019: true, 9400: true, 9500: true}

var shareGoneTexts = map[int64]string{
	-7:  "分享已被删除或取消",
	-8:  "分享已过期",
	-21: "分享已被取消",
	105: "分享链接不存在",
	115: "该文件禁止分享",
	116: "分享不存在",
	117: "分享已过期",
	140: "分享链接不存在或已失效",
	-70: "分享的文件疑似含有病毒，已被屏蔽",
}

// mapErr 把打开 / 浏览分享时的错误转成 vfs 错误。stage：verify / info / list。
func (ss *shareSession) mapErr(stage, p string, err error) error {
	var ae *apiError
	if !errors.As(err, &ae) {
		return wrapErr("share", p, err)
	}
	e := shareErr(stage, ae, ss.ref.Password != "")
	if e == nil {
		return wrapErr("share", p, err)
	}
	e.Path = p
	return e
}

func shareErr(stage string, ae *apiError, hadPwd bool) *vfs.Error {
	code := ae.Code
	detail := ""
	if ae.Msg != "" {
		detail = "：" + cleanText(ae.Msg)
	}
	mk := func(kind error, format string, args ...any) *vfs.Error {
		e := &vfs.Error{Op: "share", Kind: kind, Message: fmt.Sprintf(format, args...)}
		if kind == vfs.ErrRateLimited {
			e.Retry = time.Minute
		}
		return e
	}
	switch {
	case sharePwdErr(code):
		if hadPwd {
			return mk(vfs.ErrSharePassword, "提取码错误，请核对后重试")
		}
		return mk(vfs.ErrSharePassword, "这个分享需要提取码")
	case shareVerifyCodes[code]:
		return mk(vfs.ErrVerificationRequired, "百度网盘要求人工验证（错误码 %d），请在浏览器里打开这个分享链接完成验证后重试", code)
	case shareGoneTexts[code] != "":
		if stage == "save" && code == -8 {
			return mk(vfs.ErrExist, "目标目录里已有同名文件或文件夹")
		}
		return mk(vfs.ErrShareUnavailable, "%s", shareGoneTexts[code])
	case ae.rateLimited() && code != -62:
		return mk(vfs.ErrRateLimited, "百度网盘访问过于频繁，请稍后重试")
	case ae.authInvalid() || code == -4 || (stage == "save" && code == 3):
		return mk(vfs.ErrAuthExpired, "百度网盘登录已失效，请重新登录")
	case code == 9100 || code == 9200 || code == 9300:
		return mk(vfs.ErrPermission, "百度网盘账号因违规被限制使用该功能（错误码 %d）", code)
	case code == 2:
		switch stage {
		case "list":
			return mk(vfs.ErrNotExist, "分享里没有这个目录")
		case "save":
			return mk(vfs.ErrNotExist, "转存目标目录不存在")
		}
		return mk(vfs.ErrShareUnavailable, "分享链接不正确或已失效")
	}
	if stage == "save" {
		switch code {
		case -32, -10, 20:
			return mk(vfs.ErrQuotaExceeded, "百度网盘空间不足，无法转存")
		case -33:
			return mk(vfs.ErrQuotaExceeded, "一次转存的条目超过百度网盘的上限，请减少所选条目后重试")
		case -30, 4:
			return mk(vfs.ErrExist, "目标目录里已有同名文件或文件夹")
		case 111:
			return mk(vfs.ErrUnavailable, "百度网盘有其他转存任务正在进行，请稍后重试")
		case -31, 31, 114:
			return mk(vfs.ErrUnavailable, "百度网盘转存失败（错误码 %d）%s，请稍后重试", code, detail)
		}
	}
	return mk(vfs.ErrUnavailable, "百度网盘返回错误 %d%s", code, detail)
}

// saveErr 映射转存错误：errno 12 要看细节区分「超过单次转存上限」与「部分条目冲突」。
func (ss *shareSession) saveErr(dstFull string, err error, res transferResp) error {
	var ae *apiError
	if !errors.As(err, &ae) {
		return wrapErr("share", "", err)
	}
	if ae.Code == 12 {
		for _, in := range res.Info {
			switch in.Errno {
			case -30, 4, -8:
				return vfs.Errorf("share", "", vfs.ErrExist, "目标目录里已有同名文件或文件夹")
			case -32, -10:
				return vfs.Errorf("share", "", vfs.ErrQuotaExceeded, "百度网盘空间不足，无法转存")
			}
		}
		msg := "本次转存的文件数超过了百度网盘对本账号的单次转存上限（普通账号较少，会员更多），请减少所选文件分次转存，或开通会员后再试"
		if res.TargetLimit > 0 {
			msg = fmt.Sprintf("本次转存包含 %d 个文件，超过了百度网盘对本账号的单次转存上限 %d 个，请减少所选文件分次转存，或开通会员后再试",
				int64(res.TargetNums), int64(res.TargetLimit))
		}
		return vfs.Errorf("share", "", vfs.ErrQuotaExceeded, "%s", msg)
	}
	if e := shareErr("save", ae, ss.ref.Password != ""); e != nil {
		return e
	}
	return wrapErr("share", "", err)
}
