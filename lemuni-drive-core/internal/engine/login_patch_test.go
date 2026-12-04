package engine_test

import (
	"context"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 编辑已保存的存储时带着表单里未保存的改动登录（POST /storages/{id}/login/start 的 config）：
// 按「已保存配置 + 补丁」开始，登录成功后补丁与结果一起写回；改了 Endpoint 字段必须重新输入密钥，旧密钥不带去新地址。
func TestLoginWithConfigPatch(t *testing.T) {
	env := enginetest.New(t)
	st := env.Engine.Storages()
	ctx := context.Background()
	b1, b2 := enginetest.UniqueBucket(), enginetest.UniqueBucket()
	info := env.Add(t, "pw", "memwebview", map[string]any{"bucket": b1, "server": "a.example.test", "app_secret": "s1"})

	finish := func(sid string) vfs.AuthStep {
		t.Helper()
		if _, err := st.PollLogin(ctx, enginetest.Owner, sid, nil); err != nil {
			t.Fatal(err)
		}
		step, err := st.PollLogin(ctx, enginetest.Owner, sid, nil)
		if err != nil || step.Kind != "done" {
			t.Fatalf("登录未完成：%v %+v", err, step)
		}
		return step
	}

	// 1. 补丁只改普通字段：登录用补丁后的配置，已保存的密钥照常带上；成功后补丁写回。
	sid, _, err := st.StartLogin(ctx, enginetest.Owner, info.ID, "", map[string]any{"bucket": b2, "login_mode": "qrcode"})
	if err != nil {
		t.Fatal(err)
	}
	got := enginetest.LastWebViewAuthConfig()
	if got.String("bucket") != b2 || got.String("app_secret") != "s1" || got.String("server") != "a.example.test" {
		t.Fatalf("登录收到的配置不对：%v", got)
	}
	rec, _ := env.Store.StorageByID(ctx, info.ID)
	if rec.Config["bucket"] != b1 {
		t.Fatalf("登录完成前不应写回：%v", rec.Config)
	}
	finish(sid)
	rec, _ = env.Store.StorageByID(ctx, info.ID)
	if rec.Config["bucket"] != b2 || rec.Config["login_mode"] != "qrcode" || rec.Secrets["app_secret"] != "s1" || rec.Secrets["token"] != "tok-secret-value" {
		t.Fatalf("写回不对：%#v %#v", rec.Config, rec.Secrets)
	}
	env.Put(t, "/pw/after.txt", "ok")

	// 2. 改了连接地址（Endpoint 字段）却没有重新输入密钥：拒绝，什么都不写。
	_, _, err = st.StartLogin(ctx, enginetest.Owner, info.ID, "", map[string]any{"server": "evil.example.test"})
	is(t, err, vfs.ErrInvalidConfig, "改地址不重输密钥")
	// 显式「保持」也不行
	_, _, err = st.StartLogin(ctx, enginetest.Owner, info.ID, "", map[string]any{"server": "evil.example.test", "app_secret": map[string]any{"set": true}})
	is(t, err, vfs.ErrInvalidConfig, "改地址保持旧密钥")

	// 3. 改地址并重新输入密钥：旧的登录凭据（token）不带去新地址；成功后清掉旧凭据换成新的。
	sid, _, err = st.StartLogin(ctx, enginetest.Owner, info.ID, "", map[string]any{"server": "b.example.test", "app_secret": "s2"})
	if err != nil {
		t.Fatal(err)
	}
	got = enginetest.LastWebViewAuthConfig()
	if got.String("server") != "b.example.test" || got.String("app_secret") != "s2" || got.String("token") != "" {
		t.Fatalf("改地址后登录收到的配置不对（旧令牌不能带过去）：%v", got)
	}
	finish(sid)
	rec, _ = env.Store.StorageByID(ctx, info.ID)
	if rec.Config["server"] != "b.example.test" || rec.Secrets["app_secret"] != "s2" || rec.Secrets["token"] != "tok-secret-value" {
		t.Fatalf("改地址写回不对：%#v %#v", rec.Config, rec.Secrets)
	}

	// 4. 补丁里有不存在的字段：拒绝。
	_, _, err = st.StartLogin(ctx, enginetest.Owner, info.ID, "", map[string]any{"nope": 1})
	is(t, err, vfs.ErrInvalidConfig, "未知字段")

	// 5. 别人不能对这个存储登录（补丁也不行）。
	other := env.User(t, "mallory", false)
	_, _, err = st.StartLogin(ctx, other, info.ID, "", map[string]any{"bucket": b1})
	if err == nil {
		t.Fatal("别人带补丁登录应被拒绝")
	}
}
