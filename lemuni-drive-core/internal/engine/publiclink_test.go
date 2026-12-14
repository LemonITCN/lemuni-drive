package engine_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func linkEnv(t *testing.T, driver string) (*enginetest.Env, string) {
	t.Helper()
	env := enginetest.New(t)
	b := enginetest.UniqueBucket()
	env.Add(t, "s", driver, map[string]any{"bucket": b, "public": true})
	env.Put(t, "/s/a.txt", "a")
	env.Put(t, "/s/d/b.txt", "bb")
	env.Put(t, "/s/d/e/c.txt", "ccc")
	// 内部目录（模拟回收站）不能导出
	if _, err := enginetest.Bucket(b).Put(ctx, vfs.TrashDir+"/x.txt", strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
		t.Fatal(err)
	}
	return env, b
}

func token(perm engine.Perm, path string) *engine.Principal {
	return &engine.Principal{LocalOwner: true, Source: engine.SourceMCP, TokenID: 3,
		Token: &engine.TokenScope{Storages: []engine.PathGrant{{Path: path, Perm: perm}}}}
}

func TestPublicLinkPermAndAudit(t *testing.T) {
	env, b := linkEnv(t, "memlink")
	reader := token(engine.PermRead, "/s")
	writer := token(engine.PermWrite, "/s")

	// read 可以看信息
	info, err := env.Engine.PublicLinkInfo(ctx, reader, "/s/a.txt")
	if err != nil || info.Public == nil || !*info.Public || len(info.Domains) != 2 || info.MaxExpires != 7*24*time.Hour {
		t.Fatalf("info：%+v %v", info, err)
	}
	// 目录也行（按桶判断）
	if _, err := env.Engine.PublicLinkInfo(ctx, reader, "/s/d"); err != nil {
		t.Fatalf("目录 info：%v", err)
	}
	// read 不能生成
	_, err = env.Engine.PublicLink(ctx, reader, "/s/a.txt", vfs.PublicLinkOptions{})
	is(t, err, vfs.ErrPermission, "只读令牌生成访问链接")
	// write 可以；顺带给出公共读状态
	c, ids := engine.WithAuditIDs(ctx)
	res, err := env.Engine.PublicLink(c, writer, "/s/a.txt", vfs.PublicLinkOptions{Signed: true, Expires: 40 * time.Minute})
	if err != nil || !res.Signed || !strings.Contains(res.URL, "exp=2400") || res.Public == nil || !*res.Public || res.Domain != b+".obj.test" {
		t.Fatalf("生成：%+v %v", res, err)
	}
	e, err := env.Audit.Get(ctx, ids.IDs()[0])
	if err != nil || e.Action != "link.public" || e.Path != "/s/a.txt" || !e.OK || e.Detail["signed"] != true ||
		e.Detail["expires_seconds"] != float64(2400) || e.Detail["domain"] != b+".obj.test" {
		t.Fatalf("审计：%+v %v", e, err)
	}
	if strings.Contains(e.Error, "sig=") || strings.Contains(e.Path, "sig=") {
		t.Fatal("审计里不能有地址")
	}
	// 不可签名的域名、带签名但没有有效期、目录
	_, err = env.Engine.PublicLink(ctx, writer, "/s/a.txt", vfs.PublicLinkOptions{Domain: "cdn." + b + ".test", Signed: true, Expires: time.Hour})
	is(t, err, vfs.ErrInvalidArgument, "CDN 域名签名")
	_, err = env.Engine.PublicLink(ctx, writer, "/s/a.txt", vfs.PublicLinkOptions{Signed: true})
	is(t, err, vfs.ErrInvalidArgument, "缺有效期")
	_, err = env.Engine.PublicLink(ctx, writer, "/s/d", vfs.PublicLinkOptions{})
	is(t, err, vfs.ErrIsDir, "目录")
	// 内部目录不可见
	_, err = env.Engine.PublicLink(ctx, enginetest.Owner, "/s"+vfs.TrashDir+"/x.txt", vfs.PublicLinkOptions{})
	is(t, err, vfs.ErrNotExist, "内部目录")
	// 对 AI 隐藏的存储
	if _, err := env.Engine.Storages().Update(ctx, enginetest.Owner, idOf(t, env, "s"), engine.StorageInput{HiddenAI: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	_, err = env.Engine.PublicLinkInfo(ctx, writer, "/s/a.txt")
	is(t, err, vfs.ErrNotExist, "对 AI 隐藏")

	// 不支持的驱动
	env.Add(t, "m", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Put(t, "/m/a.txt", "a")
	_, err = env.Engine.PublicLinkInfo(ctx, enginetest.Owner, "/m/a.txt")
	is(t, err, vfs.ErrNotSupported, "不支持")
}

func TestExportPublicLinks(t *testing.T) {
	env, b := linkEnv(t, "memlink")
	st := enginetest.Stats(b)
	owner := enginetest.Owner

	export := func(p *engine.Principal, dir string, opt engine.PublicLinkExport) (string, engine.PublicLinkExportResult, [2]any, error) {
		t.Helper()
		var buf bytes.Buffer
		var ready [2]any
		opt.Ready = func(n int, tr bool) { ready = [2]any{n, tr} }
		res, err := env.Engine.ExportPublicLinks(ctx, p, dir, opt, &buf)
		return buf.String(), res, ready, err
	}

	// txt、递归、批量接口只准备一次、不逐个查
	out, res, ready, err := export(owner, "/s", engine.PublicLinkExport{Recursive: true})
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if err != nil || res.Count != 3 || res.Truncated || len(lines) != 3 || ready != [2]any{3, false} || strings.Contains(out, "x.txt") {
		t.Fatalf("txt：%q %+v %v %v", out, res, ready, err)
	}
	if st.Batch.Load() != 1 || st.Link.Load() != 0 || st.BatchLink.Load() != 3 {
		t.Fatalf("应走批量接口：batch=%d link=%d", st.Batch.Load(), st.Link.Load())
	}
	// 不递归
	out, res, _, err = export(owner, "/s", engine.PublicLinkExport{Recursive: false})
	if err != nil || res.Count != 1 || strings.TrimSpace(out) != "https://"+b+".obj.test/a.txt" {
		t.Fatalf("不递归：%q %+v %v", out, res, err)
	}
	// csv：BOM + 表头 + 签名过期时间
	out, res, _, err = export(owner, "/s/d", engine.PublicLinkExport{Recursive: true, Format: engine.ExportCSV,
		Link: vfs.PublicLinkOptions{Signed: true, Expires: time.Hour}})
	if err != nil || res.Count != 2 || !strings.HasPrefix(out, "\uFEFFpath,name,size,url,expires\n") ||
		!strings.Contains(out, "/s/d/b.txt,b.txt,2,https://"+b+".obj.test/d/b.txt?sig=fake&exp=3600,20") {
		t.Fatalf("csv：%q %+v %v", out, res, err)
	}
	// 截断
	_, res, ready, err = export(owner, "/s", engine.PublicLinkExport{Recursive: true, Limit: 2})
	if err != nil || res.Count != 2 || !res.Truncated || ready != [2]any{2, true} {
		t.Fatalf("截断：%+v %v %v", res, ready, err)
	}
	// 参数不对时在写出任何内容之前报错
	out, _, ready, err = export(owner, "/s", engine.PublicLinkExport{Recursive: true, Link: vfs.PublicLinkOptions{Domain: "evil.test"}})
	is(t, err, vfs.ErrInvalidArgument, "域名不对")
	if out != "" || ready[0] != nil {
		t.Fatalf("报错前不应写出：%q %v", out, ready)
	}
	_, _, _, err = export(owner, "/s", engine.PublicLinkExport{Format: "xls"})
	is(t, err, vfs.ErrInvalidArgument, "格式")
	_, _, _, err = export(owner, "/s/a.txt", engine.PublicLinkExport{})
	is(t, err, vfs.ErrNotDir, "文件")

	// 权限：read 不能导出；只授权子目录的令牌只能导出子目录
	_, _, _, err = export(token(engine.PermRead, "/s"), "/s", engine.PublicLinkExport{})
	is(t, err, vfs.ErrPermission, "只读令牌导出")
	sub := token(engine.PermWrite, "/s/d")
	_, _, _, err = export(sub, "/s", engine.PublicLinkExport{Recursive: true})
	is(t, err, vfs.ErrPermission, "子目录令牌导出根")
	out, res, _, err = export(sub, "/s/d", engine.PublicLinkExport{Recursive: true})
	if err != nil || res.Count != 2 || strings.Contains(out, "a.txt") {
		t.Fatalf("子目录令牌：%q %+v %v", out, res, err)
	}
	// 审计
	c, ids := engine.WithAuditIDs(ctx)
	if _, err := env.Engine.ExportPublicLinks(c, owner, "/s", engine.PublicLinkExport{Recursive: true}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	e, err := env.Audit.Get(ctx, ids.IDs()[0])
	if err != nil || e.Action != "link.public_export" || e.Path != "/s" || e.Detail["count"] != float64(3) {
		t.Fatalf("审计：%+v %v", e, err)
	}
}

func TestExportPublicLinksFallback(t *testing.T) {
	env, b := linkEnv(t, "memlinkslow")
	var buf bytes.Buffer
	res, err := env.Engine.ExportPublicLinks(ctx, enginetest.Owner, "/s", engine.PublicLinkExport{Recursive: true}, &buf)
	if err != nil || res.Count != 3 {
		t.Fatalf("逐个生成：%+v %v", res, err)
	}
	if st := enginetest.Stats(b); st.Link.Load() != 3 || st.Batch.Load() != 0 {
		t.Fatalf("应逐个调用 PublicLink：link=%d batch=%d", st.Link.Load(), st.Batch.Load())
	}
}
