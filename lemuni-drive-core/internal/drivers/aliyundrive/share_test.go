package aliyundrive

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestShareParse(t *testing.T) {
	cases := []struct {
		in, pwd string
		ok      bool
		want    vfs.ShareRef
	}{
		{"https://www.alipan.com/s/Dj6fYyKqZ4d", "", true,
			vfs.ShareRef{Provider: providerID, ID: "Dj6fYyKqZ4d", URL: "https://www.alipan.com/s/Dj6fYyKqZ4d"}},
		{"https://www.aliyundrive.com/s/Dj6fYyKqZ4d", "ab12", true,
			vfs.ShareRef{Provider: providerID, ID: "Dj6fYyKqZ4d", URL: "https://www.alipan.com/s/Dj6fYyKqZ4d", Password: "ab12"}},
		{"https://alipan.com/s/Dj6fYyKqZ4d/", "", true,
			vfs.ShareRef{Provider: providerID, ID: "Dj6fYyKqZ4d", URL: "https://www.alipan.com/s/Dj6fYyKqZ4d"}},
		{"https://www.alipan.com/s/Dj6fYyKqZ4d/folder/64f1c2b3a4d5e6f708192a3b4c5d6e7f8091a2b3", "", true,
			vfs.ShareRef{Provider: providerID, ID: "Dj6fYyKqZ4d", URL: "https://www.alipan.com/s/Dj6fYyKqZ4d/folder/64f1c2b3a4d5e6f708192a3b4c5d6e7f8091a2b3",
				SubPath: folderRefPrefix + "64f1c2b3a4d5e6f708192a3b4c5d6e7f8091a2b3"}},
		{"https://www.aliyundrive.com/s/Dj6fYyKqZ4d/folder/64f1c2b3a4d5e6f708192a3b4c5d6e7f8091a2b3?spm=aliyundrive.index.0", "", true,
			vfs.ShareRef{Provider: providerID, ID: "Dj6fYyKqZ4d", URL: "https://www.alipan.com/s/Dj6fYyKqZ4d/folder/64f1c2b3a4d5e6f708192a3b4c5d6e7f8091a2b3",
				SubPath: folderRefPrefix + "64f1c2b3a4d5e6f708192a3b4c5d6e7f8091a2b3"}},
		// 地址里的提取码优先于文本里识别出的
		{"https://www.alipan.com/s/Dj6fYyKqZ4d?pwd=x9k2", "zzzz", true,
			vfs.ShareRef{Provider: providerID, ID: "Dj6fYyKqZ4d", URL: "https://www.alipan.com/s/Dj6fYyKqZ4d", Password: "x9k2"}},
		{"https://www.alipan.com/s/Dj6fYyKqZ4d?password=x9k2", "", true,
			vfs.ShareRef{Provider: providerID, ID: "Dj6fYyKqZ4d", URL: "https://www.alipan.com/s/Dj6fYyKqZ4d", Password: "x9k2"}},
		// 文件预览页按整个分享打开
		{"https://www.alipan.com/s/Dj6fYyKqZ4d/preview/64f1c2b3a4d5e6f708192a3b4c5d6e7f8091a2b3", "", true,
			vfs.ShareRef{Provider: providerID, ID: "Dj6fYyKqZ4d", URL: "https://www.alipan.com/s/Dj6fYyKqZ4d"}},
		{"http://WWW.ALIPAN.COM/s/Dj6fYyKqZ4d", "", true,
			vfs.ShareRef{Provider: providerID, ID: "Dj6fYyKqZ4d", URL: "https://www.alipan.com/s/Dj6fYyKqZ4d"}},
		// 提取码形状不对时忽略
		{"https://www.alipan.com/s/Dj6fYyKqZ4d", "提取码", true,
			vfs.ShareRef{Provider: providerID, ID: "Dj6fYyKqZ4d", URL: "https://www.alipan.com/s/Dj6fYyKqZ4d"}},
		// 不是分享地址
		{"https://www.alipan.com/", "", false, vfs.ShareRef{}},
		{"https://www.alipan.com/drive/file/backup/64f1c2b3a4d5e6f7", "", false, vfs.ShareRef{}},
		{"https://www.alipan.com/s/", "", false, vfs.ShareRef{}},
		{"https://www.alipan.com/s/ab", "", false, vfs.ShareRef{}},
		{"https://www.alipan.com/t/Dj6fYyKqZ4d", "", false, vfs.ShareRef{}},
		{"https://pan.baidu.com/s/1abcdefg", "", false, vfs.ShareRef{}},
		{"https://alipan.com.evil.example/s/Dj6fYyKqZ4d", "", false, vfs.ShareRef{}},
	}
	for _, c := range cases {
		u, err := url.Parse(c.in)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := parseShareURL(u, c.pwd)
		if ok != c.ok || (ok && !reflect.DeepEqual(got, c.want)) {
			t.Errorf("%s：得到 %+v %v，期望 %+v %v", c.in, got, ok, c.want, c.ok)
		}
	}
	p, ok := vfs.LookupShareProvider(providerID)
	if !ok || p.OpenAnonymous == nil {
		t.Fatalf("没有注册分享能力")
	}
	for _, h := range []string{"www.alipan.com", "alipan.com", "www.aliyundrive.com", "aliyundrive.com"} {
		if !vfs.HostMatches(p.Hosts, h) {
			t.Errorf("域名 %s 没有命中", h)
		}
	}
}

// sharerTree 建分享者的文件树：
//
//	/资料/a.txt、/资料/b.txt、/资料/子目录/deep.bin
//	/同名.txt ×2
//	/大目录/ 250 个文件
//	/movie.mkv
type sharerTree struct {
	docs, sub, dup1, dup2, big, movie string
}

func buildSharer(f *fakeDrive) sharerTree {
	var t sharerTree
	t.docs = f.addPubFile("sharer-root", "资料", nil)
	f.addPubFile(t.docs, "a.txt", []byte("AAA"))
	f.addPubFile(t.docs, "b.txt", []byte("BB"))
	t.sub = f.addPubFile(t.docs, "子目录", nil)
	f.addPubFile(t.sub, "deep.bin", []byte("deep"))
	t.dup1 = f.addPubFile("sharer-root", "同名.txt", []byte("one"))
	t.dup2 = f.addPubFile("sharer-root", "同名.txt", []byte("two"))
	t.big = f.addPubFile("sharer-root", "大目录", nil)
	for i := 0; i < 250; i++ {
		f.addPubFile(t.big, fmt.Sprintf("f%03d.dat", i), []byte{byte(i)})
	}
	t.movie = f.addPubFile("sharer-root", "movie.mkv", []byte("MOVIE"))
	return t
}

const testShareID = "shareAbc123"

func anonOpen(t *testing.T, f *fakeDrive, ref vfs.ShareRef) (vfs.ShareSession, error) {
	t.Helper()
	p, _ := vfs.LookupShareProvider(providerID)
	return p.OpenAnonymous(context.Background(), ref, vfs.Deps{HTTPClient: f.srv.Client()})
}

func listAll(t *testing.T, ss vfs.ShareSession, dir string) []vfs.ShareEntry {
	t.Helper()
	var out []vfs.ShareEntry
	cur := ""
	for i := 0; i < 100; i++ {
		es, next, err := ss.List(context.Background(), dir, cur)
		if err != nil {
			t.Fatalf("List %s: %v", dir, err)
		}
		out = append(out, es...)
		if next == "" {
			return out
		}
		cur = next
	}
	t.Fatalf("分页没有结束")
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
	f := newFake(t, true)
	tr := buildSharer(f)
	f.addPubShare(testShareID, "", tr.docs, tr.dup1, tr.dup2, tr.big, tr.movie)

	ss, err := anonOpen(t, f, vfs.ShareRef{Provider: providerID, ID: testShareID})
	if err != nil {
		t.Fatalf("匿名打开：%v", err)
	}
	if !ss.Anonymous() {
		t.Errorf("匿名会话应标记 Anonymous")
	}
	info := ss.Info()
	if info.Title != "学习资料" || info.Owner != "分享者" || info.Expires == nil || info.FileCount != -1 {
		t.Errorf("分享信息不对：%+v", info)
	}
	root := byPath(listAll(t, ss, "/"))
	for _, p := range []string{"/资料", "/同名.txt", "/同名.txt (2)", "/大目录", "/movie.mkv"} {
		if _, ok := root[p]; !ok {
			t.Errorf("根目录缺少 %s：%v", p, root)
		}
	}
	if e := root["/同名.txt (2)"]; e.Name != "同名.txt" || e.ID == root["/同名.txt"].ID {
		t.Errorf("重名条目：%+v", e)
	}
	if e := root["/资料"]; !e.IsDir || e.Size != -1 {
		t.Errorf("目录条目：%+v", e)
	}
	if e := root["/movie.mkv"]; e.IsDir || e.Size != 5 || e.ModTime.IsZero() || !strings.HasPrefix(e.Thumb, "https://") {
		t.Errorf("文件条目：%+v", e)
	}
	// 重复列出：同一条目路径不变
	again := byPath(listAll(t, ss, "/"))
	if again["/同名.txt (2)"].ID != root["/同名.txt (2)"].ID {
		t.Errorf("重复列出后重名路径变了")
	}
	// 嵌套
	docs := byPath(listAll(t, ss, "/资料"))
	if _, ok := docs["/资料/子目录"]; !ok || len(docs) != 3 {
		t.Errorf("资料目录：%v", docs)
	}
	deep := listAll(t, ss, "/资料/子目录")
	if len(deep) != 1 || deep[0].Path != "/资料/子目录/deep.bin" {
		t.Errorf("子目录：%v", deep)
	}
	// 分页：250 个文件分 3 页，路径唯一
	big := listAll(t, ss, "/大目录/")
	if len(big) != 250 || len(byPath(big)) != 250 {
		t.Errorf("大目录条目数 %d", len(big))
	}
	// 没列过的目录
	if _, _, err := ss.List(context.Background(), "/不存在", ""); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("未知目录应报不存在：%v", err)
	}
}

func TestSharePasswordAndErrors(t *testing.T) {
	f := newFake(t, true)
	tr := buildSharer(f)
	f.addPubShare(testShareID, "x9k2", tr.docs)
	ref := vfs.ShareRef{Provider: providerID, ID: testShareID}

	_, err := anonOpen(t, f, ref)
	if !errors.Is(err, vfs.ErrSharePassword) || !strings.Contains(err.Error(), "需要提取码") {
		t.Errorf("缺提取码：%v", err)
	}
	ref.Password = "0000"
	_, err = anonOpen(t, f, ref)
	if !errors.Is(err, vfs.ErrSharePassword) || !strings.Contains(err.Error(), "不正确") || strings.Contains(err.Error(), "0000") {
		t.Errorf("提取码错误：%v", err)
	}
	ref.Password = "x9k2"
	if _, err := anonOpen(t, f, ref); err != nil {
		t.Errorf("提取码正确：%v", err)
	}

	for _, st := range []string{"expired", "cancelled", "forbidden"} {
		f.mu.Lock()
		f.pub.shares[testShareID].state = st
		f.mu.Unlock()
		if _, err := anonOpen(t, f, ref); !errors.Is(err, vfs.ErrShareUnavailable) {
			t.Errorf("%s：%v", st, err)
		}
	}
	if _, err := anonOpen(t, f, vfs.ShareRef{Provider: providerID, ID: "NoSuchShare1"}); !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Errorf("不存在的分享：%v", err)
	}

	f.mu.Lock()
	f.pub.shares[testShareID].state = ""
	f.pub.challenge = true
	f.mu.Unlock()
	if _, err := anonOpen(t, f, ref); !errors.Is(err, vfs.ErrVerificationRequired) {
		t.Errorf("滑块页：%v", err)
	}
	f.mu.Lock()
	f.pub.challenge = false
	f.pub.captchaCode = true
	f.mu.Unlock()
	if _, err := anonOpen(t, f, ref); !errors.Is(err, vfs.ErrVerificationRequired) {
		t.Errorf("验证码错误码：%v", err)
	}
}

func TestShareClassifyTable(t *testing.T) {
	cases := []struct {
		code   string
		status int
		want   error
	}{
		{"InvalidResource.SharePwd", 400, vfs.ErrSharePassword},
		{"ShareLink.Expired", 400, vfs.ErrShareUnavailable},
		{"ShareLink.Cancelled", 400, vfs.ErrShareUnavailable},
		{"ShareLink.Forbidden", 400, vfs.ErrShareUnavailable},
		{"NotFound.ShareLink", 404, vfs.ErrShareUnavailable},
		{"InvalidParameter.ShareId", 400, vfs.ErrShareUnavailable},
		{"ShareLink.Something", 400, vfs.ErrShareUnavailable},
		{"CaptchaRequired", 400, vfs.ErrVerificationRequired},
		{"RiskControl.Block", 403, vfs.ErrVerificationRequired},
		{"ParamFlowException", 429, vfs.ErrRateLimited},
		{"TooManyRequests", 429, vfs.ErrRateLimited},
		{"QuotaExhausted.Drive", 400, vfs.ErrQuotaExceeded},
		{"ShareLink.SaveCountExceeded", 400, vfs.ErrQuotaExceeded},
		{"FileSizeExceed", 400, vfs.ErrTooLarge},
		{"AccessTokenInvalid", 401, vfs.ErrAuthExpired},
		{"NotFound.File", 404, vfs.ErrNotExist},
		{"InternalError", 500, vfs.ErrUnavailable},
	}
	for _, c := range cases {
		err := shareClassify("share", "", &apiError{Status: c.status, Code: c.code, Message: "m"}, false)
		if !errors.Is(err, c.want) {
			t.Errorf("%s → %v，期望 %v", c.code, err, c.want)
		}
	}
}

func TestShareTokenRefresh(t *testing.T) {
	f := newFake(t, true)
	tr := buildSharer(f)
	f.addPubShare(testShareID, "", tr.docs, tr.movie)
	ss, err := anonOpen(t, f, vfs.ShareRef{Provider: providerID, ID: testShareID})
	if err != nil {
		t.Fatal(err)
	}
	listAll(t, ss, "/")
	f.expireShareTokens()
	if es := listAll(t, ss, "/资料"); len(es) != 3 {
		t.Errorf("令牌过期后重取再列：%d", len(es))
	}
	if f.pub.tokenIssued != 2 {
		t.Errorf("分享令牌换取次数 %d，期望 2", f.pub.tokenIssued)
	}
}

func TestShareFolderLink(t *testing.T) {
	f := newFake(t, true)
	tr := buildSharer(f)
	f.addPubShare(testShareID, "", tr.docs, tr.movie)
	u, _ := url.Parse("https://www.alipan.com/s/" + testShareID + "/folder/" + tr.sub)
	ref, ok := parseShareURL(u, "")
	if !ok {
		t.Fatal("解析失败")
	}
	ss, err := anonOpen(t, f, ref)
	if err != nil {
		t.Fatal(err)
	}
	if got := ss.Ref().SubPath; got != "/资料/子目录" {
		t.Fatalf("子目录路径 %q", got)
	}
	for _, dir := range []string{ref.SubPath, "/资料/子目录"} {
		es := listAll(t, ss, dir)
		if len(es) != 1 || es[0].Path != "/资料/子目录/deep.bin" {
			t.Errorf("List(%s)：%v", dir, es)
		}
	}
	// 上级目录照常可列，且路径一致
	docs := byPath(listAll(t, ss, "/资料"))
	if docs["/资料/子目录"].ID != tr.sub {
		t.Errorf("上级目录里的子目录：%v", docs)
	}
	// 不在分享里的目录
	other := f.addPubFile("sharer-root", "别的", nil)
	u2, _ := url.Parse("https://www.alipan.com/s/" + testShareID + "/folder/" + other)
	ref2, _ := parseShareURL(u2, "")
	if _, err := anonOpen(t, f, ref2); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("链接指向分享外的目录：%v", err)
	}
}

func saveSetup(t *testing.T, async bool) (*fakeDrive, *storage, sharerTree, vfs.ShareSession, string) {
	t.Helper()
	old := taskPollInterval
	taskPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { taskPollInterval = old })
	f := newFake(t, true)
	tr := buildSharer(f)
	f.addPubShare(testShareID, "x9k2", tr.docs, tr.dup1, tr.dup2, tr.big, tr.movie)
	f.shares2().asyncDirs = async
	s, _ := openTest(t, f, nil)
	if err := s.Mkdir(context.Background(), "/转存"); err != nil {
		t.Fatal(err)
	}
	ss, err := s.OpenShare(context.Background(), vfs.ShareRef{Provider: providerID, ID: testShareID, Password: "x9k2"})
	if err != nil {
		t.Fatalf("OpenShare：%v", err)
	}
	if ss.Anonymous() {
		t.Errorf("用存储打开的会话不应是匿名")
	}
	return f, s, tr, ss, f.childID("root", "转存")
}

func TestShareSave(t *testing.T) {
	f, s, _, ss, dstID := saveSetup(t, true)
	ctx := context.Background()
	root := byPath(listAll(t, ss, "/"))
	sel := []vfs.ShareEntry{root["/资料"], root["/同名.txt"], root["/同名.txt (2)"], root["/movie.mkv"]}
	// 先列一次目标目录，确认转存后目录缓存失效
	if _, err := s.List(ctx, "/转存", vfs.ListOptions{}); err != nil {
		t.Fatal(err)
	}
	var last [2]int
	res, err := s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: sel, DstDir: "/转存",
		Progress: func(d, n int) { last = [2]int{d, n} }})
	if err != nil {
		t.Fatalf("SaveShare：%v", err)
	}
	if last != [2]int{4, 4} {
		t.Errorf("进度 %v", last)
	}
	if len(res.Saved) != 4 || res.Saved[0] != "/转存/资料" || len(res.Failed) != 0 {
		t.Errorf("结果 %+v", res)
	}
	got := f.userTree(dstID)
	want := map[string]string{"/资料": "<dir>", "/资料/a.txt": "AAA", "/资料/b.txt": "BB", "/资料/子目录": "<dir>",
		"/资料/子目录/deep.bin": "deep", "/同名.txt": "one", "/同名.txt(1)": "two", "/movie.mkv": "MOVIE"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("网盘里的内容\n得到 %v\n期望 %v", got, want)
	}
	if f.pub.taskPolls < 3 {
		t.Errorf("目录转存应轮询异步任务（%d 次）", f.pub.taskPolls)
	}
	page, err := s.List(ctx, "/转存", vfs.ListOptions{})
	if err != nil || len(page.Entries) != 4 {
		t.Errorf("转存后列目标目录：%d %v", len(page.Entries), err)
	}
}

func TestShareSaveBatches(t *testing.T) {
	f, s, _, ss, dstID := saveSetup(t, false)
	listAll(t, ss, "/")
	big := listAll(t, ss, "/大目录")[:120]
	res, err := s.SaveShare(context.Background(), ss, vfs.ShareSaveOptions{Entries: big, DstDir: "/转存"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Saved) != 120 || !reflect.DeepEqual(f.pub.batchSizes, []int{50, 50, 20}) {
		t.Errorf("分批：%v，保存 %d", f.pub.batchSizes, len(res.Saved))
	}
	if n := len(f.userTree(dstID)); n != 120 {
		t.Errorf("网盘里 %d 个", n)
	}
}

func TestShareSaveConflict(t *testing.T) {
	f, s, _, ss, dstID := saveSetup(t, false)
	ctx := context.Background()
	root := byPath(listAll(t, ss, "/"))
	if _, err := s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{root["/movie.mkv"]}, DstDir: "/转存"}); err != nil {
		t.Fatal(err)
	}
	sel := []vfs.ShareEntry{root["/movie.mkv"], root["/同名.txt"]}
	res, err := s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: sel, DstDir: "/转存", Conflict: "skip"})
	if err != nil || !reflect.DeepEqual(res.Skipped, []string{"/movie.mkv"}) || len(res.Saved) != 1 {
		t.Errorf("skip：%+v %v", res, err)
	}
	_, err = s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: sel, DstDir: "/转存", Conflict: "error"})
	if !errors.Is(err, vfs.ErrExist) {
		t.Errorf("error：%v", err)
	}
	_, err = s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: sel, DstDir: "/转存", Conflict: "overwrite"})
	if !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("overwrite：%v", err)
	}
	res, err = s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: sel[:1], DstDir: "/转存"})
	if err != nil || res.Note == "" {
		t.Errorf("rename：%+v %v", res, err)
	}
	tree := f.userTree(dstID)
	if tree["/movie.mkv(1)"] != "MOVIE" || len(tree) != 3 {
		t.Errorf("网盘里 %v", tree)
	}
}

func TestShareSaveLimitsAndFailures(t *testing.T) {
	f, s, tr, ss, _ := saveSetup(t, true)
	ctx := context.Background()
	listAll(t, ss, "/")
	big := listAll(t, ss, "/大目录")[:10]

	// 单次上限：超过的条目报上限，整个转存以 quota_exceeded 结束，已保存的照常返回
	f.mu.Lock()
	f.pub.saveLimit = 4
	f.mu.Unlock()
	res, err := s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: big, DstDir: "/转存"})
	if !errors.Is(err, vfs.ErrQuotaExceeded) || len(res.Saved) != 4 || len(res.Failed) != 6 {
		t.Errorf("上限：%v，保存 %d 失败 %d", err, len(res.Saved), len(res.Failed))
	}
	f.mu.Lock()
	f.pub.saveLimit = 0
	f.pub.itemErr[tr.movie] = 400
	f.pub.itemErrCode = "InvalidParameter.FileId"
	f.mu.Unlock()

	// 单项普通错误：记在 Failed，不影响其他条目
	root := byPath(listAll(t, ss, "/"))
	res, err = s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{root["/movie.mkv"], root["/同名.txt"]}, DstDir: "/转存"})
	if err != nil || len(res.Saved) != 1 || res.Failed["/movie.mkv"] == "" {
		t.Errorf("单项失败：%+v %v", res, err)
	}

	// 异步任务失败
	f.mu.Lock()
	f.pub.taskFail = "InternalFail"
	f.mu.Unlock()
	res, err = s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{root["/资料"]}, DstDir: "/转存"})
	if err != nil || res.Failed["/资料"] == "" {
		t.Errorf("异步任务失败：%+v %v", res, err)
	}
	f.mu.Lock()
	f.pub.taskFail = "QuotaExhausted.Drive"
	f.mu.Unlock()
	_, err = s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{root["/资料"]}, DstDir: "/转存"})
	if !errors.Is(err, vfs.ErrQuotaExceeded) {
		t.Errorf("容量不足：%v", err)
	}

	// 风控
	f.mu.Lock()
	f.pub.taskFail = ""
	f.pub.itemErr[tr.dup2] = 403
	f.pub.itemErrCode = "CaptchaRequired"
	f.mu.Unlock()
	_, err = s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{root["/同名.txt (2)"]}, DstDir: "/转存"})
	if !errors.Is(err, vfs.ErrVerificationRequired) {
		t.Errorf("风控：%v", err)
	}

	// 分享在转存前失效
	f.mu.Lock()
	f.pub.itemErr = map[string]int{}
	f.pub.shares[testShareID].state = "cancelled"
	f.mu.Unlock()
	f.expireShareTokens()
	_, err = s.SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{root["/同名.txt"]}, DstDir: "/转存"})
	if !errors.Is(err, vfs.ErrShareUnavailable) {
		t.Errorf("分享已取消：%v", err)
	}
}

func TestShareSaveTokenExpiredAndAnonymousSession(t *testing.T) {
	f, s, _, _, dstID := saveSetup(t, false)
	ctx := context.Background()
	anon, err := anonOpen(t, f, vfs.ShareRef{Provider: providerID, ID: testShareID, Password: "x9k2"})
	if err != nil {
		t.Fatal(err)
	}
	root := byPath(listAll(t, anon, "/"))
	issued := f.pub.tokenIssued
	f.expireShareTokens()
	res, err := s.SaveShare(ctx, anon, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{root["/movie.mkv"]}, DstDir: "/转存"})
	if err != nil || len(res.Saved) != 1 {
		t.Fatalf("匿名会话 + 令牌过期：%+v %v", res, err)
	}
	if f.pub.tokenIssued != issued+1 {
		t.Errorf("应重新换取一次分享令牌（%d → %d）", issued, f.pub.tokenIssued)
	}
	if f.userTree(dstID)["/movie.mkv"] != "MOVIE" {
		t.Errorf("没有转存成功")
	}
}

func TestShareSessionConcurrent(t *testing.T) {
	f := newFake(t, true)
	tr := buildSharer(f)
	f.addPubShare(testShareID, "", tr.docs, tr.dup1, tr.dup2, tr.big)
	ss, err := anonOpen(t, f, vfs.ShareRef{Provider: providerID, ID: testShareID})
	if err != nil {
		t.Fatal(err)
	}
	f.expireShareTokens()
	done := make(chan map[string]vfs.ShareEntry, 8)
	for i := 0; i < 8; i++ {
		go func() {
			es, _, err := ss.List(context.Background(), "/", "")
			if err != nil {
				t.Errorf("并发 List：%v", err)
			}
			done <- byPath(es)
		}()
	}
	var first map[string]vfs.ShareEntry
	for i := 0; i < 8; i++ {
		m := <-done
		if first == nil {
			first = m
		} else if m["/同名.txt (2)"].ID != first["/同名.txt (2)"].ID {
			t.Errorf("并发列出时重名路径不一致")
		}
	}
}

type otherSession struct{ vfs.ShareSession }

func TestShareOpenPlatformAndForeign(t *testing.T) {
	f := newFake(t, false)
	tr := buildSharer(f)
	f.addPubShare(testShareID, "", tr.movie)
	s, _ := openTest(t, f, nil)
	ctx := context.Background()
	_, err := s.OpenShare(ctx, vfs.ShareRef{Provider: providerID, ID: testShareID})
	if !errors.Is(err, vfs.ErrNotSupported) || !strings.Contains(err.Error(), "网页登录") {
		t.Errorf("开放平台 OpenShare：%v", err)
	}
	anon, err := anonOpen(t, f, vfs.ShareRef{Provider: providerID, ID: testShareID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveShare(ctx, anon, vfs.ShareSaveOptions{DstDir: "/"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("开放平台 SaveShare：%v", err)
	}
	if _, err := s.OpenShare(ctx, vfs.ShareRef{Provider: "baidu", ID: "1abc"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("别的网盘：%v", err)
	}

	fw := newFake(t, true)
	sw, _ := openTest(t, fw, nil)
	if _, err := sw.SaveShare(ctx, otherSession{}, vfs.ShareSaveOptions{DstDir: "/"}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("别的驱动的会话：%v", err)
	}
}
