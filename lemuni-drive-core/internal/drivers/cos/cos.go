// Package cos 是腾讯云对象存储（COS）驱动。走 COS 的 S3 兼容接口（SigV4，虚拟主机风格，ListObjects V1），
// 复用 s3 包的 minio-go 后端与 objfs 目录语义；本包只负责 COS 自己的配置术语与端点规则。
//
// 端点（腾讯云文档「地域和访问域名」，2026-12 查证）：
//   - 默认 <BucketName-APPID>.cos.<Region>.myqcloud.com；在同地域腾讯云 CVM 上访问时，这个域名会自动解析到内网，
//     不需要另外的内网域名；
//   - 全球加速 <BucketName-APPID>.cos.accelerate.myqcloud.com（需要先在控制台开启）；
//   - 自定义端点（高级）：私有化部署或代理时使用，仍按虚拟主机风格把存储桶拼在域名前面。
package cos

import (
	"context"
	"regexp"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var (
	regionRe = regexp.MustCompile(`^[a-z]{2,}(-[a-z0-9]+)+$`)
	bucketRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,48}-[0-9]{5,}$`)
	classRe  = regexp.MustCompile(`^[A-Z_]{1,32}$`)
)

// Config 是解析后的 COS 配置。
type Config struct {
	Region       string
	Bucket       string
	SecretID     string
	SecretKey    string
	Prefix       string
	Endpoint     string // host[:port]，不含存储桶
	Secure       bool
	StorageClass string
	// Domain 是默认域名后缀（tencentcos.cn / myqcloud.com）；CustomEndpoint 表示 Endpoint 是用户填的自定义端点。
	Domain         string
	CustomEndpoint bool
	// LinkDomains 是手填的访问域名（生成访问链接时可选）。
	LinkDomains []vfs.LinkDomain
}

// ParseConfig 校验并解析配置（不连网）。
func ParseConfig(c vfs.Config) (Config, error) {
	bad := func(format string, args ...any) (Config, error) {
		return Config{}, vfs.Errorf("config", "", vfs.ErrInvalidConfig, format, args...)
	}
	out := Config{Region: c.String("region"), Bucket: c.String("bucket"), SecretID: c.String("secret_id"),
		SecretKey: c.Raw("secret_key"), StorageClass: c.String("storage_class"), Secure: true}
	if !regionRe.MatchString(out.Region) {
		return bad("地域「%s」不正确，应类似 ap-guangzhou、ap-shanghai", out.Region)
	}
	if !bucketRe.MatchString(out.Bucket) {
		return bad("存储桶「%s」不正确，应为「名称-APPID」，例如 backup-1250000000", out.Bucket)
	}
	if out.SecretID == "" || out.SecretKey == "" {
		return bad("请填写 SecretId 和 SecretKey")
	}
	var err error
	if out.Prefix, err = objfs.CleanPrefix(c.String("prefix")); err != nil {
		return Config{}, err
	}
	if out.StorageClass != "" && !classRe.MatchString(out.StorageClass) {
		return bad("存储类型「%s」不正确", out.StorageClass)
	}
	if out.LinkDomains, err = objfs.ParseLinkDomains(c.Raw("link_domains")); err != nil {
		return Config{}, err
	}
	out.Domain = Domain(c)
	switch ep := c.String("endpoint"); {
	case ep != "":
		if out.Endpoint, out.Secure, err = s3.ParseEndpoint(ep); err != nil {
			return Config{}, err
		}
		out.CustomEndpoint = true
	case c.Bool("accelerate", false):
		out.Endpoint = "cos.accelerate." + Domain(c)
	default:
		out.Endpoint = "cos." + out.Region + "." + Domain(c)
	}
	return out, nil
}

// Domain 返回配置的 COS 域名后缀：默认 tencentcos.cn（腾讯云新域名）。旧域名 myqcloud.com 在部分网络下
// 证书已过期 / 不匹配（2026-12 实测：*.file.myqcloud.com 节点对 myqcloud.com 的 SNI 返回 2025-07 过期的 *.cdn.myqcloud.com 证书），
// 同一节点对 tencentcos.cn 正常，所以新建与未设置的存储一律用新域名。
func Domain(c vfs.Config) string {
	if c.String("domain") == "myqcloud.com" {
		return "myqcloud.com"
	}
	return "tencentcos.cn"
}

type driver struct{}

func init() { vfs.Register(driver{}) }

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: "cos", Name: "腾讯云 COS", NameEN: "Tencent Cloud COS", Group: "object", Network: true, Icon: "cos",
		Links: []string{vfs.LinkCapPublic},
		Fields: []vfs.Field{
			{Key: "region", Label: "地域", LabelEN: "Region", Type: "text", Required: true, Endpoint: true, Placeholder: "ap-guangzhou",
				Help:   "存储桶所在地域的代码，在 COS 控制台 → 存储桶列表的「所属地域」或存储桶概览里查看，如 ap-beijing、ap-shanghai、ap-guangzhou、ap-hongkong。",
				HelpEN: "Region code of the bucket, shown in the COS console bucket list or overview, for example ap-beijing, ap-shanghai, ap-guangzhou, ap-hongkong."},
			{Key: "bucket", Label: "存储桶", LabelEN: "Bucket", Type: "text", Required: true, Endpoint: true, Placeholder: "backup-1250000000",
				Help:   "存储桶的完整名称，格式为「名称-APPID」，例如 backup-1250000000，在 COS 控制台存储桶列表里复制。",
				HelpEN: "Full bucket name in the form name-APPID, for example backup-1250000000, as listed in the COS console."},
			{Key: "secret_id", Label: "SecretId", LabelEN: "SecretId", Type: "text", Required: true,
				Help:   "腾讯云控制台 → 访问管理 → API 密钥管理里的 SecretId。建议新建只授权了这个存储桶的子用户，用它的密钥。",
				HelpEN: "SecretId from Tencent Cloud console → Cloud Access Management → API keys. A sub-user granted only this bucket is recommended."},
			{Key: "secret_key", Label: "SecretKey", LabelEN: "SecretKey", Type: "password", Required: true, Secret: true,
				Help:   "与 SecretId 配对的 SecretKey，同样在 API 密钥管理里查看。加密保存在本机。",
				HelpEN: "The SecretKey paired with the SecretId, from the same API keys page. Stored encrypted."},
			{Key: "prefix", Label: "前缀", LabelEN: "Prefix", Type: "text", Placeholder: "留空表示整个存储桶",
				Help:   "只使用存储桶里的这个目录，例如 backup/photos。留空表示整个存储桶。",
				HelpEN: "Use only this folder inside the bucket, for example backup/photos. Leave empty for the whole bucket."},
			{Key: "domain", Label: "访问域名", LabelEN: "Domain", Type: "select", Default: "tencentcos.cn", Advanced: true, Endpoint: true,
				Options: []vfs.Option{
					{Value: "tencentcos.cn", Label: "tencentcos.cn（推荐）", LabelEN: "tencentcos.cn (recommended)"},
					{Value: "myqcloud.com", Label: "myqcloud.com（旧域名）", LabelEN: "myqcloud.com (legacy)"},
				},
				Help:   "腾讯云 COS 的默认访问域名。tencentcos.cn 是腾讯云的新域名，全部地域可用；部分网络下旧域名 myqcloud.com 返回的证书已过期或不匹配，会连不上，所以默认用新域名。只有确有需要（如内网专线只放行旧域名）时才改回旧域名。",
				HelpEN: "Default COS domain. tencentcos.cn is Tencent Cloud's newer domain and works in every region; on some networks the legacy myqcloud.com returns an expired or mismatched certificate and cannot be reached. Switch back only if your network allows just the legacy domain."},
			{Key: "accelerate", Label: "全球加速", LabelEN: "Global acceleration", Type: "bool", Default: false, Advanced: true, Endpoint: true,
				Help:   "改用全球加速域名 cos.accelerate.<访问域名>，需要先在控制台为存储桶开启全球加速（按流量另外计费）。在同地域腾讯云服务器上使用时不用开，默认域名会自动走内网。",
				HelpEN: "Use the global acceleration domain cos.accelerate.<domain>. Global acceleration must be enabled for the bucket first and is billed separately. Not needed on Tencent Cloud servers in the same region."},
			{Key: "endpoint", Label: "自定义端点", LabelEN: "Custom endpoint", Type: "text", Advanced: true, Endpoint: true,
				Placeholder: "留空按地域自动生成",
				Help:        "一般留空，按地域自动生成。私有化部署或代理时填写（不含存储桶名），存储桶会拼在域名前面访问。CDN / 自定义源站域名不能用于签名访问，不要填在这里。",
				HelpEN:      "Usually empty (derived from the region). Set it for private deployments or proxies, without the bucket name. CDN or custom origin domains cannot be used for signed requests."},
			{Key: "storage_class", Label: "存储类型", LabelEN: "Storage class", Type: "select", Advanced: true, Default: "",
				Options: []vfs.Option{
					{Value: "", Label: "存储桶默认", LabelEN: "Bucket default"},
					{Value: "STANDARD", Label: "标准存储", LabelEN: "Standard"},
					{Value: "STANDARD_IA", Label: "低频存储", LabelEN: "Standard IA"},
					{Value: "INTELLIGENT_TIERING", Label: "智能分层", LabelEN: "Intelligent tiering"},
					{Value: "ARCHIVE", Label: "归档存储（读取前需恢复）", LabelEN: "Archive"},
					{Value: "DEEP_ARCHIVE", Label: "深度归档（读取前需恢复）", LabelEN: "Deep archive"},
				},
				Help: "新上传文件的存储类型。存储桶默认：不指定，沿用存储桶设置（一般是标准存储）。标准存储：经常访问；低频存储：至少存 30 天、读取另收费；" +
					"智能分层：按访问频率自动转换；归档 / 深度归档：最便宜，但读取前要先「恢复」（数分钟到数十小时），不适合挂载浏览。",
				HelpEN: "Storage class for new uploads. Bucket default keeps the bucket setting (usually Standard). Standard: frequent access. Standard IA: kept 30+ days, retrieval fees. " +
					"Intelligent tiering: moves between tiers automatically. Archive / Deep archive: cheapest, but objects must be restored before reading."},
			objfs.LinkDomainsField(true),
		}}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{MaxFileSize: 48800 << 30, NameMaxLen: 850}
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	c, err := ParseConfig(cfg)
	if err != nil {
		return nil, err
	}
	return open(c, deps)
}

func open(c Config, deps vfs.Deps) (*storage, error) {
	rt, err := s3.TransportFrom(deps)
	if err != nil {
		return nil, err
	}
	b, err := s3.NewBackend(s3.BackendOptions{Label: "腾讯云 COS", Endpoint: c.Endpoint, Secure: c.Secure, Region: c.Region,
		Bucket: c.Bucket, AccessKey: c.SecretID, SecretKey: c.SecretKey, PathStyle: false, ListV1: true,
		StorageClass: c.StorageClass, Transport: rt})
	if err != nil {
		return nil, err
	}
	lo := LinkOptions{Bucket: c.Bucket, Region: c.Region, SecretID: c.SecretID, SecretKey: c.SecretKey, Domain: c.Domain, Transport: rt}
	if c.CustomEndpoint {
		lo.Endpoint, lo.Secure = c.Endpoint, c.Secure
	}
	be := NewLinkBackend(b, lo)
	o := s3.FSOptions("腾讯云 COS", c.Prefix)
	o.MaxObjectSize = 48800 << 30
	// 内核自己下载用的 Link 仍是 SigV4 预签名（最长 7 天，与 S3 一致）；给别人用的访问链接走 COS 原生签名（publiclink.go）。
	fs := objfs.New(be, o)
	fs.SetLinkDomains(c.LinkDomains)
	prefix := ""
	if c.Prefix != "" {
		prefix = c.Prefix + "/"
	}
	return &storage{FS: fs, be: be, prefix: prefix}, nil
}

// storage 在 objfs.FS 之上补充 COS 特有的权限提示（对象 ACL 与存储桶权限不一致时）。
type storage struct {
	*objfs.FS
	be     *Backend
	prefix string // 空，或以 / 结尾
}
