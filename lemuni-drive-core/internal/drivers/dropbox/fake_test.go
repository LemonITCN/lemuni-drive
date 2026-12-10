package dropbox

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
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

// fakeDropbox 按 Dropbox API v2 文档语义实现的最小服务端（只用于测试，数据在内存里，路径不区分大小写）：
// get_metadata、list_folder(/continue)、create_folder_v2（自动建父目录）、delete_v2、permanently_delete（可设为不支持）、
// move_v2 / copy_v2、restore、upload、upload_session start / append_v2 / finish、download（Range、按 rev）、
// get_temporary_link、search_v2(/continue_v2)、get_space_usage、共享链接、令牌刷新。
// Dropbox-API-Arg 头里出现非 ASCII 字节时按文档返回 400。
type fakeDropbox struct {
	mu        sync.Mutex
	nodes     map[string]*dnode // 小写路径 → 条目
	deleted   map[string]*dnode // rev → 已删除的文件
	revs      map[string]*dnode // rev → 文件版本
	sessions  map[string][]byte
	links     map[string]string // url → 小写路径
	token     string
	refresh   string
	noPermDel bool
	nextRev   int
	srv       *httptest.Server
}

type dnode struct {
	path  string // 显示路径
	dir   bool
	data  []byte
	rev   string
	mtime time.Time
}

func newFakeDropbox(t *testing.T) *fakeDropbox {
	f := &fakeDropbox{nodes: map[string]*dnode{}, deleted: map[string]*dnode{}, revs: map[string]*dnode{}, sessions: map[string][]byte{},
		links: map[string]string{}, token: "at-0", refresh: "rt-0", noPermDel: true}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func derr(w http.ResponseWriter, status int, summary string, extra map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	e := map[string]any{".tag": strings.Split(summary, "/")[0]}
	for k, v := range extra {
		e[k] = v
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"error_summary": summary + "/..", "error": e})
}

func out(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func lower(p string) string { return strings.ToLower(p) }

func parent(p string) string {
	if i := strings.LastIndex(p, "/"); i > 0 {
		return p[:i]
	}
	return ""
}

func (f *fakeDropbox) meta(n *dnode) map[string]any {
	name := n.path[strings.LastIndex(n.path, "/")+1:]
	m := map[string]any{"name": name, "path_display": n.path, "path_lower": lower(n.path), "id": "id:" + lower(n.path)}
	if n.dir {
		m[".tag"] = "folder"
		return m
	}
	m[".tag"] = "file"
	m["size"] = len(n.data)
	m["rev"] = n.rev
	m["client_modified"] = n.mtime.UTC().Format("2006-01-02T15:04:05Z")
	m["server_modified"] = n.mtime.UTC().Format("2006-01-02T15:04:05Z")
	m["content_hash"] = "h"
	return m
}

func (f *fakeDropbox) mkdirs(p string) bool {
	if p == "" {
		return true
	}
	if n := f.nodes[lower(p)]; n != nil {
		return n.dir
	}
	if !f.mkdirs(parent(p)) {
		return false
	}
	f.nodes[lower(p)] = &dnode{path: p, dir: true}
	return true
}

func (f *fakeDropbox) kids(p string) []*dnode {
	var outN []*dnode
	pre := lower(p) + "/"
	for k, n := range f.nodes {
		if strings.HasPrefix(k, pre) && !strings.Contains(k[len(pre):], "/") {
			outN = append(outN, n)
		}
	}
	sort.Slice(outN, func(i, j int) bool { return outN[i].path < outN[j].path })
	return outN
}

func (f *fakeDropbox) removeTree(p string, keep bool) {
	pre := lower(p)
	for k, n := range f.nodes {
		if k == pre || strings.HasPrefix(k, pre+"/") {
			if keep && !n.dir {
				f.deleted[n.rev] = n
			}
			delete(f.nodes, k)
		}
	}
}

func (f *fakeDropbox) putFile(p string, data []byte, mode string, mtime string) (*dnode, string) {
	if ex := f.nodes[lower(p)]; ex != nil {
		if ex.dir || mode != "overwrite" {
			return nil, "path/conflict/file"
		}
	}
	if !f.mkdirs(parent(p)) {
		return nil, "path/conflict/folder"
	}
	f.nextRev++
	n := &dnode{path: p, data: data, rev: fmt.Sprintf("0%08x", f.nextRev), mtime: time.Now()}
	if t, err := time.Parse("2006-01-02T15:04:05Z", mtime); err == nil {
		n.mtime = t
	}
	f.nodes[lower(p)] = n
	f.revs[n.rev] = n
	return n, ""
}

func (f *fakeDropbox) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/oauth2/token" {
		_ = r.ParseForm()
		if r.Form.Get("refresh_token") != f.refresh || r.Form.Get("client_id") != "key" {
			w.WriteHeader(400)
			out(w, map[string]any{"error": "invalid_grant"})
			return
		}
		f.token = "at-new"
		out(w, map[string]any{"access_token": f.token, "expires_in": 14400, "token_type": "bearer"})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/tmp/") {
		n := f.revs[strings.TrimPrefix(r.URL.Path, "/tmp/")]
		if n == nil {
			w.WriteHeader(404)
			return
		}
		w.Write(n.data)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		w.WriteHeader(401)
		out(w, map[string]any{"error_summary": "expired_access_token/", "error": map[string]any{".tag": "expired_access_token"}})
		return
	}
	var arg map[string]any
	body, _ := io.ReadAll(r.Body)
	if h := r.Header.Get("Dropbox-API-Arg"); h != "" {
		for i := 0; i < len(h); i++ {
			if h[i] >= 0x7f {
				w.WriteHeader(400)
				w.Write([]byte("Error in call: Dropbox-API-Arg header must be ASCII"))
				return
			}
		}
		_ = json.Unmarshal([]byte(h), &arg)
	} else if a := r.URL.Query().Get("arg"); a != "" {
		// 内容下载类接口的 GET 用法：参数在 arg 地址参数里
		_ = json.Unmarshal([]byte(a), &arg)
	} else if len(body) > 0 {
		if err := json.Unmarshal(body, &arg); err != nil {
			w.WriteHeader(400)
			w.Write([]byte("bad json"))
			return
		}
	}
	str := func(k string) string { s, _ := arg[k].(string); return s }
	ep := strings.TrimPrefix(r.URL.Path, "/2/")
	switch ep {
	case "users/get_current_account":
		out(w, map[string]any{"email": "tester@example.com"})
	case "users/get_space_usage":
		out(w, map[string]any{"used": 123, "allocation": map[string]any{".tag": "individual", "allocated": 2 << 30}})
	case "files/get_metadata":
		n := f.nodes[lower(str("path"))]
		if n == nil {
			derr(w, 409, "path/not_found", nil)
			return
		}
		out(w, f.meta(n))
	case "files/list_folder", "files/list_folder/continue":
		p, start, limit := str("path"), 0, 0
		if ep == "files/list_folder/continue" {
			parts := strings.SplitN(str("cursor"), "|", 3)
			if len(parts) != 3 {
				derr(w, 409, "reset", nil)
				return
			}
			p = parts[0]
			start, _ = strconv.Atoi(parts[1])
			limit, _ = strconv.Atoi(parts[2])
		} else {
			if v, ok := arg["limit"].(float64); ok {
				limit = int(v)
			}
			if p != "" {
				n := f.nodes[lower(p)]
				if n == nil {
					derr(w, 409, "path/not_found", nil)
					return
				}
				if !n.dir {
					derr(w, 409, "path/not_folder", nil)
					return
				}
			}
		}
		if limit <= 0 || limit > 4 {
			limit = 4 // 故意很小，覆盖分页
		}
		kids := f.kids(p)
		var ents []any
		for i := start; i < len(kids) && i < start+limit; i++ {
			ents = append(ents, f.meta(kids[i]))
		}
		if ents == nil {
			ents = []any{}
		}
		more := start+limit < len(kids)
		out(w, map[string]any{"entries": ents, "has_more": more, "cursor": fmt.Sprintf("%s|%d|%d", p, start+limit, limit)})
	case "files/create_folder_v2":
		p := str("path")
		if f.nodes[lower(p)] != nil {
			derr(w, 409, "path/conflict/folder", nil)
			return
		}
		if !f.mkdirs(p) {
			derr(w, 409, "path/conflict/file", nil)
			return
		}
		out(w, map[string]any{"metadata": f.meta(f.nodes[lower(p)])})
	case "files/delete_v2", "files/permanently_delete":
		if ep == "files/permanently_delete" && f.noPermDel {
			derr(w, 400, "other", nil)
			return
		}
		p := str("path")
		n := f.nodes[lower(p)]
		if n == nil {
			derr(w, 409, "path_lookup/not_found", nil)
			return
		}
		m := f.meta(n)
		f.removeTree(p, ep == "files/delete_v2")
		if ep == "files/permanently_delete" {
			out(w, nil)
			return
		}
		out(w, map[string]any{"metadata": m})
	case "files/move_v2", "files/copy_v2":
		from, to := str("from_path"), str("to_path")
		n := f.nodes[lower(from)]
		if n == nil {
			derr(w, 409, "from_lookup/not_found", nil)
			return
		}
		if ex := f.nodes[lower(to)]; ex != nil && !(ep == "files/move_v2" && lower(from) == lower(to)) {
			derr(w, 409, "to/conflict/file", nil)
			return
		}
		if !f.mkdirs(parent(to)) {
			derr(w, 409, "to/conflict/file", nil)
			return
		}
		pre := lower(from)
		var moved []*dnode
		for k, c := range f.nodes {
			if k == pre || strings.HasPrefix(k, pre+"/") {
				moved = append(moved, c)
			}
		}
		for _, c := range moved {
			np := to + c.path[len(from):]
			nc := &dnode{path: np, dir: c.dir, data: c.data, rev: c.rev, mtime: c.mtime}
			if ep == "files/copy_v2" && !c.dir {
				f.nextRev++
				nc.rev = fmt.Sprintf("0%08x", f.nextRev)
				f.revs[nc.rev] = nc
			}
			if ep == "files/move_v2" {
				delete(f.nodes, lower(c.path))
			}
			f.nodes[lower(np)] = nc
		}
		out(w, map[string]any{"metadata": f.meta(f.nodes[lower(to)])})
	case "files/restore":
		n := f.deleted[str("rev")]
		if n == nil {
			derr(w, 409, "path_lookup/not_found", nil)
			return
		}
		if f.nodes[lower(str("path"))] != nil {
			derr(w, 409, "path/conflict/file", nil)
			return
		}
		delete(f.deleted, n.rev)
		f.mkdirs(parent(n.path))
		f.nodes[lower(n.path)] = n
		out(w, f.meta(n))
	case "files/upload":
		mode, _ := arg["mode"].(string)
		n, e := f.putFile(str("path"), body, mode, str("client_modified"))
		if e != "" {
			derr(w, 409, "path/"+e, nil)
			return
		}
		out(w, f.meta(n))
	case "files/upload_session/start":
		sid := fmt.Sprintf("sess%d", len(f.sessions)+1)
		f.sessions[sid] = body
		out(w, map[string]any{"session_id": sid})
	case "files/upload_session/append_v2", "files/upload_session/finish":
		cur, _ := arg["cursor"].(map[string]any)
		sid, _ := cur["session_id"].(string)
		off, _ := cur["offset"].(float64)
		data, ok := f.sessions[sid]
		if !ok {
			derr(w, 409, "lookup_failed/not_found", nil)
			return
		}
		if int(off) != len(data) {
			derr(w, 409, "lookup_failed/incorrect_offset", map[string]any{"correct_offset": len(data)})
			return
		}
		data = append(data, body...)
		if ep == "files/upload_session/append_v2" {
			f.sessions[sid] = data
			out(w, nil)
			return
		}
		delete(f.sessions, sid)
		cm, _ := arg["commit"].(map[string]any)
		mode, _ := cm["mode"].(string)
		p, _ := cm["path"].(string)
		mt, _ := cm["client_modified"].(string)
		n, e := f.putFile(p, data, mode, mt)
		if e != "" {
			derr(w, 409, "path/"+e, nil)
			return
		}
		out(w, f.meta(n))
	case "files/download":
		var n *dnode
		if rev, ok := strings.CutPrefix(str("path"), "rev:"); ok {
			n = f.revs[rev]
		} else {
			n = f.nodes[lower(str("path"))]
		}
		if n == nil {
			derr(w, 409, "path/not_found", nil)
			return
		}
		if n.dir {
			derr(w, 409, "path/not_file", nil)
			return
		}
		mj, _ := json.Marshal(f.meta(n))
		w.Header().Set("Dropbox-API-Result", string(mj))
		rg := r.Header.Get("Range")
		if rg == "" {
			w.Write(n.data)
			return
		}
		a, b, _ := strings.Cut(strings.TrimPrefix(rg, "bytes="), "-")
		s, _ := strconv.Atoi(a)
		e := len(n.data) - 1
		if b != "" {
			e, _ = strconv.Atoi(b)
		}
		if s >= len(n.data) {
			w.WriteHeader(416)
			return
		}
		e = min(e, len(n.data)-1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(n.data)))
		w.WriteHeader(206)
		w.Write(n.data[s : e+1])
	case "files/get_thumbnail_v2":
		res, _ := arg["resource"].(map[string]any)
		pth, _ := res["path"].(string)
		n := f.nodes[lower(pth)]
		if n == nil || n.dir {
			derr(w, 409, "path/not_found", nil)
			return
		}
		if r.Method != http.MethodGet || str("size") == "" || str("mode") != "bestfit" {
			w.WriteHeader(400)
			w.Write([]byte("bad thumbnail request"))
			return
		}
		img := image.NewRGBA(image.Rect(0, 0, 4, 3))
		w.Header().Set("Content-Type", "image/png")
		_ = png.Encode(w, img)
	case "files/get_temporary_link":
		n := f.nodes[lower(str("path"))]
		if n == nil || n.dir {
			derr(w, 409, "path/not_found", nil)
			return
		}
		out(w, map[string]any{"link": f.srv.URL + "/tmp/" + n.rev, "metadata": f.meta(n)})
	case "files/search_v2":
		q := lower(str("query"))
		opts, _ := arg["options"].(map[string]any)
		base, _ := opts["path"].(string)
		var ms []any
		for k, n := range f.nodes {
			if base != "" && !strings.HasPrefix(k, lower(base)+"/") {
				continue
			}
			if strings.Contains(lower(n.path[strings.LastIndex(n.path, "/")+1:]), q) {
				ms = append(ms, map[string]any{"metadata": map[string]any{".tag": "metadata", "metadata": f.meta(n)}})
			}
		}
		if ms == nil {
			ms = []any{}
		}
		out(w, map[string]any{"matches": ms, "has_more": false})
	case "sharing/create_shared_link_with_settings":
		p := lower(str("path"))
		if f.nodes[p] == nil {
			derr(w, 409, "path/not_found", nil)
			return
		}
		for u, lp := range f.links {
			if lp == p {
				derr(w, 409, "shared_link_already_exists", map[string]any{"shared_link_already_exists": map[string]any{
					".tag": "metadata", "metadata": map[string]any{"url": u, "path_lower": lp}}})
				return
			}
		}
		u := fmt.Sprintf("https://www.dropbox.com/scl/fi/link%d", len(f.links)+1)
		f.links[u] = p
		out(w, map[string]any{"url": u, "path_lower": p})
	case "sharing/list_shared_links":
		var ls []any
		for u, p := range f.links {
			ls = append(ls, map[string]any{"url": u, "path_lower": p})
		}
		if ls == nil {
			ls = []any{}
		}
		out(w, map[string]any{"links": ls, "has_more": false})
	case "sharing/revoke_shared_link":
		if _, ok := f.links[str("url")]; !ok {
			derr(w, 409, "shared_link_not_found", nil)
			return
		}
		delete(f.links, str("url"))
		out(w, nil)
	default:
		w.WriteHeader(400)
		w.Write([]byte("unknown endpoint " + ep))
	}
}
