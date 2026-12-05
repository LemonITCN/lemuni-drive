// Package cosaccount 是腾讯云账号驱动（cos_account）：用账号（或子账号）的 API 密钥列出账号下全部地域的存储桶
// （GET Service，service.cos.<域名>），根目录第一层是存储桶，进入后按存储桶所在地域的默认域名
// <桶>.cos.<地域>.<域名> 访问（域名默认 tencentcos.cn），复用 cos 驱动同样的 S3 兼容后端（minio-go + objfs，SigV4，ListObjects V1）。
//
// GET Service 用 COS 原生签名（q-sign-algorithm=sha1，腾讯云文档「请求签名」436/7778），只签 host 头；
// 接口说明见腾讯云文档「GET Service（List Buckets）」436/8291（2026-12 查证）。
// 扫码登录腾讯云账号的调研结论见 docs/drivers/cos_account.md（没有对第三方开放的方式，不实现）。
package cosaccount

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/cos"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/objacct"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	driverID = "cos_account"
	label    = "腾讯云账号"
	// signTTL 是 GET Service 签名的有效期。
	signTTL = 10 * time.Minute
)

var (
	regionRe = regexp.MustCompile(`^[a-z]{2,}(-[a-z0-9]+)+$`)
	bucketRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,48}-([0-9]{5,})$`)
	uinRe    = regexp.MustCompile(`uin/([0-9]+)`)
)

// Config 是解析后的配置。
type Config struct {
	SecretID     string
	SecretKey    string
	Create       bool
	CreateRegion string
	Account      string
	// Domain 是域名后缀：默认 tencentcos.cn，可在高级选项改回 myqcloud.com（见 cos.Domain）。
	Domain string
}

// ParseConfig 校验并解析配置（不连网）。
func ParseConfig(c vfs.Config) (Config, error) {
	out := Config{SecretID: c.String("secret_id"), SecretKey: c.Raw("secret_key"), Create: c.Bool("allow_create_bucket", false),
		CreateRegion: c.String("create_region"), Account: c.String("account"), Domain: cos.Domain(c)}
	if out.SecretID == "" || out.SecretKey == "" {
		return Config{}, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "请填写 SecretId 和 SecretKey")
	}
	if out.Create {
		if out.CreateRegion == "" {
			out.CreateRegion = "ap-guangzhou"
		}
		if !regionRe.MatchString(out.CreateRegion) {
			return Config{}, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "新建存储桶的地域「%s」不正确，应类似 ap-guangzhou、ap-shanghai", out.CreateRegion)
		}
	}
	return out, nil
}

type driver struct{}

func init() { vfs.Register(driver{}) }

func (driver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: driverID, Name: "腾讯云账号（全部存储桶）", NameEN: "Tencent Cloud account (all buckets)", Group: "object",
		Network: true, Icon: "cos", AccountField: "account", BucketRoot: true,
		Fields: []vfs.Field{
			{Key: "secret_id", Label: "SecretId", LabelEN: "SecretId", Type: "text", Required: true,
				Help: "腾讯云控制台 → 访问管理 → API 密钥管理里的 SecretId。主账号密钥能看到全部存储桶；子账号密钥需要有「列出存储桶」（cos:GetService）权限，" +
					"能看到、能读写哪些存储桶由子账号的授权决定。建议新建只授权 COS 的子账号，用它的密钥。",
				HelpEN: "SecretId from Tencent Cloud console → Cloud Access Management → API keys. A root key sees every bucket; a sub-account key needs " +
					"cos:GetService and sees what its policy allows. A dedicated sub-account limited to COS is recommended."},
			{Key: "secret_key", Label: "SecretKey", LabelEN: "SecretKey", Type: "password", Required: true, Secret: true,
				Help:   "与 SecretId 配对的 SecretKey，同样在 API 密钥管理里查看。加密保存在本机。",
				HelpEN: "The SecretKey paired with the SecretId, from the same API keys page. Stored encrypted."},
			{Key: "domain", Label: "访问域名", LabelEN: "Domain", Type: "select", Default: "tencentcos.cn", Advanced: true, Endpoint: true,
				Options: []vfs.Option{
					{Value: "tencentcos.cn", Label: "tencentcos.cn（推荐）", LabelEN: "tencentcos.cn (recommended)"},
					{Value: "myqcloud.com", Label: "myqcloud.com（旧域名）", LabelEN: "myqcloud.com (legacy)"},
				},
				Help:   "腾讯云 COS 的默认访问域名。tencentcos.cn 是腾讯云的新域名，全部地域可用；部分网络下旧域名 myqcloud.com 返回的证书已过期或不匹配，会连不上，所以默认用新域名。只有确有需要（如内网专线只放行旧域名）时才改回旧域名。",
				HelpEN: "Default COS domain. tencentcos.cn is Tencent Cloud's newer domain and works in every region; on some networks the legacy myqcloud.com returns an expired or mismatched certificate and cannot be reached. Switch back only if your network allows just the legacy domain."},
			{Key: "allow_create_bucket", Label: "允许新建存储桶", LabelEN: "Allow creating buckets", Type: "bool", Default: false, Advanced: true,
				Help: "打开后在根目录新建文件夹就是新建存储桶，名称必须是「名称-APPID」（如 backup-1250000000），建在下面的地域。" +
					"默认关闭，防止误建；删除存储桶始终要到控制台操作。",
				HelpEN: "When on, creating a folder at the root creates a bucket named name-APPID (for example backup-1250000000) in the region below. " +
					"Off by default. Buckets can only be deleted in the console."},
			{Key: "create_region", Label: "新建存储桶的地域", LabelEN: "Region for new buckets", Type: "text", Advanced: true, Placeholder: "ap-guangzhou",
				ShowIf: map[string]any{"allow_create_bucket": true},
				Help:   "新建存储桶所在地域的代码，如 ap-beijing、ap-shanghai、ap-guangzhou；留空为 ap-guangzhou。已有的存储桶地域自动识别，不受它影响。",
				HelpEN: "Region code for new buckets, such as ap-beijing, ap-shanghai or ap-guangzhou; empty means ap-guangzhou. Existing buckets are detected automatically."},
			{Key: "account", Label: "账号", LabelEN: "Account", Type: "text", FromAuth: true,
				Help:   "列出存储桶时腾讯云返回的主账号 ID（UIN），自动填写，只用于界面显示。",
				HelpEN: "Root account ID (UIN) returned when listing buckets; filled in automatically and only used for display."},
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
	svc, err := newService(c, deps)
	if err != nil {
		return nil, err
	}
	return objacct.New(svc, objacct.Options{Label: label, AllowCreateBucket: c.Create, AccountKey: "account", Account: c.Account,
		SaveConfig: deps.SaveConfig, Log: deps.Log}), nil
}

// ---------------- 账号级后端 ----------------

type service struct {
	c   Config
	rt  http.RoundTripper
	hc  *http.Client
	now func() time.Time

	mu    sync.Mutex
	appID string // 从已有存储桶名里得到的 APPID（建桶时提示用）
}

func newService(c Config, deps vfs.Deps) (*service, error) {
	rt, err := s3.TransportFrom(deps)
	if err != nil {
		return nil, err
	}
	return &service{c: c, rt: rt, now: time.Now, hc: &http.Client{Transport: rt, Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// cosEncode 按 COS 签名规则做 URL 编码：除 A-Z a-z 0-9 - _ . ~ 以外全部 %XX（大写十六进制）。
func cosEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteString("%" + strings.ToUpper(hex.EncodeToString([]byte{c})))
	}
	return b.String()
}

// canonical 把键值对按 COS 规则排成「键列表」与「键=值&…」。
func canonical(kv map[string]string) (list, joined string) {
	type pair struct{ k, v string }
	ps := make([]pair, 0, len(kv))
	for k, v := range kv {
		ps = append(ps, pair{strings.ToLower(cosEncode(k)), cosEncode(v)})
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].k < ps[j].k })
	keys, items := make([]string, len(ps)), make([]string, len(ps))
	for i, p := range ps {
		keys[i], items[i] = p.k, p.k+"="+p.v
	}
	return strings.Join(keys, ";"), strings.Join(items, "&")
}

func hmacSHA1Hex(key, data string) string {
	m := hmac.New(sha1.New, []byte(key))
	m.Write([]byte(data))
	return hex.EncodeToString(m.Sum(nil))
}

// Sign 计算 COS 原生签名的 Authorization 头（腾讯云文档 436/7778）：SignKey = HMAC-SHA1(SecretKey, KeyTime)，
// HttpString = 小写方法\n路径\n参数\n头部\n，StringToSign = sha1\nKeyTime\nSHA1(HttpString)\n，
// Signature = HMAC-SHA1(SignKey 的十六进制串, StringToSign)。
func Sign(secretID, secretKey, method, path string, query url.Values, headers map[string]string, start time.Time, ttl time.Duration) string {
	keyTime := strconv.FormatInt(start.Unix(), 10) + ";" + strconv.FormatInt(start.Add(ttl).Unix(), 10)
	qm := map[string]string{}
	for k, vs := range query {
		v := ""
		if len(vs) > 0 {
			v = vs[0]
		}
		qm[k] = v
	}
	paramList, params := canonical(qm)
	headerList, hdrs := canonical(headers)
	httpString := strings.ToLower(method) + "\n" + path + "\n" + params + "\n" + hdrs + "\n"
	sum := sha1.Sum([]byte(httpString))
	stringToSign := "sha1\n" + keyTime + "\n" + hex.EncodeToString(sum[:]) + "\n"
	signKey := hmacSHA1Hex(secretKey, keyTime)
	sig := hmacSHA1Hex(signKey, stringToSign)
	return "q-sign-algorithm=sha1&q-ak=" + secretID + "&q-sign-time=" + keyTime + "&q-key-time=" + keyTime +
		"&q-header-list=" + headerList + "&q-url-param-list=" + paramList + "&q-signature=" + sig
}

type serviceResult struct {
	Owner struct {
		ID          string `xml:"ID"`
		DisplayName string `xml:"DisplayName"`
	} `xml:"Owner"`
	IsTruncated bool   `xml:"IsTruncated"`
	NextMarker  string `xml:"NextMarker"`
	Buckets     []struct {
		Name         string `xml:"Name"`
		Location     string `xml:"Location"`
		CreationDate string `xml:"CreationDate"`
	} `xml:"Buckets>Bucket"`
}

type cosError struct {
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

// classify 把 GET Service 的错误归类（说明里不含密钥与签名）。
func classify(status int, e cosError) error {
	mk := func(kind error, msg string) error { return &vfs.Error{Op: label, Kind: kind, Message: msg} }
	switch e.Code {
	case "InvalidAccessKeyId", "InvalidSecretId", "AccessKeyNotExist":
		return mk(vfs.ErrAuthExpired, "SecretId 不存在或已停用")
	case "SignatureDoesNotMatch":
		return mk(vfs.ErrAuthExpired, "SecretKey 不正确")
	case "ExpiredToken", "InvalidToken":
		return mk(vfs.ErrAuthExpired, "访问凭据已过期")
	case "AccessDenied":
		return mk(vfs.ErrPermission, "没有列出存储桶的权限：子账号需要授权 cos:GetService")
	case "RequestTimeTooSkewed":
		return mk(vfs.ErrInvalidConfig, "本机时间与腾讯云相差太大，请校准系统时间")
	case "SlowDown", "TooManyRequests":
		return &vfs.Error{Op: label, Kind: vfs.ErrRateLimited, Message: "请求太频繁，被腾讯云限流", Retry: 5 * time.Second}
	}
	msg := e.Message
	if len(msg) > 200 {
		msg = msg[:200]
	}
	switch {
	case status == http.StatusForbidden:
		return mk(vfs.ErrPermission, "没有权限："+msg)
	case status == http.StatusTooManyRequests:
		return &vfs.Error{Op: label, Kind: vfs.ErrRateLimited, Message: "请求太频繁，被腾讯云限流", Retry: 5 * time.Second}
	case status >= 500:
		return &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "腾讯云暂时不可用：" + msg, Retry: 5 * time.Second}
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	return mk(nil, "列出存储桶失败："+msg)
}

func netErr(ctx context.Context, err error) error {
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	var ne net.Error
	msg := "网络错误"
	if errors.As(err, &ne) && ne.Timeout() {
		msg = "连接超时"
	}
	return &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "连接腾讯云失败：" + msg}
}

func (s *service) servicePage(ctx context.Context, marker string) (*serviceResult, error) {
	q := url.Values{}
	if marker != "" {
		q.Set("marker", marker)
	}
	host := "service.cos." + s.c.Domain
	u := "https://" + host + "/"
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var resp *http.Response
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", Sign(s.c.SecretID, s.c.SecretKey, http.MethodGet, "/", q, map[string]string{"host": host},
			s.now().Add(-time.Minute), signTTL))
		resp, err = s.hc.Do(req)
		if err != nil {
			if ctx.Err() != nil || attempt >= 4 {
				return nil, netErr(ctx, err)
			}
		} else if (resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests) || attempt >= 4 {
			break
		} else {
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
		return nil, netErr(ctx, err)
	}
	if resp.StatusCode != http.StatusOK {
		var e cosError
		_ = xml.Unmarshal(data, &e)
		return nil, classify(resp.StatusCode, e)
	}
	var out serviceResult
	if err := xml.Unmarshal(data, &out); err != nil {
		return nil, &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "腾讯云返回的存储桶列表无法解析"}
	}
	return &out, nil
}

// ListBuckets 见 objacct.Service：GET Service 列出全部地域的存储桶（按 NextMarker 翻页）。
func (s *service) ListBuckets(ctx context.Context) ([]objacct.Bucket, string, error) {
	var out []objacct.Bucket
	account := ""
	marker := ""
	for page := 0; page < 100; page++ {
		r, err := s.servicePage(ctx, marker)
		if err != nil {
			return nil, "", err
		}
		if account == "" {
			account = r.Owner.DisplayName
			if m := uinRe.FindStringSubmatch(r.Owner.ID); account == "" && m != nil {
				account = m[1]
			}
		}
		for _, b := range r.Buckets {
			ct, _ := time.Parse(time.RFC3339, b.CreationDate)
			out = append(out, objacct.Bucket{Name: b.Name, Region: b.Location, Created: ct})
			if m := bucketRe.FindStringSubmatch(b.Name); m != nil {
				s.mu.Lock()
				s.appID = m[1]
				s.mu.Unlock()
			}
		}
		if !r.IsTruncated || r.NextMarker == "" || r.NextMarker == marker {
			break
		}
		marker = r.NextMarker
	}
	return out, account, nil
}

func (s *service) backend(name, region string) (*s3.Backend, error) {
	return s3.NewBackend(s3.BackendOptions{Label: "腾讯云 COS", Endpoint: "cos." + region + "." + s.c.Domain, Secure: true, Region: region,
		Bucket: name, AccessKey: s.c.SecretID, SecretKey: s.c.SecretKey, PathStyle: false, ListV1: true, Transport: s.rt})
}

// OpenBucket 见 objacct.Service：按存储桶所在地域的默认域名访问（与 cos 驱动相同）。
func (s *service) OpenBucket(ctx context.Context, b objacct.Bucket) (*objfs.FS, error) {
	if !regionRe.MatchString(b.Region) {
		return nil, vfs.Errorf("open", "/"+b.Name, vfs.ErrUnavailable, "存储桶「%s」的地域「%s」无法识别", b.Name, b.Region)
	}
	be, err := s.backend(b.Name, b.Region)
	if err != nil {
		return nil, err
	}
	o := s3.FSOptions("腾讯云 COS", "")
	o.MaxObjectSize = 48800 << 30
	return objfs.New(be, o), nil
}

// CreateBucket 见 objacct.Service：在 create_region 新建存储桶（名称必须带 APPID）。
func (s *service) CreateBucket(ctx context.Context, name string) (objacct.Bucket, error) {
	if !bucketRe.MatchString(name) {
		s.mu.Lock()
		app := s.appID
		s.mu.Unlock()
		example := "backup-1250000000"
		if app != "" {
			example = "backup-" + app
		}
		return objacct.Bucket{}, vfs.Errorf("mkdir", "/"+name, vfs.ErrInvalidPath,
			"存储桶名称「%s」不正确：必须是「名称-APPID」，名称为小写字母、数字与 -，例如 %s", name, example)
	}
	be, err := s.backend(name, s.c.CreateRegion)
	if err != nil {
		return objacct.Bucket{}, err
	}
	if err := be.Client().MakeBucket(ctx, name, minio.MakeBucketOptions{Region: s.c.CreateRegion}); err != nil {
		var er minio.ErrorResponse
		if errors.As(err, &er) && er.Code == "BucketAlreadyOwnedByYou" {
			return objacct.Bucket{Name: name, Region: s.c.CreateRegion, Created: time.Now().UTC()}, nil
		}
		if errors.As(err, &er) && er.Code == "BucketAlreadyExists" {
			return objacct.Bucket{}, vfs.Errorf("mkdir", "/"+name, vfs.ErrExist, "存储桶「%s」已存在", name)
		}
		return objacct.Bucket{}, be.Classify(ctx, err)
	}
	return objacct.Bucket{Name: name, Region: s.c.CreateRegion, Created: time.Now().UTC()}, nil
}
