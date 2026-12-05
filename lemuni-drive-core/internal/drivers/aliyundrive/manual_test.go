package aliyundrive

// 用真实阿里云盘账号手测（scripts/manual/aliyundrive.sh 调用）。默认跳过；凭据只从 .secrets/ 读写，不进日志。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"rsc.io/qr"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func manualConfigPath(t *testing.T) string {
	p := os.Getenv("LEMUNI_ALIYUNDRIVE_CONFIG")
	if p == "" {
		t.Skip("未设置 LEMUNI_ALIYUNDRIVE_CONFIG（见 scripts/manual/aliyundrive.sh）")
	}
	return p
}

func loadManualConfig(t *testing.T, p string) vfs.Config {
	cfg := vfs.Config{}
	if b, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			t.Fatalf("配置文件不是合法 JSON")
		}
	}
	return cfg
}

func saveManualConfig(t *testing.T, p string, cfg vfs.Config) error {
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return os.WriteFile(p, b, 0o600)
}

func manualDeps(t *testing.T, p string, cfg vfs.Config) vfs.Deps {
	var mu sync.Mutex
	return vfs.Deps{HTTPClient: &http.Client{Timeout: 10 * time.Minute}, SpoolDir: t.TempDir(), CacheDir: t.TempDir(),
		SaveConfig: func(_ context.Context, ch map[string]any) error {
			mu.Lock()
			defer mu.Unlock()
			for k, v := range ch {
				cfg[k] = v
			}
			return saveManualConfig(t, p, cfg)
		}}
}

// TestManualLogin 扫码登录，把结果写回配置文件。二维码图片写到配置文件旁边。
func TestManualLogin(t *testing.T) {
	if os.Getenv("LEMUNI_ALIYUNDRIVE_LOGIN") != "1" {
		t.Skip("未设置 LEMUNI_ALIYUNDRIVE_LOGIN=1")
	}
	p := manualConfigPath(t)
	cfg := loadManualConfig(t, p)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	sess, err := driver{}.StartAuth(ctx, cfg, manualDeps(t, p, cfg))
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	defer sess.Close()
	st := sess.Current()
	if st.QRContent != "" {
		code, err := qr.Encode(st.QRContent, qr.M)
		if err != nil {
			t.Fatalf("生成二维码失败：%v", err)
		}
		img := filepath.Join(filepath.Dir(p), "aliyundrive-qr.png")
		if err := os.WriteFile(img, code.PNG(), 0o600); err != nil {
			t.Fatalf("写二维码失败")
		}
		t.Logf("二维码已写到 %s，请用阿里云盘 App 扫码", img)
	}
	for {
		time.Sleep(max(st.PollAfter, time.Second))
		st, err = sess.Poll(ctx, nil)
		if err != nil {
			t.Logf("轮询出错（继续）：%v", err)
			if ctx.Err() != nil {
				t.Fatalf("超时")
			}
			continue
		}
		t.Logf("状态：%s %s %s", st.Kind, st.Status, st.Message)
		switch st.Kind {
		case "done":
			for k, v := range sess.Result() {
				cfg[k] = v
			}
			if err := saveManualConfig(t, p, cfg); err != nil {
				t.Fatalf("写配置失败")
			}
			t.Logf("登录成功，凭据已写回 %s", p)
			return
		case "failed", "expired":
			t.Fatalf("登录未完成：%s", st.Message)
		}
	}
}

// TestManualConformance 在真实网盘里跑一致性测试（会上传约 20 MiB 数据，结束后删除）。
func TestManualConformance(t *testing.T) {
	p := manualConfigPath(t)
	cfg := loadManualConfig(t, p)
	s, err := driver{}.Open(context.Background(), cfg, manualDeps(t, p, cfg))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	if err := s.(vfs.Tester).Test(context.Background()); err != nil {
		t.Fatalf("Test: %v", err)
	}
	if q, err := s.(vfs.Quotaer).Quota(context.Background()); err == nil {
		t.Logf("容量：已用 %d / 共 %d 字节", q.Used, q.Total)
	}
	vfstest.Run(t, s, vfstest.Options{Features: driver{}.Features(cfg), EventualConsistency: 10 * time.Second})
}

// TestManualShare 用真实分享链接手测：匿名与本账号各列一次，选一项（优先最小的文件）转存到 /lemuni-share-test/，
// 核对后删除该目录。需要 LEMUNI_ALIYUNDRIVE_CONFIG（网页登录的存储）与 LEMUNI_MANUAL_SHARE_URL（可选 LEMUNI_MANUAL_SHARE_PWD）。
// 日志里不输出提取码与分享令牌。
func TestManualShare(t *testing.T) {
	raw := os.Getenv("LEMUNI_MANUAL_SHARE_URL")
	if raw == "" {
		t.Skip("未设置 LEMUNI_MANUAL_SHARE_URL")
	}
	p := manualConfigPath(t)
	cfg := loadManualConfig(t, p)
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		t.Fatalf("分享地址不合法")
	}
	ref, ok := parseShareURL(u, os.Getenv("LEMUNI_MANUAL_SHARE_PWD"))
	if !ok {
		t.Fatalf("不是阿里云盘分享地址")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	deps := manualDeps(t, p, cfg)

	prov, _ := vfs.LookupShareProvider(providerID)
	anon, err := prov.OpenAnonymous(ctx, ref, deps)
	if err != nil {
		t.Fatalf("匿名打开：%v", err)
	}
	info := anon.Info()
	t.Logf("分享：%q 分享者 %q 子目录 %q", info.Title, info.Owner, anon.Ref().SubPath)
	start := anon.Ref().SubPath
	if start == "" {
		start = "/"
	}
	es, next, err := anon.List(ctx, start, "")
	if err != nil {
		t.Fatalf("匿名列目录：%v", err)
	}
	t.Logf("匿名列出 %d 项（还有下一页：%v）", len(es), next != "")

	st, err := driver{}.Open(ctx, cfg, deps)
	if err != nil {
		t.Fatalf("Open：%v", err)
	}
	defer st.Close()
	sess, err := st.(vfs.ShareOpener).OpenShare(ctx, ref)
	if err != nil {
		t.Fatalf("本账号打开：%v", err)
	}
	es, _, err = sess.List(ctx, start, "")
	if err != nil {
		t.Fatalf("本账号列目录：%v", err)
	}
	if len(es) == 0 {
		t.Fatalf("分享是空的")
	}
	pick := es[0]
	for _, e := range es {
		t.Logf("  %s  目录=%v  大小=%d", e.Path, e.IsDir, e.Size)
		if !e.IsDir && (pick.IsDir || e.Size < pick.Size) {
			pick = e
		}
	}
	const dst = "/lemuni-share-test"
	if err := st.Mkdir(ctx, dst); err != nil {
		t.Fatalf("建目标目录：%v", err)
	}
	defer func() {
		if err := st.Remove(context.Background(), dst); err != nil {
			t.Errorf("清理 %s 失败，请手动删除：%v", dst, err)
		}
	}()
	res, err := st.(vfs.ShareSaver).SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{pick}, DstDir: dst})
	if err != nil {
		t.Fatalf("转存：%v（结果 %+v）", err, res)
	}
	t.Logf("转存结果：%+v", res)
	if len(res.Saved) != 1 {
		t.Fatalf("应保存 1 项")
	}
	got, err := st.Stat(ctx, res.Saved[0])
	if err != nil {
		t.Fatalf("转存后找不到 %s：%v", res.Saved[0], err)
	}
	if got.IsDir != pick.IsDir || (!pick.IsDir && got.Size != pick.Size) {
		t.Errorf("转存结果不一致：%+v 对比 %+v", got, pick)
	}
}
