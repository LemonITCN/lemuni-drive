package googledrive

// 用真实 Google 云端硬盘 账号手测（scripts/manual/googledrive.sh 调用）。默认跳过；凭据只从 .secrets/ 读写，不进日志。

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/onedrive/oauthflow"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func manualConfigPath(t *testing.T) string {
	p := os.Getenv("LEMUNI_GOOGLEDRIVE_CONFIG")
	if p == "" {
		t.Skip("未设置 LEMUNI_GOOGLEDRIVE_CONFIG（见 scripts/manual/googledrive.sh）")
	}
	return p
}

func loadManualConfig(t *testing.T, p string) vfs.Config {
	cfg := vfs.Config{}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读取配置失败（先按 scripts/manual/googledrive.sh 的说明创建）")
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatalf("配置文件不是合法 JSON")
	}
	return cfg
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
			b, _ := json.MarshalIndent(cfg, "", "  ")
			return os.WriteFile(p, b, 0o600)
		}}
}

// TestManualLogin 交互登录，把令牌写回配置文件。授权码流程从标准输入读粘贴的内容（脚本直接运行编译好的测试程序）。
func TestManualLogin(t *testing.T) {
	if os.Getenv("LEMUNI_MANUAL_LOGIN") != "1" {
		t.Skip("未设置 LEMUNI_MANUAL_LOGIN=1")
	}
	p := manualConfigPath(t)
	cfg := loadManualConfig(t, p)
	deps := manualDeps(t, p, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	sess, err := driver{}.StartAuth(ctx, cfg, deps)
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	defer sess.Close()
	st := sess.Current()
	in := bufio.NewReader(os.Stdin)
	for {
		switch st.Kind {
		case "input":
			fmt.Fprintf(os.Stderr, "\n%s\n\n粘贴后回车：", st.Message)
			line, _ := in.ReadString('\n')
			st, err = sess.Poll(ctx, map[string]string{oauthflow.InputCode: line})
		case "url":
			fmt.Fprintf(os.Stderr, "\n%s\n打开：%s\n代码：%s\n", st.Message, st.URL, st.UserCode)
			time.Sleep(max(st.PollAfter, time.Second))
			st, err = sess.Poll(ctx, nil)
		case "done":
			res := map[string]any{}
			for k, v := range sess.Result() {
				res[k] = v
			}
			if err := deps.SaveConfig(ctx, res); err != nil {
				t.Fatalf("写配置失败")
			}
			t.Logf("登录成功（%v），令牌已写回 %s", cfg["account"], p)
			return
		default:
			t.Fatalf("登录未完成：%s %s", st.Kind, st.Message)
		}
		if err != nil {
			t.Logf("出错（可重试）：%v", err)
			if ctx.Err() != nil {
				t.Fatal("超时")
			}
		}
	}
}

// TestManualConformance 在真实账号里跑一致性测试（上传约 20 MiB，结束后删除），再试一遍原生回收站。
func TestManualConformance(t *testing.T) {
	p := manualConfigPath(t)
	cfg := loadManualConfig(t, p)
	s, err := driver{}.Open(context.Background(), cfg, manualDeps(t, p, cfg))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.(vfs.Tester).Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	if q, err := s.(vfs.Quotaer).Quota(ctx); err == nil {
		t.Logf("容量：已用 %d / 共 %d 字节", q.Used, q.Total)
	}
	f := driver{}.Features(cfg)
	vfstest.Run(t, s, vfstest.Options{Features: f, SkipUnknownSize: f.NeedSize, EventualConsistency: 10 * time.Second})
	tr := s.(vfs.Trasher)
	const tp = "/lemuni-trash-test.txt"
	if _, err := s.Put(ctx, tp, strings.NewReader("trash"), vfs.PutOptions{Size: 5, Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	id, err := tr.Trash(ctx, tp)
	if err != nil {
		t.Logf("原生回收站不可用：%v", err)
		_ = s.Remove(ctx, tp)
		return
	}
	if err := tr.Restore(ctx, id); err != nil {
		t.Errorf("恢复：%v", err)
	}
	if id, err = tr.Trash(ctx, tp); err == nil {
		if err := tr.Purge(ctx, id); err != nil {
			t.Errorf("清除：%v", err)
		}
	}
}
