package pan123

// 分享链接（docs/drivers.md §5，docs/drivers/pan123.md「分享链接」）：识别 123 云盘分享地址（含各个镜像域名）、
// 列出分享内容、转存到本账号。
//
// 123 云盘的分享页不登录也能浏览（share/get），所以有匿名打开。转存走网页版的 restful/goapi/v1/file/copy/save
// （返回任务 ID，再轮询 file/copy/save/get），
// 需要网页版登录令牌（浏览器 localStorage 里的 authorToken）；开放平台的 access_token 不能调用网页版接口，
// 所以另设一个可选的「网页登录令牌」字段（web_token），只用于转存，填写时核对它与本存储是同一个 123 账号。
//
// 123 云盘每次请求都带分享 Key 与提取码，没有单独的分享令牌，不存在令牌过期的问题。
// 只用账号自身权益：遇到验证码、风控、转存上限直接返回对应错误，不重试绕过。

import (
	"bytes"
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
	// Web 是网页版接口根（https://www.123pan.cn/api）。2026-12 查证：www.123pan.com/s/<key> 跳到
	// https://<uid>.share.123pan.cn/s/<key>，分享页的接口在同源 /api 下；www.123pan.cn/api 也能用，镜像域名的分享同样走这里。
	Web string
}

var (
	shareEpMu sync.RWMutex
	shareEps  = shareEndpoints{Web: "https://www.123pan.cn/api"}

	// shareBatch 是一次转存提交的条目数（测试里调小以覆盖分批）。
	shareBatch = 100
	// sharePage 是一次 share/get 列出的条目数（网页版上限 100）。
	sharePage = 100
	// copyPollEvery 是转存任务的轮询间隔。
	copyPollEvery = time.Second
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
		ID: "pan123", Name: "123 云盘", NameEN: "123Pan",
		Hosts:         shareHosts,
		Parse:         parseShareURL,
		OpenAnonymous: openAnonymous,
	})
}

// shareHosts 是 123 云盘分享链接用过的域名：主域名 123pan.com / 123pan.cn（含 <uid>.share.123pan.cn、
// <uid>.mshare.123pan.cn）与分享镜像 123684.com、123865.com、123912.com、123952.com、123592.com（都含 www）。
var shareHosts = []string{
	"123pan.com", ".123pan.com", "123pan.cn", ".123pan.cn",
	"123684.com", ".123684.com", "123865.com", ".123865.com", "123912.com", ".123912.com",
	"123952.com", ".123952.com", "123592.com", ".123592.com",
}

var (
	shareKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{4,64}$`)
	sharePwdRe = regexp.MustCompile(`^[A-Za-z0-9]{4,8}$`)
	// 地址里带的「提取码:xxxx」「提取码：xxxx」（123 云盘复制链接时常见，冒号后面可能有空格）
	pwdInURL = regexp.MustCompile(`(?:提取码|密码|pwd|password)\s*[:：=]\s*([A-Za-z0-9]{4,8})`)
)

// parseShareURL 认这些形态：
//   - https://www.123pan.com/s/<key>、/s/<key>.html、/ps/<key>、/123pan/<key>（key 里可以有 - 与 _），镜像域名与
//     https://<uid>.share.123pan.cn/s/<key> 同样；
//   - 参数 ?pwd=<提取码>，也认 password、sharePwd；
//   - 123 云盘复制的「https://www.123pan.com/s/<key>?提取码:abcd」与「…/s/<key> 提取码：abcd」（后者由引擎识别）。
func parseShareURL(u *url.URL, password string) (vfs.ShareRef, bool) {
	seg := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(seg) < 2 || (seg[0] != "s" && seg[0] != "ps" && seg[0] != "123pan") {
		return vfs.ShareRef{}, false
	}
	key := strings.TrimSuffix(seg[1], ".html")
	if !shareKeyRe.MatchString(key) {
		return vfs.ShareRef{}, false
	}
	q := u.Query()
	found := false
	for _, k := range []string{"pwd", "password", "sharePwd", "SharePwd"} {
		if v := strings.TrimSpace(q.Get(k)); sharePwdRe.MatchString(v) {
			password, found = v, true
			break
		}
	}
	if !found {
		raw := u.RawQuery + "#" + u.Fragment
		if dec, err := url.QueryUnescape(raw); err == nil {
			raw = dec
		}
		if m := pwdInURL.FindStringSubmatch(raw); m != nil {
			password = m[1]
		}
	}
	return vfs.ShareRef{Provider: "pan123", URL: "https://www.123pan.com/s/" + key, ID: key, Password: strings.TrimSpace(password)}, true
}

// ---------- 网页版接口 ----------

// webClient 调用 123 云盘网页版接口。token 为空表示匿名。
type webClient struct {
	hc    *http.Client
	token string
}

// normalizeToken 整理粘贴的网页登录令牌：去掉「Bearer 」前缀、引号与空白。
func normalizeToken(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 7 && strings.EqualFold(s[:7], "bearer ") {
		s = strings.TrimSpace(s[7:])
	}
	return strings.Trim(s, `"' `)
}

type webEnvelope struct {
	Code    flexNum         `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// flexNum 接受数字或数字字符串。
type flexNum int64

func (f *flexNum) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		fl, err2 := strconv.ParseFloat(s, 64)
		if err2 != nil {
			return err
		}
		n = int64(fl)
	}
	*f = flexNum(n)
	return nil
}

// classifyShare 把分享接口的错误归类（docs/drivers.md §5 第 6 条）。anon 表示没带登录令牌。
func classifyShare(code int64, status int, msg string, anon bool) error {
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
	case has("提取码", "密码", "sharepwd"):
		kind, text = vfs.ErrSharePassword, "需要提取码，或提取码不正确"
	case has("验证", "captcha", "风控", "滑块", "人机"):
		kind, text = vfs.ErrVerificationRequired, "网盘要求人工验证（验证码 / 风控），请在浏览器里打开这个链接完成验证后重试"
	case code == 401 || status == http.StatusUnauthorized || has("登录", "token"):
		if anon {
			kind, text = vfs.ErrNotSupported, "123 云盘要求登录，请添加 123 云盘存储并在高级设置里填写网页登录令牌"
		} else {
			kind, text = vfs.ErrAuthExpired, "网页登录令牌已失效，请在存储设置里重新填写"
		}
	case has("分享码", "失效", "过期", "取消", "不存在", "删除", "违规", "封禁", "屏蔽", "审核", "举报", "expired"):
		kind, text = vfs.ErrShareUnavailable, "分享已失效（过期、取消、删除或被屏蔽）"
	case code == codeTransferLimit || has("上限", "超过", "超出", "空间不足", "容量", "会员"):
		kind, text = vfs.ErrQuotaExceeded, "超过账号权益（单次转存数量上限或容量不足）"
	case code == 429 || status == http.StatusTooManyRequests || has("频繁", "稍后"):
		kind, text = vfs.ErrRateLimited, "请求过于频繁，请稍后再试"
	}
	detail := netdisk.SanitizeMsg(msg)
	if text == "" {
		text = detail
		if text == "" {
			text = "错误 " + strconv.FormatInt(code, 10)
		}
	} else if detail != "" && kind != vfs.ErrSharePassword {
		text += "（" + detail + "）"
	}
	return &vfs.Error{Op: "share", Kind: kind, Message: name + "：" + text}
}

func (w *webClient) do(ctx context.Context, method, path string, q url.Values, body any, idempotent bool) (webEnvelope, error) {
	u := currentShareEndpoints().Web + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var raw []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return webEnvelope{}, vfs.Wrap("share", "", vfs.ErrInvalidConfig, err)
		}
		raw = b
	}
	resp, err := netdisk.Do(ctx, w.hc, "share", name, idempotent, func() (*http.Request, error) {
		var r *http.Request
		var err error
		if raw != nil {
			r, err = http.NewRequest(method, u, bytes.NewReader(raw))
			if r != nil {
				r.Header.Set("Content-Type", "application/json;charset=UTF-8")
			}
		} else {
			r, err = http.NewRequest(method, u, nil)
		}
		if err != nil {
			return nil, err
		}
		r.Header.Set("Accept", "application/json, text/plain, */*")
		r.Header.Set("User-Agent", webUA)
		r.Header.Set("Referer", "https://www.123pan.cn/")
		r.Header.Set("Origin", "https://www.123pan.cn")
		r.Header.Set("platform", "web")
		r.Header.Set("App-Version", "3")
		if w.token != "" {
			r.Header.Set("Authorization", "Bearer "+w.token)
		}
		return r, nil
	})
	if err != nil {
		return webEnvelope{}, err
	}
	var env webEnvelope
	if json.Unmarshal(resp.Body, &env) != nil {
		if resp.Status == http.StatusForbidden {
			return webEnvelope{}, classifyShare(403, resp.Status, "风控", w.token == "")
		}
		return webEnvelope{}, vfs.Errorf("share", "", vfs.ErrUnavailable, "%s返回了无法识别的内容（HTTP %d）", name, resp.Status)
	}
	if env.Code != 0 || resp.Status >= 400 {
		return env, classifyShare(int64(env.Code), resp.Status, env.Message, w.token == "")
	}
	return env, nil
}

// ---------- 分享内容 ----------

type shareFile struct {
	FileID    flexNum `json:"FileId"`
	FileName  string  `json:"FileName"`
	Type      int     `json:"Type"` // 1 目录
	Size      int64   `json:"Size"`
	Etag      string  `json:"Etag"`
	S3KeyFlag string  `json:"S3KeyFlag"`
	UpdateAt  string  `json:"UpdateAt"`
	CreateAt  string  `json:"CreateAt"`
}

type shareGet struct {
	Next     json.RawMessage `json:"Next"`
	Expired  bool            `json:"Expired"`
	InfoList []shareFile     `json:"InfoList"`
}

func (g shareGet) hasNext() bool {
	s := strings.Trim(strings.TrimSpace(string(g.Next)), `"`)
	return s != "" && s != "-1" && s != "null"
}

// parseWebTime 解析网页版的时间（RFC 3339 或「2006-01-02 15:04:05」）。
func parseWebTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", s, time.FixedZone("CST", 8*3600)); err == nil {
		return t
	}
	return time.Time{}
}

func listShare(ctx context.Context, w *webClient, ref vfs.ShareRef, parentID string, page, limit int) (shareGet, error) {
	q := url.Values{"limit": {strconv.Itoa(limit)}, "next": {"0"}, "orderBy": {"file_name"}, "orderDirection": {"asc"},
		"shareKey": {ref.ID}, "ParentFileId": {parentID}, "Page": {strconv.Itoa(page)}, "event": {"homeListFile"}, "operateType": {"1"}}
	if ref.Password != "" {
		q.Set("SharePwd", ref.Password)
	}
	env, err := w.do(ctx, http.MethodGet, "/share/get", q, nil, true)
	if err != nil {
		return shareGet{}, err
	}
	var g shareGet
	if len(env.Data) > 0 && env.Data[0] == '{' {
		if err := json.Unmarshal(env.Data, &g); err != nil {
			return shareGet{}, vfs.Errorf("share", "", vfs.ErrUnavailable, "%s返回的分享数据格式不正确", name)
		}
	}
	if g.Expired {
		return shareGet{}, vfs.Errorf("share", "", vfs.ErrShareUnavailable, "%s：分享已过期", name)
	}
	return g, nil
}

// fileMeta 是转存时要原样提交的条目信息。
type fileMeta struct {
	size int64
	etag string
	typ  int
}

// session 是一个已打开的 123 云盘分享。
type session struct {
	ref  vfs.ShareRef
	info vfs.ShareInfo
	anon bool
	web  *webClient
	tree shareTree

	mu   sync.Mutex
	meta map[string]fileMeta
}

var _ vfs.ShareSession = (*session)(nil)

func (s *session) Ref() vfs.ShareRef   { return s.ref }
func (s *session) Info() vfs.ShareInfo { return s.info }
func (s *session) Anonymous() bool     { return s.anon }

// String 不输出提取码（防止 %v 打印会话时泄露）。
func (s *session) String() string { return "123 云盘分享 " + s.ref.ID }

func (s *session) List(ctx context.Context, dir, cursor string) ([]vfs.ShareEntry, string, error) {
	dir, id, err := s.tree.dirID(dir)
	if err != nil {
		return nil, "", err
	}
	page := 1
	if cursor != "" {
		if page, err = strconv.Atoi(cursor); err != nil || page < 1 || page > 100000 {
			return nil, "", vfs.Errorf("share", dir, vfs.ErrInvalidPath, "分页游标不正确")
		}
	}
	g, err := listShare(ctx, s.web, s.ref, id, page, sharePage)
	if err != nil {
		return nil, "", netdisk.Relabel(err, "share", dir)
	}
	out := make([]vfs.ShareEntry, 0, len(g.InfoList))
	s.mu.Lock()
	for _, f := range g.InfoList {
		fid := strconv.FormatInt(int64(f.FileID), 10)
		if f.FileID == 0 {
			continue
		}
		e := vfs.ShareEntry{Name: f.FileName, ID: fid, IsDir: f.Type == 1, Size: f.Size, ModTime: parseWebTime(f.UpdateAt)}
		if e.ModTime.IsZero() {
			e.ModTime = parseWebTime(f.CreateAt)
		}
		if e.IsDir {
			e.Size = -1
		} else if len(f.Etag) == 32 {
			e.Hashes = map[string]string{vfs.HashMD5: strings.ToLower(f.Etag)}
		}
		s.meta[fid] = fileMeta{size: f.Size, etag: f.Etag, typ: f.Type}
		out = append(out, e)
	}
	s.mu.Unlock()
	for i := range out {
		out[i] = s.tree.add(dir, out[i])
	}
	next := ""
	if g.hasNext() && len(g.InfoList) > 0 {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

// open 校验分享 Key 与提取码。123 云盘没有单独的分享信息接口，标题与统计留空（由引擎递归统计）。
func open(ctx context.Context, ref vfs.ShareRef, w *webClient) (*session, error) {
	if ref.Provider != "pan123" {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "不是 123 云盘的分享链接")
	}
	if _, err := listShare(ctx, w, ref, "0", 1, 1); err != nil {
		return nil, err
	}
	return &session{ref: ref, info: vfs.ShareInfo{FileCount: -1, TotalSize: -1}, anon: w.token == "", web: w,
		tree: newShareTree("0"), meta: map[string]fileMeta{}}, nil
}

func openAnonymous(ctx context.Context, ref vfs.ShareRef, deps vfs.Deps) (vfs.ShareSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	return open(ctx, ref, &webClient{hc: deps.HTTPClient})
}

// ---------- 存储实例：以本账号打开与转存 ----------

// storage 是 123 云盘存储实例：netdisk 框架的存储加上分享浏览与转存。
type storage struct {
	*netdisk.CopyStorage
	hc    *http.Client
	token string // 网页登录令牌（可为空）
	uid   string // 本存储的 123 账号 ID（交互登录时写入；开发者密钥方式为空）

	mu      sync.Mutex
	checked bool
}

var (
	_ vfs.ShareOpener = (*storage)(nil)
	_ vfs.ShareSaver  = (*storage)(nil)
)

// webAccount 返回带网页登录令牌的客户端，第一次使用时核对它与本存储是同一个账号。
func (s *storage) webAccount(ctx context.Context) (*webClient, error) {
	if s.token == "" {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported,
			"123 云盘开放平台的令牌不能转存分享：请在本存储的高级设置里填写「网页登录令牌」（网页版登录后取得），再转存")
	}
	w := &webClient{hc: s.hc, token: s.token}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checked {
		return w, nil
	}
	env, err := w.do(ctx, http.MethodGet, "/user/info", nil, nil, true)
	if err != nil {
		return nil, err
	}
	var d struct {
		UID flexNum `json:"UID"`
	}
	_ = json.Unmarshal(env.Data, &d)
	if d.UID == 0 {
		return nil, vfs.Errorf("share", "", vfs.ErrAuthExpired, "%s：网页登录令牌已失效，请在存储设置里重新填写", name)
	}
	if s.uid != "" && strconv.FormatInt(int64(d.UID), 10) != s.uid {
		return nil, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "%s：填写的网页登录令牌与本存储登录的不是同一个 123 云盘账号", name)
	}
	s.checked = true
	return w, nil
}

// OpenShare 以本账号打开分享。123 云盘的分享不登录也能看，没有网页登录令牌时按匿名方式打开。
func (s *storage) OpenShare(ctx context.Context, ref vfs.ShareRef) (vfs.ShareSession, error) {
	if ref.Provider != "pan123" {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "不是 123 云盘的分享链接")
	}
	if s.token == "" {
		return open(ctx, ref, &webClient{hc: s.hc})
	}
	w, err := s.webAccount(ctx)
	if err != nil {
		return nil, err
	}
	return open(ctx, ref, w)
}

func (s *storage) SaveShare(ctx context.Context, ss vfs.ShareSession, opt vfs.ShareSaveOptions) (vfs.ShareSaveResult, error) {
	sess, ok := ss.(*session)
	if !ok {
		return vfs.ShareSaveResult{}, vfs.Errorf("share_save", "", vfs.ErrNotSupported, "不是 123 云盘的分享，不能由 123 云盘存储直接转存")
	}
	w, err := s.webAccount(ctx)
	if err != nil {
		return vfs.ShareSaveResult{}, err
	}
	plan, err := prepareSave(ctx, s, &sess.tree, opt, false)
	if err != nil {
		return plan.res, err
	}
	res := plan.res
	dstID, err := strconv.ParseInt(plan.dstID, 10, 64)
	if err != nil {
		return res, vfs.Errorf("share_save", opt.DstDir, vfs.ErrUnavailable, "目标目录的 ID 不正确")
	}
	total, done := len(plan.items), 0
	report := func() {
		if opt.Progress != nil {
			opt.Progress(done, total)
		}
	}
	report()
	for _, batch := range levelBatches(plan.items) {
		level := 0
		if vfs.Dir(batch[0].Path) != "/" {
			level = 1
		}
		list := make([]map[string]any, 0, len(batch))
		sess.mu.Lock()
		for _, e := range batch {
			fid, _ := strconv.ParseInt(e.ID, 10, 64)
			m := sess.meta[e.ID]
			list = append(list, map[string]any{"fileID": fid, "size": m.size, "etag": m.etag, "type": m.typ,
				"parentFileID": dstID, "fileName": e.Name, "driveID": 0})
		}
		sess.mu.Unlock()
		var pwd any
		if sess.ref.Password != "" {
			pwd = sess.ref.Password
		}
		body := map[string]any{"fileList": list, "shareKey": sess.ref.ID, "sharePwd": pwd, "currentLevel": level, "superAdmin": nil}
		// 转存重复提交会多出一份，不自动重试。
		env, err := w.do(ctx, http.MethodPost, "/restful/goapi/v1/file/copy/save", nil, body, false)
		if err == nil {
			err = waitCopy(ctx, w, env.Data)
		}
		if err != nil {
			plan.finish(ctx)
			return res, netdisk.Relabel(err, "share_save", opt.DstDir)
		}
		for _, e := range batch {
			res.Saved = append(res.Saved, vfs.Join(opt.DstDir, e.Name))
		}
		done += len(batch)
		report()
	}
	if plan.conflicts > 0 {
		res.Note = "目标目录里已有同名条目，由 123 云盘自动改名"
	}
	plan.finish(ctx)
	return res, nil
}

// levelBatches 把条目按层级（分享根目录下 / 子目录里）分组，每组再按 shareBatch 切批。
// 网页版一次转存的条目来自同一层（currentLevel：根目录 0、子目录 1）。
func levelBatches(items []vfs.ShareEntry) [][]vfs.ShareEntry {
	var top, sub []vfs.ShareEntry
	for _, e := range items {
		if vfs.Dir(e.Path) == "/" {
			top = append(top, e)
		} else {
			sub = append(sub, e)
		}
	}
	var out [][]vfs.ShareEntry
	for _, g := range [][]vfs.ShareEntry{top, sub} {
		for i := 0; i < len(g); i += shareBatch {
			out = append(out, g[i:min(i+shareBatch, len(g))])
		}
	}
	return out
}

// codeTransferLimit 是网页版「超过非会员转存上限」的错误码（网页据此弹出会员提示，2026-12 查证）。
const codeTransferLimit = 5082

// waitCopy 轮询转存任务（file/copy/save/get）到完成：status 0、1 进行中，2 完成，其他失败（reason 为原因）。
func waitCopy(ctx context.Context, w *webClient, data json.RawMessage) error {
	var d struct {
		TaskID json.RawMessage `json:"taskID"` // 数字或字符串
	}
	_ = json.Unmarshal(data, &d)
	id := strings.Trim(strings.TrimSpace(string(d.TaskID)), `"`)
	if id == "" || id == "0" || id == "null" {
		return vfs.Errorf("share_save", "", vfs.ErrUnavailable, "%s没有返回转存任务", name)
	}
	for i := 0; i < 1800; i++ {
		t := time.NewTimer(copyPollEvery)
		select {
		case <-ctx.Done():
			t.Stop()
			return netdisk.NetErr("share_save", "", ctx.Err())
		case <-t.C:
		}
		env, err := w.do(ctx, http.MethodGet, "/restful/goapi/v1/file/copy/save/get", url.Values{"taskID": {id}}, nil, true)
		if err != nil {
			return err
		}
		var st struct {
			Status    flexNum `json:"status"`
			ErrorCode flexNum `json:"errorCode"`
			Reason    string  `json:"reason"`
		}
		_ = json.Unmarshal(env.Data, &st)
		if st.ErrorCode == codeTransferLimit {
			return classifyShare(codeTransferLimit, 200, st.Reason, false)
		}
		switch st.Status {
		case 0, 1:
			continue
		case 2:
			return nil
		}
		msg := st.Reason
		if msg == "" {
			msg = "转存任务失败"
		}
		return classifyShare(int64(st.ErrorCode), 200, msg, false)
	}
	return vfs.Errorf("share_save", "", vfs.ErrUnavailable, "%s：转存任务超时", name)
}
