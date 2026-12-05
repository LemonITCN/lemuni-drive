package baidu

import (
	"context"
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func init() { shareTaskInterval = time.Millisecond }

func TestShareParse(t *testing.T) {
	cases := []struct {
		raw, pwd string
		ok       bool
		id, want string // want 是识别出的提取码
	}{
		{"https://pan.baidu.com/s/1tU58ChMSPmx4e3-kDx1mLg", "", true, "1tU58ChMSPmx4e3-kDx1mLg", ""},
		{"https://pan.baidu.com/s/1gFqh-WGW2LdNqKpHbwtZ9Q?pwd=1234", "", true, "1gFqh-WGW2LdNqKpHbwtZ9Q", "1234"},
		{"http://pan.baidu.com/s/1_evfkiTrEZvOkC2hb-NiKw", "ju9a", true, "1_evfkiTrEZvOkC2hb-NiKw", "ju9a"},
		{"https://pan.baidu.com/s/1vlSFT4aruIb3LtxZrtjOZg?pwd=6xmb", "zzzz", true, "1vlSFT4aruIb3LtxZrtjOZg", "6xmb"}, // 地址里的优先
		{"https://pan.baidu.com/s/14HNCFbySLXndumicFPD-Ww?pwd=gpq2#list/path=%2F", "", true, "14HNCFbySLXndumicFPD-Ww", "gpq2"},
		{"https://pan.baidu.com/s/1kTxyzAB/", "", true, "1kTxyzAB", ""}, // 早年的 8 位短链
		{"https://pan.baidu.com/e/1X5j-baPwZHmcXioKQPxb_w", "rsyf", true, "1X5j-baPwZHmcXioKQPxb_w", "rsyf"},
		{"https://pan.baidu.com/share/init?surl=7M-O0-SskRPdoZ0emZrd5w&pwd=1234", "", true, "17M-O0-SskRPdoZ0emZrd5w", "1234"},
		{"https://pan.baidu.com/share/init?surl=4HNCFbySLXndumicFPD-Ww", "", true, "14HNCFbySLXndumicFPD-Ww", ""},
		{"https://pan.baidu.com/wap/init?surl=4HNCFbySLXndumicFPD-Ww", "abcd", true, "14HNCFbySLXndumicFPD-Ww", "abcd"},
		{"https://pan.baidu.com/wap/link?surl=14HNCFbySLXndumicFPD-Ww&pwd=gpq2", "", true, "14HNCFbySLXndumicFPD-Ww", "gpq2"},
		{"https://yun.baidu.com/s/14HNCFbySLXndumicFPD-Ww", "", true, "14HNCFbySLXndumicFPD-Ww", ""},
		{"https://wangpan.baidu.com/share/init?surl=4HNCFbySLXndumicFPD-Ww", "", true, "14HNCFbySLXndumicFPD-Ww", ""},
		{"https://pan.baidu.com/s/1abcdEFGH?pwd=%3Cscript%3E", "", true, "1abcdEFGH", ""}, // 不合法的提取码丢弃
		{"https://pan.baidu.com/", "", false, "", ""},
		{"https://pan.baidu.com/disk/main#/index", "", false, "", ""},
		{"https://pan.baidu.com/disk/home", "", false, "", ""},
		{"https://pan.baidu.com/s/", "", false, "", ""},
		{"https://pan.baidu.com/s/2abcdefgh", "", false, "", ""}, // 短链都以 1 开头
		{"https://pan.baidu.com/s/1ab/../x", "", false, "", ""},
		{"https://pan.baidu.com/share/init", "", false, "", ""},
		{"https://pan.baidu.com/share/link?shareid=123&uk=456", "", false, "", ""}, // 已下线的旧形态
	}
	for _, c := range cases {
		u, err := url.Parse(c.raw)
		if err != nil {
			t.Fatal(err)
		}
		ref, ok := parseShareURL(u, c.pwd)
		if ok != c.ok {
			t.Errorf("%s：识别=%v，期望 %v", c.raw, ok, c.ok)
			continue
		}
		if !ok {
			continue
		}
		if ref.ID != c.id || ref.Password != c.want || ref.Provider != "baidu" || ref.URL != "https://pan.baidu.com/s/"+c.id {
			t.Errorf("%s：得到 %+v", c.raw, ref)
		}
	}
	p, ok := vfs.LookupShareProvider("baidu")
	if !ok || p.OpenAnonymous == nil {
		t.Fatal("没有注册分享能力")
	}
	for _, h := range []string{"pan.baidu.com", "yun.baidu.com", "wangpan.baidu.com"} {
		if !vfs.HostMatches(p.Hosts, h) {
			t.Errorf("域名 %s 没有注册", h)
		}
	}
	if vfs.HostMatches(p.Hosts, "evilpan.baidu.com.example") || vfs.HostMatches(p.Hosts, "baidu.com") {
		t.Error("域名匹配过宽")
	}
}

// 分享 A：带提取码，两个顶层条目（文件 + 目录），目录里有嵌套、重名、需要翻页的内容。
func addShareA(m *mockServer) *mockPubShare {
	return m.addPubShare("1shareAAAAbbbb", "ab12", "资料合集", []string{"/他的/readme.txt", "/他的/课程"}, map[string]int64{
		"/他的/readme.txt":    12,
		"/他的/课程":            -1,
		"/他的/课程/第一章.mp4":    100,
		"/他的/课程/第二章.mp4":    101,
		"/他的/课程/讲义":         -1,
		"/他的/课程/讲义/1.pdf":   7,
		"/他的/课程/讲义/2.pdf":   8,
		"/他的/课程/附件.zip":     30,
		"/他的/课程/大文件.iso":    44,
		"/他的/课程/说明.txt":     5,
		"/他的/课程/说明.txt.bak": 6,
		"/他的/课程/重复/占位":      -1,
		"/他的/课程/重复":         -1,
	})
}

func shareRef(id, pwd string) vfs.ShareRef {
	return vfs.ShareRef{Provider: "baidu", ID: id, URL: "https://pan.baidu.com/s/" + id, Password: pwd}
}

func listAll(t *testing.T, ss vfs.ShareSession, dir string) []vfs.ShareEntry {
	t.Helper()
	var out []vfs.ShareEntry
	cur := ""
	for i := 0; ; i++ {
		es, next, err := ss.List(context.Background(), dir, cur)
		if err != nil {
			t.Fatalf("List %s: %v", dir, err)
		}
		out = append(out, es...)
		if next == "" {
			return out
		}
		if i > 50 {
			t.Fatal("翻页不结束")
		}
		cur = next
	}
}

func TestShareAnonymousBrowse(t *testing.T) {
	m := newMockServer(t)
	addShareA(m)
	old := shareListNum
	shareListNum = 3
	t.Cleanup(func() { shareListNum = old })
	deps := testDeps(t, nil)
	ctx := context.Background()

	_, err := openShareAnonymous(ctx, shareRef("1shareAAAAbbbb", ""), deps)
	if !errors.Is(err, vfs.ErrSharePassword) || !strings.Contains(err.Error(), "需要提取码") {
		t.Fatalf("没有提取码：%v", err)
	}
	_, err = openShareAnonymous(ctx, shareRef("1shareAAAAbbbb", "zz99"), deps)
	if !errors.Is(err, vfs.ErrSharePassword) || !strings.Contains(err.Error(), "提取码错误") || strings.Contains(err.Error(), "zz99") {
		t.Fatalf("提取码错误：%v", err)
	}
	ss, err := openShareAnonymous(ctx, shareRef("1shareAAAAbbbb", "ab12"), deps)
	if err != nil {
		t.Fatal(err)
	}
	if !ss.Anonymous() || ss.Info().Title != "资料合集" || ss.Info().Owner != "Yu***LM" || ss.Info().Created == nil || ss.Info().FileCount != -1 {
		t.Fatalf("分享信息：%+v", ss.Info())
	}
	root := listAll(t, ss, "/")
	if len(root) != 2 || root[0].Path != "/readme.txt" || root[0].Size != 12 || root[1].Path != "/课程" || !root[1].IsDir || root[1].Size != -1 {
		t.Fatalf("根目录：%+v", root)
	}
	if root[0].Hashes["baidu_md5"] == "" || root[0].ID == "" || root[0].ModTime.IsZero() {
		t.Fatalf("根目录条目字段：%+v", root[0])
	}
	sub := listAll(t, ss, "/课程")
	var names []string
	for _, e := range sub {
		names = append(names, e.Name)
	}
	want := []string{"大文件.iso", "第一章.mp4", "第二章.mp4", "讲义", "说明.txt", "说明.txt.bak", "重复", "附件.zip"}
	if len(names) != len(want) {
		t.Fatalf("子目录（%d 项，期望 %d）：%v", len(names), len(want), names)
	}
	if m.count("list") < 4 {
		t.Fatal("没有翻页")
	}
	nested := listAll(t, ss, "/课程/讲义")
	if len(nested) != 2 || nested[0].Path != "/课程/讲义/1.pdf" || nested[1].Thumb != "https://thumbnail0.baidupcs.com/thumbnail/x?size=c850_u580" || nested[0].Thumb != "" {
		t.Fatalf("嵌套目录：%+v", nested)
	}
	if _, _, err := ss.List(ctx, "/没列过", ""); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("未知目录：%v", err)
	}
	if _, _, err := ss.List(ctx, "/课程", "abc"); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Fatalf("坏游标：%v", err)
	}
}

func TestShareDuplicateNames(t *testing.T) {
	m := newMockServer(t)
	// 两个顶层条目来自分享者不同目录但同名，第三个也同名的目录
	m.addPubShare("1dupdupdup", "", "", []string{"/a/报告.pdf", "/b/报告.pdf", "/c/报告.pdf", "/d/报告.pdf"}, map[string]int64{
		"/a/报告.pdf": 1, "/b/报告.pdf": 2, "/c/报告.pdf": 3, "/d/报告.pdf": -1, "/d/报告.pdf/内页": 4,
	})
	old := shareListNum
	shareListNum = 2
	t.Cleanup(func() { shareListNum = old })
	ss, err := openShareAnonymous(context.Background(), shareRef("1dupdupdup", ""), testDeps(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 2; round++ { // 重复列出名字不变
		es := listAll(t, ss, "/")
		var got []string
		ids := map[string]bool{}
		for _, e := range es {
			got = append(got, e.Path)
			ids[e.ID] = true
		}
		want := []string{"/报告.pdf", "/报告 (2).pdf", "/报告 (3).pdf", "/报告.pdf (2)"}
		if !reflect.DeepEqual(got, want) || len(ids) != 4 {
			t.Fatalf("第 %d 轮：%v", round, got)
		}
	}
	in := listAll(t, ss, "/报告.pdf (2)")
	if len(in) != 1 || in[0].Path != "/报告.pdf (2)/内页" {
		t.Fatalf("重名目录里：%+v", in)
	}
}

func TestShareUnavailableAndRisk(t *testing.T) {
	m := newMockServer(t)
	sh := addShareA(m)
	deps := testDeps(t, nil)
	ctx := context.Background()
	if _, err := openShareAnonymous(ctx, shareRef("1nosuchshare", "ab12"), deps); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Fatalf("不存在（带提取码）：%v", err)
	}
	if _, err := openShareAnonymous(ctx, shareRef("1nosuchshare", ""), deps); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Fatalf("不存在：%v", err)
	}
	ss, err := openShareAnonymous(ctx, shareRef(sh.id, "ab12"), deps)
	if err != nil {
		t.Fatal(err)
	}
	m.setShare(func(*mockShares) { sh.cancelled = true })
	if _, _, err := ss.List(ctx, "/", ""); !errors.Is(err, vfs.ErrShareUnavailable) || !strings.Contains(err.Error(), "取消") {
		t.Fatalf("取消后列表：%v", err)
	}
	if _, err := openShareAnonymous(ctx, shareRef(sh.id, "ab12"), deps); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Fatalf("取消后打开：%v", err)
	}
	m.setShare(func(s *mockShares) { sh.cancelled = false; s.risk = true })
	_, err = openShareAnonymous(ctx, shareRef(sh.id, "ab12"), deps)
	if !errors.Is(err, vfs.ErrVerificationRequired) || !strings.Contains(err.Error(), "浏览器") {
		t.Fatalf("风控：%v", err)
	}
	if n := m.count("verify"); n != 4 { // 风控只请求一次，不重试绕过
		t.Fatalf("校验次数 %d", n)
	}
}

func TestShareTokenRefresh(t *testing.T) {
	m := newMockServer(t)
	sh := addShareA(m)
	ctx := context.Background()
	ss, err := openShareAnonymous(ctx, shareRef(sh.id, "ab12"), testDeps(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	listAll(t, ss, "/")
	m.expireRandsks()
	if es := listAll(t, ss, "/课程"); len(es) == 0 {
		t.Fatal("令牌过期后没有重新校验")
	}
	if n := m.count("verify"); n != 2 {
		t.Fatalf("校验次数 %d", n)
	}
}

func saveWeb(t *testing.T, m *mockServer) (*storage, vfs.ShareSession) {
	t.Helper()
	st := openStorage(t, webConfig(), nil).(*webStorage).storage
	sh := addShareA(m)
	ss, err := st.OpenShare(context.Background(), shareRef(sh.id, "ab12"))
	if err != nil {
		t.Fatal(err)
	}
	if ss.Anonymous() {
		t.Fatal("登录打开的会话不应是匿名的")
	}
	m.mu.Lock()
	m.mkdirAll("/收藏")
	m.mu.Unlock()
	return st, ss
}

func pick(t *testing.T, ss vfs.ShareSession, dir string, names ...string) []vfs.ShareEntry {
	t.Helper()
	var out []vfs.ShareEntry
	for _, e := range listAll(t, ss, dir) {
		for _, n := range names {
			if e.Name == n {
				out = append(out, e)
			}
		}
	}
	if len(out) != len(names) {
		t.Fatalf("没找到 %v", names)
	}
	return out
}

func TestShareSave(t *testing.T) {
	m := newMockServer(t)
	st, ss := saveWeb(t, m)
	ctx := context.Background()
	old := shareSaveBatch
	shareSaveBatch = 2
	t.Cleanup(func() { shareSaveBatch = old })

	entries := append(pick(t, ss, "/", "readme.txt"), pick(t, ss, "/课程", "讲义", "第一章.mp4")...)
	var prog [][2]int
	res, err := st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: entries, DstDir: "/收藏",
		Progress: func(d, n int) { prog = append(prog, [2]int{d, n}) }})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Saved, []string{"/收藏/readme.txt", "/收藏/第一章.mp4", "/收藏/讲义"}) || res.Note != "" {
		t.Fatalf("结果：%+v", res)
	}
	if !m.exists("/收藏/讲义/2.pdf") || !m.exists("/收藏/第一章.mp4") {
		t.Fatal("没有转存到网盘")
	}
	if n := m.count("transfer"); n != 2 {
		t.Fatalf("应分 2 批，实际 %d 次", n)
	}
	if !reflect.DeepEqual(prog, [][2]int{{0, 3}, {2, 3}, {3, 3}}) {
		t.Fatalf("进度：%v", prog)
	}
	// 转存后目录缓存失效：Stat 看得到新条目
	if e, err := st.Stat(ctx, "/收藏/readme.txt"); err != nil || e.Size != 12 {
		t.Fatalf("Stat：%+v %v", e, err)
	}

	// 默认 rename：网盘自动改名并说明
	res, err = st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: entries[:1], DstDir: "/收藏"})
	if err != nil || res.Saved[0] != "/收藏/readme.txt(1)" || !strings.Contains(res.Note, "改了名") {
		t.Fatalf("rename：%+v %v", res, err)
	}
	// skip：已存在的跳过
	res, err = st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: entries, DstDir: "/收藏", Conflict: "skip"})
	if err != nil || len(res.Saved) != 0 || len(res.Skipped) != 3 {
		t.Fatalf("skip：%+v %v", res, err)
	}
	// error：已存在时报错
	_, err = st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: entries, DstDir: "/收藏", Conflict: "error"})
	if !errors.Is(err, vfs.ErrExist) {
		t.Fatalf("error：%v", err)
	}
	// overwrite
	res, err = st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: entries[:1], DstDir: "/收藏", Conflict: "overwrite"})
	if err != nil || res.Saved[0] != "/收藏/readme.txt" {
		t.Fatalf("overwrite：%+v %v", res, err)
	}
	if _, err = st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: entries[:1], DstDir: "/收藏", Conflict: "merge"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("未知策略：%v", err)
	}
	// 坏条目标识记为失败
	res, err = st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{{Path: "/x", Name: "x", ID: "abc"}}, DstDir: "/收藏"})
	if err != nil || res.Failed["/x"] == "" {
		t.Fatalf("坏条目：%+v %v", res, err)
	}
}

func TestShareSaveFromAnonymousAndRefresh(t *testing.T) {
	m := newMockServer(t)
	st := openStorage(t, webConfig(), nil).(*webStorage).storage
	sh := addShareA(m)
	ctx := context.Background()
	anon, err := openShareAnonymous(ctx, shareRef(sh.id, "ab12"), testDeps(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	es := pick(t, anon, "/", "readme.txt")
	m.mu.Lock()
	m.mkdirAll("/收藏")
	m.mu.Unlock()
	res, err := st.SaveShare(ctx, anon, vfs.ShareSaveOptions{Entries: es, DstDir: "/收藏"})
	if err != nil || len(res.Saved) != 1 || !m.exists("/收藏/readme.txt") {
		t.Fatalf("匿名会话转存：%+v %v", res, err)
	}
	if n := m.count("verify"); n != 2 {
		t.Fatalf("应以本账号重新校验一次，实际校验 %d 次", n)
	}
	// 会话里的令牌过期：转存时自动重新校验
	own, err := st.OpenShare(ctx, shareRef(sh.id, "ab12"))
	if err != nil {
		t.Fatal(err)
	}
	m.expireRandsks()
	if _, err := st.SaveShare(ctx, own, vfs.ShareSaveOptions{Entries: es, DstDir: "/收藏"}); err != nil {
		t.Fatalf("令牌过期后转存：%v", err)
	}
}

func TestShareSaveLimitsAndAsync(t *testing.T) {
	m := newMockServer(t)
	st, ss := saveWeb(t, m)
	ctx := context.Background()
	es := pick(t, ss, "/", "课程")
	m.setShare(func(s *mockShares) { s.transferLimit = 3 })
	_, err := st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: es, DstDir: "/收藏"})
	if !errors.Is(err, vfs.ErrQuotaExceeded) || !strings.Contains(err.Error(), "上限 3 个") {
		t.Fatalf("单次上限：%v", err)
	}
	if n := m.count("transfer"); n != 1 {
		t.Fatalf("超过上限后不应自动拆分重试，实际 %d 次", n)
	}
	m.setShare(func(s *mockShares) { s.transferLimit = 0; s.quotaFull = true })
	if _, err = st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: es, DstDir: "/收藏"}); !errors.Is(err, vfs.ErrQuotaExceeded) || !strings.Contains(err.Error(), "空间不足") {
		t.Fatalf("空间不足：%v", err)
	}
	m.setShare(func(s *mockShares) { s.quotaFull = false; s.async = true })
	res, err := st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: es, DstDir: "/收藏"})
	if err != nil || !reflect.DeepEqual(res.Saved, []string{"/收藏/课程"}) || !m.exists("/收藏/课程/讲义/1.pdf") {
		t.Fatalf("异步转存：%+v %v", res, err)
	}
	if n := m.count("taskquery"); n != 2 {
		t.Fatalf("应轮询到完成，实际 %d 次", n)
	}
	// 目标目录不存在
	m.setShare(func(s *mockShares) { s.async = false })
	if _, err = st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: es, DstDir: "/没有"}); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("目标不存在：%v", err)
	}
	// 分享被取消
	m.setShare(func(s *mockShares) {
		for _, p := range s.pub {
			p.cancelled = true
		}
	})
	if _, err = st.OpenShare(ctx, ss.Ref()); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Fatalf("取消：%v", err)
	}
}

func TestShareRootPathStorage(t *testing.T) {
	m := newMockServer(t)
	cfg := webConfig()
	cfg["root_path"] = "/我的资源"
	st := openStorage(t, cfg, nil).(*webStorage).storage
	sh := addShareA(m)
	ctx := context.Background()
	ss, err := st.OpenShare(ctx, shareRef(sh.id, "ab12"))
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.mkdirAll("/我的资源/收藏")
	m.mu.Unlock()
	res, err := st.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: pick(t, ss, "/", "readme.txt"), DstDir: "/收藏"})
	if err != nil || res.Saved[0] != "/收藏/readme.txt" || !m.exists("/我的资源/收藏/readme.txt") {
		t.Fatalf("自定义根目录：%+v %v", res, err)
	}
}

func TestShareOpenAPINotSupported(t *testing.T) {
	newMockServer(t)
	s := openStorage(t, openConfig(), nil)
	op, ok := s.(vfs.ShareOpener)
	if !ok {
		t.Fatal("开放平台模式也应实现 ShareOpener（返回不支持）")
	}
	_, err := op.OpenShare(context.Background(), shareRef("1shareAAAAbbbb", "ab12"))
	if !errors.Is(err, vfs.ErrNotSupported) || !strings.Contains(err.Error(), "网页登录") {
		t.Fatalf("开放平台：%v", err)
	}
	_, err = s.(vfs.ShareSaver).SaveShare(context.Background(), nil, vfs.ShareSaveOptions{})
	if !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("开放平台转存：%v", err)
	}
	web := openStorage(t, webConfig(), nil).(vfs.ShareOpener)
	if _, err := web.OpenShare(context.Background(), vfs.ShareRef{Provider: "quark", ID: "1abcdef"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("别的网盘：%v", err)
	}
}

func TestShareErrorMapping(t *testing.T) {
	cases := []struct {
		stage  string
		code   int64
		hadPwd bool
		kind   error
		text   string
	}{
		{"verify", -9, true, vfs.ErrSharePassword, "提取码错误"},
		{"info", -9, false, vfs.ErrSharePassword, "需要提取码"},
		{"verify", -12, true, vfs.ErrSharePassword, ""},
		{"verify", -62, true, vfs.ErrVerificationRequired, "人工验证"},
		{"list", 9019, false, vfs.ErrVerificationRequired, ""},
		{"save", 9400, false, vfs.ErrVerificationRequired, ""},
		{"info", -7, false, vfs.ErrShareUnavailable, ""},
		{"info", -8, false, vfs.ErrShareUnavailable, "过期"},
		{"info", -21, false, vfs.ErrShareUnavailable, "取消"},
		{"verify", 105, false, vfs.ErrShareUnavailable, ""},
		{"info", 140, false, vfs.ErrShareUnavailable, ""},
		{"info", 115, false, vfs.ErrShareUnavailable, ""},
		{"info", -70, false, vfs.ErrShareUnavailable, "病毒"},
		{"info", 2, false, vfs.ErrShareUnavailable, ""},
		{"list", 2, false, vfs.ErrNotExist, ""},
		{"save", 2, false, vfs.ErrNotExist, ""},
		{"save", -8, false, vfs.ErrExist, ""},
		{"save", -30, false, vfs.ErrExist, ""},
		{"save", 4, false, vfs.ErrExist, ""},
		{"save", -32, false, vfs.ErrQuotaExceeded, "空间不足"},
		{"save", -10, false, vfs.ErrQuotaExceeded, ""},
		{"save", 20, false, vfs.ErrQuotaExceeded, ""},
		{"save", -33, false, vfs.ErrQuotaExceeded, ""},
		{"save", 111, false, vfs.ErrUnavailable, ""},
		{"save", -6, false, vfs.ErrAuthExpired, ""},
		{"save", -4, false, vfs.ErrAuthExpired, ""},
		{"save", 3, false, vfs.ErrAuthExpired, ""},
		{"list", 31034, false, vfs.ErrRateLimited, ""},
		{"save", 9100, false, vfs.ErrPermission, "违规"},
		{"save", 98765, false, vfs.ErrUnavailable, "98765"},
	}
	for _, c := range cases {
		e := shareErr(c.stage, &apiError{Code: c.code}, c.hadPwd)
		if e == nil || !errors.Is(e, c.kind) || !strings.Contains(e.Message, c.text) {
			t.Errorf("%s %d：%v", c.stage, c.code, e)
		}
	}
}
