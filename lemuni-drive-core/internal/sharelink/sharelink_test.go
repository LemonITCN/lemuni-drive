package sharelink_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink/sharetest"
)

var ctx = context.Background()

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newSvc(t *testing.T, opt sharelink.Options) (*enginetest.Env, *sharelink.Service, *clock) {
	t.Helper()
	env := enginetest.New(t)
	c := &clock{t: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)}
	opt.Engine = env.Engine
	if opt.Now == nil {
		opt.Now = c.now
	}
	return env, sharelink.New(opt), c
}

// demoShare 建一个带目录、分页与危险文件名的分享。
func demoShare(provider, pwd string) *sharetest.Share {
	s := sharetest.Add(provider, enginetest.UniqueBucket(), pwd, "演示分享\x07")
	s.Put("/a.txt", "1").Put("/docs/b.txt", "22").Put("/docs/sub/c.txt", "333").Put("/docs/sub/d.mp4", "4444").Put("/e\x1bvil.txt", "55555")
	return s
}

func link(s *sharetest.Share) string {
	host := "pan.share.test"
	if s.Provider == "memshare2" {
		host = "pan2.share.test"
	}
	return "https://" + host + "/s/" + s.ID
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return apierr.From(err).Code
}

func TestParse(t *testing.T) {
	text := "资料在这里 链接: https://pan.share.test/s/abc，提取码：x1Y2 复制这段内容\n" +
		"另一个 pan2.share.test/s/def?pwd=qq11&dir=/sub 还有 https://pan.xunlei.com/s/zzz 和 https://www.lanzoux.com/iAbc 密码:9999\n" +
		"首页 https://pan.xunlei.com/ 不算，短链 t.cn/AbCdEf 邮箱 me@pan.share.test 不算"
	links := sharelink.Parse(text)
	want := []struct {
		provider  string
		supported bool
		id        string
		pwd       string
	}{
		{"memshare", true, "abc", "x1Y2"},
		{"memshare2", true, "def", "qq11"},
		{"xunlei", false, "", ""},
		{"lanzou", false, "", ""},
		{sharelink.ProviderShortLink, true, "", ""},
	}
	if len(links) != len(want) {
		t.Fatalf("识别出 %d 个：%+v", len(links), links)
	}
	for i, w := range want {
		l := links[i]
		if l.Provider != w.provider || l.Supported != w.supported || l.ID != w.id || l.Ref().Password != w.pwd {
			t.Fatalf("第 %d 个：%+v 提取码 %q", i, l, l.Ref().Password)
		}
		if strings.Contains(l.URL, "pwd") || strings.Contains(l.URL, "qq11") || strings.Contains(l.URL, "x1Y2") {
			t.Fatalf("规范化地址里不能有提取码：%s", l.URL)
		}
	}
	if links[1].SubPath != "/sub" || !links[1].HasPassword || links[3].ProviderName != "蓝奏云" || !links[3].HasPassword {
		t.Fatalf("子目录 / 不支持网盘的提取码：%+v %+v", links[1], links[3])
	}

	// 提取码只取紧跟在自己后面的（下一个链接之前）
	links = sharelink.Parse("https://pan.share.test/s/a1 https://pan.share.test/s/a2 提取码 abcd")
	if len(links) != 2 || links[0].HasPassword || links[1].Ref().Password != "abcd" {
		t.Fatalf("就近提取码：%+v", links)
	}
	// 超过 60 个字符的不算
	links = sharelink.Parse("https://pan.share.test/s/a3 " + strings.Repeat("说", 61) + " 提取码 abcd")
	if len(links) != 1 || links[0].HasPassword {
		t.Fatalf("60 个字符以外：%+v", links)
	}
	// 9 位以上不是提取码；重复链接去重并补上提取码
	links = sharelink.Parse("https://pan.share.test/s/a4 code=abcdefghij https://pan.share.test/s/a4 pwd:zz99")
	if len(links) != 1 || links[0].Ref().Password != "zz99" {
		t.Fatalf("去重 / 长度：%+v", links)
	}
	if len(sharelink.Parse("没有链接 file.txt v1.2.3 example.com")) != 0 {
		t.Fatal("普通文字不应识别出链接")
	}
}

func TestShortLink(t *testing.T) {
	s := demoShare("memshare", "")
	sharelink.RegisterShortHost("short.test")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/a":
			http.Redirect(w, r, "http://short.test/b", http.StatusFound)
		case "/b":
			http.Redirect(w, r, link(s), http.StatusMovedPermanently)
		case "/evil":
			http.Redirect(w, r, "http://169.254.169.254/latest", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "http://short.test/loop", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}}
	env, svc, _ := newSvc(t, sharelink.Options{HTTPClient: hc})
	_ = env
	links := sharelink.Parse("看这个 http://short.test/a 提取码 abcd")
	if len(links) != 1 || links[0].Provider != sharelink.ProviderShortLink || !links[0].Supported {
		t.Fatalf("短链识别：%+v", links)
	}
	res, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: "http://short.test/a"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Provider != "memshare" || res.Link != link(s) || res.OpenedVia != sharelink.Anonymous {
		t.Fatalf("短链解析：%+v", res)
	}
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: "http://short.test/evil"}); code(err) != apierr.CodeBadRequest {
		t.Fatalf("跳到未知地址应拒绝：%v", err)
	}
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: "http://short.test/loop"}); code(err) != apierr.CodeBadRequest {
		t.Fatalf("跳转过多应拒绝：%v", err)
	}
}

func TestInspect(t *testing.T) {
	env, svc, _ := newSvc(t, sharelink.Options{InspectPerMinute: -1})
	s := demoShare("memshare", "k9k9")

	// 没有提取码 / 提取码不对
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: link(s)}); code(err) != apierr.CodeSharePassword {
		t.Fatalf("缺提取码：%v", err)
	}
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: link(s) + " 提取码 zzzz"}); code(err) != apierr.CodeSharePassword {
		t.Fatalf("错提取码：%v", err)
	}
	// 显式提取码优先于文字里识别出的
	res, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: link(s) + " 提取码 zzzz", Password: "k9k9"})
	if err != nil {
		t.Fatal(err)
	}
	if res.OpenedVia != sharelink.Anonymous || res.Path != "/" || len(res.Entries) != 3 {
		t.Fatalf("根目录：%+v", res)
	}
	names := []string{}
	for _, e := range res.Entries {
		names = append(names, e.Name)
	}
	if strings.Join(names, ",") != "a.txt,docs,evil.txt" {
		t.Fatalf("名字（应去掉控制字符）：%v", names)
	}
	if res.Info.Title != "演示分享" || strings.ContainsRune(res.Info.Owner, 0x1b) {
		t.Fatalf("标题 / 分享者应去掉控制字符：%+v", res.Info)
	}
	if res.Stats.Files != 2 || res.Stats.Dirs != 1 || res.Stats.Size != 6 || len(res.CanSaveTo) != 0 {
		t.Fatalf("统计：%+v", res)
	}

	// 全部展开：网盘没给统计时补上
	text := link(s) + "?pwd=k9k9"
	res, err = svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text, Depth: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 7 || res.Info.FileCount != 5 || res.Info.TotalSize != 15 || res.Truncated {
		t.Fatalf("全部展开：%d %+v", len(res.Entries), res.Info)
	}
	// 截断与续读：每次 3 条，拼起来与一次列出的一样
	var got []string
	cursor := ""
	for i := 0; i < 5; i++ {
		r, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text, Depth: 10, MaxEntries: 3, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range r.Entries {
			got = append(got, e.Path)
		}
		if r.Truncated != (r.NextCursor != "") {
			t.Fatalf("truncated 与 next_cursor 不一致：%+v", r)
		}
		if !r.Truncated {
			break
		}
		cursor = r.NextCursor
	}
	var all []string
	for _, e := range res.Entries {
		all = append(all, e.Path)
	}
	if strings.Join(got, "|") != strings.Join(all, "|") {
		t.Fatalf("续读结果不一致：\n%v\n%v", got, all)
	}
	// 游标不能拿去读别的分享
	other := demoShare("memshare", "")
	r, _ := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text, Depth: 10, MaxEntries: 1})
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: link(other), Cursor: r.NextCursor}); code(err) != apierr.CodeBadRequest {
		t.Fatalf("别的分享的游标：%v", err)
	}
	// 子目录
	r, err = svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text, Path: "docs/sub"})
	if err != nil || r.Path != "/docs/sub" || len(r.Entries) != 2 {
		t.Fatalf("子目录：%+v %v", r, err)
	}
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text, Path: "/nope"}); code(err) != apierr.CodeNotFound {
		t.Fatalf("不存在的目录：%v", err)
	}
	// 失效与人工验证（缓存的会话也要报出来）
	s.SetVerify(true)
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text}); code(err) != apierr.CodeVerificationRequired {
		t.Fatalf("人工验证：%v", err)
	}
	s.SetVerify(false)
	s.SetUnavailable(true)
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text}); code(err) != apierr.CodeShareUnavailable {
		t.Fatalf("失效：%v", err)
	}
	// 不支持的网盘与没有链接
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: "https://pan.xunlei.com/s/abc"}); code(err) != apierr.CodeNotSupported {
		t.Fatalf("不支持的网盘：%v", err)
	}
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: "没有链接"}); code(err) != apierr.CodeBadRequest {
		t.Fatalf("没有链接：%v", err)
	}
	// 审计：记了 share.inspect，但任何字段里都没有提取码
	list, _, err := env.Audit.List(ctx, audit.Query{Action: "share.inspect", Limit: 100})
	if err != nil || len(list) == 0 {
		t.Fatalf("审计：%v %d", err, len(list))
	}
	for _, a := range list {
		if strings.Contains(a.Path, "k9k9") || strings.Contains(a.Path2, "k9k9") || strings.Contains(a.Error, "k9k9") || strings.Contains(fmtDetail(a.Detail), "k9k9") {
			t.Fatalf("审计里出现了提取码：%+v", a)
		}
	}
}

func fmtDetail(m map[string]any) string {
	var b strings.Builder
	for k, v := range m {
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(toString(v), "\n", " "), "\t", " ")))
		b.WriteString(";")
	}
	return b.String()
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	default:
		return ""
	}
}

func TestOpenOrderAndPermissions(t *testing.T) {
	env, svc, _ := newSvc(t, sharelink.Options{InspectPerMinute: -1})
	s2 := demoShare("memshare2", "")
	text := link(s2)
	// memshare2 不能匿名打开：没有存储时说明要先添加
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text}); code(err) != apierr.CodeNotSupported ||
		!strings.Contains(apierr.From(err).Message, "请先添加") {
		t.Fatalf("没有存储：%v", err)
	}
	env.Add(t, "b-disk", "memshare2", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "a-disk", "memshare2", map[string]any{"bucket": enginetest.UniqueBucket(), "no_share": true}) // 开放平台模式：跳过
	env.Add(t, "c-disk", "memshare2", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "obj", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	res, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text})
	if err != nil || res.OpenedVia != "b-disk" {
		t.Fatalf("按名字取第一个能打开的：%+v %v", res, err)
	}
	if strings.Join(res.CanSaveTo, ",") != "b-disk,c-disk" {
		t.Fatalf("can_save_to：%v", res.CanSaveTo)
	}
	res, err = svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text, ViaStorage: "c-disk"})
	if err != nil || res.OpenedVia != "c-disk" {
		t.Fatalf("via_storage：%+v %v", res, err)
	}
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text, ViaStorage: "obj"}); code(err) != apierr.CodeInvalidConfig {
		t.Fatalf("via_storage 不是该网盘：%v", err)
	}
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text, ViaStorage: "a-disk"}); code(err) != apierr.CodeNotSupported {
		t.Fatalf("via_storage 不支持分享：%v", err)
	}

	// 普通账号：没有授权时看不见任何存储
	u := env.User(t, "bob", false)
	if _, err := svc.Inspect(ctx, u, sharelink.InspectRequest{Text: text}); code(err) != apierr.CodeNotSupported {
		t.Fatalf("无授权：%v", err)
	}
	if _, err := svc.Inspect(ctx, u, sharelink.InspectRequest{Text: text, ViaStorage: "b-disk"}); code(err) != apierr.CodeNotFound {
		t.Fatalf("无授权的 via_storage：%v", err)
	}
	// read 授权：能用它打开，但不能转存（can_save_to 为空）
	env.Grant(t, u.UserID, "c-disk", "/", "read")
	res, err = svc.Inspect(ctx, u, sharelink.InspectRequest{Text: text})
	if err != nil || res.OpenedVia != "c-disk" || len(res.CanSaveTo) != 0 {
		t.Fatalf("read 授权：%+v %v", res, err)
	}
	// 只授权了子目录的 read：不能用这个存储的身份打开
	env.Grant(t, u.UserID, "b-disk", "/sub", "write")
	res, err = svc.Inspect(ctx, u, sharelink.InspectRequest{Text: text})
	if err != nil || res.OpenedVia != "c-disk" {
		t.Fatalf("子目录授权不算存储身份：%+v %v", res, err)
	}

	// MCP 令牌：「对 AI 隐藏」的存储不出现；令牌范围收窄后只剩授权的存储
	hidden := true
	name := "hidden-disk"
	if _, err := env.Engine.Storages().Add(ctx, enginetest.Owner, engine.StorageInput{Name: &name, Driver: "memshare2", HiddenAI: &hidden,
		Config: map[string]any{"bucket": enginetest.UniqueBucket()}}); err != nil {
		t.Fatal(err)
	}
	ai := &engine.Principal{LocalOwner: true, Source: engine.SourceMCP, TokenID: 7,
		Token: &engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermManage}}}}
	res, err = svc.Inspect(ctx, ai, sharelink.InspectRequest{Text: text})
	if err != nil || res.OpenedVia != "b-disk" || strings.Contains(strings.Join(res.CanSaveTo, ","), "hidden") {
		t.Fatalf("AI 身份：%+v %v", res, err)
	}
	if _, err := svc.Inspect(ctx, ai, sharelink.InspectRequest{Text: text, ViaStorage: "hidden-disk"}); code(err) != apierr.CodeNotFound {
		t.Fatalf("对 AI 隐藏的 via_storage：%v", err)
	}
	human, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text})
	if err != nil || !strings.Contains(strings.Join(human.CanSaveTo, ","), "hidden-disk") {
		t.Fatalf("对人可见：%+v %v", human, err)
	}
	narrow := &engine.Principal{LocalOwner: true, Source: engine.SourceMCP, TokenID: 8,
		Token: &engine.TokenScope{Storages: []engine.PathGrant{{Path: "/c-disk", Perm: engine.PermRead}}}}
	res, err = svc.Inspect(ctx, narrow, sharelink.InspectRequest{Text: text})
	if err != nil || res.OpenedVia != "c-disk" || len(res.CanSaveTo) != 0 {
		t.Fatalf("令牌收窄：%+v %v", res, err)
	}
	none := &engine.Principal{LocalOwner: true, Source: engine.SourceMCP, TokenID: 9,
		Token: &engine.TokenScope{Storages: []engine.PathGrant{{Path: "/obj", Perm: engine.PermWrite}}}}
	if _, err := svc.Inspect(ctx, none, sharelink.InspectRequest{Text: text}); code(err) != apierr.CodeNotSupported {
		t.Fatalf("令牌里没有该网盘的存储：%v", err)
	}
}

func TestSessionCache(t *testing.T) {
	env, svc, clk := newSvc(t, sharelink.Options{InspectPerMinute: -1, MaxSessions: 2})
	s := demoShare("memshare", "")
	text := link(s)
	before := sharetest.Opens.Load()
	for i := 0; i < 3; i++ {
		if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	if n := sharetest.Opens.Load() - before; n != 1 {
		t.Fatalf("同一账号应复用会话，实际打开 %d 次", n)
	}
	// 不同账号不共享
	u := env.User(t, "carol", false)
	if _, err := svc.Inspect(ctx, u, sharelink.InspectRequest{Text: text}); err != nil {
		t.Fatal(err)
	}
	if n := sharetest.Opens.Load() - before; n != 2 {
		t.Fatalf("不同账号不能共享会话，实际打开 %d 次", n)
	}
	// 同一账号的不同令牌也不共享
	ai := &engine.Principal{LocalOwner: true, Source: engine.SourceMCP, TokenID: 3,
		Token: &engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermRead}}}}
	if _, err := svc.Inspect(ctx, ai, sharelink.InspectRequest{Text: text}); err != nil {
		t.Fatal(err)
	}
	if n := sharetest.Opens.Load() - before; n != 3 {
		t.Fatalf("令牌会话，实际打开 %d 次", n)
	}
	// 10 分钟没访问过期
	clk.add(11 * time.Minute)
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: text}); err != nil {
		t.Fatal(err)
	}
	if n := sharetest.Opens.Load() - before; n != 4 {
		t.Fatalf("过期后应重新打开，实际 %d 次", n)
	}
	// 每账号上限（carol 的会话已过期，重新打开一个）
	if _, err := svc.Inspect(ctx, u, sharelink.InspectRequest{Text: text}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		x := demoShare("memshare", "")
		if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: link(x)}); err != nil {
			t.Fatal(err)
		}
	}
	if n := svc.CacheCount("u0"); n != 2 {
		t.Fatalf("每账号最多 2 个（测试设置），实际 %d", n)
	}
	if n := svc.CacheCount("u" + itoa(u.UserID)); n != 1 {
		t.Fatalf("别的账号不受影响：%d", n)
	}
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestRateLimit(t *testing.T) {
	env, svc, clk := newSvc(t, sharelink.Options{InspectPerMinute: 3})
	s := demoShare("memshare", "")
	for i := 0; i < 3; i++ {
		if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: link(s)}); err != nil {
			t.Fatal(err)
		}
	}
	_, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: link(s)})
	if code(err) != apierr.CodeRateLimited || apierr.From(err).RetryAfter <= 0 {
		t.Fatalf("超过每分钟次数：%v", err)
	}
	u := env.User(t, "dave", false)
	if _, err := svc.Inspect(ctx, u, sharelink.InspectRequest{Text: link(s)}); err != nil {
		t.Fatalf("别的账号不受影响：%v", err)
	}
	clk.add(61 * time.Second)
	if _, err := svc.Inspect(ctx, enginetest.Owner, sharelink.InspectRequest{Text: link(s)}); err != nil {
		t.Fatalf("一分钟后恢复：%v", err)
	}
	// 没有任务服务时转存报不支持
	if _, err := svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: link(s), All: true, Target: "/x"}); !errors.Is(err, apierr.New(apierr.CodeNotSupported, "")) && code(err) != apierr.CodeNotSupported {
		t.Fatalf("没有任务服务：%v", err)
	}
}
