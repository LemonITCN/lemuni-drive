package remote

import (
	"context"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/netsafe"
)

// resolver 用于检查明文 http 地址的域名解析结果（测试可替换）。
var resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
} = net.DefaultResolver

// ParseServerURL 校验并规范化服务器地址（spec §11）：
//   - 只接受 https://…；明文 http:// 只允许回环与私有网段（IP 字面量，或解析结果全部是这类地址的域名），
//     并且必须二次确认（confirmPlain）；
//   - 不允许用户名口令、查询参数、片段；可以带路径前缀（服务器挂在反向代理的子路径下），结尾的 / 与 /api/v1 会去掉；
//   - 云元数据地址、非常规数字写法的地址一律拒绝。
//
// 返回规范化的地址与是否明文。错误为 *apierr.Error（可直接给界面看）。
func ParseServerURL(ctx context.Context, raw string, confirmPlain bool) (*url.URL, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, false, apierr.BadRequest("请填写服务器地址")
	}
	if !strings.Contains(raw, "://") {
		return nil, false, apierr.BadRequest("请填写完整地址，例如 https://drive.example.com")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, false, apierr.BadRequest("服务器地址格式不正确")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, false, apierr.BadRequest("服务器地址只支持 https://（局域网可用 http://）")
	}
	if u.User != nil {
		return nil, false, apierr.BadRequest("服务器地址里不能带用户名口令")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, false, apierr.BadRequest("服务器地址里不能带查询参数或 # 片段")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return nil, false, apierr.BadRequest("服务器地址缺少主机名")
	}
	if err := netsafe.CheckHost(host, true); err != nil {
		return nil, false, apierr.New(apierr.CodeBlockedAddress, "服务器地址被出站安全策略拦截（云元数据、保留地址或非常规的数字写法）")
	}
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	p := strings.TrimRight(u.Path, "/")
	p = strings.TrimSuffix(p, APIPrefix)
	p = strings.TrimRight(p, "/")
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return nil, false, apierr.BadRequest("服务器地址的路径不正确")
		}
	}
	u.Path, u.RawPath = p, ""
	plain := u.Scheme == "http"
	if plain {
		if err := checkPlainHost(ctx, host); err != nil {
			return nil, false, err
		}
		if !confirmPlain {
			return nil, false, apierr.New(apierr.CodeBadRequest, "明文 http 不加密，密码与数据可能被局域网内的人看到。确认只在可信的局域网里使用后再添加").
				WithDetail("confirm_plain_http", true)
		}
	}
	return u, plain, nil
}

// checkPlainHost 检查明文 http 的主机：IP 字面量必须是回环 / 私有网段；域名的全部解析结果都必须是。
// 这只是添加时的快速检查，真正的防线是每次拨号后核对实际连接的地址（NewHTTPClient）。
func checkPlainHost(ctx context.Context, host string) error {
	bad := apierr.BadRequest("明文 http 只允许回环与私有网段地址，公网服务器请使用 https")
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		if !PrivateIP(ip) {
			return bad
		}
		return nil
	}
	if host == "localhost" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ips, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return apierr.New(apierr.CodeUnavailable, "无法解析服务器域名")
	}
	for _, ip := range ips {
		if !PrivateIP(ip) {
			return bad
		}
	}
	return nil
}
