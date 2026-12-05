package uc

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/quark/quarkfake"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestShareParse(t *testing.T) {
	p, ok := vfs.LookupShareProvider("uc")
	if !ok || p.OpenAnonymous == nil || p.Name != "UC 网盘" {
		t.Fatal("UC 分享能力没有注册")
	}
	cases := []struct {
		in, pwd   string
		ok        bool
		id, wpwd  string
		sub, wurl string
	}{
		{in: "https://drive.uc.cn/s/1a2b3c4d5e6f4", ok: true, id: "1a2b3c4d5e6f4", wurl: "https://drive.uc.cn/s/1a2b3c4d5e6f4"},
		{in: "https://drive.uc.cn/s/1a2b3c4d5e6f4?public=1", ok: true, id: "1a2b3c4d5e6f4", wurl: "https://drive.uc.cn/s/1a2b3c4d5e6f4"},
		{in: "https://drive.uc.cn/s/1a2b3c4d5e6f4?public=1&pwd=ab12", ok: true, id: "1a2b3c4d5e6f4", wpwd: "ab12"},
		{in: "http://drive.uc.cn/s/1a2b3c4d5e6f4/", pwd: "zz99", ok: true, id: "1a2b3c4d5e6f4", wpwd: "zz99"},
		{in: "https://drive.uc.cn/s/1a2b3c4d5e6f4#/list/share/0123456789abcdef0123456789abcdef-%E8%B5%84%E6%96%99", ok: true, id: "1a2b3c4d5e6f4", sub: "/资料"},
		{in: "https://drive.uc.cn/", ok: false},
		{in: "https://drive.uc.cn/list", ok: false},
		{in: "https://drive.uc.cn/s/", ok: false},
		{in: "https://pan.quark.cn/s/1a2b3c4d5e6f4", ok: false},
	}
	for _, c := range cases {
		u, _ := url.Parse(c.in)
		ref, ok := p.Parse(u, c.pwd)
		if ok != c.ok {
			t.Errorf("%s: ok=%v", c.in, ok)
			continue
		}
		if !ok {
			continue
		}
		if ref.Provider != "uc" || ref.ID != c.id || ref.Password != c.wpwd || ref.SubPath != c.sub || (c.wurl != "" && ref.URL != c.wurl) {
			t.Errorf("%s: %+v", c.in, ref)
		}
	}
}

// TestShareRoundTrip 用 UC 的接口参数跑一遍匿名浏览与转存（实现与夸克共用，这里确认 pr 参数等走的是 UC 的）。
func TestShareRoundTrip(t *testing.T) {
	f, v := quarkfake.New(t, Variant())
	dir, _ := f.SharerDisk.Mkdir("s0", "资料")
	file, _ := f.SharerDisk.CreateFile(dir.ID, "a.pdf", []byte("pdf"), false)
	f.AddPublicShare("ucshare01", quarkfake.PubShare{Pwd: "ab12", Title: "UC 分享", Fids: []string{dir.ID}})
	ctx := context.Background()
	deps := vfs.Deps{HTTPClient: f.Srv.Client()}
	ref := vfs.ShareRef{Provider: "uc", ID: "ucshare01"}
	if _, err := quark.ShareProvider(v).OpenAnonymous(ctx, ref, deps); !errors.Is(err, vfs.ErrSharePassword) {
		t.Errorf("没给提取码：%v", err)
	}
	ref.Password = "ab12"
	anon, err := quark.ShareProvider(v).OpenAnonymous(ctx, ref, deps)
	if err != nil {
		t.Fatal(err)
	}
	if anon.Info().Title != "UC 分享" {
		t.Errorf("Info = %+v", anon.Info())
	}
	es, _, err := anon.List(ctx, "/资料", "")
	if err != nil || len(es) != 1 || es[0].ID != file.ID || es[0].Path != "/资料/a.pdf" {
		t.Fatalf("列出 = %+v %v", es, err)
	}
	st, err := quark.NewDriver(v).Open(ctx, vfs.Config{"cookie": f.NewSession()},
		vfs.Deps{HTTPClient: f.Srv.Client(), SaveConfig: func(context.Context, map[string]any) error { return nil }, SpoolDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.(vfs.ShareOpener); !ok {
		t.Fatal("UC 存储应实现 ShareOpener")
	}
	res, err := st.(vfs.ShareSaver).SaveShare(ctx, anon, vfs.ShareSaveOptions{Entries: es, DstDir: "/"})
	if err != nil || len(res.Saved) != 1 || res.Saved[0] != "/a.pdf" {
		t.Fatalf("转存 = %+v %v", res, err)
	}
	if e, err := st.Stat(ctx, "/a.pdf"); err != nil || e.Size != 3 {
		t.Errorf("转存结果 = %+v %v", e, err)
	}
}
