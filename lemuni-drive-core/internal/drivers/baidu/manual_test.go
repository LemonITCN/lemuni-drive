package baidu

// 用真实百度账号手测（scripts/manual/baidu.sh 调用）。默认跳过；凭据只从 .secrets/ 读写，不进日志。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func manualConfigPath(t *testing.T) string {
	p := os.Getenv("LEMUNI_BAIDU_CONFIG")
	if p == "" {
		t.Skip("未设置 LEMUNI_BAIDU_CONFIG（见 scripts/manual/baidu.sh）")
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

func saveManualConfig(t *testing.T, p string, cfg vfs.Config) {
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatalf("写配置失败")
	}
}

func manualDeps(t *testing.T, p string, cfg vfs.Config) vfs.Deps {
	return vfs.Deps{HTTPClient: &http.Client{Timeout: 10 * time.Minute}, SpoolDir: t.TempDir(), CacheDir: t.TempDir(),
		SaveConfig: func(_ context.Context, ch map[string]any) error {
			for k, v := range ch {
				cfg[k] = v
			}
			saveManualConfig(t, p, cfg)
			return nil
		}}
}

// TestManualLogin 扫码 / 设备码登录，把结果写回配置文件。二维码图片写到配置文件旁边。
func TestManualLogin(t *testing.T) {
	if os.Getenv("LEMUNI_BAIDU_LOGIN") != "1" {
		t.Skip("未设置 LEMUNI_BAIDU_LOGIN=1")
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
	if st.QRImage != "" {
		_, b64, _ := strings.Cut(st.QRImage, ",")
		img, _ := base64.StdEncoding.DecodeString(b64)
		qr := filepath.Join(filepath.Dir(p), "baidu-qr.png")
		_ = os.WriteFile(qr, img, 0o600)
		t.Logf("二维码已写到 %s，请用百度网盘 App 扫码", qr)
	}
	if st.URL != "" {
		t.Logf("或打开 %s 输入授权码 %s", st.URL, st.UserCode)
	}
	for {
		time.Sleep(max(st.PollAfter, time.Second))
		st, err = sess.Poll(ctx, nil)
		if err != nil {
			t.Logf("轮询出错（继续）：%v", err)
			continue
		}
		t.Logf("状态：%s %s %s", st.Kind, st.Status, st.Message)
		switch st.Kind {
		case "done":
			for k, v := range sess.Result() {
				cfg[k] = v
			}
			saveManualConfig(t, p, cfg)
			t.Logf("登录成功，凭据已写回 %s", p)
			return
		case "failed", "expired":
			t.Fatalf("登录未完成：%s", st.Message)
		}
	}
}

// TestManualConformance 在真实网盘的临时目录里跑一致性测试（会上传约 20 MiB 数据，结束后删除）。
func TestManualConformance(t *testing.T) {
	p := manualConfigPath(t)
	cfg := loadManualConfig(t, p)
	s, err := driver{}.Open(context.Background(), cfg, manualDeps(t, p, cfg))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.(vfs.Tester).Test(context.Background()); err != nil {
		t.Fatalf("Test: %v", err)
	}
	vfstest.Run(t, s, vfstest.Options{Features: driver{}.Features(cfg), EventualConsistency: 10 * time.Second})
}

// TestManualShare 用真实分享链接手测：匿名打开并列出；设置了 LEMUNI_BAIDU_CONFIG（网页登录）时再以本账号打开，
// 把根目录里最小的一个文件转存到 /lemuni-share-test/<时间>/，核对大小后删除整个 /lemuni-share-test。
// LEMUNI_MANUAL_SHARE_URL 是分享链接（可带 ?pwd=），LEMUNI_MANUAL_SHARE_PWD 是提取码（可选）。日志只有条目名字与数量。
func TestManualShare(t *testing.T) {
	raw := strings.TrimSpace(os.Getenv("LEMUNI_MANUAL_SHARE_URL"))
	if raw == "" {
		t.Skip("未设置 LEMUNI_MANUAL_SHARE_URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("链接不正确")
	}
	ref, ok := parseShareURL(u, os.Getenv("LEMUNI_MANUAL_SHARE_PWD"))
	if !ok {
		t.Fatalf("不是百度网盘分享链接")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	hc := &http.Client{Timeout: time.Minute}
	anon, err := openShareAnonymous(ctx, ref, vfs.Deps{HTTPClient: hc})
	if err != nil {
		t.Fatalf("匿名打开：%v", err)
	}
	es, next, err := anon.List(ctx, "/", "")
	if err != nil {
		t.Fatalf("匿名列出：%v", err)
	}
	t.Logf("匿名打开：标题「%s」，根目录 %d 项，还有下一页=%v", anon.Info().Title, len(es), next != "")
	for _, e := range es {
		if e.IsDir {
			sub, _, err := anon.List(ctx, e.Path, "")
			t.Logf("  目录 %s：%d 项，错误=%v", e.Path, len(sub), err)
			break
		}
	}
	if os.Getenv("LEMUNI_BAIDU_CONFIG") == "" {
		t.Skip("未设置 LEMUNI_BAIDU_CONFIG，跳过登录打开与转存")
	}
	p := manualConfigPath(t)
	cfg := loadManualConfig(t, p)
	s, err := driver{}.Open(ctx, cfg, manualDeps(t, p, cfg))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ss, err := s.(vfs.ShareOpener).OpenShare(ctx, ref)
	if err != nil {
		t.Fatalf("登录打开：%v", err)
	}
	es, _, err = ss.List(ctx, "/", "")
	if err != nil {
		t.Fatalf("登录列出：%v", err)
	}
	var pickE *vfs.ShareEntry
	for i, e := range es {
		if !e.IsDir && (pickE == nil || e.Size < pickE.Size) {
			pickE = &es[i]
		}
	}
	if pickE == nil {
		t.Skip("分享根目录里没有文件，跳过转存（请换一个根目录有文件的分享）")
	}
	dst := "/lemuni-share-test/" + time.Now().Format("20060102-150405")
	if err := s.Mkdir(ctx, dst); err != nil {
		t.Fatalf("建目录：%v", err)
	}
	defer func() {
		if err := s.Remove(context.Background(), "/lemuni-share-test"); err != nil {
			t.Errorf("清理 /lemuni-share-test 失败，请手动删除：%v", err)
		}
	}()
	res, err := s.(vfs.ShareSaver).SaveShare(ctx, ss, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{*pickE}, DstDir: dst})
	if err != nil {
		t.Fatalf("转存：%v", err)
	}
	if len(res.Saved) != 1 {
		t.Fatalf("转存结果：%+v", res)
	}
	got, err := s.Stat(ctx, res.Saved[0])
	if err != nil || got.Size != pickE.Size {
		t.Fatalf("核对转存结果：%+v %v（期望大小 %d）", got, err, pickE.Size)
	}
	t.Logf("已转存 %s（%d 字节）到 %s，核对通过", pickE.Name, got.Size, res.Saved[0])
}
