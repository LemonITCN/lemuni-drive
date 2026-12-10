package config

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envOf(m map[string]string) Env {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func strp(s string) *string { return &s }
func boolp(b bool) *bool    { return &b }

func TestDefaults(t *testing.T) {
	dir := t.TempDir()
	c, err := Load(Flags{DataDir: &dir}, envOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.Listen != DefaultListen || c.CacheMaxBytes != DefaultCacheMax || c.Log.Level != "info" || !c.UpdateCheck() {
		t.Fatalf("默认值不对：%+v", c)
	}
	if c.Server.Enabled != nil || c.Server.AllowPlainHTTP || !c.PlainHTTPPrivateOnly() {
		t.Fatal("Web 端默认应关闭、不允许明文、明文时只允许私有网段")
	}
	if c.Cache.Dir != filepath.Join(dir, "cache") {
		t.Fatalf("缓存目录默认值不对：%s", c.Cache.Dir)
	}
	if err := c.CheckExposure(); err != nil {
		t.Fatalf("回环监听应允许：%v", err)
	}
}

func TestPrecedence(t *testing.T) {
	dir := t.TempDir()
	toml := "[server]\nlisten = \"127.0.0.1:9000\"\npublic_url = \"https://toml.example.com\"\n[log]\nlevel = \"warn\"\n[cache]\nmax_size = \"1GiB\"\n"
	if err := os.WriteFile(filepath.Join(dir, "lemuni-drive.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	env := envOf(map[string]string{"LEMUNI_LISTEN": "127.0.0.1:9100", "LEMUNI_LOG_LEVEL": "debug"})
	c, err := Load(Flags{DataDir: &dir, Listen: strp("127.0.0.1:9200")}, env)
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.Listen != "127.0.0.1:9200" {
		t.Fatalf("命令行应优先：%s", c.Server.Listen)
	}
	if c.Log.Level != "debug" {
		t.Fatalf("环境变量应优先于配置文件：%s", c.Log.Level)
	}
	if c.Server.PublicURL != "https://toml.example.com" || c.CacheMaxBytes != 1<<30 {
		t.Fatalf("配置文件的值没读到：%+v", c.Server)
	}
}

func TestDataDirFromEnvAndFileVars(t *testing.T) {
	dir := t.TempDir()
	pwFile := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pwFile, []byte("  secret pass  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(Flags{}, envOf(map[string]string{
		"LEMUNI_DATA_DIR":            dir,
		"LEMUNI_ADMIN_USERNAME":      "admin",
		"LEMUNI_ADMIN_PASSWORD_FILE": pwFile,
		"LEMUNI_TRUSTED_PROXIES":     "10.0.0.0/8, 192.168.1.2",
		"LEMUNI_SERVER_ENABLED":      "true",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != dir {
		t.Fatalf("数据目录：%s", c.DataDir)
	}
	if c.AdminPassword != "  secret pass  " {
		t.Fatalf("_FILE 读取的口令应只去掉末尾换行：%q", c.AdminPassword)
	}
	if c.Server.Enabled == nil || !*c.Server.Enabled {
		t.Fatal("LEMUNI_SERVER_ENABLED 没生效")
	}
	if !c.IsTrustedProxy(netip.MustParseAddr("10.1.2.3")) || !c.IsTrustedProxy(netip.MustParseAddr("192.168.1.2")) ||
		c.IsTrustedProxy(netip.MustParseAddr("192.168.1.3")) {
		t.Fatal("受信任代理判断不对")
	}
}

func TestValidation(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name  string
		flags Flags
		env   map[string]string
		want  string
	}{
		{"明文对外地址", Flags{PublicURL: strp("http://x.example.com")}, nil, "https"},
		{"监听地址", Flags{Listen: strp("nope")}, nil, "监听地址"},
		{"代理", Flags{TrustedProxies: strp("abc")}, nil, "反向代理"},
		{"日志级别", Flags{LogLevel: strp("loud")}, nil, "日志级别"},
		{"时区", Flags{Timezone: strp("Mars/Base")}, nil, "时区"},
		{"缓存", Flags{CacheMaxSize: strp("12XB")}, nil, "缓存上限"},
		{"布尔", Flags{}, map[string]string{"LEMUNI_ALLOW_PLAIN_HTTP": "maybe"}, "true 或 false"},
		{"管理员只给一半", Flags{}, map[string]string{"LEMUNI_ADMIN_USERNAME": "a"}, "同时设置"},
	}
	for _, tc := range cases {
		f := tc.flags
		f.DataDir = &dir
		_, err := Load(f, envOf(tc.env))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s：期望包含 %q 的错误，得到 %v", tc.name, tc.want, err)
		}
	}
}

func TestUnknownTomlKeyRejected(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "lemuni-drive.toml"), []byte("master_key = \"x\"\n"), 0o600)
	if _, err := Load(Flags{DataDir: &dir}, envOf(nil)); err == nil {
		t.Fatal("配置文件里不认识的键（包括主密钥）应报错")
	}
}

func TestExposure(t *testing.T) {
	dir := t.TempDir()
	c, err := Load(Flags{DataDir: &dir, Listen: strp("0.0.0.0:7800")}, envOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.CheckExposure() == nil {
		t.Fatal("非回环监听且没有代理、没有允许明文时应拒绝")
	}
	c, _ = Load(Flags{DataDir: &dir, Listen: strp("0.0.0.0:7800"), TrustedProxies: strp("127.0.0.1")}, envOf(nil))
	if c.CheckExposure() != nil {
		t.Fatal("配置了代理应允许")
	}
	c, _ = Load(Flags{DataDir: &dir, Listen: strp("[::]:7800"), AllowPlainHTTP: boolp(true)}, envOf(nil))
	if c.CheckExposure() != nil {
		t.Fatal("显式允许明文应允许")
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"20GiB": 20 << 30, "500MB": 500 << 20, "1024": 1024, "1.5G": 3 << 29, "2 tb": 2 << 40, "64k": 64 << 10} {
		got, err := ParseSize(in)
		if err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v；期望 %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "-1", "abc", "1PB"} {
		if _, err := ParseSize(bad); err == nil {
			t.Errorf("ParseSize(%q) 应报错", bad)
		}
	}
}
