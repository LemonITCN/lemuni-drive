package cloud115

// 用真实账号手测（scripts/manual/cloud115.sh 调用）。默认跳过；凭据只从 .secrets/ 读写，不进日志。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk/manualtest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestManualLogin(t *testing.T) { manualtest.Login(t, "CLOUD115", "cloud115-qr.png", driver{}) }

func TestManualConformance(t *testing.T) { manualtest.Conformance(t, "CLOUD115", driver{}) }

// TestManualShare 用真实分享链接手测（docs/drivers.md §5 第 7 条）：
//
//	LEMUNI_MANUAL_SHARE_URL=<分享链接> [LEMUNI_MANUAL_SHARE_PWD=<提取码>] [LEMUNI_CLOUD115_CONFIG=<配置文件>] go test -run TestManualShare -v
//
// 没有配置文件时匿名打开并列出；有配置文件时用该存储打开，再把最小的一个文件转存到 /lemuni-share-test/，
// 核对大小后删除整个目录。链接、提取码、凭据都不打印。
func TestManualShare(t *testing.T) {
	raw := os.Getenv("LEMUNI_MANUAL_SHARE_URL")
	if raw == "" {
		t.Skip("未设置 LEMUNI_MANUAL_SHARE_URL")
	}
	p, _ := vfs.LookupShareProvider("cloud115")
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !vfs.HostMatches(p.Hosts, strings.ToLower(u.Hostname())) {
		t.Skip("这个链接不是本网盘的")
	}
	ref, ok := p.Parse(u, os.Getenv("LEMUNI_MANUAL_SHARE_PWD"))
	if !ok {
		t.Fatal("识别不出分享链接")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	hc := &http.Client{Timeout: 2 * time.Minute}
	var st vfs.Storage
	var sess vfs.ShareSession
	if cp := os.Getenv("LEMUNI_CLOUD115_CONFIG"); cp != "" {
		cfg := vfs.Config{}
		b, err := os.ReadFile(cp)
		if err != nil || json.Unmarshal(b, &cfg) != nil {
			t.Fatal("配置文件读不出来或不是合法 JSON")
		}
		var mu sync.Mutex
		deps := vfs.Deps{HTTPClient: hc, SpoolDir: t.TempDir(), CacheDir: t.TempDir(),
			SaveConfig: func(_ context.Context, ch map[string]any) error {
				mu.Lock()
				defer mu.Unlock()
				for k, v := range ch {
					cfg[k] = v
				}
				out, _ := json.MarshalIndent(cfg, "", "  ")
				return os.WriteFile(cp, out, 0o600)
			}}
		if st, err = (driver{}).Open(ctx, cfg, deps); err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer st.Close()
		if sess, err = st.(vfs.ShareOpener).OpenShare(ctx, ref); err != nil {
			t.Fatalf("OpenShare: %v", err)
		}
	} else {
		if p.OpenAnonymous == nil {
			t.Skip("本网盘不能匿名打开分享，请设置 LEMUNI_CLOUD115_CONFIG")
		}
		if sess, err = p.OpenAnonymous(ctx, ref, vfs.Deps{HTTPClient: hc}); err != nil {
			t.Fatalf("OpenAnonymous: %v", err)
		}
	}
	info := sess.Info()
	t.Logf("分享：标题 %q，分享者 %q，文件数 %d，总大小 %d，匿名 %v", info.Title, info.Owner, info.FileCount, info.TotalSize, sess.Anonymous())
	list := func(dir string) []vfs.ShareEntry {
		var out []vfs.ShareEntry
		cursor := ""
		for i := 0; i < 5; i++ {
			es, next, err := sess.List(ctx, dir, cursor)
			if err != nil {
				t.Fatalf("List %s: %v", dir, err)
			}
			out = append(out, es...)
			if next == "" {
				break
			}
			cursor = next
		}
		for i, e := range out {
			if i < 20 {
				t.Logf("  %s  目录=%v  大小=%d", e.Path, e.IsDir, e.Size)
			}
		}
		t.Logf("%s：%d 项", dir, len(out))
		return out
	}
	all := list("/")
	for _, e := range all {
		if e.IsDir {
			all = append(all, list(e.Path)...)
			break
		}
	}
	if st == nil {
		return
	}
	var pick *vfs.ShareEntry
	for i, e := range all {
		if !e.IsDir && e.Size >= 0 && e.Size < 50<<20 && (pick == nil || e.Size < pick.Size) {
			pick = &all[i]
		}
	}
	if pick == nil {
		t.Skip("分享里没有 50 MiB 以下的文件，跳过转存")
	}
	const dst = "/lemuni-share-test"
	if err := st.Mkdir(ctx, dst); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	defer func() {
		if err := st.Remove(context.Background(), dst); err != nil {
			t.Errorf("清理 %s 失败，请手动删除：%v", dst, err)
		}
	}()
	res, err := st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{*pick}, DstDir: dst})
	if err != nil {
		t.Fatalf("SaveShare: %v", err)
	}
	t.Logf("转存结果：%+v", res)
	var got vfs.Entry
	for i := 0; i < 10; i++ {
		if got, err = st.Stat(ctx, vfs.Join(dst, pick.Name)); err == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil || got.Size != pick.Size {
		t.Fatalf("转存后核对失败：%v（大小 %d，应为 %d）", err, got.Size, pick.Size)
	}
}

// TestManualMyShare 用真实账号手测自己的分享（创建、列出、取消；存储要填写网页 Cookie）：
//
//	LEMUNI_CLOUD115_CONFIG=<配置文件> LEMUNI_MANUAL_MYSHARE=1 go test -run TestManualMyShare -v
//
// 在 /lemuni-myshare-test/ 里放一个小文件，把这个目录与文件一起分享（有效期 40 分钟，应取 1 天档；自定义访问码），
// 在列表里找到它、核对路径与有效期，再取消并确认列表里没有了，最后删除测试目录。
// 另外创建一个永久分享（不带访问码）核对后取消：非会员账号若 115 不允许长期分享，会记录 115 的提示而不算失败。
// 分享链接与访问码不打印。
func TestManualMyShare(t *testing.T) {
	cp := os.Getenv("LEMUNI_CLOUD115_CONFIG")
	if cp == "" || os.Getenv("LEMUNI_MANUAL_MYSHARE") == "" {
		t.Skip("未设置 LEMUNI_CLOUD115_CONFIG 与 LEMUNI_MANUAL_MYSHARE")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cfg := vfs.Config{}
	b, err := os.ReadFile(cp)
	if err != nil || json.Unmarshal(b, &cfg) != nil {
		t.Fatal("配置文件读不出来或不是合法 JSON")
	}
	var mu sync.Mutex
	deps := vfs.Deps{HTTPClient: &http.Client{Timeout: 2 * time.Minute}, SpoolDir: t.TempDir(), CacheDir: t.TempDir(),
		SaveConfig: func(_ context.Context, ch map[string]any) error {
			mu.Lock()
			defer mu.Unlock()
			for k, v := range ch {
				cfg[k] = v
			}
			out, _ := json.MarshalIndent(cfg, "", "  ")
			return os.WriteFile(cp, out, 0o600)
		}}
	st, err := (driver{}).Open(ctx, cfg, deps)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	sh := st.(vfs.Sharer)

	const dir = "/lemuni-myshare-test"
	if err := st.Mkdir(ctx, dir); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	defer func() {
		if err := st.Remove(context.Background(), dir); err != nil {
			t.Errorf("清理 %s 失败，请手动删除：%v", dir, err)
		}
	}()
	file := dir + "/hello.txt"
	// 115 分享会忽略空目录，所以先放一个小文件（内容带时间，避免秒传命中别人的文件）。
	body := "lemuni myshare test " + time.Now().Format(time.RFC3339Nano)
	if _, err := st.Put(ctx, file, strings.NewReader(body), vfs.PutOptions{Size: int64(len(body))}); err != nil {
		t.Fatalf("上传测试文件失败：%v", err)
	}

	s1, err := sh.CreateShare(ctx, []string{dir}, vfs.ShareOptions{Expires: 40 * time.Minute, Password: "lm12"})
	if err != nil {
		t.Fatalf("CreateShare: %v", err)
	}
	t.Logf("已创建分享 %s：有效期至 %v，访问码已设置 %v", s1.ID, s1.Expires, s1.Password == "lm12")
	cancelled := false
	defer func() {
		if !cancelled {
			_ = sh.CancelShare(context.Background(), s1.ID)
		}
	}()
	find := func(id string) (vfs.Share, bool) {
		list, err := sh.ListShares(ctx)
		if err != nil {
			t.Fatalf("ListShares: %v", err)
		}
		t.Logf("列表里共 %d 个分享", len(list))
		for _, s := range list {
			if s.ID == id {
				return s, true
			}
		}
		return vfs.Share{}, false
	}
	got, ok := find(s1.ID)
	if !ok {
		t.Fatal("列表里找不到刚创建的分享")
	}
	t.Logf("列表里的分享：路径 %v，创建 %v，过期 %v，访问码一致 %v", got.Paths, got.Created, got.Expires, got.Password == "lm12")
	if len(got.Paths) != 1 || got.Paths[0] != dir {
		t.Errorf("路径应为 [%s]：%v", dir, got.Paths)
	}
	if got.Expires.IsZero() || got.Expires.Sub(time.Now()) > 25*time.Hour {
		t.Errorf("有效期应约为 1 天：%v", got.Expires)
	}
	if err := sh.CancelShare(ctx, s1.ID); err != nil {
		t.Fatalf("CancelShare: %v", err)
	}
	cancelled = true
	if _, ok := find(s1.ID); ok {
		t.Error("取消后列表里仍有这个分享")
	}

	s2, err := sh.CreateShare(ctx, []string{file}, vfs.ShareOptions{})
	if err != nil {
		t.Logf("永久分享没有建成（非会员可能不允许，看提示是否说清楚）：%v", err)
		return
	}
	defer func() { _ = sh.CancelShare(context.Background(), s2.ID) }()
	if g, ok := find(s2.ID); !ok || !g.Expires.IsZero() || g.Password == "" {
		t.Errorf("永久分享在列表里不对：找到 %v，过期 %v，有访问码 %v", ok, g.Expires, g.Password != "")
	}
}
