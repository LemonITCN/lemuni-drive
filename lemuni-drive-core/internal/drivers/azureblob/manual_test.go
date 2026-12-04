package azureblob

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

// TestManualConformance 用真实存储账户跑一致性测试（scripts/manual/azureblob.sh）。
// 配置文件路径由 LEMUNI_AZUREBLOB_CONFIG 给出，内容是驱动配置 JSON；没有设置时跳过。测试输出不打印配置与密钥。
func TestManualConformance(t *testing.T) {
	path := os.Getenv("LEMUNI_AZUREBLOB_CONFIG")
	if path == "" {
		t.Skip("未设置 LEMUNI_AZUREBLOB_CONFIG，跳过真实账号手测")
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
	st, err := driver{}.Open(ctx, cfg, vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatalf("打开存储失败：%v", err)
	}
	defer st.Close()
	if err := st.(vfs.Tester).Test(ctx); err != nil {
		t.Fatalf("连通性检查失败：%v", err)
	}
	vfstest.Run(t, st, vfstest.Options{BigSize: 40 << 20, Features: driver{}.Features(cfg)})

	// 直链（服务 SAS）能直接下载，带附件头
	p := "/vfstest-link.txt"
	if _, err := st.Put(ctx, p, strings.NewReader("hello"), vfs.PutOptions{Size: 5, Overwrite: true}); err != nil {
		t.Fatalf("写入失败：%v", err)
	}
	defer st.Remove(ctx, p)
	lk, err := st.(vfs.Linker).Link(ctx, p, vfs.LinkOptions{Download: true, Filename: "下载 测试.txt"})
	if err != nil {
		t.Logf("直链：%v", err)
		return
	}
	resp, err := http.Get(lk.URL)
	if err != nil {
		t.Fatalf("直链下载失败：%v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Equal(body, []byte("hello")) {
		t.Fatalf("直链下载返回 %d，内容长度 %d", resp.StatusCode, len(body))
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Errorf("直链下载没有附件头：%q", cd)
	}
}
