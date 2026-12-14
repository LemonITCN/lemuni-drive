package oss

// 访问链接（docs/spec.md §8.5）：backend 实现 objfs.PublicBackend。
// 依据阿里云文档（2026-12 查证）：
//   - 「在 URL 中包含签名（V1）」：OSSAccessKeyId、Expires（Unix 秒）、Signature；
//     待签字符串 = GET \n Content-MD5 \n Content-Type \n Expires \n CanonicalizedOSSHeaders + CanonicalizedResource，
//     CanonicalizedResource 为 /bucket/key（键不编码），response-* 等子资源按名称排序后以 ?k=v&k=v 接在后面（值不编码）；
//     签名 = base64(HMAC-SHA1(AccessKeySecret, 待签字符串))。签名与 Host 无关，CNAME、传输加速域名都能用，有效期不设上限。
//   - GetBucketTransferAcceleration（GET /?transferAcceleration）、ListCname（GET /?cname）、GetBucketAcl（GET /?acl）、
//     GetObjectACL（GET /<key>?objectAcl）、GetBucketPolicy（GET /?policy）、GetBucketPublicAccessBlock（GET /?publicAccessBlock）。
//   - CDN OpenAPI（RPC 风格，https://cdn.aliyuncs.com）DescribeUserDomains（Version 2018-05-10），
//     签名：按参数名排序、RFC 3986 编码后拼成规范查询串，待签字符串 = GET&%2F&编码(规范查询串)，
//     Signature = base64(HMAC-SHA1(AccessKeySecret + "&", 待签字符串))。

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var _ objfs.PublicBackend = (*backend)(nil)

// linkCacheTTL 是域名列表的缓存时间。
const linkCacheTTL = 5 * time.Minute

// publicMemoTTL 是权限判断附带提示的保留时间（PublicWarnings 在同一次 PublicLinkInfo 里紧接着取）。
const publicMemoTTL = 30 * time.Second

const defaultCDNBase = "https://cdn.aliyuncs.com"

type publicMemo struct {
	at           time.Time
	warn, warnEN []string // 中文、英文
}

type linkState struct {
	mu      sync.Mutex
	at      time.Time
	domains []vfs.LinkDomain
	warn    []string
	warnEN  []string
	memo    map[string]publicMemo
}

// ---------------- V1 签名 ----------------

// v1StringToSign 拼 V1 待签字符串。ossHeaders 的键必须是小写的 x-oss-*。
func v1StringToSign(verb, contentMD5, contentType, dateOrExpires string, ossHeaders map[string]string, resource string) string {
	names := make([]string, 0, len(ossHeaders))
	for k := range ossHeaders {
		names = append(names, k)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString(verb + "\n" + contentMD5 + "\n" + contentType + "\n" + dateOrExpires + "\n")
	for _, k := range names {
		b.WriteString(k + ":" + strings.TrimSpace(ossHeaders[k]) + "\n")
	}
	b.WriteString(resource)
	return b.String()
}

func hmacSHA1(key, data string) []byte {
	m := hmac.New(sha1.New, []byte(key))
	m.Write([]byte(data))
	return m.Sum(nil)
}

func signV1(secret, sts string) string {
	return base64.StdEncoding.EncodeToString(hmacSHA1(secret, sts))
}

// v1Resource 是 CanonicalizedResource：/bucket/key，子资源按名称排序（值原样，不编码）。
func v1Resource(bucket, key string, sub map[string]string) string {
	r := "/" + bucket + "/" + key
	if len(sub) == 0 {
		return r
	}
	names := make([]string, 0, len(sub))
	for k := range sub {
		names = append(names, k)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, k := range names {
		if sub[k] == "" {
			parts[i] = k
		} else {
			parts[i] = k + "=" + sub[k]
		}
	}
	return r + "?" + strings.Join(parts, "&")
}

// PresignURL 见 objfs.PublicBackend：V1 签名的 GET 地址，任何域名都能签。
func (b *backend) PresignURL(ctx context.Context, d vfs.LinkDomain, key string, expires time.Duration, disposition string) (string, error) {
	exp := strconv.FormatInt(b.s.now().Add(expires).Unix(), 10)
	sub := map[string]string{}
	if disposition != "" {
		sub["response-content-disposition"] = disposition
	}
	sig := signV1(b.s.sk, v1StringToSign(http.MethodGet, "", "", exp, nil, v1Resource(b.s.bucket, key, sub)))
	u := d.Scheme + "://" + d.Host + "/" + uriEncode(key, true) +
		"?OSSAccessKeyId=" + uriEncode(b.s.ak, false) + "&Expires=" + exp + "&Signature=" + uriEncode(sig, false)
	if disposition != "" {
		u += "&response-content-disposition=" + uriEncode(disposition, false)
	}
	return u, nil
}

// ObjectURL 见 objfs.PublicBackend。
func (b *backend) ObjectURL(d vfs.LinkDomain, key string) string {
	return d.Scheme + "://" + d.Host + "/" + objfs.EscapeKey(key)
}

// MaxPublicExpiry 见 objfs.PublicBackend：V1 签名不设上限。
func (b *backend) MaxPublicExpiry() time.Duration { return 0 }

// ManualSignable 见 objfs.PublicBackend：V1 签名与 Host 无关。
func (b *backend) ManualSignable() bool { return true }

// ---------------- 域名 ----------------

func (b *backend) publicHost() string { return b.s.bucket + ".oss-" + b.s.region + ".aliyuncs.com" }
func (b *backend) internalHost() string {
	return b.s.bucket + ".oss-" + b.s.region + "-internal.aliyuncs.com"
}

// LinkDomains 见 objfs.PublicBackend。默认域名跟存储设置（内网访问时默认给外网域名，内网域名排在后面并说明）；
// 再查传输加速、CNAME、CDN 加速域名。查不到的写进 warnings。结果缓存 5 分钟（有临时性失败时不缓存）。
func (b *backend) LinkDomains(ctx context.Context) ([]vfs.LinkDomain, []string, []string, error) {
	b.link.mu.Lock()
	if b.link.domains != nil && time.Since(b.link.at) < linkCacheTTL {
		ds := append([]vfs.LinkDomain(nil), b.link.domains...)
		w, we := append([]string(nil), b.link.warn...), append([]string(nil), b.link.warnEN...)
		b.link.mu.Unlock()
		return ds, w, we, nil
	}
	b.link.mu.Unlock()

	var ds []vfs.LinkDomain
	host := strings.ToLower(b.host)
	if host == b.internalHost() {
		ds = append(ds,
			vfs.LinkDomain{Host: b.publicHost(), Scheme: "https", Kind: vfs.LinkDomainDefault, Signable: true, Default: true,
				Note:   "存储设置用的是内网域名，给别人的地址默认用外网域名",
				NoteEN: "This storage uses the internal endpoint; links for others default to the public endpoint"},
			vfs.LinkDomain{Host: b.host, Scheme: b.scheme, Kind: vfs.LinkDomainDefault, Signable: true,
				Note:   "内网域名：只有同地域的阿里云 ECS 等内网环境能访问，不适合发给别人",
				NoteEN: "Internal endpoint: only reachable from the same region's Alibaba Cloud network, not suitable for sharing"})
	} else {
		ds = append(ds, vfs.LinkDomain{Host: b.host, Scheme: b.scheme, Kind: vfs.LinkDomainDefault, Signable: true, Default: true})
	}

	type part struct {
		ds        []vfs.LinkDomain
		w, we     string
		transient bool
	}
	var acc, cname, cdn part
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); acc.ds, acc.w, acc.we, acc.transient = b.accelerateDomains(ctx) }()
	go func() { defer wg.Done(); cname.ds, cname.w, cname.we, cname.transient = b.cnameDomains(ctx) }()
	go func() { defer wg.Done(); cdn.ds, cdn.w, cdn.we, cdn.transient = b.cdnDomains(ctx) }()
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}

	seen := map[string]bool{}
	for _, d := range ds {
		seen[strings.ToLower(d.Host)] = true
	}
	var warn, warnEN []string
	transient := false
	for _, p := range []part{acc, cname, cdn} {
		for _, d := range p.ds {
			h := strings.ToLower(d.Host)
			if seen[h] {
				continue
			}
			seen[h] = true
			ds = append(ds, d)
		}
		if p.w != "" {
			warn, warnEN = append(warn, p.w), append(warnEN, p.we)
		}
		transient = transient || p.transient
	}
	if !transient {
		b.link.mu.Lock()
		b.link.at, b.link.domains, b.link.warn, b.link.warnEN = time.Now(), ds, warn, warnEN
		b.link.mu.Unlock()
	}
	return append([]vfs.LinkDomain(nil), ds...), warn, warnEN, nil
}

// bucketGet 发 GET /?<sub>（或对象级 GET /<key>?<sub>），返回响应体。
func (b *backend) bucketGet(ctx context.Context, key, sub string) ([]byte, error) {
	resp, err := b.do(ctx, http.MethodGet, key, url.Values{sub: {""}}, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

// classify 把查询失败分成：not-found（没配置，不算问题）、denied（没权限）、其他（临时性或未知）。
func classify(err error) (notFound, denied bool) {
	var oe *ossError
	if errors.As(err, &oe) {
		if oe.status == http.StatusNotFound || strings.HasPrefix(oe.Code, "NoSuch") {
			return true, false
		}
		if oe.status == http.StatusForbidden || oe.Code == "AccessDenied" {
			return false, true
		}
	}
	return false, false
}

// queryWarn 生成查询失败的提示（不含签名与地址）。what 如「传输加速配置」，action 如 oss:GetBucketTransferAcceleration，
// lost 如「全球加速域名」。返回 transient 表示不是权限问题（不缓存）。
func (b *backend) queryWarn(ctx context.Context, err error, what, whatEN, action, lost, lostEN string) (string, string, bool) {
	if _, denied := classify(err); denied {
		return "密钥没有查询" + what + "的权限（" + action + "），未列出" + lost,
			"The key lacks permission to read the " + whatEN + " (" + action + "); " + lostEN + " are not listed", false
	}
	msg := b.err(ctx, err).Error()
	return "查询" + what + "失败，未列出" + lost + "：" + msg,
		"Failed to read the " + whatEN + "; " + lostEN + " are not listed: " + msg, true
}

func (b *backend) accelerateDomains(ctx context.Context) ([]vfs.LinkDomain, string, string, bool) {
	data, err := b.bucketGet(ctx, "", "transferAcceleration")
	if err != nil {
		if nf, _ := classify(err); nf {
			return nil, "", "", false
		}
		w, we, tr := b.queryWarn(ctx, err, "传输加速配置", "transfer acceleration setting", "oss:GetBucketTransferAcceleration", "全球加速域名", "acceleration domains")
		return nil, w, we, tr
	}
	var r struct {
		Enabled string `xml:"Enabled"`
	}
	if xml.Unmarshal(data, &r) != nil || !strings.EqualFold(strings.TrimSpace(r.Enabled), "true") {
		return nil, "", "", false
	}
	return []vfs.LinkDomain{{Host: b.s.bucket + ".oss-accelerate.aliyuncs.com", Scheme: "https", Kind: vfs.LinkDomainAccelerate, Signable: true}}, "", "", false
}

type listCnameResult struct {
	Cnames []struct {
		Domain      string `xml:"Domain"`
		Status      string `xml:"Status"`
		Certificate *struct {
			Status string `xml:"Status"`
			CertID string `xml:"CertId"`
		} `xml:"Certificate"`
	} `xml:"Cname"`
}

// validDomain 只接受普通主机名（防止服务端返回的值拼出奇怪的地址）。
func validDomain(h string) bool {
	if h == "" || len(h) > 253 || strings.ContainsAny(h, "/@?#\\ :") {
		return false
	}
	u, err := url.Parse("https://" + h)
	return err == nil && u.Host == h
}

func (b *backend) cnameDomains(ctx context.Context) ([]vfs.LinkDomain, string, string, bool) {
	data, err := b.bucketGet(ctx, "", "cname")
	if err != nil {
		if nf, _ := classify(err); nf {
			return nil, "", "", false
		}
		w, we, tr := b.queryWarn(ctx, err, "自定义域名", "custom domains", "oss:ListCname", "自定义源站域名", "custom origin domains")
		return nil, w, we, tr
	}
	var r listCnameResult
	if err := xml.Unmarshal(data, &r); err != nil {
		return nil, "阿里云 OSS 返回的自定义域名列表无法解析，未列出自定义源站域名", "Could not parse the custom domain list; custom origin domains are not listed", true
	}
	var out []vfs.LinkDomain
	for _, c := range r.Cnames {
		h := strings.ToLower(strings.TrimSpace(c.Domain))
		if !strings.EqualFold(c.Status, "Enabled") || !validDomain(h) {
			continue
		}
		scheme := "http"
		if c.Certificate != nil && (strings.EqualFold(c.Certificate.Status, "Enabled") || (c.Certificate.Status == "" && c.Certificate.CertID != "")) {
			scheme = "https"
		}
		d := vfs.LinkDomain{Host: h, Scheme: scheme, Kind: vfs.LinkDomainCustomOrigin, Signable: true}
		if scheme == "http" {
			d.Note = "这个域名没有绑定证书，只能用 http 访问"
			d.NoteEN = "No certificate is bound to this domain; only http works"
		}
		out = append(out, d)
	}
	return out, "", "", false
}

// ---------------- CDN ----------------

type cdnError struct {
	status  int
	Code    string `json:"Code"`
	Message string `json:"Message"`
}

func (e *cdnError) Error() string {
	if e.Message != "" {
		return e.Code + "：" + e.Message
	}
	if e.Code != "" {
		return e.Code
	}
	return http.StatusText(e.status)
}

type describeUserDomainsResp struct {
	Domains struct {
		PageData []struct {
			DomainName   string `json:"DomainName"`
			DomainStatus string `json:"DomainStatus"`
			SslProtocol  string `json:"SslProtocol"`
			Sources      struct {
				Source []struct {
					Type    string `json:"Type"`
					Content string `json:"Content"`
				} `json:"Source"`
			} `json:"Sources"`
		} `json:"PageData"`
	} `json:"Domains"`
	TotalCount int64 `json:"TotalCount"`
}

// cdnSign 给 RPC 风格的 CDN 接口参数签名（返回带 Signature 的完整查询串）。
func cdnSign(params url.Values, secret string) string {
	cq := canonicalQuery(params)
	sts := "GET&%2F&" + uriEncode(cq, false)
	sig := base64.StdEncoding.EncodeToString(hmacSHA1(secret+"&", sts))
	return cq + "&Signature=" + uriEncode(sig, false)
}

func nonce() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (b *backend) cdnPage(ctx context.Context, page int) (*describeUserDomainsResp, error) {
	base := b.cdnBase
	if base == "" {
		base = defaultCDNBase
	}
	resp, err := doRetry(ctx, b.client, func() (*http.Request, error) {
		p := url.Values{
			"Action":           {"DescribeUserDomains"},
			"Version":          {"2018-05-10"},
			"Format":           {"JSON"},
			"AccessKeyId":      {b.s.ak},
			"SignatureMethod":  {"HMAC-SHA1"},
			"SignatureVersion": {"1.0"},
			"SignatureNonce":   {nonce()},
			"Timestamp":        {b.s.now().UTC().Format("2006-01-02T15:04:05Z")},
			"DomainStatus":     {"online"},
			"PageSize":         {"500"},
			"PageNumber":       {strconv.Itoa(page)},
		}
		return http.NewRequestWithContext(ctx, http.MethodGet, base+"/?"+cdnSign(p, b.s.sk), nil)
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		ce := &cdnError{status: resp.StatusCode}
		_ = json.Unmarshal(data, ce)
		return nil, ce
	}
	var r describeUserDomainsResp
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, &cdnError{status: resp.StatusCode, Code: "InvalidResponse", Message: "返回内容无法解析"}
	}
	return &r, nil
}

const (
	cdnNote   = "只能生成公开地址；私有读的存储桶经 CDN 访问需要在 CDN 控制台开启回源鉴权（私有 Bucket 回源）"
	cdnNoteEN = "Only public links; for a private bucket, enable origin authentication (private bucket back-to-origin) in the CDN console"
)

// cdnDomains 查当前账号下源站是这个存储桶的、已上线的 CDN 加速域名。
func (b *backend) cdnDomains(ctx context.Context) ([]vfs.LinkDomain, string, string, bool) {
	origins := map[string]bool{b.publicHost(): true, b.internalHost(): true, strings.ToLower(b.host): true}
	var out []vfs.LinkDomain
	for page := 1; page <= 20; page++ {
		r, err := b.cdnPage(ctx, page)
		if err != nil {
			var ce *cdnError
			if errors.As(err, &ce) {
				c := strings.ToLower(ce.Code)
				if strings.Contains(c, "notopen") || strings.Contains(c, "servicenotfound") || strings.Contains(c, "notactivat") {
					return nil, "", "", false // 没开通 CDN
				}
				if ce.status == http.StatusForbidden || strings.Contains(c, "forbidden") || strings.Contains(c, "nopermission") {
					return nil, "密钥没有 CDN 读权限（cdn:DescribeUserDomains），未列出 CDN 加速域名",
						"The key lacks CDN read permission (cdn:DescribeUserDomains); CDN domains are not listed", false
				}
				return nil, "查询 CDN 加速域名失败：" + clip(ce.Error()), "Failed to list CDN domains: " + clip(ce.Error()), true
			}
			if ctx.Err() != nil {
				return nil, "", "", true
			}
			return nil, "查询 CDN 加速域名失败：" + netErrText(err), "Failed to list CDN domains: " + netErrText(err), true
		}
		for _, d := range r.Domains.PageData {
			h := strings.ToLower(strings.TrimSpace(d.DomainName))
			if !strings.EqualFold(d.DomainStatus, "online") || !validDomain(h) || strings.HasPrefix(h, "*") {
				continue
			}
			match := false
			for _, s := range d.Sources.Source {
				if origins[strings.ToLower(strings.TrimSpace(s.Content))] {
					match = true
					break
				}
			}
			if !match {
				continue
			}
			scheme := "http"
			if strings.EqualFold(d.SslProtocol, "on") {
				scheme = "https"
			}
			out = append(out, vfs.LinkDomain{Host: h, Scheme: scheme, Kind: vfs.LinkDomainCDN, Note: cdnNote, NoteEN: cdnNoteEN})
		}
		if len(r.Domains.PageData) < 500 || int64(page*500) >= r.TotalCount {
			break
		}
	}
	return out, "", "", false
}

// ---------------- 公共读判断 ----------------

func boolPtr(v bool) *bool { return &v }

type aclResult struct {
	Grant string `xml:"AccessControlList>Grant"`
}

func (b *backend) getACL(ctx context.Context, key, sub string) (string, error) {
	data, err := b.bucketGet(ctx, key, sub)
	if err != nil {
		return "", err
	}
	var r aclResult
	if err := xml.Unmarshal(data, &r); err != nil || r.Grant == "" {
		return "", errors.New("ACL 无法解析")
	}
	return strings.ToLower(strings.TrimSpace(r.Grant)), nil
}

func aclPublic(grant string) bool { return grant == "public-read" || grant == "public-read-write" }

func aclName(pub bool) (string, string) {
	if pub {
		return "公共读", "public read"
	}
	return "私有", "private"
}

// strList 解析策略里「字符串或字符串数组」的字段。
type strList []string

func (s *strList) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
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
	NotAction    strList         `json:"NotAction"`
	Resource     strList         `json:"Resource"`
	NotResource  strList         `json:"NotResource"`
	Condition    json.RawMessage `json:"Condition"`
}

func principalAnyone(raw json.RawMessage) bool {
	var l strList
	if json.Unmarshal(raw, &l) == nil {
		for _, p := range l {
			if p == "*" {
				return true
			}
		}
	}
	return false
}

// globMatch 是策略里的通配（* 匹配任意字符，含 /；? 匹配一个字符）。
func globMatch(pattern, s string) bool {
	// 把 / 换成不会出现在键里的字符，让 path.Match 的 * 跨过 /。
	const sep = "\x00"
	p := strings.ReplaceAll(pattern, "/", sep)
	p = strings.NewReplacer("[", "\\[", "]", "\\]", "\\", "\\\\").Replace(p)
	ok, err := path.Match(p, strings.ReplaceAll(s, "/", sep))
	return err == nil && ok
}

// resourceMatch 判断策略资源是否覆盖 key（key 为空表示整个存储桶的对象：只认 bucket/*）。
// 资源格式 acs:oss:<地域>:<账号>:<桶>[/<对象>]。返回 full（完全覆盖）与 partial（只覆盖部分对象）。
func resourceMatch(res, bucket, key string) (full, partial bool) {
	parts := strings.SplitN(res, ":", 5)
	if len(parts) != 5 || parts[0] != "acs" || parts[1] != "oss" {
		return false, false
	}
	bk, obj, hasObj := strings.Cut(parts[4], "/")
	if !globMatch(bk, bucket) || !hasObj {
		return false, false
	}
	if key == "" {
		if obj == "*" {
			return true, false
		}
		return false, obj != ""
	}
	return globMatch(obj, key), false
}

func actionMatch(acts strList) bool {
	for _, a := range acts {
		if globMatch(strings.ToLower(a), "oss:getobject") {
			return true
		}
	}
	return false
}

// policyPublic 按桶策略判断匿名能否读 key：deny（无条件显式拒绝）、allow（无条件允许）、unsure（有条件或只覆盖部分对象，判断不了）。
func policyPublic(data []byte, bucket, key string) (allow, deny, unsure bool, err error) {
	var pol struct {
		Statement []policyStatement `json:"Statement"`
	}
	if err := json.Unmarshal(data, &pol); err != nil {
		return false, false, false, err
	}
	for _, st := range pol.Statement {
		if len(st.NotPrincipal) > 0 || len(st.NotAction) > 0 || len(st.NotResource) > 0 {
			unsure = unsure || principalAnyone(st.Principal) || len(st.NotPrincipal) > 0
			continue
		}
		if !principalAnyone(st.Principal) || !actionMatch(st.Action) {
			continue
		}
		full, partial := false, false
		for _, r := range st.Resource {
			f, p := resourceMatch(r, bucket, key)
			full, partial = full || f, partial || p
		}
		cond := len(st.Condition) > 0 && string(st.Condition) != "null" && string(st.Condition) != "{}"
		switch {
		case strings.EqualFold(st.Effect, "Deny"):
			if full && !cond {
				deny = true
			} else if full || partial {
				unsure = true
			}
		case strings.EqualFold(st.Effect, "Allow"):
			if full && !cond {
				allow = true
			} else if full || partial {
				unsure = true
			}
		}
	}
	return allow, deny, unsure, nil
}

// ObjectPublic 见 objfs.PublicBackend。按阿里云的匿名访问判断顺序：桶策略显式拒绝 → 桶策略允许 → 对象 ACL（非 default）→ 桶 ACL；
// 结果是公共读时再看存储桶是否开启了「阻止公共访问」。任何一步没权限查询都返回 nil。
// 附带的提示（对象 ACL 与存储桶不一致、阻止公共访问）由 PublicWarnings 取。
func (b *backend) ObjectPublic(ctx context.Context, key string) (*bool, string, error) {
	pub, src, warn, warnEN, err := b.objectPublic(ctx, key)
	b.link.mu.Lock()
	if b.link.memo == nil {
		b.link.memo = map[string]publicMemo{}
	}
	now := time.Now()
	for k, m := range b.link.memo {
		if now.Sub(m.at) > publicMemoTTL {
			delete(b.link.memo, k)
		}
	}
	b.link.memo[key] = publicMemo{at: now, warn: warn, warnEN: warnEN}
	b.link.mu.Unlock()
	return pub, src, err
}

// PublicWarnings 取最近一次 ObjectPublic(key) 附带的提示（中文、英文），取后清除。
// objfs 若支持这个可选方法，可以在 PublicLinkInfo 里追加到 Warnings。
func (b *backend) PublicWarnings(key string) ([]string, []string) {
	b.link.mu.Lock()
	defer b.link.mu.Unlock()
	m, ok := b.link.memo[key]
	if !ok || time.Since(m.at) > publicMemoTTL {
		return nil, nil
	}
	delete(b.link.memo, key)
	return m.warn, m.warnEN
}

func (b *backend) objectPublic(ctx context.Context, key string) (pub *bool, src string, warn, warnEN []string, err error) {
	objGrant := ""
	if key != "" {
		g, err := b.getACL(ctx, key, "objectAcl")
		if err != nil {
			if ctx.Err() != nil {
				return nil, "", nil, nil, ctx.Err()
			}
			return nil, "", nil, nil, nil
		}
		objGrant = g
	}
	bucketGrant, err := b.getACL(ctx, "", "acl")
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", nil, nil, ctx.Err()
		}
		return nil, "", nil, nil, nil
	}
	var policy []byte // nil 表示没有桶策略
	if data, err := b.bucketGet(ctx, "", "policy"); err != nil {
		if ctx.Err() != nil {
			return nil, "", nil, nil, ctx.Err()
		}
		if nf, _ := classify(err); !nf {
			return nil, "", nil, nil, nil
		}
	} else {
		policy = data
	}
	allow, deny, unsure := false, false, false
	bAllow, bDeny, bUnsure := false, false, false
	if policy != nil {
		if allow, deny, unsure, err = policyPublic(policy, b.s.bucket, key); err != nil {
			return nil, "", nil, nil, nil
		}
		// 存储桶层面（整桶）的结果，用来判断对象 ACL 是否与存储桶不一致
		bAllow, bDeny, bUnsure = allow, deny, unsure
		if key != "" {
			bAllow, bDeny, bUnsure, _ = policyPublic(policy, b.s.bucket, "")
		}
	}

	var bucketPub *bool
	switch {
	case bDeny:
		bucketPub = boolPtr(false)
	case bUnsure:
	case bAllow:
		bucketPub = boolPtr(true)
	default:
		bucketPub = boolPtr(aclPublic(bucketGrant))
	}

	switch {
	case deny:
		pub, src = boolPtr(false), "bucket_policy"
	case unsure:
		pub, src = nil, ""
	case allow:
		pub, src = boolPtr(true), "bucket_policy"
	case objGrant != "" && objGrant != "default":
		pub, src = boolPtr(aclPublic(objGrant)), "object_acl"
	default:
		pub, src = boolPtr(aclPublic(bucketGrant)), "bucket_acl"
	}

	if objGrant != "" && objGrant != "default" && bucketPub != nil && aclPublic(objGrant) != *bucketPub {
		o, oe := aclName(aclPublic(objGrant))
		bk, bke := aclName(*bucketPub)
		warn = append(warn, "这个文件单独设置了读写权限（"+o+"），与存储桶（"+bk+"）不同；经 CDN 加速域名访问时能否打开取决于 CDN 的回源配置")
		warnEN = append(warnEN, "This file has its own ACL ("+oe+"), different from the bucket ("+bke+"); access through CDN domains depends on the CDN origin settings")
	}

	if pub != nil && *pub {
		if data, err := b.bucketGet(ctx, "", "publicAccessBlock"); err == nil {
			var r struct {
				Block string `xml:"BlockPublicAccess"`
			}
			if xml.Unmarshal(data, &r) == nil && strings.EqualFold(strings.TrimSpace(r.Block), "true") {
				pub = boolPtr(false)
				warn = append(warn, "存储桶开启了「阻止公共访问」，ACL 与存储桶策略里的公共读不生效")
				warnEN = append(warnEN, "Block Public Access is on for this bucket; public read in ACLs and bucket policies has no effect")
			}
		} else if ctx.Err() != nil {
			return nil, "", nil, nil, ctx.Err()
		}
	}
	return pub, src, warn, warnEN, nil
}
