package quark_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark/quarkfake"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const fid1 = "0123456789abcdef0123456789abcdef"
const fid2 = "fedcba9876543210fedcba9876543210"

func TestShareParse(t *testing.T) {
	p, ok := vfs.LookupShareProvider("quark")
	if !ok || p.OpenAnonymous == nil {
		t.Fatal("夸克分享能力没有注册")
	}
	cases := []struct {
		in, pwd        string
		ok             bool
		id, wantPwd    string
		sub            string
		urlHasFragment bool
	}{
		{in: "https://pan.quark.cn/s/1a2b3c4d5e6f", ok: true, id: "1a2b3c4d5e6f"},
		{in: "https://pan.quark.cn/s/1a2b3c4d5e6f/", ok: true, id: "1a2b3c4d5e6f"},
		{in: "http://pan.quark.cn/s/1a2b3c4d5e6f", ok: true, id: "1a2b3c4d5e6f"},
		{in: "https://pan.quark.cn/s/1a2b3c4d5e6f?pwd=Ab12", ok: true, id: "1a2b3c4d5e6f", wantPwd: "Ab12"},
		{in: "https://pan.quark.cn/s/1a2b3c4d5e6f?passcode=Zz99", pwd: "xxxx", ok: true, id: "1a2b3c4d5e6f", wantPwd: "Zz99"},
		{in: "https://pan.quark.cn/s/1a2b3c4d5e6f", pwd: "k3m9", ok: true, id: "1a2b3c4d5e6f", wantPwd: "k3m9"},
		{in: "https://pan.quark.cn/s/1a2b3c4d5e6f#/list/share", ok: true, id: "1a2b3c4d5e6f"},
		{in: "https://pan.quark.cn/s/1a2b3c4d5e6f#/list/share/" + fid1 + "-%E7%94%B5%E5%BD%B1", ok: true, id: "1a2b3c4d5e6f", sub: "/电影", urlHasFragment: true},
		{in: "https://pan.quark.cn/s/1a2b3c4d5e6f#/list/share/" + fid1 + "-电影/" + fid2 + "-第*101季", ok: true, id: "1a2b3c4d5e6f", sub: "/电影/第-季", urlHasFragment: true},
		{in: "https://pan.quark.cn/s/1a2b3c4d5e6f#/list/share/" + fid1, ok: true, id: "1a2b3c4d5e6f", sub: "", urlHasFragment: true},
		{in: "https://drive.quark.cn/s/abcd1234", ok: true, id: "abcd1234"},
		{in: "https://drive-h.quark.cn/s/abcd1234?entry=sjss", ok: true, id: "abcd1234"},
		{in: "https://PAN.QUARK.CN/s/abcd1234", ok: true, id: "abcd1234"},
		{in: "https://pan.quark.cn/", ok: false},
		{in: "https://pan.quark.cn/list#/list/all", ok: false},
		{in: "https://pan.quark.cn/s/", ok: false},
		{in: "https://pan.quark.cn/s/ab", ok: false},
		{in: "https://pan.quark.cn/s/abcd1234/extra", ok: false},
		{in: "https://pan.quark.cn/s/abc$1234", ok: false},
		{in: "https://drive.uc.cn/s/abcd1234", ok: false},
	}
	for _, c := range cases {
		u, err := url.Parse(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		ref, ok := p.Parse(u, c.pwd)
		if ok != c.ok {
			t.Errorf("%s: ok=%v，期望 %v", c.in, ok, c.ok)
			continue
		}
		if !ok {
			continue
		}
		if ref.Provider != "quark" || ref.ID != c.id || ref.Password != c.wantPwd || ref.SubPath != c.sub {
			t.Errorf("%s: %+v", c.in, ref)
		}
		if !strings.HasPrefix(ref.URL, "https://pan.quark.cn/s/"+c.id) || strings.Contains(ref.URL, "pwd=") || strings.Contains(ref.URL, "passcode") {
			t.Errorf("%s: 规范化地址不对：%s", c.in, ref.URL)
		}
		if c.urlHasFragment != strings.Contains(ref.URL, "#/list/share/") {
			t.Errorf("%s: 地址里的子目录：%s", c.in, ref.URL)
		}
		// 规范化地址再解析一次结果不变
		u2, _ := url.Parse(ref.URL)
		ref2, ok2 := p.Parse(u2, ref.Password)
		if !ok2 || ref2.ID != ref.ID || ref2.SubPath != ref.SubPath {
			t.Errorf("%s: 规范化地址再解析不一致：%+v", c.in, ref2)
		}
	}
	if !vfs.HostMatches(p.Hosts, "pan.quark.cn") || vfs.HostMatches(p.Hosts, "quark.cn.evil.com") {
		t.Errorf("Hosts = %v", p.Hosts)
	}
}

// shareFixture 在分享者网盘里建一个分享：
//
//	/电影/第一季/e01.mkv、e02.mkv
//	/readme.txt
//	/dup.txt、/dup.txt（第二个实际叫 other.txt，列表里显示成 dup.txt）
//	/many/f000.txt … f119.txt
type shareFixture struct {
	movie, season, readme, dupA, dupB, many string
}

func buildShare(t *testing.T, f *quarkfake.Fake, id, pwd string) shareFixture {
	t.Helper()
	d := f.SharerDisk
	movie, _ := d.Mkdir("s0", "电影")
	season, _ := d.Mkdir(movie.ID, "第一季")
	_, _ = d.CreateFile(season.ID, "e01.mkv", []byte("episode-1"), false)
	_, _ = d.CreateFile(season.ID, "e02.mkv", []byte("episode-2"), false)
	readme, _ := d.CreateFile("s0", "readme.txt", []byte("hello share"), false)
	dupA, _ := d.CreateFile("s0", "dup.txt", []byte("A"), false)
	dupB, _ := d.CreateFile("s0", "other.txt", []byte("B"), false)
	f.NameOverride[dupB.ID] = "dup.txt"
	many, _ := d.Mkdir("s0", "many")
	for i := 0; i < 120; i++ {
		if _, err := d.CreateFile(many.ID, fmt.Sprintf("f%03d.txt", i), []byte{byte(i)}, false); err != nil {
			t.Fatal(err)
		}
	}
	f.AddPublicShare(id, quarkfake.PubShare{Pwd: pwd, Title: "资料 & 电影", Owner: "分享者", Fids: []string{movie.ID, readme.ID, dupA.ID, dupB.ID, many.ID}})
	return shareFixture{movie: movie.ID, season: season.ID, readme: readme.ID, dupA: dupA.ID, dupB: dupB.ID, many: many.ID}
}

func anonOpen(t *testing.T, f *quarkfake.Fake, v quark.Variant, ref vfs.ShareRef) (vfs.ShareSession, error) {
	t.Helper()
	return quark.ShareProvider(v).OpenAnonymous(context.Background(), ref, vfs.Deps{HTTPClient: f.Srv.Client()})
}

func listAll(t *testing.T, s vfs.ShareSession, dir string) []vfs.ShareEntry {
	t.Helper()
	var out []vfs.ShareEntry
	cursor := ""
	for i := 0; i < 100; i++ {
		es, next, err := s.List(context.Background(), dir, cursor)
		if err != nil {
			t.Fatalf("List %s: %v", dir, err)
		}
		out = append(out, es...)
		if next == "" {
			return out
		}
		cursor = next
	}
	t.Fatal("分页没有结束")
	return nil
}

func byPath(es []vfs.ShareEntry) map[string]vfs.ShareEntry {
	m := map[string]vfs.ShareEntry{}
	for _, e := range es {
		m[e.Path] = e
	}
	return m
}

func TestShareAnonymousBrowse(t *testing.T) {
	f, v := quarkfake.New(t, quark.Quark())
	fx := buildShare(t, f, "abcd1234", "")
	s, err := anonOpen(t, f, v, vfs.ShareRef{Provider: "quark", ID: "abcd1234", URL: "https://pan.quark.cn/s/abcd1234"})
	if err != nil {
		t.Fatal(err)
	}
	if !s.Anonymous() {
		t.Error("匿名打开的会话应标为匿名")
	}
	info := s.Info()
	if info.Title != "资料 & 电影" || info.Owner != "分享者" || info.Created == nil || info.Expires != nil || info.FileCount != 125 || info.TotalSize != -1 {
		t.Errorf("Info = %+v", info)
	}
	root := byPath(listAll(t, s, "/"))
	if len(root) != 5 {
		t.Fatalf("根目录 = %v", root)
	}
	if e := root["/电影"]; !e.IsDir || e.Size != -1 || e.ID != fx.movie {
		t.Errorf("目录条目 = %+v", e)
	}
	if e := root["/readme.txt"]; e.IsDir || e.Size != 11 || e.ID != fx.readme || !strings.HasPrefix(e.Thumb, "https://") || e.ModTime.IsZero() {
		t.Errorf("文件条目 = %+v", e)
	}
	a, b := root["/dup.txt"], root["/dup (2).txt"]
	if a.ID == "" || b.ID == "" || a.ID == b.ID || b.Name != "dup (2).txt" {
		t.Errorf("重名处理不对：%v", root)
	}
	// 再列一次，重名条目的路径保持不变
	again := byPath(listAll(t, s, "/"))
	if again["/dup (2).txt"].ID != b.ID {
		t.Error("重名条目的路径在两次列出之间变了")
	}
	// 分页：50 一页
	es, next, err := s.List(context.Background(), "/many", "")
	if err != nil || len(es) != 50 || next != "2" {
		t.Fatalf("第一页 %d 条，next=%q，err=%v", len(es), next, err)
	}
	if all := listAll(t, s, "/many"); len(all) != 120 || all[119].Path != "/many/f119.txt" {
		t.Errorf("分页列出 %d 条", len(all))
	}
	// 直接列没列过的深层目录（驱动从上级逐级找）
	s2, _ := anonOpen(t, f, v, vfs.ShareRef{Provider: "quark", ID: "abcd1234"})
	deep := listAll(t, s2, "/电影/第一季")
	if len(deep) != 2 || deep[0].Path != "/电影/第一季/e01.mkv" {
		t.Errorf("深层目录 = %+v", deep)
	}
	if _, _, err := s2.List(context.Background(), "/电影/没有", ""); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("不存在的目录：%v", err)
	}
	if _, _, err := s2.List(context.Background(), "/readme.txt", ""); !errors.Is(err, vfs.ErrNotDir) {
		t.Errorf("对文件 List：%v", err)
	}
	if _, _, err := s2.List(context.Background(), "/many", "x"); err == nil {
		t.Error("错误游标应报错")
	}
	// 并发列出
	done := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() {
			_, _, err := s2.List(context.Background(), "/many", "2")
			done <- err
		}()
	}
	for i := 0; i < 8; i++ {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	// 会话不带登录 Cookie 也能浏览（分享页接口不要求登录）
	if f.Calls["/1/clouddrive/file/sort"] != 0 {
		t.Error("浏览分享不应调用自己网盘的接口")
	}
}

func TestSharePassword(t *testing.T) {
	f, v := quarkfake.New(t, quark.Quark())
	buildShare(t, f, "pwd12345", "k3m9")
	ref := vfs.ShareRef{Provider: "quark", ID: "pwd12345"}
	_, err := anonOpen(t, f, v, ref)
	if !errors.Is(err, vfs.ErrSharePassword) || !strings.Contains(err.Error(), "需要提取码") {
		t.Errorf("没给提取码：%v", err)
	}
	ref.Password = "zzzz"
	_, err = anonOpen(t, f, v, ref)
	if !errors.Is(err, vfs.ErrSharePassword) || !strings.Contains(err.Error(), "提取码不正确") || strings.Contains(err.Error(), "zzzz") {
		t.Errorf("提取码错误：%v", err)
	}
	ref.Password = "k3m9"
	s, err := anonOpen(t, f, v, ref)
	if err != nil {
		t.Fatal(err)
	}
	if len(listAll(t, s, "/")) != 5 {
		t.Error("提取码正确后应能列出")
	}
}

func TestShareErrors(t *testing.T) {
	f, v := quarkfake.New(t, quark.Quark())
	buildShare(t, f, "abcd1234", "")
	ref := vfs.ShareRef{Provider: "quark", ID: "abcd1234"}
	if _, err := anonOpen(t, f, v, vfs.ShareRef{Provider: "quark", ID: "nope1234"}); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Errorf("不存在：%v", err)
	}
	s, err := anonOpen(t, f, v, ref)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{"expired", "cancelled", "banned"} {
		f.SetShareState("abcd1234", st)
		if _, err := anonOpen(t, f, v, ref); !errors.Is(err, vfs.ErrShareUnavailable) {
			t.Errorf("%s 打开：%v", st, err)
		}
		if _, _, err := s.List(context.Background(), "/many", ""); !errors.Is(err, vfs.ErrShareUnavailable) {
			t.Errorf("%s 列出：%v", st, err)
		}
	}
	f.SetShareState("abcd1234", "")
	f.Verify = true
	if _, err := anonOpen(t, f, v, ref); !errors.Is(err, vfs.ErrVerificationRequired) || !strings.Contains(err.Error(), "浏览器") {
		t.Errorf("风控：%v", err)
	}
	f.Verify = false
	if _, err := anonOpen(t, f, v, vfs.ShareRef{Provider: "uc", ID: "abcd1234"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("别的网盘的链接：%v", err)
	}
	// 需要登录才能看的分享：匿名不支持，用已登录存储可以
	f.AddPublicShare("login123", quarkfake.PubShare{NeedLogin: true, Fids: nil, Title: "x"})
	if _, err := anonOpen(t, f, v, vfs.ShareRef{Provider: "quark", ID: "login123"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("需要登录的分享匿名打开：%v", err)
	}
	st, _ := open(t, f, quark.NewDriver(v), f.NewSession())
	if _, err := st.(vfs.ShareOpener).OpenShare(context.Background(), vfs.ShareRef{Provider: "quark", ID: "login123"}); err != nil {
		t.Errorf("需要登录的分享用存储打开：%v", err)
	}
	// 登录失效
	f.Revoke()
	if _, err := st.(vfs.ShareOpener).OpenShare(context.Background(), vfs.ShareRef{Provider: "quark", ID: "login123"}); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Errorf("登录失效：%v", err)
	}
}

func TestShareStokenRefresh(t *testing.T) {
	f, v := quarkfake.New(t, quark.Quark())
	buildShare(t, f, "pwd12345", "k3m9")
	s, err := anonOpen(t, f, v, vfs.ShareRef{Provider: "quark", ID: "pwd12345", Password: "k3m9"})
	if err != nil {
		t.Fatal(err)
	}
	f.ExpireStokens()
	if got := listAll(t, s, "/many"); len(got) != 120 {
		t.Errorf("令牌过期后列出 %d 条", len(got))
	}
	if n := f.Calls["/1/clouddrive/share/sharepage/token"]; n != 2 {
		t.Errorf("换取令牌 %d 次，期望 2", n)
	}
}

func TestShareSubPath(t *testing.T) {
	f, v := quarkfake.New(t, quark.Quark())
	fx := buildShare(t, f, "abcd1234", "")
	p := quark.ShareProvider(v)
	u, _ := url.Parse("https://pan.quark.cn/s/abcd1234#/list/share/" + fx.movie + "-电影/" + fx.season + "-第一季")
	ref, ok := p.Parse(u, "")
	if !ok || ref.SubPath != "/电影/第一季" {
		t.Fatalf("Parse = %+v", ref)
	}
	s, err := anonOpen(t, f, v, ref)
	if err != nil {
		t.Fatal(err)
	}
	before := f.Calls["/1/clouddrive/share/sharepage/detail"]
	es := listAll(t, s, ref.SubPath)
	if len(es) != 2 || es[1].Path != "/电影/第一季/e02.mkv" {
		t.Errorf("子目录 = %+v", es)
	}
	if n := f.Calls["/1/clouddrive/share/sharepage/detail"] - before; n != 1 {
		t.Errorf("按地址里的 fid 链应直接列出子目录，实际请求 %d 次", n)
	}
}

func readAll(t *testing.T, st vfs.Storage, p string) string {
	t.Helper()
	r, err := st.Open(context.Background(), p, vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatalf("Open %s: %v", p, err)
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func saveSetup(t *testing.T) (*quarkfake.Fake, quark.Variant, vfs.Storage, shareFixture) {
	f, v := quarkfake.New(t, quark.Quark())
	fx := buildShare(t, f, "abcd1234", "k3m9")
	st, _ := open(t, f, quark.NewDriver(v), f.NewSession())
	if err := st.Mkdir(context.Background(), "/dst"); err != nil {
		t.Fatal(err)
	}
	return f, v, st, fx
}

func TestShareSave(t *testing.T) {
	f, _, st, _ := saveSetup(t)
	ctx := context.Background()
	sess, err := st.(vfs.ShareOpener).OpenShare(ctx, vfs.ShareRef{Provider: "quark", ID: "abcd1234", Password: "k3m9"})
	if err != nil {
		t.Fatal(err)
	}
	if sess.Anonymous() {
		t.Error("用存储打开的会话不是匿名")
	}
	root := byPath(listAll(t, sess, "/"))
	season := byPath(listAll(t, sess, "/电影/第一季"))
	var prog [][2]int
	res, err := st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{
		Entries: []vfs.ShareEntry{root["/readme.txt"], root["/电影"], season["/电影/第一季/e01.mkv"], root["/readme.txt"]},
		DstDir:  "/dst", Progress: func(d, n int) { prog = append(prog, [2]int{d, n}) }})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(res.Saved)
	if strings.Join(res.Saved, ",") != "/dst/readme.txt,/dst/电影" || len(res.Failed) != 0 || res.Note != "" {
		t.Errorf("结果 = %+v", res)
	}
	if len(prog) == 0 || prog[len(prog)-1] != [2]int{2, 2} {
		t.Errorf("进度 = %v", prog)
	}
	if got := readAll(t, st, "/dst/电影/第一季/e02.mkv"); got != "episode-2" {
		t.Errorf("转存后的内容 = %q", got)
	}
	if got := readAll(t, st, "/dst/readme.txt"); got != "hello share" {
		t.Errorf("readme = %q", got)
	}
	// 重名条目分别转存（网盘自动改名）
	res, err = st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{root["/dup.txt"], root["/dup (2).txt"]}, DstDir: "/dst"})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(res.Saved)
	if strings.Join(res.Saved, ",") != "/dst/dup(1).txt,/dst/dup.txt" || !strings.Contains(res.Note, "自动重命名") {
		t.Errorf("重名转存 = %+v", res)
	}
	if n := len(f.SaveRequests); n != 2 {
		t.Errorf("转存请求 %d 次（选了文件夹又选其中文件只转存文件夹：根目录一批、重名一批）：%v", n, f.SaveRequests)
	}
	// 一个条目在分享里找不到
	res, err = st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{{Path: "/没有.txt", ID: "123"}}, DstDir: "/dst"})
	if err != nil || res.Failed["/没有.txt"] == "" {
		t.Errorf("找不到的条目：%+v %v", res, err)
	}
	// 目标不是目录
	if _, err := st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{root["/readme.txt"]}, DstDir: "/dst/readme.txt"}); !errors.Is(err, vfs.ErrNotDir) {
		t.Errorf("目标是文件：%v", err)
	}
}

func TestShareSaveFromAnonymousSession(t *testing.T) {
	f, v, st, _ := saveSetup(t)
	anon, err := anonOpen(t, f, v, vfs.ShareRef{Provider: "quark", ID: "abcd1234", Password: "k3m9"})
	if err != nil {
		t.Fatal(err)
	}
	root := byPath(listAll(t, anon, "/"))
	deep := byPath(listAll(t, anon, "/电影/第一季"))
	res, err := st.(vfs.ShareSaver).SaveShare(context.Background(), anon, vfs.ShareSaveOptions{
		Entries: []vfs.ShareEntry{root["/readme.txt"], deep["/电影/第一季/e02.mkv"]}, DstDir: "/dst"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Saved) != 2 || readAll(t, st, "/dst/e02.mkv") != "episode-2" {
		t.Errorf("结果 = %+v", res)
	}
}

func TestShareSaveBatches(t *testing.T) {
	f, _, st, _ := saveSetup(t)
	ctx := context.Background()
	sess, err := st.(vfs.ShareOpener).OpenShare(ctx, vfs.ShareRef{Provider: "quark", ID: "abcd1234", Password: "k3m9"})
	if err != nil {
		t.Fatal(err)
	}
	all := listAll(t, sess, "/many")
	var prog []int
	res, err := st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: all, DstDir: "/dst", Progress: func(d, _ int) { prog = append(prog, d) }})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Saved) != 120 || fmt.Sprint(f.SaveRequests) != "[100 20]" || fmt.Sprint(prog) != "[100 120]" {
		t.Errorf("分批：保存 %d，请求 %v，进度 %v", len(res.Saved), f.SaveRequests, prog)
	}
	// 非会员单次上限：不拆小绕过，直接报告
	f.SaveLimit = 10
	_, err = st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: all[:20], DstDir: "/dst"})
	if !errors.Is(err, vfs.ErrQuotaExceeded) {
		t.Errorf("超过单次上限：%v", err)
	}
	f.SaveLimit = 0
	// 任务失败（容量不足）
	f.SaveFail = "容量不足，转存失败"
	_, err = st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: all[:1], DstDir: "/dst"})
	if !errors.Is(err, vfs.ErrQuotaExceeded) {
		t.Errorf("任务失败：%v", err)
	}
	f.SaveFail = ""
	// 转存时风控
	f.Verify = true
	if _, err = st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: all[:1], DstDir: "/dst"}); !errors.Is(err, vfs.ErrVerificationRequired) {
		t.Errorf("转存风控：%v", err)
	}
	f.Verify = false
	// 转存时令牌过期：自动重取
	f.ExpireStokens()
	if _, err = st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: all[:1], DstDir: "/dst"}); err != nil {
		t.Errorf("令牌过期后转存：%v", err)
	}
	// 分享失效
	f.SetShareState("abcd1234", "cancelled")
	if _, err = st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: all[:1], DstDir: "/dst"}); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Errorf("失效后转存：%v", err)
	}
}

func TestShareSaveConflict(t *testing.T) {
	_, _, st, _ := saveSetup(t)
	ctx := context.Background()
	sess, err := st.(vfs.ShareOpener).OpenShare(ctx, vfs.ShareRef{Provider: "quark", ID: "abcd1234", Password: "k3m9"})
	if err != nil {
		t.Fatal(err)
	}
	root := byPath(listAll(t, sess, "/"))
	sv := st.(vfs.ShareSaver)
	save := func(conflict string, es ...vfs.ShareEntry) (vfs.ShareSaveResult, error) {
		return sv.SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: es, DstDir: "/dst", Conflict: conflict})
	}
	if _, err := save("", root["/readme.txt"], root["/电影"]); err != nil {
		t.Fatal(err)
	}
	res, err := save("skip", root["/readme.txt"])
	if err != nil || len(res.Saved) != 0 || len(res.Skipped) != 1 {
		t.Errorf("skip = %+v %v", res, err)
	}
	if _, err := save("error", root["/readme.txt"]); !errors.Is(err, vfs.ErrExist) {
		t.Errorf("error = %v", err)
	}
	res, err = save("overwrite", root["/readme.txt"], root["/电影"])
	if err != nil || len(res.Saved) != 1 || res.Saved[0] != "/dst/readme.txt" || res.Failed["/电影"] == "" {
		t.Errorf("overwrite = %+v %v", res, err)
	}
	res, err = save("rename", root["/readme.txt"])
	if err != nil || len(res.Saved) != 1 || res.Saved[0] != "/dst/readme(1).txt" {
		t.Errorf("rename = %+v %v", res, err)
	}
	if _, err := save("merge", root["/readme.txt"]); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("未知策略 = %v", err)
	}
	pg, _ := st.List(ctx, "/dst", vfs.ListOptions{})
	if len(pg.Entries) != 3 {
		t.Errorf("目标目录 = %+v", pg.Entries)
	}
}
