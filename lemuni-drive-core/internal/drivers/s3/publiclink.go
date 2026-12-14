package s3

// S3 协议的访问链接（docs/spec.md §8.5）：SigV4 预签名最长 7 天、签名绑定主机，所以只有默认域名能签名；
// 域名只有默认域名（虚拟主机或路径风格跟存储设置一致）+ 手填。公共读判断：桶策略（及桶策略状态）→ 对象 ACL / 桶 ACL。

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/minio/minio-go/v7/pkg/s3utils"
	"github.com/minio/minio-go/v7/pkg/signer"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// MaxPresignExpiry 是 SigV4 预签名地址的最长有效期。
const MaxPresignExpiry = 7 * 24 * time.Hour

// emptySHA256 是空请求体的 SHA-256（签名用）。
const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// allUsersURI 是 S3 ACL 里「所有人（匿名）」组的标识。
const allUsersURI = "http://acs.amazonaws.com/groups/global/AllUsers"

// LinkBackend 在 Backend 上实现 objfs.PublicBackend。单独包一层而不直接给 Backend 加方法：
// 腾讯云 COS 也用 Backend 访问，但 COS 的访问链接用 COS 原生签名、域名也不同，由 cos 驱动自己实现。
type LinkBackend struct {
	*Backend
	// ManualBucketPath 让手填域名上的地址带上桶名（/<桶>/<键>）：账号型存储（s3_account）的手填域名是对整个服务地址的
	// 反向代理 / CDN，对所有存储桶通用；单桶存储（s3）的手填域名指向这个桶，直接拼对象键。
	ManualBucketPath bool

	hc *http.Client

	once sync.Once
	base linkBase
}

var _ objfs.PublicBackend = (*LinkBackend)(nil)

// linkBase 是默认域名：scheme://host + path（路径风格时 path 是 /<桶>，虚拟主机风格时为空）。
type linkBase struct {
	scheme, host, path string
}

// WithPublicLinks 给 S3 后端加上访问链接能力（s3、s3_account 驱动用）。
func WithPublicLinks(b *Backend) *LinkBackend {
	return &LinkBackend{Backend: b, hc: &http.Client{Transport: b.o.Transport, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// defaultBase 算出默认域名。用 minio-go 生成一个预签名地址取主机与路径风格，保证与 PresignURL 生成的地址一致
// （AWS 端点会被 minio-go 换成地域端点、默认端口会被去掉）；地域已知时不连网。
func (l *LinkBackend) defaultBase() linkBase {
	l.once.Do(func() {
		lb := linkBase{scheme: "https", host: l.o.Endpoint}
		if !l.o.Secure {
			lb.scheme = "http"
		}
		if l.o.PathStyle {
			lb.path = "/" + l.o.Bucket
		} else {
			lb.host = l.o.Bucket + "." + lb.host
		}
		if l.o.Region != "" {
			if u, err := l.cli.PresignedGetObject(context.Background(), l.o.Bucket, "probe", time.Minute, nil); err == nil && u.Host != "" {
				lb.scheme, lb.host, lb.path = u.Scheme, u.Host, ""
				if strings.HasPrefix(u.Path, "/"+l.o.Bucket+"/") {
					lb.path = "/" + l.o.Bucket
				}
			}
		}
		lb.host = strings.ToLower(lb.host)
		l.base = lb
	})
	return l.base
}

// LinkDomains 见 objfs.PublicBackend：S3 协议查不到别的域名，只有默认域名。
func (l *LinkBackend) LinkDomains(context.Context) ([]vfs.LinkDomain, []string, []string, error) {
	b := l.defaultBase()
	return []vfs.LinkDomain{{Host: b.host, Scheme: b.scheme, Kind: vfs.LinkDomainDefault, Signable: true, Default: true}}, nil, nil, nil
}

// ObjectURL 见 objfs.PublicBackend。默认域名按存储的寻址方式拼（路径风格带桶名）；手填域名见 ManualBucketPath。
func (l *LinkBackend) ObjectURL(d vfs.LinkDomain, key string) string {
	path := ""
	if b := l.defaultBase(); strings.EqualFold(d.Host, b.host) {
		path = b.path
	} else if l.ManualBucketPath {
		path = "/" + l.o.Bucket
	}
	return d.Scheme + "://" + d.Host + path + "/" + objfs.EscapeKey(key)
}

// PresignURL 见 objfs.PublicBackend：SigV4 签名绑定主机，只能在默认域名上签名。
func (l *LinkBackend) PresignURL(ctx context.Context, d vfs.LinkDomain, key string, expires time.Duration, disposition string) (string, error) {
	if !strings.EqualFold(d.Host, l.defaultBase().host) {
		return "", vfs.Errorf("public_link", "", vfs.ErrInvalidArgument, "S3 协议的签名与域名绑定，只能在默认域名上生成带签名的地址")
	}
	if expires > MaxPresignExpiry {
		return "", vfs.Errorf("public_link", "", vfs.ErrInvalidArgument, "有效期不能超过 7 天")
	}
	return l.Presign(ctx, key, expires, disposition)
}

// MaxPublicExpiry 见 objfs.PublicBackend。
func (l *LinkBackend) MaxPublicExpiry() time.Duration { return MaxPresignExpiry }

// ManualSignable 见 objfs.PublicBackend：SigV4 签名绑定主机。
func (l *LinkBackend) ManualSignable() bool { return false }

// ---------------- 公共读判断 ----------------

type tri int

const (
	unknown tri = iota
	yes
	no
)

// ObjectPublic 见 objfs.PublicBackend。先看桶策略（解析桶策略，判断不了时看桶策略状态），再看对象 ACL（key 为空或
// 查不到时看桶 ACL）。任何一步不支持或没有权限就跳过；两方面都确定不公开才返回 false，否则判断不了返回 nil。
func (l *LinkBackend) ObjectPublic(ctx context.Context, key string) (*bool, string, error) {
	pol := l.policyPublic(ctx, key)
	if pol == yes {
		return boolp(true), "bucket_policy", nil
	}
	acl, src := l.aclPublic(ctx, key)
	if acl == yes {
		return boolp(true), src, nil
	}
	if pol == no && acl == no {
		return boolp(false), src, nil
	}
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	return nil, "", nil
}

func boolp(b bool) *bool { return &b }

// get 发一个带 SigV4 签名的 GET（子资源请求，如 ?acl），返回状态码与响应体（最多 1 MiB）。key 为空表示桶。
func (l *LinkBackend) get(ctx context.Context, key, sub string) (int, []byte) {
	b := l.defaultBase()
	path := b.path + "/" + key
	if key == "" && b.path != "" {
		path = b.path
	}
	u := &url.URL{Scheme: b.scheme, Host: b.host, Path: path, RawPath: s3utils.EncodePath(path), RawQuery: sub}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, nil
	}
	req.Header.Set("X-Amz-Content-Sha256", emptySHA256)
	req = signer.SignV4(*req, l.o.AccessKey, l.o.SecretKey, "", l.o.Region)
	resp, err := l.hc.Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil
	}
	return resp.StatusCode, data
}

// policyPublic：读桶策略自己判断（能精确到对象键）；读不到或判断不了时用 AWS 的 GetBucketPolicyStatus（IsPublic）。
// MinIO 等不支持策略状态的实现只看桶策略。
func (l *LinkBackend) policyPublic(ctx context.Context, key string) tri {
	parsed := unknown
	st, data := l.get(ctx, "", "policy")
	switch {
	case st == http.StatusOK:
		parsed = policyAllowsAnonymousGet(data, l.o.Bucket, key)
	case st == http.StatusNotFound && strings.Contains(string(data), "NoSuchBucketPolicy"):
		parsed = no
	}
	if parsed != unknown {
		return parsed
	}
	if st, data := l.get(ctx, "", "policyStatus"); st == http.StatusOK {
		var ps struct {
			IsPublic string `xml:"IsPublic"`
		}
		if xml.Unmarshal(data, &ps) == nil {
			switch strings.ToLower(strings.TrimSpace(ps.IsPublic)) {
			case "true":
				return yes
			case "false":
				return no
			}
		}
	}
	return unknown
}

// aclPublic：对象 ACL（key 非空）里 AllUsers 有 READ / FULL_CONTROL 即公共读；查不到对象 ACL 或按桶判断时看桶 ACL。
func (l *LinkBackend) aclPublic(ctx context.Context, key string) (tri, string) {
	if key != "" {
		if st, data := l.get(ctx, key, "acl"); st == http.StatusOK {
			if r := aclAllUsersRead(data); r != unknown {
				return r, "object_acl"
			}
		}
	}
	if st, data := l.get(ctx, "", "acl"); st == http.StatusOK {
		if r := aclAllUsersRead(data); r != unknown {
			return r, "bucket_acl"
		}
	}
	return unknown, ""
}

// aclAllUsersRead 解析 AccessControlPolicy：AllUsers 组有 READ 或 FULL_CONTROL 为 yes，否则 no；解析不了为 unknown。
func aclAllUsersRead(data []byte) tri {
	var acp struct {
		XMLName xml.Name `xml:"AccessControlPolicy"`
		Grants  []struct {
			Grantee struct {
				URI string `xml:"URI"`
			} `xml:"Grantee"`
			Permission string `xml:"Permission"`
		} `xml:"AccessControlList>Grant"`
	}
	if xml.Unmarshal(data, &acp) != nil || acp.XMLName.Local != "AccessControlPolicy" {
		return unknown
	}
	for _, g := range acp.Grants {
		if strings.EqualFold(strings.TrimSpace(g.Grantee.URI), allUsersURI) {
			switch strings.ToUpper(g.Permission) {
			case "READ", "FULL_CONTROL":
				return yes
			}
		}
	}
	return no
}

// strList 解析 IAM 策略里「字符串或字符串数组」的字段。
type strList []string

func (s *strList) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*s = []string{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*s = many
	return nil
}

type policyStatement struct {
	Effect       string          `json:"Effect"`
	Principal    json.RawMessage `json:"Principal"`
	NotPrincipal json.RawMessage `json:"NotPrincipal"`
	Action       strList         `json:"Action"`
	NotAction    json.RawMessage `json:"NotAction"`
	Resource     strList         `json:"Resource"`
	NotResource  json.RawMessage `json:"NotResource"`
	Condition    json.RawMessage `json:"Condition"`
}

// policyAllowsAnonymousGet 判断桶策略是否允许匿名读取 key（key 为空表示桶里所有对象）。
// 只认「匿名主体 + GetObject + 资源覆盖 + 无条件」的 Allow；有条件、用了 Not* 写法的语句算判断不了；
// 匿名的无条件 Deny 覆盖 Allow。
func policyAllowsAnonymousGet(data []byte, bucket, key string) tri {
	var doc struct {
		Statement json.RawMessage `json:"Statement"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return unknown
	}
	var sts []policyStatement
	if json.Unmarshal(doc.Statement, &sts) != nil {
		var one policyStatement
		if json.Unmarshal(doc.Statement, &one) != nil {
			return unknown
		}
		sts = []policyStatement{one}
	}
	// key 为空时用字面量 * 代替对象键：只有覆盖整个桶的资源模式（bucket/*、*）能匹配上
	res := "arn:aws:s3:::" + bucket + "/" + key
	if key == "" {
		res = "arn:aws:s3:::" + bucket + "/*"
	}
	allow, unsure := false, false
	for _, s := range sts {
		complexStmt := len(s.NotPrincipal) > 0 || len(s.NotAction) > 0 || len(s.NotResource) > 0
		if complexStmt {
			unsure = true
			continue
		}
		if !anonymousPrincipal(s.Principal) || !anyMatch(s.Action, "s3:GetObject", true) || !anyMatch(s.Resource, res, false) {
			continue
		}
		hasCond := len(s.Condition) > 0 && string(s.Condition) != "{}" && string(s.Condition) != "null"
		switch strings.ToLower(s.Effect) {
		case "deny":
			if !hasCond {
				return no
			}
			unsure = true
		case "allow":
			if hasCond {
				unsure = true
			} else {
				allow = true
			}
		}
	}
	switch {
	case allow && !unsure:
		return yes
	case allow || unsure:
		return unknown
	}
	return no
}

// anonymousPrincipal：Principal 为 "*" 或 {"AWS": "*"}（或数组里含 "*"）。
func anonymousPrincipal(raw json.RawMessage) bool {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s == "*"
	}
	var m map[string]strList
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	for k, v := range m {
		if strings.EqualFold(k, "AWS") {
			for _, x := range v {
				if x == "*" {
					return true
				}
			}
		}
	}
	return false
}

func anyMatch(patterns []string, s string, fold bool) bool {
	for _, p := range patterns {
		if fold {
			if wildMatch(strings.ToLower(p), strings.ToLower(s)) {
				return true
			}
		} else if wildMatch(p, s) {
			return true
		}
	}
	return false
}

// wildMatch 是 IAM 的通配匹配：* 匹配任意串（含空），? 匹配一个字符。
func wildMatch(p, s string) bool {
	pr, sr := []rune(p), []rune(s)
	pi, si, star, mark := 0, 0, -1, 0
	for si < len(sr) {
		switch {
		case pi < len(pr) && (pr[pi] == '?' || pr[pi] == sr[si]):
			pi++
			si++
		case pi < len(pr) && pr[pi] == '*':
			star, mark = pi, si
			pi++
		case star >= 0:
			pi = star + 1
			mark++
			si = mark
		default:
			return false
		}
	}
	for pi < len(pr) && pr[pi] == '*' {
		pi++
	}
	return pi == len(pr)
}
