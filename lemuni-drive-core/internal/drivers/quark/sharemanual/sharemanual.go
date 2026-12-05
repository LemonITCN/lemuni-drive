// Package sharemanual 是夸克 / UC 网盘分享链接的真实链接手测（两个驱动的 manual_test.go 共用）。
//
// 需要：LEMUNI_<ENV>_CONFIG（已登录的配置文件，见 scripts/manual/<驱动>.sh）与 LEMUNI_MANUAL_SHARE_URL
// （别人分享的链接，可带 ?pwd=；提取码也可以放 LEMUNI_MANUAL_SHARE_PWD）。没有设置时跳过。
// 流程：解析 → 匿名打开（网盘允许时）→ 以本账号打开 → 列出 → 转存一个条目到 /lemuni-share-test/<时间>/ →
// 核对 → 删除（进网盘回收站）。链接、提取码、令牌不打印。
package sharemanual

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk/manualtest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// TestRoot 是手测转存的目标根目录。
const TestRoot = "/lemuni-share-test"

// Run 执行一次真实链接手测。
func Run(t *testing.T, env string, drv vfs.Driver) {
	raw := strings.TrimSpace(os.Getenv("LEMUNI_MANUAL_SHARE_URL"))
	if raw == "" {
		t.Skip("未设置 LEMUNI_MANUAL_SHARE_URL")
	}
	cfgPath := manualtest.ConfigPath(t, env)
	cfg := vfs.Config{}
	b, err := os.ReadFile(cfgPath)
	if err != nil || json.Unmarshal(b, &cfg) != nil {
		t.Fatalf("读取配置文件失败（需要先登录）")
	}
	var mu sync.Mutex
	hc := &http.Client{Timeout: 5 * time.Minute}
	deps := vfs.Deps{HTTPClient: hc, SpoolDir: t.TempDir(), CacheDir: t.TempDir(),
		SaveConfig: func(_ context.Context, ch map[string]any) error {
			mu.Lock()
			defer mu.Unlock()
			for k, v := range ch {
				cfg[k] = v
			}
			out, _ := json.MarshalIndent(cfg, "", "  ")
			return os.WriteFile(cfgPath, out, 0o600)
		}}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	id := drv.Info().ID
	p, ok := vfs.LookupShareProvider(id)
	if !ok {
		t.Fatalf("%s 没有注册分享能力", id)
	}
	u, err := url.Parse(raw)
	if err != nil || !vfs.HostMatches(p.Hosts, strings.ToLower(u.Hostname())) {
		t.Fatalf("LEMUNI_MANUAL_SHARE_URL 不是%s的分享链接", p.Name)
	}
	ref, ok := p.Parse(u, strings.TrimSpace(os.Getenv("LEMUNI_MANUAL_SHARE_PWD")))
	if !ok {
		t.Fatalf("没能从链接里解析出分享")
	}
	t.Logf("解析：分享 ID 长度 %d，有提取码=%v，子目录=%q", len(ref.ID), ref.Password != "", ref.SubPath)

	if p.OpenAnonymous != nil {
		if as, err := p.OpenAnonymous(ctx, ref, vfs.Deps{HTTPClient: hc}); err != nil {
			t.Logf("匿名打开失败（%v）：%v", vfs.KindOf(err), err)
		} else {
			es, _, err := as.List(ctx, "/", "")
			t.Logf("匿名打开成功，根目录第一页 %d 条（err=%v）", len(es), err)
		}
	}

	st, err := drv.Open(ctx, cfg, deps)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	op, ok := st.(vfs.ShareOpener)
	sv, ok2 := st.(vfs.ShareSaver)
	if !ok || !ok2 {
		t.Fatalf("存储没有实现 ShareOpener / ShareSaver")
	}
	sess, err := op.OpenShare(ctx, ref)
	if err != nil {
		t.Fatalf("以本账号打开分享：%v", err)
	}
	info := sess.Info()
	t.Logf("分享：标题长度 %d，文件数 %d，总大小 %d，有过期时间=%v", len([]rune(info.Title)), info.FileCount, info.TotalSize, info.Expires != nil)

	start := "/"
	if ref.SubPath != "" {
		start = ref.SubPath
	}
	pick, n := find(ctx, t, sess, start, 3)
	if pick == nil {
		t.Fatalf("分享里没有可以转存的条目（共看了 %d 个目录）", n)
	}
	t.Logf("选中：目录=%v，大小=%d", pick.IsDir, pick.Size)

	dst := TestRoot + "/" + strconv.FormatInt(time.Now().Unix(), 10)
	if err := st.Mkdir(ctx, dst); err != nil && !errors.Is(err, vfs.ErrExist) {
		t.Fatalf("建测试目录：%v", err)
	}
	defer func() {
		if err := st.Remove(context.WithoutCancel(ctx), dst); err != nil {
			t.Errorf("删除测试目录 %s 失败，请到网盘里手动删除：%v", dst, err)
		}
		if pg, err := st.List(context.WithoutCancel(ctx), TestRoot, vfs.ListOptions{}); err == nil && len(pg.Entries) == 0 {
			_ = st.Remove(context.WithoutCancel(ctx), TestRoot)
		}
	}()
	var prog []int
	res, err := sv.SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{*pick}, DstDir: dst,
		Progress: func(d, _ int) { prog = append(prog, d) }})
	if err != nil {
		t.Fatalf("转存：%v（%v）", err, vfs.KindOf(err))
	}
	t.Logf("转存结果：保存 %d，跳过 %d，失败 %d，进度 %v，说明 %q", len(res.Saved), len(res.Skipped), len(res.Failed), prog, res.Note)
	if len(res.Saved) != 1 {
		t.Fatalf("应保存 1 个条目")
	}
	e, err := st.Stat(ctx, res.Saved[0])
	if err != nil {
		t.Fatalf("转存后在本账号里找不到：%v", err)
	}
	if e.IsDir != pick.IsDir || (!pick.IsDir && pick.Size >= 0 && e.Size != pick.Size) {
		t.Errorf("转存结果不一致：目录=%v 大小=%d，分享里 目录=%v 大小=%d", e.IsDir, e.Size, pick.IsDir, pick.Size)
	}
	// 冲突策略：再存一次用 skip，应跳过
	res, err = sv.SaveShare(ctx, sess, vfs.ShareSaveOptions{Entries: []vfs.ShareEntry{*pick}, DstDir: dst, Conflict: "skip"})
	if err != nil || len(res.Skipped) != 1 {
		t.Errorf("skip 策略：%+v %v", res, err)
	}
}

// find 广度优先找一个文件（找不到文件时用第一个条目），最多看 depth 层。
func find(ctx context.Context, t *testing.T, s vfs.ShareSession, start string, depth int) (*vfs.ShareEntry, int) {
	var first *vfs.ShareEntry
	dirs := []string{start}
	seen := 0
	for d := 0; d < depth && len(dirs) > 0; d++ {
		var next []string
		for _, dir := range dirs {
			es, _, err := s.List(ctx, dir, "")
			seen++
			if err != nil {
				t.Fatalf("列出分享目录：%v", err)
			}
			for i := range es {
				e := es[i]
				if first == nil {
					first = &e
				}
				if !e.IsDir {
					return &e, seen
				}
				next = append(next, e.Path)
			}
		}
		dirs = next
	}
	return first, seen
}
