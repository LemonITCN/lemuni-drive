// Package ossaccount 是阿里云账号驱动（oss_account）：用账号（或 RAM 子用户）的 AccessKey 列出账号下全部地域的
// Bucket（ListBuckets / GetService），根目录第一层是 Bucket，进入后按 Bucket 所在地域的域名访问，
// 复用 oss 驱动的原生 REST 后端（V4 签名）与 objfs（docs/drivers/oss_account.md）。
package ossaccount

import (
	"context"
	"regexp"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/objacct"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/oss"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	driverID = "oss_account"
	label    = "阿里云账号"
)

var regionRe = regexp.MustCompile(`^[a-z]{2,}(-[a-z0-9]+)+$`)

// Config 是解析后的配置。
type Config struct {
	AccessKeyID     string
	AccessKeySecret string
	Internal        bool
	Create          bool
	CreateRegion    string
	Account         string
	LinkDomains     []vfs.LinkDomain
}

// ParseConfig 校验并解析配置（不连网）。
func ParseConfig(c vfs.Config) (Config, error) {
	out := Config{AccessKeyID: c.String("access_key_id"), AccessKeySecret: c.Raw("access_key_secret"), Internal: c.Bool("internal", false),
		Create: c.Bool("allow_create_bucket", false), CreateRegion: c.String("create_region"), Account: c.String("account")}
	if out.AccessKeyID == "" || out.AccessKeySecret == "" {
		return Config{}, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "请填写 AccessKey ID 和 AccessKey Secret")
	}
	var err error
	if out.LinkDomains, err = objfs.ParseLinkDomains(c.String("link_domains")); err != nil {
		return Config{}, err
	}
	if len(out.CreateRegion) > 4 && out.CreateRegion[:4] == "oss-" {
		out.CreateRegion = out.CreateRegion[4:]
	}
	if out.Create {
		if out.CreateRegion == "" {
			out.CreateRegion = "cn-hangzhou"
		}
		if !regionRe.MatchString(out.CreateRegion) {
			return Config{}, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "新建 Bucket 的地域「%s」不正确，应类似 cn-hangzhou、cn-shanghai", out.CreateRegion)
		}
	}
	return out, nil
}

type driver struct{}

func init() { vfs.Register(driver{}) }

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: driverID, Name: "阿里云账号（全部 Bucket）", NameEN: "Alibaba Cloud account (all buckets)", Group: "object",
		Network: true, Icon: "oss", AccountField: "account", BucketRoot: true,
		Links: []string{vfs.LinkCapPublic},
		Fields: []vfs.Field{
			{Key: "access_key_id", Label: "AccessKey ID", LabelEN: "AccessKey ID", Type: "text", Required: true,
				Help: "阿里云控制台 → RAM 访问控制 → 用户 → 创建 AccessKey。RAM 用户需要「列出 Bucket」（oss:ListBuckets）权限，" +
					"能看到、能读写哪些 Bucket 由它的授权决定。不建议用主账号的 AccessKey。",
				HelpEN: "From Alibaba Cloud RAM console → Users → Create AccessKey. The RAM user needs oss:ListBuckets; which buckets are visible " +
					"and writable depends on its policy. Avoid using the root account key."},
			{Key: "access_key_secret", Label: "AccessKey Secret", LabelEN: "AccessKey Secret", Type: "password", Required: true, Secret: true,
				Help:   "与 AccessKey ID 配对的 Secret，只在创建 AccessKey 时显示一次。加密保存在本机。",
				HelpEN: "The secret paired with the AccessKey ID; it is shown only once when the key is created. Stored encrypted."},
			{Key: "internal", Label: "内网访问", LabelEN: "Internal endpoint", Type: "bool", Default: false, Endpoint: true,
				Help: "本机是阿里云 ECS 时打开：每个 Bucket 走它所在地域的内网域名（oss-<地域>-internal.aliyuncs.com），不产生外网流量费；" +
					"只有与 ECS 同地域的 Bucket 能连上。其他网络环境不要打开。",
				HelpEN: "Turn on only on an Alibaba Cloud ECS instance: each bucket is accessed through its region's internal endpoint without internet traffic fees; " +
					"only buckets in the same region as the ECS instance are reachable."},
			{Key: "allow_create_bucket", Label: "允许新建 Bucket", LabelEN: "Allow creating buckets", Type: "bool", Default: false, Advanced: true,
				Help:   "打开后在根目录新建文件夹就是新建 Bucket（私有读写、标准存储，建在下面的地域；名称 3~63 位小写字母、数字与 -，全局唯一）。默认关闭，防止误建；删除 Bucket 始终要到控制台操作。",
				HelpEN: "When on, creating a folder at the root creates a private Standard bucket in the region below (3-63 lowercase letters, digits and hyphens, globally unique). Off by default. Buckets can only be deleted in the console."},
			{Key: "create_region", Label: "新建 Bucket 的地域", LabelEN: "Region for new buckets", Type: "text", Advanced: true, Placeholder: "cn-hangzhou",
				ShowIf: map[string]any{"allow_create_bucket": true},
				Help:   "新建 Bucket 所在地域的 ID（不带 oss- 前缀），如 cn-hangzhou、cn-shanghai、cn-beijing；留空为 cn-hangzhou。已有 Bucket 的地域自动识别，不受它影响。",
				HelpEN: "Region ID for new buckets without the oss- prefix, such as cn-hangzhou or cn-shanghai; empty means cn-hangzhou. Existing buckets are detected automatically."},
			{Key: "account", Label: "账号", LabelEN: "Account", Type: "text", FromAuth: true,
				Help:   "列出 Bucket 时阿里云返回的账号 ID（UID），自动填写，只用于界面显示。",
				HelpEN: "Account ID (UID) returned when listing buckets; filled in automatically and only used for display."},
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
	svc := &service{c: c, acct: &oss.Account{AccessKeyID: c.AccessKeyID, AccessKeySecret: c.AccessKeySecret, Client: deps.HTTPClient,
		LinkDomains: c.LinkDomains}}
	return objacct.New(svc, objacct.Options{Label: label, AllowCreateBucket: c.Create, AccountKey: "account", Account: c.Account,
		SaveConfig: deps.SaveConfig, Log: deps.Log}), nil
}

type service struct {
	c    Config
	acct *oss.Account
}

func toInfo(b objacct.Bucket) oss.BucketInfo {
	return oss.BucketInfo{Name: b.Name, Region: b.Region, StorageClass: b.StorageClass, ExtranetEndpoint: b.Endpoint,
		IntranetEndpoint: b.Internal, Created: b.Created}
}

// ListBuckets 见 objacct.Service。
func (s *service) ListBuckets(ctx context.Context) ([]objacct.Bucket, string, error) {
	list, owner, err := s.acct.ListBuckets(ctx)
	if err != nil {
		return nil, "", err
	}
	out := make([]objacct.Bucket, 0, len(list))
	for _, b := range list {
		out = append(out, objacct.Bucket{Name: b.Name, Region: b.Region, StorageClass: b.StorageClass, Created: b.Created,
			Endpoint: b.ExtranetEndpoint, Internal: b.IntranetEndpoint})
	}
	return out, owner, nil
}

// OpenBucket 见 objacct.Service。
func (s *service) OpenBucket(ctx context.Context, b objacct.Bucket) (*objfs.FS, error) {
	bi := toInfo(b)
	host, err := s.acct.BucketHost(bi, s.c.Internal)
	if err != nil {
		return nil, err
	}
	return s.acct.OpenBucket(bi, "https", host)
}

// CreateBucket 见 objacct.Service。
func (s *service) CreateBucket(ctx context.Context, name string) (objacct.Bucket, error) {
	b := objacct.Bucket{Name: name, Region: s.c.CreateRegion, StorageClass: "Standard", Created: time.Now().UTC()}
	host, err := s.acct.BucketHost(toInfo(b), s.c.Internal)
	if err != nil {
		return objacct.Bucket{}, err
	}
	if err := s.acct.CreateBucket(ctx, name, s.c.CreateRegion, "", "https", host); err != nil {
		return objacct.Bucket{}, err
	}
	return b, nil
}
