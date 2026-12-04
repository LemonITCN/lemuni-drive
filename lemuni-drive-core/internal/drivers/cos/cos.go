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
	switch ep := c.String("endpoint"); {
	case ep != "":
		if out.Endpoint, out.Secure, err = s3.ParseEndpoint(ep); err != nil {
			return Config{}, err
		}
	case c.Bool("accelerate", false):
		out.Endpoint = "cos.accelerate.myqcloud.com"
	default:
		out.Endpoint = "cos." + out.Region + ".myqcloud.com"
	}
	return out, nil
}

type driver struct{}

func init() { vfs.Register(driver{}) }

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: "cos", Name: "腾讯云 COS", NameEN: "Tencent Cloud COS", Group: "object", Network: true, Icon: "cos",
		Fields: []vfs.Field{
			{Key: "region", Label: "地域", LabelEN: "Region", Type: "text", Required: true, Endpoint: true, Placeholder: "ap-guangzhou",
				Help: "存储桶所在地域，在 COS 控制台存储桶概览里查看，如 ap-beijing、ap-shanghai、ap-guangzhou、ap-hongkong"},
			{Key: "bucket", Label: "存储桶", LabelEN: "Bucket", Type: "text", Required: true, Endpoint: true, Placeholder: "backup-1250000000",
				Help: "格式为「名称-APPID」", HelpEN: "In the form name-APPID."},
			{Key: "secret_id", Label: "SecretId", LabelEN: "SecretId", Type: "text", Required: true,
				Help: "访问管理 → API 密钥管理；建议用只授权了该存储桶的子用户密钥"},
			{Key: "secret_key", Label: "SecretKey", LabelEN: "SecretKey", Type: "password", Required: true, Secret: true},
			{Key: "prefix", Label: "前缀", LabelEN: "Prefix", Type: "text", Placeholder: "留空表示整个存储桶",
				Help: "只使用存储桶里的这个目录"},
			{Key: "accelerate", Label: "全球加速", LabelEN: "Global acceleration", Type: "bool", Default: false, Advanced: true, Endpoint: true,
				Help: "改用 cos.accelerate.myqcloud.com，需要先在控制台为存储桶开启全球加速。在同地域腾讯云服务器上使用时不用开，默认域名会自动走内网"},
			{Key: "endpoint", Label: "自定义端点", LabelEN: "Custom endpoint", Type: "text", Advanced: true, Endpoint: true,
				Placeholder: "留空按地域自动生成",
				Help:        "私有化部署或代理时填写（不含存储桶名），存储桶会拼在域名前面访问。CDN / 自定义源站域名不能用于签名访问，不要填在这里"},
			{Key: "storage_class", Label: "存储类型", LabelEN: "Storage class", Type: "select", Advanced: true, Default: "",
				Options: []vfs.Option{
					{Value: "", Label: "存储桶默认", LabelEN: "Bucket default"},
					{Value: "STANDARD", Label: "标准存储", LabelEN: "Standard"},
					{Value: "STANDARD_IA", Label: "低频存储", LabelEN: "Standard IA"},
					{Value: "INTELLIGENT_TIERING", Label: "智能分层", LabelEN: "Intelligent tiering"},
					{Value: "ARCHIVE", Label: "归档存储（读取前需恢复）", LabelEN: "Archive"},
					{Value: "DEEP_ARCHIVE", Label: "深度归档（读取前需恢复）", LabelEN: "Deep archive"},
				}},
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

func open(c Config, deps vfs.Deps) (*objfs.FS, error) {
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
	o := s3.FSOptions("腾讯云 COS", c.Prefix)
	o.MaxObjectSize = 48800 << 30
	// COS 预签名最长有效期以控制台说明为准，这里与 S3 一致取 7 天。
	return objfs.New(b, o), nil
}
