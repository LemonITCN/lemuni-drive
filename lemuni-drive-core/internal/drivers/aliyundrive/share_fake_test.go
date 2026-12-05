package aliyundrive

// 分享链接的模拟接口：别人的分享（独立的文件树，用户自己的网盘里看不到）、提取码、分享令牌、
// 分页、嵌套目录、转存（批量 + 异步任务）、上限、失效、风控。挂在 fakeDrive 上（fake_test.go 调用这里的入口）。

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"
)

type pubShare struct {
	id, pwd string
	roots   []string
	state   string // "" 正常 / expired / cancelled / forbidden
}

type pubShares struct {
	files  map[string]*ffile // 分享者的文件（与用户网盘分开）
	shares map[string]*pubShare
	tokens map[string]string // 分享令牌 → share_id
	seq    int

	// 统计
	tokenIssued int
	listCalls   int
	batchSizes  []int
	taskPolls   int

	// 故障注入
	challenge   bool           // 所有分享接口返回 HTML 滑块页
	captchaCode bool           // 返回验证码错误码
	asyncDirs   bool           // 目录转存走异步任务
	taskFail    string         // 异步任务失败的错误码
	saveLimit   int            // 单个批量请求里超过这个数的条目报上限（0 不限）
	itemErr     map[string]int // file_id → 报错状态（配合 itemErrCode）
	itemErrCode string
	tasks       map[string]int // 异步任务 → 还要轮询几次
}

func (f *fakeDrive) shares2() *pubShares {
	if f.pub == nil {
		f.pub = &pubShares{files: map[string]*ffile{}, shares: map[string]*pubShare{}, tokens: map[string]string{},
			itemErr: map[string]int{}, tasks: map[string]int{}}
	}
	return f.pub
}

// addPubFile 在分享者的文件树里加一个文件或目录（data 为 nil 表示目录），返回 file_id。
func (f *fakeDrive) addPubFile(parent, name string, data []byte) string {
	p := f.shares2()
	p.seq++
	id := fmt.Sprintf("pubfile%06d", p.seq)
	typ := "folder"
	if data != nil {
		typ = "file"
	}
	p.files[id] = &ffile{id: id, parent: parent, name: name, typ: typ, data: data, updated: time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)}
	return id
}

// addPubShare 建一个分享，roots 是分享里的顶层条目。
func (f *fakeDrive) addPubShare(id, pwd string, roots ...string) *pubShare {
	sh := &pubShare{id: id, pwd: pwd, roots: roots}
	f.shares2().shares[id] = sh
	return sh
}

// expireShareTokens 让已发出的分享令牌全部失效（模拟两小时过期）。
func (f *fakeDrive) expireShareTokens() {
	f.mu.Lock()
	f.shares2().tokens = map[string]string{}
	f.mu.Unlock()
}

// inShare 判断 id 是否在分享 sh 里（顶层条目或其后代）。
func (p *pubShares) inShare(sh *pubShare, id string) bool {
	for depth := 0; depth < 100; depth++ {
		for _, r := range sh.roots {
			if r == id {
				return true
			}
		}
		x, ok := p.files[id]
		if !ok || x.parent == "" {
			return false
		}
		id = x.parent
	}
	return false
}

func (p *pubShares) children(parent string) []*ffile {
	var out []*ffile
	for _, x := range p.files {
		if x.parent == parent {
			out = append(out, x)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].name != out[j].name {
			return out[i].name < out[j].name
		}
		return out[i].id < out[j].id
	})
	return out
}

func pubJSON(sh *pubShare, x *ffile) map[string]any {
	m := map[string]any{"drive_id": "d-sharer", "share_id": sh.id, "file_id": x.id, "parent_file_id": x.parent, "name": x.name,
		"type": x.typ, "updated_at": x.updated.Format("2006-01-02T15:04:05.000Z"), "created_at": x.updated.Format(time.RFC3339)}
	if x.typ == "file" {
		m["size"] = len(x.data)
		m["thumbnail"] = "https://thumb.example.invalid/" + x.id
	}
	return m
}

func (p *pubShares) shareState(w http.ResponseWriter, sh *pubShare) bool {
	switch sh.state {
	case "expired":
		apiErr(w, 400, "ShareLink.Expired", "share link expired")
	case "cancelled":
		apiErr(w, 400, "ShareLink.Cancelled", "share link cancelled")
	case "forbidden":
		apiErr(w, 400, "ShareLink.Forbidden", "share link forbidden")
	default:
		return false
	}
	return true
}

// servePublicShare 处理不需要登录的分享接口（调用时已持有 f.mu）。
func (f *fakeDrive) servePublicShare(w http.ResponseWriter, r *http.Request, path string, req map[string]any) bool {
	isList := path == "/adrive/v3/file/list" && str(req, "share_id") != ""
	switch {
	case path == "/adrive/v3/share_link/get_share_by_anonymous", path == "/v2/share_link/get_share_token",
		path == "/adrive/v2/file/get_by_share", isList:
	default:
		return false
	}
	p := f.shares2()
	if p.challenge {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><body><div id="nocaptcha">请拖动滑块完成验证</div><script>var _____tmd_____=1</script></body></html>`))
		return true
	}
	if p.captchaCode {
		apiErr(w, 400, "CaptchaRequired", "need captcha")
		return true
	}
	if r.Header.Get("Authorization") != "" && path != "/v2/share_link/get_share_token" {
		// 浏览接口不应带登录凭据（驱动用的是分享令牌）。
		apiErr(w, 400, "InvalidParameter", "unexpected authorization")
		return true
	}
	if r.Header.Get("X-Canary") == "" {
		apiErr(w, 400, "InvalidParameter", "missing canary")
		return true
	}
	switch path {
	case "/adrive/v3/share_link/get_share_by_anonymous":
		if r.URL.Query().Get("share_id") != str(req, "share_id") {
			apiErr(w, 400, "InvalidParameter", "share_id mismatch")
			return true
		}
		sh, ok := p.shares[str(req, "share_id")]
		if !ok {
			apiErr(w, 404, "NotFound.ShareLink", "not found")
			return true
		}
		if p.shareState(w, sh) {
			return true
		}
		var infos []any
		for _, id := range sh.roots {
			x := p.files[id]
			infos = append(infos, map[string]any{"file_id": x.id, "file_name": x.name, "type": x.typ})
		}
		writeJSON(w, 200, map[string]any{"share_name": "学习资料", "creator_name": "分享者", "creator_id": "c1",
			"expiration": "2027-01-01T00:00:00.000Z", "updated_at": "2026-11-01T08:00:00.000Z",
			"file_count": len(sh.roots), "file_infos": infos})
		return true
	case "/v2/share_link/get_share_token":
		sh, ok := p.shares[str(req, "share_id")]
		if !ok {
			apiErr(w, 404, "NotFound.ShareLink", "not found")
			return true
		}
		if p.shareState(w, sh) {
			return true
		}
		if sh.pwd != str(req, "share_pwd") {
			apiErr(w, 400, "InvalidResource.SharePwd", "share pwd is not valid")
			return true
		}
		p.tokenIssued++
		tok := fmt.Sprintf("st-%d", p.tokenIssued)
		p.tokens[tok] = sh.id
		writeJSON(w, 200, map[string]any{"share_token": tok, "expires_in": 7200, "expire_time": "2026-12-05T10:00:00Z"})
		return true
	}
	// 以下需要分享令牌
	sid, ok := p.tokens[r.Header.Get("X-Share-Token")]
	if !ok || sid != str(req, "share_id") {
		apiErr(w, 401, "ShareLinkTokenInvalid", "share token is invalid")
		return true
	}
	sh := p.shares[sid]
	if p.shareState(w, sh) {
		return true
	}
	if path == "/adrive/v2/file/get_by_share" {
		x, ok := p.files[str(req, "file_id")]
		if !ok || !p.inShare(sh, x.id) {
			apiErr(w, 404, "NotFound.File", "not found")
			return true
		}
		writeJSON(w, 200, pubJSON(sh, x))
		return true
	}
	// 列目录
	p.listCalls++
	parent := str(req, "parent_file_id")
	var items []*ffile
	if parent == "root" {
		for _, id := range sh.roots {
			items = append(items, p.files[id])
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].name != items[j].name {
				return items[i].name < items[j].name
			}
			return items[i].id < items[j].id
		})
	} else {
		if !p.inShare(sh, parent) {
			apiErr(w, 404, "NotFound.File", "not found")
			return true
		}
		items = p.children(parent)
	}
	limit := int(num(req, "limit"))
	if limit <= 0 || limit > 200 {
		apiErr(w, 400, "InvalidParameter.Limit", "bad limit")
		return true
	}
	off, _ := strconv.Atoi(str(req, "marker"))
	end := min(off+limit, len(items))
	out := []any{}
	for _, x := range items[off:end] {
		out = append(out, pubJSON(sh, x))
	}
	next := ""
	if end < len(items) {
		next = strconv.Itoa(end)
	}
	writeJSON(w, 200, map[string]any{"items": out, "next_marker": next})
	return true
}

// serveShareAuthed 处理需要登录的转存批量请求与异步任务查询（调用时已持有 f.mu，已校验登录与设备签名）。
func (f *fakeDrive) serveShareAuthed(w http.ResponseWriter, r *http.Request, path string, req map[string]any) bool {
	p := f.shares2()
	if path == "/v2/async_task/get" {
		id := str(req, "async_task_id")
		left, ok := p.tasks[id]
		if !ok {
			apiErr(w, 404, "NotFound.AsyncTask", "no task")
			return true
		}
		p.taskPolls++
		if left > 0 {
			p.tasks[id] = left - 1
			writeJSON(w, 200, map[string]any{"async_task_id": id, "state": "Running", "total_process": 3, "consumed_process": 1})
			return true
		}
		if p.taskFail != "" {
			writeJSON(w, 200, map[string]any{"async_task_id": id, "state": "Failed", "error_code": p.taskFail, "error_message": "task failed"})
			return true
		}
		writeJSON(w, 200, map[string]any{"async_task_id": id, "state": "Succeed", "total_process": 3, "consumed_process": 3})
		return true
	}
	if path != "/v3/batch" || r.Header.Get("X-Share-Token") == "" {
		return false
	}
	reqs, _ := req["requests"].([]any)
	if len(reqs) == 0 || len(reqs) > 100 {
		apiErr(w, 400, "InvalidParameter.Requests", "1..100")
		return true
	}
	p.batchSizes = append(p.batchSizes, len(reqs))
	sid, tokOK := p.tokens[r.Header.Get("X-Share-Token")]
	var out []any
	for i, it := range reqs {
		m, _ := it.(map[string]any)
		sub, _ := m["body"].(map[string]any)
		st, res := f.shareCopy(p, sub, sid, tokOK, i)
		out = append(out, map[string]any{"id": str(m, "id"), "status": st, "body": res})
	}
	writeJSON(w, 200, map[string]any{"responses": out})
	return true
}

func (f *fakeDrive) shareCopy(p *pubShares, sub map[string]any, sid string, tokOK bool, idx int) (int, any) {
	if str(sub, "share_id") == "" || str(sub, "file_id") == "" {
		return 400, map[string]any{"code": "InvalidParameter", "message": "missing"}
	}
	if !tokOK || sid != str(sub, "share_id") {
		return 401, map[string]any{"code": "ShareLinkTokenInvalid", "message": "share token is invalid"}
	}
	if sub["auto_rename"] != true {
		return 400, map[string]any{"code": "InvalidParameter", "message": "auto_rename"}
	}
	if d := str(sub, "to_drive_id"); d != fakeDrive1 && d != fakeDrive2 {
		return 404, map[string]any{"code": "NotFound.Drive", "message": "drive"}
	}
	if p.saveLimit > 0 && idx >= p.saveLimit {
		return 400, map[string]any{"code": "ShareLink.SaveCountExceeded", "message": "超出单次转存数量上限"}
	}
	sh := p.shares[sid]
	x, ok := p.files[str(sub, "file_id")]
	if !ok || !p.inShare(sh, x.id) {
		return 404, notFound
	}
	if st, bad := p.itemErr[x.id]; bad {
		return st, map[string]any{"code": p.itemErrCode, "message": "injected"}
	}
	to, ok := f.getVisible(str(sub, "to_parent_file_id"))
	if !ok || to.typ != "folder" {
		return 404, notFound
	}
	var cp func(src *ffile, parent, name string) string
	cp = func(src *ffile, parent, name string) string {
		n := &ffile{id: f.newID(), parent: parent, name: name, typ: src.typ, data: append([]byte(nil), src.data...), updated: time.Now()}
		f.files[n.id] = n
		for _, c := range p.children(src.id) {
			cp(c, n.id, c.name)
		}
		return n.id
	}
	name := x.name
	for i := 1; f.child(to.id, name) != nil; i++ {
		name = fmt.Sprintf("%s(%d)", x.name, i)
	}
	id := cp(x, to.id, name)
	if x.typ == "folder" && p.asyncDirs {
		tid := "task-" + id
		p.tasks[tid] = 2
		return 202, map[string]any{"file_id": id, "drive_id": fakeDrive1, "async_task_id": tid}
	}
	return 201, map[string]any{"file_id": id, "drive_id": fakeDrive1}
}

// userTree 返回用户网盘里 dir（file_id）下的「相对路径 → 内容」（目录内容为 "<dir>"）。
func (f *fakeDrive) userTree(dirID string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	var walk func(id, prefix string)
	walk = func(id, prefix string) {
		for _, c := range f.children(id) {
			p := prefix + "/" + c.name
			if c.typ == "folder" {
				out[p] = "<dir>"
				walk(c.id, p)
			} else {
				out[p] = string(c.data)
			}
		}
	}
	walk(dirID, "")
	return out
}

func (f *fakeDrive) childID(parent, name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if x := f.child(parent, name); x != nil {
		return x.id
	}
	return ""
}
