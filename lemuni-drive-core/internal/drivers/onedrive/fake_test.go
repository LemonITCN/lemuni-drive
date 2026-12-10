package onedrive

import (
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
)

// fakeGraph 按 Microsoft Graph 文档的接口语义实现的最小 OneDrive（只用于测试，数据都在内存里）：
// 路径寻址 root:/a/b:、items/{id}、children 分页（@odata.nextLink）、简单上传与上传会话（Content-Range，
// 非最后一片必须是 320 KiB 的整数倍）、新建文件夹、PATCH 移动改名、异步复制（Location 进度地址）、
// 删除进回收站 / permanentDelete / restore、createLink / permissions、search、预授权下载地址（区间）、令牌刷新。
type fakeGraph struct {
	mu        sync.Mutex
	nodes     map[string]*gnode
	nextID    int
	token     string
	refresh   string
	refreshes int
	driveType string
	noPermDel bool
	sessions  map[string]*gsession
	perms     map[string]string // 权限 ID → 条目 ID
	monitors  map[string]int    // 复制进度：剩余 inProgress 次数
	badAuth   int
	srv       *httptest.Server
	// noCustomThumb 让自定义缩略图规格报 400（模拟不支持的驱动器）
	noCustomThumb bool
	thumbQueries  []string
}

type gnode struct {
	id, name, parent string
	dir              bool
	data             []byte
	mtime            time.Time
	deleted          bool
}

type gsession struct {
	parent, name, conflict string
	size                   int64
	data                   []byte
}

const rootID = "ROOT!1"

func newFakeGraph(t *testing.T) *fakeGraph {
	f := &fakeGraph{nodes: map[string]*gnode{rootID: {id: rootID, dir: true, mtime: time.Now()}}, token: "at-0", refresh: "rt-0",
		driveType: "personal", sessions: map[string]*gsession{}, perms: map[string]string{}, monitors: map[string]int{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func gerr(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error":{"code":%q,"message":"%s\r\nrequest-id: x"}}`, code, code)
}

func jsonOut(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeGraph) newID() string {
	f.nextID++
	return fmt.Sprintf("ITEM!%d", f.nextID)
}

// child 找父目录下未删除的同名条目（不区分大小写）。
func (f *fakeGraph) child(parent, name string) *gnode {
	for _, n := range f.nodes {
		if n.parent == parent && !n.deleted && strings.EqualFold(n.name, name) && n.id != rootID {
			return n
		}
	}
	return nil
}

func (f *fakeGraph) alive(n *gnode) bool {
	for n != nil {
		if n.deleted {
			return false
		}
		if n.id == rootID {
			return true
		}
		n = f.nodes[n.parent]
	}
	return false
}

func (f *fakeGraph) resolve(p string) *gnode {
	n := f.nodes[rootID]
	for _, seg := range strings.Split(strings.Trim(p, "/"), "/") {
		if seg == "" {
			continue
		}
		if n = f.child(n.id, seg); n == nil {
			return nil
		}
	}
	return n
}

func (f *fakeGraph) pathOf(n *gnode) string {
	var segs []string
	for n.id != rootID {
		segs = append([]string{n.name}, segs...)
		n = f.nodes[n.parent]
	}
	return "/" + strings.Join(segs, "/")
}

func (f *fakeGraph) itemJSON(n *gnode) map[string]any {
	m := map[string]any{"id": n.id, "name": n.name, "lastModifiedDateTime": n.mtime.UTC().Format(time.RFC3339)}
	if n.id == rootID {
		m["name"] = "root"
		m["folder"] = map[string]any{"childCount": 0}
		m["parentReference"] = map[string]any{"driveId": "drv"}
		return m
	}
	parent := f.nodes[n.parent]
	pp := "/drive/root:"
	if parent.id != rootID {
		pp += f.pathOf(parent)
	}
	m["parentReference"] = map[string]any{"driveId": "drv", "id": parent.id, "path": pp}
	if n.dir {
		m["folder"] = map[string]any{"childCount": 0}
		m["size"] = 0
	} else {
		m["size"] = len(n.data)
		m["file"] = map[string]any{"mimeType": "application/octet-stream"}
		m["@microsoft.graph.downloadUrl"] = f.srv.URL + "/download/" + n.id
	}
	return m
}

func (f *fakeGraph) children(id string) []*gnode {
	var out []*gnode
	for _, n := range f.nodes {
		if n.parent == id && !n.deleted && n.id != rootID {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func (f *fakeGraph) removeTree(id string) {
	for _, c := range f.nodes {
		if c.parent == id && c.id != rootID {
			f.removeTree(c.id)
		}
	}
	delete(f.nodes, id)
}

func (f *fakeGraph) copyTree(src *gnode, parent, name string) {
	n := &gnode{id: f.newID(), name: name, parent: parent, dir: src.dir, data: append([]byte(nil), src.data...), mtime: time.Now()}
	f.nodes[n.id] = n
	for _, c := range f.children(src.id) {
		f.copyTree(c, n.id, c.name)
	}
}

func (f *fakeGraph) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	switch {
	case strings.HasSuffix(p, "/oauth2/v2.0/token"):
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != f.refresh || r.Form.Get("client_id") != "cid" {
			jsonOut(w, 400, map[string]any{"error": "invalid_grant", "error_description": "bad"})
			return
		}
		f.refreshes++
		f.refresh = fmt.Sprintf("rt-%d", f.refreshes)
		f.token = fmt.Sprintf("at-%d", f.refreshes)
		jsonOut(w, 200, map[string]any{"access_token": f.token, "refresh_token": f.refresh, "expires_in": 3600})
		return
	case strings.HasPrefix(p, "/download/"):
		if r.Header.Get("Authorization") != "" {
			gerr(w, 400, "authorizationNotAllowed") // 预授权地址不能带令牌
			return
		}
		n := f.nodes[strings.TrimPrefix(p, "/download/")]
		if n == nil || n.dir {
			gerr(w, 404, "itemNotFound")
			return
		}
		f.serveRange(w, r, n.data)
		return
	case strings.HasPrefix(p, "/upload/"):
		f.upload(w, r, strings.TrimPrefix(p, "/upload/"))
		return
	case strings.HasPrefix(p, "/monitor/"):
		k := strings.TrimPrefix(p, "/monitor/")
		if f.monitors[k] > 0 {
			f.monitors[k]--
			jsonOut(w, 202, map[string]any{"status": "inProgress"})
			return
		}
		jsonOut(w, 200, map[string]any{"status": "completed", "resourceId": "x"})
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		f.badAuth++
		gerr(w, 401, "InvalidAuthenticationToken")
		return
	}
	switch {
	case p == "/v1.0/me":
		jsonOut(w, 200, map[string]any{"userPrincipalName": "tester@example.com"})
		return
	case p == "/v1.0/me/drive":
		used := 0
		for _, n := range f.nodes {
			used += len(n.data)
		}
		jsonOut(w, 200, map[string]any{"id": "drv", "driveType": f.driveType,
			"quota": map[string]any{"total": 1 << 40, "used": used, "remaining": 1<<40 - used, "deleted": 0}})
		return
	}
	rest, ok := strings.CutPrefix(p, "/v1.0/me/drive")
	if !ok {
		gerr(w, 400, "invalidRequest")
		return
	}
	var n *gnode
	var action string
	switch {
	case rest == "/root" || strings.HasPrefix(rest, "/root/"):
		n, action = f.nodes[rootID], strings.TrimPrefix(strings.TrimPrefix(rest, "/root"), "/")
	case strings.HasPrefix(rest, "/root:"):
		pth, after, _ := strings.Cut(strings.TrimPrefix(rest, "/root:"), ":")
		action = strings.TrimPrefix(after, "/")
		n = f.resolve(pth)
		if n == nil {
			// 上传与新建会话的目标还不存在：按父目录处理
			if action == "content" || action == "createUploadSession" {
				parent := f.resolve(pth[:strings.LastIndex(pth, "/")])
				if parent == nil || !parent.dir {
					gerr(w, 404, "itemNotFound")
					return
				}
				name := pth[strings.LastIndex(pth, "/")+1:]
				if action == "content" {
					f.simpleUpload(w, r, parent, name)
				} else {
					f.createSession(w, r, parent, name)
				}
				return
			}
			gerr(w, 404, "itemNotFound")
			return
		}
	case strings.HasPrefix(rest, "/items/"):
		id, after, _ := strings.Cut(strings.TrimPrefix(rest, "/items/"), "/")
		action = after
		n = f.nodes[id]
		if n == nil {
			gerr(w, 404, "itemNotFound")
			return
		}
		if n.deleted && action != "restore" && action != "permanentDelete" {
			gerr(w, 404, "itemNotFound")
			return
		}
		if !n.deleted && !f.alive(n) {
			gerr(w, 404, "itemNotFound")
			return
		}
	default:
		gerr(w, 400, "invalidRequest")
		return
	}
	f.item(w, r, n, action)
}

func (f *fakeGraph) serveRange(w http.ResponseWriter, r *http.Request, d []byte) {
	rg := r.Header.Get("Range")
	if rg == "" {
		w.Header().Set("Content-Length", strconv.Itoa(len(d)))
		w.Write(d)
		return
	}
	a, b, _ := strings.Cut(strings.TrimPrefix(rg, "bytes="), "-")
	start, _ := strconv.Atoi(a)
	end := len(d) - 1
	if b != "" {
		end, _ = strconv.Atoi(b)
	}
	if start >= len(d) {
		gerr(w, 416, "invalidRange")
		return
	}
	end = min(end, len(d)-1)
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(d)))
	w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
	w.WriteHeader(206)
	w.Write(d[start : end+1])
}

func (f *fakeGraph) simpleUpload(w http.ResponseWriter, r *http.Request, parent *gnode, name string) {
	data, _ := io.ReadAll(r.Body)
	if int64(len(data)) > smallMax {
		gerr(w, 413, "requestTooLarge")
		return
	}
	if ex := f.child(parent.id, name); ex != nil {
		if r.URL.Query().Get("@microsoft.graph.conflictBehavior") != "replace" || ex.dir {
			gerr(w, 409, "nameAlreadyExists")
			return
		}
		ex.data, ex.mtime = data, time.Now()
		jsonOut(w, 200, f.itemJSON(ex))
		return
	}
	n := &gnode{id: f.newID(), name: name, parent: parent.id, data: data, mtime: time.Now()}
	f.nodes[n.id] = n
	jsonOut(w, 201, f.itemJSON(n))
}

func (f *fakeGraph) createSession(w http.ResponseWriter, r *http.Request, parent *gnode, name string) {
	var body struct {
		Item map[string]string `json:"item"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	conflict := body.Item["@microsoft.graph.conflictBehavior"]
	if ex := f.child(parent.id, name); ex != nil && (conflict != "replace" || ex.dir) {
		gerr(w, 409, "nameAlreadyExists")
		return
	}
	sid := fmt.Sprintf("s%d", len(f.sessions)+1)
	f.sessions[sid] = &gsession{parent: parent.id, name: name, conflict: conflict, size: -1}
	jsonOut(w, 200, map[string]any{"uploadUrl": f.srv.URL + "/upload/" + sid, "expirationDateTime": time.Now().Add(time.Hour)})
}

func (f *fakeGraph) upload(w http.ResponseWriter, r *http.Request, sid string) {
	s := f.sessions[sid]
	if s == nil {
		gerr(w, 404, "itemNotFound")
		return
	}
	if r.Header.Get("Authorization") != "" {
		gerr(w, 401, "unauthenticated") // 上传会话地址带令牌会被拒绝
		return
	}
	if r.Method == http.MethodDelete {
		delete(f.sessions, sid)
		w.WriteHeader(204)
		return
	}
	data, _ := io.ReadAll(r.Body)
	var a, b, total int64
	if _, err := fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &a, &b, &total); err != nil || b-a+1 != int64(len(data)) {
		gerr(w, 400, "invalidRange")
		return
	}
	if a != int64(len(s.data)) {
		gerr(w, 416, "invalidRange")
		return
	}
	if b+1 < total && int64(len(data))%(320<<10) != 0 {
		gerr(w, 400, "invalidRange") // 非最后一片必须是 320 KiB 的整数倍
		return
	}
	s.data = append(s.data, data...)
	if int64(len(s.data)) < total {
		jsonOut(w, 202, map[string]any{"nextExpectedRanges": []string{fmt.Sprintf("%d-", len(s.data))}})
		return
	}
	delete(f.sessions, sid)
	if ex := f.child(s.parent, s.name); ex != nil {
		if s.conflict != "replace" || ex.dir {
			gerr(w, 409, "nameAlreadyExists")
			return
		}
		ex.data, ex.mtime = s.data, time.Now()
		jsonOut(w, 200, f.itemJSON(ex))
		return
	}
	n := &gnode{id: f.newID(), name: s.name, parent: s.parent, data: s.data, mtime: time.Now()}
	f.nodes[n.id] = n
	jsonOut(w, 201, f.itemJSON(n))
}

func (f *fakeGraph) item(w http.ResponseWriter, r *http.Request, n *gnode, action string) {
	q := r.URL.Query()
	switch {
	case action == "" && r.Method == http.MethodGet:
		jsonOut(w, 200, f.itemJSON(n))
	case action == "" && r.Method == http.MethodDelete:
		n.deleted = true
		w.WriteHeader(204)
	case action == "" && r.Method == http.MethodPatch:
		var body struct {
			Name            string `json:"name"`
			ParentReference struct {
				ID string `json:"id"`
			} `json:"parentReference"`
			FileSystemInfo *struct {
				LastModified time.Time `json:"lastModifiedDateTime"`
			} `json:"fileSystemInfo"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		parent, name := n.parent, n.name
		if body.ParentReference.ID != "" {
			parent = body.ParentReference.ID
		}
		if body.Name != "" {
			name = body.Name
		}
		if ex := f.child(parent, name); ex != nil && ex != n {
			gerr(w, 409, "nameAlreadyExists")
			return
		}
		n.parent, n.name = parent, name
		if body.FileSystemInfo != nil {
			n.mtime = body.FileSystemInfo.LastModified
		}
		jsonOut(w, 200, f.itemJSON(n))
	case action == "children" && r.Method == http.MethodGet:
		kids := f.children(n.id)
		top, _ := strconv.Atoi(q.Get("$top"))
		skip, _ := strconv.Atoi(q.Get("$skiptoken"))
		if top <= 0 || top > 5 {
			top = 5 // 故意很小，覆盖分页
		}
		var vals []any
		for i := skip; i < len(kids) && i < skip+top; i++ {
			vals = append(vals, f.itemJSON(kids[i]))
		}
		out := map[string]any{"value": vals}
		if vals == nil {
			out["value"] = []any{}
		}
		if skip+top < len(kids) {
			out["@odata.nextLink"] = fmt.Sprintf("%s/v1.0/me/drive/items/%s/children?$top=%d&$skiptoken=%d", f.srv.URL, n.id, top, skip+top)
		}
		jsonOut(w, 200, out)
	case action == "children" && r.Method == http.MethodPost:
		if !n.dir {
			gerr(w, 400, "invalidRequest")
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		name, _ := body["name"].(string)
		if f.child(n.id, name) != nil {
			gerr(w, 409, "nameAlreadyExists")
			return
		}
		c := &gnode{id: f.newID(), name: name, parent: n.id, dir: true, mtime: time.Now()}
		f.nodes[c.id] = c
		jsonOut(w, 201, f.itemJSON(c))
	case action == "content" && r.Method == http.MethodPut:
		parent := f.nodes[n.parent]
		f.simpleUpload(w, r, parent, n.name)
	case action == "createUploadSession":
		f.createSession(w, r, f.nodes[n.parent], n.name)
	case action == "copy":
		var body struct {
			Name            string `json:"name"`
			ParentReference struct {
				ID string `json:"id"`
			} `json:"parentReference"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if f.child(body.ParentReference.ID, body.Name) != nil {
			gerr(w, 409, "nameAlreadyExists")
			return
		}
		f.copyTree(n, body.ParentReference.ID, body.Name)
		k := fmt.Sprintf("m%d", len(f.monitors)+1)
		f.monitors[k] = 1
		w.Header().Set("Location", f.srv.URL+"/monitor/"+k)
		w.WriteHeader(202)
	case action == "permanentDelete":
		if f.noPermDel {
			gerr(w, 400, "invalidRequest")
			return
		}
		f.removeTree(n.id)
		w.WriteHeader(204)
	case action == "restore":
		if !n.deleted {
			gerr(w, 400, "invalidRequest")
			return
		}
		if f.child(n.parent, n.name) != nil {
			gerr(w, 409, "nameAlreadyExists")
			return
		}
		n.deleted = false
		jsonOut(w, 200, f.itemJSON(n))
	case action == "createLink":
		pid := fmt.Sprintf("perm%d", len(f.perms)+1)
		f.perms[pid] = n.id
		jsonOut(w, 201, map[string]any{"id": pid, "link": map[string]any{"webUrl": "https://1drv.ms/f/" + pid}})
	case strings.HasPrefix(action, "permissions/") && r.Method == http.MethodDelete:
		pid := strings.TrimPrefix(action, "permissions/")
		if f.perms[pid] != n.id {
			gerr(w, 404, "itemNotFound")
			return
		}
		delete(f.perms, pid)
		w.WriteHeader(204)
	case action == "thumbnails" && r.Method == http.MethodGet:
		sel := q.Get("select")
		f.thumbQueries = append(f.thumbQueries, sel)
		if n.dir || !strings.HasSuffix(n.name, ".jpg") {
			jsonOut(w, 200, map[string]any{"value": []any{}})
			return
		}
		if sel != "" && f.noCustomThumb {
			gerr(w, 400, "invalidRequest")
			return
		}
		set := map[string]any{"id": "0"}
		if sel != "" {
			set[sel] = map[string]any{"url": "https://thumb.onedrive.test/" + n.id + "/" + sel, "width": 320, "height": 200}
		} else {
			for _, k := range []string{"small", "medium", "large"} {
				set[k] = map[string]any{"url": "https://thumb.onedrive.test/" + n.id + "/" + k}
			}
		}
		jsonOut(w, 200, map[string]any{"value": []any{set}})
	case strings.HasPrefix(action, "search(q='"):
		term := strings.ToLower(strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(action, "search(q='"), "')"), "''", "'"))
		var vals []any
		var walk func(id string)
		walk = func(id string) {
			for _, c := range f.children(id) {
				if strings.Contains(strings.ToLower(c.name), term) {
					vals = append(vals, f.itemJSON(c))
				}
				if c.dir {
					walk(c.id)
				}
			}
		}
		walk(n.id)
		if vals == nil {
			vals = []any{}
		}
		jsonOut(w, 200, map[string]any{"value": vals})
	default:
		gerr(w, 400, "invalidRequest")
	}
}
