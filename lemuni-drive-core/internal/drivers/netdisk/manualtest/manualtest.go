// Package manualtest 是网盘驱动真实账号手测的公共部分（scripts/manual/<驱动>.sh 调用各驱动的 manual_test.go）。
// 默认跳过；凭据只从 .secrets/ 读写（权限 600），不进日志。
package manualtest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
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

// ConfigPath 读取环境变量 LEMUNI_<ENV>_CONFIG；没有设置时跳过测试。
func ConfigPath(t *testing.T, env string) string {
	p := os.Getenv("LEMUNI_" + env + "_CONFIG")
	if p == "" {
		t.Skipf("未设置 LEMUNI_%s_CONFIG（见 scripts/manual/）", env)
	}
	return p
}

func load(t *testing.T, p string) vfs.Config {
	cfg := vfs.Config{}
	if b, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			t.Fatalf("配置文件不是合法 JSON")
		}
	}
	return cfg
}

func save(p string, cfg vfs.Config) error {
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return os.WriteFile(p, b, 0o600)
}

func deps(t *testing.T, p string, cfg vfs.Config) vfs.Deps {
	var mu sync.Mutex
	return vfs.Deps{HTTPClient: &http.Client{Timeout: 10 * time.Minute}, SpoolDir: t.TempDir(), CacheDir: t.TempDir(),
		SaveConfig: func(_ context.Context, ch map[string]any) error {
			mu.Lock()
			defer mu.Unlock()
			for k, v := range ch {
				cfg[k] = v
			}
			return save(p, cfg)
		}}
}

// Login 按配置里的 login_mode 登录并把结果写回配置文件：
//   - 扫码：二维码图片写到配置文件旁边的 <qrName>，用对应 App 扫码；
//   - 粘贴类（input 步骤）：从配置文件里同名字段取值提交校验；
//   - 内嵌登录页（webview）：命令行做不了，提示改用客户端或粘贴方式。
func Login(t *testing.T, env, qrName string, drv vfs.Driver) {
	if os.Getenv("LEMUNI_"+env+"_LOGIN") != "1" {
		t.Skipf("未设置 LEMUNI_%s_LOGIN=1", env)
	}
	p := ConfigPath(t, env)
	cfg := load(t, p)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	sess, err := drv.(vfs.Authenticator).StartAuth(ctx, cfg, deps(t, p, cfg))
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	defer sess.Close()
	st := sess.Current()
	img := filepath.Join(filepath.Dir(p), qrName)
	switch st.Kind {
	case "webview":
		t.Fatalf("这种登录方式需要在 LemuniDrive 客户端里打开官方登录页，命令行请改用扫码或粘贴方式")
	case "qrcode":
		var png []byte
		if st.QRContent != "" {
			code, err := qr.Encode(st.QRContent, qr.M)
			if err != nil {
				t.Fatalf("生成二维码失败：%v", err)
			}
			png = code.PNG()
		} else if i := strings.Index(st.QRImage, ";base64,"); i > 0 {
			if png, err = base64.StdEncoding.DecodeString(st.QRImage[i+8:]); err != nil {
				t.Fatalf("二维码图片格式不正确")
			}
		}
		if err := os.WriteFile(img, png, 0o600); err != nil {
			t.Fatalf("写二维码失败")
		}
		t.Logf("二维码已写到 %s，请用手机 App 扫码并确认", img)
	case "input":
		in := map[string]string{}
		for _, f := range st.Fields {
			in[f.Key] = cfg.Raw(f.Key)
			if in[f.Key] == "" {
				t.Fatalf("粘贴方式：请先在 %s 里填写 %s", p, f.Key)
			}
		}
		if st, err = sess.Poll(ctx, in); err != nil {
			t.Fatalf("校验失败：%v", err)
		}
		if st.Kind != "done" {
			t.Fatalf("校验未通过：%s", st.Message)
		}
	}
	for st.Kind != "done" {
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
		if st.Kind == "failed" || st.Kind == "expired" {
			t.Fatalf("登录未完成：%s", st.Message)
		}
	}
	for k, v := range sess.Result() {
		cfg[k] = v
	}
	if err := save(p, cfg); err != nil {
		t.Fatalf("写配置失败")
	}
	_ = os.Remove(img)
	t.Logf("登录成功，凭据已写回 %s", p)
}

// Conformance 用真实账号跑一致性测试（在 vfstest 的临时目录里上传约 20 MiB，结束后删除）。
func Conformance(t *testing.T, env string, drv vfs.Driver) {
	p := ConfigPath(t, env)
	cfg := load(t, p)
	s, err := drv.Open(context.Background(), cfg, deps(t, p, cfg))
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
	vfstest.Run(t, s, vfstest.Options{Features: drv.Features(cfg), EventualConsistency: 10 * time.Second})
}
