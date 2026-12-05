package pan123

// 分享链接：解析表驱动测试 + 网页版分享接口的模拟服务端（share/get、file/copy/save 与任务轮询、user/info），
// 覆盖匿名与登录打开、提取码、分页、嵌套目录、重名、分批转存、异步任务、冲突策略、上限、失效、风控。不含任何真实账号信息。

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
	p, ok := vfs.LookupShareProvider("pan123")
	if !ok {
		t.Fatal("没有注册 123 云盘分享")
	}
	cases := []struct {
		in, pwd      string
		ok           bool
		id, password string
	}{
		{"https://www.123pan.com/s/abcd-EfGh1", "", true, "abcd-EfGh1", ""},
		{"https://www.123pan.com/s/abcd-EfGh1?pwd=x1y2", "", true, "abcd-EfGh1", "x1y2"},
		{"https://www.123pan.com/s/abcd-EfGh1.html", "q9q9", true, "abcd-EfGh1", "q9q9"},
		{"https://www.123pan.com/s/abcd-EfGh1?%E6%8F%90%E5%8F%96%E7%A0%81:Ab12", "", true, "abcd-EfGh1", "Ab12"},
		{"https://www.123pan.com/s/abcd-EfGh1?提取码：Zz98", "", true, "abcd-EfGh1", "Zz98"},
		{"https://123pan.com/s/abcd-EfGh1/", "", true, "abcd-EfGh1", ""},
		{"https://www.123pan.cn/s/T9X8-a7b6c", "", true, "T9X8-a7b6c", ""},
		{"https://www.123684.com/s/T9X8-a7b6c?pwd=k3k3", "", true, "T9X8-a7b6c", "k3k3"},
		{"https://www.123865.com/s/T9X8-a7b6c", "", true, "T9X8-a7b6c", ""},
		{"https://www.123912.com/s/T9X8-a7b6c?password=m4m4", "", true, "T9X8-a7b6c", "m4m4"},
		{"https://123912.com/s/T9X8_a7b6c#", "", true, "T9X8_a7b6c", ""},
		{"https://www.123pan.com/s/abcd-EfGh1?pwd=x1y2", "zzzz", true, "abcd-EfGh1", "x1y2"}, // 地址里的优先
		{"https://1814435971.share.123pan.cn/s/abcd-EfGh1?pwd=r5r5", "", true, "abcd-EfGh1", "r5r5"},
		{"https://1814435971.mshare.123pan.cn/s/abcd-EfGh1", "", true, "abcd-EfGh1", ""},
		{"https://www.123pan.com/ps/abcd-EfGh1", "", true, "abcd-EfGh1", ""},
		{"https://www.123pan.com/", "", false, "", ""},
		{"https://www.123pan.com/s/", "", false, "", ""},
		{"https://www.123pan.com/s/a", "", false, "", ""},
		{"https://www.123pan.com/vip", "", false, "", ""},
		{"https://www.123pan.com/s/有中文", "", false, "", ""},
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
		if ok && (ref.ID != c.id || ref.Password != c.password || ref.Provider != "pan123" || ref.URL != "https://www.123pan.com/s/"+c.id) {
			t.Errorf("%s：得到 %+v", c.in, ref)
		}
	}
	for _, h := range []string{"www.123pan.com", "123pan.com", "www.123684.com", "123865.com", "www.123912.com", "123pan.cn"} {
		if !vfs.HostMatches(p.Hosts, h) {
			t.Errorf("域名 %s 应命中", h)
		}
	}
	if vfs.HostMatches(p.Hosts, "x123pan.com") {
		t.Error("x123pan.com 不应命中")
	}
}

// ---------- 模拟服务端 ----------

type snode struct {
	id, parent, name string
	dir              bool
	data             []byte
}

type sfake struct {
	t     *testing.T
	srv   *httptest.Server
	recv  *fake
	mu    sync.Mutex
	nodes []snode
	key   string
	pwd   string

	gone, verify bool
	limit        int
	copies       [][]string
	levels       []int
	gets         int
	tasks        map[string]int // 任务 ID → 剩余轮询次数
	users        map[string]string
}

func newShareFake(t *testing.T, recv *fake) *sfake {
	f := &sfake{t: t, recv: recv, key: "abcd-Test1", pwd: "ab12", tasks: map[string]int{}, users: map[string]string{"webtok-1": "1001", "webtok-2": "2002"}}
	f.nodes = []snode{
		{id: "10", parent: "0", name: "文档", dir: true},
		{id: "11", parent: "10", name: "a.txt", data: []byte("aaa")},
		{id: "12", parent: "10", name: "子目录", dir: true},
		{id: "13", parent: "12", name: "deep.bin", data: []byte("deep")},
		{id: "20", parent: "0", name: "same.txt", data: []byte("one")},
		{id: "21", parent: "0", name: "same.txt", data: []byte("two")},
		{id: "22", parent: "0", name: "c.txt", data: []byte("ccc")},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	old := currentShareEndpoints()
	setShareEndpoints(shareEndpoints{Web: f.srv.URL + "/api"})
	oldB, oldP, oldE := shareBatch, sharePage, copyPollEvery
	shareBatch, sharePage, copyPollEvery = 2, 3, time.Millisecond
	t.Cleanup(func() { setShareEndpoints(old); shareBatch, sharePage, copyPollEvery = oldB, oldP, oldE })
	return f
}

func sreply(w http.ResponseWriter, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": msg, "data": data})
}

func (f *sfake) uid(r *http.Request) string {
	return f.users[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
}

func (f *sfake) check(w http.ResponseWriter, key, pwd string) bool {
	switch {
	case f.verify:
		sreply(w, 5000, "操作过于异常，请完成人机验证", nil)
	case key != f.key:
		sreply(w, 5103, "分享码错误或者分享地址错误", nil)
	case pwd == "":
		sreply(w, 5104, "请输入提取码", nil)
	case !strings.EqualFold(pwd, f.pwd):
		sreply(w, 5105, "提取码错误", nil)
	default:
		return true
	}
	return false
}

func (f *sfake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("platform") != "web" {
		sreply(w, 400, "缺少 platform", nil)
		return
	}
	q := r.URL.Query().Get
	switch r.URL.Path {
	case "/api/user/info":
		if u := f.uid(r); u != "" {
			sreply(w, 0, "ok", map[string]any{"UID": json.Number(u), "Nickname": "测试"})
		} else {
			sreply(w, 401, "token is expired", nil)
		}
	case "/api/share/get":
		f.gets++
		if !f.check(w, q("shareKey"), q("SharePwd")) {
			return
		}
		if f.gone {
			sreply(w, 0, "ok", map[string]any{"Expired": true, "InfoList": []any{}, "Next": "-1"})
			return
		}
		var kids []snode
		for _, n := range f.nodes {
			if n.parent == q("ParentFileId") {
				kids = append(kids, n)
			}
		}
		page, _ := strconv.Atoi(q("Page"))
		lim, _ := strconv.Atoi(q("limit"))
		off := (page - 1) * lim
		end := min(off+lim, len(kids))
		list := []map[string]any{}
		for _, n := range kids[min(off, len(kids)):end] {
			typ := 0
			if n.dir {
				typ = 1
			}
			list = append(list, map[string]any{"FileId": json.Number(n.id), "FileName": n.name, "Type": typ, "Size": len(n.data),
				"Etag": strings.Repeat("a", 32), "UpdateAt": "2026-12-01T10:00:00+08:00"})
		}
		next := "-1"
		if end < len(kids) {
			next = strconv.Itoa(end)
		}
		sreply(w, 0, "ok", map[string]any{"InfoList": list, "Next": next, "Expired": false})
	case "/api/restful/goapi/v1/file/copy/save":
		if f.uid(r) == "" {
			sreply(w, 401, "token is expired", nil)
			return
		}
		var b struct {
			FileList []struct {
				FileID       json.Number `json:"fileID"`
				ParentFileID json.Number `json:"parentFileID"`
				FileName     string      `json:"fileName"`
				Etag         string      `json:"etag"`
			} `json:"fileList"`
			ShareKey     string `json:"shareKey"`
			SharePwd     string `json:"sharePwd"`
			CurrentLevel *int   `json:"currentLevel"`
		}
		if json.NewDecoder(r.Body).Decode(&b) != nil || len(b.FileList) == 0 {
			sreply(w, 400, "参数错误", nil)
			return
		}
		if b.CurrentLevel == nil {
			sreply(w, 400, "缺少 currentLevel", nil)
			return
		}
		f.levels = append(f.levels, *b.CurrentLevel)
		if !f.check(w, b.ShareKey, b.SharePwd) {
			return
		}
		if f.gone {
			sreply(w, 5106, "分享已失效", nil)
			return
		}
		if f.limit > 0 && len(b.FileList) > f.limit {
			// 网页版：任务照常创建，轮询时返回 errorCode 5082
			id := strconv.Itoa(9000 + len(f.tasks))
			f.tasks[id] = -1
			sreply(w, 0, "ok", map[string]any{"taskID": id})
			return
		}
		var ids []string
		for _, it := range b.FileList {
			ids = append(ids, it.FileID.String())
			n, ok := f.find(it.FileID.String())
			if !ok || it.Etag == "" || it.FileName != n.name {
				sreply(w, 400, "文件不存在", nil)
				return
			}
			if err := f.copyTo(n, it.ParentFileID.String()); err != nil {
				sreply(w, 400, err.Error(), nil)
				return
			}
		}
		f.copies = append(f.copies, ids)
		id := strconv.Itoa(len(f.copies))
		f.tasks[id] = 2
		sreply(w, 0, "ok", map[string]any{"taskID": json.Number(id)})
	case "/api/restful/goapi/v1/file/copy/save/get":
		id := q("taskID")
		left, ok := f.tasks[id]
		switch {
		case !ok:
			sreply(w, 400, "任务不存在", nil)
		case left < 0:
			sreply(w, 0, "ok", map[string]any{"status": 3, "errorCode": 5082, "reason": ""})
		case left > 0:
			f.tasks[id] = left - 1
			sreply(w, 0, "ok", map[string]any{"status": left % 2})
		default:
			sreply(w, 0, "ok", map[string]any{"status": 2})
		}
	default:
		http.NotFound(w, r)
	}
}

func (f *sfake) find(id string) (snode, bool) {
	for _, n := range f.nodes {
		if n.id == id {
			return n, true
		}
	}
	return snode{}, false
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

func ref(key, pwd string) vfs.ShareRef {
	return vfs.ShareRef{Provider: "pan123", URL: "https://www.123pan.com/s/" + key, ID: key, Password: pwd}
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

func shareStorage(t *testing.T, f *fake, token, uid string) vfs.Storage {
	t.Helper()
	st, _ := openTest(t, f, vfs.Config{"client_id": testClientID, "client_secret": testClientSecret, "web_token": token, "uid": uid})
	return st
}

func TestShareAnonymousBrowse(t *testing.T) {
	f := newFake(t)
	sf := newShareFake(t, f)
	p, _ := vfs.LookupShareProvider("pan123")
	deps := vfs.Deps{HTTPClient: sf.srv.Client()}
	ctx := context.Background()
	if _, err := p.OpenAnonymous(ctx, ref(sf.key, ""), deps); !errors.Is(err, vfs.ErrSharePassword) {
		t.Fatalf("没有提取码：%v", err)
	}
	if _, err := p.OpenAnonymous(ctx, ref(sf.key, "zzzz"), deps); !errors.Is(err, vfs.ErrSharePassword) {
		t.Fatalf("提取码错误：%v", err)
	}
	s, err := p.OpenAnonymous(ctx, ref(sf.key, "AB12"), deps) // 提取码不区分大小写
	if err != nil {
		t.Fatal(err)
	}
	if !s.Anonymous() || s.Info().FileCount != -1 || s.Info().TotalSize != -1 {
		t.Fatalf("分享信息：%+v", s.Info())
	}
	if st, ok := s.(interface{ String() string }); !ok || strings.Contains(st.String(), "AB12") {
		t.Fatal("会话的字符串形式不应包含提取码")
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
	if again := listAll(t, s, "/"); again[2].Path != "/same.txt (2)" || again[2].ID != "21" {
		t.Fatalf("重名编号不稳定：%+v", again[2])
	}
	listAll(t, s, "/文档")
	deep := listAll(t, s, "/文档/子目录")
	if len(deep) != 1 || deep[0].Path != "/文档/子目录/deep.bin" {
		t.Fatalf("嵌套目录：%+v", deep)
	}
	if _, _, err := s.List(ctx, "/没列过", ""); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("没列过的目录：%v", err)
	}
}

func TestShareErrors(t *testing.T) {
	f := newFake(t)
	sf := newShareFake(t, f)
	p, _ := vfs.LookupShareProvider("pan123")
	deps := vfs.Deps{HTTPClient: sf.srv.Client()}
	ctx := context.Background()
	if _, err := p.OpenAnonymous(ctx, ref("nope-0000", "ab12"), deps); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Errorf("不存在：%v", err)
	}
	sf.gone = true
	if _, err := p.OpenAnonymous(ctx, ref(sf.key, sf.pwd), deps); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Errorf("过期：%v", err)
	}
	sf.gone, sf.verify = false, true
	n := sf.gets
	_, err := p.OpenAnonymous(ctx, ref(sf.key, sf.pwd), deps)
	if !errors.Is(err, vfs.ErrVerificationRequired) || sf.gets != n+1 {
		t.Errorf("风控（不应重试）：%v，请求 %d 次", err, sf.gets-n)
	}
	if err != nil && strings.Contains(err.Error(), sf.pwd) {
		t.Error("错误说明带了提取码")
	}
	for _, c := range []struct {
		code int64
		msg  string
		anon bool
		want error
	}{
		{429, "", false, vfs.ErrRateLimited},
		{0, "操作频繁，请稍后再试", false, vfs.ErrRateLimited},
		{0, "空间不足", false, vfs.ErrQuotaExceeded},
		{0, "该分享已被取消", false, vfs.ErrShareUnavailable},
		{401, "token is expired", false, vfs.ErrAuthExpired},
		{401, "请登录", true, vfs.ErrNotSupported},
		{1, "未知", false, vfs.ErrUnavailable},
	} {
		if got := classifyShare(c.code, 200, c.msg, c.anon); !errors.Is(got, c.want) {
			t.Errorf("%d %q → %v，应为 %v", c.code, c.msg, got, c.want)
		}
	}
}

func TestShareSave(t *testing.T) {
	f := newFake(t)
	sf := newShareFake(t, f)
	ctx := context.Background()

	// 没有网页登录令牌：能浏览，不能转存
	st := shareStorage(t, f, "", "1001")
	s, err := st.(vfs.ShareOpener).OpenShare(ctx, ref(sf.key, sf.pwd))
	if err != nil || !s.Anonymous() {
		t.Fatalf("没有网页令牌也应能浏览：%v", err)
	}
	root := listAll(t, s, "/")
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: root[:1], DstDir: "/"}); !errors.Is(err, vfs.ErrNotSupported) ||
		!strings.Contains(err.Error(), "网页登录令牌") {
		t.Fatalf("没有网页令牌转存：%v", err)
	}
	// 别的账号的令牌 / 失效的令牌
	st = shareStorage(t, f, "Bearer webtok-2", "1001")
	if _, err := st.(vfs.ShareOpener).OpenShare(ctx, ref(sf.key, sf.pwd)); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("账号不一致：%v", err)
	}
	st = shareStorage(t, f, "webtok-x", "1001")
	if _, err := st.(vfs.ShareOpener).OpenShare(ctx, ref(sf.key, sf.pwd)); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("令牌失效：%v", err)
	}

	st = shareStorage(t, f, "Bearer webtok-1", "1001")
	s, err = st.(vfs.ShareOpener).OpenShare(ctx, ref(sf.key, sf.pwd))
	if err != nil || s.Anonymous() {
		t.Fatalf("登录打开：%v", err)
	}
	root = listAll(t, s, "/")
	sub := listAll(t, s, "/文档")
	if err := st.Mkdir(ctx, "/收到"); err != nil {
		t.Fatal(err)
	}
	if pg, err := st.List(ctx, "/收到", vfs.ListOptions{}); err != nil || len(pg.Entries) != 0 {
		t.Fatalf("目标目录应为空：%v", err)
	}
	var last [2]int
	res, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{
		Entries: []vfs.ShareEntry{root[0], sub[0], root[1], root[2], root[3]}, DstDir: "/收到",
		Progress: func(d, n int) { last = [2]int{d, n} }})
	if err != nil {
		t.Fatal(err)
	}
	if len(sf.copies) != 2 || len(sf.copies[0]) != 2 || len(sf.copies[1]) != 2 || !slices.Equal(sf.levels, []int{0, 0}) {
		t.Fatalf("应分两批各 2 个（根目录层级 0）：%v %v", sf.copies, sf.levels)
	}
	if len(res.Saved) != 4 || last != [2]int{4, 4} {
		t.Fatalf("结果：%+v 进度 %v", res, last)
	}
	pg, err := st.List(ctx, "/收到", vfs.ListOptions{})
	if err != nil || len(pg.Entries) != 4 {
		t.Fatalf("转存后列表（缓存应失效）：%+v %v", pg.Entries, err)
	}
	if e, err := st.Stat(ctx, "/收到/文档/子目录/deep.bin"); err != nil || e.Size != 4 {
		t.Fatalf("嵌套目录：%v %v", e, err)
	}
	// 子目录里的条目：currentLevel=1
	deep := listAll(t, s, "/文档/子目录")
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{deep[0], root[3]}, DstDir: "/"}); err != nil {
		t.Fatal(err)
	}
	if got := sf.levels[len(sf.levels)-2:]; !slices.Equal(got, []int{0, 1}) {
		t.Fatalf("根目录与子目录的条目应分开提交：%v", sf.levels)
	}
	one := []vfs.ShareEntry{root[3]}
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到", Conflict: "error"}); !errors.Is(err, vfs.ErrExist) {
		t.Fatalf("error 策略：%v", err)
	}
	if res, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到", Conflict: "skip"}); err != nil || len(res.Skipped) != 1 {
		t.Fatalf("skip 策略：%+v %v", res, err)
	}
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到", Conflict: "overwrite"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("overwrite：%v", err)
	}
	if res, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到"}); err != nil || res.Note == "" {
		t.Fatalf("rename：%+v %v", res, err)
	}
	if e, err := st.Stat(ctx, "/收到/c(1).txt"); err != nil || e.Size != 3 {
		t.Fatalf("网盘应自动改名：%v", err)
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
