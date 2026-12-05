package aliyundrive

// 分享链接：识别、打开（匿名 / 本账号）、按分享内路径浏览、转存到本账号（docs/drivers.md §5，docs/drivers/aliyundrive.md「分享链接」）。
//
// 阿里云盘的分享浏览不需要登录：get_share_by_anonymous 取分享信息，get_share_token（带提取码）换分享令牌，
// 之后带 X-Share-Token 列目录。转存需要登录：网页端 /v3/batch 子请求 /file/copy（带 share_id），
// 目录转存返回异步任务，用 /v2/async_task/get 轮询。开放平台没有分享转存接口，返回 ErrNotSupported。
// 分享令牌、提取码只在内存里，不进日志、不进错误说明。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const providerID = "aliyundrive"

// shareHosts 是分享链接用过的域名：2023 年改名前的 aliyundrive.com 与之后的 alipan.com（含 www、无 www 与子域）。
var shareHosts = []string{".alipan.com", ".aliyundrive.com"}

// folderRefPrefix 是 Parse 给「链接指向分享里某个目录」时的占位分享内路径，后接 file_id。
// 阿里云盘文件名不允许冒号，所以不会与真实路径冲突；打开会话后 Ref().SubPath 换成真实路径。
const folderRefPrefix = "/:folder/"

const (
	shareListLimit  = 100
	shareSaveBatch  = 50 // 每个批量请求的转存条目数（接口上限 100，取一半留余量）
	shareCanary     = "client=web,app=share,version=v2.3.1"
	shareTaskMaxDur = 30 * time.Minute
)

// taskPollInterval 是异步转存任务的轮询间隔（测试里调小）。
var taskPollInterval = time.Second

var (
	reShareID = regexp.MustCompile(`^[A-Za-z0-9]{8,40}$`)
	reFileID  = regexp.MustCompile(`^[A-Za-z0-9]{8,64}$`)
	reSharePw = regexp.MustCompile(`^[A-Za-z0-9]{1,16}$`)
)

func init() {
	vfs.RegisterShareProvider(vfs.ShareProvider{
		ID:     providerID,
		Name:   "阿里云盘",
		NameEN: "Aliyun Drive",
		Hosts:  shareHosts,
		Parse:  parseShareURL,
		OpenAnonymous: func(ctx context.Context, ref vfs.ShareRef, deps vfs.Deps) (vfs.ShareSession, error) {
			if deps.HTTPClient == nil {
				return nil, vfs.Errorf("share", "", vfs.ErrInvalidConfig, "缺少 HTTP 客户端")
			}
			return openShareSession(ctx, deps.HTTPClient, currentEndpoints(), ref, true)
		},
	})
}

// parseShareURL 解析分享地址。认的形态：
//
//	https://www.alipan.com/s/<share_id>
//	https://www.alipan.com/s/<share_id>/folder/<file_id>   （分享里的子目录）
//	https://www.alipan.com/s/<share_id>/preview/<file_id>  （分享里某个文件的预览，按整个分享打开）
//	以及 aliyundrive.com、无 www、带 ?pwd= 等参数的写法。
func parseShareURL(u *url.URL, password string) (vfs.ShareRef, bool) {
	if u == nil || !vfs.HostMatches(shareHosts, strings.ToLower(u.Hostname())) {
		return vfs.ShareRef{}, false
	}
	p := strings.Trim(u.Path, "/")
	// 个别转发工具把路径放在 # 后面（单页应用路由）。
	if p == "" && strings.HasPrefix(u.Fragment, "/s/") {
		p = strings.Trim(u.Fragment, "/")
		if i := strings.IndexAny(p, "?#"); i >= 0 {
			p = p[:i]
		}
	}
	segs := strings.Split(p, "/")
	if len(segs) < 2 || segs[0] != "s" || !reShareID.MatchString(segs[1]) {
		return vfs.ShareRef{}, false
	}
	ref := vfs.ShareRef{Provider: providerID, ID: segs[1], URL: "https://www.alipan.com/s/" + segs[1]}
	if len(segs) >= 4 && segs[2] == "folder" && reFileID.MatchString(segs[3]) {
		ref.SubPath = folderRefPrefix + segs[3]
		ref.URL += "/folder/" + segs[3]
	}
	q := u.Query()
	for _, k := range []string{"pwd", "password", "passcode", "share_pwd", "code"} {
		if v := strings.TrimSpace(q.Get(k)); v != "" && reSharePw.MatchString(v) {
			ref.Password = v
			break
		}
	}
	if ref.Password == "" {
		if v := strings.TrimSpace(password); reSharePw.MatchString(v) {
			ref.Password = v
		}
	}
	return ref, true
}

// ---------- 错误归类 ----------

func isVerificationCode(code string) bool {
	c := strings.ToLower(code)
	for _, k := range []string{"captcha", "verif", "slider", "risk", "punish", "needcheck", "securitycheck"} {
		if strings.Contains(c, k) {
			return true
		}
	}
	return false
}

// looksLikeChallenge 判断响应是不是风控拦截页（HTML 滑块 / 验证码页），而不是接口的 JSON。
func looksLikeChallenge(body []byte) bool {
	b := bytes.TrimSpace(body)
	if len(b) == 0 || b[0] != '<' {
		return false
	}
	low := strings.ToLower(string(b[:min(len(b), 64<<10)]))
	for _, k := range []string{"punish", "_____tmd_____", "captcha", "nocaptcha", "x5sec", "slide", "滑块", "验证码"} {
		if strings.Contains(low, k) {
			return true
		}
	}
	return false
}

func verificationErr(op, p string) error {
	return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrVerificationRequired,
		Message: "阿里云盘要求人工验证（验证码或滑块），请在浏览器里打开该分享链接完成验证后重试"}
}

func isShareTokenInvalid(code string) bool {
	return strings.Contains(code, "ShareLinkToken") || strings.Contains(code, "ShareToken") || code == "AccessTokenInvalid"
}

// shareClassify 把分享相关接口的错误归到统一错误。说明里不含令牌与提取码。
func shareClassify(op, p string, ae *apiError, pwdGiven bool) error {
	code := ae.Code
	mk := func(kind error, msg string) error {
		return &vfs.Error{Op: op, Path: p, Kind: kind, Message: msg, Err: ae}
	}
	switch {
	case isVerificationCode(code):
		return verificationErr(op, p)
	case strings.Contains(code, "SharePwd") || strings.Contains(code, "SharePassword"):
		if pwdGiven {
			return mk(vfs.ErrSharePassword, "阿里云盘：提取码不正确")
		}
		return mk(vfs.ErrSharePassword, "阿里云盘：该分享需要提取码")
	case code == "ShareLink.Expired":
		return mk(vfs.ErrShareUnavailable, "阿里云盘：分享已过期")
	case code == "ShareLink.Cancelled":
		return mk(vfs.ErrShareUnavailable, "阿里云盘：分享已被分享者取消")
	case code == "ShareLink.Forbidden" || strings.Contains(code, "Punished") || strings.Contains(code, "Violat"):
		return mk(vfs.ErrShareUnavailable, "阿里云盘：分享因违规被屏蔽")
	case code == "NotFound.ShareLink" || code == "InvalidParameter.ShareId" || code == "ShareLink.NotFound" || code == "ShareLink.Deleted":
		return mk(vfs.ErrShareUnavailable, "阿里云盘：分享不存在或已被删除")
	case code == "ParamFlowException" || code == "TooManyRequests" || ae.Status == http.StatusTooManyRequests:
		return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrRateLimited, Message: "阿里云盘：请求太频繁，请稍后再试", Err: ae, Retry: 30 * time.Second}
	case !strings.Contains(code, "FileSize") && (strings.Contains(code, "Exceed") || strings.Contains(code, "OverLimit") ||
		strings.Contains(code, "LimitReached") || strings.Contains(code, "TooManyFiles")):
		msg := ae.Message
		if msg == "" {
			msg = code
		}
		return mk(vfs.ErrQuotaExceeded, "阿里云盘：超过账号权益限制（"+sanitizeMsg(msg)+"）")
	case strings.HasPrefix(code, "ShareLink.") && !strings.Contains(code, "Token"):
		return mk(vfs.ErrShareUnavailable, "阿里云盘：分享不可用（"+sanitizeMsg(code)+"）")
	}
	return classify(op, p, ae)
}

// ---------- 会话 ----------

type shareFile struct {
	FileID          string `json:"file_id"`
	ParentFileID    string `json:"parent_file_id"`
	Name            string `json:"name"`
	Type            string `json:"type"`
	Size            int64  `json:"size"`
	ContentHash     string `json:"content_hash"`
	ContentHashName string `json:"content_hash_name"`
	Thumbnail       string `json:"thumbnail"`
	UpdatedAt       string `json:"updated_at"`
	CreatedAt       string `json:"created_at"`
}

type shareSession struct {
	ref  vfs.ShareRef
	info vfs.ShareInfo
	anon bool
	hc   *http.Client
	ep   endpoints
	// subRef 是 Parse 给出的占位子目录路径（folderRefPrefix 开头），List 时换成 ref.SubPath。
	subRef string

	tokMu    sync.Mutex
	token    string
	tokenExp time.Time

	mu     sync.Mutex
	dirIDs map[string]string            // 分享内目录路径 → file_id
	pathOf map[string]map[string]string // 目录 → file_id → 分享内路径
	used   map[string]map[string]bool   // 目录 → 已用的名字
}

var _ vfs.ShareSession = (*shareSession)(nil)

func (ss *shareSession) Ref() vfs.ShareRef   { return ss.ref }
func (ss *shareSession) Info() vfs.ShareInfo { return ss.info }
func (ss *shareSession) Anonymous() bool     { return ss.anon }

func openShareSession(ctx context.Context, hc *http.Client, ep endpoints, ref vfs.ShareRef, anon bool) (*shareSession, error) {
	if ref.Provider != providerID || !reShareID.MatchString(ref.ID) {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "不是阿里云盘的分享链接")
	}
	ss := &shareSession{ref: ref, anon: anon, hc: hc, ep: ep,
		dirIDs: map[string]string{"/": "root"}, pathOf: map[string]map[string]string{}, used: map[string]map[string]bool{}}
	top, err := ss.loadInfo(ctx)
	if err != nil {
		return nil, err
	}
	// 换一次分享令牌：提取码错误、需要提取码在打开时就报出来。
	if _, err := ss.shareToken(ctx); err != nil {
		return nil, err
	}
	if strings.HasPrefix(ref.SubPath, folderRefPrefix) {
		ss.subRef = ref.SubPath
		sub, err := ss.resolveFolder(ctx, strings.TrimPrefix(ref.SubPath, folderRefPrefix), top)
		if err != nil {
			return nil, err
		}
		ss.ref.SubPath = sub
	} else if ref.SubPath != "" && ref.SubPath != "/" {
		// 别的来源给的路径无法直接定位，按整个分享打开。
		ss.ref.SubPath = ""
	}
	return ss, nil
}

// loadInfo 读取分享信息，返回分享里顶层条目的 file_id 集合。
func (ss *shareSession) loadInfo(ctx context.Context) (map[string]string, error) {
	var r struct {
		ShareName   string `json:"share_name"`
		ShareTitle  string `json:"share_title"`
		DisplayName string `json:"display_name"`
		CreatorName string `json:"creator_name"`
		CreatorNick string `json:"creator_nick_name"`
		Expiration  string `json:"expiration"`
		CreatedAt   string `json:"created_at"`
		UpdatedAt   string `json:"updated_at"`
		FileInfos   []struct {
			FileID   string `json:"file_id"`
			FileName string `json:"file_name"`
			Type     string `json:"type"`
		} `json:"file_infos"`
	}
	path := "/adrive/v3/share_link/get_share_by_anonymous?share_id=" + url.QueryEscape(ss.ref.ID)
	if err := ss.do(ctx, "share", "", path, map[string]any{"share_id": ss.ref.ID}, &r, false); err != nil {
		return nil, err
	}
	info := vfs.ShareInfo{FileCount: -1, TotalSize: -1}
	for _, t := range []string{r.ShareName, r.ShareTitle, r.DisplayName} {
		if t = strings.TrimSpace(t); t != "" {
			info.Title = t
			break
		}
	}
	info.Owner = strings.TrimSpace(r.CreatorNick)
	if info.Owner == "" {
		info.Owner = strings.TrimSpace(r.CreatorName)
	}
	if t := parseTime(r.CreatedAt); !t.IsZero() {
		info.Created = &t
	}
	if t := parseTime(r.Expiration); !t.IsZero() {
		info.Expires = &t
	}
	ss.info = info
	top := map[string]string{}
	for _, f := range r.FileInfos {
		if f.FileID != "" {
			top[f.FileID] = f.FileName
		}
	}
	return top, nil
}

// resolveFolder 沿父目录链把链接里的目录 file_id 换成分享内路径，并登记沿途的「路径 → ID」。
func (ss *shareSession) resolveFolder(ctx context.Context, fid string, top map[string]string) (string, error) {
	type node struct{ id, name string }
	var chain []node // 由下往上
	cur := fid
	for depth := 0; depth < 64; depth++ {
		var f shareFile
		err := ss.do(ctx, "share", "", "/adrive/v2/file/get_by_share",
			map[string]any{"share_id": ss.ref.ID, "file_id": cur, "fields": "*"}, &f, true)
		if err != nil {
			if errors.Is(err, vfs.ErrNotExist) && depth == 0 {
				return "", vfs.Errorf("share", "", vfs.ErrNotExist, "阿里云盘：链接指向的目录不在这个分享里")
			}
			return "", err
		}
		if depth == 0 && f.Type != "folder" {
			// 链接指向的是文件：从它的上级目录开始。
			if _, ok := top[cur]; ok || f.ParentFileID == "" {
				return "", nil
			}
			cur = f.ParentFileID
			continue
		}
		chain = append(chain, node{id: cur, name: f.Name})
		if _, ok := top[cur]; ok || len(top) == 0 || f.ParentFileID == "" {
			break
		}
		cur = f.ParentFileID
	}
	if len(chain) == 0 {
		return "", nil
	}
	dir := "/"
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for i := len(chain) - 1; i >= 0; i-- {
		p := ss.assignLocked(dir, chain[i].id, chain[i].name)
		ss.dirIDs[p] = chain[i].id
		dir = p
	}
	return dir, nil
}

// assignLocked 给目录 dir 下的条目分配分享内路径：同名的第二个起加 " (2)"、" (3)"……；同一 file_id 始终得到同一路径。
func (ss *shareSession) assignLocked(dir, fid, name string) string {
	m := ss.pathOf[dir]
	if m == nil {
		m = map[string]string{}
		ss.pathOf[dir] = m
	}
	if p, ok := m[fid]; ok {
		return p
	}
	u := ss.used[dir]
	if u == nil {
		u = map[string]bool{}
		ss.used[dir] = u
	}
	name = strings.ReplaceAll(name, "/", "_")
	if name == "" || name == "." || name == ".." {
		name = fid
	}
	cand := name
	for i := 2; u[cand]; i++ {
		cand = fmt.Sprintf("%s (%d)", name, i)
	}
	u[cand] = true
	p := vfs.Join(dir, cand)
	m[fid] = p
	return p
}

// shareToken 返回有效的分享令牌，过期或被作废时用提取码重新换取。
func (ss *shareSession) shareToken(ctx context.Context) (string, error) {
	ss.tokMu.Lock()
	defer ss.tokMu.Unlock()
	if ss.token != "" && time.Now().Add(time.Minute).Before(ss.tokenExp) {
		return ss.token, nil
	}
	var r struct {
		ShareToken string `json:"share_token"`
		ExpiresIn  int64  `json:"expires_in"`
	}
	body := map[string]any{"share_id": ss.ref.ID, "share_pwd": ss.ref.Password}
	if err := ss.do(ctx, "share", "", "/v2/share_link/get_share_token", body, &r, false); err != nil {
		return "", err
	}
	if r.ShareToken == "" {
		return "", vfs.Errorf("share", "", vfs.ErrUnavailable, "阿里云盘没有返回分享令牌")
	}
	exp := r.ExpiresIn
	if exp <= 0 {
		exp = 7200
	}
	ss.token = r.ShareToken
	ss.tokenExp = time.Now().Add(time.Duration(exp) * time.Second)
	return ss.token, nil
}

// dropToken 作废当前分享令牌（服务端报令牌无效时），下次使用时重新换取。
func (ss *shareSession) dropToken(old string) {
	ss.tokMu.Lock()
	if ss.token == old {
		ss.token = ""
	}
	ss.tokMu.Unlock()
}

// do 发送分享浏览类请求（不带登录凭据）。withToken 时带 X-Share-Token，令牌无效自动重新换取一次。
// 这些请求都是只读的，网络错误、429、5xx 退避重试。
func (ss *shareSession) do(ctx context.Context, op, p, path string, body any, out any, withToken bool) error {
	b, _ := json.Marshal(body)
	retoken := false
	for attempt := 0; ; attempt++ {
		tok := ""
		if withToken {
			t, err := ss.shareToken(ctx)
			if err != nil {
				return err
			}
			tok = t
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ss.ep.API+path, bytes.NewReader(b))
		if err != nil {
			return vfs.Wrap(op, p, vfs.ErrInvalidConfig, err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://www.alipan.com")
		req.Header.Set("Referer", "https://www.alipan.com/")
		req.Header.Set("X-Canary", shareCanary)
		if tok != "" {
			req.Header.Set("X-Share-Token", tok)
		}
		resp, err := ss.hc.Do(req)
		if err != nil {
			if attempt < 3 && ctx.Err() == nil && backoff(ctx, attempt, 0) == nil {
				continue
			}
			return netErr(op, p, err)
		}
		data, err := readBody(resp)
		if err != nil {
			if attempt < 3 && ctx.Err() == nil {
				continue
			}
			return netErr(op, p, err)
		}
		if looksLikeChallenge(data) {
			return verificationErr(op, p)
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil && len(bytes.TrimSpace(data)) > 0 {
				if err := json.Unmarshal(data, out); err != nil {
					return vfs.Errorf(op, p, vfs.ErrUnavailable, "阿里云盘返回了无法解析的响应")
				}
			}
			return nil
		}
		ae := parseAPIError(resp.StatusCode, data)
		if withToken && !retoken && isShareTokenInvalid(ae.Code) {
			retoken = true
			ss.dropToken(tok)
			attempt--
			continue
		}
		if (resp.StatusCode == 429 || resp.StatusCode >= 500 || ae.Code == "TooManyRequests") && !isVerificationCode(ae.Code) && attempt < 3 {
			if backoff(ctx, attempt, retryAfter(resp.Header)) == nil {
				continue
			}
		}
		err = shareClassify(op, p, ae, ss.ref.Password != "")
		var ve *vfs.Error
		if errors.As(err, &ve) && ve.Kind == vfs.ErrRateLimited {
			if ra := retryAfter(resp.Header); ra > 0 {
				ve.Retry = ra
			}
		}
		return err
	}
}

// List 列出分享内目录 dir 的一页。
func (ss *shareSession) List(ctx context.Context, dir string, cursor string) ([]vfs.ShareEntry, string, error) {
	if dir == "" {
		dir = "/"
	}
	if ss.subRef != "" && dir == ss.subRef {
		dir = ss.ref.SubPath
		if dir == "" {
			dir = "/"
		}
	}
	dir = normShareDir(dir)
	ss.mu.Lock()
	id, ok := ss.dirIDs[dir]
	ss.mu.Unlock()
	if !ok {
		return nil, "", vfs.Errorf("list", dir, vfs.ErrNotExist, "分享里没有这个目录（请先列出它的上级目录）")
	}
	body := map[string]any{
		"share_id":                ss.ref.ID,
		"parent_file_id":          id,
		"limit":                   shareListLimit,
		"order_by":                "name",
		"order_direction":         "ASC",
		"image_thumbnail_process": "image/resize,w_256/format,jpeg",
		"video_thumbnail_process": "video/snapshot,t_1000,f_jpg,ar_auto,w_256",
	}
	if cursor != "" {
		body["marker"] = cursor
	}
	var r struct {
		Items      []shareFile `json:"items"`
		NextMarker string      `json:"next_marker"`
	}
	if err := ss.do(ctx, "list", dir, "/adrive/v3/file/list", body, &r, true); err != nil {
		return nil, "", err
	}
	out := make([]vfs.ShareEntry, 0, len(r.Items))
	ss.mu.Lock()
	for _, f := range r.Items {
		if f.FileID == "" {
			continue
		}
		p := ss.assignLocked(dir, f.FileID, f.Name)
		e := vfs.ShareEntry{Path: p, Name: f.Name, IsDir: f.Type == "folder", Size: f.Size, ID: f.FileID, ModTime: parseTime(f.UpdatedAt)}
		if e.ModTime.IsZero() {
			e.ModTime = parseTime(f.CreatedAt)
		}
		if e.IsDir {
			e.Size = -1
			ss.dirIDs[p] = f.FileID
		} else if f.ContentHash != "" && (f.ContentHashName == "" || strings.EqualFold(f.ContentHashName, "sha1")) {
			e.Hashes = map[string]string{vfs.HashSHA1: strings.ToLower(f.ContentHash)}
		}
		if strings.HasPrefix(f.Thumbnail, "https://") {
			e.Thumb = f.Thumbnail
		}
		out = append(out, e)
	}
	ss.mu.Unlock()
	return out, r.NextMarker, nil
}

// ---------- 存储实例：打开与转存 ----------

var (
	_ vfs.ShareOpener = (*storage)(nil)
	_ vfs.ShareSaver  = (*storage)(nil)
)

func openPlatformShareErr(op string) error {
	return vfs.Errorf(op, "", vfs.ErrNotSupported,
		"阿里云盘开放平台授权模式没有分享转存能力，请把这个存储改用网页登录（扫码 / 内嵌登录页 / 粘贴 refresh_token）")
}

// OpenShare 以本账号身份打开分享。分享浏览接口本身不需要登录，这里先确认登录有效，让登录失效尽早暴露。
func (s *storage) OpenShare(ctx context.Context, ref vfs.ShareRef) (vfs.ShareSession, error) {
	if ref.Provider != providerID {
		return nil, vfs.Errorf("share", "", vfs.ErrNotSupported, "不是阿里云盘的分享链接")
	}
	if !s.isWeb() {
		return nil, openPlatformShareErr("share")
	}
	if _, err := s.token(ctx); err != nil {
		return nil, err
	}
	return openShareSession(ctx, s.hc, s.ep, ref, false)
}

// SaveShare 把分享里的条目转存到本存储的 DstDir（阿里云盘服务端完成）。
func (s *storage) SaveShare(ctx context.Context, sess vfs.ShareSession, opt vfs.ShareSaveOptions) (vfs.ShareSaveResult, error) {
	res := vfs.ShareSaveResult{}
	ss, ok := sess.(*shareSession)
	if !ok {
		return res, vfs.Errorf("share_save", "", vfs.ErrNotSupported, "不是阿里云盘的分享会话")
	}
	if !s.isWeb() {
		return res, openPlatformShareErr("share_save")
	}
	dst, err := vfs.CleanPath(opt.DstDir)
	if err != nil {
		return res, err
	}
	conflict := opt.Conflict
	if conflict == "" {
		conflict = "rename"
	}
	switch conflict {
	case "rename", "skip", "error":
	case "overwrite":
		return res, vfs.Errorf("share_save", dst, vfs.ErrNotSupported, "阿里云盘转存不支持覆盖同名文件")
	default:
		return res, vfs.Errorf("share_save", dst, vfs.ErrInvalidPath, "未知的冲突策略")
	}
	if len(opt.Entries) == 0 {
		return res, nil
	}
	d, err := s.drive(ctx)
	if err != nil {
		return res, err
	}
	df, err := s.resolveFresh(ctx, dst)
	if err != nil {
		return res, relabel(err, "share_save", dst)
	}
	if !df.isDir() {
		return res, vfs.Errorf("share_save", dst, vfs.ErrNotDir, "目标不是目录")
	}
	defer s.cache.invalidateChildrenOf(dst)

	todo := opt.Entries
	total := len(opt.Entries)
	done := 0
	progress := func() {
		done++
		if opt.Progress != nil {
			opt.Progress(done, total)
		}
	}
	if conflict != "rename" {
		names, err := s.childNames(ctx, dst, df.FileID)
		if err != nil {
			return res, err
		}
		var keep []vfs.ShareEntry
		for _, e := range todo {
			if names[e.Name] {
				if conflict == "error" {
					return res, vfs.Errorf("share_save", vfs.Join(dst, e.Name), vfs.ErrExist, "目标目录里已有同名的「%s」", e.Name)
				}
				res.Skipped = append(res.Skipped, e.Path)
				progress()
				continue
			}
			keep = append(keep, e)
		}
		todo = keep
	}

	for start := 0; start < len(todo); start += shareSaveBatch {
		batch := todo[start:min(start+shareSaveBatch, len(todo))]
		if err := s.saveBatch(ctx, ss, d, dst, df.FileID, batch, &res, progress); err != nil {
			// 已经完成的条目照常返回，调用方据此显示部分结果。
			return res, err
		}
	}
	if conflict == "rename" && len(res.Saved) > 0 {
		addNote(&res, "目标目录已有同名项时阿里云盘会自动改名，实际名称以网盘为准")
	}
	return res, nil
}

// childNames 列出目录的全部子项名字。
func (s *storage) childNames(ctx context.Context, dir, id string) (map[string]bool, error) {
	names := map[string]bool{}
	marker := ""
	for i := 0; i < 100000; i++ {
		items, next, err := s.listPage(ctx, dir, id, marker, listLimit)
		if err != nil {
			return nil, err
		}
		for _, f := range items {
			names[f.Name] = true
		}
		if next == "" {
			break
		}
		marker = next
	}
	return names, nil
}

func addFailed(res *vfs.ShareSaveResult, p, msg string) {
	if res.Failed == nil {
		res.Failed = map[string]string{}
	}
	res.Failed[p] = msg
}

func addNote(res *vfs.ShareSaveResult, msg string) {
	if res.Note != "" {
		res.Note += "；"
	}
	res.Note += msg
}

// normShareDir 规范化分享内目录路径（只做形状整理，不校验字符：分享里的名字是外部数据）。
func normShareDir(p string) string {
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

// fatalShareErr 判断转存中的错误是否应该停止整个转存（其余条目也不会成功）。
func fatalShareErr(err error) bool {
	for _, k := range []error{vfs.ErrQuotaExceeded, vfs.ErrVerificationRequired, vfs.ErrRateLimited, vfs.ErrAuthExpired,
		vfs.ErrShareUnavailable, vfs.ErrSharePassword, vfs.ErrUnavailable} {
		if errors.Is(err, k) {
			return true
		}
	}
	return false
}

func errMessage(err error) string {
	var ve *vfs.Error
	if errors.As(err, &ve) && ve.Message != "" {
		return ve.Message
	}
	return err.Error()
}

// saveBatch 用一个批量请求转存一批条目；分享令牌失效的条目换新令牌后重试一次。
func (s *storage) saveBatch(ctx context.Context, ss *shareSession, driveID, dst, dstID string, batch []vfs.ShareEntry,
	res *vfs.ShareSaveResult, progress func()) error {
	pending := batch
	for round := 0; round < 2 && len(pending) > 0; round++ {
		tok, err := ss.shareToken(ctx)
		if err != nil {
			return err
		}
		reqs := make([]map[string]any, 0, len(pending))
		for i, e := range pending {
			reqs = append(reqs, map[string]any{
				"body": map[string]any{"file_id": e.ID, "share_id": ss.ref.ID, "auto_rename": true,
					"to_parent_file_id": dstID, "to_drive_id": driveID},
				"headers": map[string]string{"Content-Type": "application/json"},
				"id":      strconv.Itoa(i),
				"method":  "POST",
				"url":     "/file/copy",
			})
		}
		var r struct {
			Responses []struct {
				ID     string          `json:"id"`
				Status int             `json:"status"`
				Body   json.RawMessage `json:"body"`
			} `json:"responses"`
		}
		hdr := func() http.Header { return http.Header{"X-Share-Token": []string{tok}} }
		// 转存不是幂等的（重试会多出一份），网络错误不重试。
		err = s.callH(ctx, "share_save", dst, webPaths[opCopy], map[string]any{"resource": "file", "requests": reqs}, &r, false, hdr)
		if err != nil {
			var ae *apiError
			if errors.As(err, &ae) {
				if isShareTokenInvalid(ae.Code) && round == 0 && ae.Code != "AccessTokenInvalid" {
					ss.dropToken(tok)
					continue
				}
				err = shareClassify("share_save", dst, ae, ss.ref.Password != "")
			}
			return err
		}
		byID := map[string]int{}
		for i, rr := range r.Responses {
			byID[rr.ID] = i
		}
		var retry []vfs.ShareEntry
		var fatal error
		fail := func(e vfs.ShareEntry, err error) {
			if fatal == nil && fatalShareErr(err) {
				fatal = err
			}
			addFailed(res, e.Path, errMessage(err))
			progress()
		}
		// 服务端已经收到整批请求，逐项记录结果（某一项出现致命错误也把其余项的结果记完）。
		for i, e := range pending {
			k, ok := byID[strconv.Itoa(i)]
			if !ok {
				addFailed(res, e.Path, "阿里云盘没有返回这一项的结果")
				progress()
				continue
			}
			rr := r.Responses[k]
			if rr.Status >= 400 {
				ae := parseAPIError(rr.Status, rr.Body)
				if isShareTokenInvalid(ae.Code) && round == 0 {
					retry = append(retry, e)
					continue
				}
				fail(e, shareClassify("share_save", e.Path, ae, ss.ref.Password != ""))
				continue
			}
			var b struct {
				FileID      string `json:"file_id"`
				AsyncTaskID string `json:"async_task_id"`
			}
			_ = json.Unmarshal(rr.Body, &b)
			if b.AsyncTaskID != "" {
				note, err := s.waitTask(ctx, dst, b.AsyncTaskID, ss.ref.Password != "")
				if err != nil {
					fail(e, err)
					continue
				}
				if note != "" {
					addNote(res, e.Name+"："+note)
				}
			}
			res.Saved = append(res.Saved, vfs.Join(dst, e.Name))
			progress()
		}
		if fatal != nil {
			return fatal
		}
		if len(retry) > 0 {
			ss.dropToken(tok)
		}
		pending = retry
	}
	for _, e := range pending {
		addFailed(res, e.Path, "阿里云盘：分享令牌反复失效")
		progress()
	}
	return nil
}

// waitTask 轮询异步转存任务直到结束。部分成功时返回说明（条目仍算已保存）。
func (s *storage) waitTask(ctx context.Context, dst, taskID string, pwdGiven bool) (string, error) {
	deadline := time.Now().Add(shareTaskMaxDur)
	wait := taskPollInterval
	for {
		var r struct {
			State         string `json:"state"`
			Status        string `json:"status"`
			ErrorCode     string `json:"error_code"`
			ErrorMessage  string `json:"error_message"`
			FailedProcess int64  `json:"failed_process"`
			TotalProcess  int64  `json:"total_process"`
		}
		if err := s.call(ctx, "share_save", dst, "/v2/async_task/get", map[string]any{"async_task_id": taskID}, &r, true); err != nil {
			return "", err
		}
		st := r.State
		if st == "" {
			st = r.Status
		}
		switch st {
		case "Succeed", "Success", "Finished":
			return "", nil
		case "PartialSucceed":
			if r.FailedProcess > 0 {
				return fmt.Sprintf("部分文件转存失败（%d / %d）", r.FailedProcess, r.TotalProcess), nil
			}
			return "部分文件转存失败", nil
		case "Failed", "Fail", "Error":
			code := r.ErrorCode
			if code == "" {
				code = "AsyncTaskFailed"
			}
			return "", shareClassify("share_save", dst, &apiError{Status: 400, Code: code, Message: r.ErrorMessage}, pwdGiven)
		}
		if time.Now().After(deadline) {
			return "", vfs.Errorf("share_save", dst, vfs.ErrUnavailable, "阿里云盘转存任务长时间未完成，请稍后在网盘里查看")
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return "", vfs.Wrap("share_save", dst, vfs.ErrUnavailable, ctx.Err())
		case <-t.C:
		}
		if wait < 3*taskPollInterval {
			wait += taskPollInterval / 2
		}
	}
}
