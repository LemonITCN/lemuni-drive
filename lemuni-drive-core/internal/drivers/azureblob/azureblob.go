// Package azureblob 是 Azure Blob 存储驱动（docs/drivers/azureblob.md）。
//
// 用 REST 接口手写实现，不引入 Azure SDK：签名（Shared Key / SAS）改造自 Lemi（MIT，同作者）的备份目标
// backup/target/azure.go；目录语义、分片写入、移动复制、断点续传由 s3/objfs 实现，本包只实现 objfs.Backend。
//
// 认证：
//   - 访问密钥（Shared Key）：所有功能可用，直链用服务 SAS 现签；
//   - SAS 令牌：令牌原样附在每个请求上，不能生成直链（不把用户的令牌放进分享出去的地址）。
package azureblob

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const label = "Azure Blob"

var (
	accountRe   = regexp.MustCompile(`^[a-z0-9]{3,24}$`)
	containerRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9]|-[a-z0-9]){2,62}$`)
)

// 云环境对应的 Blob 端点后缀。
var cloudSuffix = map[string]string{
	"global": "blob.core.windows.net",
	"china":  "blob.core.chinacloudapi.cn",
	"usgov":  "blob.core.usgovcloudapi.net",
}

// Config 是解析后的配置。
type Config struct {
	Account   string
	Key       []byte // Shared Key（解码后）；用 SAS 时为空
	SAS       string // 不带开头的 ?
	Container string
	Prefix    string
	Scheme    string
	Host      string
	BasePath  string // 端点里的路径（已解码，不带结尾 /），Azurite 等路径风格端点用
	BaseEsc   string
	Tier      string
	// LinkDomains 是手填的访问域名（link_domains）。
	LinkDomains []vfs.LinkDomain
}

// ParseConfig 校验并解析配置（不连网）。
func ParseConfig(c vfs.Config) (Config, error) {
	bad := func(format string, args ...any) (Config, error) {
		return Config{}, vfs.Errorf("config", "", vfs.ErrInvalidConfig, format, args...)
	}
	out := Config{Account: c.String("account"), Container: c.String("container"), Tier: c.String("access_tier")}
	if !accountRe.MatchString(out.Account) {
		return bad("存储账户名「%s」不正确：应为 3 到 24 位小写字母或数字", out.Account)
	}
	if !containerRe.MatchString(out.Container) {
		return bad("容器名「%s」不正确：应为 3 到 63 位小写字母、数字或单个连字符", out.Container)
	}
	switch out.Tier {
	case "", "Hot", "Cool", "Cold", "Archive":
	default:
		return bad("访问层「%s」不正确", out.Tier)
	}
	if sas := strings.TrimPrefix(c.String("sas"), "?"); sas != "" {
		q, err := url.ParseQuery(sas)
		if err != nil || q.Get("sig") == "" || q.Get("sv") == "" {
			return bad("SAS 令牌格式不正确，应形如 sv=...&sig=...")
		}
		out.SAS = sas
	} else {
		k := strings.TrimSpace(c.Raw("account_key"))
		if k == "" {
			return bad("请填写访问密钥或 SAS 令牌")
		}
		key, err := base64.StdEncoding.DecodeString(k)
		if err != nil || len(key) == 0 {
			return bad("访问密钥格式不正确：应为 Azure 门户「访问密钥」里的 base64 字符串")
		}
		out.Key = key
	}
	var err error
	if out.Prefix, err = objfs.CleanPrefix(c.String("prefix")); err != nil {
		return Config{}, err
	}
	if out.LinkDomains, err = objfs.ParseLinkDomains(c.String("link_domains")); err != nil {
		return Config{}, err
	}
	cloud := c.String("cloud")
	if cloud == "" {
		cloud = "global"
	}
	ep := c.String("endpoint")
	if ep == "" {
		suffix, ok := cloudSuffix[cloud]
		if !ok {
			return bad("云环境「%s」不正确", cloud)
		}
		out.Scheme, out.Host = "https", out.Account+"."+suffix
		return out, nil
	}
	if !strings.Contains(ep, "://") {
		ep = "https://" + ep
	}
	u, err := url.Parse(ep)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return bad("服务地址「%s」不正确", c.String("endpoint"))
	}
	out.Scheme, out.Host = u.Scheme, u.Host
	out.BasePath = strings.TrimSuffix(u.Path, "/")
	out.BaseEsc = strings.TrimSuffix(u.EscapedPath(), "/")
	return out, nil
}

type driver struct{}

func init() { vfs.Register(driver{}) }

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: "azureblob", Name: "Azure Blob 存储", NameEN: "Azure Blob Storage", Group: "object", Network: true, Icon: "azure",
		Fields: []vfs.Field{
			{Key: "account", Label: "存储账户", LabelEN: "Storage account", Type: "text", Required: true, Endpoint: true,
				Help: "存储账户名（3 到 24 位小写字母或数字），即 <账户>.blob.core.windows.net 里的 <账户>。", HelpEN: "Storage account name (3 to 24 lowercase letters or digits): the <account> in <account>.blob.core.windows.net."},
			{Key: "container", Label: "容器", LabelEN: "Container", Type: "text", Required: true, Endpoint: true,
				Help:   "要使用的容器名。容器必须已经存在：在 Azure 门户 → 存储账户 → 数据存储 → 容器里创建。",
				HelpEN: "Name of the container to use. It must already exist (Azure portal → Storage account → Data storage → Containers)."},
			{Key: "account_key", Label: "访问密钥", LabelEN: "Account key", Type: "password", Secret: true,
				Help:   "Azure 门户 → 存储账户 → 安全性和网络 → 访问密钥，复制 key1 或 key2。填了 SAS 令牌时可以不填。",
				HelpEN: "Azure portal → Storage account → Access keys. Not needed when a SAS token is given."},
			{Key: "sas", Label: "SAS 令牌", LabelEN: "SAS token", Type: "password", Secret: true, Advanced: true,
				Help: "可选：用共享访问签名代替访问密钥（需要读、写、删除、列出、添加、创建权限，资源类型包含容器与对象）。" +
					"用 SAS 时不能生成直链，令牌过期后需要更新。",
				HelpEN: "Optional: a shared access signature instead of the account key (read, write, delete, list, add, create). Direct links are unavailable with SAS."},
			{Key: "prefix", Label: "前缀", LabelEN: "Prefix", Type: "text", Placeholder: "留空表示整个容器",
				Help:   "只使用容器里的这个目录，例如 backup/photos。留空表示整个容器。",
				HelpEN: "Use only this folder inside the container, for example backup/photos. Leave empty for the whole container."},
			{Key: "cloud", Label: "云环境", LabelEN: "Cloud", Type: "select", Default: "global", Endpoint: true,
				Options: []vfs.Option{
					{Value: "global", Label: "Azure 全球版", LabelEN: "Azure global"},
					{Value: "china", Label: "Azure 中国（世纪互联）", LabelEN: "Azure China (21Vianet)"},
					{Value: "usgov", Label: "Azure 美国政府云", LabelEN: "Azure US Government"},
				},
				Help: "存储账户所在的云。Azure 全球版：portal.azure.com 创建的账户（blob.core.windows.net）；" +
					"Azure 中国（世纪互联）：portal.azure.cn 创建的账户（blob.core.chinacloudapi.cn）；" +
					"Azure 美国政府云：portal.azure.us 创建的账户（blob.core.usgovcloudapi.net）。填了自定义端点时以端点为准。",
				HelpEN: "The cloud the storage account lives in: Azure global (portal.azure.com, blob.core.windows.net), " +
					"Azure China operated by 21Vianet (portal.azure.cn, blob.core.chinacloudapi.cn) or Azure US Government (portal.azure.us). A custom endpoint takes precedence."},
			{Key: "endpoint", Label: "自定义端点", LabelEN: "Custom endpoint", Type: "text", Advanced: true, Endpoint: true,
				Placeholder: "http://127.0.0.1:10000/devstoreaccount1",
				Help:        "覆盖默认端点，例如私有终结点域名或本地模拟器 Azurite（路径风格可带路径）。", HelpEN: "Override the default endpoint, for example a private endpoint host or the local Azurite emulator (path style may include a path)."},
			{Key: "access_tier", Label: "访问层", LabelEN: "Access tier", Type: "select", Default: "", Advanced: true,
				Options: []vfs.Option{
					{Value: "", Label: "账户默认", LabelEN: "Account default"},
					{Value: "Hot", Label: "热", LabelEN: "Hot"},
					{Value: "Cool", Label: "冷", LabelEN: "Cool"},
					{Value: "Cold", Label: "寒", LabelEN: "Cold"},
					{Value: "Archive", Label: "存档（读取前需解除冻结）", LabelEN: "Archive (rehydrate before reading)"},
				},
				Help: "新上传文件的访问层。账户默认：沿用存储账户的默认访问层（一般是热）。热：经常读写，存储费最高、读取费最低；" +
					"冷：至少存 30 天、偶尔读取；寒：至少存 90 天、很少读取；存档：最便宜，但文件要先「解除冻结」（数小时）才能读取，不适合挂载浏览。",
				HelpEN: "Access tier for new uploads. Account default keeps the account setting (usually Hot). Hot: frequent access. Cool: kept 30+ days, occasional reads. " +
					"Cold: kept 90+ days, rare reads. Archive: cheapest, but blobs must be rehydrated (hours) before reading."},
			objfs.LinkDomainsField(true),
		}, Links: []string{vfs.LinkCapPublic}}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	// 微软文档建议 blob 名称不要以点结尾（部分客户端与代理会去掉结尾的点）
	return vfs.Features{MaxFileSize: maxBlocks * maxBlockSize, NameMaxLen: 1024, NoTrailingDotSpace: true}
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
	b := &backend{c: c, client: client, now: now, markers: map[string]string{}}
	fs := objfs.New(b, objfs.Options{Label: label, Prefix: c.Prefix, PartSize: 16 << 20, MinPartSize: 1 << 20, MaxParts: maxBlocks,
		MaxObjectSize: maxBlocks * maxBlockSize, MaxLinkExpiry: 7 * 24 * time.Hour})
	fs.SetLinkDomains(c.LinkDomains)
	return fs
}
