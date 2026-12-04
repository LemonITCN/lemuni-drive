package pan123

// 123 云盘开放平台的模拟服务端：按开放平台文档的接口语义（统一结构 {code, message, data}、Bearer 令牌、
// v2 列表用 lastFileId 翻页、上传 create → slice → upload_complete、回收站 trash / recover / delete）实现，
// 数据放在 fakedisk 里。不含任何真实账号信息。

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk/fakedisk"
)

type fake struct {
	t    *testing.T
	srv  *httptest.Server
	disk *fakedisk.Disk

	mu        sync.Mutex
	tokens    map[string]bool
	tokenN    int
	refresh   string
	uploads   map[string]*fakeUpload
	completes map[string]int
	shares    []fakeShare
	sliceN    int
	tokenReqs int
	tasks     map[int64]int // 异步复制任务 → 已查询次数
	fail429   int
	calls     map[string]int
}

type fakeUpload struct {
	parent string
	name   string
	size   int64
	etag   string
	slices map[int][]byte
}

type fakeShare struct {
	id   int64
	key  string
	pwd  string
	name string
}

const (
	testClientID     = "cid-test"
	testClientSecret = "csecret-test"
	testSliceSize    = 4 << 20
)

func newFake(t *testing.T) *fake {
	f := &fake{t: t, disk: fakedisk.New("0", 10000), tokens: map[string]bool{}, uploads: map[string]*fakeUpload{},
		completes: map[string]int{}, tasks: map[int64]int{}, calls: map[string]int{}}
	f.disk.AutoRename = true // duplicate=1：同名时保留两者（自动改名）
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	old := currentEndpoints()
	setEndpoints(endpoints{API: f.srv.URL, Authorize: f.srv.URL + "/auth"})
	noThrottle = true
	t.Cleanup(func() { setEndpoints(old); noThrottle = false })
	return f
}

func (f *fake) newToken() string {
	f.tokenN++
	tok := fmt.Sprintf("tok-%d-abcdefghijklmnop", f.tokenN)
	f.tokens[tok] = true
	return tok
}

// revokeAll 让所有已签发的令牌失效（模拟过期）。
func (f *fake) revokeAll() {
	f.mu.Lock()
	f.tokens = map[string]bool{}
	f.mu.Unlock()
}

func reply(w http.ResponseWriter, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": msg, "data": data, "x-traceID": "test"})
}

func ok(w http.ResponseWriter, data any) { reply(w, 0, "ok", data) }

// num 把 JSON 里的数字或数字字符串转成十进制字符串。
func num(v any) string {
	switch x := v.(type) {
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case string:
		return x
	case json.Number:
		return x.String()
	}
	return ""
}

func nums(v any) []string {
	arr, _ := v.([]any)
	var out []string
	for _, x := range arr {
		out = append(out, num(x))
	}
	return out
}

func fileJSON(n fakedisk.Node, detail bool) map[string]any {
	typ := 0
	if n.Dir {
		typ = 1
	}
	etag := ""
	if !n.Dir {
		s := md5.Sum(n.Data)
		etag = hex.EncodeToString(s[:])
	}
	id, _ := strconv.ParseInt(n.ID, 10, 64)
	pid, _ := strconv.ParseInt(n.Parent, 10, 64)
	tr := 0
	if n.Trashed {
		tr = 1
	}
	m := map[string]any{"filename": n.Name, "type": typ, "size": n.Size(), "etag": etag, "status": 0, "category": 0, "trashed": tr,
		"createAt": n.Created.In(shanghai).Format("2006-01-02 15:04:05"), "updateAt": n.MTime.In(shanghai).Format("2006-01-02 15:04:05")}
	if detail {
		m["fileID"], m["parentFileID"] = id, pid
	} else {
		m["fileId"], m["parentFileId"] = id, pid
	}
	return m
}

func (f *fake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls[r.URL.Path]++
	f.mu.Unlock()
	switch r.URL.Path {
	case "/api/v1/access_token":
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b["clientID"] != testClientID || b["clientSecret"] != testClientSecret {
			reply(w, 1, "clientID 或 clientSecret 错误", nil)
			return
		}
		f.mu.Lock()
		f.tokenReqs++
		tok := f.newToken()
		f.mu.Unlock()
		ok(w, map[string]any{"accessToken": tok, "expiredAt": time.Now().Add(30 * 24 * time.Hour).Format(time.RFC3339)})
		return
	case "/api/v1/oauth2/access_token":
		q := r.URL.Query()
		if q.Get("client_id") != testClientID || q.Get("client_secret") != testClientSecret {
			reply(w, 1, "client 无效", nil)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch q.Get("grant_type") {
		case "authorization_code":
			if q.Get("code") != "good-code" || q.Get("redirect_uri") == "" {
				reply(w, 1, "code 无效", nil)
				return
			}
		case "refresh_token":
			if q.Get("refresh_token") == "" || q.Get("refresh_token") != f.refresh {
				reply(w, 1, "refresh_token 无效", nil)
				return
			}
		default:
			reply(w, 1, "grant_type 无效", nil)
			return
		}
		f.refresh = "rt-" + strconv.Itoa(f.tokenN+1) + "-abcdefghijklmnop"
		tok := f.newToken()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "refresh_token": f.refresh, "expires_in": 7200, "token_type": "Bearer", "scope": oauthScope})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/dl/") {
		f.download(w, r)
		return
	}
	// 其余接口都要令牌
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	valid := f.tokens[tok]
	inject := f.fail429 > 0
	if inject {
		f.fail429--
	}
	f.mu.Unlock()
	if r.Header.Get("Platform") != "open_platform" {
		reply(w, 1, "缺少 Platform 头", nil)
		return
	}
	if !valid {
		reply(w, 401, "access_token 无效或已过期", nil)
		return
	}
	if inject {
		reply(w, 429, "操作频繁，请稍后再试", nil)
		return
	}
	var body map[string]any
	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
	}
	q := r.URL.Query()
	switch r.URL.Path {
	case "/api/v1/user/info":
		ok(w, map[string]any{"uid": 1800000001, "nickname": "测试用户", "spaceUsed": f.disk.Used(), "spacePermanent": int64(2 << 40), "spaceTemp": 0})
	case "/api/v2/file/list":
		f.list(w, q)
	case "/api/v1/file/detail":
		n, found := f.disk.GetAny(q.Get("fileID"))
		if !found || n.ID == "0" {
			reply(w, 1, "文件不存在", nil)
			return
		}
		ok(w, fileJSON(n, true))
	case "/upload/v1/file/mkdir":
		parent, nm := num(body["parentID"]), fmt.Sprint(body["name"])
		if _, exists := f.disk.Child(parent, nm); exists {
			reply(w, 1, "该目录下已经有同名文件夹,无法进行创建", nil)
			return
		}
		n, err := f.disk.Mkdir(parent, nm)
		if err != nil {
			reply(w, 1, "父级目录不存在", nil)
			return
		}
		id, _ := strconv.ParseInt(n.ID, 10, 64)
		ok(w, map[string]any{"dirID": id})
	case "/api/v1/file/name":
		if r.Method != http.MethodPut {
			reply(w, 1, "method", nil)
			return
		}
		if err := f.disk.Rename(num(body["fileId"]), fmt.Sprint(body["fileName"])); err != nil {
			f.diskErr(w, err)
			return
		}
		ok(w, nil)
	case "/api/v1/file/move":
		for _, id := range nums(body["fileIDs"]) {
			if err := f.disk.Move(id, num(body["toParentFileID"])); err != nil {
				f.diskErr(w, err)
				return
			}
		}
		ok(w, nil)
	case "/api/v1/file/trash":
		for _, id := range nums(body["fileIDs"]) {
			if err := f.disk.Trash(id); err != nil {
				f.diskErr(w, err)
				return
			}
		}
		ok(w, nil)
	case "/api/v1/file/recover":
		var bad []int64
		for _, id := range nums(body["fileIDs"]) {
			if err := f.disk.Restore(id); err != nil {
				n, _ := strconv.ParseInt(id, 10, 64)
				bad = append(bad, n)
			}
		}
		ok(w, map[string]any{"abnormalFileIDs": bad})
	case "/api/v1/file/delete":
		for _, id := range nums(body["fileIDs"]) {
			if err := f.disk.Purge(id); err != nil {
				reply(w, 1, "文件不在回收站中", nil)
				return
			}
		}
		ok(w, nil)
	case "/api/v1/file/copy":
		n, err := f.disk.Copy(num(body["fileId"]), num(body["targetDirId"]))
		if err != nil {
			f.diskErr(w, err)
			return
		}
		_ = n
		ok(w, nil) // 不返回新 ID：驱动应按名字找到新文件
	case "/api/v1/file/async/copy":
		for _, id := range nums(body["fileIDs"]) {
			if _, err := f.disk.Copy(id, num(body["targetDirId"])); err != nil {
				f.diskErr(w, err)
				return
			}
		}
		f.mu.Lock()
		tid := int64(len(f.tasks) + 1)
		f.tasks[tid] = 0
		f.mu.Unlock()
		ok(w, map[string]any{"taskId": tid})
	case "/api/v1/file/async/copy/process":
		tid, _ := strconv.ParseInt(q.Get("taskId"), 10, 64)
		f.mu.Lock()
		n, exists := f.tasks[tid]
		f.tasks[tid] = n + 1
		f.mu.Unlock()
		if !exists {
			reply(w, 1, "任务不存在", nil)
			return
		}
		st := 1
		if n >= 1 {
			st = 2
		}
		ok(w, map[string]any{"status": st})
	case "/api/v1/file/download_info":
		n, found := f.disk.Get(q.Get("fileId"))
		if !found || n.Dir {
			reply(w, 1, "文件不存在", nil)
			return
		}
		ok(w, map[string]any{"downloadUrl": f.srv.URL + "/dl/" + n.ID + "?auth_key=signed"})
	case "/upload/v2/file/create":
		f.create(w, body)
	case "/upload/v2/file/slice":
		f.slice(w, r)
	case "/upload/v2/file/upload_complete":
		f.complete(w, body)
	case "/api/v1/share/create":
		f.mu.Lock()
		id := int64(len(f.shares) + 500)
		sh := fakeShare{id: id, key: "key" + strconv.FormatInt(id, 10), pwd: fmt.Sprint(body["sharePwd"]), name: fmt.Sprint(body["shareName"])}
		if body["sharePwd"] == nil {
			sh.pwd = ""
		}
		f.shares = append(f.shares, sh)
		f.mu.Unlock()
		ok(w, map[string]any{"shareID": id, "shareKey": sh.key})
	case "/api/v1/share/list":
		f.mu.Lock()
		var list []map[string]any
		for _, s := range f.shares {
			list = append(list, map[string]any{"shareId": s.id, "shareKey": s.key, "shareName": s.name, "expiration": "2099-01-01 00:00:00",
				"expired": 0, "sharePwd": s.pwd})
		}
		f.mu.Unlock()
		ok(w, map[string]any{"lastShareId": -1, "shareList": list})
	default:
		http.NotFound(w, r)
	}
}

func (f *fake) diskErr(w http.ResponseWriter, err error) {
	switch err {
	case fakedisk.ErrExists:
		reply(w, 1, "目标目录下已存在同名文件", nil)
	case fakedisk.ErrNotFound:
		reply(w, 1, "文件不存在", nil)
	default:
		reply(w, 1, err.Error(), nil)
	}
}

func (f *fake) list(w http.ResponseWriter, q map[string][]string) {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	limit, _ := strconv.Atoi(get("limit"))
	if limit <= 0 || limit > 100 {
		reply(w, 1, "limit 不能大于 100", nil)
		return
	}
	var items []fakedisk.Node
	if kw := get("searchData"); kw != "" {
		items = f.disk.Search("0", kw)
	} else {
		var err error
		items, err = f.disk.Children(get("parentFileId"))
		if err != nil {
			items = nil // 开放平台对不存在的目录返回空列表
		}
	}
	sort.Slice(items, func(i, j int) bool {
		a, _ := strconv.ParseInt(items[i].ID, 10, 64)
		b, _ := strconv.ParseInt(items[j].ID, 10, 64)
		return a < b
	})
	start := 0
	if last := get("lastFileId"); last != "" {
		for i, n := range items {
			if n.ID == last {
				start = i + 1
			}
		}
	}
	page, next := fakedisk.Paginate(items, start, limit)
	out := []map[string]any{}
	for _, n := range page {
		out = append(out, fileJSON(n, false))
	}
	last := int64(-1)
	if next >= 0 && len(page) > 0 {
		last, _ = strconv.ParseInt(page[len(page)-1].ID, 10, 64)
	}
	ok(w, map[string]any{"lastFileId": last, "fileList": out})
}

func (f *fake) download(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("auth_key") != "signed" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	n, found := f.disk.Get(strings.TrimPrefix(r.URL.Path, "/dl/"))
	if !found || n.Dir {
		http.NotFound(w, r)
		return
	}
	fakedisk.ServeContent(w, r, n)
}

// findByMD5 找内容相同的文件（秒传）。
func (f *fake) findByMD5(etag string, size int64) ([]byte, bool) {
	for _, n := range f.disk.Search("0", "") {
		if n.Dir || n.Size() != size {
			continue
		}
		s := md5.Sum(n.Data)
		if hex.EncodeToString(s[:]) == etag {
			return n.Data, true
		}
	}
	return nil, false
}

func (f *fake) create(w http.ResponseWriter, b map[string]any) {
	parent, nm, etag := num(b["parentFileID"]), fmt.Sprint(b["filename"]), fmt.Sprint(b["etag"])
	size, _ := strconv.ParseInt(num(b["size"]), 10, 64)
	if num(b["duplicate"]) != "1" && num(b["duplicate"]) != "2" {
		reply(w, 1, "duplicate 参数错误", nil)
		return
	}
	if len(etag) != 32 {
		reply(w, 1, "etag 格式错误", nil)
		return
	}
	if p, found := f.disk.Get(parent); !found || !p.Dir {
		reply(w, 1, "父级目录不存在", nil)
		return
	}
	if data, found := f.findByMD5(etag, size); found && size > 0 {
		n, err := f.disk.CreateFile(parent, nm, data, num(b["duplicate"]) == "2")
		if err != nil {
			f.diskErr(w, err)
			return
		}
		id, _ := strconv.ParseInt(n.ID, 10, 64)
		ok(w, map[string]any{"fileID": id, "reuse": true, "preuploadID": "", "sliceSize": 0, "servers": []string{}})
		return
	}
	f.mu.Lock()
	pre := fmt.Sprintf("pre-%d", len(f.uploads)+1)
	f.uploads[pre] = &fakeUpload{parent: parent, name: nm, size: size, etag: etag, slices: map[int][]byte{}}
	f.mu.Unlock()
	ok(w, map[string]any{"fileID": 0, "reuse": false, "preuploadID": pre, "sliceSize": testSliceSize, "servers": []string{f.srv.URL}})
}

func (f *fake) slice(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		reply(w, 1, "表单错误", nil)
		return
	}
	pre := r.FormValue("preuploadID")
	no, _ := strconv.Atoi(r.FormValue("sliceNo"))
	file, _, err := r.FormFile("slice")
	if err != nil {
		reply(w, 1, "缺少分片", nil)
		return
	}
	data, _ := io.ReadAll(file)
	s := md5.Sum(data)
	if hex.EncodeToString(s[:]) != r.FormValue("sliceMD5") {
		reply(w, 1, "分片 MD5 校验失败", nil)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	u := f.uploads[pre]
	if u == nil || no < 1 {
		reply(w, 1, "预上传 ID 无效", nil)
		return
	}
	f.sliceN++
	u.slices[no] = data
	ok(w, nil)
}

func (f *fake) complete(w http.ResponseWriter, b map[string]any) {
	pre := fmt.Sprint(b["preuploadID"])
	f.mu.Lock()
	u := f.uploads[pre]
	f.completes[pre]++
	nCalls := f.completes[pre]
	f.mu.Unlock()
	if u == nil {
		reply(w, 1, "预上传 ID 无效", nil)
		return
	}
	if nCalls == 1 && u.size > 0 {
		ok(w, map[string]any{"completed": false, "fileID": 0}) // 第一次查询还在校验
		return
	}
	var data []byte
	for i := 1; i <= len(u.slices); i++ {
		data = append(data, u.slices[i]...)
	}
	s := md5.Sum(data)
	if int64(len(data)) != u.size || hex.EncodeToString(s[:]) != u.etag {
		reply(w, 1, "文件校验失败", nil)
		return
	}
	n, err := f.disk.CreateFile(u.parent, u.name, data, false)
	if err != nil {
		f.diskErr(w, err)
		return
	}
	f.mu.Lock()
	delete(f.uploads, pre)
	f.mu.Unlock()
	id, _ := strconv.ParseInt(n.ID, 10, 64)
	ok(w, map[string]any{"completed": true, "fileID": id})
}
