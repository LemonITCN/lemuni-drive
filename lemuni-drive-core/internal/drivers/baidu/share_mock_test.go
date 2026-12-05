package baidu

// 别人分享的模拟：提取码校验（randsk）、分享信息、分页列表（根目录与嵌套目录）、转存（单次上限、冲突、异步任务）、
// 失效、风控。返回结构按 2026-12-05 匿名实测的真实响应裁剪（根目录列表的数字是字符串、子目录是数字）。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
)

var shareMockPaths = map[string]bool{"/share/verify": true, "/share/list": true, "/share/transfer": true,
	"/share/taskquery": true, "/api/shorturlinfo": true}

type mockShareFile struct {
	fsid  int64
	path  string // 分享者网盘里的真实路径
	isDir bool
	size  int64
}

type mockPubShare struct {
	id        string // 短链（带开头的 1）
	pwd       string
	shareID   int64
	uk        int64
	title     string
	cancelled bool
	roots     []string // 分享的顶层条目（真实路径）
	files     map[string]*mockShareFile
}

type mockTask struct {
	polls int
	list  []map[string]any
}

type mockShares struct {
	pub           map[string]*mockPubShare
	randsks       map[string]string // randsk → 短链
	seq           int
	risk          bool // 校验提取码时要求验证码
	transferLimit int  // 单次转存文件数上限（0 不限）
	async         bool // 转存走异步任务
	tasks         map[int64]*mockTask
	nextTask      int64
	quotaFull     bool
}

func newMockShares() *mockShares {
	return &mockShares{pub: map[string]*mockPubShare{}, randsks: map[string]string{}, tasks: map[int64]*mockTask{}, nextTask: 7000}
}

// addPubShare 加一个别人的分享。tree 是真实路径 → 大小（-1 表示目录），roots 是分享的顶层条目。
func (m *mockServer) addPubShare(id, pwd, title string, roots []string, tree map[string]int64) *mockPubShare {
	m.mu.Lock()
	defer m.mu.Unlock()
	sh := &mockPubShare{id: id, pwd: pwd, shareID: 4200 + int64(len(m.pubShare.pub)), uk: 3300, title: title, roots: roots,
		files: map[string]*mockShareFile{}}
	keys := make([]string, 0, len(tree))
	for k := range tree {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		m.nextID++
		sh.files[k] = &mockShareFile{fsid: 900000 + m.nextID, path: k, isDir: tree[k] < 0, size: max(tree[k], 0)}
	}
	m.pubShare.pub[id] = sh
	return sh
}

func (m *mockServer) expireRandsks() {
	m.mu.Lock()
	m.pubShare.randsks = map[string]string{}
	m.mu.Unlock()
}

func (m *mockServer) setShare(fn func(s *mockShares)) {
	m.mu.Lock()
	fn(m.pubShare)
	m.mu.Unlock()
}

// unlocked 判断请求带的 BDCLND 是否解开了这个分享。
func (m *mockServer) unlocked(r *http.Request, sh *mockPubShare) bool {
	if sh.pwd == "" {
		return true
	}
	c, err := r.Cookie("BDCLND")
	return err == nil && m.pubShare.randsks[c.Value] == sh.id
}

func (sh *mockPubShare) fileJSON(f *mockShareFile, strNums bool) map[string]any {
	isdir := 0
	if f.isDir {
		isdir = 1
	}
	o := map[string]any{"fs_id": f.fsid, "isdir": isdir, "path": f.path, "server_filename": path.Base(f.path),
		"size": f.size, "server_mtime": 1700000000, "category": 6}
	if !f.isDir {
		o["md5"] = "c856b233eube4fc600476cdfacb83cdd"
		if f.size%2 == 0 {
			o["thumbs"] = map[string]string{"url3": "https://thumbnail0.baidupcs.com/thumbnail/x?size=c850_u580", "url1": "http://insecure"}
		} else {
			o["thumbs"] = []any{}
		}
	}
	if strNums {
		for _, k := range []string{"fs_id", "isdir", "size", "server_mtime", "category"} {
			o[k] = fmt.Sprint(o[k])
		}
	}
	return o
}

// children 列出分享里真实路径 dir 下的直接子项。
func (sh *mockPubShare) children(dir string) []*mockShareFile {
	var out []*mockShareFile
	for p, f := range sh.files {
		if path.Dir(p) == dir {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out
}

// inShare 判断真实路径是否在分享范围内。
func (sh *mockPubShare) inShare(p string) bool {
	for _, r := range sh.roots {
		if p == r || strings.HasPrefix(p, r+"/") {
			return true
		}
	}
	return false
}

func (m *mockServer) serveShare(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	S := m.pubShare
	switch r.URL.Path {
	case "/api/shorturlinfo":
		sh := S.pub[q.Get("shorturl")]
		switch {
		case sh == nil:
			writeJSON(w, map[string]any{"errno": 140, "show_msg": "啊哦，链接出错了"})
		case sh.cancelled:
			writeJSON(w, map[string]any{"errno": -21, "show_msg": "来晚啦，该分享已被取消", "shareid": sh.shareID, "uk": sh.uk})
		case !m.unlocked(r, sh):
			writeJSON(w, map[string]any{"errno": -9, "show_msg": "提取码验证失败，请重试", "shareid": sh.shareID, "uk": sh.uk})
		default:
			writeJSON(w, map[string]any{"errno": 0, "shareid": sh.shareID, "uk": sh.uk, "title": sh.title + "\x07",
				"ctime": 1661270719, "share_username": "Yu***LM", "fcount": len(sh.roots)})
		}
	case "/share/verify":
		if !strings.Contains(r.Header.Get("Referer"), "/share/init?surl=") {
			m.t.Errorf("校验提取码没有带分享页 Referer")
		}
		sh := S.pub["1"+q.Get("surl")]
		switch {
		case sh == nil:
			writeJSON(w, map[string]any{"errno": 105, "err_msg": ""})
		case S.risk:
			writeJSON(w, map[string]any{"errno": -62, "err_msg": ""})
		case r.PostForm.Get("pwd") != sh.pwd:
			writeJSON(w, map[string]any{"errno": -9, "err_msg": ""})
		default:
			S.seq++
			rs := fmt.Sprintf("rs%%2Bmock%d", S.seq) // 真实 randsk 是 URL 编码过的
			S.randsks[rs] = sh.id
			writeJSON(w, map[string]any{"errno": 0, "err_msg": "", "randsk": rs})
		}
	case "/share/list":
		sh := S.pub["1"+q.Get("shorturl")]
		switch {
		case sh == nil:
			writeJSON(w, map[string]any{"errno": 9019, "errmsg": "need verify"})
			return
		case sh.cancelled:
			writeJSON(w, map[string]any{"errno": -21, "show_msg": "来晚啦，该分享已被取消"})
			return
		case !m.unlocked(r, sh):
			writeJSON(w, map[string]any{"errno": -9, "show_msg": "提取码验证失败，请重试"})
			return
		}
		var all []*mockShareFile
		root := q.Get("root") == "1"
		if root {
			for _, p := range sh.roots {
				all = append(all, sh.files[p])
			}
		} else {
			d := q.Get("dir")
			if f, ok := sh.files[d]; !ok || !f.isDir || !sh.inShare(d) {
				writeJSON(w, map[string]any{"errno": 2, "show_msg": "啊哦，链接出错了"})
				return
			}
			all = sh.children(d)
		}
		page, _ := strconv.Atoi(q.Get("page"))
		num, _ := strconv.Atoi(q.Get("num"))
		if page < 1 || num < 1 {
			writeJSON(w, map[string]any{"errno": 2})
			return
		}
		list := []map[string]any{}
		for i := (page - 1) * num; i < len(all) && i < page*num; i++ {
			list = append(list, sh.fileJSON(all[i], root))
		}
		writeJSON(w, map[string]any{"errno": 0, "list": list, "share_id": sh.shareID, "uk": sh.uk, "title": sh.title})
	case "/share/transfer":
		if _, ok := m.auth(w, r, true); !ok {
			return
		}
		m.transfer(w, r)
	case "/share/taskquery":
		if _, ok := m.auth(w, r, false); !ok {
			return
		}
		id, _ := strconv.ParseInt(q.Get("taskid"), 10, 64)
		t := S.tasks[id]
		if t == nil {
			writeJSON(w, map[string]any{"errno": 114})
			return
		}
		t.polls++
		if t.polls < 2 {
			writeJSON(w, map[string]any{"errno": 0, "status": "running"})
			return
		}
		writeJSON(w, map[string]any{"errno": 0, "status": "success", "list": t.list})
	}
}

func (m *mockServer) transfer(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	S := m.pubShare
	var sh *mockPubShare
	for _, s := range S.pub {
		if strconv.FormatInt(s.shareID, 10) == q.Get("shareid") && strconv.FormatInt(s.uk, 10) == q.Get("from") {
			sh = s
		}
	}
	if sh == nil {
		writeJSON(w, map[string]any{"errno": 2})
		return
	}
	if sh.pwd != "" {
		c, err := r.Cookie("BDCLND")
		if err != nil || S.randsks[c.Value] != sh.id {
			writeJSON(w, map[string]any{"errno": -9})
			return
		}
		if dec, _ := url.QueryUnescape(c.Value); q.Get("sekey") != dec {
			m.t.Errorf("sekey 与 BDCLND 不一致")
		}
	}
	var ids []int64
	if err := json.Unmarshal([]byte(r.PostForm.Get("fsidlist")), &ids); err != nil || len(ids) == 0 {
		writeJSON(w, map[string]any{"errno": 2})
		return
	}
	dest := r.PostForm.Get("path")
	if n, ok := m.nodes[dest]; !ok || !n.isDir {
		writeJSON(w, map[string]any{"errno": 2})
		return
	}
	if S.quotaFull {
		writeJSON(w, map[string]any{"errno": -10})
		return
	}
	var picked []*mockShareFile
	files := 0
	for _, id := range ids {
		var f *mockShareFile
		for _, x := range sh.files {
			if x.fsid == id && sh.inShare(x.path) {
				f = x
			}
		}
		if f == nil {
			writeJSON(w, map[string]any{"errno": 2})
			return
		}
		picked = append(picked, f)
		for p, x := range sh.files {
			if !x.isDir && (p == f.path || strings.HasPrefix(p, f.path+"/")) {
				files++
			}
		}
	}
	if S.transferLimit > 0 && files > S.transferLimit {
		writeJSON(w, map[string]any{"errno": 12, "task_id": 0, "info": []any{}, "target_file_nums": files, "target_file_nums_limit": S.transferLimit})
		return
	}
	ondup := q.Get("ondup")
	var list []map[string]any
	for _, f := range picked {
		name := path.Base(f.path)
		to := path.Join(dest, name)
		if _, ok := m.nodes[to]; ok {
			switch ondup {
			case "newcopy":
				for i := 1; ; i++ {
					to = path.Join(dest, fmt.Sprintf("%s(%d)", name, i))
					if _, ok := m.nodes[to]; !ok {
						break
					}
				}
			case "overwrite":
				m.removeTree(to)
			default:
				writeJSON(w, map[string]any{"errno": 12, "info": []map[string]any{{"errno": -30, "path": to}}})
				return
			}
		}
		// 复制子树
		for p, x := range sh.files {
			if p != f.path && !strings.HasPrefix(p, f.path+"/") {
				continue
			}
			np := to + strings.TrimPrefix(p, f.path)
			m.nextID++
			m.nodes[np] = &mockNode{id: m.nextID, path: np, isDir: x.isDir, data: make([]byte, x.size), mtime: 1700000000}
		}
		list = append(list, map[string]any{"from": f.path, "to": to, "from_fs_id": f.fsid, "to_fs_id": m.nextID})
	}
	if S.async {
		S.nextTask++
		S.tasks[S.nextTask] = &mockTask{list: list}
		writeJSON(w, map[string]any{"errno": 0, "task_id": S.nextTask})
		return
	}
	writeJSON(w, map[string]any{"errno": 0, "task_id": 0, "extra": map[string]any{"list": list}, "info": []any{}})
}
