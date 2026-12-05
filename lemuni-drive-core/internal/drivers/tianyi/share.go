package tianyi

// 分享链接（docs/drivers.md §5，docs/drivers/tianyi.md「分享链接」）：识别天翼云盘分享地址、列出分享内容、转存到本账号。
//
// 接口（网页版，cloud.189.cn）：
//   - getShareInfoByCodeV2：按分享码取分享信息（shareId、是否目录、根条目、分享者、过期时间、是否需要访问码）；
//   - checkAccessCode：用访问码换 shareId（私密分享）；
//   - listShareDir：按目录分页列出；
//   - createBatchTask（type=SHARE_SAVE）+ checkBatchTask：服务端转存，异步任务轮询；同名冲突时
//     getConflictTaskInfo + manageBatchTask 按冲突策略处理（dealWay 1 跳过、2 保留两者、3 覆盖）。
//
// 天翼云盘的分享不登录也能看（匿名打开）；转存用本存储的网页登录 Cookie。
// 每次列出都带 shareId 与访问码，没有单独的分享令牌；shareId 失效时（分享被取消）按失效处理。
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

// shareEndpoints 是分享接口根地址，测试里替换成 httptest 服务器。
type shareEndpoints struct {
	Web string // https://cloud.189.cn
}

var (
	shareEpMu sync.RWMutex
	shareEps  = shareEndpoints{Web: "https://cloud.189.cn"}

	// shareBatch 是一个转存任务提交的条目数（测试里调小以覆盖分批）。
	shareBatch = 100
	// sharePage 是一次 listShareDir 列出的条目数。
	sharePage = 100
	// taskPollEvery 是批量任务的轮询间隔。
	taskPollEvery = 500 * time.Millisecond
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

func init() {
	vfs.RegisterShareProvider(vfs.ShareProvider{
		ID: "tianyi", Name: "天翼云盘", NameEN: "Tianyi Cloud (189)",
		Hosts:         shareHosts,
		Parse:         parseShareURL,
		OpenAnonymous: openAnonymous,
	})
}

// shareHosts 是天翼云盘分享链接用过的域名：cloud.189.cn 与移动版 h5.cloud.189.cn、m.cloud.189.cn。
var shareHosts = []string{"cloud.189.cn", ".cloud.189.cn"}

var (
	shareCodeRe = regexp.MustCompile(`^[A-Za-z0-9]{6,32}$`)
	accessRe    = regexp.MustCompile(`^[A-Za-z0-9]{4,8}$`)
	// 地址里的「（访问码：xxxx）」（复制链接时常见，有时连在地址后面）
	accessInURL = regexp.MustCompile(`(?:访问码|提取码)\s*[:：]\s*([A-Za-z0-9]{4,8})`)
)

// parseShareURL 认这些形态：
//   - https://cloud.189.cn/t/<分享码>
//   - https://cloud.189.cn/web/share?code=<分享码>
//   - https://h5.cloud.189.cn/share.html#/t/<分享码>、https://m.cloud.189.cn/t/<分享码>
//   - 参数 accessCode / pwd 或地址后面连着的「（访问码：xxxx）」
func parseShareURL(u *url.URL, password string) (vfs.ShareRef, bool) {
	q := u.Query()
	code := ""
	p := strings.Trim(u.Path, "/")
	frag := strings.Trim(u.Fragment, "/")
	switch {
	case strings.HasPrefix(p, "t/"):
		code = strings.TrimPrefix(p, "t/")
	case p == "web/share" || p == "share.html" || p == "web/share.html":
		code = q.Get("code")
		if code == "" && strings.HasPrefix(frag, "t/") {
			code = strings.TrimPrefix(frag, "t/")
		}
	}
	// 分享码后面可能连着「（访问码：xxxx）」
	raw := code
	if i := strings.IndexFunc(code, func(r rune) bool { return r > 127 || r == '(' }); i >= 0 {
		code = code[:i]
	}
	if i := strings.IndexAny(code, "?&#/"); i >= 0 {
		code = code[:i]
	}
	if !shareCodeRe.MatchString(code) {
		return vfs.ShareRef{}, false
	}
	found := false
	for _, k := range []string{"accessCode", "pwd", "password"} {
		if v := strings.TrimSpace(q.Get(k)); accessRe.MatchString(v) {
			password, found = v, true
			break
		}
	}
	if !found {
		s := raw + " " + u.RawQuery + " " + u.Fragment
		if dec, err := url.QueryUnescape(s); err == nil {
			s = dec
		}
		if m := accessInURL.FindStringSubmatch(s); m != nil {
			password = m[1]
		}
	}
	return vfs.ShareRef{Provider: "tianyi", URL: "https://cloud.189.cn/t/" + code, ID: code, Password: strings.TrimSpace(password)}, true
}

// ---------- 接口 ----------

// shareClient 调用分享接口。cookie 为空表示匿名。
type shareClient struct {
	hc     *http.Client
	cookie func() string
}

func (c *shareClient) anon() bool { return c.cookie == nil || c.cookie() == "" }

// classifyShare 把分享接口的错误归类（docs/drivers.md §5 第 6 条）。
func classifyShare(code, msg string, status int, anon bool) error {
	lc := strings.ToLower(code + " " + msg)
	has := func(keys ...string) bool {
		for _, k := range keys {
			if strings.Contains(lc, strings.ToLower(k)) {
				return true
			}
		}
		return false
	}
	kind := vfs.ErrUnavailable
	text := ""
	switch {
	case has("accesscode", "访问码", "提取码"):
		kind, text = vfs.ErrSharePassword, "需要访问码，或访问码不正确"
	case has("verifycode", "captcha", "验证", "风控", "滑块"):
		kind, text = vfs.ErrVerificationRequired, "网盘要求人工验证（验证码 / 风控），请在浏览器里打开这个链接完成验证后重试"
	case has("invalidsessionkey", "usernotlogin", "notlogin", "未登录", "登录") || status == http.StatusUnauthorized:
		if anon {
			kind, text = vfs.ErrNotSupported, "天翼云盘要求登录后才能查看这个分享，请先添加一个已登录的天翼云盘存储"
		} else {
			kind, text = vfs.ErrAuthExpired, "登录已失效，请重新登录"
		}
	case has("sharenotfound", "shareinfonotfound", "shareexpired", "shareaudit", "sharecancel", "filenotfound", "notfound",
		"失效", "过期", "取消", "不存在", "删除", "违规", "审核", "屏蔽"):
		kind, text = vfs.ErrShareUnavailable, "分享已失效（过期、取消、删除或审核未通过）"
	case has("insufficient", "overload", "limit", "exceed", "空间不足", "上限", "超过", "超出", "容量"):
		kind, text = vfs.ErrQuotaExceeded, "超过账号权益（单次转存数量上限或容量不足）"
	case has("toomany", "frequen", "频繁") || status == http.StatusTooManyRequests:
		kind, text = vfs.ErrRateLimited, "请求过于频繁，请稍后再试"
	}
	detail := netdisk.SanitizeMsg(msg)
	if detail == "" {
		detail = netdisk.SanitizeMsg(code)
	}
	if text == "" {
		text = detail
	} else if detail != "" && kind != vfs.ErrSharePassword {
		text += "（" + detail + "）"
	}
	return &vfs.Error{Op: "share", Kind: kind, Message: name + "：" + text}
}

// call 发请求并检查 res_code / errorCode；out 接收整个响应。
func (c *shareClient) call(ctx context.Context, method, path string, params url.Values, out any, idempotent bool) error {
	u := currentShareEndpoints().Web + path
	if params == nil {
		params = url.Values{}
	}
	form := ""
	if method == http.MethodGet {
		params.Set("noCache", noCache())
		u += "?" + params.Encode()
	} else {
		form = params.Encode()
	}
	cookie := ""
	if c.cookie != nil {
		cookie = c.cookie()
	}
	resp, err := netdisk.Do(ctx, c.hc, "share", name, idempotent, func() (*http.Request, error) {
		var req *http.Request
		var err error
		if method == http.MethodGet {
			req, err = http.NewRequest(method, u, nil)
		} else {
			req, err = http.NewRequest(method, u, strings.NewReader(form))
			if req != nil {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
		}
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json;charset=UTF-8")
		req.Header.Set("Referer", "https://cloud.189.cn/web/share")
		req.Header.Set("User-Agent", webUA)
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		return req, nil
	})
	if err != nil {
		return err
	}
	var e struct {
		ResCode    json.RawMessage `json:"res_code"`
		ResMessage string          `json:"res_message"`
		ErrorCode  string          `json:"errorCode"`
		ErrorMsg   string          `json:"errorMsg"`
	}
	if json.Unmarshal(resp.Body, &e) != nil {
		if resp.Status == http.StatusForbidden {
			return classifyShare("verifycode", "", resp.Status, cookie == "")
		}
		return vfs.Errorf("share", "", vfs.ErrUnavailable, "%s返回了无法识别的内容（HTTP %d）", name, resp.Status)
	}
	code := codeString(e.ResCode)
	switch {
	case e.ErrorCode != "":
		return classifyShare(e.ErrorCode, e.ErrorMsg, resp.Status, cookie == "")
	case code != "" && code != "0":
		return classifyShare(code, e.ResMessage, resp.Status, cookie == "")
	case resp.Status >= 400:
		return classifyShare(strconv.Itoa(resp.Status), "", resp.Status, cookie == "")
	}
	if out != nil {
		if err := json.Unmarshal(resp.Body, out); err != nil {
			return vfs.Errorf("share", "", vfs.ErrUnavailable, "%s返回的数据格式不正确", name)
		}
	}
	return nil
}

// ---------- 会话 ----------

type shareInfoResp struct {
	ShareID        idStr  `json:"shareId"`
	ShareMode      idStr  `json:"shareMode"`
	IsFolder       bool   `json:"isFolder"`
	FileID         idStr  `json:"fileId"`
	FileName       string `json:"fileName"`
	FileSize       int64  `json:"fileSize"`
	NeedAccessCode int    `json:"needAccessCode"`
	ShareDate      int64  `json:"shareDate"`
	ExpireTime     idStr  `json:"expireTime"`
	ExpireType     int    `json:"expireType"`
	Creator        struct {
		NickName string `json:"nickName"`
	} `json:"creator"`
}

// session 是一个已打开的天翼云盘分享。
type session struct {
	ref  vfs.ShareRef
	info vfs.ShareInfo
	anon bool
	c    *shareClient
	tree shareTree

	shareID, shareMode string
	rootID             string
	rootIsFolder       bool
	root               vfs.ShareEntry // 单文件分享的那个文件
}

var _ vfs.ShareSession = (*session)(nil)

func (s *session) Ref() vfs.ShareRef   { return s.ref }
func (s *session) Info() vfs.ShareInfo { return s.info }
func (s *session) Anonymous() bool     { return s.anon }

// String 不输出访问码（防止 %v 打印会话时泄露）。
func (s *session) String() string { return "天翼云盘分享 " + s.ref.ID }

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
	if dir == "/" && !s.rootIsFolder {
		if page > 1 {
			return nil, "", nil
		}
		return []vfs.ShareEntry{s.tree.add("/", s.root)}, "", nil
	}
	q := url.Values{"pageNum": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(sharePage)}, "fileId": {id}, "shareDirFileId": {s.rootID},
		"isFolder": {"true"}, "shareId": {s.shareID}, "shareMode": {s.shareMode}, "iconOption": {"5"}, "orderBy": {"filename"},
		"descending": {"false"}, "accessCode": {s.ref.Password}}
	var r listResp
	if err := s.c.call(ctx, http.MethodGet, "/api/open/share/listShareDir.action", q, &r, true); err != nil {
		return nil, "", netdisk.Relabel(err, "share", dir)
	}
	out := make([]vfs.ShareEntry, 0, len(r.FileListAO.FolderList)+len(r.FileListAO.FileList))
	for _, it := range r.items(id) {
		if it.ID == "" {
			continue
		}
		e := vfs.ShareEntry{Name: it.Name, ID: it.ID, IsDir: it.IsDir, Size: it.Size, ModTime: it.ModTime, Hashes: it.Hashes}
		if e.IsDir {
			e.Size = -1
		}
		out = append(out, s.tree.add(dir, e))
	}
	next := ""
	if n := len(r.FileListAO.FolderList) + len(r.FileListAO.FileList); n > 0 && page*sharePage < r.FileListAO.Count {
		next = strconv.Itoa(page + 1)
	}
	return out, next, nil
}

// parseShareTime 解析毫秒时间戳或「2006-01-02 15:04:05」。
func parseShareTime(s string) time.Time {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return netdisk.UnixAuto(n)
	}
	return parseTime(s)
}

// open 取分享信息并校验访问码。
func open(ctx context.Context, ref vfs.ShareRef, c *shareClient) (*session, error) {
	if ref.Provider != "tianyi" {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "不是天翼云盘的分享链接")
	}
	var info shareInfoResp
	if err := c.call(ctx, http.MethodGet, "/api/open/share/getShareInfoByCodeV2.action", url.Values{"shareCode": {ref.ID}}, &info, true); err != nil {
		return nil, err
	}
	shareID := string(info.ShareID)
	if ref.Password != "" {
		var r struct {
			ShareID idStr `json:"shareId"`
		}
		if err := c.call(ctx, http.MethodGet, "/api/open/share/checkAccessCode.action", url.Values{"shareCode": {ref.ID}, "accessCode": {ref.Password}}, &r, true); err != nil {
			return nil, err
		}
		if r.ShareID == "" {
			return nil, vfs.Errorf("share", "", vfs.ErrSharePassword, "%s：访问码不正确", name)
		}
		shareID = string(r.ShareID)
	} else if info.NeedAccessCode == 1 || shareID == "" {
		return nil, vfs.Errorf("share", "", vfs.ErrSharePassword, "%s：这个分享需要访问码", name)
	}
	if info.FileID == "" {
		return nil, vfs.Errorf("share", "", vfs.ErrShareUnavailable, "%s：分享已失效", name)
	}
	si := vfs.ShareInfo{Title: info.FileName, Owner: info.Creator.NickName, FileCount: -1, TotalSize: -1}
	if t := netdisk.UnixAuto(info.ShareDate); !t.IsZero() {
		si.Created = &t
	}
	// expireType 1 为永久有效
	if info.ExpireType != 1 {
		if t := parseShareTime(string(info.ExpireTime)); !t.IsZero() {
			si.Expires = &t
		}
	}
	s := &session{ref: ref, info: si, anon: c.anon(), c: c, tree: newShareTree(string(info.FileID)),
		shareID: shareID, shareMode: string(info.ShareMode), rootID: string(info.FileID), rootIsFolder: info.IsFolder}
	if s.shareMode == "" {
		s.shareMode = "1"
	}
	if !info.IsFolder {
		si.FileCount, si.TotalSize = 1, info.FileSize
		s.info = si
		s.root = vfs.ShareEntry{Name: info.FileName, ID: string(info.FileID), Size: info.FileSize}
	}
	return s, nil
}

func openAnonymous(ctx context.Context, ref vfs.ShareRef, deps vfs.Deps) (vfs.ShareSession, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
	}
	return open(ctx, ref, &shareClient{hc: deps.HTTPClient})
}

// ---------- 存储实例：以本账号打开与转存 ----------

// storage 是天翼云盘存储实例：netdisk 框架的存储加上分享浏览与转存（三种登录方式都是网页登录，都支持）。
type storage struct {
	*netdisk.CopyStorage
	c *client
}

var (
	_ vfs.ShareOpener = (*storage)(nil)
	_ vfs.ShareSaver  = (*storage)(nil)
)

func (s *storage) shareClient() *shareClient {
	return &shareClient{hc: s.c.hc, cookie: s.c.currentCookie}
}

func (s *storage) OpenShare(ctx context.Context, ref vfs.ShareRef) (vfs.ShareSession, error) {
	if ref.Provider != "tianyi" {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "不是天翼云盘的分享链接")
	}
	return open(ctx, ref, s.shareClient())
}

// dealWay 是冲突时的处理方式（网页版：1 跳过、2 保留两者、3 覆盖）。
func dealWay(conflict string) int {
	switch conflict {
	case "skip":
		return 1
	case "overwrite":
		return 3
	}
	return 2
}

func (s *storage) SaveShare(ctx context.Context, ss vfs.ShareSession, opt vfs.ShareSaveOptions) (vfs.ShareSaveResult, error) {
	sess, ok := ss.(*session)
	if !ok {
		return vfs.ShareSaveResult{}, vfs.Errorf("share_save", "", vfs.ErrNotSupported, "不是天翼云盘的分享，不能由天翼云盘存储直接转存")
	}
	plan, err := prepareSave(ctx, s, &sess.tree, opt, true)
	if err != nil {
		return plan.res, err
	}
	res := plan.res
	c := s.shareClient()
	total, done := len(plan.items), 0
	report := func() {
		if opt.Progress != nil {
			opt.Progress(done, total)
		}
	}
	report()
	for i := 0; i < len(plan.items); i += shareBatch {
		batch := plan.items[i:min(i+shareBatch, len(plan.items))]
		infos := make([]map[string]any, len(batch))
		for j, e := range batch {
			dir := 0
			if e.IsDir {
				dir = 1
			}
			infos[j] = map[string]any{"fileId": e.ID, "fileName": e.Name, "isFolder": dir}
		}
		if err := s.saveBatch(ctx, c, sess, infos, plan.dstID, opt.Conflict); err != nil {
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
		switch opt.Conflict {
		case "overwrite":
			res.Note = "目标目录里的同名条目已被覆盖"
		default:
			res.Note = "目标目录里已有同名条目，天翼云盘保留了两者（自动改名）"
		}
	}
	plan.finish(ctx)
	return res, nil
}

// saveBatch 提交一个 SHARE_SAVE 任务并轮询到完成；遇到同名冲突按策略处理。
func (s *storage) saveBatch(ctx context.Context, c *shareClient, sess *session, infos []map[string]any, dstID, conflict string) error {
	ti, _ := json.Marshal(infos)
	var r struct {
		TaskID idStr `json:"taskId"`
	}
	// 转存重复提交会多出一份，不自动重试。
	p := url.Values{"type": {"SHARE_SAVE"}, "taskInfos": {string(ti)}, "targetFolderId": {dstID}, "shareId": {sess.shareID}}
	if err := c.call(ctx, http.MethodPost, "/api/open/batch/createBatchTask.action", p, &r, false); err != nil {
		return err
	}
	if r.TaskID == "" {
		return vfs.Errorf("share_save", "", vfs.ErrUnavailable, "%s没有返回任务 ID", name)
	}
	handled := false
	for i := 0; i < 1200; i++ {
		var st struct {
			TaskStatus   int    `json:"taskStatus"`
			FailedCount  int    `json:"failedCount"`
			ErrorCode    string `json:"errorCode"`
			SuccessCount int    `json:"successedCount"`
		}
		if err := c.call(ctx, http.MethodPost, "/api/open/batch/checkBatchTask.action", url.Values{"type": {"SHARE_SAVE"}, "taskId": {string(r.TaskID)}}, &st, true); err != nil {
			return err
		}
		switch st.TaskStatus {
		case 4:
			if st.FailedCount > 0 {
				if st.ErrorCode != "" {
					return classifyShare(st.ErrorCode, "", 200, false)
				}
				return vfs.Errorf("share_save", "", vfs.ErrConflict, "%s：转存任务有 %d 项失败", name, st.FailedCount)
			}
			return nil
		case 2:
			if conflict == "error" || handled {
				return vfs.Errorf("share_save", "", vfs.ErrExist, "%s：目标目录里有同名条目", name)
			}
			if err := resolveConflict(ctx, c, string(r.TaskID), dstID, dealWay(conflict)); err != nil {
				return err
			}
			handled = true
		}
		t := time.NewTimer(taskPollEvery)
		select {
		case <-ctx.Done():
			t.Stop()
			return netdisk.NetErr("share_save", "", ctx.Err())
		case <-t.C:
		}
	}
	return vfs.Errorf("share_save", "", vfs.ErrUnavailable, "%s：转存任务超时", name)
}

// resolveConflict 读出冲突条目并按 way 处理（getConflictTaskInfo + manageBatchTask）。
func resolveConflict(ctx context.Context, c *shareClient, taskID, dstID string, way int) error {
	var ci struct {
		TaskInfos []map[string]any `json:"taskInfos"`
	}
	if err := c.call(ctx, http.MethodPost, "/api/open/batch/getConflictTaskInfo.action", url.Values{"type": {"SHARE_SAVE"}, "taskId": {taskID}}, &ci, true); err != nil {
		return err
	}
	for _, it := range ci.TaskInfos {
		it["dealWay"] = way
	}
	ti, _ := json.Marshal(ci.TaskInfos)
	return c.call(ctx, http.MethodPost, "/api/open/batch/manageBatchTask.action",
		url.Values{"type": {"SHARE_SAVE"}, "taskId": {taskID}, "targetFolderId": {dstID}, "taskInfos": {string(ti)}}, nil, true)
}
