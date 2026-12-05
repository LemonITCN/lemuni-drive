// Package acctest 是账号型对象存储驱动的真实账号手测（scripts/manual/<id>.sh）。
package acctest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

// Manual 读取环境变量 envConfig 指向的驱动配置 JSON，列出存储桶并核对存储桶条目；
// 环境变量 envBucket 给出测试用的存储桶时，在 /<桶>/vfstest-<随机> 下跑一致性测试（结束后删除）。
// 没有设置 envConfig 时跳过。输出不打印配置与密钥。
func Manual(t *testing.T, d vfs.Driver, envConfig, envBucket string) {
	path := os.Getenv(envConfig)
	if path == "" {
		t.Skipf("未设置 %s，跳过真实账号手测", envConfig)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取配置失败：%v", err)
	}
	var cfg vfs.Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal("配置文件不是合法的 JSON")
	}
	ctx := context.Background()
	var account string
	st, err := d.Open(ctx, cfg, vfs.Deps{HTTPClient: &http.Client{}, SaveConfig: func(ctx context.Context, changed map[string]any) error {
		account, _ = changed[d.Info().AccountField].(string)
		return nil
	}})
	if err != nil {
		t.Fatalf("打开存储失败：%v", err)
	}
	defer st.Close()
	if err := st.(vfs.Tester).Test(ctx); err != nil {
		t.Fatalf("列出存储桶失败：%v", err)
	}
	pg, err := st.List(ctx, "/", vfs.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("账号 %q，共 %d 个存储桶", account, len(pg.Entries))
	for _, e := range pg.Entries {
		t.Logf("  %s  地域=%v  存储类型=%v  创建=%v", e.Name, e.Extra["region"], e.Extra["storage_class"], e.Extra["created"])
		if !e.IsDir || e.Extra["region"] == nil {
			t.Errorf("存储桶条目缺少地域：%+v", e)
		}
	}
	if _, err := st.Put(ctx, "/manual-root.txt", nil, vfs.PutOptions{Size: 0}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("根目录放文件应被拒绝：%v", err)
	}
	bucket := os.Getenv(envBucket)
	if bucket == "" {
		t.Logf("未设置 %s，只检查了存储桶列表", envBucket)
		return
	}
	// 进入存储桶后与单桶驱动相同
	vfstest.Run(t, st, vfstest.Options{Root: "/" + bucket + "/vfstest-manual-" + strconv.FormatInt(time.Now().UnixNano(), 36), Features: d.Features(cfg)})
}
