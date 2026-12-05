package engine_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"

	_ "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/local"
)

var ctx = context.Background()

func names(items []engine.Entry) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Name)
	}
	sort.Strings(out)
	return out
}

func list(t *testing.T, env *enginetest.Env, p *engine.Principal, path string) []string {
	t.Helper()
	res, err := env.Engine.List(ctx, p, path, vfs.ListOptions{})
	if err != nil {
		t.Fatalf("List %s：%v", path, err)
	}
	return names(res.Items)
}

func is(t *testing.T, err, kind error, what string) {
	t.Helper()
	if !errors.Is(err, kind) {
		t.Fatalf("%s：期望 %v，得到 %v", what, kind, err)
	}
}

func write(env *enginetest.Env, p *engine.Principal, path, content string) error {
	_, err := env.Engine.Write(ctx, p, path, strings.NewReader(content), engine.WriteOptions{Size: int64(len(content))})
	return err
}

func TestPermissionMatrix(t *testing.T) {
	env := enginetest.New(t)
	env.Add(t, "a", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "b", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Put(t, "/a/r/file.txt", "hello")
	env.Put(t, "/a/w/x.txt", "x")
	env.Put(t, "/b/secret.txt", "s")

	u := env.User(t, "alice", false)
	env.Grant(t, u.UserID, "a", "/r", "read")
	env.Grant(t, u.UserID, "a", "/w", "write")

	// 根目录只看得见有授权的存储
	if got := list(t, env, u, "/"); strings.Join(got, ",") != "a" {
		t.Fatalf("根目录：%v", got)
	}
	// 存储根只有通行权限：只列出通向授权路径的子项
	if got := list(t, env, u, "/a"); strings.Join(got, ",") != "r,w" {
		t.Fatalf("/a：%v", got)
	}
	_, err := env.Engine.Stat(ctx, u, "/b/secret.txt")
	is(t, err, vfs.ErrNotExist, "看不见的存储")
	_, err = env.Engine.List(ctx, u, "/b", vfs.ListOptions{})
	is(t, err, vfs.ErrNotExist, "看不见的存储列表")

	// read / write / delete 逐级
	is(t, write(env, u, "/a/r/new.txt", "n"), vfs.ErrPermission, "只读目录写入")
	if err := write(env, u, "/a/w/new.txt", "n"); err != nil {
		t.Fatalf("可写目录写入：%v", err)
	}
	is(t, env.Engine.Delete(ctx, u, "/a/w/new.txt", false), vfs.ErrPermission, "write 权限删除")
	if _, _, err := env.Engine.Open(ctx, u, "/a/r/file.txt", vfs.ReadOptions{Length: -1}); err != nil {
		t.Fatalf("读：%v", err)
	}
	// 管理权限：普通账号看不见存储配置、不能改
	si, err := env.Engine.Storages().List(ctx, u)
	if err != nil || len(si) != 1 || si[0].Config != nil || si[0].MyPerm != "none" {
		t.Fatalf("存储列表：%+v %v", si, err)
	}
	_, err = env.Engine.Storages().Update(ctx, u, si[0].ID, engine.StorageInput{ReadOnly: ptr(true)})
	is(t, err, vfs.ErrPermission, "普通账号改存储")

	// 自己的存储：manage
	name := "mine"
	mine, err := env.Engine.Storages().Add(ctx, u, engine.StorageInput{Name: &name, Driver: "memtest", Config: map[string]any{"bucket": enginetest.UniqueBucket()}})
	if err != nil {
		t.Fatalf("普通账号添加自己的存储：%v", err)
	}
	if mine.MyPerm != "manage" {
		t.Fatalf("自己的存储权限 %s", mine.MyPerm)
	}
	if err := write(env, u, "/mine/a.txt", "1"); err != nil {
		t.Fatal(err)
	}
	// local 驱动只有管理员能加
	ln := "loc"
	_, err = env.Engine.Storages().Add(ctx, u, engine.StorageInput{Name: &ln, Driver: "local", Config: map[string]any{"root": t.TempDir()}})
	is(t, err, vfs.ErrPermission, "普通账号添加本机目录")

	// 令牌：有效权限 = min(账号, 令牌)
	tok := &engine.Principal{LocalOwner: true, Source: engine.SourceMCP, TokenID: 9,
		Token: &engine.TokenScope{Storages: []engine.PathGrant{{Path: "/a", Perm: engine.PermRead}}}}
	if got := list(t, env, tok, "/"); strings.Join(got, ",") != "a" {
		t.Fatalf("令牌根目录：%v", got)
	}
	is(t, write(env, tok, "/a/w/t.txt", "t"), vfs.ErrPermission, "令牌只读")
	_, err = env.Engine.Storages().Update(ctx, tok, si[0].ID, engine.StorageInput{ReadOnly: ptr(true)})
	is(t, err, vfs.ErrPermission, "令牌没有 manage")

	// 对 AI 隐藏：MCP 完全看不见（优先于令牌授权）
	ai := &engine.Principal{LocalOwner: true, Source: engine.SourceMCP, Token: &engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermManage}}, Manage: true}}
	if _, err := env.Engine.Storages().Update(ctx, enginetest.Owner, idOf(t, env, "b"), engine.StorageInput{HiddenAI: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if got := list(t, env, ai, "/"); strings.Contains(strings.Join(got, ","), "b") {
		t.Fatalf("隐藏存储对 AI 可见：%v", got)
	}
	_, err = env.Engine.Stat(ctx, ai, "/b/secret.txt")
	is(t, err, vfs.ErrNotExist, "AI 读隐藏存储")
	if _, err := env.Engine.Stat(ctx, enginetest.Owner, "/b/secret.txt"); err != nil {
		t.Fatalf("本机所有者读隐藏存储：%v", err)
	}

	// 只读存储：连本机所有者也不能写
	if _, err := env.Engine.Storages().Update(ctx, enginetest.Owner, idOf(t, env, "a"), engine.StorageInput{ReadOnly: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	is(t, write(env, enginetest.Owner, "/a/ro.txt", "x"), vfs.ErrPermission, "只读存储写入")

	// 无身份 / 未登录的空身份什么都看不见
	nobody := &engine.Principal{Source: engine.SourceWeb}
	if got := list(t, env, nobody, "/"); len(got) != 0 {
		t.Fatalf("空身份根目录：%v", got)
	}
}

func ptr[T any](v T) *T { return &v }

func idOf(t *testing.T, env *enginetest.Env, name string) int64 {
	t.Helper()
	rec, err := env.Store.StorageByName(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	return rec.ID
}

func TestPathRulesAndInternalDir(t *testing.T) {
	env := enginetest.New(t)
	env.Add(t, "s", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	is(t, write(env, enginetest.Owner, "/s/../etc/passwd", "x"), vfs.ErrInvalidPath, "..")
	is(t, write(env, enginetest.Owner, "/s/a\\b", "x"), vfs.ErrInvalidPath, "反斜杠")
	is(t, write(env, enginetest.Owner, "/s/.lemuni-trash/x", "x"), vfs.ErrNotExist, "内部目录")
	_, err := env.Engine.Mkdir(ctx, enginetest.Owner, "/s")
	is(t, err, vfs.ErrInvalidPath, "存储根 mkdir")
	is(t, env.Engine.Delete(ctx, enginetest.Owner, "/s", false), vfs.ErrInvalidPath, "删除存储根")
	_, err = env.Engine.Mkdir(ctx, enginetest.Owner, "/")
	is(t, err, vfs.ErrInvalidPath, "根目录 mkdir")
	env.Put(t, "/s/d/f.txt", "1")
	if err := env.Engine.Delete(ctx, enginetest.Owner, "/s/d/f.txt", false); err != nil {
		t.Fatal(err)
	}
	if got := list(t, env, enginetest.Owner, "/s"); strings.Join(got, ",") != "d" {
		t.Fatalf("回收目录出现在列表里：%v", got)
	}
	tree, err := env.Engine.Tree(ctx, enginetest.Owner, "/s", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range tree {
		if strings.Contains(e.Path, ".lemuni-trash") {
			t.Fatalf("tree 出现内部目录：%s", e.Path)
		}
	}
	// 存储名规则
	for _, bad := range []string{"", ".hidden", "a/b", "a b", strings.Repeat("x", 65)} {
		n := bad
		_, err := env.Engine.Storages().Add(ctx, enginetest.Owner, engine.StorageInput{Name: &n, Driver: "memtest", Config: map[string]any{"bucket": "x"}})
		is(t, err, vfs.ErrInvalidConfig, "名字 "+bad)
	}
	dup := "S"
	_, err = env.Engine.Storages().Add(ctx, enginetest.Owner, engine.StorageInput{Name: &dup, Driver: "memtest", Config: map[string]any{"bucket": "x"}})
	is(t, err, vfs.ErrExist, "大小写不同的重名")
	cn := "备份_01"
	if _, err := env.Engine.Storages().Add(ctx, enginetest.Owner, engine.StorageInput{Name: &cn, Driver: "memtest", Config: map[string]any{"bucket": enginetest.UniqueBucket()}}); err != nil {
		t.Fatalf("中文名：%v", err)
	}
	// 统一路径第一段不区分大小写
	env.Put(t, "/S/case.txt", "c")
	if env.Get(t, "/s/case.txt") != "c" {
		t.Fatal("大小写不同的存储名读不到")
	}
}

func TestWriteConflictEditAppend(t *testing.T) {
	env := enginetest.New(t)
	for _, drv := range []string{"memtest", "memplain"} {
		t.Run(drv, func(t *testing.T) {
			name := "w" + drv
			env.Add(t, name, drv, map[string]any{"bucket": enginetest.UniqueBucket()})
			p := "/" + name + "/doc/a.txt"
			if err := write(env, enginetest.Owner, p, "one two two"); err != nil {
				t.Fatal(err)
			}
			is(t, write(env, enginetest.Owner, p, "x"), vfs.ErrExist, "默认冲突策略")
			e, err := env.Engine.Write(ctx, enginetest.Owner, p, strings.NewReader("r"), engine.WriteOptions{Size: -1, Conflict: engine.ConflictRename})
			if err != nil || e.Name != "a (1).txt" {
				t.Fatalf("rename：%v %v", e.Name, err)
			}
			e, err = env.Engine.Write(ctx, enginetest.Owner, p, strings.NewReader("zzz"), engine.WriteOptions{Size: -1, Conflict: engine.ConflictSkip})
			if err != nil || env.Get(t, p) != "one two two" {
				t.Fatalf("skip：%v", err)
			}
			_, err = env.Engine.Write(ctx, enginetest.Owner, p, strings.NewReader("x"), engine.WriteOptions{Size: -1, IfMatch: strings.Repeat("0", 64)})
			is(t, err, vfs.ErrConflict, "IfMatch 不符")
			sum := sha256.Sum256([]byte("one two two"))
			if _, err := env.Engine.Write(ctx, enginetest.Owner, p, strings.NewReader("one two two"), engine.WriteOptions{Size: -1, IfMatch: hex.EncodeToString(sum[:])}); err != nil {
				t.Fatalf("IfMatch 相符：%v", err)
			}
			_, _, err = env.Engine.Edit(ctx, enginetest.Owner, p, "two", "2", false)
			is(t, err, vfs.ErrConflict, "不唯一的替换")
			_, _, err = env.Engine.Edit(ctx, enginetest.Owner, p, "three", "3", false)
			is(t, err, vfs.ErrConflict, "没有匹配")
			n, _, err := env.Engine.Edit(ctx, enginetest.Owner, p, "two", "2", true)
			if err != nil || n != 2 || env.Get(t, p) != "one 2 2" {
				t.Fatalf("全部替换：%d %v %q", n, err, env.Get(t, p))
			}
			if _, _, err := env.Engine.Edit(ctx, enginetest.Owner, p, "one", "1", false); err != nil || env.Get(t, p) != "1 2 2" {
				t.Fatalf("唯一替换：%v", err)
			}
			if _, err := env.Engine.Append(ctx, enginetest.Owner, p, strings.NewReader("\nmore")); err != nil || env.Get(t, p) != "1 2 2\nmore" {
				t.Fatalf("追加：%v", err)
			}
			if _, err := env.Engine.Append(ctx, enginetest.Owner, "/"+name+"/new.log", strings.NewReader("first")); err != nil || env.Get(t, "/"+name+"/new.log") != "first" {
				t.Fatalf("追加新文件：%v", err)
			}
			h, err := env.Engine.Hash(ctx, enginetest.Owner, "/"+name+"/new.log", "md5")
			if err != nil || h != "8b04d5e3775d298e78455efc5ca404d5" {
				t.Fatalf("md5：%s %v", h, err)
			}
		})
	}
}

func TestMoveCopySameAndCross(t *testing.T) {
	env := enginetest.New(t)
	env.Add(t, "full", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "plain", "memplain", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Put(t, "/full/a.txt", "A")
	env.Put(t, "/full/dir/b.txt", "B")
	env.Put(t, "/plain/p.txt", "P")
	env.Put(t, "/plain/pd/q.txt", "Q")

	// 同一存储、驱动支持：同步完成
	ent, task, err := env.Engine.Copy(ctx, enginetest.Owner, "/full/dir", "/full/dir2", "")
	if err != nil || task != nil || ent == nil || env.Get(t, "/full/dir2/b.txt") != "B" {
		t.Fatalf("服务端复制：%v %v", task, err)
	}
	ent, task, err = env.Engine.Move(ctx, enginetest.Owner, "/full/a.txt", "/full/moved/a.txt", "")
	if err != nil || task != nil || ent.Path != "/full/moved/a.txt" {
		t.Fatalf("服务端移动：%+v %v", ent, err)
	}
	_, _, err = env.Engine.Move(ctx, enginetest.Owner, "/full/dir", "/full/dir/inner", "")
	is(t, err, vfs.ErrInvalidPath, "移动到自己里面")
	// 同一存储、驱动不支持：小文件同步兜底
	ent, task, err = env.Engine.Move(ctx, enginetest.Owner, "/plain/p.txt", "/plain/p2.txt", "")
	if err != nil || task != nil || env.Get(t, "/plain/p2.txt") != "P" {
		t.Fatalf("兜底移动：%v", err)
	}
	if _, err := env.Engine.Stat(ctx, enginetest.Owner, "/plain/p.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("兜底移动后源还在：%v", err)
	}
	if _, err := env.Engine.Rename(ctx, enginetest.Owner, "/plain/p2.txt", "p3.txt"); err != nil {
		t.Fatalf("兜底改名：%v", err)
	}
	// 目录与跨存储：没有传输引擎时报不支持（传输引擎的测试在 internal/transfer）
	_, _, err = env.Engine.Copy(ctx, enginetest.Owner, "/plain/pd", "/plain/pd2", "")
	is(t, err, vfs.ErrNotSupported, "目录兜底复制需要任务")
	_, _, err = env.Engine.Copy(ctx, enginetest.Owner, "/full/dir", "/plain/x", "")
	is(t, err, vfs.ErrNotSupported, "跨存储需要任务")
	// 冲突策略
	env.Put(t, "/full/c1.txt", "1")
	env.Put(t, "/full/c2.txt", "2")
	_, _, err = env.Engine.Copy(ctx, enginetest.Owner, "/full/c1.txt", "/full/c2.txt", "")
	is(t, err, vfs.ErrExist, "复制冲突")
	ent, _, err = env.Engine.Copy(ctx, enginetest.Owner, "/full/c1.txt", "/full/c2.txt", engine.ConflictRename)
	if err != nil || ent.Name != "c2 (1).txt" {
		t.Fatalf("复制改名：%+v %v", ent, err)
	}
	if _, _, err := env.Engine.Copy(ctx, enginetest.Owner, "/full/c1.txt", "/full/c2.txt", engine.ConflictOverwrite); err != nil || env.Get(t, "/full/c2.txt") != "1" {
		t.Fatalf("复制覆盖：%v", err)
	}
}

func TestTrashRoundTrip(t *testing.T) {
	env := enginetest.New(t)
	tr := env.Engine.Trash()
	for _, drv := range []string{"memtest", "memplain"} {
		t.Run(drv, func(t *testing.T) {
			name := "t" + drv
			env.Add(t, name, drv, map[string]any{"bucket": enginetest.UniqueBucket()})
			env.Put(t, "/"+name+"/d/x.txt", "X")
			env.Put(t, "/"+name+"/d/y.txt", "Y")
			if err := env.Engine.Delete(ctx, enginetest.Owner, "/"+name+"/d", false); err != nil {
				t.Fatal(err)
			}
			if _, err := env.Engine.Stat(ctx, enginetest.Owner, "/"+name+"/d"); !errors.Is(err, vfs.ErrNotExist) {
				t.Fatalf("删除后还在：%v", err)
			}
			items, _, err := tr.List(ctx, enginetest.Owner, name, 0, "")
			if err != nil || len(items) != 1 || items[0].Path != "/"+name+"/d" || !items[0].IsDir {
				t.Fatalf("回收站列表：%+v %v", items, err)
			}
			if items[0].ExpiresAt.Sub(items[0].DeletedAt) != 30*24*time.Hour {
				t.Fatalf("默认保留期：%v", items[0].ExpiresAt.Sub(items[0].DeletedAt))
			}
			// 原位置又有了同名目录：默认报冲突，rename 恢复成新名字
			env.Put(t, "/"+name+"/d/z.txt", "Z")
			_, err = tr.Restore(ctx, enginetest.Owner, items[0].ID, "")
			is(t, err, vfs.ErrExist, "恢复冲突")
			ent, err := tr.Restore(ctx, enginetest.Owner, items[0].ID, engine.ConflictRename)
			if err != nil || ent.Path != "/"+name+"/d (1)" || env.Get(t, "/"+name+"/d (1)/x.txt") != "X" {
				t.Fatalf("恢复：%+v %v", ent, err)
			}
			items, _, _ = tr.List(ctx, enginetest.Owner, name, 0, "")
			if len(items) != 0 {
				t.Fatalf("恢复后回收站不空：%+v", items)
			}
			// 再删再清空
			if err := env.Engine.Delete(ctx, enginetest.Owner, "/"+name+"/d (1)", false); err != nil {
				t.Fatal(err)
			}
			items, _, _ = tr.List(ctx, enginetest.Owner, name, 0, "")
			if err := tr.Purge(ctx, enginetest.Owner, items[0].ID); err != nil {
				t.Fatal(err)
			}
			if b, _ := enginetest.Bucket(bucketOf(t, env, name)).Stat(ctx, vfs.TrashDir+"/"+items[0].ID); b.Path != "" {
				t.Fatalf("清空后回收目录还在")
			}
		})
	}
}

func bucketOf(t *testing.T, env *enginetest.Env, name string) string {
	rec, err := env.Store.StorageByName(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	return rec.Config["bucket"].(string)
}

func TestTrashPurgeRulesAndExpiry(t *testing.T) {
	env := enginetest.New(t)
	env.Add(t, "s", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Put(t, "/s/a.txt", "a")
	env.Put(t, "/s/b.txt", "b")
	tok := &engine.Principal{LocalOwner: true, Source: engine.SourceMCP, TokenID: 1,
		Token: &engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermDelete}}}}
	is(t, env.Engine.Delete(ctx, tok, "/s/a.txt", true), vfs.ErrPermission, "令牌没有 purge 永久删除")
	if err := env.Engine.Delete(ctx, tok, "/s/a.txt", false); err != nil {
		t.Fatalf("令牌删除进回收站：%v", err)
	}
	items, _, _ := env.Engine.Trash().List(ctx, tok, "", 0, "")
	if len(items) != 1 {
		t.Fatalf("回收站：%+v", items)
	}
	is(t, env.Engine.Trash().Purge(ctx, tok, items[0].ID), vfs.ErrPermission, "令牌没有 purge 清空")
	// 保留 0 天：删除即永久删除，令牌没有 purge 时拒绝
	if err := env.Store.SetSetting(ctx, engine.SettingTrashDays, 0); err != nil {
		t.Fatal(err)
	}
	is(t, env.Engine.Delete(ctx, tok, "/s/b.txt", false), vfs.ErrPermission, "回收站关闭时令牌删除")
	if err := env.Engine.Delete(ctx, enginetest.Owner, "/s/b.txt", false); err != nil {
		t.Fatal(err)
	}
	items, _, _ = env.Engine.Trash().List(ctx, enginetest.Owner, "", 0, "")
	if len(items) != 1 {
		t.Fatalf("保留 0 天仍进了回收站：%+v", items)
	}
	// 到期清理
	env.Store.SetClock(func() time.Time { return time.Now().Add(31 * 24 * time.Hour) })
	n, err := env.Engine.PurgeExpiredTrash(ctx)
	if err != nil || n != 1 {
		t.Fatalf("到期清理：%d %v", n, err)
	}
	items, _, _ = env.Engine.Trash().List(ctx, enginetest.Owner, "", 0, "")
	if len(items) != 0 {
		t.Fatalf("到期后回收站：%+v", items)
	}
	// 审计里有删除与清空
	ents, _, err := env.Audit.List(ctx, audit.Query{Action: "fs.purge"})
	if err != nil || len(ents) < 2 {
		t.Fatalf("审计：%d %v", len(ents), err)
	}
}

func TestStorageConfigSecretsAndEndpoint(t *testing.T) {
	env := enginetest.New(t)
	bucket := enginetest.UniqueBucket()
	info := env.Add(t, "s", "memtest", map[string]any{"bucket": bucket, "secret": "top-secret"})
	if v, ok := info.Config["secret"].(map[string]any); !ok || v["set"] != true {
		t.Fatalf("密钥字段没有隐藏：%#v", info.Config)
	}
	rec, _ := env.Store.StorageByID(ctx, info.ID)
	if rec.Secrets["secret"] != "top-secret" || rec.Config["secret"] != nil {
		t.Fatalf("密钥没有分开保存：%#v %#v", rec.Config, rec.Secrets)
	}
	var raw string
	_ = env.Store.R.QueryRow(`SELECT secrets FROM storages WHERE id = ?`, info.ID).Scan(&raw)
	if strings.Contains(raw, "top-secret") {
		t.Fatal("数据库里是明文密钥")
	}
	// 不认识的配置项
	_, err := env.Engine.Storages().Update(ctx, enginetest.Owner, info.ID, engine.StorageInput{Config: map[string]any{"nope": 1}})
	is(t, err, vfs.ErrInvalidConfig, "未知配置项")
	// 改了 Endpoint 字段必须重新输入密钥
	_, err = env.Engine.Storages().Update(ctx, enginetest.Owner, info.ID, engine.StorageInput{Config: map[string]any{"bucket": "elsewhere"}})
	is(t, err, vfs.ErrInvalidConfig, "改地址不重输密钥")
	_, err = env.Engine.Storages().Update(ctx, enginetest.Owner, info.ID, engine.StorageInput{Config: map[string]any{"bucket": "elsewhere", "secret": map[string]any{"set": true}}})
	is(t, err, vfs.ErrInvalidConfig, "改地址回传占位")
	if _, err := env.Engine.Storages().Update(ctx, enginetest.Owner, info.ID, engine.StorageInput{Config: map[string]any{"bucket": "elsewhere", "secret": "new"}}); err != nil {
		t.Fatalf("改地址并重输密钥：%v", err)
	}
	rec, _ = env.Store.StorageByID(ctx, info.ID)
	if rec.Secrets["secret"] != "new" || rec.Config["bucket"] != "elsewhere" {
		t.Fatalf("更新后：%#v %#v", rec.Config, rec.Secrets)
	}
	// 不改地址时不传密钥表示保持
	if _, err := env.Engine.Storages().Update(ctx, enginetest.Owner, info.ID, engine.StorageInput{Config: map[string]any{"part_size": "8"}}); err != nil {
		t.Fatal(err)
	}
	rec, _ = env.Store.StorageByID(ctx, info.ID)
	if rec.Secrets["secret"] != "new" || rec.Config["part_size"] != float64(8) {
		t.Fatalf("保持密钥：%#v %#v", rec.Config, rec.Secrets)
	}
	// 改名后路径跟着变
	nn := "renamed"
	if _, err := env.Engine.Storages().Update(ctx, enginetest.Owner, info.ID, engine.StorageInput{Name: &nn}); err != nil {
		t.Fatal(err)
	}
	env.Put(t, "/renamed/x.txt", "x")
	if _, err := env.Engine.Stat(ctx, enginetest.Owner, "/s/x.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("旧名字还能访问：%v", err)
	}
	// 审计不含密钥
	ents, _, _ := env.Audit.List(ctx, audit.Query{Action: "storage."})
	for _, e := range ents {
		for _, s := range []string{"top-secret", "\"new\""} {
			if strings.Contains(e.Error+e.Path+e.Path2, s) {
				t.Fatalf("审计里出现密钥：%+v", e)
			}
		}
	}
	if err := env.Engine.Storages().Remove(ctx, enginetest.Owner, info.ID); err != nil {
		t.Fatal(err)
	}
	if got := list(t, env, enginetest.Owner, "/"); len(got) != 0 {
		t.Fatalf("删除后：%v", got)
	}
}

func TestAuthExpiredStatusAndEvents(t *testing.T) {
	env := enginetest.New(t)
	u := env.User(t, "bob", false)
	evs := env.Engine.Events().Subscribe(ctx, u)
	all := env.Engine.Events().Subscribe(ctx, enginetest.Owner)
	info := env.Add(t, "e", "memtest", map[string]any{"bucket": enginetest.UniqueBucket(), "expired": true})
	_, err := env.Engine.List(ctx, enginetest.Owner, "/e", vfs.ListOptions{})
	is(t, err, vfs.ErrAuthExpired, "登录失效")
	got, _ := env.Engine.Storages().Get(ctx, enginetest.Owner, info.ID)
	if got.Status != "auth_expired" {
		t.Fatalf("状态：%s", got.Status)
	}
	rec, _ := env.Store.StorageByID(ctx, info.ID)
	if rec.Status != "auth_expired" {
		t.Fatalf("数据库状态：%s", rec.Status)
	}
	select {
	case ev := <-all:
		if ev.Type != "storage.status" {
			t.Fatalf("事件：%+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("没有收到 storage.status")
	}
	select {
	case ev := <-evs:
		t.Fatalf("普通账号收到了别人的事件：%+v", ev)
	default:
	}
	// 修好配置后恢复
	if _, err := env.Engine.Storages().Update(ctx, enginetest.Owner, info.ID, engine.StorageInput{Config: map[string]any{"expired": false}}); err != nil {
		t.Fatal(err)
	}
	if err := env.Engine.Storages().Test(ctx, enginetest.Owner, info.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = env.Engine.Storages().Get(ctx, enginetest.Owner, info.ID)
	if got.Status != "ok" {
		t.Fatalf("恢复后状态：%s", got.Status)
	}
}

func TestLoginBeforeAddAndRelogin(t *testing.T) {
	env := enginetest.New(t)
	st := env.Engine.Storages()
	bucket := enginetest.UniqueBucket()
	sid, step, err := st.StartLogin(ctx, enginetest.Owner, 0, "memauth", map[string]any{"bucket": bucket})
	if err != nil || step.Kind != "qrcode" || sid == "" {
		t.Fatalf("开始登录：%v %+v", err, step)
	}
	other := env.User(t, "eve", true)
	_, err = st.PollLogin(ctx, other, sid, nil)
	is(t, err, vfs.ErrNotExist, "别人的登录会话")
	step, err = st.PollLogin(ctx, enginetest.Owner, sid, nil)
	if err != nil || step.Status != "scanned" {
		t.Fatalf("轮询：%v %+v", err, step)
	}
	step, err = st.PollLogin(ctx, enginetest.Owner, sid, nil)
	if err != nil || step.Kind != "done" {
		t.Fatalf("完成：%v %+v", err, step)
	}
	name := "qr"
	_, err = st.Add(ctx, other, engine.StorageInput{Name: &name, Driver: "memauth", Config: map[string]any{"bucket": bucket}, AuthSession: sid})
	is(t, err, vfs.ErrNotExist, "别人用授权结果")
	info, err := st.Add(ctx, enginetest.Owner, engine.StorageInput{Name: &name, Driver: "memauth", Config: map[string]any{"bucket": bucket}, AuthSession: sid})
	if err != nil {
		t.Fatalf("凭授权会话添加：%v", err)
	}
	rec, _ := env.Store.StorageByID(ctx, info.ID)
	if rec.Secrets["token"] != "tok-secret-value" || rec.Config["unknown_key"] != nil {
		t.Fatalf("授权结果：%#v %#v", rec.Config, rec.Secrets)
	}
	name2 := "qr2"
	_, err = st.Add(ctx, enginetest.Owner, engine.StorageInput{Name: &name2, Driver: "memauth", Config: map[string]any{"bucket": bucket}, AuthSession: sid})
	is(t, err, vfs.ErrNotExist, "授权结果只能用一次")
	env.Put(t, "/qr/f.txt", "f")

	// 不经授权添加 → 需要重新登录 → 对已保存的存储登录
	name3 := "qr3"
	info3, err := st.Add(ctx, enginetest.Owner, engine.StorageInput{Name: &name3, Driver: "memauth", Config: map[string]any{"bucket": bucket}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = env.Engine.List(ctx, enginetest.Owner, "/qr3", vfs.ListOptions{})
	is(t, err, vfs.ErrAuthExpired, "未登录")
	sid, _, err = st.StartLogin(ctx, enginetest.Owner, info3.ID, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	st.PollLogin(ctx, enginetest.Owner, sid, nil)
	if step, err := st.PollLogin(ctx, enginetest.Owner, sid, nil); err != nil || step.Kind != "done" {
		t.Fatalf("重新登录：%v", err)
	}
	if got := list(t, env, enginetest.Owner, "/qr3"); strings.Join(got, ",") != "f.txt" {
		t.Fatalf("重新登录后列表：%v", got)
	}
	got, _ := st.Get(ctx, enginetest.Owner, info3.ID)
	if got.Status != "ok" {
		t.Fatalf("重新登录后状态：%s", got.Status)
	}
}

func TestFindAndTree(t *testing.T) {
	env := enginetest.New(t)
	env.Add(t, "f", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	for _, p := range []string{"/f/a/report-2026.log", "/f/a/b/report-2025.log", "/f/a/b/c/notes.txt", "/f/big.bin"} {
		env.Put(t, p, strings.Repeat("x", 10))
	}
	env.Put(t, "/f/big.bin", strings.Repeat("x", 1000))
	res, err := env.Engine.Find(ctx, enginetest.Owner, engine.FindQuery{Path: "/f", Name: "*.LOG"})
	if err != nil || strings.Join(names(res.Items), ",") != "report-2025.log,report-2026.log" {
		t.Fatalf("通配：%v %v", names(res.Items), err)
	}
	res, _ = env.Engine.Find(ctx, enginetest.Owner, engine.FindQuery{Path: "/", Regex: `2026`})
	if strings.Join(names(res.Items), ",") != "report-2026.log" {
		t.Fatalf("正则：%v", names(res.Items))
	}
	res, _ = env.Engine.Find(ctx, enginetest.Owner, engine.FindQuery{Path: "/f", MinSize: 500})
	if strings.Join(names(res.Items), ",") != "big.bin" {
		t.Fatalf("大小：%v", names(res.Items))
	}
	res, _ = env.Engine.Find(ctx, enginetest.Owner, engine.FindQuery{Path: "/f", Type: "dir"})
	if strings.Join(names(res.Items), ",") != "a,b,c" {
		t.Fatalf("目录：%v", names(res.Items))
	}
	// 分页
	res, _ = env.Engine.Find(ctx, enginetest.Owner, engine.FindQuery{Path: "/f", Type: "file", Limit: 2})
	if len(res.Items) != 2 || res.NextCursor == "" {
		t.Fatalf("第一页：%v %q", names(res.Items), res.NextCursor)
	}
	res2, _ := env.Engine.Find(ctx, enginetest.Owner, engine.FindQuery{Path: "/f", Type: "file", Limit: 2, Cursor: res.NextCursor})
	if len(res2.Items) != 2 || res2.NextCursor != "" {
		t.Fatalf("第二页：%v %q", names(res2.Items), res2.NextCursor)
	}
	tree, err := env.Engine.Tree(ctx, enginetest.Owner, "/f", 2, 0)
	if err != nil || strings.Join(names(tree), ",") != "a,b,big.bin,report-2026.log" {
		t.Fatalf("tree 深度 2：%v %v", names(tree), err)
	}
	// 权限过滤
	u := env.User(t, "carol", false)
	env.Grant(t, u.UserID, "f", "/a/b", "read")
	res, _ = env.Engine.Find(ctx, u, engine.FindQuery{Path: "/", Name: "*"})
	if strings.Join(names(res.Items), ",") != "a,b,c,f,notes.txt,report-2025.log" {
		t.Fatalf("有限授权的查找：%v", names(res.Items))
	}
}

func TestLocalDriverEndToEnd(t *testing.T) {
	env := enginetest.New(t)
	root := t.TempDir()
	env.Add(t, "disk", "local", map[string]any{"root": root})
	env.Put(t, "/disk/docs/readme.md", "# hi")
	if b, err := os.ReadFile(filepath.Join(root, "docs", "readme.md")); err != nil || string(b) != "# hi" {
		t.Fatalf("本机文件：%q %v", b, err)
	}
	if err := env.Engine.Delete(ctx, enginetest.Owner, "/disk/docs", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs")); !os.IsNotExist(err) {
		t.Fatalf("删除后本机目录还在：%v", err)
	}
	items, _, _ := env.Engine.Trash().List(ctx, enginetest.Owner, "disk", 0, "")
	if len(items) != 1 {
		t.Fatalf("回收站：%+v", items)
	}
	if _, err := env.Engine.Trash().Restore(ctx, enginetest.Owner, items[0].ID, ""); err != nil {
		t.Fatal(err)
	}
	if env.Get(t, "/disk/docs/readme.md") != "# hi" {
		t.Fatal("恢复后内容不对")
	}
	if got := list(t, env, enginetest.Owner, "/disk"); strings.Join(got, ",") != "docs" {
		t.Fatalf("本机存储列表：%v", got)
	}
	q, err := env.Engine.Quota(ctx, enginetest.Owner, "/disk")
	if err != nil || q.Total <= 0 {
		t.Fatalf("容量：%+v %v", q, err)
	}
	// 跨两个本机目录的移动在同一驱动不同实例之间，需要任务
	_, _, err = env.Engine.Move(ctx, enginetest.Owner, "/disk/docs", "/nowhere/docs", "")
	is(t, err, vfs.ErrNotExist, "目标存储不存在")
}

func TestAuditIDsAndRecords(t *testing.T) {
	env := enginetest.New(t)
	env.Add(t, "s", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	u := &engine.Principal{LocalOwner: true, Username: "ai", Source: engine.SourceMCP, TokenID: 5, IP: "10.0.0.1",
		Token: &engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermDelete}}}}
	c, ids := engine.WithAuditIDs(ctx)
	if _, err := env.Engine.Write(c, u, "/s/a.txt", strings.NewReader("abc"), engine.WriteOptions{Size: 3}); err != nil {
		t.Fatal(err)
	}
	if len(ids.IDs()) != 1 {
		t.Fatalf("审计 ID：%v", ids.IDs())
	}
	e, err := env.Audit.Get(ctx, ids.IDs()[0])
	if err != nil || e.Action != "fs.write" || e.Source != "mcp" || e.TokenID != 5 || e.Size != 3 || e.Path != "/s/a.txt" || !e.OK {
		t.Fatalf("审计记录：%+v %v", e, err)
	}
	// 失败也记
	c, ids = engine.WithAuditIDs(ctx)
	_, _ = env.Engine.Write(c, u, "/s/a.txt", strings.NewReader("x"), engine.WriteOptions{Size: 1})
	e, _ = env.Audit.Get(ctx, ids.IDs()[0])
	if e.OK || e.Error == "" {
		t.Fatalf("失败审计：%+v", e)
	}
}

var _ = store.ErrNotFound

func TestDeleteInfo(t *testing.T) {
	env := enginetest.New(t)
	env.Add(t, "emu", "memplain", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "nat", "memtrash", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Put(t, "/emu/a.txt", "a")
	env.Put(t, "/nat/a.txt", "a")
	env.Put(t, "/nat/nodir/b.txt", "b")
	get := func(p *engine.Principal, paths ...string) engine.DeleteInfo {
		t.Helper()
		info, err := env.Engine.DeleteInfo(ctx, p, paths)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	if i := get(enginetest.Owner, "/emu/a.txt"); i.Mode != engine.TrashEmulated || i.Days != 30 || !i.CanPurge {
		t.Fatalf("模拟回收站：%+v", i)
	}
	if i := get(enginetest.Owner, "/nat/a.txt"); i.Mode != engine.TrashNative {
		t.Fatalf("自带回收站：%+v", i)
	}
	if i := get(enginetest.Owner, "/nat/nodir/b.txt"); i.Mode != engine.TrashEmulated {
		t.Fatalf("驱动声明不能进自带回收站：%+v", i)
	}
	if i := get(enginetest.Owner, "/nat/a.txt", "/emu/a.txt"); i.Mode != engine.TrashMixed || len(i.Items) != 2 || i.Items[1].Mode != engine.TrashEmulated {
		t.Fatalf("混合：%+v", i)
	}
	tok := &engine.Principal{LocalOwner: true, Source: engine.SourceMCP, TokenID: 1,
		Token: &engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermDelete}}}}
	if i := get(tok, "/emu/a.txt"); i.CanPurge {
		t.Fatalf("令牌没有 purge 却能彻底删除：%+v", i)
	}
	if err := env.Store.SetSetting(ctx, engine.SettingTrashDays, 0); err != nil {
		t.Fatal(err)
	}
	if i := get(enginetest.Owner, "/nat/a.txt"); i.Mode != engine.TrashOff || i.Days != 0 {
		t.Fatalf("回收站关闭：%+v", i)
	}
	if _, err := env.Engine.DeleteInfo(ctx, enginetest.Owner, nil); err == nil {
		t.Fatal("空列表应报错")
	}
	// 只读说明，不删除
	if env.Get(t, "/emu/a.txt") != "a" {
		t.Fatal("DeleteInfo 删除了文件")
	}
}
