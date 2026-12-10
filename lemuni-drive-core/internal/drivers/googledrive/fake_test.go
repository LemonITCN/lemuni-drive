package googledrive

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDrive 按 Drive API v3 文档语义实现的最小服务端（只用于测试，数据在内存里）：
// files.list（q 支持 in parents / name = / name contains / trashed / visibility，pageSize + pageToken）、files.get（alt=media + Range）、
// files.create（文件夹、multipart 上传、可续传上传）、files.update（改名、addParents / removeParents、trashed、内容）、
// files.delete、files.copy、permissions.create / delete、about、令牌刷新。同一文件夹允许同名条目。
type fakeDrive struct {
	mu       sync.Mutex
	files    map[string]*dfile
	nextID   int
	sessions map[string]*dsession
	token    string
	refresh  string
	srv      *httptest.Server
	uploads  int // 可续传上传完成次数
}

type dfile struct {
	id, name, mime string
	parents        []string
	data           []byte
	mtime, ctime   time.Time
	trashed        bool
	anyone         bool
}

type dsession struct {
	meta   map[string]any
	fileID string // 更新已有文件时非空
	data   []byte
}

const rootID = "ROOTFOLDER"

func newFakeDrive(t *testing.T) *fakeDrive {
	f := &fakeDrive{files: map[string]*dfile{rootID: {id: rootID, name: "My Drive", mime: mimeFolder}}, sessions: map[string]*dsession{},
		token: "at-0", refresh: "rt-0"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func gerr(w http.ResponseWriter, status int, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error":{"code":%d,"message":%q,"errors":[{"reason":%q}]}}`, status, reason, reason)
}

func jout(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeDrive) js(d *dfile) map[string]any {
	m := map[string]any{"id": d.id, "name": d.name, "mimeType": d.mime, "parents": d.parents, "trashed": d.trashed,
		"modifiedTime": d.mtime.UTC().Format(time.RFC3339Nano), "createdTime": d.ctime.UTC().Format(time.RFC3339Nano),
		"webViewLink": "https://drive.google.com/file/d/" + d.id + "/view"}
	if d.mime != mimeFolder {
		m["size"] = strconv.Itoa(len(d.data))
		m["md5Checksum"] = fmt.Sprintf("%x", md5sum(d.data))
	}
	return m
}

func (f *fakeDrive) get(id string) *dfile {
	if id == "root" {
		id = rootID
	}
	return f.files[id]
}

func (f *fakeDrive) create(name, mimeType string, parents []string, data []byte, meta map[string]any) *dfile {
	f.nextID++
	now := time.Now().Add(time.Duration(f.nextID) * time.Millisecond)
	d := &dfile{id: fmt.Sprintf("F%05d", f.nextID), name: name, mime: mimeType, parents: parents, data: data, mtime: now, ctime: now}
	if d.mime == "" {
		d.mime = "application/octet-stream"
	}
	if mt, ok := meta["modifiedTime"].(string); ok {
		if t, err := time.Parse(time.RFC3339Nano, mt); err == nil {
			d.mtime = t
		}
	}
	f.files[d.id] = d
	return d
}

// parseQ 把查询拆成条件（只支持测试用到的写法），返回判断函数。
func parseQ(q string) (func(*dfile) bool, error) {
	var clauses []string
	var cur strings.Builder
	inQ := false
	for i := 0; i < len(q); i++ {
		c := q[i]
		if c == '\\' && inQ && i+1 < len(q) {
			cur.WriteByte(c)
			cur.WriteByte(q[i+1])
			i++
			continue
		}
		if c == '\'' {
			inQ = !inQ
		}
		if !inQ && strings.HasPrefix(q[i:], " and ") {
			clauses = append(clauses, cur.String())
			cur.Reset()
			i += len(" and ") - 1
			continue
		}
		cur.WriteByte(c)
	}
	clauses = append(clauses, cur.String())
	unq := func(s string) (string, error) {
		s = strings.TrimSpace(s)
		if len(s) < 2 || s[0] != '\'' || s[len(s)-1] != '\'' {
			return "", fmt.Errorf("bad literal %s", s)
		}
		s = s[1 : len(s)-1]
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			if s[i] == '\\' && i+1 < len(s) {
				i++
			} else if s[i] == '\'' {
				return "", fmt.Errorf("unescaped quote")
			}
			b.WriteByte(s[i])
		}
		return b.String(), nil
	}
	var preds []func(*dfile) bool
	for _, c := range clauses {
		c = strings.TrimSpace(c)
		switch {
		case strings.HasSuffix(c, " in parents"):
			v, err := unq(strings.TrimSuffix(c, " in parents"))
			if err != nil {
				return nil, err
			}
			if v == "root" {
				v = rootID
			}
			preds = append(preds, func(d *dfile) bool { return len(d.parents) > 0 && d.parents[0] == v })
		case strings.HasPrefix(c, "name = "):
			v, err := unq(strings.TrimPrefix(c, "name = "))
			if err != nil {
				return nil, err
			}
			preds = append(preds, func(d *dfile) bool { return d.name == v })
		case strings.HasPrefix(c, "name contains "):
			v, err := unq(strings.TrimPrefix(c, "name contains "))
			if err != nil {
				return nil, err
			}
			preds = append(preds, func(d *dfile) bool { return strings.Contains(strings.ToLower(d.name), strings.ToLower(v)) })
		case c == "trashed = false":
			preds = append(preds, func(d *dfile) bool { return !d.trashed })
		case c == "visibility = 'anyoneWithLink'":
			preds = append(preds, func(d *dfile) bool { return d.anyone })
		default:
			return nil, fmt.Errorf("unsupported clause %q", c)
		}
	}
	return func(d *dfile) bool {
		for _, p := range preds {
			if !p(d) {
				return false
			}
		}
		return true
	}, nil
}

func (f *fakeDrive) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/token" {
		_ = r.ParseForm()
		if r.Form.Get("refresh_token") != f.refresh || r.Form.Get("client_secret") != "secret" {
			jout(w, 400, map[string]any{"error": "invalid_grant", "error_description": "Token has been expired or revoked."})
			return
		}
		f.token = "at-new"
		jout(w, 200, map[string]any{"access_token": f.token, "expires_in": 3599})
		return
	}
	if strings.HasPrefix(r.URL.Path, "/session/") {
		f.session(w, r, strings.TrimPrefix(r.URL.Path, "/session/"))
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		gerr(w, 401, "authError")
		return
	}
	q := r.URL.Query()
	p := r.URL.Path
	switch {
	case p == "/drive/v3/about":
		used := 0
		for _, d := range f.files {
			used += len(d.data)
		}
		jout(w, 200, map[string]any{"user": map[string]any{"emailAddress": "tester@example.com"},
			"storageQuota": map[string]any{"limit": "16106127360", "usage": strconv.Itoa(used), "usageInDriveTrash": "0"}})
	case p == "/drive/v3/files" && r.Method == http.MethodGet:
		pred, err := parseQ(q.Get("q"))
		if err != nil {
			gerr(w, 400, "invalidQuery")
			return
		}
		var all []*dfile
		for _, d := range f.files {
			if d.id != rootID && pred(d) {
				all = append(all, d)
			}
		}
		sort.Slice(all, func(i, j int) bool {
			if (all[i].mime == mimeFolder) != (all[j].mime == mimeFolder) {
				return all[i].mime == mimeFolder
			}
			if all[i].name != all[j].name {
				return all[i].name < all[j].name
			}
			return all[i].ctime.Before(all[j].ctime)
		})
		size, _ := strconv.Atoi(q.Get("pageSize"))
		if size <= 0 || size > 4 {
			size = 4 // 故意很小，覆盖分页
		}
		start, _ := strconv.Atoi(strings.TrimPrefix(q.Get("pageToken"), "tok"))
		var out []any
		for i := start; i < len(all) && i < start+size; i++ {
			out = append(out, f.js(all[i]))
		}
		res := map[string]any{"files": out}
		if out == nil {
			res["files"] = []any{}
		}
		if start+size < len(all) {
			res["nextPageToken"] = fmt.Sprintf("tok%d", start+size)
		}
		jout(w, 200, res)
	case p == "/drive/v3/files" && r.Method == http.MethodPost:
		var meta map[string]any
		_ = json.NewDecoder(r.Body).Decode(&meta)
		name, _ := meta["name"].(string)
		mt, _ := meta["mimeType"].(string)
		parents := toStrings(meta["parents"])
		if len(parents) != 1 || f.get(parents[0]) == nil {
			gerr(w, 404, "notFound")
			return
		}
		parents[0] = f.get(parents[0]).id
		jout(w, 200, f.js(f.create(name, mt, parents, nil, meta)))
	case strings.HasPrefix(p, "/drive/v3/files/"):
		rest := strings.TrimPrefix(p, "/drive/v3/files/")
		id, action, _ := strings.Cut(rest, "/")
		d := f.get(id)
		if d == nil {
			gerr(w, 404, "notFound")
			return
		}
		f.file(w, r, d, action)
	case strings.HasPrefix(p, "/upload/drive/v3/files"):
		f.upload(w, r, strings.TrimPrefix(strings.TrimPrefix(p, "/upload/drive/v3/files"), "/"))
	default:
		gerr(w, 400, "badRequest")
	}
}

func toStrings(v any) []string {
	arr, _ := v.([]any)
	var out []string
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (f *fakeDrive) file(w http.ResponseWriter, r *http.Request, d *dfile, action string) {
	q := r.URL.Query()
	switch {
	case action == "" && r.Method == http.MethodGet && q.Get("alt") == "media":
		if d.mime == mimeFolder {
			gerr(w, 403, "fileNotDownloadable")
			return
		}
		rg := r.Header.Get("Range")
		if rg == "" {
			w.Write(d.data)
			return
		}
		a, b, _ := strings.Cut(strings.TrimPrefix(rg, "bytes="), "-")
		s, _ := strconv.Atoi(a)
		e := len(d.data) - 1
		if b != "" {
			e, _ = strconv.Atoi(b)
		}
		if s >= len(d.data) {
			gerr(w, 416, "requestedRangeNotSatisfiable")
			return
		}
		e = min(e, len(d.data)-1)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(d.data)))
		w.WriteHeader(206)
		w.Write(d.data[s : e+1])
	case action == "" && r.Method == http.MethodGet:
		m := f.js(d)
		if strings.Contains(q.Get("fields"), "thumbnailLink") {
			// 缩略图：.jpg 在 Google 图片域名上，.png 在别的域名上（测试令牌只发给 Google 域名）
			m["hasThumbnail"] = strings.HasSuffix(d.name, ".jpg") || strings.HasSuffix(d.name, ".png")
			switch {
			case strings.HasSuffix(d.name, ".jpg"):
				m["thumbnailLink"] = "https://lh3.googleusercontent.com/drive-storage/" + d.id + "=s220"
			case strings.HasSuffix(d.name, ".png"):
				m["thumbnailLink"] = "https://cdn.example.com/" + d.id + "=s220"
			}
		}
		jout(w, 200, m)
	case action == "" && r.Method == http.MethodPatch:
		var meta map[string]any
		_ = json.NewDecoder(r.Body).Decode(&meta)
		if n, ok := meta["name"].(string); ok {
			d.name = n
		}
		if t, ok := meta["trashed"].(bool); ok {
			// 文件夹进回收站时里面的条目也一起（与 Drive 一致）
			var mark func(x *dfile)
			mark = func(x *dfile) {
				x.trashed = t
				for _, c := range f.files {
					if len(c.parents) > 0 && c.parents[0] == x.id {
						mark(c)
					}
				}
			}
			mark(d)
		}
		if add := q.Get("addParents"); add != "" {
			if f.get(add) == nil {
				gerr(w, 404, "notFound")
				return
			}
			if rm := q.Get("removeParents"); rm != "" && (len(d.parents) == 0 || rm != d.parents[0]) {
				gerr(w, 400, "badParents")
				return
			}
			d.parents = []string{f.get(add).id}
		}
		jout(w, 200, f.js(d))
	case action == "" && r.Method == http.MethodDelete:
		var del func(id string)
		del = func(id string) {
			for _, c := range f.files {
				if len(c.parents) > 0 && c.parents[0] == id {
					del(c.id)
				}
			}
			delete(f.files, id)
		}
		del(d.id)
		w.WriteHeader(204)
	case action == "copy":
		if d.mime == mimeFolder {
			gerr(w, 403, "cannotCopyFolder")
			return
		}
		var meta map[string]any
		_ = json.NewDecoder(r.Body).Decode(&meta)
		name, _ := meta["name"].(string)
		jout(w, 200, f.js(f.create(name, d.mime, toStrings(meta["parents"]), append([]byte(nil), d.data...), nil)))
	case action == "permissions" && r.Method == http.MethodPost:
		d.anyone = true
		jout(w, 200, map[string]any{"id": "anyoneWithLink", "type": "anyone", "role": "reader"})
	case action == "permissions/anyoneWithLink" && r.Method == http.MethodDelete:
		if !d.anyone {
			gerr(w, 404, "notFound")
			return
		}
		d.anyone = false
		w.WriteHeader(204)
	default:
		gerr(w, 400, "badRequest")
	}
}

func (f *fakeDrive) upload(w http.ResponseWriter, r *http.Request, id string) {
	q := r.URL.Query()
	var target *dfile
	if id != "" {
		if target = f.get(id); target == nil {
			gerr(w, 404, "notFound")
			return
		}
	}
	switch q.Get("uploadType") {
	case "multipart":
		mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mt != "multipart/related" {
			gerr(w, 400, "badContent")
			return
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		part, err := mr.NextPart()
		if err != nil {
			gerr(w, 400, "badContent")
			return
		}
		var meta map[string]any
		_ = json.NewDecoder(part).Decode(&meta)
		part, err = mr.NextPart()
		if err != nil {
			gerr(w, 400, "badContent")
			return
		}
		data, _ := io.ReadAll(part)
		jout(w, 200, f.js(f.finish(target, meta, data)))
	case "resumable":
		var meta map[string]any
		_ = json.NewDecoder(r.Body).Decode(&meta)
		sid := fmt.Sprintf("s%d", len(f.sessions)+1)
		ds := &dsession{meta: meta}
		if target != nil {
			ds.fileID = target.id
		}
		f.sessions[sid] = ds
		w.Header().Set("Location", f.srv.URL+"/session/"+sid)
		w.WriteHeader(200)
	default:
		gerr(w, 400, "badRequest")
	}
}

func (f *fakeDrive) finish(target *dfile, meta map[string]any, data []byte) *dfile {
	if target != nil {
		target.data = data
		target.mtime = time.Now()
		if mt, ok := meta["modifiedTime"].(string); ok {
			if t, err := time.Parse(time.RFC3339Nano, mt); err == nil {
				target.mtime = t
			}
		}
		return target
	}
	name, _ := meta["name"].(string)
	parents := toStrings(meta["parents"])
	if len(parents) == 1 && f.get(parents[0]) != nil {
		parents[0] = f.get(parents[0]).id
	}
	mt, _ := meta["mimeType"].(string)
	return f.create(name, mt, parents, data, meta)
}

func (f *fakeDrive) session(w http.ResponseWriter, r *http.Request, sid string) {
	s := f.sessions[sid]
	if s == nil {
		gerr(w, 404, "notFound")
		return
	}
	if r.Header.Get("Authorization") != "" {
		gerr(w, 400, "unexpectedAuth")
		return
	}
	if r.Method == http.MethodDelete {
		delete(f.sessions, sid)
		w.WriteHeader(499)
		return
	}
	data, _ := io.ReadAll(r.Body)
	cr := r.Header.Get("Content-Range")
	var a, b int64
	var total string
	if strings.HasPrefix(cr, "bytes */") {
		total = strings.TrimPrefix(cr, "bytes */")
		if len(data) != 0 {
			gerr(w, 400, "badRange")
			return
		}
	} else if _, err := fmt.Sscanf(cr, "bytes %d-%d/%s", &a, &b, &total); err != nil || b-a+1 != int64(len(data)) || a != int64(len(s.data)) {
		gerr(w, 400, "badRange")
		return
	}
	if total == "*" && int64(len(data))%(256<<10) != 0 {
		gerr(w, 400, "badChunkSize") // 非最后一片必须是 256 KiB 的整数倍
		return
	}
	s.data = append(s.data, data...)
	if total == "*" || strconv.Itoa(len(s.data)) != total {
		if total != "*" {
			if n, _ := strconv.Atoi(total); len(s.data) > n {
				gerr(w, 400, "badRange")
				return
			}
		}
		w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(s.data)-1))
		w.WriteHeader(308)
		return
	}
	delete(f.sessions, sid)
	f.uploads++
	var target *dfile
	if s.fileID != "" {
		target = f.files[s.fileID]
	}
	jout(w, 200, f.js(f.finish(target, s.meta, s.data)))
}

func md5sum(b []byte) []byte {
	h := md5.Sum(b)
	return h[:]
}
