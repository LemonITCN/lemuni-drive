package auth

import (
	"bytes"
	"context"
	"encoding/base32"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

// RFC 6238 附录 B 的 SHA-1 测试向量（8 位）；6 位验证码是它的后 6 位。
func TestTOTPVectors(t *testing.T) {
	key := []byte("12345678901234567890")
	vectors := map[int64]string{59: "94287082", 1111111109: "07081804", 1111111111: "14050471", 1234567890: "89005924", 2000000000: "69279037", 20000000000: "65353130"}
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(key)
	for ts, want := range vectors {
		if got := HOTP(key, uint64(ts/30), 8); got != want {
			t.Errorf("T=%d：得到 %s，期望 %s", ts, got, want)
		}
		if got := CodeAt(secret, time.Unix(ts, 0)); got != want[2:] {
			t.Errorf("T=%d 6 位：得到 %s，期望 %s", ts, got, want[2:])
		}
	}
	// RFC 4226 附录 D
	for i, want := range []string{"755224", "287082", "359152", "969429", "338314", "254676", "287922", "162583", "399871", "520489"} {
		if got := HOTP(key, uint64(i), 6); got != want {
			t.Errorf("HOTP(%d) = %s，期望 %s", i, got, want)
		}
	}
}

func TestMatchTOTPWindowAndReplay(t *testing.T) {
	secret := NewTOTPSecret()
	now := time.Unix(1_700_000_000, 0)
	code := CodeAt(secret, now)
	step, ok := MatchTOTP(secret, code, 0, now)
	if !ok || step != now.Unix()/30 {
		t.Fatal("当前窗口应匹配")
	}
	if _, ok := MatchTOTP(secret, code, step, now); ok {
		t.Fatal("同一时间步不能重复使用")
	}
	if _, ok := MatchTOTP(secret, CodeAt(secret, now.Add(-30*time.Second)), 0, now); !ok {
		t.Fatal("前一个窗口应接受")
	}
	if _, ok := MatchTOTP(secret, CodeAt(secret, now.Add(30*time.Second)), 0, now); !ok {
		t.Fatal("后一个窗口应接受")
	}
	if _, ok := MatchTOTP(secret, CodeAt(secret, now.Add(-90*time.Second)), 0, now); ok {
		t.Fatal("超出窗口应拒绝")
	}
	if _, ok := MatchTOTP(secret, "12345", 0, now); ok {
		t.Fatal("位数不对应拒绝")
	}
	if u := TOTPURL("alice", secret); !strings.HasPrefix(u, "otpauth://totp/LemuniDrive:alice?") || !strings.Contains(u, "secret="+secret) {
		t.Fatal(u)
	}
}

func TestPasswordHashAndPolicy(t *testing.T) {
	h, err := HashPassword("Correct-Horse-9")
	if err != nil || !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("%s %v", h, err)
	}
	if !VerifyPassword("Correct-Horse-9", h) || VerifyPassword("correct-horse-9", h) || VerifyPassword("x", "not-a-hash") {
		t.Fatal("口令校验不对")
	}
	// 参数异常的哈希（耗尽资源）直接拒绝
	if VerifyPassword("x", "$argon2id$v=19$m=9999999,t=3,p=2$c2FsdHNhbHQ$aGFzaGhhc2hoYXNoaGFzaA") {
		t.Fatal("超大内存参数应拒绝")
	}
	bad := map[string]string{"short1!": "至少", "1234567890": "弱密码", "zzzzzzzzzzzzz": "同一个", "qwzxpoiuytrm": "两类", "alice1234!": "相似"}
	for pw, want := range bad {
		if err := CheckPasswordPolicy(pw, "alice"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q：期望包含 %q，得到 %v", pw, want, err)
		}
	}
	for _, pw := range []string{"Correct-Horse-9", "averylongpassphrasewithoutdigits", "中文密码也可以用123"} {
		if err := CheckPasswordPolicy(pw, "alice"); err != nil {
			t.Errorf("%q 应通过：%v", pw, err)
		}
	}
	if CheckUsername("ab") != nil || CheckUsername("a") == nil || CheckUsername("Admin") == nil || CheckUsername("-x") == nil {
		t.Fatal("用户名规则不对")
	}
}

func TestRecoveryCodes(t *testing.T) {
	plain, hashes := NewRecoveryCodes()
	if len(plain) != 10 || len(hashes) != 10 {
		t.Fatal("应生成 10 个")
	}
	if HashRecoveryCode(strings.ToUpper(plain[0])) != hashes[0] || HashRecoveryCode(strings.ReplaceAll(plain[0], "-", "")) != hashes[0] {
		t.Fatal("恢复码应不区分大小写、忽略减号")
	}
}

func TestRateLimiter(t *testing.T) {
	l := NewRateLimiter(10, time.Minute)
	now := time.Unix(1000, 0)
	l.now = func() time.Time { return now }
	for i := 0; i < 10; i++ {
		if ok, _ := l.Allow("k"); !ok {
			t.Fatalf("第 %d 次不应限速", i+1)
		}
	}
	ok, wait := l.Allow("k")
	if ok || wait <= 0 || wait > time.Minute {
		t.Fatalf("第 11 次应限速：%v %v", ok, wait)
	}
	if ok, _ := l.Allow("other"); !ok {
		t.Fatal("其他键不受影响")
	}
	now = now.Add(time.Minute)
	if ok, _ := l.Allow("k"); !ok {
		t.Fatal("过了窗口应恢复")
	}
	if IPKey("2001:db8::1") != IPKey("2001:db8::ffff") || IPKey("1.2.3.4") == IPKey("1.2.3.5") || IPKey("::ffff:1.2.3.4") != IPKey("1.2.3.4") {
		t.Fatal("IP 键规范不对")
	}
}

type fixture struct {
	st  *store.Store
	svc *Service
	now time.Time
	mu  sync.Mutex
}

func (f *fixture) clock() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now }
func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	box, _ := crypt.New(bytes.Repeat([]byte{9}, crypt.KeySize))
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fixture{st: st, now: time.Unix(1_800_000_000, 0)}
	st.SetClock(f.clock)
	f.svc = New(st)
	f.svc.SetClock(f.clock)
	return f
}

func code(t *testing.T, err error) string {
	t.Helper()
	e, ok := apierr.From(err), err != nil
	if !ok {
		return ""
	}
	return e.Code
}

func TestFullLoginFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, err := f.svc.CreateUser(ctx, "Alice", "Correct-Horse-9", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateUser(ctx, "alice", "Correct-Horse-9", false); code(t, err) != apierr.CodeExists {
		t.Fatalf("重名应报错：%v", err)
	}
	// 首次登录：必须先绑定两步验证
	res, err := f.svc.Login(ctx, "ALICE", "Correct-Horse-9", "1.1.1.1", "ua")
	if err != nil || res.State != StateTOTPSetupRequired || res.Session.Stage != StageTOTPSetup {
		t.Fatalf("%+v %v", res, err)
	}
	sess, gu, err := f.svc.LookupSession(ctx, res.Token)
	if err != nil || gu.ID != u.ID || sess.Stage != StageTOTPSetup {
		t.Fatal("半登录会话应可查到")
	}
	secret, url, err := f.svc.BeginTOTP(ctx, gu)
	if err != nil || !strings.Contains(url, secret) {
		t.Fatal(err)
	}
	if _, err := f.svc.ConfirmTOTP(ctx, gu, sess, "000000", "1.1.1.1"); code(t, err) != apierr.CodeBadCode {
		t.Fatalf("错误验证码：%v", err)
	}
	rec, err := f.svc.ConfirmTOTP(ctx, gu, sess, CodeAt(secret, f.clock()), "1.1.1.1")
	if err != nil || len(rec) != 10 || sess.Stage != StageDone || !f.svc.Reauthed(sess.ReauthAt) {
		t.Fatalf("绑定失败：%v", err)
	}
	// 第二次登录：密码 + 两步验证码
	f.advance(time.Minute)
	res, err = f.svc.Login(ctx, "alice", "Correct-Horse-9", "1.1.1.1", "ua")
	if err != nil || res.State != StateTOTPRequired {
		t.Fatalf("%+v %v", res, err)
	}
	// 同一个验证码不能用第二次（绑定时用过的时间步）
	f.advance(-time.Minute)
	if err := f.svc.CompleteMFA(ctx, res.Session, res.User, CodeAt(secret, f.clock()), "1.1.1.1"); code(t, err) != apierr.CodeBadCode {
		t.Fatalf("重放的验证码应拒绝：%v", err)
	}
	f.advance(2 * time.Minute)
	if err := f.svc.CompleteMFA(ctx, res.Session, res.User, CodeAt(secret, f.clock()), "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	if res.Session.Stage != StageDone {
		t.Fatal("应完成登录")
	}
	// 恢复码登录，只能用一次
	res2, _ := f.svc.Login(ctx, "alice", "Correct-Horse-9", "1.1.1.2", "ua")
	if err := f.svc.CompleteMFA(ctx, res2.Session, res2.User, rec[0], "1.1.1.2"); err != nil {
		t.Fatalf("恢复码应可用：%v", err)
	}
	res3, _ := f.svc.Login(ctx, "alice", "Correct-Horse-9", "1.1.1.3", "ua")
	if err := f.svc.CompleteMFA(ctx, res3.Session, res3.User, rec[0], "1.1.1.3"); code(t, err) != apierr.CodeBadCode {
		t.Fatal("恢复码只能用一次")
	}
	// CSRF
	if !CheckCSRF(res.Session, res.Session.CSRF) || CheckCSRF(res.Session, "x") || CheckCSRF(res.Session, "") {
		t.Fatal("CSRF 比较不对")
	}
	// 闲置 12 小时失效
	f.advance(SessionIdle + time.Minute)
	if _, _, err := f.svc.LookupSession(ctx, res.Token); code(t, err) != apierr.CodeUnauthorized {
		t.Fatal("闲置超时应失效")
	}
	// 半登录会话 15 分钟失效
	res4, _ := f.svc.Login(ctx, "alice", "Correct-Horse-9", "1.1.1.4", "ua")
	f.advance(PendingIdle + time.Second)
	if _, _, err := f.svc.LookupSession(ctx, res4.Token); err == nil {
		t.Fatal("半登录会话应在 15 分钟后失效")
	}
}

func TestSessionMaxAge(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, _ := f.svc.CreateUser(ctx, "eve", "Correct-Horse-9", false)
	tok, _, _ := f.svc.CreateSession(ctx, u, StageDone, "1.1.1.1", "")
	for i := 0; i < 15; i++ { // 一直活跃，但超过 7 天也要失效
		f.advance(11 * time.Hour)
		_, _, err := f.svc.LookupSession(ctx, tok)
		if f.clock().Sub(time.Unix(1_800_000_000, 0)) > SessionMax {
			if err == nil {
				t.Fatal("超过最长 7 天应失效")
			}
			return
		}
		if err != nil {
			t.Fatalf("第 %d 次不应失效：%v", i, err)
		}
	}
}

func TestIPRateLimit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for i := 0; i < IPLimitPerMinute; i++ {
		if _, err := f.svc.CheckPassword(ctx, "ghost"+string(rune('a'+i)), "wrong-password", "5.5.5.5"); code(t, err) != apierr.CodeBadCredentials {
			t.Fatalf("第 %d 次应是密码错误：%v", i, err)
		}
	}
	_, err := f.svc.CheckPassword(ctx, "ghost", "wrong-password", "5.5.5.5")
	if code(t, err) != apierr.CodeRateLimited || apierr.From(err).RetryAfter <= 0 {
		t.Fatalf("第 11 次应限速：%v", err)
	}
	if _, err := f.svc.CheckPassword(ctx, "ghost", "wrong-password", "6.6.6.6"); code(t, err) != apierr.CodeBadCredentials {
		t.Fatal("其他 IP 不受影响")
	}
	f.advance(time.Minute)
	if _, err := f.svc.CheckPassword(ctx, "ghost", "wrong-password", "5.5.5.5"); code(t, err) != apierr.CodeBadCredentials {
		t.Fatal("一分钟后应恢复")
	}
}

func TestAccountLockEscalates(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, _ := f.svc.CreateUser(ctx, "frank", "Correct-Horse-9", false)
	var events []Event
	f.svc.OnEvent = func(_ context.Context, e Event) { events = append(events, e) }
	ip := 0
	nextIP := func() string { ip++; return "10.0.0." + string(rune('0'+ip%10)) + string(rune('0'+ip/10)) }
	fail := func(n int) {
		for i := 0; i < n; i++ {
			if _, err := f.svc.CheckPassword(ctx, "frank", "bad-password-1", nextIP()); code(t, err) != apierr.CodeBadCredentials {
				t.Fatalf("应是密码错误：%v", err)
			}
		}
	}
	fail(AccountFailLimit)
	gu, _ := f.st.UserByID(ctx, u.ID)
	if gu.LockedUntil.Sub(f.clock()) != AccountLockBase || len(events) != 1 {
		t.Fatalf("第一次锁定应为 15 分钟：%v", gu.LockedUntil.Sub(f.clock()))
	}
	// 锁定期间正确密码也不行，回应与密码错误一致
	if _, err := f.svc.CheckPassword(ctx, "frank", "Correct-Horse-9", nextIP()); code(t, err) != apierr.CodeBadCredentials {
		t.Fatal("锁定期间应拒绝")
	}
	f.advance(AccountLockBase + time.Second)
	if _, err := f.svc.CheckPassword(ctx, "frank", "Correct-Horse-9", nextIP()); err != nil {
		t.Fatalf("锁定结束后应能登录：%v", err)
	}
	fail(AccountFailLimit)
	gu, _ = f.st.UserByID(ctx, u.ID)
	if gu.LockedUntil.Sub(f.clock()) != 2*AccountLockBase {
		t.Fatalf("第二次锁定应翻倍：%v", gu.LockedUntil.Sub(f.clock()))
	}
	// 多次之后封顶 24 小时
	for i := 0; i < 10; i++ {
		f.advance(AccountLockMax + time.Second)
		fail(AccountFailLimit)
	}
	gu, _ = f.st.UserByID(ctx, u.ID)
	if gu.LockedUntil.Sub(f.clock()) != AccountLockMax {
		t.Fatalf("锁定应封顶 24 小时：%v", gu.LockedUntil.Sub(f.clock()))
	}
	if err := f.svc.Unlock(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CheckPassword(ctx, "frank", "Correct-Horse-9", nextIP()); err != nil {
		t.Fatalf("解锁后应能登录：%v", err)
	}
	// 停用的账号回应同样是密码错误
	tr := true
	_ = f.st.UpdateUser(ctx, u.ID, store.UserPatch{Disabled: &tr})
	if _, err := f.svc.CheckPassword(ctx, "frank", "Correct-Horse-9", nextIP()); code(t, err) != apierr.CodeBadCredentials {
		t.Fatal("停用账号应拒绝")
	}
}

// bindTOTP 给账号绑定两步验证，返回密钥。
func bindTOTP(t *testing.T, f *fixture, u *store.User) string {
	t.Helper()
	ctx := context.Background()
	secret, _, err := f.svc.BeginTOTP(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ConfirmTOTP(ctx, u, nil, CodeAt(secret, f.clock()), "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	f.advance(31 * time.Second)
	return secret
}

func TestTOTPBruteForceLocks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, _ := f.svc.CreateUser(ctx, "gina", "Correct-Horse-9", false)
	secret := bindTOTP(t, f, u)
	for i := 0; i < AccountFailLimit; i++ {
		_ = f.svc.CheckCode(ctx, u, "000000", "9.9.9."+string(rune('0'+i)))
	}
	if err := f.svc.CheckCode(ctx, u, CodeAt(secret, f.clock()), "9.9.8.1"); code(t, err) != apierr.CodeBadCode {
		t.Fatal("连续输错验证码后应锁定")
	}
}

func TestDeviceTokensAndPasswordChange(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, _ := f.svc.CreateUser(ctx, "henry", "Correct-Horse-9", false)
	if _, _, err := f.svc.CreateDeviceToken(ctx, u, DeviceInfo{Name: "mac"}, "1.1.1.1", ""); err == nil {
		t.Fatal("未绑定两步验证不能签发设备令牌")
	}
	bindTOTP(t, f, u)
	u, _ = f.st.UserByID(ctx, u.ID)
	tok, d, err := f.svc.CreateDeviceToken(ctx, u, DeviceInfo{Name: "my-mac\x00\n", Platform: "MacOS", Version: "1.0"}, "1.1.1.1", "ua")
	if err != nil || !strings.HasPrefix(tok, DeviceTokenPrefix) || d.Name != "my-mac" || d.Platform != "macos" {
		t.Fatalf("%v %+v", err, d)
	}
	if _, gu, err := f.svc.LookupDeviceToken(ctx, tok, "2.2.2.2"); err != nil || gu.ID != u.ID {
		t.Fatal(err)
	}
	if _, _, err := f.svc.LookupDeviceToken(ctx, tok+"x", "2.2.2.2"); err == nil {
		t.Fatal("错误令牌应拒绝")
	}
	// 另一个设备、一个会话
	tok2, _, _ := f.svc.CreateDeviceToken(ctx, u, DeviceInfo{Name: "phone"}, "1.1.1.1", "")
	stok, sess, _ := f.svc.CreateSession(ctx, u, StageDone, "1.1.1.1", "")
	otok, _, _ := f.svc.CreateSession(ctx, u, StageDone, "1.1.1.1", "")
	mt := &store.MCPToken{UserID: u.ID, Name: "ai", TokenHash: "mcp"}
	_ = f.st.CreateMCPToken(ctx, mt)

	// 改密码：保留当前会话，吊销其他会话、全部设备令牌与 MCP 令牌
	if err := f.svc.ChangePassword(ctx, u, "Correct-Horse-9", sess.ID, 0); err == nil {
		t.Fatal("新密码不能与旧密码相同")
	}
	if err := f.svc.ChangePassword(ctx, u, "Another-Horse-10", sess.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.LookupSession(ctx, stok); err != nil {
		t.Fatal("当前会话应保留")
	}
	if _, _, err := f.svc.LookupSession(ctx, otok); err == nil {
		t.Fatal("其他会话应吊销")
	}
	for _, x := range []string{tok, tok2} {
		if _, _, err := f.svc.LookupDeviceToken(ctx, x, "2.2.2.2"); err == nil {
			t.Fatal("设备令牌应吊销")
		}
	}
	if ts, _ := f.st.ListMCPTokens(ctx, u.ID, false); len(ts) != 0 {
		t.Fatal("MCP 令牌应吊销")
	}
	// 设备令牌闲置 30 天失效
	tok3, _, _ := f.svc.CreateDeviceToken(ctx, u, DeviceInfo{}, "1.1.1.1", "")
	f.advance(DeviceIdle + time.Hour)
	if _, _, err := f.svc.LookupDeviceToken(ctx, tok3, "1.1.1.1"); err == nil {
		t.Fatal("闲置 30 天应失效")
	}
}

func TestReauthAndResetTOTP(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, _ := f.svc.CreateUser(ctx, "ivy", "Correct-Horse-9", false)
	secret := bindTOTP(t, f, u)
	tok, sess, _ := f.svc.CreateSession(ctx, u, StageMFA, "1.1.1.1", "")
	if f.svc.Reauthed(sess.ReauthAt) {
		t.Fatal("半登录会话不算重新验证过")
	}
	if err := f.svc.Reauth(ctx, u, "bad-password", "", "1.1.1.1"); code(t, err) != apierr.CodeBadCredentials {
		t.Fatal("错误密码应拒绝")
	}
	if err := f.svc.Reauth(ctx, u, "", CodeAt(secret, f.clock()), "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	_ = f.svc.MarkSessionReauth(ctx, sess)
	if !f.svc.Reauthed(sess.ReauthAt) {
		t.Fatal("应在窗口内")
	}
	f.advance(ReauthWindow + time.Second)
	if f.svc.Reauthed(sess.ReauthAt) {
		t.Fatal("超过 10 分钟应失效")
	}
	// 更换验证器：新密钥确认前旧密钥仍有效
	newSecret, _, _ := f.svc.BeginTOTP(ctx, u)
	if err := f.svc.CheckCode(ctx, u, CodeAt(secret, f.clock()), "1.1.1.1"); err != nil {
		t.Fatalf("确认前旧密钥应仍有效：%v", err)
	}
	f.advance(31 * time.Second)
	if _, err := f.svc.ConfirmTOTP(ctx, u, nil, CodeAt(newSecret, f.clock()), "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.LookupSession(ctx, tok); err == nil {
		t.Fatal("更换验证器后其他会话应吊销")
	}
	if err := f.svc.ResetTOTP(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	gu, _ := f.st.UserByID(ctx, u.ID)
	if gu.TOTPEnabled || gu.TOTPSecret != "" {
		t.Fatal("重置后两步验证应清除")
	}
	res, _ := f.svc.Login(ctx, "ivy", "Correct-Horse-9", "1.1.1.1", "")
	if res.State != StateTOTPSetupRequired {
		t.Fatal("重置后登录应要求重新绑定")
	}
}

func TestSetupToken(t *testing.T) {
	p := filepath.Join(t.TempDir(), "setup-token")
	tok, err := EnsureSetupToken(p)
	if err != nil || len(tok) < 32 {
		t.Fatal(err)
	}
	if again, _ := EnsureSetupToken(p); again != tok {
		t.Fatal("已存在时应返回同一个")
	}
	// Windows 没有 Unix 权限位（文件靠数据目录继承的 ACL 保护），只在其他平台检查 0600
	if st, _ := os.Stat(p); runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		t.Fatal("权限应为 0600")
	}
	// 把最后一位换成一个一定不同的字符（随机令牌最后一位本身可能就是 x，约 1/64 的概率）
	last := "x"
	if strings.HasSuffix(tok, "x") {
		last = "y"
	}
	if !CheckSetupToken(p, tok) || CheckSetupToken(p, tok[:len(tok)-1]+last) || CheckSetupToken(p, "") {
		t.Fatal("初始化令牌比较不对")
	}
	_ = RemoveSetupToken(p)
	if CheckSetupToken(p, tok) {
		t.Fatal("删除后应一律拒绝")
	}
	if err := RemoveSetupToken(p); err != nil {
		t.Fatal(err)
	}
	_ = errors.New
}
