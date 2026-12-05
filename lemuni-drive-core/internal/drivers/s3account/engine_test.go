package s3account

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 经引擎使用账号型存储：账号 ID 写回配置、删除进桶内回收站并能恢复、跨桶复制由引擎读写完成、根目录规则生效。
func TestThroughEngine(t *testing.T) {
	ctx := context.Background()
	_, url := newFake(t, "alpha", "beta")
	env := enginetest.New(t)
	info := env.Add(t, "acct", driverID, map[string]any{"provider": "minio", "endpoint": url, "access_key": "AKTEST", "secret_key": "SKTEST"})
	e := env.Engine

	res, err := e.List(ctx, enginetest.Owner, "/acct", vfs.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 || res.Items[0].Name != "alpha" || res.Items[0].Extra["region"] == nil {
		t.Fatalf("根目录：%+v", res.Items)
	}
	rec, _ := env.Store.StorageByID(ctx, info.ID)
	if rec.Config["account"] != "GoFakeS3" {
		t.Fatalf("账号 ID 应写回配置：%v", rec.Config)
	}

	env.Put(t, "/acct/alpha/docs/a.txt", "hello")
	if err := e.Delete(ctx, enginetest.Owner, "/acct/alpha/docs/a.txt", false); err != nil {
		t.Fatalf("删除进回收站：%v", err)
	}
	items, _, err := e.Trash().List(ctx, enginetest.Owner, "acct", 10, "")
	if err != nil || len(items) != 1 || items[0].Path != "/acct/alpha/docs/a.txt" {
		t.Fatalf("回收站：%+v %v", items, err)
	}
	res, _ = e.List(ctx, enginetest.Owner, "/acct/alpha", vfs.ListOptions{})
	for _, it := range res.Items {
		if strings.Contains(it.Name, "lemuni-trash") {
			t.Fatalf("桶内回收目录应隐藏：%+v", res.Items)
		}
	}
	if _, err := e.Trash().Restore(ctx, enginetest.Owner, items[0].ID, engine.ConflictError); err != nil {
		t.Fatalf("恢复：%v", err)
	}
	if got := env.Get(t, "/acct/alpha/docs/a.txt"); got != "hello" {
		t.Fatalf("恢复后内容 %q", got)
	}

	// 跨桶复制：驱动返回 ErrNotSupported，引擎读写复制
	if _, _, err := e.Copy(ctx, enginetest.Owner, "/acct/alpha/docs/a.txt", "/acct/beta/a-copy.txt", engine.ConflictError); err != nil {
		t.Fatalf("跨桶复制：%v", err)
	}
	if got := env.Get(t, "/acct/beta/a-copy.txt"); got != "hello" {
		t.Fatalf("跨桶复制内容 %q", got)
	}
	// 根目录规则
	if err := e.Delete(ctx, enginetest.Owner, "/acct/alpha", true); !errors.Is(err, vfs.ErrPermission) {
		t.Fatalf("删除存储桶应被拒绝：%v", err)
	}
	if err := e.Delete(ctx, enginetest.Owner, "/acct/beta", false); err == nil {
		t.Fatal("存储桶进回收站应被拒绝")
	}
	if _, err := e.Mkdir(ctx, enginetest.Owner, "/acct/newbucket"); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("默认不能建存储桶：%v", err)
	}
}
