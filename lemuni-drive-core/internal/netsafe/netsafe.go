// Package netsafe 是出站请求防护（spec §12.4，防 SSRF）。驱动的 HTTP 与 TCP 连接、fetch_url、远程服务器连接
// 一律经这里拨号：
//
//   - 任何情况下都拒绝云元数据地址（169.254.169.254、腾讯云 169.254.0.23、阿里云 100.100.100.200、fd00:ec2::254 等）、
//     未指定地址与组播地址；
//   - 网络用户（非管理员）添加的存储与 fetch_url 默认拒绝回环、内网、链路本地与保留地址；
//   - 管理员 / 本机所有者添加的存储允许内网（NAS、MinIO 常在内网）；
//   - 对象存储官方端点（腾讯云 COS、阿里云 OSS 结构固定的域名）在厂商内网解析到的私有地址按白名单放行；
//   - 检查发生在真正建立连接时、针对实际解析出的 IP（防 DNS 重绑定），重定向逐跳检查；
//   - 不走环境变量里的代理（代理会让地址检查失效）。
//
// 主体复制自同作者 MIT 仓库 Lemi（lemi-service/internal/netsafe），按 LemuniDrive 的场景改造。
package netsafe

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// ErrBlocked 出站地址被拦截。
var ErrBlocked = errors.New("目标地址是内网、回环或保留地址，已被安全策略拦截")

// metadataAddrs 云厂商元数据服务地址，任何设置下都不允许访问。
var metadataAddrs = []netip.Prefix{
	netip.MustParsePrefix("169.254.169.254/32"), // AWS、Azure、GCP、华为云、百度云、Oracle 等
	netip.MustParsePrefix("169.254.170.2/32"),   // AWS ECS 任务凭证
	netip.MustParsePrefix("169.254.170.23/32"),  // AWS EKS Pod 身份
	netip.MustParsePrefix("169.254.0.23/32"),    // 腾讯云
	netip.MustParsePrefix("100.100.100.200/32"), // 阿里云
	netip.MustParsePrefix("100.96.0.96/32"),     // 火山引擎
	netip.MustParsePrefix("fd00:ec2::254/128"),  // AWS IPv6
	netip.MustParsePrefix("fd00:ec2::23/128"),   // AWS EKS Pod 身份 IPv6
}

// reserved 是除私有 / 回环 / 链路本地之外，普通用户也不允许访问的保留网段。
var reserved = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "240.0.0.0/4", "255.255.255.255/32", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001:db8::/32",
		"2002::/16", "fc00::/7", "fec0::/10"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// IsMetadata 判断是否是云元数据地址。
func IsMetadata(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range metadataAddrs {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// BlockedIP 判断出站目标 IP 是否被拦截。allowPrivate 为真时只拦截未指定、组播与云元数据地址。
func BlockedIP(ip netip.Addr, allowPrivate bool) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || IsMetadata(ip) {
		return true
	}
	if allowPrivate {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// BlockedCloudIP 对象存储官方端点（见 CloudStorageHost）的地址检查：放行厂商内网会用到的私有地址、
// IPv4 链路本地地址与 100.64.0.0/10（腾讯云 COS 同地域解析到 169.254.0.x，阿里云 OSS 内网端点解析到 100.x），
// 回环、未指定、组播与云元数据地址照样拦截，其余同 BlockedIP。
func BlockedCloudIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() || BlockedIP(ip, true) {
		return true
	}
	if ip.IsPrivate() || (ip.Is4() && ip.IsLinkLocalUnicast()) || cgnat.Contains(ip) {
		return false
	}
	return BlockedIP(ip, false)
}

// 对象存储的官方端点。这些域名由厂商的 DNS 管理，在厂商自己的服务器上会解析成内网地址走内网：
//   - 腾讯云 COS：同地域的 CVM 上 <存储桶>.cos.<地域>.myqcloud.com（或 tencentcos.cn）解析到 169.254.0.x 等内网地址；
//   - 阿里云 OSS：内网端点 oss-<地域>-internal.aliyuncs.com 解析到 100.x 地址。
//
// 只匹配结构固定的官方域名：同一后缀下别的服务（例如内网负载均衡）的域名用户可以让它解析到自己指定的内网地址，不能放行。
var (
	cosHostRe = regexp.MustCompile(`^([a-z0-9][a-z0-9-]*-[0-9]+\.)?cos\.[a-z0-9][a-z0-9-]{1,62}\.(myqcloud\.com|tencentcos\.cn)$`)
	ossHostRe = regexp.MustCompile(`^([a-z0-9][a-z0-9-]{1,61}[a-z0-9]\.)?oss-[a-z0-9][a-z0-9-]{1,62}\.aliyuncs\.com$`)
)

// CloudStorageHost 判断主机名（不带端口）是不是对象存储的官方端点。
func CloudStorageHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	return cosHostRe.MatchString(h) || ossHostRe.MatchString(h)
}

// localNames 是普通用户不允许访问的本地主机名。
func localName(h string) bool {
	return h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".home.arpa") || h == "metadata" ||
		h == "metadata.google.internal"
}

// CheckHost 检查用户填写的主机名或 IP（建立连接前的快速检查；真正的防线是拨号时按实际 IP 检查）。
func CheckHost(host string, allowPrivate bool) error {
	h := strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(host), "[]"), "."))
	if h == "" {
		return errors.New("地址缺少主机名")
	}
	if h == "metadata.google.internal" || h == "metadata" {
		return ErrBlocked
	}
	if !allowPrivate && localName(h) {
		return ErrBlocked
	}
	if ip, err := netip.ParseAddr(h); err == nil && BlockedIP(ip, allowPrivate) {
		return ErrBlocked
	} else if err != nil && looksNumeric(h) {
		// 0x7f.1、2130706433、017700000001 之类的非常规数字写法：系统解析器可能把它们当 IP，一律拒绝
		return ErrBlocked
	}
	return nil
}

// looksNumeric 判断主机名是否只由数字、点与十六进制前缀组成（非常规 IP 写法）。
func looksNumeric(h string) bool {
	if h == "" {
		return false
	}
	for _, part := range strings.Split(h, ".") {
		if part == "" {
			return false
		}
		p := strings.TrimPrefix(part, "0x")
		if p == "" {
			return false
		}
		for _, r := range p {
			isHex := r >= '0' && r <= '9' || r >= 'a' && r <= 'f'
			if !isHex {
				return false
			}
		}
		if p == part { // 没有 0x 前缀时必须全是十进制数字
			for _, r := range p {
				if r < '0' || r > '9' {
					return false
				}
			}
		}
	}
	return true
}

// CheckURL 检查 URL 的协议与主机（http/https，不带用户名口令）。
func CheckURL(u *url.URL, allowPrivate bool) error {
	if u == nil {
		return errors.New("地址为空")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("只支持 http 与 https 地址")
	}
	if u.User != nil {
		return errors.New("地址里不能带用户名口令")
	}
	return CheckHost(u.Hostname(), allowPrivate)
}

// Policy 是出站策略。
type Policy struct {
	// AllowPrivate 允许访问内网（管理员添加的存储）。为 nil 时不允许；每次连接都重新读取（设置改了立即生效）。
	AllowPrivate func() bool
	// CloudHost 判断主机名是不是对象存储官方端点；为 nil 时用 CloudStorageHost。
	CloudHost func(host string) bool
}

// ForOwner 返回按存储添加者区分的策略：管理员 / 本机所有者添加的允许内网，网络用户添加的不允许。
func ForOwner(adminOwned bool) Policy {
	return Policy{AllowPrivate: func() bool { return adminOwned }}
}

// Public 返回只允许公网地址的策略（fetch_url、普通用户提供的地址）。
func Public() Policy { return Policy{} }

func (p Policy) allow() bool { return p.AllowPrivate != nil && p.AllowPrivate() }

func (p Policy) cloud(host string) bool {
	f := p.CloudHost
	if f == nil {
		f = CloudStorageHost
	}
	return f(strings.ToLower(strings.TrimSuffix(host, ".")))
}

// control 返回拨号到 host 时按实际 IP 检查的函数。
func (p Policy) control(host string) func(network, address string, _ syscall.RawConn) error {
	allow := p.allow()
	cloud := !allow && p.cloud(host)
	return func(network, address string, _ syscall.RawConn) error {
		h, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(h)
		if err != nil {
			return err
		}
		if cloud && BlockedCloudIP(ip) || !cloud && BlockedIP(ip, allow) {
			return fmt.Errorf("%w：%s", ErrBlocked, ip)
		}
		return nil
	}
}

// DialContext 建立连接（TCP / UDP）；按实际连接的 IP 检查（防 DNS 重绑定）。可直接作为 vfs.Deps.Dial。
func (p Policy) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if err := CheckHost(host, p.allow() || p.cloud(host)); err != nil {
		return nil, err
	}
	d := &net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second, Control: p.control(host)}
	return d.DialContext(ctx, network, addr)
}

// Dialer 返回 DialContext 函数（给 vfs.Deps.Dial）。
func (p Policy) Dialer() func(ctx context.Context, network, addr string) (net.Conn, error) {
	return p.DialContext
}

// Transport 返回带地址检查的 HTTP Transport（不走环境代理）。
func (p Policy) Transport() *http.Transport {
	return &http.Transport{
		DialContext:           p.DialContext,
		Proxy:                 nil,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 5 * time.Minute,
		ExpectContinueTimeout: time.Second,
		ForceAttemptHTTP2:     true,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
}

// Client 返回带地址检查的 HTTP 客户端；重定向逐跳检查（最多 10 次）。timeout 为 0 表示不限（大文件上传下载，靠 ctx 控制）。
func (p Policy) Client(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: p.Transport(), CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("重定向次数过多")
		}
		h := req.URL.Hostname()
		return CheckURL(req.URL, p.allow() || p.cloud(h))
	}}
}

// DriverHTTPClient 给驱动用的 HTTP 客户端（vfs.Deps.HTTPClient）：不设整体超时（大文件），由 ctx 控制。
func DriverHTTPClient(adminOwned bool) *http.Client { return ForOwner(adminOwned).Client(0) }

// DriverDial 给 TCP 类驱动用的拨号函数（vfs.Deps.Dial）。
func DriverDial(adminOwned bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return ForOwner(adminOwned).DialContext
}

// PublicClient 只允许公网地址的 HTTP 客户端（fetch_url 等用户给出的任意 URL）。
func PublicClient(timeout time.Duration) *http.Client { return Public().Client(timeout) }
