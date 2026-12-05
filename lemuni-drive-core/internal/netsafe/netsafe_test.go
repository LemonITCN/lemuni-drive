package netsafe

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestBlockedIP(t *testing.T) {
	alwaysBlocked := []string{"169.254.169.254", "169.254.0.23", "100.100.100.200", "fd00:ec2::254", "0.0.0.0", "::", "224.0.0.1", "::ffff:169.254.169.254"}
	for _, s := range alwaysBlocked {
		ip := netip.MustParseAddr(s)
		if !BlockedIP(ip, false) || !BlockedIP(ip, true) {
			t.Errorf("%s 在任何设置下都应拦截", s)
		}
	}
	privateOnly := []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "100.64.0.1", "::1", "fc00::1", "fe80::1", "169.254.1.1", "::ffff:127.0.0.1", "198.18.0.1"}
	for _, s := range privateOnly {
		ip := netip.MustParseAddr(s)
		if !BlockedIP(ip, false) {
			t.Errorf("%s 对普通用户应拦截", s)
		}
		if BlockedIP(ip, true) {
			t.Errorf("%s 对管理员应放行", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700::1111"} {
		if BlockedIP(netip.MustParseAddr(s), false) {
			t.Errorf("公网地址 %s 不应拦截", s)
		}
	}
}

func TestCloudIP(t *testing.T) {
	for _, s := range []string{"10.0.0.1", "169.254.0.55", "100.115.1.1"} {
		if BlockedCloudIP(netip.MustParseAddr(s)) {
			t.Errorf("对象存储官方端点的内网地址 %s 应放行", s)
		}
	}
	for _, s := range []string{"127.0.0.1", "169.254.169.254", "100.100.100.200", "169.254.0.23", "0.0.0.0"} {
		if !BlockedCloudIP(netip.MustParseAddr(s)) {
			t.Errorf("%s 即使是官方端点也应拦截", s)
		}
	}
}

func TestCloudStorageHost(t *testing.T) {
	ok := []string{"examplebucket-1250000000.cos.ap-guangzhou.myqcloud.com", "cos.ap-beijing.myqcloud.com", "examplebucket-1250000000.cos.ap-guangzhou.tencentcos.cn", "cos.ap-beijing.tencentcos.cn", "mybucket.oss-cn-hangzhou-internal.aliyuncs.com", "oss-cn-shanghai.aliyuncs.com", "OSS-CN-SHANGHAI.ALIYUNCS.COM."}
	for _, h := range ok {
		if !CloudStorageHost(h) {
			t.Errorf("%s 应识别为官方端点", h)
		}
	}
	bad := []string{"evil.myqcloud.com", "evil.tencentcos.cn", "x.cos.ap-guangzhou.tencentcos.cn.attacker.net", "slb.aliyuncs.com", "oss-cn-hangzhou.aliyuncs.com.evil.com", "x.cos.ap-guangzhou.myqcloud.com.attacker.net", "ecs.cn-hangzhou.aliyuncs.com"}
	for _, h := range bad {
		if CloudStorageHost(h) {
			t.Errorf("%s 不应识别为官方端点", h)
		}
	}
}

func TestCheckHost(t *testing.T) {
	for _, h := range []string{"localhost", "foo.localhost", "nas.local", "metadata.google.internal", "127.0.0.1", "[::1]", "2130706433", "0x7f.1", "017700000001"} {
		if CheckHost(h, false) == nil {
			t.Errorf("%s 对普通用户应拦截", h)
		}
	}
	if CheckHost("nas.local", true) != nil || CheckHost("192.168.1.10", true) != nil {
		t.Error("管理员应能访问内网主机名")
	}
	if CheckHost("metadata.google.internal", true) == nil || CheckHost("169.254.169.254", true) == nil {
		t.Error("元数据地址对管理员也应拦截")
	}
	if CheckHost("example.com", false) != nil || CheckHost("abc.def", false) != nil {
		t.Error("正常域名不应拦截")
	}
	u, _ := url.Parse("http://user:pw@example.com/")
	if CheckURL(u, true) == nil {
		t.Error("带用户名口令的地址应拒绝")
	}
	u, _ = url.Parse("file:///etc/passwd")
	if CheckURL(u, true) == nil {
		t.Error("非 http 协议应拒绝")
	}
}

func TestDialEnforcement(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer srv.Close()

	// 网络用户添加的存储：回环被拦截
	_, err := Public().Client(5 * time.Second).Get(srv.URL)
	if err == nil || !errors.Is(err, ErrBlocked) {
		t.Fatalf("普通用户访问回环应被拦截：%v", err)
	}
	// 管理员添加的存储：允许
	resp, err := DriverHTTPClient(true).Get(srv.URL)
	if err != nil {
		t.Fatalf("管理员访问内网应放行：%v", err)
	}
	resp.Body.Close()

	// 经由域名解析到回环（模拟 DNS 重绑定）：拨号时按实际 IP 拦截
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	conn, err := Public().DialContext(context.Background(), "tcp", net.JoinHostPort("localtest.me", port))
	if err == nil {
		conn.Close()
		t.Fatal("解析到回环的域名应被拦截")
	}

	// TCP 驱动的拨号函数
	if _, err := DriverDial(false)(context.Background(), "tcp", "127.0.0.1:"+port); !errors.Is(err, ErrBlocked) {
		t.Fatalf("普通用户的 TCP 连接到回环应被拦截：%v", err)
	}
	c, err := DriverDial(true)(context.Background(), "tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatalf("管理员的 TCP 连接应放行：%v", err)
	}
	c.Close()
}

func TestRedirectToMetadataBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer srv.Close()
	_, err := DriverHTTPClient(true).Get(srv.URL)
	if err == nil || !errors.Is(err, ErrBlocked) {
		t.Fatalf("重定向到元数据地址应被拦截：%v", err)
	}
}
