package tokens

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

func g(p string, perm engine.Perm) engine.PathGrant { return engine.PathGrant{Path: p, Perm: perm} }

func TestPermAt(t *testing.T) {
	grants := []engine.PathGrant{g("/oss-prod/releases", engine.PermWrite), g("/oss-prod", engine.PermRead), g("/baidu/备份", engine.PermDelete)}
	cases := map[string]engine.Perm{
		"/oss-prod":                  engine.PermRead,
		"/OSS-PROD/releases/app.zip": engine.PermWrite, // 存储名不区分大小写
		"/oss-prod/releases":         engine.PermWrite,
		"/oss-prod/releases-old/x":   engine.PermRead, // 前缀不等于路径祖先
		"/oss-prod/Releases/app.zip": engine.PermRead, // 存储内路径区分大小写，不多授权
		"/baidu/备份/日志/a.log":         engine.PermDelete,
		"/baidu":                     engine.PermNone,
		"/":                          engine.PermNone,
		"/oss-prod2/releases":        engine.PermNone,
		"/baidu/备份2":                 engine.PermNone,
	}
	for p, want := range cases {
		if got := PermAt(grants, p); got != want {
			t.Errorf("PermAt(%s) = %s，期望 %s", p, got, want)
		}
	}
	if PermAt([]engine.PathGrant{g("/", engine.PermRead)}, "/any/thing") != engine.PermRead {
		t.Error("根授权应覆盖全部")
	}
	if !CanTraverse(grants, "/") || !CanTraverse(grants, "/baidu") || CanTraverse(grants, "/other") || CanTraverse(grants, "/baidu/其他") {
		t.Error("CanTraverse 不对")
	}
}

func TestEffective(t *testing.T) {
	human := &engine.Principal{UserID: 2, Source: engine.SourceWeb}
	if Effective(human, engine.PermDelete, "/a") != engine.PermDelete {
		t.Error("人直接操作取账号权限")
	}
	sc := &engine.TokenScope{Storages: []engine.PathGrant{g("/a", engine.PermManage), g("/b", engine.PermRead)}}
	ai := &engine.Principal{UserID: 2, Token: sc, Source: engine.SourceMCP}
	if Effective(ai, engine.PermWrite, "/a/x") != engine.PermWrite {
		t.Error("令牌授权更大时取账号权限")
	}
	if Effective(ai, engine.PermManage, "/b/x") != engine.PermRead {
		t.Error("账号授权更大时取令牌权限")
	}
	if Effective(ai, engine.PermManage, "/c") != engine.PermNone {
		t.Error("令牌没授权的路径应无权限")
	}
	if !Allows(ai, engine.PermManage, "/b", engine.PermRead) || Allows(ai, engine.PermManage, "/b", engine.PermWrite) {
		t.Error("Allows 不对")
	}
	if CanManage(ai, true) || !CanManage(human, true) || CanManage(human, false) {
		t.Error("manage 判断不对")
	}
	sc.Manage = true
	if !CanManage(ai, true) {
		t.Error("令牌授予 manage 后应可管理")
	}
	if CanPurge(ai, engine.PermManage, "/a/x") || !CanPurge(human, engine.PermDelete, "/a") || CanPurge(human, engine.PermWrite, "/a") {
		t.Error("purge 判断不对")
	}
	sc.Purge = true
	if !CanPurge(ai, engine.PermManage, "/a/x") {
		t.Error("令牌授予 purge 后应可永久删除")
	}
	owner := &engine.Principal{LocalOwner: true}
	if AccountPerm(owner, 0, nil, "/x") != engine.PermManage || AccountPerm(human, 2, nil, "/x") != engine.PermManage ||
		AccountPerm(human, 3, []engine.PathGrant{g("/x", engine.PermRead)}, "/x/y") != engine.PermRead {
		t.Error("AccountPerm 不对")
	}
	names := map[int64]string{1: "oss", 2: "百度"}
	pg := GrantsFromStore([]store.Grant{{StorageID: 1, Path: "/", Perm: "write"}, {StorageID: 2, Path: "/备份", Perm: "read"}, {StorageID: 3, Path: "/", Perm: "read"}, {StorageID: 1, Path: "/x", Perm: "bogus"}}, names)
	if len(pg) != 2 || pg[0].Path != "/oss" || pg[1].Path != "/百度/备份" {
		t.Errorf("%+v", pg)
	}
}

func TestNormalizeScope(t *testing.T) {
	home := t.TempDir()
	sc := engine.TokenScope{Storages: []engine.PathGrant{g("oss/a/", engine.PermRead), g("/OSS/a", engine.PermWrite), g("/b", engine.PermDelete)},
		HostPaths: []engine.PathGrant{g(home+"/logs/", engine.PermRead)}}
	if err := NormalizeScope(&sc); err != nil {
		t.Fatal(err)
	}
	if len(sc.Storages) != 2 || sc.Storages[0].Path != "/oss/a" || sc.Storages[0].Perm != engine.PermWrite {
		t.Fatalf("%+v", sc.Storages)
	}
	if sc.HostPaths[0].Path != filepath.Join(home, "logs") {
		t.Fatalf("%+v", sc.HostPaths)
	}
	bad := []engine.TokenScope{
		{Storages: []engine.PathGrant{g("/a/../b", engine.PermRead)}},
		{Storages: []engine.PathGrant{g("/a", engine.PermNone)}},
		{HostPaths: []engine.PathGrant{g("relative/path", engine.PermRead)}},
		{HostPaths: []engine.PathGrant{g(home, engine.PermDelete)}},
	}
	for i := range bad {
		if err := NormalizeScope(&bad[i]); err == nil {
			t.Errorf("用例 %d 应报错", i)
		}
	}
}

func TestHostPerm(t *testing.T) {
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	allowed := filepath.Join(root, "allowed")
	secret := filepath.Join(root, "secret")
	_ = os.MkdirAll(allowed, 0o700)
	_ = os.MkdirAll(secret, 0o700)
	sc := &engine.TokenScope{HostPaths: []engine.PathGrant{g(allowed, engine.PermWrite)}}
	if HostPerm(sc, filepath.Join(allowed, "a.log")) != engine.PermWrite || HostPerm(sc, secret) != engine.PermNone ||
		HostPerm(sc, allowed+"-sibling") != engine.PermNone || HostPerm(nil, allowed) != engine.PermNone {
		t.Error("本机路径权限不对")
	}
	if runtime.GOOS != "windows" {
		// 授权目录里的符号链接指向授权目录外：解析后不在授权范围
		link := filepath.Join(allowed, "escape")
		if err := os.Symlink(secret, link); err != nil {
			t.Fatal(err)
		}
		real, err := ResolveHostPath(filepath.Join(link, "new-file.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if real != filepath.Join(secret, "new-file.txt") || HostPerm(sc, real) != engine.PermNone {
			t.Errorf("符号链接逃逸没有被识别：%s", real)
		}
	}
	d := DefaultLocalAIScope(root)
	if PermAt(d.Storages, "/x/y") != engine.PermDelete || d.Manage || d.Purge || HostPerm(&d, filepath.Join(root, "f")) != engine.PermWrite {
		t.Errorf("本机默认 AI 权限不对：%+v", d)
	}
}

func newService(t *testing.T) (*Service, *store.Store, *time.Time) {
	t.Helper()
	box, _ := crypt.New(bytes.Repeat([]byte{4}, crypt.KeySize))
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "t.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Unix(1_800_000_000, 0)
	st.SetClock(func() time.Time { return now })
	s := New(st)
	s.SetClock(func() time.Time { return now })
	return s, st, &now
}

func TestCreateLookupRevoke(t *testing.T) {
	s, st, now := newService(t)
	ctx := context.Background()
	u := &store.User{Username: "alice", PasswordHash: "x", PasswordChangedAt: now.Add(-time.Hour)}
	_ = st.CreateUser(ctx, u)
	plain, tok, err := s.Create(ctx, u.ID, CreateInput{Name: "CI 发布", Scope: engine.TokenScope{Storages: []engine.PathGrant{g("/oss-prod/releases", engine.PermWrite)}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain, Prefix) || len(plain) != len(Prefix)+43 || tok.Expires.Sub(*now) != DefaultTTL {
		t.Fatalf("%s %v", plain, tok.Expires)
	}
	var raw string
	_ = st.R.QueryRow(`SELECT token_hash FROM mcp_tokens WHERE id = ?`, tok.ID).Scan(&raw)
	if strings.Contains(raw, plain) || raw == "" {
		t.Fatal("库里只能存哈希")
	}
	got, err := s.Lookup(ctx, plain, "1.2.3.4")
	if err != nil || got.ID != tok.ID || PermAt(got.Scope.Storages, "/oss-prod/releases/a") != engine.PermWrite {
		t.Fatalf("%+v %v", got, err)
	}
	p := got.Principal("alice", false, false, "1.2.3.4")
	if !p.IsAI() || p.Token == nil || p.TokenID != tok.ID {
		t.Fatal("MCP 身份构造不对")
	}
	if _, err := s.Lookup(ctx, plain+"x", "1.2.3.4"); err == nil {
		t.Fatal("错误令牌应拒绝")
	}
	if _, err := s.Lookup(ctx, "lmdv_"+plain[4:], "1.2.3.4"); err == nil {
		t.Fatal("设备令牌不能当 MCP 令牌用")
	}
	// 过期
	*now = now.Add(DefaultTTL + time.Second)
	if _, err := s.Lookup(ctx, plain, "1.2.3.4"); apierr.From(err).Code != apierr.CodeUnauthorized {
		t.Fatal("过期令牌应拒绝")
	}
	// 永不过期 + 吊销
	plain2, tok2, _ := s.Create(ctx, u.ID, CreateInput{Name: "永久", NeverExpire: true, Scope: engine.TokenScope{}})
	if !tok2.Expires.IsZero() {
		t.Fatal("应永不过期")
	}
	if _, err := s.Lookup(ctx, plain2, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Revoke(ctx, u.ID+1, tok2.ID); err == nil {
		t.Fatal("不能吊销别人的令牌")
	}
	if err := s.Revoke(ctx, u.ID, tok2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(ctx, plain2, ""); err == nil {
		t.Fatal("吊销后应拒绝")
	}
	// 账号停用后令牌失效
	plain3, _, _ := s.Create(ctx, u.ID, CreateInput{Name: "x", Scope: engine.TokenScope{}})
	tr := true
	_ = st.UpdateUser(ctx, u.ID, store.UserPatch{Disabled: &tr})
	if _, err := s.Lookup(ctx, plain3, ""); err == nil {
		t.Fatal("账号停用后令牌应失效")
	}
	// 输入校验
	if _, _, err := s.Create(ctx, u.ID, CreateInput{Name: " "}); err == nil {
		t.Fatal("名称不能为空")
	}
	past := now.Add(-time.Hour)
	if _, _, err := s.Create(ctx, u.ID, CreateInput{Name: "x", ExpiresAt: &past}); err == nil {
		t.Fatal("过期时间不能在过去")
	}
}

func TestLocalOwnerTokenAndOAuthGrant(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	plain, tok, err := s.Create(ctx, 0, CreateInput{Name: "本机", Scope: engine.TokenScope{Storages: []engine.PathGrant{g("/", engine.PermRead)}}})
	if err != nil || tok.UserID != 0 {
		t.Fatal(err)
	}
	if _, err := s.Lookup(ctx, plain, ""); err != nil {
		t.Fatal(err)
	}
	ls, _ := s.List(ctx, 0, false)
	if len(ls) != 1 {
		t.Fatalf("%d", len(ls))
	}
	gr, err := s.CreateOAuthGrant(ctx, 0, "client-1", CreateInput{Name: "Claude", Scope: engine.TokenScope{Manage: true}})
	if err != nil || gr.Kind != KindOAuth || gr.TokenHash != "" {
		t.Fatal(err)
	}
	got, err := s.Grant(ctx, gr.ID, "")
	if err != nil || !got.Scope.Manage {
		t.Fatal(err)
	}
	newScope := engine.TokenScope{Storages: []engine.PathGrant{g("/x", engine.PermRead)}}
	if err := s.UpdateScope(ctx, 0, gr.ID, nil, nil, &newScope); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Grant(ctx, gr.ID, "")
	if got.Scope.Manage || len(got.Scope.Storages) != 1 {
		t.Fatalf("%+v", got.Scope)
	}
}

func TestRateLimit(t *testing.T) {
	s, _, _ := newService(t)
	for i := 0; i < RatePerMinute; i++ {
		if err := s.Allow(7); err != nil {
			t.Fatalf("第 %d 次不应限速", i+1)
		}
	}
	if err := s.Allow(7); apierr.From(err).Code != apierr.CodeRateLimited {
		t.Fatal("超过每分钟 300 次应限速")
	}
	if err := s.Allow(8); err != nil {
		t.Fatal("其他令牌不受影响")
	}
}
