package aliyundrive

// 本文件是阿里云盘接口的进程内模拟（httptest），按网页端 / 开放平台两套路径提供同一套行为。
// 只用于测试，不含任何真实账号信息。

import (
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type ffile struct {
	id, parent, name, typ string
	data                  []byte
	updated               time.Time
	trashed               bool
	pending               bool
	size                  int64
	parts                 map[int][]byte
	uploadID              string
	overwrite             bool
}

type fshare struct {
	id, pwd   string
	ids       []string
	cancelled bool
	created   time.Time
}

type fakeDrive struct {
	t   *testing.T
	mu  sync.Mutex
	srv *httptest.Server
	web bool

	files  map[string]*ffile
	nextID int

	refreshToken string
	accessToken  string
	sessions     map[string]string // device id → 公钥
	shares       map[string]*fshare

	// 统计与故障注入
	partPuts       int
	rapidHits      int
	tokenRefreshes int
	sessionCreates int
	usedTokens     map[string]int // access_token → 业务请求次数
	failNextPut    int            // 让接下来若干次分片上传返回 503

	// 分享链接（share_fake_test.go）
	pub *pubShares

	// 扫码登录状态（测试直接改）
	qrStatus   string
	qrBizExt   string
	openStatus string

	// 在线播放与缩略图（media_test.go 设置）
	playHook  func(fileID string) (int, any)
	thumbReqs []map[string]any
}

const (
	fakeUser   = "u-test"
	fakeDrive1 = "d-backup"
	fakeDrive2 = "d-resource"
	fakeRT0    = "rt-initial"
)

func newFake(t *testing.T, web bool) *fakeDrive {
	f := &fakeDrive{t: t, web: web, files: map[string]*ffile{}, refreshToken: fakeRT0,
		sessions: map[string]string{}, shares: map[string]*fshare{}, usedTokens: map[string]int{}}
	f.files["root"] = &ffile{id: "root", typ: "folder", updated: time.Now()}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	u := f.srv.URL
	setEndpoints(endpoints{API: u, Auth: u, Passport: u, Open: u, OpenQR: "https://example.invalid/o?sid="})
	t.Cleanup(func() { setEndpoints(defaultEndpoints) })
	return f
}

func (f *fakeDrive) newID() string {
	f.nextID++
	return fmt.Sprintf("f%06d", f.nextID)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func apiErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"code": code, "message": msg})
}

// visible 判断文件是否可见（未在回收站、祖先未在回收站、已完成上传）。
func (f *fakeDrive) visible(x *ffile) bool {
	for depth := 0; x != nil && depth < 1000; depth++ {
		if x.trashed || x.pending {
			return false
		}
		if x.id == "root" {
			return true
		}
		x = f.files[x.parent]
	}
	return false
}

func (f *fakeDrive) child(parent, name string) *ffile {
	for _, x := range f.files {
		if x.parent == parent && x.name == name && f.visible(x) {
			return x
		}
	}
	return nil
}

func (f *fakeDrive) children(parent string) []*ffile {
	var out []*ffile
	for _, x := range f.files {
		if x.parent == parent && x.id != "root" && f.visible(x) {
			out = append(out, x)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func sha1Upper(b []byte) string {
	s := sha1.Sum(b)
	return strings.ToUpper(hex.EncodeToString(s[:]))
}

func (f *fakeDrive) fileJSON(x *ffile) map[string]any {
	m := map[string]any{
		"drive_id": fakeDrive1, "file_id": x.id, "parent_file_id": x.parent, "name": x.name, "type": x.typ,
		"updated_at": x.updated.UTC().Format("2006-01-02T15:04:05.000Z"), "created_at": x.updated.UTC().Format(time.RFC3339),
	}
	if x.typ == "file" {
		m["size"] = len(x.data)
		m["content_hash"] = sha1Upper(x.data)
		m["content_hash_name"] = "sha1"
		m["category"] = "others"
		switch {
		case strings.HasSuffix(x.name, ".mp4"):
			m["category"] = "video"
		case strings.HasSuffix(x.name, ".jpg"):
			m["category"] = "image"
		}
	}
	return m
}

func (f *fakeDrive) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/dl/"):
		f.download(w, r)
		return
	case strings.HasPrefix(path, "/up/"):
		f.uploadPart(w, r)
		return
	case path == "/newlogin/qrcode/generate.do":
		writeJSON(w, 200, map[string]any{"content": map[string]any{"data": map[string]any{"t": 1733300000000, "ck": "ck-1", "codeContent": "https://passport.example.invalid/qr?x=1"}}})
		return
	case path == "/newlogin/qrcode/query.do":
		_ = r.ParseForm()
		if r.PostForm.Get("ck") != "ck-1" || r.PostForm.Get("t") != "1733300000000" {
			apiErr(w, 400, "BadRequest", "bad t/ck")
			return
		}
		f.mu.Lock()
		st, biz := f.qrStatus, f.qrBizExt
		f.mu.Unlock()
		writeJSON(w, 200, map[string]any{"content": map[string]any{"data": map[string]any{"qrCodeStatus": st, "bizExt": biz}}})
		return
	case path == "/oauth/authorize/qrcode":
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b["client_id"] != "cid" || b["client_secret"] != "csecret" {
			apiErr(w, 400, "InvalidClient", "bad client")
			return
		}
		writeJSON(w, 200, map[string]any{"qrCodeUrl": f.srv.URL + "/oauth/qrcode/sid-1", "sid": "sid-1"})
		return
	case path == "/oauth/qrcode/sid-1/status":
		f.mu.Lock()
		st := f.openStatus
		f.mu.Unlock()
		res := map[string]any{"status": st}
		if st == "LoginSuccess" {
			res["authCode"] = "authcode-1"
		}
		writeJSON(w, 200, res)
		return
	}

	body, _ := io.ReadAll(r.Body)
	var req map[string]any
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			apiErr(w, 400, "InvalidParameter", "bad json")
			return
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	switch path {
	case "/v2/account/token", "/oauth/access_token":
		f.token(w, req)
		return
	}
	if f.servePublicShare(w, r, path, req) {
		return
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok == "" || tok != f.accessToken {
		apiErr(w, 401, "AccessTokenInvalid", "AccessToken is invalid")
		return
	}
	if f.web {
		if path == "/users/v1/users/device/create_session" {
			pub, _ := req["pubKey"].(string)
			dev := r.Header.Get("X-Device-Id")
			msg := fmt.Sprintf("%s:%s:%s:%d", webSignAppID, dev, fakeUser, 0)
			if dev == "" || !verifySig(pub, msg, r.Header.Get("X-Signature")) {
				apiErr(w, 400, "InvalidParameter.Signature", "bad signature")
				return
			}
			f.sessions[dev] = pub
			f.sessionCreates++
			writeJSON(w, 200, map[string]any{"result": true, "success": true})
			return
		}
		dev := r.Header.Get("X-Device-Id")
		pub, ok := f.sessions[dev]
		if !ok || !verifySig(pub, fmt.Sprintf("%s:%s:%s:%d", webSignAppID, dev, fakeUser, 0), r.Header.Get("X-Signature")) {
			apiErr(w, 400, "DeviceSessionSignatureInvalid", "signature invalid")
			return
		}
		if r.Header.Get("X-Canary") == "" {
			apiErr(w, 400, "InvalidParameter", "missing canary")
			return
		}
	}
	f.usedTokens[tok]++
	if f.serveShareAuthed(w, r, path, req) {
		return
	}
	if d, ok := req["drive_id"].(string); ok && d != fakeDrive1 && d != fakeDrive2 {
		apiErr(w, 404, "NotFound.Drive", "drive not found")
		return
	}
	if !f.web && path == "/v3/batch" {
		apiErr(w, 404, "NotFound", "no such api")
		return
	}
	status, res := f.dispatch(path, req, tok)
	writeJSON(w, status, res)
}

func (f *fakeDrive) token(w http.ResponseWriter, req map[string]any) {
	if !f.web {
		if req["client_id"] != "cid" || req["client_secret"] != "csecret" {
			apiErr(w, 400, "InvalidClient", "bad client")
			return
		}
	}
	switch req["grant_type"] {
	case "refresh_token":
		if req["refresh_token"] != f.refreshToken {
			apiErr(w, 400, "InvalidParameter.RefreshToken", "refresh token is invalid")
			return
		}
	case "authorization_code":
		if req["code"] != "authcode-1" {
			apiErr(w, 400, "InvalidCode", "bad code")
			return
		}
	default:
		apiErr(w, 400, "InvalidParameter", "grant_type")
		return
	}
	f.tokenRefreshes++
	f.refreshToken = fmt.Sprintf("rt-%d", f.tokenRefreshes)
	f.accessToken = fmt.Sprintf("at-%d", f.tokenRefreshes)
	res := map[string]any{"access_token": f.accessToken, "refresh_token": f.refreshToken, "expires_in": 7200, "token_type": "Bearer"}
	if f.web {
		res["user_id"] = fakeUser
		res["default_drive_id"] = fakeDrive1
	}
	writeJSON(w, 200, res)
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func num(m map[string]any, k string) int64 {
	switch v := m[k].(type) {
	case float64:
		return int64(v)
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	}
	return 0
}

func (f *fakeDrive) getVisible(id string) (*ffile, bool) {
	x, ok := f.files[id]
	if !ok || !f.visible(x) {
		return nil, false
	}
	return x, true
}

var notFound = map[string]any{"code": "NotFound.File", "message": "The resource file cannot be found."}

func (f *fakeDrive) dispatch(path string, req map[string]any, tok string) (int, any) {
	op := ""
	for k, v := range webPaths {
		if v == path && f.web {
			op = opName(k)
		}
	}
	for k, v := range openPaths {
		if v == path && !f.web {
			op = opName(k)
		}
	}
	if path == "/v3/batch" {
		op = "batch"
	}
	switch op {
	case "user":
		return 200, map[string]any{"user_id": fakeUser, "name": "测试用户", "nick_name": "测试用户", "default_drive_id": fakeDrive1, "backup_drive_id": fakeDrive1, "resource_drive_id": fakeDrive2}
	case "quota":
		if f.web {
			return 200, map[string]any{"drive_used_size": 100, "drive_total_size": 1000}
		}
		return 200, map[string]any{"personal_space_info": map[string]any{"used_size": 100, "total_size": 1000}}
	case "list":
		pid := str(req, "parent_file_id")
		p, ok := f.getVisible(pid)
		if !ok {
			return 404, notFound
		}
		if p.typ != "folder" {
			return 400, map[string]any{"code": "InvalidParameter.ParentFileId", "message": "not a folder"}
		}
		all := f.children(pid)
		start, _ := strconv.Atoi(str(req, "marker"))
		limit := int(num(req, "limit"))
		if limit <= 0 || limit > 100 {
			limit = 100
		}
		end := min(start+limit, len(all))
		items := []any{}
		for _, x := range all[min(start, len(all)):end] {
			items = append(items, f.fileJSON(x))
		}
		next := ""
		if end < len(all) {
			next = strconv.Itoa(end)
		}
		return 200, map[string]any{"items": items, "next_marker": next}
	case "get":
		x, ok := f.getVisible(str(req, "file_id"))
		if !ok {
			return 404, notFound
		}
		m := f.fileJSON(x)
		_, a := req["image_thumbnail_process"]
		_, b := req["image_thumbnail_width"]
		if a || b {
			f.thumbReqs = append(f.thumbReqs, req)
			if m["category"] == "image" || m["category"] == "video" {
				m["thumbnail"] = "https://cn-beijing-data.aliyundrive.net/thumb/" + x.id + "?x-oss-signature=s"
			}
		}
		return 200, m
	case "video_play":
		if f.playHook == nil {
			return 404, map[string]any{"code": "NotFound.VideoPreviewInfo", "message": "not found"}
		}
		if req["category"] != "live_transcoding" || num(req, "url_expire_sec") <= 0 {
			return 400, map[string]any{"code": "InvalidParameter", "message": "bad category"}
		}
		return f.playHook(str(req, "file_id"))
	case "get_by_path":
		cur := f.files["root"]
		for _, seg := range strings.Split(strings.Trim(str(req, "file_path"), "/"), "/") {
			if seg == "" {
				continue
			}
			cur = f.child(cur.id, seg)
			if cur == nil {
				return 404, notFound
			}
		}
		return 200, f.fileJSON(cur)
	case "download":
		x, ok := f.getVisible(str(req, "file_id"))
		if !ok {
			return 404, notFound
		}
		return 200, map[string]any{"url": f.srv.URL + "/dl/" + x.id + "?x-oss-signature=secret", "expiration": time.Now().Add(15 * time.Minute).UTC().Format(time.RFC3339)}
	case "create":
		return f.create(req, tok)
	case "upload_url":
		x, ok := f.files[str(req, "file_id")]
		if !ok || !x.pending || x.uploadID != str(req, "upload_id") {
			return 404, notFound
		}
		return 200, map[string]any{"part_info_list": f.partURLs(x, req["part_info_list"])}
	case "complete":
		x, ok := f.files[str(req, "file_id")]
		if !ok || !x.pending || x.uploadID != str(req, "upload_id") {
			return 404, notFound
		}
		var buf bytes.Buffer
		for i := 1; i <= len(x.parts); i++ {
			buf.Write(x.parts[i])
		}
		if int64(buf.Len()) != x.size {
			return 400, map[string]any{"code": "InvalidParameter.Size", "message": "size mismatch"}
		}
		if old := f.child(x.parent, x.name); old != nil {
			if !x.overwrite {
				return 409, map[string]any{"code": "AlreadyExist.File", "message": "exists"}
			}
			old.trashed = true
		}
		x.data, x.pending, x.parts, x.updated = buf.Bytes(), false, nil, time.Now()
		return 200, f.fileJSON(x)
	case "update":
		x, ok := f.getVisible(str(req, "file_id"))
		if !ok {
			return 404, notFound
		}
		if name := str(req, "name"); name != "" && name != x.name {
			if f.child(x.parent, name) != nil {
				return 409, map[string]any{"code": "AlreadyExist.File", "message": "exists"}
			}
			x.name = name
		}
		return 200, f.fileJSON(x)
	case "trash":
		x, ok := f.getVisible(str(req, "file_id"))
		if !ok || x.id == "root" {
			return 404, notFound
		}
		x.trashed = true
		return 204, nil
	case "restore":
		x, ok := f.files[str(req, "file_id")]
		if !ok || !x.trashed {
			return 404, notFound
		}
		x.trashed = false
		return 204, nil
	case "delete":
		return f.del(req)
	case "move":
		return f.move(req)
	case "copy":
		return f.copy(req)
	case "batch":
		reqs, _ := req["requests"].([]any)
		var out []any
		for _, it := range reqs {
			m, _ := it.(map[string]any)
			sub, _ := m["body"].(map[string]any)
			var st int
			var res any
			switch str(m, "url") {
			case "/file/move":
				st, res = f.move(sub)
			case "/file/copy":
				st, res = f.copy(sub)
			case "/file/delete":
				st, res = f.del(sub)
			default:
				st, res = 404, map[string]any{"code": "NotFound", "message": "bad sub url"}
			}
			out = append(out, map[string]any{"id": str(m, "id"), "status": st, "body": res})
		}
		return 200, map[string]any{"responses": out}
	case "search":
		return f.search(req)
	case "share_create":
		var ids []string
		for _, v := range req["file_id_list"].([]any) {
			ids = append(ids, v.(string))
		}
		sh := &fshare{id: "s" + f.newID(), pwd: str(req, "share_pwd"), ids: ids, created: time.Now()}
		f.shares[sh.id] = sh
		return 200, f.shareJSON(sh)
	case "share_list":
		items := []any{}
		for _, sh := range f.shares {
			if !sh.cancelled {
				items = append(items, f.shareJSON(sh))
			}
		}
		return 200, map[string]any{"items": items, "next_marker": ""}
	case "share_cancel":
		sh, ok := f.shares[str(req, "share_id")]
		if !ok {
			return 404, map[string]any{"code": "NotFound.ShareLink", "message": "no share"}
		}
		sh.cancelled = true
		return 200, map[string]any{}
	}
	return 404, map[string]any{"code": "NotFound", "message": "unknown api " + path}
}

func opName(op apiOp) string {
	return map[apiOp]string{opList: "list", opGet: "get", opGetByPath: "get_by_path", opDownloadURL: "download", opCreate: "create",
		opUploadURL: "upload_url", opComplete: "complete", opUpdate: "update", opTrash: "trash", opRestore: "restore",
		opDelete: "delete", opMove: "move", opCopy: "copy", opSearch: "search", opUser: "user", opQuota: "quota",
		opShareCreate: "share_create", opShareList: "share_list", opShareCancel: "share_cancel", opVideoPlay: "video_play"}[op]
}

func (f *fakeDrive) shareJSON(sh *fshare) map[string]any {
	return map[string]any{"share_id": sh.id, "share_url": "https://www.alipan.com/s/" + sh.id, "share_pwd": sh.pwd,
		"file_id_list": sh.ids, "created_at": sh.created.UTC().Format(time.RFC3339), "expiration": "", "status": "enabled"}
}

func (f *fakeDrive) partURLs(x *ffile, list any) []any {
	var out []any
	arr, _ := list.([]any)
	for _, it := range arr {
		m, _ := it.(map[string]any)
		n := num(m, "part_number")
		out = append(out, map[string]any{"part_number": n, "upload_url": fmt.Sprintf("%s/up/%s/%d?sig=secret", f.srv.URL, x.id, n)})
	}
	return out
}

func (f *fakeDrive) create(req map[string]any, tok string) (int, any) {
	parent, ok := f.getVisible(str(req, "parent_file_id"))
	if !ok || parent.typ != "folder" {
		return 404, map[string]any{"code": "NotFound.ParentFileId", "message": "parent not found"}
	}
	name, typ, mode := str(req, "name"), str(req, "type"), str(req, "check_name_mode")
	if ex := f.child(parent.id, name); ex != nil && mode == "refuse" {
		return 200, map[string]any{"file_id": ex.id, "exist": true, "type": ex.typ, "file_name": ex.name, "parent_file_id": parent.id}
	}
	if typ == "folder" {
		x := &ffile{id: f.newID(), parent: parent.id, name: name, typ: "folder", updated: time.Now()}
		f.files[x.id] = x
		return 201, map[string]any{"file_id": x.id, "type": "folder", "parent_file_id": parent.id, "file_name": name}
	}
	size := num(req, "size")
	x := &ffile{id: f.newID(), parent: parent.id, name: name, typ: "file", updated: time.Now(), size: size,
		pending: true, parts: map[int][]byte{}, uploadID: "up-" + f.newID(), overwrite: mode == "overwrite"}
	if hash := str(req, "content_hash"); hash != "" {
		// 秒传：校验 proof_code 后查找相同内容。
		var src []byte
		found := false
		for _, o := range f.files {
			if o.typ == "file" && !o.pending && int64(len(o.data)) == size && sha1Upper(o.data) == hash {
				src, found = o.data, true
				break
			}
		}
		if size == 0 {
			found = true
		}
		if found {
			sum := md5.Sum([]byte(tok))
			v, _ := strconv.ParseUint(hex.EncodeToString(sum[:])[:16], 16, 64)
			want := ""
			if size > 0 {
				off := int64(v % uint64(size))
				want = base64.StdEncoding.EncodeToString(src[off:min(off+8, size)])
			}
			if str(req, "proof_code") != want {
				return 400, map[string]any{"code": "InvalidParameter.ProofCode", "message": "proof code mismatch"}
			}
			if old := f.child(parent.id, name); old != nil {
				old.trashed = true
			}
			x.pending, x.parts, x.data = false, nil, append([]byte(nil), src...)
			f.files[x.id] = x
			f.rapidHits++
			return 201, map[string]any{"file_id": x.id, "rapid_upload": true, "type": "file", "file_name": name}
		}
	}
	f.files[x.id] = x
	return 201, map[string]any{"file_id": x.id, "upload_id": x.uploadID, "rapid_upload": false, "type": "file",
		"file_name": name, "part_info_list": f.partURLs(x, req["part_info_list"])}
}

func (f *fakeDrive) uploadPart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut || r.Header.Get("Content-Type") != "" || r.URL.Query().Get("sig") != "secret" {
		w.WriteHeader(403)
		return
	}
	segs := strings.Split(strings.TrimPrefix(r.URL.Path, "/up/"), "/")
	if len(segs) != 2 {
		w.WriteHeader(404)
		return
	}
	n, _ := strconv.Atoi(segs[1])
	data, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(400)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failNextPut > 0 {
		f.failNextPut--
		w.WriteHeader(503)
		return
	}
	x, ok := f.files[segs[0]]
	if !ok || !x.pending {
		w.WriteHeader(404)
		return
	}
	if n != len(x.parts)+1 {
		// 阿里云盘要求按顺序上传分片
		w.WriteHeader(400)
		return
	}
	x.parts[n] = data
	f.partPuts++
	w.WriteHeader(200)
}

func (f *fakeDrive) download(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/dl/")
	if r.Header.Get("Authorization") != "" {
		w.WriteHeader(400)
		return
	}
	f.mu.Lock()
	x, ok := f.getVisible(id)
	var data []byte
	if ok {
		data = x.data
	}
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(404)
		return
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func (f *fakeDrive) del(req map[string]any) (int, any) {
	x, ok := f.files[str(req, "file_id")]
	if !ok || x.id == "root" {
		return 404, notFound
	}
	var rm func(id string)
	rm = func(id string) {
		for _, c := range f.files {
			if c.parent == id && c.id != "root" {
				rm(c.id)
			}
		}
		delete(f.files, id)
	}
	rm(x.id)
	return 204, nil
}

func (f *fakeDrive) isAncestor(anc, id string) bool {
	for cur := id; cur != "" && cur != "root"; cur = f.files[cur].parent {
		if cur == anc {
			return true
		}
		if f.files[cur] == nil {
			return false
		}
	}
	return anc == "root"
}

func (f *fakeDrive) move(req map[string]any) (int, any) {
	x, ok := f.getVisible(str(req, "file_id"))
	if !ok {
		return 404, notFound
	}
	to, ok := f.getVisible(str(req, "to_parent_file_id"))
	if !ok || to.typ != "folder" {
		return 404, notFound
	}
	if f.isAncestor(x.id, to.id) {
		return 400, map[string]any{"code": "InvalidParameter", "message": "cannot move into itself"}
	}
	name := x.name
	if nn := str(req, "new_name"); nn != "" {
		name = nn
	}
	if ex := f.child(to.id, name); ex != nil && ex != x {
		return 409, map[string]any{"code": "AlreadyExist.File", "message": "exists"}
	}
	x.parent, x.name = to.id, name
	return 200, map[string]any{"file_id": x.id, "drive_id": fakeDrive1}
}

func (f *fakeDrive) copy(req map[string]any) (int, any) {
	x, ok := f.getVisible(str(req, "file_id"))
	if !ok {
		return 404, notFound
	}
	to, ok := f.getVisible(str(req, "to_parent_file_id"))
	if !ok || to.typ != "folder" {
		return 404, notFound
	}
	name := x.name
	if nn := str(req, "new_name"); nn != "" {
		name = nn
	}
	for i := 1; f.child(to.id, name) != nil; i++ {
		name = fmt.Sprintf("%s(%d)", x.name, i)
	}
	var cp func(src *ffile, parent, name string) string
	cp = func(src *ffile, parent, name string) string {
		n := &ffile{id: f.newID(), parent: parent, name: name, typ: src.typ, data: append([]byte(nil), src.data...), updated: time.Now()}
		f.files[n.id] = n
		for _, c := range f.children(src.id) {
			cp(c, n.id, c.name)
		}
		return n.id
	}
	id := cp(x, to.id, name)
	return 201, map[string]any{"file_id": id, "drive_id": fakeDrive1}
}

var (
	reNameMatch = regexp.MustCompile(`name match "((?:[^"\\]|\\.)*)"`)
	reParent    = regexp.MustCompile(`parent_file_id = "((?:[^"\\]|\\.)*)"`)
)

func unq(s string) string {
	s = strings.ReplaceAll(s, `\"`, `"`)
	return strings.ReplaceAll(s, `\\`, `\`)
}

func (f *fakeDrive) search(req map[string]any) (int, any) {
	q := str(req, "query")
	name, parent := "", ""
	if m := reNameMatch.FindStringSubmatch(q); m != nil {
		name = unq(m[1])
	}
	if m := reParent.FindStringSubmatch(q); m != nil {
		parent = unq(m[1])
	}
	var ids []string
	for id, x := range f.files {
		if id == "root" || !f.visible(x) {
			continue
		}
		if name != "" && !strings.Contains(strings.ToLower(x.name), strings.ToLower(name)) {
			continue
		}
		if parent != "" && x.parent != parent {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	items := []any{}
	for _, id := range ids {
		items = append(items, f.fileJSON(f.files[id]))
	}
	return 200, map[string]any{"items": items, "next_marker": ""}
}
