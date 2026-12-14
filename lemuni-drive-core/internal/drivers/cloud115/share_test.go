package cloud115

// 分享链接：解析表驱动测试 + 网页版分享接口的模拟服务端（share/snap、share/receive、my.115.com 账号），
// 覆盖匿名与登录打开、访问码、分页、嵌套目录、重名、分批转存、冲突策略、上限、失效、风控。不含任何真实账号信息。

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

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestShareParse(t *testing.T) {
	p, ok := vfs.LookupShareProvider("cloud115")
	if !ok {
		t.Fatal("没有注册 115 分享")
	}
	cases := []struct {
		in, pwd      string
		ok           bool
		id, password string
	}{
		{"https://115.com/s/sw3abcd1234?password=ab12", "", true, "sw3abcd1234", "ab12"},
		{"https://115.com/s/sw3abcd1234?password=ab12#", "", true, "sw3abcd1234", "ab12"},
		{"https://115cdn.com/s/swzxyw98765?password=x9y8", "", true, "swzxyw98765", "x9y8"},
		{"https://anxia.com/s/swq1w2e3r4t", "zz11", true, "swq1w2e3r4t", "zz11"},
		{"https://www.115.com/s/sw3abcd1234/", "", true, "sw3abcd1234", ""},
		{"http://115.com/s/sw3abcd1234?pwd=pp99", "", true, "sw3abcd1234", "pp99"},
		{"https://115.com/s/sw3abcd1234#?password=hh77", "", true, "sw3abcd1234", "hh77"},
		{"https://115.com/?share_code=sw3abcd1234&receive_code=k1k2", "", true, "sw3abcd1234", "k1k2"},
		{"https://115.com/s/sw3abcd1234?password=ab12", "zzzz", true, "sw3abcd1234", "ab12"}, // 地址里的优先
		{"https://115.com/", "", false, "", ""},
		{"https://115.com/?cid=0&offset=0", "", false, "", ""},
		{"https://115.com/s/", "", false, "", ""},
		{"https://115.com/s/有中文", "", false, "", ""},
		{"https://webapi.115.com/files?cid=0", "", false, "", ""},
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
		if !ok {
			continue
		}
		if ref.ID != c.id || ref.Password != c.password || ref.Provider != "cloud115" || ref.URL != "https://115.com/s/"+c.id {
			t.Errorf("%s：得到 %+v", c.in, ref)
		}
	}
	for _, h := range []string{"115.com", "www.115.com", "115cdn.com", "anxia.com"} {
		if !vfs.HostMatches(p.Hosts, h) {
			t.Errorf("域名 %s 应命中", h)
		}
	}
	if vfs.HostMatches(p.Hosts, "a115.com") {
		t.Error("a115.com 不应命中")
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
	recv  *fake // 转存目标（主模拟服务端的网盘）
	mu    sync.Mutex
	nodes []snode
	code  string
	pwd   string
	// 状态开关
	gone, verify, needLogin bool
	limit                   int // 单次转存上限（0 不限）
	receives                [][]string
	snaps                   int
	users                   map[string]string // Cookie 里的 UID → 账号 ID
	// extra 先于内置接口处理请求（返回 true 表示已处理），myshare_test.go 用它模拟「我的分享」接口。
	extra func(w http.ResponseWriter, r *http.Request) bool
}

func newShareFake(t *testing.T, recv *fake) *sfake {
	f := &sfake{t: t, recv: recv, code: "swtest12345", pwd: "ab12", users: map[string]string{"1001_a": "1001", "2002_b": "2002"}}
	f.nodes = []snode{
		{id: "10", parent: "0", name: "文档", dir: true},
		{id: "11", parent: "10", name: "a.txt", data: []byte("aaa")},
		{id: "12", parent: "10", name: "子目录", dir: true},
		{id: "13", parent: "12", name: "deep.bin", data: []byte("deep")},
		{id: "20", parent: "0", name: "same.txt", data: []byte("one")},
		{id: "21", parent: "0", name: "same.txt", data: []byte("two")},
		{id: "22", parent: "0", name: "c.txt", data: []byte("ccc")},
		{id: "23", parent: "0", name: "bad\x01/name", data: []byte("x")},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	old := currentShareEndpoints()
	setShareEndpoints(shareEndpoints{WebAPI: f.srv.URL + "/web", My: f.srv.URL + "/my"})
	oldB, oldP := shareBatch, sharePage
	shareBatch, sharePage = 2, 3
	recv.disk.AutoRename = true // 115 允许同名；模拟里用自动改名代替
	t.Cleanup(func() { setShareEndpoints(old); shareBatch, sharePage = oldB, oldP })
	return f
}

func sreply(w http.ResponseWriter, ok bool, errno int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"state": ok, "errno": errno, "error": msg, "data": data})
}

func (f *sfake) uid(r *http.Request) string {
	c, err := r.Cookie("UID")
	if err != nil {
		return ""
	}
	return f.users[c.Value]
}

func (f *sfake) check(w http.ResponseWriter, r *http.Request, code, pwd string) bool {
	switch {
	case f.verify:
		sreply(w, false, 911, "请验证账号", nil)
	case code != f.code:
		sreply(w, false, 4100009, "分享链接不存在", nil)
	case f.gone:
		sreply(w, false, 4100010, "分享已取消", nil)
	case f.needLogin && f.uid(r) == "":
		sreply(w, false, 990001, "请先登录", nil)
	case pwd == "":
		sreply(w, false, 4100012, "请输入访问码", nil)
	case pwd != f.pwd:
		sreply(w, false, 4100013, "访问码错误", nil)
	default:
		return true
	}
	return false
}

func (f *sfake) children(id string) []snode {
	var out []snode
	for _, n := range f.nodes {
		if n.parent == id {
			out = append(out, n)
		}
	}
	return out
}

func (f *sfake) find(id string) (snode, bool) {
	for _, n := range f.nodes {
		if n.id == id {
			return n, true
		}
	}
	return snode{}, false
}

func (f *sfake) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = r.ParseForm()
	v := r.Form.Get
	if f.extra != nil && f.extra(w, r) {
		return
	}
	switch r.URL.Path {
	case "/my/":
		if u := f.uid(r); u != "" {
			sreply(w, true, 0, "", map[string]any{"user_id": u, "user_name": "测试"})
		} else {
			sreply(w, false, 990001, "请先登录", nil)
		}
	case "/web/share/snap":
		f.snaps++
		if !f.check(w, r, v("share_code"), v("receive_code")) {
			return
		}
		cid := v("cid")
		if cid == "" {
			cid = "0"
		}
		kids := f.children(cid)
		off, _ := strconv.Atoi(v("offset"))
		lim, _ := strconv.Atoi(v("limit"))
		end := min(off+lim, len(kids))
		list := []map[string]any{}
		for _, n := range kids[min(off, len(kids)):end] {
			if n.dir {
				list = append(list, map[string]any{"cid": n.id, "pid": n.parent, "n": n.name, "t": "2026-12-01 10:00"})
			} else {
				list = append(list, map[string]any{"fid": n.id, "cid": n.parent, "n": n.name, "s": len(n.data), "t": "1764554400",
					"sha": strings.Repeat("A", 40)})
			}
		}
		sreply(w, true, 0, "", map[string]any{"count": len(kids), "list": list,
			"shareinfo": map[string]any{"share_title": "测试分享", "file_size": "10", "create_time": "1764554400", "expire_time": -1},
			"userinfo":  map[string]any{"user_name": "分享者"}})
	case "/web/share/receive":
		if r.Method != http.MethodPost {
			sreply(w, false, 1, "method", nil)
			return
		}
		if f.uid(r) == "" {
			sreply(w, false, 990001, "请先登录", nil)
			return
		}
		if !f.check(w, r, v("share_code"), v("receive_code")) {
			return
		}
		ids := strings.Split(v("file_id"), ",")
		if f.limit > 0 && len(ids) > f.limit {
			sreply(w, false, 4200045, "非会员单次转存数量超出上限", nil)
			return
		}
		f.receives = append(f.receives, ids)
		for _, id := range ids {
			n, ok := f.find(id)
			if !ok {
				sreply(w, false, 1, "文件不存在", nil)
				return
			}
			if err := f.copyTo(n, v("cid")); err != nil {
				sreply(w, false, 1, err.Error(), nil)
				return
			}
		}
		sreply(w, true, 0, "", nil)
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
	for _, c := range f.children(n.id) {
		if err := f.copyTo(c, d.ID); err != nil {
			return err
		}
	}
	return nil
}

// ---------- 测试 ----------

func ref(code, pwd string) vfs.ShareRef {
	return vfs.ShareRef{Provider: "cloud115", URL: "https://115.com/s/" + code, ID: code, Password: pwd}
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

func shareStorage(t *testing.T, f *fake, cookie, userID string) vfs.Storage {
	t.Helper()
	f.mu.Lock()
	a, rt := f.issue()
	f.mu.Unlock()
	cfg := vfs.Config{"access_token": a, "refresh_token": rt, "web_cookie": cookie, "user_id": userID}
	st, err := driver{}.Open(context.Background(), cfg, vfs.Deps{HTTPClient: f.srv.Client(), SaveConfig: func(context.Context, map[string]any) error { return nil }, SpoolDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestShareAnonymousBrowse(t *testing.T) {
	f := newFake(t)
	sf := newShareFake(t, f)
	p, _ := vfs.LookupShareProvider("cloud115")
	deps := vfs.Deps{HTTPClient: sf.srv.Client()}
	ctx := context.Background()

	if _, err := p.OpenAnonymous(ctx, ref(sf.code, ""), deps); !errors.Is(err, vfs.ErrSharePassword) {
		t.Fatalf("没有访问码应报 share_password_required：%v", err)
	}
	if _, err := p.OpenAnonymous(ctx, ref(sf.code, "zzzz"), deps); !errors.Is(err, vfs.ErrSharePassword) {
		t.Fatalf("访问码错误应报 share_password_required：%v", err)
	}
	s, err := p.OpenAnonymous(ctx, ref(sf.code, sf.pwd), deps)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Anonymous() || s.Info().Title != "测试分享" || s.Info().Owner != "分享者" || s.Info().Expires != nil || s.Info().Created == nil {
		t.Fatalf("分享信息不对：%+v", s.Info())
	}
	if strings.Contains(fmtSession(s), sf.pwd) {
		t.Fatal("会话的字符串形式不应包含访问码")
	}
	root := listAll(t, s, "/")
	var paths []string
	for _, e := range root {
		paths = append(paths, e.Path)
	}
	want := []string{"/文档", "/same.txt", "/same.txt (2)", "/c.txt", "/bad_name"}
	if !slices.Equal(paths, want) {
		t.Fatalf("根目录：%v，应为 %v", paths, want)
	}
	if root[0].Size != -1 || !root[0].IsDir || root[2].Name != "same.txt" || root[3].Size != 3 || root[3].Hashes[vfs.HashSHA1] == "" {
		t.Fatalf("条目字段不对：%+v", root)
	}
	// 再列一次，路径不变（重名编号稳定）
	again := listAll(t, s, "/")
	if again[2].Path != "/same.txt (2)" || again[2].ID != "21" {
		t.Fatalf("重复列出后重名编号变了：%+v", again[2])
	}
	sub := listAll(t, s, "/文档")
	if len(sub) != 2 || sub[1].Path != "/文档/子目录" {
		t.Fatalf("子目录：%+v", sub)
	}
	deep := listAll(t, s, "/文档/子目录/")
	if len(deep) != 1 || deep[0].Path != "/文档/子目录/deep.bin" || deep[0].Size != 4 {
		t.Fatalf("嵌套目录：%+v", deep)
	}
	if _, _, err := s.List(ctx, "/没列过", ""); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("没列过的目录应报 not_found：%v", err)
	}
	if _, _, err := s.List(ctx, "/", "x"); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Fatalf("坏游标：%v", err)
	}
}

func fmtSession(s vfs.ShareSession) string {
	if st, ok := s.(interface{ String() string }); ok {
		return st.String()
	}
	return ""
}

func TestShareErrors(t *testing.T) {
	f := newFake(t)
	sf := newShareFake(t, f)
	p, _ := vfs.LookupShareProvider("cloud115")
	deps := vfs.Deps{HTTPClient: sf.srv.Client()}
	ctx := context.Background()
	if _, err := p.OpenAnonymous(ctx, ref("swnothere99", "ab12"), deps); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Errorf("不存在：%v", err)
	}
	sf.gone = true
	if _, err := p.OpenAnonymous(ctx, ref(sf.code, sf.pwd), deps); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Errorf("已取消：%v", err)
	}
	sf.gone, sf.verify = false, true
	_, err := p.OpenAnonymous(ctx, ref(sf.code, sf.pwd), deps)
	if !errors.Is(err, vfs.ErrVerificationRequired) {
		t.Errorf("风控：%v", err)
	}
	n := sf.snaps
	if _, err := p.OpenAnonymous(ctx, ref(sf.code, sf.pwd), deps); err == nil || sf.snaps != n+1 {
		t.Errorf("风控时不应重试（请求了 %d 次）", sf.snaps-n)
	}
	sf.verify, sf.needLogin = false, true
	if _, err := p.OpenAnonymous(ctx, ref(sf.code, sf.pwd), deps); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("要求登录时匿名打开应报 not_supported：%v", err)
	}
	// 错误说明里不能带访问码
	for _, e := range []error{err} {
		if e != nil && strings.Contains(e.Error(), sf.pwd) {
			t.Errorf("错误说明带了访问码：%v", e)
		}
	}
	// 分类表
	for _, c := range []struct {
		errno int64
		msg   string
		want  error
	}{
		{0, "操作过于频繁，请稍后再试", vfs.ErrRateLimited},
		{0, "您的空间不足", vfs.ErrQuotaExceeded},
		{0, "该分享因违规已被屏蔽", vfs.ErrShareUnavailable},
		{0, "链接已过期", vfs.ErrShareUnavailable},
		{911, "", vfs.ErrVerificationRequired},
		{0, "未知错误", vfs.ErrUnavailable},
	} {
		if got := classifyShare(c.errno, c.msg, false); !errors.Is(got, c.want) {
			t.Errorf("%d %q → %v，应为 %v", c.errno, c.msg, got, c.want)
		}
	}
	if !errors.Is(classifyShare(990001, "请先登录", false), vfs.ErrAuthExpired) {
		t.Error("登录失效应为 auth_expired")
	}
}

func TestShareOpenWithStorage(t *testing.T) {
	f := newFake(t)
	sf := newShareFake(t, f)
	sf.needLogin = true
	ctx := context.Background()
	// 没有网页 Cookie：not_supported，说明怎么办
	st := shareStorage(t, f, "", "1001")
	_, err := st.(vfs.ShareOpener).OpenShare(ctx, ref(sf.code, sf.pwd))
	if !errors.Is(err, vfs.ErrNotSupported) || !strings.Contains(err.Error(), "网页 Cookie") {
		t.Fatalf("没有网页 Cookie：%v", err)
	}
	// Cookie 是别的账号
	st = shareStorage(t, f, "UID=2002_b; CID=c; SEID=s; KID=k", "1001")
	if _, err := st.(vfs.ShareOpener).OpenShare(ctx, ref(sf.code, sf.pwd)); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("账号不一致：%v", err)
	}
	// Cookie 失效
	st = shareStorage(t, f, "UID=9999_x", "1001")
	if _, err := st.(vfs.ShareOpener).OpenShare(ctx, ref(sf.code, sf.pwd)); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("Cookie 失效：%v", err)
	}
	st = shareStorage(t, f, "Cookie: UID=1001_a; CID=c;\n SEID=s; KID=k", "1001")
	s, err := st.(vfs.ShareOpener).OpenShare(ctx, ref(sf.code, sf.pwd))
	if err != nil {
		t.Fatal(err)
	}
	if s.Anonymous() || len(listAll(t, s, "/")) != 5 {
		t.Fatal("登录打开后应能列出")
	}
	if _, err := st.(vfs.ShareOpener).OpenShare(ctx, vfs.ShareRef{Provider: "baidu", ID: "x"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("别的网盘的分享：%v", err)
	}
}

func TestShareSave(t *testing.T) {
	f := newFake(t)
	sf := newShareFake(t, f)
	ctx := context.Background()
	st := shareStorage(t, f, "UID=1001_a; CID=c; SEID=s; KID=k", "1001")
	// 匿名会话也能用来转存
	p, _ := vfs.LookupShareProvider("cloud115")
	s, err := p.OpenAnonymous(ctx, ref(sf.code, sf.pwd), vfs.Deps{HTTPClient: sf.srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	root := listAll(t, s, "/")
	sub := listAll(t, s, "/文档")
	if err := st.Mkdir(ctx, "/收到"); err != nil {
		t.Fatal(err)
	}
	// 先列一次目标目录，确认转存后缓存会失效
	if pg, err := st.List(ctx, "/收到", vfs.ListOptions{}); err != nil || len(pg.Entries) != 0 {
		t.Fatalf("目标目录应为空：%v %v", pg, err)
	}
	var prog [][2]int
	// /文档 与它下面的 a.txt 一起选：a.txt 随目录转存，不重复提交
	res, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{
		Entries: []vfs.ShareEntry{root[0], sub[0], root[1], root[2], root[3]}, DstDir: "/收到",
		Progress: func(d, n int) { prog = append(prog, [2]int{d, n}) }})
	if err != nil {
		t.Fatal(err)
	}
	if len(sf.receives) != 2 || len(sf.receives[0]) != 2 || len(sf.receives[1]) != 2 {
		t.Fatalf("应分两批各 2 个：%v", sf.receives)
	}
	if len(res.Saved) != 4 || res.Saved[0] != "/收到/文档" {
		t.Fatalf("Saved：%v", res.Saved)
	}
	if len(prog) == 0 || prog[len(prog)-1] != [2]int{4, 4} {
		t.Fatalf("进度：%v", prog)
	}
	pg, err := st.List(ctx, "/收到", vfs.ListOptions{})
	if err != nil || len(pg.Entries) != 4 {
		t.Fatalf("转存后列表（缓存应已失效）：%+v %v", pg.Entries, err)
	}
	if e, err := st.Stat(ctx, "/收到/文档/子目录/deep.bin"); err != nil || e.Size != 4 {
		t.Fatalf("嵌套目录应整体转存：%v %v", e, err)
	}

	// 冲突策略
	one := []vfs.ShareEntry{root[3]}
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到", Conflict: "error"}); !errors.Is(err, vfs.ErrExist) {
		t.Fatalf("error 策略：%v", err)
	}
	n := len(sf.receives)
	res, err = st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到", Conflict: "skip"})
	if err != nil || len(res.Skipped) != 1 || len(sf.receives) != n {
		t.Fatalf("skip 策略：%+v %v", res, err)
	}
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到", Conflict: "overwrite"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("overwrite 应不支持：%v", err)
	}
	res, err = st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到"})
	if err != nil || res.Note == "" {
		t.Fatalf("rename 策略应提交并说明：%+v %v", res, err)
	}

	// 不在会话里的条目
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{{Path: "/x", ID: "999"}}, DstDir: "/收到"}); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("陌生条目：%v", err)
	}
	// 上限
	sf.limit = 1
	if err := st.Mkdir(ctx, "/上限"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: root[1:3], DstDir: "/上限"}); !errors.Is(err, vfs.ErrQuotaExceeded) {
		t.Fatalf("超过上限：%v", err)
	}
	// 失效
	sf.limit, sf.gone = 0, true
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/上限"}); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Fatalf("失效：%v", err)
	}
	// 目标不是目录
	sf.gone = false
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, s, vfs.ShareSaveOptions{Entries: one, DstDir: "/收到/c.txt"}); !errors.Is(err, vfs.ErrNotDir) {
		t.Fatalf("目标是文件：%v", err)
	}
}
