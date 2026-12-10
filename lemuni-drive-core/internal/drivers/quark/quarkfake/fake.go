// Package quarkfake 是夸克 / UC 网盘网页端接口的模拟服务端（只在测试里用，夸克与 UC 两个驱动的测试共用）。
//
// 按网页端接口的语义实现：统一结构 {status, code, message, data, metadata}、Cookie 登录（__pus）与 __puus 刷新、
// _page/_size 分页、移动与删除返回后台任务、上传 pre → update/hash（秒传）→ upload/auth 签名 → 对象存储分片 PUT
// → 带回调的合并 → finish、回收站记录、分享任务、扫码登录。不含任何真实账号信息。
package quarkfake

import (
	"crypto/md5"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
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
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark"
)

const (
	ossUA    = "aliyun-sdk-js/6.6.1 Chrome 98.0.4758.80 on Windows 10 64-bit"
	partSize = 4 << 20
	bucket   = "ul-zb"
)

// Fake 是模拟服务端。
type Fake struct {
	Srv  *httptest.Server
	Disk *fakedisk.Disk
	PR   string

	mu sync.Mutex
	// Sessions 是有效的 __pus 值。
	sessions map[string]bool
	// RefreshEvery 每这么多次请求在响应里下发一次新的 __puus（0 表示不下发）。
	RefreshEvery int
	reqN         int
	puus         string
	tasks        map[string]*task
	uploads      map[string]*upload
	shares       []share
	qrPolls      int
	// PartPuts 统计分片上传次数。
	PartPuts int
	// Calls 统计各接口调用次数。
	Calls map[string]int
	// Thumbs 是文件 fid → 列表里返回的 thumbnail / big_thumbnail（测试设置）。
	Thumbs map[string][2]string
	// Play 模拟 /file/v2/play：返回业务码、说明与 data（测试设置；nil 时报「不支持」）。
	Play func(fid string) (code int, msg string, data any)

	shareState // 别人的分享（share.go）
}

type task struct {
	polls   int
	shareID string
	// saveTop 是转存任务完成后返回的新条目 fid；saveErr 非空时任务以失败结束。
	saveTop []string
	saveErr string
}

type upload struct {
	parent, name, mime string
	size               int64
	md5, sha1          string
	objKey, uploadID   string
	parts              map[int][]byte
	committed          bool
	authInfo           string
	keys               map[string]bool
}

type share struct {
	id, url, pwd, title string
	fids                []string
	cancelled           bool
	created             time.Time
}

// New 启动模拟服务端，返回替换了地址的 Variant。
func New(t testing.TB, v quark.Variant) (*Fake, quark.Variant) {
	f := &Fake{Disk: fakedisk.New("0", 7000), PR: v.PR, sessions: map[string]bool{}, tasks: map[string]*task{},
		uploads: map[string]*upload{}, Calls: map[string]int{}, puus: "puus-0"}
	f.Disk.AutoRename = true
	f.initShares()
	f.Srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.Srv.Close)
	v.API = f.Srv.URL + "/1/clouddrive"
	v.UOP = f.Srv.URL + "/uop"
	v.Pan = f.Srv.URL + "/pan"
	v.LoginURL = f.Srv.URL + "/pan/"
	v.OSSHost = func(b, _ string) string { return f.Srv.URL + "/oss/" + b }
	return f, v
}

// NewSession 签发一个有效的登录 Cookie。
func (f *Fake) NewSession() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := fmt.Sprintf("pus-%d-%d", len(f.sessions)+1, time.Now().UnixNano())
	f.sessions[id] = true
	return "__pus=" + id + "; __puus=" + f.puus + "; other=1"
}

// Revoke 让全部登录失效。
func (f *Fake) Revoke() {
	f.mu.Lock()
	f.sessions = map[string]bool{}
	f.mu.Unlock()
}

func (f *Fake) loggedIn(r *http.Request) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, err := r.Cookie("__pus")
	return err == nil && f.sessions[c.Value]
}

func reply(w http.ResponseWriter, code int, msg string, data, meta any) {
	w.Header().Set("Content-Type", "application/json")
	st := 200
	if code != 0 {
		st = 400
		if code == 31001 {
			st = 401
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"status": st, "code": code, "message": msg, "timestamp": time.Now().Unix(), "data": data, "metadata": meta})
}

func ok(w http.ResponseWriter, data any) { reply(w, 0, "ok", data, map[string]any{}) }

func okMeta(w http.ResponseWriter, data, meta any) { reply(w, 0, "ok", data, meta) }

func fileJSON(n fakedisk.Node) map[string]any {
	ft := 1
	if n.Dir {
		ft = 0
	}
	return map[string]any{"fid": n.ID, "file_name": htmlEscape(n.Name), "pdir_fid": n.Parent, "size": n.Size(), "file_type": ft,
		"file": !n.Dir, "dir": n.Dir, "updated_at": n.MTime.UnixMilli(), "created_at": n.Created.UnixMilli(), "category": 0, "format_type": ""}
}

// htmlEscape 模拟网页端对文件名做的 HTML 转义（只转义 & < >，驱动要还原）。
func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func (f *Fake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.Calls[r.URL.Path]++
	f.reqN++
	refresh := f.RefreshEvery > 0 && f.reqN%f.RefreshEvery == 0
	if refresh {
		f.puus = fmt.Sprintf("puus-%d", f.reqN)
	}
	puus := f.puus
	f.mu.Unlock()
	switch {
	case strings.HasPrefix(r.URL.Path, "/uop/"):
		f.uop(w, r)
		return
	case strings.HasPrefix(r.URL.Path, "/pan/"):
		f.pan(w, r)
		return
	case strings.HasPrefix(r.URL.Path, "/oss/"):
		f.oss(w, r)
		return
	case strings.HasPrefix(r.URL.Path, "/dl/"):
		if !f.loggedIn(r) || r.Header.Get("User-Agent") == "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		n, found := f.Disk.Get(strings.TrimPrefix(r.URL.Path, "/dl/"))
		if !found || n.Dir {
			http.NotFound(w, r)
			return
		}
		fakedisk.ServeContent(w, r, n)
		return
	}
	if r.URL.Query().Get("pr") != f.PR || r.URL.Query().Get("fr") != "pc" {
		reply(w, 1, "bad pr", nil, nil)
		return
	}
	if f.sharePage(w, r) {
		return
	}
	if !f.loggedIn(r) {
		reply(w, 31001, "require login [guest]", nil, nil)
		return
	}
	if refresh {
		http.SetCookie(w, &http.Cookie{Name: "__puus", Value: puus, Path: "/", HttpOnly: true})
	}
	var body map[string]any
	if r.Method == http.MethodPost {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	str := func(k string) string { s, _ := body[k].(string); return s }
	strs := func(k string) []string {
		arr, _ := body[k].([]any)
		var out []string
		for _, x := range arr {
			s, _ := x.(string)
			out = append(out, s)
		}
		return out
	}
	q := r.URL.Query()
	switch strings.TrimPrefix(r.URL.Path, "/1/clouddrive") {
	case "/file/sort":
		kids, err := f.Disk.Children(q.Get("pdir_fid"))
		if err == fakedisk.ErrNotFound {
			reply(w, 41005, "file not exist", nil, nil)
			return
		}
		f.page(w, kids, q)
	case "/file/search":
		f.page(w, f.Disk.Search("0", q.Get("q")), q)
	case "/file":
		if _, exists := f.Disk.Child(str("pdir_fid"), str("file_name")); exists {
			reply(w, 23008, "file is doloading[同名冲突]", nil, nil)
			return
		}
		n, err := f.Disk.Mkdir(str("pdir_fid"), str("file_name"))
		if err != nil {
			reply(w, 41005, "file not exist", nil, nil)
			return
		}
		ok(w, map[string]any{"finish": true, "fid": n.ID})
	case "/file/rename":
		if err := f.Disk.Rename(str("fid"), str("file_name")); err != nil {
			f.diskErr(w, err)
			return
		}
		ok(w, map[string]any{})
	case "/file/move":
		for _, id := range strs("filelist") {
			if err := f.Disk.Move(id, str("to_pdir_fid")); err != nil {
				f.diskErr(w, err)
				return
			}
		}
		ok(w, map[string]any{"task_id": f.newTask(""), "finish": false})
	case "/file/delete":
		for _, id := range strs("filelist") {
			if err := f.Disk.Trash(id); err != nil {
				f.diskErr(w, err)
				return
			}
		}
		ok(w, map[string]any{"task_id": f.newTask(""), "finish": false})
	case "/task":
		f.mu.Lock()
		tk := f.tasks[q.Get("task_id")]
		st := 0
		sid := ""
		if tk != nil {
			tk.polls++
			if tk.polls >= 2 {
				st = 2
			}
			sid = tk.shareID
		}
		f.mu.Unlock()
		if tk == nil {
			reply(w, 1, "task not exist", nil, nil)
			return
		}
		if st == 2 && tk.saveErr != "" {
			ok(w, map[string]any{"task_id": q.Get("task_id"), "status": 3, "message": tk.saveErr})
			return
		}
		data := map[string]any{"task_id": q.Get("task_id"), "status": st, "share_id": sid}
		if st == 2 && tk.saveTop != nil {
			data["save_as"] = map[string]any{"save_as_top_fids": tk.saveTop}
		}
		ok(w, data)
	case "/share/sharepage/save":
		f.shareSave(w, body)
	case "/file/recycle/list":
		var list []map[string]any
		for _, n := range f.Disk.Trashed() {
			list = append(list, map[string]any{"record_id": "r" + n.ID, "fid": n.ID, "file_name": n.Name})
		}
		page, _ := strconv.Atoi(q.Get("_page"))
		size, _ := strconv.Atoi(q.Get("_size"))
		items, _ := fakedisk.Paginate(list, (page-1)*size, size)
		okMeta(w, map[string]any{"list": items}, map[string]any{"_total": len(list), "_page": page, "_size": size})
	case "/file/recycle/restore", "/file/recycle/remove":
		for _, rid := range strs("record_list") {
			var err error
			if strings.HasSuffix(r.URL.Path, "restore") {
				err = f.Disk.Restore(strings.TrimPrefix(rid, "r"))
			} else {
				err = f.Disk.Purge(strings.TrimPrefix(rid, "r"))
			}
			if err != nil {
				f.diskErr(w, err)
				return
			}
		}
		ok(w, map[string]any{"task_id": f.newTask(""), "finish": false})
	case "/file/download":
		var out []map[string]any
		for _, id := range strs("fids") {
			n, found := f.Disk.Get(id)
			if !found || n.Dir {
				reply(w, 41005, "file not exist", nil, nil)
				return
			}
			out = append(out, map[string]any{"fid": id, "download_url": f.Srv.URL + "/dl/" + id, "size": n.Size()})
		}
		ok(w, out)
	case "/file/v2/play":
		f.mu.Lock()
		play := f.Play
		f.mu.Unlock()
		if play == nil {
			reply(w, 1, "not support", nil, nil)
			return
		}
		code, msg, data := play(str("fid"))
		if code != 0 {
			reply(w, code, msg, nil, nil)
			return
		}
		ok(w, data)
	case "/file/upload/pre":
		f.pre(w, body)
	case "/file/update/hash":
		f.hash(w, body)
	case "/file/upload/auth":
		f.auth(w, body)
	case "/file/upload/finish":
		f.finish(w, body)
	case "/member":
		ok(w, map[string]any{"total_capacity": int64(1 << 40), "use_capacity": f.Disk.Used(), "member_type": "NORMAL"})
	case "/share":
		f.mu.Lock()
		id := fmt.Sprintf("sh%d", len(f.shares)+1)
		f.shares = append(f.shares, share{id: id, url: "https://pan.quark.cn/s/" + id, pwd: str("passcode"), title: str("title"), fids: strs("fid_list"), created: time.Now()})
		f.mu.Unlock()
		ok(w, map[string]any{"task_id": f.newTask(id)})
	case "/share/password":
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, s := range f.shares {
			if s.id == str("share_id") {
				ok(w, map[string]any{"share_id": s.id, "share_url": s.url, "passcode": s.pwd, "title": s.title, "first_fid": s.fids[0],
					"created_at": s.created.UnixMilli(), "expired_at": int64(4102444800000)})
				return
			}
		}
		reply(w, 1, "share not exist", nil, nil)
	case "/share/mypage/detail":
		f.mu.Lock()
		var list []map[string]any
		for _, s := range f.shares {
			if !s.cancelled {
				list = append(list, map[string]any{"share_id": s.id, "share_url": s.url, "passcode": s.pwd, "title": s.title,
					"first_fid": s.fids[0], "status": 1, "created_at": s.created.UnixMilli(), "expired_at": int64(4102444800000)})
			}
		}
		f.mu.Unlock()
		okMeta(w, map[string]any{"list": list}, map[string]any{"_total": len(list)})
	case "/share/delete":
		f.mu.Lock()
		for i := range f.shares {
			for _, id := range strs("share_ids") {
				if f.shares[i].id == id {
					f.shares[i].cancelled = true
				}
			}
		}
		f.mu.Unlock()
		ok(w, map[string]any{})
	default:
		http.NotFound(w, r)
	}
}

func (f *Fake) newTask(shareID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := fmt.Sprintf("task-%d", len(f.tasks)+1)
	f.tasks[id] = &task{shareID: shareID}
	return id
}

func (f *Fake) diskErr(w http.ResponseWriter, err error) {
	switch err {
	case fakedisk.ErrExists:
		reply(w, 23008, "同名冲突", nil, nil)
	case fakedisk.ErrNotFound:
		reply(w, 41005, "file not exist", nil, nil)
	default:
		reply(w, 1, err.Error(), nil, nil)
	}
}

func (f *Fake) page(w http.ResponseWriter, items []fakedisk.Node, q map[string][]string) {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	page, _ := strconv.Atoi(get("_page"))
	size, _ := strconv.Atoi(get("_size"))
	if page < 1 || size < 1 || size > 100 {
		reply(w, 1, "bad page", nil, nil)
		return
	}
	// 目录在前
	sort.SliceStable(items, func(i, j int) bool { return items[i].Dir && !items[j].Dir })
	pg, _ := fakedisk.Paginate(items, (page-1)*size, size)
	list := []map[string]any{}
	for _, n := range pg {
		m := fileJSON(n)
		f.mu.Lock()
		if th, ok := f.Thumbs[n.ID]; ok {
			m["thumbnail"], m["big_thumbnail"] = th[0], th[1]
		}
		f.mu.Unlock()
		list = append(list, m)
	}
	okMeta(w, map[string]any{"list": list}, map[string]any{"_total": len(items), "_page": page, "_size": size, "_count": len(list)})
}

func (f *Fake) pre(w http.ResponseWriter, b map[string]any) {
	parent, _ := b["pdir_fid"].(string)
	name, _ := b["file_name"].(string)
	size, _ := b["size"].(float64)
	mt, _ := b["format_type"].(string)
	if p, found := f.Disk.Get(parent); !found || !p.Dir {
		reply(w, 41005, "file not exist", nil, nil)
		return
	}
	if b["ccp_hash_update"] != true || mt == "" {
		reply(w, 1, "bad pre", nil, nil)
		return
	}
	f.mu.Lock()
	id := fmt.Sprintf("up%d", f.Disk.Seq())
	u := &upload{parent: parent, name: name, size: int64(size), mime: mt, objKey: "2026/" + id + "/obj", uploadID: "UPLOADID" + id,
		parts: map[int][]byte{}, authInfo: "authinfo-" + id, keys: map[string]bool{}}
	f.uploads[id] = u
	f.mu.Unlock()
	okMeta(w, map[string]any{"task_id": id, "finish": false, "upload_id": u.uploadID, "obj_key": u.objKey, "upload_url": "http://pds.quark.cn",
		"bucket": bucket, "auth_info": u.authInfo, "callback": map[string]any{"callbackUrl": "https://cb.example/cb", "callbackBody": "a=b"}},
		map[string]any{"part_size": partSize})
}

func (f *Fake) getUpload(id string) *upload {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.uploads[id]
}

func (f *Fake) hash(w http.ResponseWriter, b map[string]any) {
	id, _ := b["task_id"].(string)
	u := f.getUpload(id)
	if u == nil {
		reply(w, 1, "task not exist", nil, nil)
		return
	}
	md, _ := b["md5"].(string)
	sh, _ := b["sha1"].(string)
	if len(md) != 32 || len(sh) != 40 {
		reply(w, 1, "bad hash", nil, nil)
		return
	}
	f.mu.Lock()
	u.md5, u.sha1 = md, sh
	f.mu.Unlock()
	// 秒传：网盘里已有相同内容
	for _, n := range f.Disk.Search("0", "") {
		if n.Dir || n.Size() != u.size || u.size == 0 {
			continue
		}
		m := md5.Sum(n.Data)
		s := sha1.Sum(n.Data)
		if hex.EncodeToString(m[:]) == md && hex.EncodeToString(s[:]) == sh {
			nn, err := f.Disk.CreateFile(u.parent, u.name, n.Data, false)
			if err != nil {
				f.diskErr(w, err)
				return
			}
			ok(w, map[string]any{"finish": true, "fid": nn.ID})
			return
		}
	}
	ok(w, map[string]any{"finish": false})
}

func authKeyFor(meta string) string {
	s := sha1.Sum([]byte("fake-secret\n" + meta))
	return "OSS LTAIfake:" + base64.StdEncoding.EncodeToString(s[:])
}

func (f *Fake) auth(w http.ResponseWriter, b map[string]any) {
	id, _ := b["task_id"].(string)
	u := f.getUpload(id)
	info, _ := b["auth_info"].(string)
	meta, _ := b["auth_meta"].(string)
	if u == nil || info != u.authInfo || meta == "" {
		reply(w, 1, "auth failed", nil, nil)
		return
	}
	f.mu.Lock()
	u.keys[authKeyFor(meta)] = true
	f.mu.Unlock()
	ok(w, map[string]any{"auth_key": authKeyFor(meta)})
}

// oss 模拟对象存储：重新按请求算出待签名串，必须与驱动申请签名时的 auth_meta 一致。
func (f *Fake) oss(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/oss/")
	b, key, _ := strings.Cut(rest, "/")
	var u *upload
	f.mu.Lock()
	for _, x := range f.uploads {
		if x.objKey == key {
			u = x
		}
	}
	f.mu.Unlock()
	q := r.URL.Query()
	if u == nil || b != bucket || q.Get("uploadId") != u.uploadID {
		http.Error(w, "NoSuchUpload", http.StatusNotFound)
		return
	}
	date := r.Header.Get("x-oss-date")
	if r.Header.Get("x-oss-user-agent") != ossUA || date == "" {
		http.Error(w, "missing headers", http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodPut:
		n, _ := strconv.Atoi(q.Get("partNumber"))
		meta := fmt.Sprintf("PUT\n\n%s\n%s\nx-oss-date:%s\nx-oss-user-agent:%s\n/%s/%s?partNumber=%d&uploadId=%s",
			r.Header.Get("Content-Type"), date, date, ossUA, b, key, n, u.uploadID)
		if r.Header.Get("Authorization") != authKeyFor(meta) {
			http.Error(w, "SignatureDoesNotMatch", http.StatusForbidden)
			return
		}
		data, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		u.parts[n] = data
		f.PartPuts++
		f.mu.Unlock()
		s := md5.Sum(data)
		w.Header().Set("ETag", `"`+strings.ToUpper(hex.EncodeToString(s[:]))+`"`)
		w.WriteHeader(http.StatusOK)
	case http.MethodPost:
		body, _ := io.ReadAll(r.Body)
		s := md5.Sum(body)
		cmd5 := base64.StdEncoding.EncodeToString(s[:])
		cb := r.Header.Get("x-oss-callback")
		meta := fmt.Sprintf("POST\n%s\napplication/xml\n%s\nx-oss-callback:%s\nx-oss-date:%s\nx-oss-user-agent:%s\n/%s/%s?uploadId=%s",
			cmd5, date, cb, date, ossUA, b, key, u.uploadID)
		if r.Header.Get("Content-MD5") != cmd5 || r.Header.Get("Authorization") != authKeyFor(meta) || cb == "" {
			http.Error(w, "SignatureDoesNotMatch", http.StatusForbidden)
			return
		}
		var x struct {
			Parts []struct {
				PartNumber int    `xml:"PartNumber"`
				ETag       string `xml:"ETag"`
			} `xml:"Part"`
		}
		if err := xml.Unmarshal(body, &x); err != nil || len(x.Parts) == 0 {
			http.Error(w, "MalformedXML", http.StatusBadRequest)
			return
		}
		var all []byte
		f.mu.Lock()
		for i, p := range x.Parts {
			d, okp := u.parts[p.PartNumber]
			sum := md5.Sum(d)
			if !okp || p.PartNumber != i+1 || !strings.EqualFold(strings.Trim(p.ETag, `"`), hex.EncodeToString(sum[:])) {
				f.mu.Unlock()
				http.Error(w, "InvalidPart", http.StatusBadRequest)
				return
			}
			all = append(all, d...)
		}
		if int64(len(all)) != u.size {
			f.mu.Unlock()
			http.Error(w, "size mismatch", http.StatusBadRequest)
			return
		}
		u.parts = map[int][]byte{0: all}
		u.committed = true
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"Status":"OK"}`))
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

func (f *Fake) finish(w http.ResponseWriter, b map[string]any) {
	id, _ := b["task_id"].(string)
	u := f.getUpload(id)
	ok2, _ := b["obj_key"].(string)
	if u == nil || ok2 != u.objKey {
		reply(w, 1, "task not exist", nil, nil)
		return
	}
	f.mu.Lock()
	committed := u.committed
	data := u.parts[0]
	f.mu.Unlock()
	if !committed {
		reply(w, 1, "upload not complete", nil, nil)
		return
	}
	m := md5.Sum(data)
	s := sha1.Sum(data)
	if u.md5 != hex.EncodeToString(m[:]) || u.sha1 != hex.EncodeToString(s[:]) {
		reply(w, 1, "hash mismatch", nil, nil)
		return
	}
	n, err := f.Disk.CreateFile(u.parent, u.name, data, false)
	if err != nil {
		f.diskErr(w, err)
		return
	}
	f.mu.Lock()
	delete(f.uploads, id)
	f.mu.Unlock()
	ok(w, map[string]any{"fid": n.ID, "finish": true})
}

// ---------- 扫码登录与网页版 ----------

func (f *Fake) uop(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") == "" || q.Get("request_id") == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch strings.TrimPrefix(r.URL.Path, "/uop") {
	case "/cas/ajax/getTokenForQrcodeLogin":
		http.SetCookie(w, &http.Cookie{Name: "__uus", Value: "uus-1", Path: "/"})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": 2000000, "message": "ok", "data": map[string]any{"members": map[string]any{"token": "qr-token-1"}}})
	case "/cas/ajax/getServiceTicketByQrcodeToken":
		if c, err := r.Cookie("__uus"); err != nil || c.Value != "uus-1" || q.Get("token") != "qr-token-1" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 50004002, "message": "token expired"})
			return
		}
		f.mu.Lock()
		f.qrPolls++
		n := f.qrPolls
		f.mu.Unlock()
		switch n {
		case 1:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 50004001, "message": "not scan"})
		case 2:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 50004003, "message": "scanned"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 2000000, "message": "ok", "data": map[string]any{"members": map[string]any{"service_ticket": "st-ok"}}})
		}
	default:
		http.NotFound(w, r)
	}
}

func (f *Fake) pan(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/pan/account/info" {
		_, _ = w.Write([]byte("<html>login</html>"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if st := r.URL.Query().Get("st"); st != "" {
		if st != "st-ok" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "code": "ERR"})
			return
		}
		ck := f.NewSession()
		for _, p := range strings.Split(ck, "; ") {
			k, v, _ := strings.Cut(p, "=")
			http.SetCookie(w, &http.Cookie{Name: k, Value: v, Path: "/", HttpOnly: true})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "code": "OK", "data": map[string]any{"nickname": "测试用户"}})
		return
	}
	if !f.loggedIn(r) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "code": "NOT_LOGIN"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "code": "OK", "data": map[string]any{"nickname": "测试用户"}})
}

// ShareCount 返回未取消的分享数。
func (f *Fake) ShareCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.shares {
		if !s.cancelled {
			n++
		}
	}
	return n
}
