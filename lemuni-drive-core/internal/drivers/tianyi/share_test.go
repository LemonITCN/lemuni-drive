package tianyi

// 分享链接：解析表驱动测试 + 网页版分享接口的模拟服务端（getShareInfoByCodeV2、checkAccessCode、listShareDir、
// SHARE_SAVE 批量任务与冲突处理），覆盖匿名与登录打开、访问码、分页、嵌套目录、重名、单文件分享、分批转存、
// 冲突策略、上限、失效、风控。不含任何真实账号信息。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestShareParse(t *testing.T) {
	p, ok := vfs.LookupShareProvider("tianyi")
	if !ok {
		t.Fatal("没有注册天翼云盘分享")
	}
	cases := []struct {
		in, pwd      string
		ok           bool
		id, password string
	}{
		{"https://cloud.189.cn/t/AbCdEf123456", "", true, "AbCdEf123456", ""},
		{"https://cloud.189.cn/t/AbCdEf123456", "x1y2", true, "AbCdEf123456", "x1y2"},
		{"https://cloud.189.cn/t/AbCdEf123456（访问码：k9k9）", "", true, "AbCdEf123456", "k9k9"},
		{"https://cloud.189.cn/t/AbCdEf123456%EF%BC%88%E8%AE%BF%E9%97%AE%E7%A0%81%EF%BC%9Am3m3%EF%BC%89", "", true, "AbCdEf123456", "m3m3"},
		{"https://cloud.189.cn/web/share?code=AbCdEf123456", "", true, "AbCdEf123456", ""},
		{"https://cloud.189.cn/web/share?code=AbCdEf123456&accessCode=q1q1", "", true, "AbCdEf123456", "q1q1"},
		{"https://h5.cloud.189.cn/share.html#/t/AbCdEf123456", "", true, "AbCdEf123456", ""},
		{"https://m.cloud.189.cn/t/AbCdEf123456/", "", true, "AbCdEf123456", ""},
		{"http://cloud.189.cn/t/AbCdEf123456?pwd=z0z0", "zzzz", true, "AbCdEf123456", "z0z0"},
		{"https://cloud.189.cn/", "", false, "", ""},
		{"https://cloud.189.cn/web/main/", "", false, "", ""},
		{"https://cloud.189.cn/t/", "", false, "", ""},
		{"https://cloud.189.cn/web/share", "", false, "", ""},
		{"https://cloud.189.cn/t/abc", "", false, "", ""},
	}
	for _, c := range cases {
		u, err := url.Parse(c.in)
		if err != nil {
			t.Fatal(err)
		}
		if !vfs.HostMatches(p.Hosts, strings.ToLower(u.Hostname())) {
			t.Errorf("%s：域名没有命中", c.in)
			continue
		}
		ref, ok := p.Parse(u, c.pwd)
		if ok != c.ok {
			t.Errorf("%s：ok=%v，应为 %v", c.in, ok, c.ok)
			continue
		}
		if ok && (ref.ID != c.id || ref.Password != c.password || ref.Provider != "tianyi" || ref.URL != "https://cloud.189.cn/t/"+c.id) {
			t.Errorf("%s：得到 %+v", c.in, ref)
		}
	}
	if vfs.HostMatches(p.Hosts, "e.189.cn") || vfs.HostMatches(p.Hosts, "xcloud.189.cn") {
		t.Error("其他 189 域名不应命中")
	}
}

// ---------- 模拟服务端 ----------

type snode struct {
	id, parent, name string
	dir              bool
	data             []byte
}

type stask struct {
	status  int
	pending []snode
	target  string
	polls   int
}

type sfake struct {
	t     *testing.T
	srv   *httptest.Server
	recv  *fake
	mu    sync.Mutex
	nodes []snode

	gone, verify, needLogin bool
	limit                   int
	creates                 [][]string
	infos                   int
	tasks                   map[string]*stask
	deals                   []int
}

const (
	folderCode = "FolderShare01"
	fileCode   = "FileShare0001"
	folderPwd  = "ab12"
)

func newShareFake(t *testing.T, recv *fake) *sfake {
	f := &sfake{t: t, recv: recv, tasks: map[string]*stask{}}
	f.nodes = []snode{
		{id: "500", parent: "", name: "分享根", dir: true},
		{id: "510", parent: "500", name: "文档", dir: true},
		{id: "511", parent: "510", name: "a.txt", data: []byte("aaa")},
		{id: "512", parent: "510", name: "子目录", dir: true},
		{id: "513", parent: "512", name: "deep.bin", data: []byte("deep")},
		{id: "520", parent: "500", name: "same.txt", data: []byte("one")},
		{id: "521", parent: "500", name: "same.txt", data: []byte("two")},
		{id: "522", parent: "500", name: "c.txt", data: []byte("ccc")},
		{id: "600", parent: "", name: "单个文件.pdf", data: []byte("pdfdata")},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	old := currentShareEndpoints()
	setShareEndpoints(shareEndpoints{Web: f.srv.URL})
	oldB, oldP, oldE := shareBatch, sharePage, taskPollEvery
	shareBatch, sharePage, taskPollEvery = 2, 3, time.Millisecond
	t.Cleanup(func() { setShareEndpoints(old); shareBatch, sharePage, taskPollEvery = oldB, oldP, oldE })
	return f
}

func sok(w http.ResponseWriter, v map[string]any) {
	v["res_code"] = 0
	v["res_message"] = "成功"
	jsonReply(w, 200, v)
}

func sfail(w http.ResponseWriter, code, msg string) {
	jsonReply(w, 200, map[string]any{"res_code": code, "res_message": msg})
}

func (f *sfake) logged(r *http.Request) bool {
	_, err := r.Cookie(loginCookie)
	return err == nil
}

func (f *sfake) node(id string) (snode, bool) {
	for _, n := range f.nodes {
		if n.id == id {
			return n, true
		}
	}
	return snode{}, false
}

func (f *sfake) shareOf(code string) (snode, string, string, bool) {
	switch code {
	case folderCode:
		n, _ := f.node("500")
		return n, "9001", folderPwd, true
	case fileCode:
		n, _ := f.node("600")
		return n, "9002", "", true
	}
	return snode{}, "", "", false
}

func (f *sfake) gate(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case f.verify:
		sfail(w, "InvalidVerifyCode", "请输入验证码")
	case f.needLogin && !f.logged(r):
		jsonReply(w, 200, map[string]any{"errorCode": "InvalidSessionKey", "errorMsg": "用户未登录"})
	case f.gone:
		sfail(w, "ShareExpiredError", "分享已过期")
	default:
		return true
	}
	return false
}

func (f *sfake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = r.ParseForm()
	v := r.Form.Get
	if r.Method == http.MethodGet && v("noCache") == "" {
		sfail(w, "BadRequest", "缺少 noCache")
		return
	}
	switch r.URL.Path {
	case "/api/open/share/getShareInfoByCodeV2.action":
		f.infos++
		if !f.gate(w, r) {
			return
		}
		n, sid, pwd, ok := f.shareOf(v("shareCode"))
		if !ok {
			sfail(w, "ShareNotFound", "分享不存在")
			return
		}
		m := map[string]any{"fileId": n.id, "fileName": n.name, "isFolder": n.dir, "shareMode": 1, "shareDate": 1764554400000,
			"expireType": 1, "creator": map[string]any{"nickName": "分享者"}}
		if !n.dir {
			m["fileSize"] = len(n.data)
		}
		if pwd != "" {
			m["needAccessCode"] = 1
		} else {
			m["shareId"] = json.Number(sid)
		}
		sok(w, m)
	case "/api/open/share/checkAccessCode.action":
		if !f.gate(w, r) {
			return
		}
		_, sid, pwd, ok := f.shareOf(v("shareCode"))
		if !ok {
			sfail(w, "ShareNotFound", "分享不存在")
		} else if pwd != "" && v("accessCode") != pwd {
			sfail(w, "ShareAccessCodeError", "访问码错误")
		} else {
			sok(w, map[string]any{"shareId": json.Number(sid)})
		}
	case "/api/open/share/listShareDir.action":
		if !f.gate(w, r) {
			return
		}
		if v("shareId") != "9001" || v("accessCode") != folderPwd || v("shareDirFileId") != "500" {
			sfail(w, "ShareAccessCodeError", "访问码错误")
			return
		}
		var kids []snode
		for _, n := range f.nodes {
			if n.parent == v("fileId") {
				kids = append(kids, n)
			}
		}
		page, _ := strconv.Atoi(v("pageNum"))
		size, _ := strconv.Atoi(v("pageSize"))
		off := (page - 1) * size
		files, folders := []map[string]any{}, []map[string]any{}
		for _, n := range kids[min(off, len(kids)):min(off+size, len(kids))] {
			m := map[string]any{"id": json.Number(n.id), "name": n.name, "lastOpTime": "2026-12-01 10:00:00", "parentId": n.parent}
			if n.dir {
				folders = append(folders, m)
			} else {
				m["size"] = len(n.data)
				m["md5"] = md5Upper(n.data)
				files = append(files, m)
			}
		}
		sok(w, map[string]any{"fileListAO": map[string]any{"count": len(kids), "fileList": files, "folderList": folders}})
	case "/api/open/batch/createBatchTask.action":
		if v("type") != "SHARE_SAVE" {
			sfail(w, "BadRequest", "type")
			return
		}
		if !f.logged(r) {
			jsonReply(w, 200, map[string]any{"errorCode": "InvalidSessionKey", "errorMsg": "用户未登录"})
			return
		}
		if !f.gate(w, r) {
			return
		}
		var list []struct {
			FileID   string `json:"fileId"`
			FileName string `json:"fileName"`
			IsFolder int    `json:"isFolder"`
		}
		_ = json.Unmarshal([]byte(v("taskInfos")), &list)
		if len(list) == 0 || (v("shareId") != "9001" && v("shareId") != "9002") {
			sfail(w, "BadRequest", "参数错误")
			return
		}
		if f.limit > 0 && len(list) > f.limit {
			sfail(w, "ShareDumpFileOverload", "转存文件数超过上限")
			return
		}
		task := &stask{status: 4, target: v("targetFolderId")}
		var ids []string
		for _, it := range list {
			ids = append(ids, it.FileID)
			n, ok := f.node(it.FileID)
			if !ok || n.name != it.FileName {
				sfail(w, "FileNotFound", "文件不存在")
				return
			}
			if _, exists := f.recv.disk.Child(task.target, n.name); exists {
				task.status = 2
				task.pending = append(task.pending, n)
				continue
			}
			if err := f.copyTo(n, task.target); err != nil {
				sfail(w, "InternalError", err.Error())
				return
			}
		}
		f.creates = append(f.creates, ids)
		id := strconv.Itoa(len(f.tasks) + 1)
		f.tasks[id] = task
		sok(w, map[string]any{"taskId": id})
	case "/api/open/batch/checkBatchTask.action":
		t, ok := f.tasks[v("taskId")]
		if !ok || v("type") != "SHARE_SAVE" {
			sfail(w, "BadRequest", "任务不存在")
			return
		}
		// 第一次轮询返回进行中
		t.polls++
		st := t.status
		if t.polls == 1 && st == 4 {
			st = 3
		}
		sok(w, map[string]any{"taskId": v("taskId"), "taskStatus": st, "failedCount": 0})
	case "/api/open/batch/getConflictTaskInfo.action":
		t := f.tasks[v("taskId")]
		var infos []map[string]any
		for _, n := range t.pending {
			infos = append(infos, map[string]any{"fileId": n.id, "fileName": n.name, "isFolder": map[bool]int{true: 1, false: 0}[n.dir], "isConflict": 1})
		}
		sok(w, map[string]any{"taskId": v("taskId"), "taskInfos": infos})
	case "/api/open/batch/manageBatchTask.action":
		t := f.tasks[v("taskId")]
		var infos []map[string]any
		_ = json.Unmarshal([]byte(v("taskInfos")), &infos)
		for _, it := range infos {
			way := int(it["dealWay"].(float64))
			f.deals = append(f.deals, way)
			n, _ := f.node(it["fileId"].(string))
			switch way {
			case 2:
				f.recv.disk.AutoRename = true
				_ = f.copyTo(n, t.target)
				f.recv.disk.AutoRename = false
			case 3:
				if old, ok := f.recv.disk.Child(t.target, n.name); ok {
					_ = f.recv.disk.Delete(old.ID)
				}
				_ = f.copyTo(n, t.target)
			}
		}
		t.status, t.pending = 4, nil
		sok(w, map[string]any{})
	default:
		http.NotFound(w, r)
	}
}

func (f *sfake) copyTo(n snode, parent string) error {
	if !n.dir {
		_, err := f.recv.disk.CreateFile(parent, n.name, n.data, false)
		return err
	}
	d, err := f.recv.disk.Mkdir(parent, n.name)
	if err != nil {
		return err
	}
	for _, c := range f.nodes {
		if c.parent == n.id {
			if err := f.copyTo(c, d.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---------- 测试 ----------

func ref(code, pwd string) vfs.ShareRef {
	return vfs.ShareRef{Provider: "tianyi", URL: "https://cloud.189.cn/t/" + code, ID: code, Password: pwd}
}

func listAll(t *testing.T, s vfs.ShareSession, dir string) []vfs.ShareEntry {
	t.Helper()
	var out []vfs.ShareEntry
	cursor := ""
	for i := 0; ; i++ {
		es, next, err := s.List(context.Background(), dir, cursor)
		if err != nil {
			t.Fatalf("List %s: %v", dir, err)
		}
		out = append(out, es...)
		if next == "" {
			return out
		}
		if i > 20 {
			t.Fatal("分页没有结束")
		}
		cursor = next
	}
}

func TestShareAnonymousBrowse(t *testing.T) {
	f := newFake(t)
	sf := newShareFake(t, f)
	p, _ := vfs.LookupShareProvider("tianyi")
	deps := vfs.Deps{HTTPClient: sf.srv.Client()}
	ctx := context.Background()
	if _, err := p.OpenAnonymous(ctx, ref(folderCode, ""), deps); !errors.Is(err, vfs.ErrSharePassword) {
		t.Fatalf("没有访问码：%v", err)
	}
	if _, err := p.OpenAnonymous(ctx, ref(folderCode, "zzzz"), deps); !errors.Is(err, vfs.ErrSharePassword) {
		t.Fatalf("访问码错误：%v", err)
	}
	s, err := p.OpenAnonymous(ctx, ref(folderCode, folderPwd), deps)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Anonymous() || s.Info().Title != "分享根" || s.Info().Owner != "分享者" || s.Info().Created == nil || s.Info().Expires != nil {
		t.Fatalf("分享信息：%+v", s.Info())
	}
	if st, ok := s.(interface{ String() string }); !ok || strings.Contains(st.String(), folderPwd) {
		t.Fatal("会话的字符串形式不应包含访问码")
	}
	root := listAll(t, s, "/")
	var paths []string
	for _, e := range root {
		paths = append(paths, e.Path)
	}
	if want := []string{"/文档", "/same.txt", "/same.txt (2)", "/c.txt"}; !slices.Equal(paths, want) {
		t.Fatalf("根目录：%v，应为 %v", paths, want)
	}
	if !root[0].IsDir || root[0].Size != -1 || root[3].Size != 3 || root[3].Hashes[vfs.HashMD5] == "" || root[3].ModTime.IsZero() {
		t.Fatalf("条目字段：%+v", root)
	}
	if again := listAll(t, s, "/"); again[2].Path != "/same.txt (2)" || again[2].ID != "521" {
		t.Fatalf("重名编号不稳定：%+v", again[2])
	}
	listAll(t, s, "/文档")
	if deep := listAll(t, s, "/文档/子目录"); len(deep) != 1 || deep[0].Path != "/文档/子目录/deep.bin" {
		t.Fatalf("嵌套目录：%+v", deep)
	}
	if _, _, err := s.List(ctx, "/没列过", ""); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("没列过的目录：%v", err)
	}
	// 单文件分享（公开，不需要访问码）
	one, err := p.OpenAnonymous(ctx, ref(fileCode, ""), deps)
	if err != nil {
		t.Fatal(err)
	}
	es := listAll(t, one, "/")
	if len(es) != 1 || es[0].Path != "/单个文件.pdf" || es[0].Size != 7 || one.Info().FileCount != 1 || one.Info().TotalSize != 7 {
		t.Fatalf("单文件分享：%+v %+v", es, one.Info())
	}
}

func TestShareErrors(t *testing.T) {
	f := newFake(t)
	sf := newShareFake(t, f)
	p, _ := vfs.LookupShareProvider("tianyi")
	deps := vfs.Deps{HTTPClient: sf.srv.Client()}
	ctx := context.Background()
	if _, err := p.OpenAnonymous(ctx, ref("NoSuchShare99", ""), deps); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Errorf("不存在：%v", err)
	}
	sf.gone = true
	if _, err := p.OpenAnonymous(ctx, ref(folderCode, folderPwd), deps); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Errorf("过期：%v", err)
	}
	sf.gone, sf.verify = false, true
	n := sf.infos
	_, err := p.OpenAnonymous(ctx, ref(folderCode, folderPwd), deps)
	if !errors.Is(err, vfs.ErrVerificationRequired) || sf.infos != n+1 {
		t.Errorf("风控（不应重试）：%v，请求 %d 次", err, sf.infos-n)
	}
	if err != nil && strings.Contains(err.Error(), folderPwd) {
		t.Error("错误说明带了访问码")
	}
	sf.verify, sf.needLogin = false, true
	if _, err := p.OpenAnonymous(ctx, ref(folderCode, folderPwd), deps); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("要求登录时匿名打开：%v", err)
	}
	for _, c := range []struct {
		code, msg string
		want      error
	}{
		{"InsufficientStorageSpace", "", vfs.ErrQuotaExceeded},
		{"ShareAuditNotPass", "", vfs.ErrShareUnavailable},
		{"TooManyRequests", "", vfs.ErrRateLimited},
		{"InvalidSessionKey", "", vfs.ErrAuthExpired},
		{"InternalError", "服务器错误", vfs.ErrUnavailable},
	} {
		if got := classifyShare(c.code, c.msg, 200, false); !errors.Is(got, c.want) {
			t.Errorf("%s %q → %v，应为 %v", c.code, c.msg, got, c.want)
		}
	}
}

func TestShareSave(t *testing.T) {
	f := newFake(t)
	sf := newShareFake(t, f)
	sf.needLogin = true // 只能登录后看
	ctx := context.Background()
	st := openTest(t, f, f.cookie())
	s, err := st.(vfs.ShareOpener).OpenShare(ctx, ref(folderCode, folderPwd))
	if err != nil {
		t.Fatal(err)
	}
	if s.Anonymous() {
		t.Fatal("用存储打开不应是匿名")
	}
	root := listAll(t, s, "/")
	sub := listAll(t, s, "/文档")
	if err := st.Mkdir(ctx, "/收到"); err != nil {
		t.Fatal(err)
	}
	if pg, err := st.List(ctx, "/收到", vfs.ListOptions{}); err != nil || len(pg.Entries) != 0 {
		t.Fatalf("目标目录应为空：%v", err)
	}
	var last [2]int
	res, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{
		Entries: []vfs.ShareEntry{root[0], sub[0], root[1], root[3]}, DstDir: "/收到",
		Progress: func(d, n int) { last = [2]int{d, n} }})
	if err != nil {
		t.Fatal(err)
	}
	if len(sf.creates) != 2 || len(sf.creates[0]) != 2 || len(sf.creates[1]) != 1 {
		t.Fatalf("应分两批（2 + 1）：%v", sf.creates)
	}
	if len(res.Saved) != 3 || last != [2]int{3, 3} {
		t.Fatalf("结果：%+v 进度 %v", res, last)
	}
	pg, err := st.List(ctx, "/收到", vfs.ListOptions{})
	if err != nil || len(pg.Entries) != 3 {
		t.Fatalf("转存后列表（缓存应失效）：%+v %v", pg.Entries, err)
	}
	if e, err := st.Stat(ctx, "/收到/文档/子目录/deep.bin"); err != nil || e.Size != 4 {
		t.Fatalf("嵌套目录：%v %v", e, err)
	}
	// 重名的第二个 same.txt：网盘冲突，按 rename 保留两者
	res, err = st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{root[2]}, DstDir: "/收到"})
	if err != nil || res.Note == "" || !slices.Equal(sf.deals, []int{2}) {
		t.Fatalf("rename：%+v %v deals=%v", res, err, sf.deals)
	}
	one := []vfs.ShareEntry{root[3]}
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到", Conflict: "error"}); !errors.Is(err, vfs.ErrExist) {
		t.Fatalf("error 策略：%v", err)
	}
	if res, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到", Conflict: "skip"}); err != nil || len(res.Skipped) != 1 {
		t.Fatalf("skip：%+v %v", res, err)
	}
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到", Conflict: "overwrite"}); err != nil || sf.deals[len(sf.deals)-1] != 3 {
		t.Fatalf("overwrite：%v deals=%v", err, sf.deals)
	}
	// 匿名会话（单文件分享）也能用本账号转存
	sf.needLogin = false
	p, _ := vfs.LookupShareProvider("tianyi")
	anon, err := p.OpenAnonymous(ctx, ref(fileCode, ""), vfs.Deps{HTTPClient: sf.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, anon, vfs.ShareSaveOptions{Entries: listAll(t, anon, "/"), DstDir: "/"}); err != nil {
		t.Fatal(err)
	}
	if e, err := st.Stat(ctx, "/单个文件.pdf"); err != nil || e.Size != 7 {
		t.Fatalf("单文件转存：%v", err)
	}
	sf.limit = 1
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: root[1:3], DstDir: "/"}); !errors.Is(err, vfs.ErrQuotaExceeded) {
		t.Fatalf("上限：%v", err)
	}
	sf.limit, sf.gone = 0, true
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/"}); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Fatalf("失效：%v", err)
	}
}
