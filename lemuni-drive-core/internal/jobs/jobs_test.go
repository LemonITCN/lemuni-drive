package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/transfer"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var ctx = context.Background()

func setup(t *testing.T) (*enginetest.Env, *Service) {
	t.Helper()
	env := enginetest.New(t)
	tr := transfer.New(transfer.Options{Engine: env.Engine})
	if err := tr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation("Asia/Shanghai")
	s := New(Options{Engine: env.Engine, Transfer: tr, Location: loc})
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Close()
		tr.Close()
	})
	return env, s
}

func waitRun(t *testing.T, s *Service, p *engine.Principal, jobID, runID int64) *store.JobRun {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		runs, _, err := s.Runs(ctx, p, jobID, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range runs {
			if r.ID == runID && r.State != "running" {
				return r
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("运行没有结束")
	return nil
}

func str(s string) *string { return &s }

func TestScheduleValidation(t *testing.T) {
	_, s := setup(t)
	for _, bad := range []string{"", "* * *", "@every 10s", "CRON_TZ=UTC 0 2 * * *", "61 * * * *"} {
		if _, err := s.parseSchedule(bad, ""); err == nil {
			t.Errorf("计划 %q 应该无效", bad)
		}
	}
	if _, err := s.parseSchedule("0 2 * * *", "Mars/Base"); err == nil {
		t.Error("无效时区")
	}
	sched, err := s.parseSchedule("0 2 * * *", "Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	next := sched.Next(time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)) // 北京时间 08:00
	want := time.Date(2026, 12, 5, 2, 0, 0, 0, time.FixedZone("CST", 8*3600))
	if !next.Equal(want) {
		t.Fatalf("下次运行 %v，期望 %v", next, want)
	}
	if _, err := s.parseSchedule("@every 1h", ""); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "": 0} {
		if d, err := ParseWithin(in); err != nil || d != want {
			t.Errorf("ParseWithin(%q) = %v %v", in, d, err)
		}
	}
}

func TestCopyJobAndPermissions(t *testing.T) {
	env, s := setup(t)
	env.Add(t, "a", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "b", "memplain", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Put(t, "/a/data/1.txt", "one")
	env.Put(t, "/a/data/2.txt", "two")

	// 令牌没有 manage 不能建定时任务
	tok := &engine.Principal{LocalOwner: true, Source: engine.SourceMCP, Token: &engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermWrite}}}}
	_, err := s.Create(ctx, tok, Input{Kind: KindCopy, Spec: &Spec{Src: "/a/data", Dst: "/b/data"}, Schedule: str("0 2 * * *")})
	if !errors.Is(err, vfs.ErrPermission) {
		t.Fatalf("没有 manage：%v", err)
	}
	// 本机 AI（无令牌 ID）带 manage 创建：运行时仍受授权范围约束
	tok.Token.Manage = true
	tok.Token.Storages = []engine.PathGrant{{Path: "/a", Perm: engine.PermRead}, {Path: "/b/data", Perm: engine.PermWrite}}
	j, err := s.Create(ctx, tok, Input{Name: str("复制"), Kind: KindCopy, Spec: &Spec{Src: "/a/data", Dst: "/b/data"}, Schedule: str("0 2 * * *")})
	if err != nil {
		t.Fatal(err)
	}
	if j.NextRun == nil || j.NextRun.Before(time.Now()) {
		t.Fatalf("下次运行时间：%v", j.NextRun)
	}
	run, err := s.Run(ctx, tok, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := waitRun(t, s, tok, j.ID, run.ID)
	if r.State != "done" || r.Files != 2 {
		t.Fatalf("运行：%+v", r)
	}
	if env.Get(t, "/b/data/2.txt") != "two" {
		t.Fatal("复制内容不对")
	}
	// 再跑一次：相同文件跳过
	run, _ = s.Run(ctx, tok, j.ID)
	r = waitRun(t, s, tok, j.ID, run.ID)
	if r.State != "done" || r.Files != 0 {
		t.Fatalf("第二次运行：%+v", r)
	}
	// 修改时以修改者身份检查：令牌没有 /b/other 的写权限
	_, err = s.Update(ctx, tok, j.ID, Input{Spec: &Spec{Src: "/a/data", Dst: "/b/other"}})
	if err == nil {
		t.Fatal("扩大范围的修改应失败")
	}
	// 授权范围快照：任务记录里没有本机所有者全部权限
	sj, _ := env.Store.JobByID(ctx, j.ID)
	if !strings.Contains(string(sj.Spec), `"scope"`) {
		t.Fatalf("没有保存授权范围：%s", sj.Spec)
	}
	// 普通账号看不见别人的定时任务
	u := env.User(t, "frank", false)
	if _, err := s.Get(ctx, u, j.ID); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("看见别人的定时任务：%v", err)
	}
	if list, _ := s.List(ctx, u); len(list) != 0 {
		t.Fatalf("列表：%+v", list)
	}
	// 停用与删除
	if _, err := s.Update(ctx, enginetest.Owner, j.ID, Input{Enabled: func() *bool { b := false; return &b }()}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, enginetest.Owner, j.ID); got.NextRun != nil || got.Enabled {
		t.Fatalf("停用后：%+v", got)
	}
	if err := s.Delete(ctx, enginetest.Owner, j.ID); err != nil {
		t.Fatal(err)
	}
}

func TestBackupRetentionAndScheduleTrigger(t *testing.T) {
	env, s := setup(t)
	env.Add(t, "a", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Put(t, "/a/site/index.html", "v1")
	j, err := s.Create(ctx, enginetest.Owner, Input{Kind: KindBackup, Spec: &Spec{Src: "/a/site", Dst: "/a/backups", Keep: 2}, Schedule: str("@every 1h")})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if i > 0 {
			time.Sleep(1100 * time.Millisecond) // 备份目录按秒命名
		}
		// 直接触发计划回调（等价于到点）
		s.trigger(j.ID, "schedule")
		runs, _, _ := s.Runs(ctx, enginetest.Owner, j.ID, 1, 0)
		r := waitRun(t, s, enginetest.Owner, j.ID, runs[0].ID)
		if r.State != "done" || r.Trigger != "schedule" {
			t.Fatalf("第 %d 次备份：%+v", i+1, r)
		}
	}
	res, err := env.Engine.List(ctx, enginetest.Owner, "/a/backups", vfs.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("保留 2 份，实际 %d", len(res.Items))
	}
	for _, it := range res.Items {
		if !backupDirRe.MatchString(it.Name) {
			t.Fatalf("备份目录名 %s", it.Name)
		}
		if env.Get(t, it.Path+"/index.html") != "v1" {
			t.Fatal("备份内容不对")
		}
	}
	got, _ := s.Get(ctx, enginetest.Owner, j.ID)
	if got.LastState != "done" || got.LastRun == nil {
		t.Fatalf("上次运行信息：%+v", got)
	}
}

func TestUploadJobAndSkipWhileRunning(t *testing.T) {
	env, s := setup(t)
	env.Add(t, "a", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "app.log"), []byte("line"), 0o600)
	os.WriteFile(filepath.Join(dir, "app.txt"), []byte("x"), 0o600)
	j, err := s.Create(ctx, enginetest.Owner, Input{Kind: KindUpload, Spec: &Spec{Src: dir, Dst: "/a/logs", Include: []string{"*.log"}, ModifiedWithin: "1d"},
		Schedule: str("0 2 * * *"), Timezone: str("Asia/Shanghai")})
	if err != nil {
		t.Fatal(err)
	}
	// 并发保护：标记为运行中时再触发记 skipped
	s.mu.Lock()
	s.running[j.ID] = true
	s.mu.Unlock()
	run, err := s.Run(ctx, enginetest.Owner, j.ID)
	if err != nil || run.State != "skipped" {
		t.Fatalf("运行中再触发：%+v %v", run, err)
	}
	s.clearRunning(j.ID)
	run, _ = s.Run(ctx, enginetest.Owner, j.ID)
	r := waitRun(t, s, enginetest.Owner, j.ID, run.ID)
	if r.State != "done" || r.Files != 1 {
		t.Fatalf("上传运行：%+v", r)
	}
	if env.Get(t, "/a/logs/app.log") != "line" {
		t.Fatal("上传内容不对")
	}
	if _, err := env.Engine.Stat(ctx, enginetest.Owner, "/a/logs/app.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatal("过滤不生效")
	}
}
