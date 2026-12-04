// Package oss 是阿里云对象存储（OSS）驱动，用原生 REST 接口 + OSS V4 签名实现，不走 S3 兼容接口。
// 原因（2026-11 查证阿里云文档「使用 AWS SDK 访问 OSS」与「V4 签名」，沿用 Lemi 的结论）：
//   - S3 兼容接口的端点与 SigV4 签名地域文档说法不一，OSS 不支持 aws-chunked 传输，兼容层行为随 SDK 版本漂移；
//   - 2025-03-20 起新用户用默认公网域名访问中国内地存储桶的数据接口会被拒（PublicEndpointForbidden），
//     需要绑定自定义域名（CNAME），自定义域名下 S3 SDK 的虚拟主机寻址不好处理。
//
// 目录语义、分片写入、移动复制、断点续传由 objfs 实现，本包只负责配置、端点与 OSS 协议后端。
package oss

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var (
	regionRe = regexp.MustCompile(`^[a-z]{2,}(-[a-z0-9]+)+$`)
	bucketRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
	classRe  = regexp.MustCompile(`^[A-Za-z]{1,32}$`)
)

// Config 是解析后的 OSS 配置。
type Config struct {
	Region          string // 不带 oss- 前缀，如 cn-hangzhou
	Bucket          string
	AccessKeyID     string
	AccessKeySecret string
	Prefix          string
	Scheme          string
	Host            string // 请求的 Host
	StorageClass    string
}

// ParseConfig 校验并解析配置（不连网）。端点优先级：自定义域名 > 自定义端点 > 按地域生成（内网开关）。
func ParseConfig(c vfs.Config) (Config, error) {
	bad := func(format string, args ...any) (Config, error) {
		return Config{}, vfs.Errorf("config", "", vfs.ErrInvalidConfig, format, args...)
	}
	out := Config{Region: strings.TrimPrefix(c.String("region"), "oss-"), Bucket: c.String("bucket"),
		AccessKeyID: c.String("access_key_id"), AccessKeySecret: c.Raw("access_key_secret"), StorageClass: c.String("storage_class")}
	if !regionRe.MatchString(out.Region) {
		return bad("地域「%s」不正确，应类似 cn-hangzhou、cn-shanghai", c.String("region"))
	}
	if !bucketRe.MatchString(out.Bucket) {
		return bad("存储桶名称「%s」不正确：3~63 位小写字母、数字与 -，首尾不能是 -", out.Bucket)
	}
	if out.AccessKeyID == "" || out.AccessKeySecret == "" {
		return bad("请填写 AccessKey ID 和 AccessKey Secret")
	}
	if out.StorageClass != "" && !classRe.MatchString(out.StorageClass) {
		return bad("存储类型「%s」不正确", out.StorageClass)
	}
	var err error
	if out.Prefix, err = objfs.CleanPrefix(c.String("prefix")); err != nil {
		return Config{}, err
	}
	if d := c.String("custom_domain"); d != "" {
		if out.Scheme, out.Host, err = parseHost(d, "自定义域名"); err != nil {
			return Config{}, err
		}
		return out, nil
	}
	if ep := c.String("endpoint"); ep != "" {
		if out.Scheme, out.Host, err = parseHost(ep, "自定义端点"); err != nil {
			return Config{}, err
		}
		h := strings.ToLower(out.Host)
		if i := strings.LastIndexByte(h, ':'); i >= 0 && !strings.Contains(h[i:], "]") {
			h = h[:i]
		}
		if strings.HasSuffix(h, ".aliyuncs.com") && !strings.HasPrefix(h, out.Bucket+".") {
			out.Host = out.Bucket + "." + out.Host // 官方端点（如传输加速 oss-accelerate.aliyuncs.com）：虚拟主机风格
		}
		return out, nil
	}
	suffix := ""
	if c.Bool("internal", false) {
		suffix = "-internal"
	}
	out.Scheme, out.Host = "https", out.Bucket+".oss-"+out.Region+suffix+".aliyuncs.com"
	return out, nil
}

func parseHost(s, what string) (scheme, host string, err error) {
	scheme = "https"
	if strings.Contains(s, "://") {
		u, perr := url.Parse(s)
		if perr != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return "", "", vfs.Errorf("config", "", vfs.ErrInvalidConfig, "%s「%s」不正确：只填域名（可带端口与 https://）", what, s)
		}
		scheme, s = u.Scheme, u.Host
	}
	if s == "" || strings.ContainsAny(s, "/ \\@?#") {
		return "", "", vfs.Errorf("config", "", vfs.ErrInvalidConfig, "%s「%s」不正确：只填域名（可带端口与 https://）", what, s)
	}
	return scheme, s, nil
}

type driver struct{}

func init() { vfs.Register(driver{}) }

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: "oss", Name: "阿里云 OSS", NameEN: "Alibaba Cloud OSS", Group: "object", Network: true, Icon: "oss",
		Fields: []vfs.Field{
			{Key: "region", Label: "地域", LabelEN: "Region", Type: "text", Required: true, Endpoint: true, Placeholder: "cn-hangzhou",
				Help: "存储桶所在地域 ID，在 OSS 控制台存储桶概览里查看，如 cn-hangzhou、cn-shanghai、cn-beijing、cn-shenzhen、cn-hongkong"},
			{Key: "bucket", Label: "Bucket", LabelEN: "Bucket", Type: "text", Required: true, Endpoint: true},
			{Key: "access_key_id", Label: "AccessKey ID", LabelEN: "AccessKey ID", Type: "text", Required: true,
				Help: "建议在 RAM 访问控制里创建只授权该 Bucket 的子用户 AccessKey"},
			{Key: "access_key_secret", Label: "AccessKey Secret", LabelEN: "AccessKey Secret", Type: "password", Required: true, Secret: true},
			{Key: "prefix", Label: "前缀", LabelEN: "Prefix", Type: "text", Placeholder: "留空表示整个 Bucket",
				Help: "只使用 Bucket 里的这个目录"},
			{Key: "internal", Label: "内网访问", LabelEN: "Internal endpoint", Type: "bool", Default: false, Endpoint: true,
				Help: "本机是同地域的阿里云 ECS 时打开，走 oss-<地域>-internal.aliyuncs.com，不产生外网流量费"},
			{Key: "custom_domain", Label: "自定义域名", LabelEN: "Custom domain", Type: "text", Endpoint: true,
				Placeholder: "files.example.com",
				Help:        "已在 OSS 控制台绑定到该 Bucket 的域名（CNAME）。2025-03-20 之后开通的账号在中国内地地域必须用自定义域名读写数据"},
			{Key: "endpoint", Label: "自定义端点", LabelEN: "Custom endpoint", Type: "text", Advanced: true, Endpoint: true,
				Placeholder: "oss-accelerate.aliyuncs.com",
				Help:        "覆盖默认端点，如传输加速 oss-accelerate.aliyuncs.com；填 *.aliyuncs.com 以外的域名时按自定义域名访问"},
			{Key: "storage_class", Label: "存储类型", LabelEN: "Storage class", Type: "select", Advanced: true, Default: "",
				Options: []vfs.Option{
					{Value: "", Label: "Bucket 默认", LabelEN: "Bucket default"},
					{Value: "Standard", Label: "标准存储", LabelEN: "Standard"},
					{Value: "IA", Label: "低频访问", LabelEN: "Infrequent access"},
					{Value: "Archive", Label: "归档存储（读取前需解冻）", LabelEN: "Archive"},
					{Value: "ColdArchive", Label: "冷归档（读取前需解冻）", LabelEN: "Cold archive"},
					{Value: "DeepColdArchive", Label: "深度冷归档（读取前需解冻）", LabelEN: "Deep cold archive"},
				}},
		}}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{MaxFileSize: 48800 << 30, NameMaxLen: 1023}
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	c, err := ParseConfig(cfg)
	if err != nil {
		return nil, err
	}
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "内部错误：引擎没有提供 HTTP 客户端")
	}
	return open(c, deps.HTTPClient, time.Now), nil
}

func open(c Config, client *http.Client, now func() time.Time) *objfs.FS {
	b := &backend{s: signer{ak: c.AccessKeyID, sk: c.AccessKeySecret, region: c.Region, bucket: c.Bucket, now: now},
		scheme: c.Scheme, host: c.Host, storageClass: c.StorageClass, client: client}
	return objfs.New(b, objfs.Options{Label: label, Prefix: c.Prefix, PartSize: 16 << 20, MinPartSize: 100 << 10, MaxParts: 10000,
		MaxObjectSize: 48800 << 30, MaxLinkExpiry: 7 * 24 * time.Hour})
}
