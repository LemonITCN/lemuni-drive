package baidu

// 百度网盘接口的内存模拟（httptest）。按真实接口语义实现：分页列表、按路径 / fs_id 查询、预上传 + 分片 + 合并、
// 秒传、filemanager（批量失败 errno 12 + info）、回收站、分享、dlink 302 跳转与区间下载、开放平台授权、扫码登录。
// 响应里不含任何真实账号信息。

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	mockBDUSS    = "mock-bduss-0123456789"
	mockBdstoken = "mockbdstoken"
	mockAppKey   = "mock-app-key"
	mockSecret   = "mock-secret-key"
)

type mockNode struct {
	id    int64
	path  string
	isDir bool
	data  []byte
	mtime int64
}

type mockUpload struct {
	path   string
	size   int64
	blocks []string
	parts  map[int][]byte
}

type mockShare struct {
	id    int64
	fids  []int64
	path  string
	pwd   string
	ctime int64
}

type mockServer struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	nodes    map[string]*mockNode
	nextID   int64
	uploads  map[string]*mockUpload
	upSeq    int // 上传 ID 单调递增（不能用 len(uploads)：完成的上传会被删掉，并发时会发出重复 ID）
	recycle  map[int64][]*mockNode
	shares   map[int64]*mockShare
	access   string
	refresh  string
	calls    map[string]int
	rateFail map[string]int // 操作 → 还要返回几次 31034
	devState []string       // 设备码授权依次返回的状态
	qrScript []string       // 扫码长轮询依次返回的状态
	pubShare *mockShares    // 别人的分享（share_mock_test.go）
}

func newMockServer(t *testing.T) *mockServer {
	m := &mockServer{t: t, nodes: map[string]*mockNode{}, nextID: 1000, uploads: map[string]*mockUpload{},
		recycle: map[int64][]*mockNode{}, shares: map[int64]*mockShare{}, access: "access-1", refresh: "refresh-1",
		calls: map[string]int{}, rateFail: map[string]int{}, pubShare: newMockShares()}
	m.nodes["/"] = &mockNode{id: 1, path: "/", isDir: true}
	// 已用掉的 refresh_token 记录是进程级的；每个模拟服务端都从 refresh-1 开始，
	// 不清掉的话上一个用例（或 -count>1 的上一轮）换来的令牌会被沿用到新的服务端上
	rotateMu.Lock()
	rotated = map[string]*token{}
	rotateMu.Unlock()
	m.srv = httptest.NewServer(http.HandlerFunc(m.serve))
	t.Cleanup(m.srv.Close)
	old := defaultEndpoints
	defaultEndpoints = endpoints{Pan: m.srv.URL, PCS: m.srv.URL, OAuth: m.srv.URL, Passport: m.srv.URL}
	t.Cleanup(func() { defaultEndpoints = old })
	return m
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func errno(w http.ResponseWriter, code int) { writeJSON(w, map[string]any{"errno": code}) }

func (m *mockServer) fileJSON(n *mockNode, dlink bool) map[string]any {
	isdir := 0
	if n.isDir {
		isdir = 1
	}
	o := map[string]any{"fs_id": n.id, "path": n.path, "server_filename": path.Base(n.path), "size": len(n.data),
		"isdir": isdir, "server_mtime": n.mtime, "category": 6}
	if !n.isDir {
		sum := md5.Sum(n.data)
		o["md5"] = hex.EncodeToString(sum[:])
		if dlink {
			o["dlink"] = fmt.Sprintf("%s/file/%d?sign=mock", m.srv.URL, n.id)
		}
	} else {
		o["size"] = 0
	}
	return o
}

func (m *mockServer) children(dir string) []*mockNode {
	var out []*mockNode
	for p, n := range m.nodes {
		if p != "/" && path.Dir(p) == dir {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out
}

func (m *mockServer) subtree(p string) []*mockNode {
	var out []*mockNode
	for k, n := range m.nodes {
		if k == p || strings.HasPrefix(k, p+"/") {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out
}

func (m *mockServer) byID(id int64) *mockNode {
	for _, n := range m.nodes {
		if n.id == id {
			return n
		}
	}
	return nil
}

// mkdirAll 建目录（含上级）。上级是文件时返回 false。
func (m *mockServer) mkdirAll(p string) bool {
	if p == "/" {
		return true
	}
	if n, ok := m.nodes[p]; ok {
		return n.isDir
	}
	if !m.mkdirAll(path.Dir(p)) {
		return false
	}
	m.nextID++
	m.nodes[p] = &mockNode{id: m.nextID, path: p, isDir: true, mtime: time.Now().Unix()}
	return true
}

// auth 校验凭据。返回是否是网页模式；校验失败时已经写好响应。
func (m *mockServer) auth(w http.ResponseWriter, r *http.Request, needBdstoken bool) (web, ok bool) {
	q := r.URL.Query()
	if q.Has("access_token") {
		if q.Get("access_token") != m.access {
			if strings.HasPrefix(r.URL.Path, "/rest/2.0/pcs/") {
				writeJSON(w, map[string]any{"error_code": 111, "error_msg": "Access token expired"})
			} else {
				errno(w, -6)
			}
			return false, false
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/quota" {
			m.t.Errorf("开放平台模式调用了网页接口 %s", r.URL.Path)
		}
		return false, true
	}
	c, err := r.Cookie("BDUSS")
	if err != nil || c.Value != mockBDUSS {
		errno(w, -6)
		return true, false
	}
	if q.Get("app_id") != webAppID || q.Get("web") != "1" {
		m.t.Errorf("网页模式缺少公共参数：%s", r.URL.Path)
	}
	if strings.HasPrefix(r.URL.Path, "/rest/2.0/xpan/") {
		m.t.Errorf("网页模式调用了开放平台接口 %s", r.URL.Path)
	}
	if needBdstoken && q.Get("bdstoken") != mockBdstoken {
		errno(w, -6)
		return true, false
	}
	return true, true
}

func (m *mockServer) op(r *http.Request) string {
	if mm := r.URL.Query().Get("method"); mm != "" && r.URL.Path != "/rest/2.0/pcs/superfile2" {
		return mm
	}
	return path.Base(r.URL.Path)
}

func (m *mockServer) serve(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	m.mu.Lock()
	defer m.mu.Unlock()
	op := m.op(r)
	m.calls[op]++
	switch {
	case strings.HasPrefix(r.URL.Path, "/oauth/"):
		m.serveOAuth(w, r)
		return
	case strings.HasPrefix(r.URL.Path, "/v2/api/"), strings.HasPrefix(r.URL.Path, "/channel/"), strings.HasPrefix(r.URL.Path, "/v3/"):
		m.servePassport(w, r)
		return
	case strings.HasPrefix(r.URL.Path, "/file/"), strings.HasPrefix(r.URL.Path, "/blob/"):
		m.serveDownload(w, r)
		return
	case shareMockPaths[r.URL.Path]:
		m.serveShare(w, r)
		return
	}
	needTok := r.Method == http.MethodPost && !strings.HasPrefix(r.URL.Path, "/rest/")
	if _, ok := m.auth(w, r, needTok); !ok {
		return
	}
	if m.rateFail[op] > 0 {
		m.rateFail[op]--
		if strings.HasPrefix(r.URL.Path, "/rest/2.0/pcs/") {
			writeJSON(w, map[string]any{"error_code": 31034, "error_msg": "hit api limit"})
		} else {
			errno(w, 31034)
		}
		return
	}
	switch op {
	case "gettemplatevariable":
		writeJSON(w, map[string]any{"errno": 0, "result": map[string]any{"bdstoken": mockBdstoken, "uk": 42, "username": "tester"}})
	case "list":
		m.list(w, r)
	case "filemetas":
		m.filemetas(w, r)
	case "precreate":
		m.precreate(w, r)
	case "locateupload":
		writeJSON(w, map[string]any{"error_code": 0, "servers": []map[string]string{{"server": "https://evil.example.com"}, {"server": m.srv.URL}}})
	case "superfile2":
		m.superfile2(w, r)
	case "create":
		m.create(w, r)
	case "filemanager":
		m.filemanager(w, r)
	case "search":
		m.search(w, r)
	case "uinfo":
		writeJSON(w, map[string]any{"errno": 0, "baidu_name": "tester", "netdisk_name": "Tester", "uk": 42})
	case "quota":
		var used int
		for _, n := range m.nodes {
			used += len(n.data)
		}
		writeJSON(w, map[string]any{"errno": 0, "total": 1 << 40, "used": used, "free": 0})
	case "restore", "delete":
		m.recycleOp(w, r, op)
	case "set", "record", "cancel":
		m.share(w, r, op)
	default:
		http.Error(w, "unknown", http.StatusNotFound)
	}
}

func (m *mockServer) list(w http.ResponseWriter, r *http.Request) {
	q := r.Form
	dir := q.Get("dir")
	n, ok := m.nodes[dir]
	if !ok || !n.isDir {
		errno(w, -9)
		return
	}
	var start, limit int
	if q.Has("page") {
		page, _ := strconv.Atoi(q.Get("page"))
		limit, _ = strconv.Atoi(q.Get("num"))
		start = (page - 1) * limit
	} else {
		start, _ = strconv.Atoi(q.Get("start"))
		limit, _ = strconv.Atoi(q.Get("limit"))
	}
	if limit <= 0 || limit > 1000 {
		errno(w, 2)
		return
	}
	ch := m.children(dir)
	list := []map[string]any{}
	for i := start; i < len(ch) && i < start+limit; i++ {
		list = append(list, m.fileJSON(ch[i], false))
	}
	writeJSON(w, map[string]any{"errno": 0, "list": list})
}

func (m *mockServer) filemetas(w http.ResponseWriter, r *http.Request) {
	q := r.Form
	dl := q.Get("dlink") == "1"
	if q.Has("target") { // 网页：按路径
		var targets []string
		_ = json.Unmarshal([]byte(q.Get("target")), &targets)
		var info []map[string]any
		bad := false
		for _, p := range targets {
			if n, ok := m.nodes[p]; ok {
				info = append(info, m.fileJSON(n, dl))
			} else {
				bad = true
				info = append(info, map[string]any{"errno": -9, "path": p})
			}
		}
		if bad {
			writeJSON(w, map[string]any{"errno": 12, "info": info})
			return
		}
		writeJSON(w, map[string]any{"errno": 0, "info": info})
		return
	}
	var ids []int64
	_ = json.Unmarshal([]byte(q.Get("fsids")), &ids)
	list := []map[string]any{}
	for _, id := range ids {
		if n := m.byID(id); n != nil {
			list = append(list, m.fileJSON(n, dl))
		}
	}
	writeJSON(w, map[string]any{"errno": 0, "list": list})
}

// place 把内容写到 p（遵守 rtype），返回错误码。
func (m *mockServer) place(p string, data []byte, rtype string) (*mockNode, int) {
	if old, ok := m.nodes[p]; ok {
		if old.isDir || rtype != "3" {
			return nil, -8
		}
	}
	if !m.mkdirAll(path.Dir(p)) {
		return nil, -7
	}
	m.nextID++
	n := &mockNode{id: m.nextID, path: p, data: data, mtime: time.Now().Unix()}
	m.nodes[p] = n
	return n, 0
}

func (m *mockServer) precreate(w http.ResponseWriter, r *http.Request) {
	f := r.PostForm
	p := f.Get("path")
	size, _ := strconv.ParseInt(f.Get("size"), 10, 64)
	var blocks []string
	if err := json.Unmarshal([]byte(f.Get("block_list")), &blocks); err != nil || len(blocks) == 0 {
		errno(w, 2)
		return
	}
	if size <= 0 {
		errno(w, 2)
		return
	}
	// 秒传：云端已有相同 MD5 与大小的内容。
	if want := f.Get("content-md5"); want != "" {
		for _, n := range m.nodes {
			sum := md5.Sum(n.data)
			if !n.isDir && int64(len(n.data)) == size && hex.EncodeToString(sum[:]) == want {
				nn, code := m.place(p, append([]byte(nil), n.data...), f.Get("rtype"))
				if code != 0 {
					errno(w, code)
					return
				}
				writeJSON(w, map[string]any{"errno": 0, "return_type": 2, "info": m.fileJSON(nn, false)})
				return
			}
		}
	}
	m.upSeq++
	id := fmt.Sprintf("N1-%d", m.upSeq)
	m.uploads[id] = &mockUpload{path: p, size: size, blocks: blocks, parts: map[int][]byte{}}
	need := make([]int, len(blocks))
	for i := range need {
		need[i] = i
	}
	writeJSON(w, map[string]any{"errno": 0, "return_type": 1, "uploadid": id, "block_list": need})
}

func (m *mockServer) superfile2(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	up, ok := m.uploads[q.Get("uploadid")]
	if !ok || up.path != q.Get("path") || q.Get("type") != "tmpfile" {
		writeJSON(w, map[string]any{"error_code": 31355, "error_msg": "upload id invalid"})
		return
	}
	seq, err := strconv.Atoi(q.Get("partseq"))
	if err != nil || seq < 0 || seq >= len(up.blocks) {
		writeJSON(w, map[string]any{"error_code": 31363, "error_msg": "bad partseq"})
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, map[string]any{"error_code": 31023, "error_msg": "no file"})
		return
	}
	data, _ := io.ReadAll(file)
	bs := blockSizeFor(up.size)
	if int64(len(data)) > bs || (seq < len(up.blocks)-1 && int64(len(data)) != bs) {
		writeJSON(w, map[string]any{"error_code": 31299, "error_msg": "bad part size"})
		return
	}
	up.parts[seq] = data
	sum := md5.Sum(data)
	writeJSON(w, map[string]any{"md5": hex.EncodeToString(sum[:]), "uploadid": q.Get("uploadid"), "partseq": seq})
}

func (m *mockServer) create(w http.ResponseWriter, r *http.Request) {
	f := r.PostForm
	p := f.Get("path")
	if f.Get("isdir") == "1" {
		if _, ok := m.nodes[p]; ok {
			errno(w, -8)
			return
		}
		if !m.mkdirAll(p) {
			errno(w, -7)
			return
		}
		writeJSON(w, map[string]any{"errno": 0, "fs_id": m.nodes[p].id, "path": p, "isdir": 1, "mtime": time.Now().Unix()})
		return
	}
	up, ok := m.uploads[f.Get("uploadid")]
	if !ok || up.path != p {
		errno(w, 31355)
		return
	}
	var blocks []string
	_ = json.Unmarshal([]byte(f.Get("block_list")), &blocks)
	var data []byte
	for i, b := range blocks {
		part, ok := up.parts[i]
		sum := md5.Sum(part)
		if !ok || hex.EncodeToString(sum[:]) != b {
			errno(w, 31363)
			return
		}
		data = append(data, part...)
	}
	if size, _ := strconv.ParseInt(f.Get("size"), 10, 64); size != int64(len(data)) {
		errno(w, 31363)
		return
	}
	n, code := m.place(p, data, f.Get("rtype"))
	if code != 0 {
		errno(w, code)
		return
	}
	delete(m.uploads, f.Get("uploadid"))
	writeJSON(w, map[string]any{"errno": 0, "fs_id": n.id, "path": p, "size": len(data), "isdir": 0, "mtime": n.mtime})
}

func (m *mockServer) removeTree(p string) []*mockNode {
	nodes := m.subtree(p)
	for _, n := range nodes {
		delete(m.nodes, n.path)
	}
	return nodes
}

func (m *mockServer) filemanager(w http.ResponseWriter, r *http.Request) {
	opera := r.URL.Query().Get("opera")
	raw := r.PostForm.Get("filelist")
	type item struct {
		Path, Dest, Newname, Ondup string
	}
	var items []item
	if opera == "delete" {
		var ps []string
		if err := json.Unmarshal([]byte(raw), &ps); err != nil {
			errno(w, 2)
			return
		}
		for _, p := range ps {
			items = append(items, item{Path: p})
		}
	} else if err := json.Unmarshal([]byte(raw), &items); err != nil {
		errno(w, 2)
		return
	}
	var info []map[string]any
	failed := false
	for _, it := range items {
		code := m.manageOne(opera, it.Path, it.Dest, it.Newname, it.Ondup)
		if code != 0 {
			failed = true
		}
		info = append(info, map[string]any{"errno": code, "path": it.Path})
	}
	if failed {
		writeJSON(w, map[string]any{"errno": 12, "info": info, "taskid": 0})
		return
	}
	writeJSON(w, map[string]any{"errno": 0, "info": info, "taskid": 0})
}

func (m *mockServer) manageOne(opera, src, dest, newname, ondup string) int {
	n, ok := m.nodes[src]
	if !ok || src == "/" {
		return -9
	}
	switch opera {
	case "delete":
		m.recycle[n.id] = m.removeTree(src)
		return 0
	case "rename":
		dest = path.Dir(src)
	}
	if strings.Contains(newname, "/") || newname == "" {
		return -7
	}
	d, ok := m.nodes[dest]
	if !ok || !d.isDir {
		return -9
	}
	dst := path.Join(dest, newname)
	if dst == src || strings.HasPrefix(dst, src+"/") {
		return -7
	}
	if old, ok := m.nodes[dst]; ok {
		if ondup != "overwrite" || old.isDir {
			return -8
		}
		m.removeTree(dst)
	}
	for _, c := range m.subtree(src) {
		np := dst + strings.TrimPrefix(c.path, src)
		if opera == "copy" {
			m.nextID++
			m.nodes[np] = &mockNode{id: m.nextID, path: np, isDir: c.isDir, data: append([]byte(nil), c.data...), mtime: c.mtime}
		} else {
			delete(m.nodes, c.path)
			c.path = np
			m.nodes[np] = c
		}
	}
	return 0
}

func (m *mockServer) search(w http.ResponseWriter, r *http.Request) {
	q := r.Form
	key, dir := strings.ToLower(q.Get("key")), q.Get("dir")
	page, _ := strconv.Atoi(q.Get("page"))
	num, _ := strconv.Atoi(q.Get("num"))
	var hits []*mockNode
	for _, n := range m.subtree(dir) {
		if n.path == dir || !strings.Contains(strings.ToLower(path.Base(n.path)), key) {
			continue
		}
		if q.Get("recursion") != "1" && path.Dir(n.path) != dir {
			continue
		}
		hits = append(hits, n)
	}
	list := []map[string]any{}
	start := (page - 1) * num
	for i := start; i < len(hits) && i < start+num; i++ {
		list = append(list, m.fileJSON(hits[i], false))
	}
	more := 0
	if start+num < len(hits) {
		more = 1
	}
	writeJSON(w, map[string]any{"errno": 0, "list": list, "has_more": more})
}

func (m *mockServer) recycleOp(w http.ResponseWriter, r *http.Request, op string) {
	if !strings.HasPrefix(r.URL.Path, "/api/recycle/") {
		http.Error(w, "unknown", http.StatusNotFound)
		return
	}
	var ids []int64
	_ = json.Unmarshal([]byte(r.PostForm.Get("fidlist")), &ids)
	for _, id := range ids {
		nodes, ok := m.recycle[id]
		if !ok {
			errno(w, -9)
			return
		}
		if op == "restore" {
			if _, exist := m.nodes[nodes[0].path]; exist {
				errno(w, -8)
				return
			}
			m.mkdirAll(path.Dir(nodes[0].path))
			for _, n := range nodes {
				m.nodes[n.path] = n
			}
		}
		delete(m.recycle, id)
	}
	errno(w, 0)
}

func (m *mockServer) share(w http.ResponseWriter, r *http.Request, op string) {
	switch op {
	case "set":
		var fids []int64
		_ = json.Unmarshal([]byte(r.PostForm.Get("fid_list")), &fids)
		pwd := r.PostForm.Get("pwd")
		if len(pwd) != 4 || len(fids) == 0 {
			errno(w, 2)
			return
		}
		n := m.byID(fids[0])
		if n == nil {
			errno(w, -9)
			return
		}
		m.nextID++
		m.shares[m.nextID] = &mockShare{id: m.nextID, fids: fids, path: n.path, pwd: pwd, ctime: time.Now().Unix()}
		writeJSON(w, map[string]any{"errno": 0, "shareid": m.nextID, "link": fmt.Sprintf("https://pan.baidu.com/s/1mock%d", m.nextID)})
	case "record":
		list := []map[string]any{}
		for _, s := range m.shares {
			list = append(list, map[string]any{"shareId": s.id, "fsIds": s.fids, "typicalPath": s.path,
				"shortlink": fmt.Sprintf("https://pan.baidu.com/s/1mock%d", s.id), "ctime": s.ctime, "expiredTime": 0})
		}
		writeJSON(w, map[string]any{"errno": 0, "list": list})
	case "cancel":
		var ids []int64
		_ = json.Unmarshal([]byte(r.PostForm.Get("shareid_list")), &ids)
		for _, id := range ids {
			if _, ok := m.shares[id]; !ok {
				errno(w, -9)
				return
			}
			delete(m.shares, id)
		}
		errno(w, 0)
	}
}

func (m *mockServer) serveDownload(w http.ResponseWriter, r *http.Request) {
	ua := r.Header.Get("User-Agent")
	if ua != webDownloadUserAgent && ua != openAPIUserAgent {
		writeJSON(w, map[string]any{"error_code": 31326, "error_msg": "anti hotlinking"})
		return
	}
	idStr := path.Base(r.URL.Path)
	id, _ := strconv.ParseInt(idStr, 10, 64)
	n := m.byID(id)
	if n == nil || n.isDir {
		w.WriteHeader(http.StatusNotFound)
		writeJSON(w, map[string]any{"error_code": 31066, "error_msg": "file does not exist"})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/file/") {
		q := r.URL.Query()
		if q.Has("access_token") {
			if q.Get("access_token") != m.access {
				w.WriteHeader(http.StatusForbidden)
				writeJSON(w, map[string]any{"error_code": 111, "error_msg": "Access token expired"})
				return
			}
		} else if c, err := r.Cookie("BDUSS"); err != nil || c.Value != mockBDUSS {
			w.WriteHeader(http.StatusForbidden)
			errno(w, -6)
			return
		}
		http.Redirect(w, r, fmt.Sprintf("%s/blob/%d?sig=signed", m.srv.URL, id), http.StatusFound)
		return
	}
	http.ServeContent(w, r, "", time.Unix(n.mtime, 0), bytes.NewReader(n.data))
}

func (m *mockServer) serveOAuth(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != mockAppKey {
		writeJSON(w, map[string]any{"error": "invalid_client"})
		return
	}
	switch r.URL.Path {
	case "/oauth/2.0/device/code":
		writeJSON(w, map[string]any{"device_code": "dev-1", "user_code": "ABCD1234", "verification_url": "https://openapi.baidu.com/device",
			"qrcode_url": m.srv.URL + "/v2/api/qrcode?device=1", "expires_in": 300, "interval": 5})
	case "/oauth/2.0/token":
		if q.Get("client_secret") != mockSecret {
			writeJSON(w, map[string]any{"error": "invalid_client"})
			return
		}
		switch q.Get("grant_type") {
		case "device_token":
			st := "ok"
			if len(m.devState) > 0 {
				st, m.devState = m.devState[0], m.devState[1:]
			}
			if st != "ok" {
				writeJSON(w, map[string]any{"error": st})
				return
			}
			m.access, m.refresh = "access-dev", "refresh-dev"
		case "refresh_token":
			if q.Get("refresh_token") != m.refresh {
				writeJSON(w, map[string]any{"error": "invalid_grant", "error_description": "refresh token has been used"})
				return
			}
			n := strings.TrimPrefix(m.refresh, "refresh-")
			k, _ := strconv.Atoi(n)
			m.access, m.refresh = fmt.Sprintf("access-%d", k+1), fmt.Sprintf("refresh-%d", k+1)
		default:
			writeJSON(w, map[string]any{"error": "unsupported_grant_type"})
			return
		}
		writeJSON(w, map[string]any{"access_token": m.access, "refresh_token": m.refresh, "expires_in": 2592000, "scope": "basic netdisk"})
	}
}

func (m *mockServer) servePassport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch r.URL.Path {
	case "/v2/api/getqrcode":
		writeJSON(w, map[string]any{"errno": 0, "sign": "sign-1", "imgurl": m.srv.URL + "/v2/api/qrcode?sign=sign-1&lp=pc"})
	case "/v2/api/qrcode":
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("\x89PNG\r\n\x1a\nmock"))
	case "/channel/unicast":
		if q.Get("channel_id") != "sign-1" {
			fmt.Fprint(w, `cb({"errno":2,"channel_id":""})`)
			return
		}
		st := "wait"
		if len(m.qrScript) > 0 {
			st, m.qrScript = m.qrScript[0], m.qrScript[1:]
		}
		switch st {
		case "wait":
			fmt.Fprint(w, `cb({"errno":1})`)
		case "scanned":
			fmt.Fprint(w, `cb({"errno":0,"channel_id":"sign-1","channel_v":"{\"status\":1}"})`)
		case "cancel":
			fmt.Fprint(w, `cb({"errno":0,"channel_id":"sign-1","channel_v":"{\"status\":2}"})`)
		case "confirm":
			fmt.Fprint(w, `cb({"errno":0,"channel_id":"sign-1","channel_v":"{\"v\":\"tmp-v-1\"}"})`)
		case "expired":
			fmt.Fprint(w, `cb({"errno":2})`)
		}
	case "/v3/login/main/qrbdusslogin":
		// 用户名故意为空：2026-12-04 用户实测部分账号扫码登录接口不给用户名，账号名要从 gettemplatevariable 取。
		if q.Get("bduss") != "tmp-v-1" {
			fmt.Fprint(w, `{'code':'400001','msg':'fail'}`)
			return
		}
		fmt.Fprint(w, `{'code':'110000','msg':'',
 'data':{'session':{'bduss':'`+mockBDUSS+`','ptoken':'pt-1','stoken':'st-passport','stokenList':'[&quot;tb#st-tb&quot;,&quot;netdisk#st-netdisk&quot;]'},
 'user':{'username':'','displayName':''},'u':'https:\/\/pan.baidu.com\/disk\/home?a=1\&b=2'}}`)
	default:
		http.NotFound(w, r)
	}
}

// count 返回某个操作被调用的次数。
func (m *mockServer) count(op string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[op]
}

func (m *mockServer) setRateFail(op string, n int) {
	m.mu.Lock()
	m.rateFail[op] = n
	m.mu.Unlock()
}

func (m *mockServer) exists(p string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.nodes[p]
	return ok
}

var _ = url.Values{}
