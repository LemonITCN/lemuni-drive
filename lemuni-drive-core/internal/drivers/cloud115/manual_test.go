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
