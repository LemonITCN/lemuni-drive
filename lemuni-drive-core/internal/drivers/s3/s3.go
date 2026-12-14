// Package s3 是 S3 兼容对象存储驱动（AWS S3、Cloudflare R2、MinIO、Backblaze B2、七牛 Kodo、又拍云 USS、
// 华为云 OBS、京东云、火山引擎 TOS、金山云 KS3、Wasabi、DigitalOcean Spaces 等），基于 minio-go。
// 目录语义、分片写入、移动复制等在 objfs 里实现，本包只负责配置与 S3 协议后端。
package s3

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/minio/minio-go/v7/pkg/s3utils"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Preset 是一个服务商预设。
type Preset struct {
	ID    string
	Label string
	EN    string
	// Endpoint 是服务地址模板，{region} 会替换成地域；为空表示必须手填。
	Endpoint string
	// Region 是默认地域（留空时）。
	Region string
	// PathStyle 是默认寻址方式。
	PathStyle bool
	// Help / HelpEN 是填写说明（拼进「服务商」字段的 i 说明里）。
	Help   string
	HelpEN string
}

// Presets 是服务商预设列表（端点格式来自各家公开文档，2026-12 整理；
// 标注「需核对」的在 docs/drivers/s3.md 里说明）。
var Presets = []Preset{
	{ID: "aws", Label: "Amazon S3", EN: "Amazon S3", Endpoint: "s3.{region}.amazonaws.com", Region: "us-east-1",
		Help: "地域如 us-east-1、ap-northeast-1；服务地址留空自动生成", HelpEN: "region such as us-east-1; the endpoint is generated"},
	{ID: "r2", Label: "Cloudflare R2", EN: "Cloudflare R2", Region: "auto", PathStyle: true,
		Help:   "服务地址填 <账户 ID>.r2.cloudflarestorage.com（欧盟辖区为 <账户 ID>.eu.r2.cloudflarestorage.com），地域填 auto",
		HelpEN: "endpoint <account id>.r2.cloudflarestorage.com, region auto"},
	{ID: "minio", Label: "MinIO / 自建", EN: "MinIO / self-hosted", Region: "us-east-1", PathStyle: true,
		Help: "服务地址如 http://192.168.1.10:9000 或 https://minio.example.com", HelpEN: "endpoint such as http://192.168.1.10:9000"},
	{ID: "b2", Label: "Backblaze B2", EN: "Backblaze B2", Endpoint: "s3.{region}.backblazeb2.com", Region: "us-west-004",
		Help: "地域见存储桶详情里的 Endpoint，如 us-west-004、eu-central-003", HelpEN: "region from the bucket Endpoint, such as us-west-004"},
	{ID: "qiniu", Label: "七牛云 Kodo", EN: "Qiniu Kodo", Endpoint: "s3.{region}.qiniucs.com", Region: "cn-east-1",
		Help:   "地域：华东 cn-east-1、华东-浙江2 cn-east-2、华北 cn-north-1、华南 cn-south-1、北美 us-north-1、亚太 ap-southeast-1",
		HelpEN: "region such as cn-east-1, cn-north-1, cn-south-1"},
	{ID: "upyun", Label: "又拍云 USS", EN: "UPYUN USS", Endpoint: "s3.api.upyun.com", Region: "us-east-1",
		Help:   "Access Key 填操作员名，Secret Key 填操作员密码对应的 S3 密钥（又拍云控制台「S3 兼容」里查看）",
		HelpEN: "Access Key is the operator name, Secret Key the S3 key of that operator"},
	{ID: "huawei", Label: "华为云 OBS", EN: "Huawei Cloud OBS", Endpoint: "obs.{region}.myhuaweicloud.com", Region: "cn-north-4",
		Help: "地域如 cn-north-4（北京四）、cn-east-3（上海一）、cn-south-1（广州）", HelpEN: "region such as cn-north-4, cn-east-3"},
	{ID: "jdcloud", Label: "京东云对象存储", EN: "JD Cloud OSS", Endpoint: "s3.{region}.jdcloud-oss.com", Region: "cn-north-1",
		Help: "地域：华北 cn-north-1、华东 cn-east-2、华南 cn-south-1", HelpEN: "region such as cn-north-1, cn-east-2"},
	{ID: "volcengine", Label: "火山引擎 TOS", EN: "Volcengine TOS", Endpoint: "tos-s3-{region}.volces.com", Region: "cn-beijing",
		Help:   "地域如 cn-beijing、cn-shanghai、cn-guangzhou；TOS 的 S3 兼容端点只支持虚拟主机风格",
		HelpEN: "region such as cn-beijing; virtual-hosted style only"},
	{ID: "ksyun", Label: "金山云 KS3", EN: "Kingsoft Cloud KS3", Endpoint: "ks3-{region}.ksyuncs.com", Region: "cn-beijing",
		Help: "地域如 cn-beijing、cn-shanghai、cn-guangzhou", HelpEN: "region such as cn-beijing, cn-shanghai"},
	{ID: "wasabi", Label: "Wasabi", EN: "Wasabi", Endpoint: "s3.{region}.wasabisys.com", Region: "us-east-1",
		Help: "地域如 us-east-1、eu-central-1、ap-northeast-1", HelpEN: "region such as us-east-1, eu-central-1"},
	{ID: "digitalocean", Label: "DigitalOcean Spaces", EN: "DigitalOcean Spaces", Endpoint: "{region}.digitaloceanspaces.com", Region: "nyc3",
		Help: "地域如 nyc3、sfo3、ams3、sgp1、fra1", HelpEN: "region such as nyc3, sfo3, ams3"},
	{ID: "other", Label: "其他 S3 兼容", EN: "Other S3-compatible", Region: "us-east-1",
		Help: "按服务商文档填写服务地址、地域与寻址方式", HelpEN: "fill in endpoint, region and addressing style from the provider docs"},
}

// PresetByID 查找预设。
func PresetByID(id string) (Preset, bool) {
	for _, p := range Presets {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}

func providerOptions() []vfs.Option {
	out := make([]vfs.Option, len(Presets))
	for i, p := range Presets {
		out[i] = vfs.Option{Value: p.ID, Label: p.Label, LabelEN: p.EN}
	}
	return out
}

// providerHelp / providerHelpEN 拼出「服务商」字段的说明：每个服务商一句怎么填。
func providerHelp() string {
	var b strings.Builder
	b.WriteString("选择对象存储的服务商，决定服务地址的默认格式与寻址方式。各服务商：")
	for _, p := range Presets {
		b.WriteString(p.Label + "：" + p.Help + "。")
	}
	return b.String()
}

func providerHelpEN() string {
	var b strings.Builder
	b.WriteString("The object storage provider; it decides the default endpoint format and addressing style. ")
	for _, p := range Presets {
		b.WriteString(p.EN + ": " + p.HelpEN + ". ")
	}
	return strings.TrimSpace(b.String())
}

var regionRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Config 是解析后的 S3 配置。
type Config struct {
	Provider     string
	Endpoint     string // host[:port]
	Secure       bool
	Region       string
	Bucket       string
	AccessKey    string
	SecretKey    string
	Prefix       string
	PathStyle    bool
	StorageClass string
	// LinkDomains 是手填的访问域名（link_domains）。
	LinkDomains []vfs.LinkDomain
}

// ParseConfig 校验并解析配置（不连网）。
func ParseConfig(c vfs.Config) (Config, error) {
	bad := func(format string, args ...any) (Config, error) {
		return Config{}, vfs.Errorf("config", "", vfs.ErrInvalidConfig, format, args...)
	}
	out := Config{Provider: c.String("provider"), Region: c.String("region"), Bucket: c.String("bucket"),
		AccessKey: c.String("access_key"), SecretKey: c.Raw("secret_key"), StorageClass: c.String("storage_class"), Secure: true}
	if out.Provider == "" {
		out.Provider = "other"
	}
	pr, ok := PresetByID(out.Provider)
	if !ok {
		return bad("不认识的服务商「%s」", out.Provider)
	}
	if out.Region == "" {
		out.Region = pr.Region
	}
	if !regionRe.MatchString(out.Region) {
		return bad("地域「%s」不正确，只能包含小写字母、数字与 -", out.Region)
	}
	ep := c.String("endpoint")
	if ep == "" {
		if pr.Endpoint == "" {
			return bad("请填写服务地址（endpoint）")
		}
		ep = strings.ReplaceAll(pr.Endpoint, "{region}", out.Region)
	}
	host, secure, err := ParseEndpoint(ep)
	if err != nil {
		return Config{}, err
	}
	out.Endpoint, out.Secure = host, secure
	if out.Bucket == "" {
		return bad("请填写存储桶名称")
	}
	if err := s3utils.CheckValidBucketNameStrict(out.Bucket); err != nil {
		return bad("存储桶名称「%s」不正确", out.Bucket)
	}
	if out.AccessKey == "" || out.SecretKey == "" {
		return bad("请填写 Access Key 和 Secret Key")
	}
	if out.Prefix, err = objfs.CleanPrefix(c.String("prefix")); err != nil {
		return Config{}, err
	}
	switch c.String("path_style") {
	case "", "auto":
		out.PathStyle = pr.PathStyle
	case "true", "path":
		out.PathStyle = true
	case "false", "virtual":
		out.PathStyle = false
	default:
		return bad("寻址方式「%s」不正确", c.String("path_style"))
	}
	if out.LinkDomains, err = objfs.ParseLinkDomains(c.String("link_domains")); err != nil {
		return Config{}, err
	}
	if out.StorageClass != "" && !regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`).MatchString(out.StorageClass) {
		return bad("存储类型「%s」不正确", out.StorageClass)
	}
	return out, nil
}

// ParseEndpoint 解析服务地址：可以是 host[:port]，也可以带 http:// 或 https://（以地址里的协议为准，缺省 https）。
// 不允许带路径、用户信息、查询串。
func ParseEndpoint(ep string) (host string, secure bool, err error) {
	ep = strings.TrimSpace(ep)
	bad := func() (string, bool, error) {
		return "", false, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "服务地址「%s」不正确：只填域名或 IP（可带端口与 http:// / https://），桶内目录请填在「前缀」里", ep)
	}
	secure = true
	if strings.Contains(ep, "://") {
		u, perr := url.Parse(ep)
		if perr != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return bad()
		}
		secure = u.Scheme == "https"
		ep = u.Host
	}
	if ep == "" || strings.ContainsAny(ep, "/ \\@?#") {
		return bad()
	}
	return ep, secure, nil
}

// ---------------- 驱动 ----------------

type driver struct{}

func init() { vfs.Register(driver{}) }

// Fields 返回 S3 驱动的配置字段。
func Fields() []vfs.Field {
	return []vfs.Field{
		{Key: "provider", Label: "服务商", LabelEN: "Provider", Type: "select", Required: true, Default: "aws",
			Options: providerOptions(), Help: providerHelp(), HelpEN: providerHelpEN(), Endpoint: true},
		{Key: "endpoint", Label: "服务地址", LabelEN: "Endpoint", Type: "text", Endpoint: true,
			Placeholder: "留空按服务商与地域自动生成",
			Help:        "服务商的 S3 接口域名或 IP，可带端口，不含存储桶名；以 http:// 开头时走明文（只建议内网 MinIO 使用）。留空按服务商与地域自动生成；R2、MinIO 与「其他」必须填写。",
			HelpEN:      "S3 API host or IP of the provider, optionally with port and http:// or https://, without the bucket name. Leave empty to derive it from provider and region; required for R2, MinIO and Other."},
		{Key: "region", Label: "地域", LabelEN: "Region", Type: "text", Endpoint: true, Placeholder: "us-east-1",
			Help:   "存储桶所在地域的代码（在服务商控制台的存储桶详情里查看），参与签名与生成服务地址。留空使用服务商默认地域。",
			HelpEN: "Region code of the bucket, from the bucket details in the provider console; used for signing and the endpoint. Leave empty for the provider default."},
		{Key: "bucket", Label: "存储桶", LabelEN: "Bucket", Type: "text", Required: true, Endpoint: true,
			Help:   "存储桶名称，必须已经在服务商控制台里创建好。",
			HelpEN: "Bucket name. The bucket must already exist in the provider console."},
		{Key: "access_key", Label: "Access Key", LabelEN: "Access Key", Type: "text", Required: true,
			Help:   "访问密钥 ID（Access Key ID），在服务商控制台的访问密钥 / API 密钥页面创建。建议用只授权了这个存储桶的子账号密钥。",
			HelpEN: "Access key ID created on the provider's access keys / API keys page. A key limited to this bucket is recommended."},
		{Key: "secret_key", Label: "Secret Key", LabelEN: "Secret Key", Type: "password", Required: true, Secret: true,
			Help:   "与 Access Key 配对的私有访问密钥（Secret Access Key），通常只在创建时显示一次。加密保存在本机。",
			HelpEN: "The secret access key paired with the access key, usually shown only once at creation. Stored encrypted."},
		{Key: "prefix", Label: "前缀", LabelEN: "Prefix", Type: "text", Placeholder: "留空表示整个存储桶",
			Help:   "只使用存储桶里的这个目录，如 backup/lemuni。留空表示整个存储桶。",
			HelpEN: "Use only this folder inside the bucket, for example backup/lemuni. Leave empty for the whole bucket."},
		{Key: "path_style", Label: "寻址方式", LabelEN: "Addressing style", Type: "select", Default: "auto", Advanced: true,
			Options: []vfs.Option{
				{Value: "auto", Label: "按服务商默认", LabelEN: "Provider default"},
				{Value: "path", Label: "路径风格（地址/桶名/对象）", LabelEN: "Path style"},
				{Value: "virtual", Label: "虚拟主机风格（桶名.地址/对象）", LabelEN: "Virtual-hosted style"},
			},
			Help: "请求地址里怎样带存储桶名。按服务商默认：MinIO、R2 用路径风格，其余用虚拟主机风格。" +
				"路径风格：https://地址/桶名/对象，适合 IP 地址或没有泛域名证书的自建服务；虚拟主机风格：https://桶名.地址/对象，公有云一般要求这种。",
			HelpEN: "How the bucket name goes into request URLs. Provider default: path style for MinIO and R2, virtual-hosted for the others. " +
				"Path style (https://host/bucket/key) suits IP addresses and self-hosted servers; virtual-hosted (https://bucket.host/key) is what most clouds require."},
		{Key: "storage_class", Label: "存储类型", LabelEN: "Storage class", Type: "text", Advanced: true,
			Placeholder: "留空使用存储桶默认",
			Help:        "新写入对象的存储类型，如 STANDARD、STANDARD_IA；取值以服务商文档为准。留空沿用存储桶默认。归档类读取前需要先恢复，不适合挂载浏览。",
			HelpEN:      "Storage class for new objects, such as STANDARD or STANDARD_IA, as documented by the provider. Leave empty for the bucket default. Archive classes need a restore before reading."},
		objfs.LinkDomainsField(false),
	}
}

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: "s3", Name: "S3 兼容存储", NameEN: "S3 Compatible", Group: "object", Network: true, Icon: "s3",
		Fields: Fields(), Links: []string{vfs.LinkCapPublic}}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{MaxFileSize: 5 << 40, NameMaxLen: 1024}
}

// FSOptions 是 S3 协议后端的 objfs 参数。
func FSOptions(label, prefix string) objfs.Options {
	return objfs.Options{Label: label, Prefix: prefix, PartSize: 16 << 20, MinPartSize: 5 << 20, MaxParts: 10000,
		MaxObjectSize: 5 << 40}
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	c, err := ParseConfig(cfg)
	if err != nil {
		return nil, err
	}
	rt, err := TransportFrom(deps)
	if err != nil {
		return nil, err
	}
	b, err := NewBackend(BackendOptions{Label: "S3", Endpoint: c.Endpoint, Secure: c.Secure, Region: c.Region, Bucket: c.Bucket,
		AccessKey: c.AccessKey, SecretKey: c.SecretKey, PathStyle: c.PathStyle, StorageClass: c.StorageClass,
		Transport: rt})
	if err != nil {
		return nil, err
	}
	fs := objfs.New(WithPublicLinks(b), FSOptions("S3", c.Prefix))
	fs.SetLinkDomains(c.LinkDomains)
	return fs, nil
}

// TransportFrom 取 Deps.HTTPClient 的传输层（已装好出站防护与代理）。minio-go 自己构造 http.Client 且不跟随重定向，
// 所以出站防护必须装在传输层（拨号阶段）上。引擎没给 HTTPClient 时拒绝打开，绝不退回到不受防护的默认客户端。
func TransportFrom(deps vfs.Deps) (http.RoundTripper, error) {
	if deps.HTTPClient == nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "内部错误：引擎没有提供 HTTP 客户端")
	}
	if deps.HTTPClient.Transport != nil {
		return deps.HTTPClient.Transport, nil
	}
	return http.DefaultTransport, nil
}
