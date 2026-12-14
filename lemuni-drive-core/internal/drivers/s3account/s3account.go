// Package s3account 是 S3 兼容账号驱动（s3_account）：用一对访问密钥列出账号下的全部存储桶（ListBuckets），
// 根目录第一层是存储桶，进入后复用 s3 驱动的 minio-go 后端与 objfs（docs/drivers/s3_account.md）。
//
// 地域：AWS 一类按地域分端点的服务商（端点模板含 {region}），存储桶地域取 ListBuckets 返回的 BucketRegion，
// 没有时用 GetBucketLocation 查询，再按地域端点访问；R2、MinIO 等单一端点的服务商一律用填写的端点与地域。
package s3account

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/s3utils"
	"github.com/minio/minio-go/v7/pkg/signer"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/objacct"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	driverID = "s3_account"
	label    = "S3 账号"
	// emptySHA256 是空请求体的 SHA-256（签名用）。
	emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	// maxLocationLookups 是列存储桶时最多逐个查询地域的数量（更多时只显示填写的地域，进入存储桶时再查）。
	maxLocationLookups = 64
)

var regionRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Config 是解析后的配置。
type Config struct {
	Provider  string
	Template  string // 服务商端点模板（含 {region} 时按存储桶地域访问）；用户填了端点时为空
	Endpoint  string // host[:port]：列存储桶用的服务地址
	Secure    bool
	Region    string
	AccessKey string
	SecretKey string
	PathStyle bool
	Create    bool
	Account   string
	// LinkDomains 是手填的访问域名（link_domains），对所有存储桶通用，地址拼成 /<桶>/<键>。
	LinkDomains []vfs.LinkDomain
}

// ParseConfig 校验并解析配置（不连网）。
func ParseConfig(c vfs.Config) (Config, error) {
	bad := func(format string, args ...any) (Config, error) {
		return Config{}, vfs.Errorf("config", "", vfs.ErrInvalidConfig, format, args...)
	}
	out := Config{Provider: c.String("provider"), Region: c.String("region"), AccessKey: c.String("access_key"),
		SecretKey: c.Raw("secret_key"), Create: c.Bool("allow_create_bucket", false), Account: c.String("account"), Secure: true}
	if out.Provider == "" {
		out.Provider = "aws"
	}
	pr, ok := s3.PresetByID(out.Provider)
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
		if strings.Contains(pr.Endpoint, "{region}") {
			out.Template = pr.Endpoint
		}
	}
	host, secure, err := s3.ParseEndpoint(ep)
	if err != nil {
		return Config{}, err
	}
	out.Endpoint, out.Secure = host, secure
	if out.AccessKey == "" || out.SecretKey == "" {
		return bad("请填写 Access Key 和 Secret Key")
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
	return out, nil
}

type driver struct{}

func init() { vfs.Register(driver{}) }

// Fields 返回 s3_account 的配置字段。
func Fields() []vfs.Field {
	var out []vfs.Field
	for _, f := range s3.Fields() {
		switch f.Key {
		case "bucket", "prefix", "storage_class":
			continue
		case "access_key":
			f.Help = "访问密钥 ID（Access Key ID），在服务商控制台的访问密钥 / API 密钥页面创建。这个密钥需要有列出存储桶（ListBuckets / ListAllMyBuckets）的权限，" +
				"能看到哪些存储桶、能读写哪些由密钥的授权决定；建议用专门的子账号密钥，只授权需要的存储桶。"
			f.HelpEN = "Access key ID from the provider's access keys page. The key needs permission to list buckets (ListAllMyBuckets); " +
				"which buckets are visible and writable depends on its policy. A dedicated sub-account key is recommended."
		case "region":
			f.Help = "列出存储桶时签名用的地域，留空用服务商默认地域。按地域分端点的服务商（如 Amazon S3）会自动识别每个存储桶的地域，按它的地域端点访问；" +
				"R2、MinIO 等单一端点的服务商所有存储桶都用这个地域。"
			f.HelpEN = "Region used to sign the bucket listing; empty means the provider default. For regional providers such as Amazon S3 each bucket's region is detected " +
				"and its regional endpoint is used; single-endpoint providers such as R2 or MinIO use this region for all buckets."
		case "link_domains":
			f.Help = "生成访问链接时可选的域名，每行一个，例如 files.example.com。适用于自己配置了 CDN 或反向代理指向整个服务地址的情况，" +
				"对所有存储桶通用，地址拼成 https://域名/桶名/对象。S3 协议的签名与域名绑定，这些域名上只能生成不带签名的公开地址。"
			f.HelpEN = "Extra domains offered when creating access links, one per line, e.g. files.example.com, for your own CDN or reverse proxy in front of the whole endpoint. " +
				"They apply to all buckets as https://domain/bucket/key. S3 signatures are bound to the host, so only unsigned public links can use these domains."
		}
		out = append(out, f)
	}
	return append(out,
		vfs.Field{Key: "allow_create_bucket", Label: "允许新建存储桶", LabelEN: "Allow creating buckets", Type: "bool", Default: false, Advanced: true,
			Help:   "打开后在根目录新建文件夹就是新建存储桶（建在上面的地域，名称需符合 S3 规则：3~63 位小写字母、数字、- 与 .）。默认关闭，防止误建。删除存储桶始终要到控制台操作。",
			HelpEN: "When on, creating a folder at the root creates a bucket in the region above (3-63 lowercase letters, digits, hyphens and dots). Off by default. Buckets can only be deleted in the provider console."},
		vfs.Field{Key: "account", Label: "账号", LabelEN: "Account", Type: "text", FromAuth: true,
			Help:   "列出存储桶时服务端返回的账号显示名或 ID，自动填写，只用于界面显示。",
			HelpEN: "Account display name or ID returned when listing buckets; filled in automatically and only used for display."},
	)
}

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: driverID, Name: "S3 兼容账号（全部存储桶）", NameEN: "S3 Compatible account (all buckets)", Group: "object",
		Network: true, Icon: "s3", Fields: Fields(), AccountField: "account", BucketRoot: true, Links: []string{vfs.LinkCapPublic}}
}

func (driver) Features(cfg vfs.Config) vfs.Features {
	return vfs.Features{MaxFileSize: 5 << 40, NameMaxLen: 1024}
}

func (driver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	c, err := ParseConfig(cfg)
	if err != nil {
		return nil, err
	}
	svc, err := newService(c, deps)
	if err != nil {
		return nil, err
	}
	return objacct.New(svc, objacct.Options{Label: label, AllowCreateBucket: c.Create, AccountKey: "account", Account: c.Account,
		SaveConfig: deps.SaveConfig, Log: deps.Log}), nil
}

// ---------------- 账号级后端 ----------------

type service struct {
	c    Config
	rt   http.RoundTripper
	hc   *http.Client
	base *s3.Backend // 列存储桶与查地域用（不绑定存储桶，地域留空让 minio-go 去问）

	mu      sync.Mutex
	regions map[string]string
}

func newService(c Config, deps vfs.Deps) (*service, error) {
	rt, err := s3.TransportFrom(deps)
	if err != nil {
		return nil, err
	}
	base, err := s3.NewBackend(s3.BackendOptions{Label: label, Endpoint: c.Endpoint, Secure: c.Secure, AccessKey: c.AccessKey,
		SecretKey: c.SecretKey, PathStyle: c.PathStyle, Transport: rt})
	if err != nil {
		return nil, err
	}
	return &service{c: c, rt: rt, hc: &http.Client{Transport: rt, Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		base: base, regions: map[string]string{}}, nil
}

type listResult struct {
	Owner struct {
		ID          string `xml:"ID"`
		DisplayName string `xml:"DisplayName"`
	} `xml:"Owner"`
	Buckets []struct {
		Name         string `xml:"Name"`
		CreationDate string `xml:"CreationDate"`
		BucketRegion string `xml:"BucketRegion"`
	} `xml:"Buckets>Bucket"`
	ContinuationToken string `xml:"ContinuationToken"`
}

func (s *service) scheme() string {
	if s.c.Secure {
		return "https"
	}
	return "http"
}

// listPage 发一次 ListBuckets（GET Service）。AWS 支持 max-buckets / continuation-token 分页与 BucketRegion；
// 其他实现忽略这两个参数、一次返回全部。
func (s *service) listPage(ctx context.Context, token string) (*listResult, error) {
	q := url.Values{}
	if s.c.Provider == "aws" {
		q.Set("max-buckets", "1000")
		if token != "" {
			q.Set("continuation-token", token)
		}
	}
	u := s.scheme() + "://" + s.c.Endpoint + "/"
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var resp *http.Response
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, vfs.Errorf("list", "/", vfs.ErrInvalidConfig, "%s 服务地址不正确", label)
		}
		req.Header.Set("X-Amz-Content-Sha256", emptySHA256)
		req = signer.SignV4(*req, s.c.AccessKey, s.c.SecretKey, "", s.c.Region)
		resp, err = s.hc.Do(req)
		if err == nil && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
			break
		}
		if err == nil && attempt >= 4 {
			break
		}
		if err != nil && (ctx.Err() != nil || attempt >= 4) {
			return nil, s.base.Classify(ctx, err)
		}
		if err == nil {
			resp.Body.Close()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(200<<attempt) * time.Millisecond):
		}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, s.base.Classify(ctx, err)
	}
	if resp.StatusCode != http.StatusOK {
		er := minio.ErrorResponse{StatusCode: resp.StatusCode}
		_ = xml.Unmarshal(data, &er)
		if er.Code == "" && resp.StatusCode >= 300 && resp.StatusCode < 400 {
			er.Code = "PermanentRedirect"
		}
		return nil, s.base.Classify(ctx, er)
	}
	var out listResult
	if err := xml.Unmarshal(data, &out); err != nil {
		return nil, vfs.Errorf("list", "/", vfs.ErrUnavailable, "%s 返回的存储桶列表无法解析", label)
	}
	return &out, nil
}

// ListBuckets 见 objacct.Service。
func (s *service) ListBuckets(ctx context.Context) ([]objacct.Bucket, string, error) {
	var out []objacct.Bucket
	account := ""
	token := ""
	for page := 0; page < 100; page++ {
		r, err := s.listPage(ctx, token)
		if err != nil {
			return nil, "", err
		}
		if account == "" {
			account = r.Owner.DisplayName
			if account == "" {
				account = r.Owner.ID
			}
		}
		for _, b := range r.Buckets {
			ct, _ := time.Parse(time.RFC3339, b.CreationDate)
			out = append(out, objacct.Bucket{Name: b.Name, Region: b.BucketRegion, Created: ct})
		}
		if r.ContinuationToken == "" || r.ContinuationToken == token {
			break
		}
		token = r.ContinuationToken
	}
	s.fillRegions(ctx, out)
	return out, account, nil
}

// fillRegions 补上存储桶地域：单一端点的服务商用填写的地域；按地域分端点的查 GetBucketLocation（有缓存，失败时留空）。
func (s *service) fillRegions(ctx context.Context, bs []objacct.Bucket) {
	if s.c.Template == "" {
		for i := range bs {
			if bs[i].Region == "" {
				bs[i].Region = s.c.Region
			}
		}
		return
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	n := 0
	for i := range bs {
		if bs[i].Region != "" {
			s.mu.Lock()
			s.regions[bs[i].Name] = bs[i].Region
			s.mu.Unlock()
			continue
		}
		s.mu.Lock()
		r, ok := s.regions[bs[i].Name]
		s.mu.Unlock()
		if ok {
			bs[i].Region = r
			continue
		}
		if n >= maxLocationLookups {
			continue
		}
		n++
		wg.Add(1)
		go func(b *objacct.Bucket) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if r, err := s.location(ctx, b.Name); err == nil {
				b.Region = r
			}
		}(&bs[i])
	}
	wg.Wait()
}

// location 查询存储桶地域（GetBucketLocation；空值按 S3 约定是 us-east-1）。
func (s *service) location(ctx context.Context, name string) (string, error) {
	s.mu.Lock()
	r, ok := s.regions[name]
	s.mu.Unlock()
	if ok {
		return r, nil
	}
	r, err := s.base.Client().GetBucketLocation(ctx, name)
	if err != nil {
		return "", s.base.Classify(ctx, err)
	}
	if r == "" {
		r = "us-east-1"
	}
	s.mu.Lock()
	s.regions[name] = r
	s.mu.Unlock()
	return r, nil
}

// OpenBucket 见 objacct.Service。
func (s *service) OpenBucket(ctx context.Context, b objacct.Bucket) (*objfs.FS, error) {
	region, endpoint := s.c.Region, s.c.Endpoint
	if s.c.Template != "" {
		r := b.Region
		if r == "" {
			var err error
			if r, err = s.location(ctx, b.Name); err != nil {
				return nil, err
			}
		}
		if !regionRe.MatchString(r) {
			return nil, vfs.Errorf("open", "/"+b.Name, vfs.ErrUnavailable, "存储桶「%s」的地域「%s」无法识别", b.Name, r)
		}
		region, endpoint = r, strings.ReplaceAll(s.c.Template, "{region}", r)
	} else if b.Region != "" && regionRe.MatchString(b.Region) {
		region = b.Region
	}
	be, err := s3.NewBackend(s3.BackendOptions{Label: "S3", Endpoint: endpoint, Secure: s.c.Secure, Region: region, Bucket: b.Name,
		AccessKey: s.c.AccessKey, SecretKey: s.c.SecretKey, PathStyle: s.c.PathStyle, Transport: s.rt})
	if err != nil {
		return nil, err
	}
	lb := s3.WithPublicLinks(be)
	lb.ManualBucketPath = true
	fs := objfs.New(lb, s3.FSOptions("S3", ""))
	fs.SetLinkDomains(s.c.LinkDomains)
	return fs, nil
}

// CreateBucket 见 objacct.Service：在配置的地域新建存储桶。
func (s *service) CreateBucket(ctx context.Context, name string) (objacct.Bucket, error) {
	if err := s3utils.CheckValidBucketNameStrict(name); err != nil {
		return objacct.Bucket{}, vfs.Errorf("mkdir", "/"+name, vfs.ErrInvalidPath,
			"存储桶名称「%s」不正确：3~63 位小写字母、数字、- 与 .，以字母或数字开头和结尾", name)
	}
	cli := s.base.Client()
	err := cli.MakeBucket(ctx, name, minio.MakeBucketOptions{Region: s.c.Region})
	if err != nil {
		var er minio.ErrorResponse
		if errors.As(err, &er) && (er.Code == "BucketAlreadyOwnedByYou") {
			err = nil
		} else if errors.As(err, &er) && er.Code == "BucketAlreadyExists" {
			return objacct.Bucket{}, vfs.Errorf("mkdir", "/"+name, vfs.ErrExist, "存储桶名称「%s」已被别人占用（存储桶名称全局唯一）", name)
		}
		if err != nil {
			return objacct.Bucket{}, s.base.Classify(ctx, err)
		}
	}
	s.mu.Lock()
	s.regions[name] = s.c.Region
	s.mu.Unlock()
	return objacct.Bucket{Name: name, Region: s.c.Region, Created: time.Now().UTC()}, nil
}
