package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	box, err := crypt.New(bytes.Repeat([]byte{3}, crypt.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "lemuni-drive.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestMigrateFromScratchAndReopen(t *testing.T) {
	ctx := context.Background()
	box, _ := crypt.New(bytes.Repeat([]byte{3}, crypt.KeySize))
	p := filepath.Join(t.TempDir(), "db", "lemuni-drive.db")
	s, err := Open(ctx, p, box)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.Version(ctx)
	if err != nil || v != LatestVersion() || v < 1 {
		t.Fatalf("版本 %d，期望 %d：%v", v, LatestVersion(), err)
	}
	for _, tbl := range []string{"users", "sessions", "device_tokens", "mcp_tokens", "oauth_clients", "oauth_codes", "oauth_tokens",
		"storages", "grants", "remotes", "mounts", "jobs", "job_runs", "tasks", "uploads", "trash", "audit", "settings", "auth_sessions_pending"} {
		var n int
		if err := s.R.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, tbl).Scan(&n); err != nil || n != 1 {
			t.Errorf("缺少表 %s", tbl)
		}
	}
	var mode string
	_ = s.W.QueryRow(`PRAGMA journal_mode`).Scan(&mode)
	var fk int
	_ = s.W.QueryRow(`PRAGMA foreign_keys`).Scan(&fk)
	if mode != "wal" || fk != 1 {
		t.Fatalf("journal_mode=%s foreign_keys=%d", mode, fk)
	}
	s.Close()
	// 重新打开不重复执行迁移
	s, err = Open(ctx, p, box)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n int
	_ = s.R.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&n)
	if n != len(mustMigrations(t)) {
		t.Fatalf("迁移记录 %d 条", n)
	}
	// 数据库版本比程序新时拒绝打开
	if _, err := s.Exec(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (9999, 'future', 0)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(ctx, p, box); err == nil || !strings.Contains(err.Error(), "升级") {
		t.Fatalf("更新的数据库应拒绝：%v", err)
	}
}

func mustMigrations(t *testing.T) []migration {
	ms, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

func TestUsersEncryptedTOTP(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	u := &User{Username: " Alice ", PasswordHash: "$argon2id$x", CanAddStorage: true}
	if err := s.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 || u.Username != "alice" {
		t.Fatalf("%+v", u)
	}
	if err := s.CreateUser(ctx, &User{Username: "ALICE", PasswordHash: "x"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("用户名应不区分大小写唯一：%v", err)
	}
	if err := s.SetUserTOTPPending(ctx, u.ID, "PENDINGSECRET"); err != nil {
		t.Fatal(err)
	}
	if err := s.ActivateUserTOTP(ctx, u.ID, "JBSWY3DPEHPK3PXP", 100, []string{"h1", "h2"}); err != nil {
		t.Fatal(err)
	}
	var raw string
	_ = s.R.QueryRow(`SELECT totp_secret FROM users WHERE id = ?`, u.ID).Scan(&raw)
	if !crypt.IsSealed(raw) || strings.Contains(raw, "JBSWY3DPEHPK3PXP") {
		t.Fatalf("两步验证密钥应加密存储：%s", raw)
	}
	got, err := s.UserByName(ctx, "ALICE")
	if err != nil || got.TOTPSecret != "JBSWY3DPEHPK3PXP" || !got.TOTPEnabled || got.TOTPPending != "" || got.TOTPLastStep != 100 || got.RecoveryLeft() != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	// 密文搬到别的账号上解不开
	u2 := &User{Username: "bob", PasswordHash: "x"}
	_ = s.CreateUser(ctx, u2)
	_, _ = s.Exec(ctx, `UPDATE users SET totp_secret = ? WHERE id = ?`, raw, u2.ID)
	if _, err := s.UserByID(ctx, u2.ID); !errors.Is(err, crypt.ErrDecrypt) {
		t.Fatalf("搬移的密文应解密失败：%v", err)
	}
	_, _ = s.Exec(ctx, `UPDATE users SET totp_secret = '' WHERE id = ?`, u2.ID)

	ok, _ := s.AdvanceTOTPStep(ctx, u.ID, 100)
	if ok {
		t.Fatal("相同时间步应拒绝（重放）")
	}
	ok, _ = s.AdvanceTOTPStep(ctx, u.ID, 101)
	if !ok {
		t.Fatal("更新的时间步应接受")
	}
	ok, _ = s.ConsumeRecoveryHash(ctx, u.ID, "h1")
	ok2, _ := s.ConsumeRecoveryHash(ctx, u.ID, "h1")
	if !ok || ok2 {
		t.Fatal("恢复码只能用一次")
	}
	tr := true
	if err := s.UpdateUser(ctx, u.ID, UserPatch{Disabled: &tr}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.UserByID(ctx, u.ID); !got.Disabled {
		t.Fatal("停用没有生效")
	}
	if n, _ := s.CountUsers(ctx); n != 2 {
		t.Fatalf("账号数 %d", n)
	}
	if has, _ := s.HasAdmin(ctx); has {
		t.Fatal("还没有管理员")
	}
}

func TestStoragesSecretsAndNamespace(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	st := &Storage{Name: "OSS-Prod", Driver: "oss", Config: map[string]any{"bucket": "b", "endpoint": "oss-cn-hangzhou.aliyuncs.com"},
		Secrets: map[string]string{"access_key_secret": "SK-123"}}
	if err := s.CreateStorage(ctx, st); err != nil {
		t.Fatal(err)
	}
	var raw string
	_ = s.R.QueryRow(`SELECT secrets FROM storages WHERE id = ?`, st.ID).Scan(&raw)
	if strings.Contains(raw, "SK-123") {
		t.Fatal("密钥字段明文落盘了")
	}
	got, err := s.StorageByName(ctx, "oss-prod")
	if err != nil || got.Secrets["access_key_secret"] != "SK-123" || got.Config["bucket"] != "b" || got.Status != "ok" {
		t.Fatalf("%+v %v", got, err)
	}
	if err := s.CreateStorage(ctx, &Storage{Name: "oss-PROD", Driver: "s3"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("名字应不区分大小写唯一：%v", err)
	}
	// 与远程服务器同一命名空间
	if err := s.CreateRemote(ctx, &Remote{Name: "oss-prod", URL: "https://x"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("远程服务器不能与本机存储重名：%v", err)
	}
	r := &Remote{Name: "home", URL: "https://home.example.com", Username: "me", DeviceToken: "lmdv_secret"}
	if err := s.CreateRemote(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateStorage(ctx, &Storage{Name: "HOME", Driver: "s3"}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("本机存储不能与远程服务器重名：%v", err)
	}
	// 远程服务器下的存储名字只在该服务器内唯一
	if err := s.CreateStorage(ctx, &Storage{Name: "oss-prod", Driver: "lemuni", RemoteID: r.ID}); err != nil {
		t.Fatalf("远程服务器下可以有同名存储：%v", err)
	}
	gr, _ := s.RemoteByName(ctx, "HOME")
	if gr.DeviceToken != "lmdv_secret" {
		t.Fatal("设备令牌解密不对")
	}
	if taken, _ := s.NameTaken(ctx, "Home"); !taken {
		t.Fatal("NameTaken 应识别远程服务器名")
	}
	// 合并刷新后的令牌
	if err := s.MergeStorageConfig(ctx, st.ID, map[string]any{"access_key_secret": "SK-456", "region": "cn"}, map[string]bool{"access_key_secret": true}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.StorageByID(ctx, st.ID)
	if got.Secrets["access_key_secret"] != "SK-456" || got.Config["region"] != "cn" {
		t.Fatalf("%+v", got)
	}
	zero := int64(0)
	local, _ := s.ListStorages(ctx, StorageFilter{RemoteID: &zero})
	if len(local) != 1 {
		t.Fatalf("本机存储 %d 个", len(local))
	}
	// 删除远程服务器级联删除其存储
	if err := s.DeleteRemote(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	all, _ := s.ListStorages(ctx, StorageFilter{})
	if len(all) != 1 {
		t.Fatalf("级联删除后应剩 1 个，得到 %d", len(all))
	}
}

func TestGrantsAndUserDeletion(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	u := &User{Username: "carol", PasswordHash: "x"}
	_ = s.CreateUser(ctx, u)
	st := &Storage{Name: "s1", Driver: "s3", OwnerID: u.ID}
	if err := s.CreateStorage(ctx, st); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceGrants(ctx, u.ID, []Grant{{StorageID: st.ID, Path: "/a", Perm: "write"}, {StorageID: st.ID, Perm: "read"}}); err != nil {
		t.Fatal(err)
	}
	gs, _ := s.ListGrants(ctx, u.ID)
	if len(gs) != 2 || gs[0].Path != "/" {
		t.Fatalf("%+v", gs)
	}
	if err := s.DeleteUser(ctx, u.ID); !errors.Is(err, ErrInUse) {
		t.Fatalf("名下有存储的账号不能直接删除：%v", err)
	}
	_ = s.DeleteStorage(ctx, st.ID)
	if gs, _ := s.ListGrants(ctx, u.ID); len(gs) != 0 {
		t.Fatal("删除存储应级联删除授权")
	}
	if err := s.DeleteUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UserByID(ctx, u.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("账号应已删除")
	}
}

func TestSessionsDevicesTokens(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	u := &User{Username: "dave", PasswordHash: "x"}
	_ = s.CreateUser(ctx, u)
	now := time.Now()
	_ = s.CreateSession(ctx, &Session{ID: strings.Repeat("a", 64), UserID: u.ID, CSRF: "c", Stage: "done", Created: now, LastSeen: now, Expires: now.Add(time.Hour)})
	_ = s.CreateSession(ctx, &Session{ID: strings.Repeat("b", 64), UserID: u.ID, CSRF: "c", Stage: "done", Created: now, LastSeen: now, Expires: now.Add(time.Hour)})
	if err := s.DeleteUserSessions(ctx, u.ID, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	ss, _ := s.ListSessions(ctx, u.ID)
	if len(ss) != 1 || ss[0].ID[0] != 'a' {
		t.Fatalf("%+v", ss)
	}
	d := &DeviceToken{UserID: u.ID, TokenHash: "h", Created: now, LastUsed: now}
	_ = s.CreateDeviceToken(ctx, d)
	if err := s.RevokeDeviceToken(ctx, u.ID+1, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("不能吊销别人的设备令牌")
	}
	_ = s.RevokeUserDeviceTokens(ctx, u.ID, 0)
	if got, _ := s.DeviceTokenByHash(ctx, "h"); got.Revoked.IsZero() {
		t.Fatal("应已吊销")
	}

	tok := &MCPToken{UserID: u.ID, Name: "ci", TokenHash: "th", Scope: `{"manage":true}`}
	_ = s.CreateMCPToken(ctx, tok)
	grant := &MCPToken{UserID: u.ID, Kind: "oauth", Name: "claude", ClientID: "c1"}
	_ = s.CreateMCPToken(ctx, grant)
	_ = s.CreateOAuthToken(ctx, &OAuthToken{ID: "at", Kind: "access", ClientID: "c1", UserID: u.ID, GrantID: grant.ID, Family: "f", Expires: now.Add(time.Hour)})
	if err := s.RevokeUserMCPTokens(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if ts, _ := s.ListMCPTokens(ctx, u.ID, false); len(ts) != 0 {
		t.Fatal("令牌应全部吊销")
	}
	if ot, _ := s.OAuthTokenByID(ctx, "at"); ot.Revoked.IsZero() {
		t.Fatal("OAuth 令牌应随授权一起吊销")
	}
	// 本机所有者的令牌（user_id 为 NULL）
	own := &MCPToken{Name: "local", TokenHash: "own"}
	_ = s.CreateMCPToken(ctx, own)
	ts, _ := s.ListMCPTokens(ctx, 0, false)
	if len(ts) != 1 || ts[0].UserID != 0 {
		t.Fatalf("%+v", ts)
	}
	if err := s.RevokeMCPToken(ctx, u.ID, own.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("普通账号不能吊销本机所有者的令牌")
	}
	if err := s.RevokeMCPToken(ctx, 0, own.ID); err != nil {
		t.Fatal(err)
	}
	// 授权码只能用一次
	_ = s.CreateOAuthCode(ctx, &OAuthCode{ID: "code", ClientID: "c1", UserID: u.ID, Expires: now.Add(time.Minute)})
	if _, err := s.TakeOAuthCode(ctx, "code"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeOAuthCode(ctx, "code"); !errors.Is(err, ErrNotFound) {
		t.Fatal("授权码第二次使用应失败")
	}
}

func TestTasksJobsTrashUploadsSettings(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	j := &Job{Name: "日志备份", Kind: "upload", Spec: json.RawMessage(`{"src":"/var/log"}`), Schedule: "0 2 * * *", Enabled: true}
	if err := s.CreateJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"01A", "01B", "01C"} {
		if err := s.CreateTask(ctx, &Task{ID: id, Kind: "upload", JobID: j.ID, Spec: json.RawMessage(`{"kind":"upload"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	tk, _ := s.TaskByID(ctx, "01B")
	tk.State, tk.BytesDone, tk.Failures, tk.Checkpoint = "running", 42, []Failure{{Path: "/x", Error: "e"}}, json.RawMessage(`{"parts":[1,2]}`)
	if err := s.SaveTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	ts, _ := s.ListTasks(ctx, TaskFilter{UserID: &zero, States: []string{"queued"}, Limit: 10})
	if len(ts) != 2 || ts[0].ID != "01C" {
		t.Fatalf("%+v", ts)
	}
	page, _ := s.ListTasks(ctx, TaskFilter{Before: "01C", Limit: 1})
	if len(page) != 1 || page[0].ID != "01B" || page[0].BytesDone != 42 || string(page[0].Checkpoint) != `{"parts":[1,2]}` || len(page[0].Failures) != 1 {
		t.Fatalf("%+v", page)
	}
	if n, _ := s.CountActiveTasks(ctx, 0); n != 3 {
		t.Fatalf("进行中 %d", n)
	}
	run := &JobRun{JobID: j.ID, Trigger: "manual"}
	_ = s.CreateJobRun(ctx, run)
	run.State, run.Files = "done", 5
	_ = s.FinishJobRun(ctx, run)
	runs, _ := s.ListJobRuns(ctx, j.ID, 0, 10)
	if len(runs) != 1 || runs[0].Files != 5 || runs[0].Trigger != "manual" {
		t.Fatalf("%+v", runs)
	}
	if err := s.DeleteJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if tk, _ := s.TaskByID(ctx, "01A"); tk.JobID != 0 {
		t.Fatal("删除定时任务后任务的 job_id 应置空")
	}

	st := &Storage{Name: "s", Driver: "s3"}
	_ = s.CreateStorage(ctx, st)
	_ = s.CreateTrash(ctx, &TrashItem{ID: "T1", StorageID: st.ID, Path: "/a.txt", Method: "move", Ref: "/.lemuni-trash/T1/a.txt", Expires: time.Now().Add(-time.Minute)})
	exp, _ := s.ExpiredTrash(ctx, time.Now(), 10)
	if len(exp) != 1 {
		t.Fatal("应有一条到期的回收站记录")
	}
	items, _ := s.ListTrash(ctx, []int64{st.ID}, "", 10)
	if len(items) != 1 || items[0].Ref == "" {
		t.Fatalf("%+v", items)
	}

	up := &Upload{ID: "U1", Path: "/s/big.bin", Size: 100, Expires: time.Now().Add(time.Hour)}
	_ = s.CreateUpload(ctx, up)
	_ = s.SaveUploadProgress(ctx, "U1", 50, json.RawMessage(`{"n":1}`), time.Now().Add(time.Hour))
	gu, _ := s.UploadByID(ctx, "U1")
	if gu.Received != 50 || gu.Conflict != "error" {
		t.Fatalf("%+v", gu)
	}

	if err := s.SetSetting(ctx, "server.enabled", true); err != nil {
		t.Fatal(err)
	}
	var on bool
	if err := s.GetSetting(ctx, "server.enabled", &on); err != nil || !on {
		t.Fatal("设置读写不对")
	}
	if err := s.GetSetting(ctx, "nope", &on); !errors.Is(err, ErrNotFound) {
		t.Fatal("不存在的设置应返回 ErrNotFound")
	}
	m, _ := s.ListSettings(ctx, "server.")
	if len(m) != 1 {
		t.Fatalf("%v", m)
	}

	m1 := &Mount{Source: "/s", Mountpoint: "/mnt/a"}
	if err := s.CreateMount(ctx, m1); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateMount(ctx, &Mount{Source: "/s", Mountpoint: "/mnt/a"}); !errors.Is(err, ErrDuplicate) {
		t.Fatal("挂载点不能重复")
	}
}

func TestPendingAuthEncryptedAndExpires(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	p := &PendingAuth{ID: "P1", Driver: "baidu", Data: `{"cookie":"BDUSS=xyz"}`, Expires: time.Now().Add(time.Minute)}
	if err := s.SavePendingAuth(ctx, p); err != nil {
		t.Fatal(err)
	}
	var raw string
	_ = s.R.QueryRow(`SELECT data FROM auth_sessions_pending WHERE id = 'P1'`).Scan(&raw)
	if strings.Contains(raw, "BDUSS") {
		t.Fatal("交互授权数据应加密")
	}
	got, err := s.PendingAuthByID(ctx, "P1")
	if err != nil || got.Data != p.Data {
		t.Fatalf("%v %v", got, err)
	}
	s.SetClock(func() time.Time { return time.Now().Add(2 * time.Minute) })
	if _, err := s.PendingAuthByID(ctx, "P1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("过期后应视为不存在")
	}
}

func TestSnapshotKeepsThree(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "snapshots")
	base := time.Now()
	for i := 0; i < 5; i++ {
		at := base.Add(time.Duration(i) * time.Hour)
		s.SetClock(func() time.Time { return at })
		if _, err := s.Snapshot(ctx, dir, 3); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 3 {
		t.Fatalf("应保留 3 份，得到 %d", len(entries))
	}
	latest := LatestSnapshot(dir)
	if !strings.Contains(latest, base.Add(4*time.Hour).UTC().Format("20060102-15")) {
		t.Fatalf("最新快照不对：%s", latest)
	}
	// 快照可以作为数据库打开
	box, _ := crypt.New(bytes.Repeat([]byte{3}, crypt.KeySize))
	cp := filepath.Join(t.TempDir(), "restore.db")
	b, _ := os.ReadFile(latest)
	_ = os.WriteFile(cp, b, 0o600)
	s2, err := Open(ctx, cp, box)
	if err != nil {
		t.Fatalf("快照应能打开：%v", err)
	}
	s2.Close()
}

// 0002：自动存下的旧默认域名 tencentcos.cn 去掉（改为自动），其余配置与选过的域名不动。
func TestMigrateCOSDomainAuto(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	for i, r := range [][3]string{
		{"cos_account", `{"account":"1","domain":"tencentcos.cn"}`, `{"account":"1"}`},
		{"cos", `{"domain":"myqcloud.com"}`, `{"domain":"myqcloud.com"}`},
		{"cos", `{"bucket":"b-1"}`, `{"bucket":"b-1"}`},
		{"s3", `{"domain":"tencentcos.cn"}`, `{"domain":"tencentcos.cn"}`},
	} {
		if _, err := s.Exec(ctx, `INSERT INTO storages (id, name, driver, config, created_at, updated_at) VALUES (?, ?, ?, ?, 0, 0)`,
			i+1, fmt.Sprintf("s%d", i), r[0], r[1]); err != nil {
			t.Fatal(err)
		}
		b, err := migrationFS.ReadFile("migrations/0002_cos_domain_auto.sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Exec(ctx, string(b)); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := s.R.QueryRow(`SELECT config FROM storages WHERE id = ?`, i+1).Scan(&got); err != nil || got != r[2] {
			t.Errorf("%v → %s %v", r, got, err)
		}
	}
}
