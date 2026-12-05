package transfer_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink/sharetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/transfer"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func shareEnv(t *testing.T) (*enginetest.Env, *transfer.Manager, *sharelink.Service) {
	t.Helper()
	env := enginetest.New(t)
	svc := sharelink.New(sharelink.Options{Engine: env.Engine, InspectPerMinute: -1, SavePerMinute: -1})
	m := transfer.New(transfer.Options{Engine: env.Engine, Shares: svc})
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return env, m, svc
}

func newShare(provider, pwd string) (*sharetest.Share, string) {
	s := sharetest.Add(provider, enginetest.UniqueBucket(), pwd, "资料")
	s.Put("/a.txt", "1").Put("/docs/b.txt", "22").Put("/docs/sub/c.txt", "333").Put("/docs/sub/d.mp4", "4444")
	host := "pan.share.test"
	if provider == "memshare2" {
		host = "pan2.share.test"
	}
	return s, "https://" + host + "/s/" + s.ID
}

func waitState(t *testing.T, m *transfer.Manager, id string) engine.Task {
	t.Helper()
	task, err := m.Wait(ctx, enginetest.Owner, id, 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func errCode(err error) string {
	if err == nil {
		return ""
	}
	return apierr.From(err).Code
}

func TestShareSaveSameDisk(t *testing.T) {
	env, m, svc := shareEnv(t)
	env.Add(t, "ms", "memshare", map[string]any{"bucket": enginetest.UniqueBucket()})
	_, text := newShare("memshare", "p4p4")
	text += " 提取码：p4p4"

	task, err := svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, Paths: []string{"/docs", "a.txt"}, Target: "/ms/saved"})
	if err != nil {
		t.Fatal(err)
	}
	if task.Spec.Kind != "share_save" || task.Spec.Share == nil || task.Spec.Share.Staged || task.Spec.Share.Opener != "ms" ||
		strings.Contains(task.Spec.Src, "p4p4") || task.Spec.Conflict != engine.ConflictRename {
		t.Fatalf("任务定义：%+v %+v", task.Spec, task.Spec.Share)
	}
	got := waitState(t, m, task.ID)
	if got.State != transfer.StateDone || got.FilesDone != 2 || got.Share == nil || got.Share.Phase != "done" {
		t.Fatalf("同网盘转存：%+v %+v", got, got.Share)
	}
	if env.Get(t, "/ms/saved/docs/sub/c.txt") != "333" || env.Get(t, "/ms/saved/a.txt") != "1" {
		t.Fatal("转存内容不对")
	}
	if strings.Join(got.Share.Saved, ",") != "/ms/saved/docs,/ms/saved/a.txt" {
		t.Fatalf("结果路径：%v", got.Share.Saved)
	}
	// 断点里的提取码是加密的
	raw, err := env.Store.TaskByID(ctx, task.ID)
	if err != nil || strings.Contains(string(raw.Checkpoint), "p4p4") || !strings.Contains(string(raw.Checkpoint), "enc:v1:") ||
		strings.Contains(string(raw.Spec), "p4p4") {
		t.Fatalf("提取码应加密保存：%s %v", raw.Checkpoint, err)
	}

	// 再存一次：默认 rename，由网盘自动改名
	task, err = svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, Paths: []string{"/a.txt"}, Target: "/ms/saved"})
	if err != nil {
		t.Fatal(err)
	}
	got = waitState(t, m, task.ID)
	if got.State != transfer.StateDone || env.Get(t, "/ms/saved/a (1).txt") != "1" || len(got.Share.Notes) == 0 {
		t.Fatalf("rename：%+v", got.Share)
	}
	// skip
	task, _ = svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, Paths: []string{"/a.txt"}, Target: "/ms/saved", Conflict: "skip"})
	got = waitState(t, m, task.ID)
	if got.State != transfer.StateDone || got.FilesSkip != 1 || len(got.Share.Skipped) != 1 {
		t.Fatalf("skip：%+v %+v", got, got.Share)
	}
	// 网盘不支持 error 策略：退回 rename 并说明
	task, _ = svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, Paths: []string{"/a.txt"}, Target: "/ms/saved", Conflict: "error"})
	got = waitState(t, m, task.ID)
	if got.State != transfer.StateDone || !strings.Contains(strings.Join(got.Share.Notes, ";"), "冲突策略") {
		t.Fatalf("冲突策略回退：%+v", got.Share)
	}

	// include / exclude 作用在递归展开后的文件上，并保留目录结构
	task, err = svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, All: true, Include: []string{"**/*.mp4", "*.txt"},
		Exclude: []string{"b.txt"}, Target: "/ms/filtered"})
	if err != nil {
		t.Fatal(err)
	}
	got = waitState(t, m, task.ID)
	if got.State != transfer.StateDone || got.FilesTotal != 3 {
		t.Fatalf("过滤：%+v", got)
	}
	if env.Get(t, "/ms/filtered/docs/sub/d.mp4") != "4444" || env.Get(t, "/ms/filtered/docs/sub/c.txt") != "333" || exists(env, "/ms/filtered/docs/b.txt") {
		t.Fatal("过滤结果不对")
	}

	// 参数与权限
	if _, err := svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, Target: "/ms/x"}); errCode(err) != apierr.CodeBadRequest {
		t.Fatalf("没给 paths：%v", err)
	}
	if _, err := svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, Paths: []string{"/nope"}, Target: "/ms/x"}); errCode(err) != apierr.CodeNotFound {
		t.Fatalf("不存在的路径：%v", err)
	}
	if _, err := svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: strings.Replace(text, "p4p4", "", -1), All: true, Target: "/ms/x"}); errCode(err) != apierr.CodeSharePassword {
		t.Fatalf("缺提取码：%v", err)
	}
	if _, err := svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, All: true, Target: "/ms/.lemuni-staging/x"}); errCode(err) != apierr.CodeInvalidPath {
		t.Fatalf("目标是中转目录：%v", err)
	}
	u := env.User(t, "eve", false)
	env.Grant(t, u.UserID, "ms", "/", "read")
	if _, err := svc.Save(ctx, u, sharelink.SaveRequest{Text: text, All: true, Target: "/ms/eve"}); errCode(err) != apierr.CodePermission {
		t.Fatalf("只读账号转存：%v", err)
	}
	// 只能经分享接口创建
	if _, err := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "share_save", Src: text, Dst: "/ms/x"}); errCode(err) != apierr.CodeInvalidConfig {
		t.Fatalf("任务接口创建 share_save：%v", err)
	}
	// 审计 share.save：不含提取码
	list, _, _ := env.Audit.List(ctx, audit.Query{Action: "share.save", Limit: 100})
	if len(list) == 0 {
		t.Fatal("没有 share.save 审计")
	}
	for _, a := range list {
		if strings.Contains(a.Path+a.Path2+a.Error, "p4p4") {
			t.Fatalf("审计里有提取码：%+v", a)
		}
		for _, v := range a.Detail {
			if s, ok := v.(string); ok && strings.Contains(s, "p4p4") {
				t.Fatalf("审计详情里有提取码：%+v", a)
			}
		}
	}
}

func TestShareSaveCrossDisk(t *testing.T) {
	env, m, svc := shareEnv(t)
	stagingBucket := enginetest.UniqueBucket()
	env.Add(t, "ms", "memshare", map[string]any{"bucket": stagingBucket})
	env.Add(t, "obj", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	s, text := newShare("memshare", "")

	// 跨网盘：中转到 ms，复制到 obj，成功后删掉中转目录
	task, err := svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, All: true, Target: "/obj/in"})
	if err != nil {
		t.Fatal(err)
	}
	if !task.Spec.Share.Staged || task.Spec.Share.Opener != "ms" {
		t.Fatalf("应走中转：%+v", task.Spec.Share)
	}
	got := waitState(t, m, task.ID)
	if got.State != transfer.StateDone || !got.Share.Staged || got.Share.StagingKept || got.FilesDone != 4 {
		t.Fatalf("跨网盘：%+v %+v %v", got, got.Share, got.Failures)
	}
	if env.Get(t, "/obj/in/docs/sub/c.txt") != "333" || env.Get(t, "/obj/in/a.txt") != "1" {
		t.Fatal("跨网盘内容不对")
	}
	if exists(env, "/ms/.lemuni-staging/"+task.ID) || exists(env, "/ms/.lemuni-staging") {
		t.Fatal("中转目录应已删除")
	}
	if strings.Join(got.Share.Saved, ",") != "/obj/in/a.txt,/obj/in/docs" {
		t.Fatalf("结果路径：%v", got.Share.Saved)
	}

	// 转存阶段失败：保留中转目录，修好后重试从中断处继续，成功后清理
	s.FailSave("/docs", "文件被和谐")
	task, err = svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, All: true, Target: "/obj/retry"})
	if err != nil {
		t.Fatal(err)
	}
	got = waitState(t, m, task.ID)
	staging := "/ms/.lemuni-staging/" + task.ID
	if got.State != transfer.StateFailed || !got.Share.StagingKept || got.Share.StagingDir != staging || !exists(env, staging+"/a.txt") ||
		len(got.Failures) != 1 || got.Failures[0].Path != "/docs" {
		t.Fatalf("转存失败应保留中转：%+v %+v %v", got, got.Share, got.Failures)
	}
	if exists(env, "/obj/retry") {
		t.Fatal("转存阶段失败时不应开始复制")
	}
	saves := s.Saves()
	s.FailSave("/docs", "")
	if _, err := m.Retry(ctx, enginetest.Owner, task.ID); err != nil {
		t.Fatal(err)
	}
	got = waitState(t, m, task.ID)
	if got.State != transfer.StateDone || exists(env, staging) || env.Get(t, "/obj/retry/docs/b.txt") != "22" {
		t.Fatalf("重试：%+v %+v %v", got, got.Share, got.Failures)
	}
	if s.Saves()-saves != 1 || exists(env, "/obj/retry/a (1).txt") {
		t.Fatal("重试应只补转存失败的条目")
	}

	// 复制阶段失败（目标已有同名文件且策略为 error）：保留中转目录；处理掉冲突后重试只复制剩下的
	env.Put(t, "/obj/conf/a.txt", "old")
	task, err = svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, All: true, Target: "/obj/conf", Conflict: "error"})
	if err != nil {
		t.Fatal(err)
	}
	got = waitState(t, m, task.ID)
	staging = "/ms/.lemuni-staging/" + task.ID
	if got.State != transfer.StateFailed || !got.Share.StagingKept || !exists(env, staging) || got.FilesFail != 1 ||
		!strings.HasPrefix(got.Failures[0].Path, "/obj/conf/") {
		t.Fatalf("复制失败：%+v %+v %v", got, got.Share, got.Failures)
	}
	if err := env.Engine.Delete(ctx, enginetest.Owner, "/obj/conf/a.txt", true); err != nil {
		t.Fatal(err)
	}
	saves = s.Saves()
	if _, err := m.Retry(ctx, enginetest.Owner, task.ID); err != nil {
		t.Fatal(err)
	}
	got = waitState(t, m, task.ID)
	if got.State != transfer.StateDone || exists(env, staging) || env.Get(t, "/obj/conf/a.txt") != "1" || s.Saves() != saves {
		t.Fatalf("复制阶段重试：%+v %+v", got, got.Share)
	}

	// 没有可写的同网盘存储做中转：说明原因
	_, text2 := newShare("memshare2", "")
	if _, err := svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text2, All: true, Target: "/obj/x"}); errCode(err) != apierr.CodeNotSupported {
		t.Fatalf("没有中转存储：%v", err)
	}
	// 中转存储也要求 write
	u := env.User(t, "fred", false)
	env.Grant(t, u.UserID, "obj", "/", "write")
	env.Grant(t, u.UserID, "ms", "/", "read")
	if _, err := svc.Save(ctx, u, sharelink.SaveRequest{Text: text, All: true, Target: "/obj/fred"}); errCode(err) != apierr.CodeNotSupported {
		t.Fatalf("中转存储只有 read：%v", err)
	}
	if _, err := svc.Save(ctx, u, sharelink.SaveRequest{Text: text, All: true, Target: "/obj/fred", ViaStorage: "ms"}); errCode(err) != apierr.CodePermission {
		t.Fatalf("via_storage 只有 read：%v", err)
	}
}

func TestShareSaveQuota(t *testing.T) {
	env, _, svc := shareEnv(t)
	env.Add(t, "small", "memshare", map[string]any{"bucket": enginetest.UniqueBucket(), "quota": 5})
	_, text := newShare("memshare", "")
	_, err := svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, Paths: []string{"/docs/sub/c.txt", "/docs/sub/d.mp4"}, Target: "/small/x"})
	if errCode(err) != apierr.CodeQuotaExceeded {
		t.Fatalf("容量预检：%v", err)
	}
	if _, err := svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text, Paths: []string{"/a.txt"}, Target: "/small/x"}); err != nil {
		t.Fatalf("容量够：%v", err)
	}
}

func TestShareSaveResumeAfterRestart(t *testing.T) {
	env := enginetest.New(t)
	env.Add(t, "ms", "memshare", map[string]any{"bucket": enginetest.UniqueBucket()})
	s, text := newShare("memshare", "r7r7")
	block := make(chan struct{})
	s.SetSaveErr(func(ctx context.Context, n int) error {
		if n == 1 {
			select {
			case <-block:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})
	svc := sharelink.New(sharelink.Options{Engine: env.Engine, SavePerMinute: -1})
	m := transfer.New(transfer.Options{Engine: env.Engine, Shares: svc})
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	task, err := svc.Save(ctx, enginetest.Owner, sharelink.SaveRequest{Text: text + "?pwd=r7r7", All: true, Target: "/ms/r"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.Saves() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	m.Close() // 守护进程停止：任务保持运行中，下次启动续跑

	// 重启：新的服务（会话缓存是空的，提取码要从加密的断点里取）
	svc2 := sharelink.New(sharelink.Options{Engine: env.Engine})
	m2 := transfer.New(transfer.Options{Engine: env.Engine, Shares: svc2})
	if err := m2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	got, err := m2.Wait(ctx, enginetest.Owner, task.ID, 20*time.Second)
	if err != nil || got.State != transfer.StateDone {
		t.Fatalf("重启后续跑：%+v %v", got, err)
	}
	if env.Get(t, "/ms/r/docs/sub/d.mp4") != "4444" {
		t.Fatal("续跑内容不对")
	}
	close(block)

	// 结束 7 天后清除提取码；之后重试会说明需要重新发起
	env.Store.SetClock(func() time.Time { return time.Now().Add(8 * 24 * time.Hour) })
	defer env.Store.SetClock(time.Now)
	m2.PurgeSharePasswords(ctx)
	raw, _ := env.Store.TaskByID(ctx, task.ID)
	if strings.Contains(string(raw.Checkpoint), "share_pwd\"") || !strings.Contains(string(raw.Checkpoint), "share_pwd_cleared") {
		t.Fatalf("提取码应已清除：%s", raw.Checkpoint)
	}
	if got.Share == nil || got.Share.Phase != "done" {
		t.Fatalf("结果：%+v", got.Share)
	}
	_ = vfs.ErrSharePassword
}
