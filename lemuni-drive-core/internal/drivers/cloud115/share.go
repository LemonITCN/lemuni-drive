package cloud115

// 分享链接（docs/drivers.md §5，docs/drivers/cloud115.md「分享链接」）：识别 115 分享地址、列出分享内容、转存到本账号。
//
// 115 开放平台没有分享相关接口，浏览与转存走网页版接口（webapi.115.com 的 share/snap、share/receive），
// 需要网页版登录 Cookie（UID / CID / SEID / KID）。本驱动的登录方式都是开放平台授权，
// 所以另设一个可选的「网页 Cookie」字段（web_cookie），只用于分享（这里的浏览与转存，以及 myshare.go 的我的分享）；填写时会核对它与本存储是同一个 115 账号。
//
// 115 每次请求都带分享码与访问码，没有单独的分享令牌，不存在令牌过期的问题。
// 只用账号自身权益：遇到验证码、风控、转存上限直接返回对应错误，不重试绕过。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// shareEndpoints 是网页版接口根地址，测试里替换成 httptest 服务器。
type shareEndpoints struct {
	WebAPI string // webapi.115.com：share/snap、share/receive
	My     string // my.115.com：网页 Cookie 对应的账号
}

var (
	shareEpMu sync.RWMutex
	shareEps  = shareEndpoints{WebAPI: "https://webapi.115.com", My: "https://my.115.com"}

	// shareBatch 是一次 share/receive 提交的条目数（测试里调小以覆盖分批）。
	shareBatch = 100
	// sharePage 是一次 share/snap 列出的条目数。
	sharePage = 100
)

func currentShareEndpoints() shareEndpoints {
	shareEpMu.RLock()
	defer shareEpMu.RUnlock()
	return shareEps
}

func setShareEndpoints(e shareEndpoints) {
	shareEpMu.Lock()
	shareEps = e
	shareEpMu.Unlock()
}

const webUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"

func init() {
	vfs.RegisterShareProvider(vfs.ShareProvider{
		ID: "cloud115", Name: "115 网盘", NameEN: "115 Cloud",
		Hosts:         shareHosts,
		Parse:         parseShareURL,
		OpenAnonymous: openAnonymous,
	})
}

// shareHosts 是 115 分享链接用过的域名：115.com（含 www）、115cdn.com、anxia.com（115 的备用域名）。
var shareHosts = []string{"115.com", ".115.com", "115cdn.com", ".115cdn.com", "anxia.com", ".anxia.com"}

var shareCodeRe = regexp.MustCompile(`^[A-Za-z0-9]{4,32}$`)
var receiveCodeRe = regexp.MustCompile(`^[A-Za-z0-9]{4,8}$`)

// parseShareURL 认这些形态：
//   - https://115.com/s/<分享码>、https://115cdn.com/s/<分享码>、https://anxia.com/s/<分享码>（可带结尾的 / 与 #）；
//   - 地址参数 ?password=<访问码>（115 复制链接时自带），也认 pwd、receive_code；
//   - 旧形态 https://115.com/?share_code=<分享码>&receive_code=<访问码>。
func parseShareURL(u *url.URL, password string) (vfs.ShareRef, bool) {
	q := u.Query()
	code := ""
	p := strings.Trim(u.EscapedPath(), "/")
	if seg := strings.Split(p, "/"); len(seg) >= 2 && seg[0] == "s" {
		code = seg[1]
	} else if p == "" || p == "lb" {
		code = q.Get("share_code")
	}
	// 片段里也可能带 ?password=
	frag := u.Fragment
	if i := strings.Index(frag, "?"); i >= 0 {
		if fq, err := url.ParseQuery(frag[i+1:]); err == nil {
			for k, v := range fq {
				if q.Get(k) == "" && len(v) > 0 {
					q.Set(k, v[0])
				}
			}
		}
	}
	if !shareCodeRe.MatchString(code) {
		return vfs.ShareRef{}, false
	}
	for _, k := range []string{"password", "pwd", "receive_code"} {
		if v := strings.TrimSpace(q.Get(k)); receiveCodeRe.MatchString(v) {
			password = v
			break
		}
	}
	return vfs.ShareRef{Provider: "cloud115", URL: "https://115.com/s/" + code, ID: code, Password: strings.TrimSpace(password)}, true
}

// ---------- 网页版接口 ----------

// webClient 调用 115 网页版接口。cookie 为空表示匿名。
type webClient struct {
	hc     *http.Client
	cookie string
}

// normalizeCookie 整理粘贴的 Cookie：去掉「Cookie:」前缀、换行与多余空白。
func normalizeCookie(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 7 && strings.EqualFold(s[:7], "cookie:") {
		s = strings.TrimSpace(s[7:])
	}
	var parts []string
	for _, p := range strings.Split(strings.NewReplacer("\r", "", "\n", ";").Replace(s), ";") {
		p = strings.TrimSpace(p)
		if p != "" && strings.Contains(p, "=") {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "; ")
}

// webEnvelope 是网页版接口的外层。
type webEnvelope struct {
	State   bool            `json:"state"`
	Error   string          `json:"error"`
	Msg     string          `json:"msg"`
	Message string          `json:"message"`
	Errno   flexInt         `json:"errno"`
	ErrNo   flexInt         `json:"errNo"`
	Code    flexInt         `json:"code"`
	Data    json.RawMessage `json:"data"`
}

func (e webEnvelope) text() string {
	for _, s := range []string{e.Error, e.Msg, e.Message} {
		if s != "" {
			return s
		}
	}
	return ""
}

func (e webEnvelope) errno() int64 {
	for _, n := range []flexInt{e.Errno, e.ErrNo, e.Code} {
		if n != 0 {
			return int64(n)
		}
	}
	return 0
}

// classifyShare 把分享接口的错误归类（docs/drivers.md §5 第 6 条）。anon 表示匿名请求。
func classifyShare(errno int64, msg string, anon bool) error {
	m := strings.ToLower(msg)
	has := func(keys ...string) bool {
		for _, k := range keys {
			if strings.Contains(m, k) {
				return true
			}
		}
		return false
	}
	kind := vfs.ErrUnavailable
	text := ""
	switch {
	case has("访问码", "提取码", "接收码", "receive_code", "receive code"):
		kind, text = vfs.ErrSharePassword, "需要访问码，或访问码不正确"
	case errno == 911 || has("验证", "captcha", "风控", "滑块", "安全"):
		kind, text = vfs.ErrVerificationRequired, "网盘要求人工验证（验证码 / 风控），请在浏览器里打开这个链接完成验证后重试"
	case errno == 990001 || has("登录", "login"):
		if anon {
			kind, text = vfs.ErrNotSupported, "115 要求登录后才能查看这个分享，请添加 115 存储并在高级设置里填写网页 Cookie"
		} else {
			kind, text = vfs.ErrAuthExpired, "网页 Cookie 已失效，请在存储设置里重新填写"
		}
	case has("取消", "过期", "失效", "不存在", "删除", "违规", "屏蔽", "审核", "封禁", "举报", "forbid"):
		kind, text = vfs.ErrShareUnavailable, "分享已失效（过期、取消、删除或被屏蔽）"
	case has("上限", "超过", "超出", "空间不足", "容量", "会员"):
		kind, text = vfs.ErrQuotaExceeded, "超过账号权益（单次转存数量上限或容量不足）"
	case has("频繁", "稍后", "too many"):
		kind, text = vfs.ErrRateLimited, "请求过于频繁，请稍后再试"
	}
	detail := netdisk.SanitizeMsg(msg)
	if text == "" {
		text = detail
		if text == "" {
			text = "错误 " + strconv.FormatInt(errno, 10)
		}
	} else if detail != "" && kind != vfs.ErrSharePassword {
		text += "（" + detail + "）"
	}
	return &vfs.Error{Op: "share", Kind: kind, Message: name + "：" + text}
}

func (w *webClient) do(ctx context.Context, method, u string, form url.Values, idempotent bool) (webEnvelope, error) {
	env, _, err := w.doRaw(ctx, method, u, form, idempotent)
	return env, err
}

// doRaw 同 do，另外返回整个响应体（有的接口数据在顶层，不在 data 里）。
func (w *webClient) doRaw(ctx context.Context, method, u string, form url.Values, idempotent bool) (webEnvelope, []byte, error) {
	body := ""
	if method == http.MethodPost {
		body = form.Encode()
	} else if len(form) > 0 {
		u += "?" + form.Encode()
	}
	resp, err := netdisk.Do(ctx, w.hc, "share", name, idempotent, func() (*http.Request, error) {
		var r *http.Request
		var err error
		if method == http.MethodPost {
			r, err = http.NewRequest(method, u, strings.NewReader(body))
			if r != nil {
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
		} else {
			r, err = http.NewRequest(method, u, nil)
		}
		if err != nil {
			return nil, err
		}
		r.Header.Set("Accept", "application/json, text/plain, */*")
		r.Header.Set("User-Agent", webUA)
		r.Header.Set("Referer", "https://115.com/")
		if w.cookie != "" {
			r.Header.Set("Cookie", w.cookie)
		}
		return r, nil
	})
	if err != nil {
		return webEnvelope{}, nil, err
	}
	var env webEnvelope
	if json.Unmarshal(resp.Body, &env) != nil {
		if resp.Status == http.StatusForbidden {
			return webEnvelope{}, nil, classifyShare(911, "安全验证", w.cookie == "")
		}
		return webEnvelope{}, nil, vfs.Errorf("share", "", vfs.ErrUnavailable, "%s返回了无法识别的内容（HTTP %d）", name, resp.Status)
	}
	if !env.State {
		return env, resp.Body, classifyShare(env.errno(), env.text(), w.cookie == "")
	}
	return env, resp.Body, nil
}

// ---------- 分享内容 ----------

type snapItem struct {
	Fid flexStr `json:"fid"`
	Cid flexStr `json:"cid"`
	N   string  `json:"n"`
	S   flexInt `json:"s"`
	T   flexStr `json:"t"`
	Te  flexStr `json:"te"`
	Sha string  `json:"sha"`
}

type snapData struct {
	Count     flexInt `json:"count"`
	ShareInfo struct {
		Title      string  `json:"share_title"`
		FileSize   flexInt `json:"file_size"`
		CreateTime flexInt `json:"create_time"`
		ExpireTime flexInt `json:"expire_time"`
	} `json:"shareinfo"`
	UserInfo struct {
		UserName string `json:"user_name"`
	} `json:"userinfo"`
	List []snapItem `json:"list"`
}

// parseWebTime 解析网页版的时间（Unix 秒或「2006-01-02 15:04」）。
func parseWebTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return netdisk.UnixAuto(n)
	}
	loc := time.FixedZone("CST", 8*3600)
	for _, f := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(f, s, loc); err == nil {
			return t
		}
	}
	return time.Time{}
}

func snap(ctx context.Context, w *webClient, ref vfs.ShareRef, cid string, offset, limit int) (snapData, error) {
	q := url.Values{"share_code": {ref.ID}, "receive_code": {ref.Password}, "offset": {strconv.Itoa(offset)},
		"limit": {strconv.Itoa(limit)}, "cid": {cid}}
	env, err := w.do(ctx, http.MethodGet, currentShareEndpoints().WebAPI+"/share/snap", q, true)
	if err != nil {
		return snapData{}, err
	}
	var d snapData
	if len(env.Data) > 0 && env.Data[0] == '{' {
		if err := json.Unmarshal(env.Data, &d); err != nil {
			return snapData{}, vfs.Errorf("share", "", vfs.ErrUnavailable, "%s返回的分享数据格式不正确", name)
		}
	}
	return d, nil
}

// session 是一个已打开的 115 分享。
type session struct {
	ref  vfs.ShareRef
	info vfs.ShareInfo
	anon bool
	web  *webClient
	tree shareTree
}

var _ vfs.ShareSession = (*session)(nil)

func (s *session) Ref() vfs.ShareRef   { return s.ref }
func (s *session) Info() vfs.ShareInfo { return s.info }
func (s *session) Anonymous() bool     { return s.anon }

// String 不输出访问码（防止 %v 打印会话时泄露）。
func (s *session) String() string { return "115 分享 " + s.ref.ID }

func (s *session) List(ctx context.Context, dir, cursor string) ([]vfs.ShareEntry, string, error) {
	dir, id, err := s.tree.dirID(dir)
	if err != nil {
		return nil, "", err
	}
	off := 0
	if cursor != "" {
		if off, err = strconv.Atoi(cursor); err != nil || off < 0 {
			return nil, "", vfs.Errorf("share", dir, vfs.ErrInvalidPath, "分页游标不正确")
		}
	}
	d, err := snap(ctx, s.web, s.ref, id, off, sharePage)
	if err != nil {
		return nil, "", relabel(err, dir)
	}
	out := make([]vfs.ShareEntry, 0, len(d.List))
	for _, it := range d.List {
		e := vfs.ShareEntry{Name: it.N, ModTime: parseWebTime(string(it.T))}
		if e.ModTime.IsZero() {
			e.ModTime = parseWebTime(string(it.Te))
		}
		if it.Fid == "" {
			e.IsDir, e.ID, e.Size = true, string(it.Cid), -1
		} else {
			e.ID, e.Size = string(it.Fid), int64(it.S)
			if len(it.Sha) == 40 {
				e.Hashes = map[string]string{vfs.HashSHA1: strings.ToLower(it.Sha)}
			}
		}
		if e.ID == "" {
			continue
		}
		out = append(out, s.tree.add(dir, e))
	}
	next := ""
	if n := off + len(d.List); len(d.List) > 0 && int64(n) < int64(d.Count) {
		next = strconv.Itoa(n)
	}
	return out, next, nil
}

func relabel(err error, p string) error { return netdisk.Relabel(err, "share", p) }

// open 校验分享码与访问码，读出分享信息。
func open(ctx context.Context, ref vfs.ShareRef, w *webClient) (*session, error) {
	if ref.Provider != "cloud115" {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "不是 115 网盘的分享链接")
	}
	d, err := snap(ctx, w, ref, "", 0, 1)
	if err != nil {
		return nil, err
	}
	info := vfs.ShareInfo{Title: d.ShareInfo.Title, Owner: d.UserInfo.UserName, FileCount: -1, TotalSize: -1}
	if d.ShareInfo.FileSize > 0 {
		info.TotalSize = int64(d.ShareInfo.FileSize)
	}
	if t := netdisk.UnixAuto(int64(d.ShareInfo.CreateTime)); !t.IsZero() {
		info.Created = &t
	}
	if t := netdisk.UnixAuto(int64(d.ShareInfo.ExpireTime)); !t.IsZero() {
		info.Expires = &t
		if t.Before(time.Now()) {
			return nil, vfs.Errorf("share", "", vfs.ErrShareUnavailable, "%s：分享已过期", name)
		}
	}
	return &session{ref: ref, info: info, anon: w.cookie == "", web: w, tree: newShareTree("")}, nil
}

func openAnonymous(ctx context.Context, ref vfs.ShareRef, deps vfs.Deps) (vfs.ShareSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	return open(ctx, ref, &webClient{hc: deps.HTTPClient})
}

// ---------- 存储实例：以本账号打开与转存 ----------

// storage 是 115 存储实例：netdisk 框架的存储加上分享浏览与转存。
// 创建 / 列出 / 取消自己的分享由 backend 实现 netdisk.ShareBackend（myshare.go），与这里共用同一个网页账号。
type storage struct {
	*netdisk.CopyStorage
	acct *webAcct
}

var (
	_ vfs.ShareOpener = (*storage)(nil)
	_ vfs.ShareSaver  = (*storage)(nil)
)

// webAcct 是本存储的网页版账号（网页 Cookie），存储与 backend 共用：核对一次账号后缓存结果。
type webAcct struct {
	hc     *http.Client
	cookie string // 网页 Cookie（可为空）
	userID string // 本存储的 115 账号 ID（开放平台登录时写入）

	mu      sync.Mutex
	checked bool   // 已核对网页 Cookie 与本存储是同一账号
	webUID  string // 网页 Cookie 对应的账号 ID
}

// 没填网页 Cookie 时各功能的说明。
const (
	noCookieShareOpen = "115 开放平台授权不能打开或转存分享：请在本存储的高级设置里填写「网页 Cookie」（网页版登录后复制的 Cookie），或改用网页登录的 115 存储"
	noCookieMyShare   = "115 开放平台授权不能创建或管理分享：请在本存储的高级设置里填写「网页 Cookie」（网页版登录后复制的 Cookie）"
)

// get 返回网页版客户端，第一次使用时核对网页 Cookie 与本存储是同一个账号。没填 Cookie 时返回 ErrNotSupported（说明文字为 missing）。
func (a *webAcct) get(ctx context.Context, missing string) (*webClient, string, error) {
	if a == nil || a.cookie == "" {
		return nil, "", vfs.Errorf("share", "", vfs.ErrNotSupported, "%s", missing)
	}
	w := &webClient{hc: a.hc, cookie: a.cookie}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.checked {
		return w, a.webUID, nil
	}
	env, err := w.do(ctx, http.MethodGet, currentShareEndpoints().My+"/", url.Values{"ct": {"ajax"}, "ac": {"nav"}}, true)
	if err != nil {
		if vfs.KindOf(err) == vfs.ErrAuthExpired || vfs.KindOf(err) == vfs.ErrNotSupported {
			return nil, "", vfs.Errorf("share", "", vfs.ErrAuthExpired, "%s：网页 Cookie 已失效，请在存储设置里重新填写", name)
		}
		return nil, "", err
	}
	var d struct {
		UserID flexStr `json:"user_id"`
	}
	_ = json.Unmarshal(env.Data, &d)
	uid := string(d.UserID)
	if uid == "" {
		return nil, "", vfs.Errorf("share", "", vfs.ErrAuthExpired, "%s：网页 Cookie 已失效，请在存储设置里重新填写", name)
	}
	if a.userID != "" && uid != a.userID {
		return nil, "", vfs.Errorf("share", "", vfs.ErrInvalidConfig, "%s：填写的网页 Cookie 与本存储登录的不是同一个 115 账号", name)
	}
	a.checked, a.webUID = true, uid
	return w, uid, nil
}

// webAccount 返回打开 / 转存分享用的网页版客户端。
func (s *storage) webAccount(ctx context.Context) (*webClient, string, error) {
	return s.acct.get(ctx, noCookieShareOpen)
}

func (s *storage) OpenShare(ctx context.Context, ref vfs.ShareRef) (vfs.ShareSession, error) {
	if ref.Provider != "cloud115" {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "不是 115 网盘的分享链接")
	}
	w, _, err := s.webAccount(ctx)
	if err != nil {
		return nil, err
	}
	return open(ctx, ref, w)
}

func (s *storage) SaveShare(ctx context.Context, ss vfs.ShareSession, opt vfs.ShareSaveOptions) (vfs.ShareSaveResult, error) {
	sess, ok := ss.(*session)
	if !ok {
		return vfs.ShareSaveResult{}, vfs.Errorf("share_save", "", vfs.ErrNotSupported, "不是 115 网盘的分享，不能由 115 存储直接转存")
	}
	w, uid, err := s.webAccount(ctx)
	if err != nil {
		return vfs.ShareSaveResult{}, err
	}
	plan, err := prepareSave(ctx, s, &sess.tree, opt, false)
	if err != nil {
		return plan.res, err
	}
	res := plan.res
	total, done := len(plan.items), 0
	report := func() {
		if opt.Progress != nil {
			opt.Progress(done, total)
		}
	}
	report()
	for i := 0; i < len(plan.items); i += shareBatch {
		batch := plan.items[i:min(i+shareBatch, len(plan.items))]
		ids := make([]string, len(batch))
		for j, e := range batch {
			ids[j] = e.ID
		}
		form := url.Values{"user_id": {uid}, "share_code": {sess.ref.ID}, "receive_code": {sess.ref.Password},
			"file_id": {strings.Join(ids, ",")}, "cid": {plan.dstID}}
		// 转存重复提交会多出一份，不自动重试。
		if _, err := w.do(ctx, http.MethodPost, currentShareEndpoints().WebAPI+"/share/receive", form, false); err != nil {
			plan.finish(ctx)
			return res, relabel(err, opt.DstDir)
		}
		for _, e := range batch {
			res.Saved = append(res.Saved, vfs.Join(opt.DstDir, e.Name))
		}
		done += len(batch)
		report()
	}
	if plan.conflicts > 0 {
		res.Note = "目标目录里已有同名条目，115 网盘允许同名，转存后可能出现同名的两份"
	}
	plan.finish(ctx)
	return res, nil
}
