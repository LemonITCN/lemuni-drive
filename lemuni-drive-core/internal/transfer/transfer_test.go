package transfer_test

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
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/transfer"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"

	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/local"
)

var ctx = context.Background()

func newManager(t *testing.T, env *enginetest.Env) *transfer.Manager {
	t.Helper()
	m := transfer.New(transfer.Options{Engine: env.Engine, PartThreshold: 8})
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func wait(t *testing.T, m *transfer.Manager, id string) engine.Task {
	t.Helper()
	task, err := m.Wait(ctx, enginetest.Owner, id, 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if task.State != transfer.StateDone {
		t.Fatalf("任务 %s 状态 %s：%s %+v", id, task.State, task.Error, task.Failures)
	}
	return task
}

func exists(env *enginetest.Env, p string) bool {
	_, err := env.Engine.Stat(ctx, enginetest.Owner, p)
	return err == nil
}

func TestCrossStorageCopyMove(t *testing.T) {
	env := enginetest.New(t)
	m := newManager(t, env)
	env.Add(t, "a", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "b", "memplain", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "disk", "local", map[string]any{"root": t.TempDir()})
	env.Put(t, "/a/src/one.txt", "1")
	env.Put(t, "/a/src/sub/two.txt", "22")
	env.Put(t, "/a/src/sub/deep/three.txt", "333")

	// 跨存储复制：引擎返回任务
	_, task, err := env.Engine.Copy(ctx, enginetest.Owner, "/a/src", "/b/dst", "")
	if err != nil || task == nil {
		t.Fatalf("跨存储复制：%v %v", task, err)
	}
	done := wait(t, m, task.ID)
	if done.FilesDone != 3 || done.BytesDone != 6 || done.BytesTotal != 6 {
		t.Fatalf("统计：%+v", done)
	}
	if env.Get(t, "/b/dst/sub/deep/three.txt") != "333" {
		t.Fatal("复制内容不对")
	}
	// 跨存储移动到本机目录
	_, task, err = env.Engine.Move(ctx, enginetest.Owner, "/a/src", "/disk/moved", "")
	if err != nil || task == nil {
		t.Fatal(err)
	}
	wait(t, m, task.ID)
	if env.Get(t, "/disk/moved/sub/two.txt") != "22" || exists(env, "/a/src") {
		t.Fatal("移动后源还在或目标不对")
	}
	// 同一存储、驱动不支持复制的目录复制：转任务
	_, task, err = env.Engine.Copy(ctx, enginetest.Owner, "/b/dst", "/b/dst2", "")
	if err != nil || task == nil {
		t.Fatalf("兜底目录复制：%v", err)
	}
	wait(t, m, task.ID)
	if env.Get(t, "/b/dst2/one.txt") != "1" {
		t.Fatal("兜底目录复制内容不对")
	}
	// 冲突：默认 error 时已存在的文件记失败；skip 跳过；update 相同跳过
	env.Put(t, "/a/c/x.txt", "x")
	env.Put(t, "/b/c/x.txt", "old")
	tk, err := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "copy", Src: "/a/c", Dst: "/b/c"})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := m.Wait(ctx, enginetest.Owner, tk.ID, 10*time.Second)
	if got.State != transfer.StateFailed || got.FilesFail != 1 || len(got.Failures) != 1 {
		t.Fatalf("冲突失败：%+v", got)
	}
	tk, _ = m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "copy", Src: "/a/c", Dst: "/b/c", Conflict: engine.ConflictSkip})
	got = wait(t, m, tk.ID)
	if got.FilesSkip != 1 || env.Get(t, "/b/c/x.txt") != "old" {
		t.Fatalf("skip：%+v", got)
	}
	tk, _ = m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "copy", Src: "/a/c", Dst: "/b/c", Conflict: engine.ConflictOverwrite})
	wait(t, m, tk.ID)
	if env.Get(t, "/b/c/x.txt") != "x" {
		t.Fatal("overwrite")
	}
	tk, _ = m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "copy", Src: "/a/c", Dst: "/b/c", Conflict: engine.ConflictRename})
	wait(t, m, tk.ID)
	if !exists(env, "/b/c (1)/x.txt") {
		t.Fatal("rename：目录根应改名")
	}
}

func TestTaskPermissions(t *testing.T) {
	env := enginetest.New(t)
	m := newManager(t, env)
	env.Add(t, "a", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "b", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Put(t, "/a/f.txt", "f")
	u := env.User(t, "dave", false)
	env.Grant(t, u.UserID, "a", "/", "read")
	_, err := m.Create(ctx, u, engine.TaskSpec{Kind: "copy", Src: "/a/f.txt", Dst: "/b/f.txt"})
	if !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("没有目标权限：%v", err)
	}
	_, err = m.Create(ctx, u, engine.TaskSpec{Kind: "move", Src: "/a/f.txt", Dst: "/a/g.txt"})
	if !errors.Is(err, vfs.ErrPermission) {
		t.Fatalf("只读移动：%v", err)
	}
	// 普通账号（无令牌、非管理员）不能用本机文件桥
	_, err = m.Create(ctx, u, engine.TaskSpec{Kind: "download", Src: "/a/f.txt", Dst: filepath.Join(t.TempDir(), "f.txt")})
	if !errors.Is(err, vfs.ErrPermission) {
		t.Fatalf("普通账号下载到本机：%v", err)
	}
	// 令牌只授权了某个本机目录
	allowed, other := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(other, "x.txt"), []byte("x"), 0o600)
	tok := &engine.Principal{LocalOwner: true, Source: engine.SourceMCP, TokenID: 3, Token: &engine.TokenScope{
		Storages:  []engine.PathGrant{{Path: "/", Perm: engine.PermWrite}},
		HostPaths: []engine.PathGrant{{Path: allowed, Perm: engine.PermWrite}},
	}}
	_, err = m.Create(ctx, tok, engine.TaskSpec{Kind: "upload", Src: filepath.Join(other, "x.txt"), Dst: "/b/x.txt"})
	if !errors.Is(err, vfs.ErrPermission) {
		t.Fatalf("授权外的本机路径：%v", err)
	}
	// 经符号链接逃出授权目录
	if err := os.Symlink(other, filepath.Join(allowed, "link")); err == nil {
		_, err = m.Create(ctx, tok, engine.TaskSpec{Kind: "upload", Src: filepath.Join(allowed, "link", "x.txt"), Dst: "/b/x.txt"})
		if !errors.Is(err, vfs.ErrPermission) {
			t.Fatalf("符号链接逃逸：%v", err)
		}
	}
	// 用户只看见自己的任务
	tk, err := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "copy", Src: "/a/f.txt", Dst: "/b/f.txt"})
	if err != nil {
		t.Fatal(err)
	}
	wait(t, m, tk.ID)
	if _, err := m.Get(ctx, u, tk.ID); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("看见别人的任务：%v", err)
	}
	list, _, _ := m.List(ctx, u, "", 0, "")
	if len(list) != 0 {
		t.Fatalf("任务列表：%+v", list)
	}
	// 无效的任务定义
	if _, err := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "nope"}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("未知类型：%v", err)
	}
	if _, err := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "fetch_url", Src: "file:///etc/passwd", Dst: "/b/p"}); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Fatalf("file:// 地址：%v", err)
	}
}

func TestUploadDownloadHost(t *testing.T) {
	env := enginetest.New(t)
	m := newManager(t, env)
	env.Add(t, "s", "memmulti", map[string]any{"bucket": enginetest.UniqueBucket(), "part_size": 4})
	src := t.TempDir()
	os.MkdirAll(filepath.Join(src, "logs", "old"), 0o755)
	os.WriteFile(filepath.Join(src, "logs", "a.log"), []byte("alpha log content"), 0o600)
	os.WriteFile(filepath.Join(src, "logs", "old", "b.log"), []byte("b"), 0o600)
	os.WriteFile(filepath.Join(src, "logs", "skip.tmp"), []byte("t"), 0o600)
	tk, err := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "upload", Src: filepath.Join(src, "logs"), Dst: "/s/backup",
		Include: []string{"**/*.log"}, DeleteSource: true})
	if err != nil {
		t.Fatal(err)
	}
	done := wait(t, m, tk.ID)
	if done.FilesDone != 2 {
		t.Fatalf("上传：%+v", done)
	}
	if env.Get(t, "/s/backup/a.log") != "alpha log content" || env.Get(t, "/s/backup/old/b.log") != "b" || exists(env, "/s/backup/skip.tmp") {
		t.Fatal("上传内容或过滤不对")
	}
	if _, err := os.Stat(filepath.Join(src, "logs", "a.log")); !os.IsNotExist(err) {
		t.Fatal("上传后没有删除本地源文件")
	}
	if _, err := os.Stat(filepath.Join(src, "logs", "skip.tmp")); err != nil {
		t.Fatal("被过滤的文件不该删")
	}
	// 下载整个目录
	dl := filepath.Join(t.TempDir(), "restore")
	tk, _ = m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "download", Src: "/s/backup", Dst: dl})
	wait(t, m, tk.ID)
	if b, _ := os.ReadFile(filepath.Join(dl, "old", "b.log")); string(b) != "b" {
		t.Fatalf("下载内容：%q", b)
	}
	// 单个文件下载到已存在的目录：放进目录
	dl2 := t.TempDir()
	tk, _ = m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "download", Src: "/s/backup/a.log", Dst: dl2})
	wait(t, m, tk.ID)
	if b, _ := os.ReadFile(filepath.Join(dl2, "a.log")); string(b) != "alpha log content" {
		t.Fatalf("单文件下载：%q", b)
	}
	matches, _ := filepath.Glob(filepath.Join(dl, "*.lemuni-part"))
	if len(matches) != 0 {
		t.Fatalf("残留临时文件：%v", matches)
	}
}

func TestMultipartResumeAfterRestart(t *testing.T) {
	env := enginetest.New(t)
	bucket := enginetest.UniqueBucket()
	env.Add(t, "src", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "dst", "memmulti", map[string]any{"bucket": bucket, "part_size": 4})
	content := strings.Repeat("0123456789", 4) // 40 字节 = 10 片
	env.Put(t, "/src/big.bin", content)

	block := make(chan struct{})
	enginetest.PartHook.Store(func(c context.Context, b string, n int) error {
		if b == bucket && n == 6 {
			select {
			case <-block:
			case <-c.Done():
				return c.Err()
			}
		}
		return nil
	})
	defer enginetest.PartHook.Store(func(context.Context, string, int) error { return nil })

	m1 := transfer.New(transfer.Options{Engine: env.Engine, PartThreshold: 8})
	if err := m1.Start(ctx); err != nil {
		t.Fatal(err)
	}
	tk, err := m1.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "copy", Src: "/src/big.bin", Dst: "/dst/big.bin"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for enginetest.PartCalls(bucket) < 5 {
		if time.Now().After(deadline) {
			t.Fatalf("分片没有开始：%d", enginetest.PartCalls(bucket))
		}
		time.Sleep(10 * time.Millisecond)
	}
	m1.Close() // 模拟守护进程退出
	st, _ := env.Store.TaskByID(ctx, tk.ID)
	if st.State != transfer.StateRunning || !strings.Contains(string(st.Checkpoint), "parts") {
		t.Fatalf("退出时的任务：%s %s", st.State, st.Checkpoint)
	}
	close(block)

	m2 := newManager(t, env) // 重启：自动续跑
	done := wait(t, m2, tk.ID)
	if env.Get(t, "/dst/big.bin") != content {
		t.Fatal("续传后内容不对")
	}
	if calls := enginetest.PartCalls(bucket); calls != 10 {
		t.Fatalf("续传时重传了已完成的分片：共 %d 次", calls)
	}
	if done.BytesDone != 40 {
		t.Fatalf("字节统计：%+v", done)
	}
}

func TestCancelRetryAndSyncMirror(t *testing.T) {
	env := enginetest.New(t)
	m := newManager(t, env)
	bucket := enginetest.UniqueBucket()
	env.Add(t, "a", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "m", "memmulti", map[string]any{"bucket": bucket, "part_size": 4})
	env.Put(t, "/a/big.bin", strings.Repeat("z", 40))
	enginetest.PartHook.Store(func(c context.Context, b string, n int) error {
		if b == bucket && n == 2 {
			<-c.Done()
			return c.Err()
		}
		return nil
	})
	tk, _ := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "copy", Src: "/a/big.bin", Dst: "/m/big.bin"})
	for enginetest.PartCalls(bucket) < 1 {
		time.Sleep(10 * time.Millisecond)
	}
	if err := m.Cancel(ctx, enginetest.Owner, tk.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := m.Get(ctx, enginetest.Owner, tk.ID)
	if got.State != transfer.StateCanceled {
		t.Fatalf("取消后：%s", got.State)
	}
	enginetest.PartHook.Store(func(context.Context, string, int) error { return nil })
	if _, err := m.Retry(ctx, enginetest.Owner, tk.ID); err != nil {
		t.Fatal(err)
	}
	wait(t, m, tk.ID)
	if env.Get(t, "/m/big.bin") != strings.Repeat("z", 40) {
		t.Fatal("重试后内容不对")
	}

	// sync 镜像：目标多出的文件进回收站，相同的跳过
	env.Put(t, "/a/s/keep.txt", "k")
	env.Put(t, "/a/s/new.txt", "n")
	env.Put(t, "/m/s/keep.txt", "k")
	env.Put(t, "/m/s/extra.txt", "e")
	env.Put(t, "/m/s/olddir/x.txt", "x")
	tk, err := m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "sync", Src: "/a/s", Dst: "/m/s", Mirror: true})
	if err != nil {
		t.Fatal(err)
	}
	done := wait(t, m, tk.ID)
	if done.FilesSkip != 1 || done.FilesDone != 1 {
		t.Fatalf("sync 统计：%+v", done)
	}
	if exists(env, "/m/s/extra.txt") || exists(env, "/m/s/olddir") || env.Get(t, "/m/s/new.txt") != "n" {
		t.Fatal("镜像结果不对")
	}
	items, _, _ := env.Engine.Trash().List(ctx, enginetest.Owner, "m", 0, "")
	if len(items) != 2 {
		t.Fatalf("镜像删除应进回收站：%+v", items)
	}
	// 递归删除任务
	tk, _ = m.Create(ctx, enginetest.Owner, engine.TaskSpec{Kind: "delete", Src: "/m/s"})
	wait(t, m, tk.ID)
	if exists(env, "/m/s") {
		t.Fatal("删除任务")
	}
}
