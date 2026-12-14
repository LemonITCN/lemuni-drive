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
	LinkDomains     []vfs.LinkDomain // 手填的访问域名（link_domains）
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
	if out.LinkDomains, err = objfs.ParseLinkDomains(c.String("link_domains")); err != nil {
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
		Links: []string{vfs.LinkCapPublic},
		Fields: []vfs.Field{
			{Key: "region", Label: "地域", LabelEN: "Region", Type: "text", Required: true, Endpoint: true, Placeholder: "cn-hangzhou",
				Help:   "Bucket 所在地域的 ID（不带 oss- 前缀），在 OSS 控制台 Bucket 概览里查看，如 cn-hangzhou、cn-shanghai、cn-beijing、cn-shenzhen、cn-hongkong。",
				HelpEN: "Region ID of the bucket without the oss- prefix, shown in the OSS console bucket overview, for example cn-hangzhou, cn-shanghai, cn-beijing."},
			{Key: "bucket", Label: "Bucket", LabelEN: "Bucket", Type: "text", Required: true, Endpoint: true, Placeholder: "my-backup",
				Help:   "Bucket 名称（小写字母、数字与短横线），在 OSS 控制台 Bucket 列表里复制。Bucket 必须已经存在。",
				HelpEN: "Bucket name (lowercase letters, digits and hyphens) as listed in the OSS console. The bucket must already exist."},
			{Key: "access_key_id", Label: "AccessKey ID", LabelEN: "AccessKey ID", Type: "text", Required: true,
				Help:   "阿里云控制台 → RAM 访问控制 → 用户 → 创建 AccessKey。建议新建只授权了这个 Bucket 的 RAM 子用户，不要用主账号的 AccessKey。",
				HelpEN: "From Alibaba Cloud RAM console → Users → Create AccessKey. Use a RAM user granted only this bucket rather than the root account key."},
			{Key: "access_key_secret", Label: "AccessKey Secret", LabelEN: "AccessKey Secret", Type: "password", Required: true, Secret: true,
				Help:   "与 AccessKey ID 配对的 Secret，只在创建 AccessKey 时显示一次。加密保存在本机。",
				HelpEN: "The secret paired with the AccessKey ID; it is shown only once when the key is created. Stored encrypted."},
			{Key: "prefix", Label: "前缀", LabelEN: "Prefix", Type: "text", Placeholder: "留空表示整个 Bucket",
				Help:   "只使用 Bucket 里的这个目录，例如 backup/photos。留空表示整个 Bucket。",
				HelpEN: "Use only this folder inside the bucket, for example backup/photos. Leave empty for the whole bucket."},
			{Key: "internal", Label: "内网访问", LabelEN: "Internal endpoint", Type: "bool", Default: false, Endpoint: true,
				Help:   "本机是同地域的阿里云 ECS 时打开，走 oss-<地域>-internal.aliyuncs.com，不产生外网流量费。其他网络环境打开后会连不上。",
				HelpEN: "Turn on only on an Alibaba Cloud ECS instance in the same region: uses oss-<region>-internal.aliyuncs.com without internet traffic fees. Elsewhere it cannot connect."},
			{Key: "custom_domain", Label: "自定义域名", LabelEN: "Custom domain", Type: "text", Endpoint: true,
				Placeholder: "files.example.com",
				Help:        "已在 OSS 控制台 → Bucket → 域名管理里绑定到该 Bucket 的域名（CNAME）。一般留空；2025-03-20 之后开通的账号在中国内地地域必须用自定义域名读写数据。",
				HelpEN:      "A domain bound to this bucket in OSS console → Domain names (CNAME). Usually empty; accounts opened after 2025-03-20 must use one in mainland China regions."},
			{Key: "endpoint", Label: "自定义端点", LabelEN: "Custom endpoint", Type: "text", Advanced: true, Endpoint: true,
				Placeholder: "oss-accelerate.aliyuncs.com",
				Help:        "一般留空，按地域自动生成。可覆盖为传输加速 oss-accelerate.aliyuncs.com 等；填 *.aliyuncs.com 以外的域名时按自定义域名访问。",
				HelpEN:      "Usually empty (derived from the region). Override with for example oss-accelerate.aliyuncs.com; a host outside *.aliyuncs.com is treated as a custom domain."},
			{Key: "storage_class", Label: "存储类型", LabelEN: "Storage class", Type: "select", Advanced: true, Default: "",
				Options: []vfs.Option{
					{Value: "", Label: "Bucket 默认", LabelEN: "Bucket default"},
					{Value: "Standard", Label: "标准存储", LabelEN: "Standard"},
					{Value: "IA", Label: "低频访问", LabelEN: "Infrequent access"},
					{Value: "Archive", Label: "归档存储（读取前需解冻）", LabelEN: "Archive"},
					{Value: "ColdArchive", Label: "冷归档（读取前需解冻）", LabelEN: "Cold archive"},
					{Value: "DeepColdArchive", Label: "深度冷归档（读取前需解冻）", LabelEN: "Deep cold archive"},
				},
				Help: "新上传文件的存储类型。Bucket 默认：沿用 Bucket 的存储类型。标准存储：经常访问；低频访问：至少存 30 天、读取另收费；" +
					"归档 / 冷归档 / 深度冷归档：越往后越便宜，但读取前都要先「解冻」（分钟到数十小时不等），不适合挂载浏览。",
				HelpEN: "Storage class for new uploads. Bucket default keeps the bucket setting. Standard: frequent access. Infrequent access: kept 30+ days, retrieval fees. " +
					"Archive, cold archive and deep cold archive are progressively cheaper but must be restored before reading."},
			objfs.LinkDomainsField(true),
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
	return &linkFS{FS: open(c, deps.HTTPClient, time.Now), prefix: c.Prefix}, nil
}

func open(c Config, client *http.Client, now func() time.Time) *objfs.FS {
	b := &backend{s: signer{ak: c.AccessKeyID, sk: c.AccessKeySecret, region: c.Region, bucket: c.Bucket, now: now},
		scheme: c.Scheme, host: c.Host, storageClass: c.StorageClass, client: client}
	fs := objfs.New(b, objfs.Options{Label: label, Prefix: c.Prefix, PartSize: 16 << 20, MinPartSize: 100 << 10, MaxParts: 10000,
		MaxObjectSize: 48800 << 30, MaxLinkExpiry: 7 * 24 * time.Hour})
	fs.SetLinkDomains(c.LinkDomains)
	return fs
}

// linkFS 在 objfs.FS 上补访问链接的附带提示（对象 ACL 与存储桶不一致、阻止公共访问），其余方法原样转发。
type linkFS struct {
	*objfs.FS
	prefix string
}
