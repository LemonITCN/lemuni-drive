package baidu

// 用真实百度账号手测（scripts/manual/baidu.sh 调用）。默认跳过；凭据只从 .secrets/ 读写，不进日志。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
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
