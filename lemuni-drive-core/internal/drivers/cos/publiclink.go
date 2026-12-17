package cos

// 访问链接（docs/spec.md §8.5）：COS 原生签名的预签名地址、桶绑定域名的自动发现、公共读判断。
//
// 接口（腾讯云文档，2026-12 查证）：
//   - 请求签名 436/7778：q-sign-algorithm=sha1，预签名地址不签任何头部（q-header-list 为空、不签 Host），
//     所以同一个签名在默认域名、全球加速域名、自定义源站域名上都有效，有效期也没有上限；
//   - GET Bucket accelerate（/?accelerate）、GET Bucket domain（/?domain）、GET Bucket domaincertificate
//     （/?domaincertificate&domainname=）、GET Bucket website（/?website）、GET Object acl（/<key>?acl）、
//     GET Bucket acl（/?acl）、GET Bucket policy（/?policy）；
//   - CDN 加速域名：腾讯云 API 3.0 cdn.tencentcloudapi.com，DescribeDomains（2018-06-06），按源站过滤。

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	// domainCacheTTL 是域名列表的缓存时间。
	domainCacheTTL = 5 * time.Minute
	// aclMemoTTL 是一次公共读判断结果留给 PublicWarnings 使用的时间（同一次 PublicLinkInfo 内）。
	aclMemoTTL = 30 * time.Second
	// queryTimeout 是每个配置查询接口的超时。
	queryTimeout = 15 * time.Second

	cdnAPIHost    = "cdn.tencentcloudapi.com"
	tc3JSONType   = "application/json; charset=utf-8"
	allUsersGroup = "/groups/global/AllUsers"

	cdnNote   = "只能生成公开地址；私有读的存储桶经 CDN 访问需要在 CDN 控制台开启回源鉴权"
	cdnNoteEN = "Only unsigned public links; for a private bucket enable origin authentication (back-to-origin auth) in the CDN console"
	webNote   = "静态网站域名只能生成公开地址，只能访问公共读的文件"
	webNoteEN = "Static website domains only serve unsigned links to public-read files"
)

// LinkOptions 是生成访问链接需要的存储桶信息。
type LinkOptions struct {
	Bucket    string // 名称-APPID
	Region    string
	SecretID  string
	SecretKey string
	// Domain 是默认域名后缀（见 Domain）；自动时访问链接用 tencentcos.cn。
	Domain string
	// Accelerate 表示读写走全球加速域名（预签名地址跟着用）。
	Accelerate bool
	// Endpoint 是存储配置的自定义端点（host[:port]，不含存储桶）；非空时它就是默认域名，
	// 且不再查询全球加速、静态网站、CDN（这些域名只属于腾讯云公有云）。
	Endpoint string
	Secure   bool // 自定义端点是否 https
	// Transport 必须来自 vfs.Deps.HTTPClient（出站防护）。
	Transport http.RoundTripper
}

// Backend 是带访问链接能力的 COS 后端：读写仍走 s3.Backend（SigV4），访问链接用 COS 原生签名。
// 实现 objfs.PublicBackend。
type Backend struct {
	*s3.Backend
	fixed   *s3.Backend // 「自动」时生成预签名地址用（地址发出去后不能再换域名）
	l       LinkOptions
	hc      *http.Client
	now     func() time.Time
	cdnHost string // CDN 接口主机

	fetchMu  sync.Mutex // 同一时间只发一轮域名查询
	mu       sync.Mutex
	cached   *domainResult
	cachedAt time.Time
	memo     map[string]aclMemo
}

var _ objfs.PublicBackend = (*Backend)(nil)

type domainResult struct {
	ds       []vfs.LinkDomain
	warn, en []string
}

type aclMemo struct {
	at        time.Time
	objPublic bool
	bucket    *bool
}

// NewLinkBackend 给 s3.Backend 加上访问链接能力。
func NewLinkBackend(b *s3.Backend, l LinkOptions) *Backend {
	rt := l.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	var fixed *s3.Backend
	if l.Domain == DomainAuto {
		l.Domain = domainNew
		host := "cos." + l.Region
		if l.Accelerate {
			host = "cos.accelerate"
		}
		if l.Endpoint == "" {
			fixed, _ = s3.NewBackend(s3.BackendOptions{Label: "腾讯云 COS", Endpoint: host + "." + l.Domain, Secure: true, Region: l.Region,
				Bucket: l.Bucket, AccessKey: l.SecretID, SecretKey: l.SecretKey, Transport: rt})
		}
	}
	return &Backend{Backend: b, fixed: fixed, l: l, now: time.Now, cdnHost: cdnAPIHost, memo: map[string]aclMemo{},
		hc: &http.Client{Transport: rt, Timeout: 30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Presign 见 objfs.Backend：SigV4 预签名地址（内核下载用）。
func (b *Backend) Presign(ctx context.Context, key string, expires time.Duration, disposition string) (string, error) {
	if b.fixed != nil {
		return b.fixed.Presign(ctx, key, expires, disposition)
	}
	return b.Backend.Presign(ctx, key, expires, disposition)
}

// MaxPublicExpiry 见 objfs.PublicBackend：COS 原生签名没有有效期上限。
func (b *Backend) MaxPublicExpiry() time.Duration { return 0 }

// ManualSignable 见 objfs.PublicBackend：签名不绑定主机。
func (b *Backend) ManualSignable() bool { return true }

// escapeKey 是地址里的对象键：按段百分号编码，另把 + 写成 %2B（避免被当成空格）。
func escapeKey(key string) string {
	return strings.ReplaceAll(objfs.EscapeKey(key), "+", "%2B")
}

// ObjectURL 见 objfs.PublicBackend。
func (b *Backend) ObjectURL(d vfs.LinkDomain, key string) string {
	return d.Scheme + "://" + d.Host + "/" + escapeKey(key)
}

// PresignURL 见 objfs.PublicBackend：COS 原生签名放进查询串，不签任何头部。
// 签名起点往前放 1 分钟，容忍对方设备时钟略快。
func (b *Backend) PresignURL(ctx context.Context, d vfs.LinkDomain, key string, expires time.Duration, disposition string) (string, error) {
	q := url.Values{}
	if disposition != "" {
		q.Set("response-content-disposition", disposition)
	}
	start := b.now().Add(-time.Minute)
	u := d.Scheme + "://" + d.Host + "/" + escapeKey(key) + "?" +
		SignQuery(b.l.SecretID, b.l.SecretKey, http.MethodGet, "/"+key, q, nil, start, expires+time.Minute)
	if disposition != "" {
		u += "&response-content-disposition=" + Encode(disposition)
	}
	return u, nil
}

// ---------------- 存储桶配置查询 ----------------

// apiHost 是查询存储桶配置用的主机与协议（默认域名）。
func (b *Backend) apiHost() (scheme, host string) {
	if b.l.Endpoint != "" {
		scheme = "https"
		if !b.l.Secure {
			scheme = "http"
		}
		return scheme, b.l.Bucket + "." + b.l.Endpoint
	}
	return "https", b.l.Bucket + ".cos." + b.l.Region + "." + b.l.Domain
}

// rawQuery 按键排序拼查询串；值为空的子资源只写键（?acl）。
func rawQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if v := q.Get(k); v != "" {
			parts = append(parts, Encode(k)+"="+Encode(v))
		} else {
			parts = append(parts, Encode(k))
		}
	}
	return strings.Join(parts, "&")
}

type cosErr struct {
	Code string `xml:"Code"`
}

// cosGET 发一个带 COS 原生签名（签 host）的 GET 请求，返回状态码、错误码（非 2xx 时）与响应体。
// err 只表示网络错误。
func (b *Backend) cosGET(ctx context.Context, key string, sub url.Values) (status int, code string, body []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	scheme, host := b.apiHost()
	u := scheme + "://" + host + "/" + escapeKey(key)
	if len(sub) > 0 {
		u += "?" + rawQuery(sub)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, "", nil, err
	}
	req.Header.Set("Authorization", Sign(b.l.SecretID, b.l.SecretKey, http.MethodGet, "/"+key, sub,
		map[string]string{"host": host}, b.now().Add(-time.Minute), 10*time.Minute))
	resp, err := b.hc.Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, "", nil, err
	}
	if resp.StatusCode/100 != 2 {
		var e cosErr
		_ = xml.Unmarshal(body, &e)
		code = e.Code
	}
	return resp.StatusCode, code, body, nil
}

// queryWarn 把一次查询失败写成给人看的提示（中英文）。what 是查询内容，perm 是需要的权限。
func queryWarn(status int, code string, err error, what, whatEN, perm, missing, missingEN string) (string, string) {
	switch {
	case err != nil:
		reason, reasonEN := "网络错误", "network error"
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			reason, reasonEN = "连接超时", "timed out"
		}
		return "查询" + what + "失败（" + reason + "），" + missing, "Could not query " + whatEN + " (" + reasonEN + "); " + missingEN
	case status == http.StatusForbidden || code == "AccessDenied":
		return "密钥没有读取" + what + "的权限（" + perm + "），" + missing, "The key has no permission to read " + whatEN + " (" + perm + "); " + missingEN
	default:
		c := code
		if c == "" {
			c = "HTTP " + strconv.Itoa(status)
		}
		return "查询" + what + "失败（" + c + "），" + missing, "Could not query " + whatEN + " (" + c + "); " + missingEN
	}
}

type found struct {
	ds       []vfs.LinkDomain
	warn, en string
}

// LinkDomains 见 objfs.PublicBackend。默认域名排第一，其余按 全球加速 → 自定义源站 → 静态网站 → CDN；结果缓存 5 分钟。
func (b *Backend) LinkDomains(ctx context.Context) ([]vfs.LinkDomain, []string, []string, error) {
	if r := b.cachedDomains(); r != nil {
		return r.ds, r.warn, r.en, nil
	}
	b.fetchMu.Lock()
	defer b.fetchMu.Unlock()
	if r := b.cachedDomains(); r != nil {
		return r.ds, r.warn, r.en, nil
	}
	r := b.discover(ctx)
	if ctx.Err() == nil {
		b.mu.Lock()
		b.cached, b.cachedAt = r, b.now()
		b.mu.Unlock()
	}
	return cloneResult(r).ds, r.warn, r.en, nil
}

func (b *Backend) cachedDomains() *domainResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cached == nil || b.now().Sub(b.cachedAt) >= domainCacheTTL {
		return nil
	}
	return cloneResult(b.cached)
}

func cloneResult(r *domainResult) *domainResult {
	return &domainResult{ds: append([]vfs.LinkDomain(nil), r.ds...), warn: append([]string(nil), r.warn...), en: append([]string(nil), r.en...)}
}

func (b *Backend) discover(ctx context.Context) *domainResult {
	scheme, host := b.apiHost()
	out := &domainResult{ds: []vfs.LinkDomain{{Host: host, Scheme: scheme, Kind: vfs.LinkDomainDefault, Signable: true, Default: true}}}
	var tasks []func(context.Context) found
	if b.l.Endpoint == "" {
		tasks = []func(context.Context) found{b.accelerateDomain, b.boundDomains, b.websiteDomain, b.cdnDomains}
	} else {
		tasks = []func(context.Context) found{b.boundDomains}
	}
	res := make([]found, len(tasks))
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Add(1)
		go func(i int, t func(context.Context) found) {
			defer wg.Done()
			res[i] = t(ctx)
		}(i, t)
	}
	wg.Wait()
	var custom, web []vfs.LinkDomain
	for _, r := range res {
		for _, d := range r.ds {
			switch d.Kind {
			case vfs.LinkDomainCustomOrigin:
				custom = append(custom, d)
			case vfs.LinkDomainWebsite:
				web = append(web, d)
			default:
				continue
			}
		}
		if r.warn != "" {
			out.warn = append(out.warn, r.warn)
			out.en = append(out.en, r.en)
		}
	}
	seen := map[string]bool{strings.ToLower(host): true}
	add := func(ds []vfs.LinkDomain) {
		for _, d := range ds {
			h := strings.ToLower(d.Host)
			if !seen[h] {
				seen[h] = true
				d.Host = h
				out.ds = append(out.ds, d)
			}
		}
	}
	// 顺序：全球加速 → 自定义源站 → 静态网站 → CDN
	for _, r := range res {
		for _, d := range r.ds {
			if d.Kind == vfs.LinkDomainAccelerate {
				add([]vfs.LinkDomain{d})
			}
		}
	}
	add(custom)
	add(web)
	for _, r := range res {
		for _, d := range r.ds {
			if d.Kind == vfs.LinkDomainCDN {
				add([]vfs.LinkDomain{d})
			}
		}
	}
	return out
}

// accelerateDomain：GET /?accelerate，Status=Enabled 时给全球加速域名。
func (b *Backend) accelerateDomain(ctx context.Context) found {
	status, code, body, err := b.cosGET(ctx, "", url.Values{"accelerate": {""}})
	if err == nil && (status == http.StatusNotFound || code == "NoSuchAccelerateConfiguration") {
		return found{}
	}
	if err != nil || status != http.StatusOK {
		w, en := queryWarn(status, code, err, "全球加速配置", "global acceleration", "cos:GetBucketAccelerate",
			"未列出全球加速域名", "global acceleration domain not listed")
		return found{warn: w, en: en}
	}
	var r struct {
		Status string `xml:"Status"`
	}
	if xml.Unmarshal(body, &r) != nil || !strings.EqualFold(r.Status, "Enabled") {
		return found{}
	}
	return found{ds: []vfs.LinkDomain{{Host: b.l.Bucket + ".cos.accelerate." + b.l.Domain, Scheme: "https",
		Kind: vfs.LinkDomainAccelerate, Signable: true}}}
}

// boundDomains：GET /?domain 里已启用的规则。REST 为自定义源站域名（可签名），WEBSITE 为静态网站域名（不可签名）。
// 每个域名再查一次证书（GET /?domaincertificate&domainname=），有证书用 https，明确没有用 http，查不到按 https。
func (b *Backend) boundDomains(ctx context.Context) found {
	status, code, body, err := b.cosGET(ctx, "", url.Values{"domain": {""}})
	if err == nil && (status == http.StatusNotFound || code == "NoSuchDomainConfiguration") {
		return found{}
	}
	if err != nil || status != http.StatusOK {
		w, en := queryWarn(status, code, err, "自定义域名配置", "custom domains", "cos:GetBucketDomain",
			"未列出自定义源站域名", "custom origin domains not listed")
		return found{warn: w, en: en}
	}
	var r struct {
		Rules []struct {
			Status string `xml:"Status"`
			Name   string `xml:"Name"`
			Type   string `xml:"Type"`
		} `xml:"DomainRule"`
	}
	if xml.Unmarshal(body, &r) != nil {
		return found{warn: "存储桶的自定义域名配置无法解析，未列出自定义源站域名", en: "Could not parse the bucket's custom domains; not listed"}
	}
	var out found
	for _, rule := range r.Rules {
		name := strings.ToLower(strings.TrimSpace(rule.Name))
		if !strings.EqualFold(rule.Status, "ENABLED") || name == "" || strings.ContainsAny(name, "/?#@ ") {
			continue
		}
		d := vfs.LinkDomain{Host: name, Scheme: b.domainScheme(ctx, name)}
		switch strings.ToUpper(rule.Type) {
		case "REST":
			d.Kind, d.Signable = vfs.LinkDomainCustomOrigin, true
		case "WEBSITE":
			d.Kind, d.Note, d.NoteEN = vfs.LinkDomainWebsite, webNote, webNoteEN
		default:
			continue
		}
		out.ds = append(out.ds, d)
	}
	return out
}

// domainScheme 按自定义域名有没有绑定证书决定协议。
func (b *Backend) domainScheme(ctx context.Context, name string) string {
	status, code, _, err := b.cosGET(ctx, "", url.Values{"domaincertificate": {""}, "domainname": {name}})
	if err == nil && (status == http.StatusNotFound || code == "NoSuchCertificate" || code == "NoSuchDomainCertificate") {
		return "http"
	}
	return "https"
}

// websiteDomain：GET /?website 已配置时给静态网站默认域名（只有 myqcloud.com 形式）。
func (b *Backend) websiteDomain(ctx context.Context) found {
	status, code, _, err := b.cosGET(ctx, "", url.Values{"website": {""}})
	if err == nil && (status == http.StatusNotFound || code == "NoSuchWebsiteConfiguration") {
		return found{}
	}
	if err != nil || status != http.StatusOK {
		w, en := queryWarn(status, code, err, "静态网站配置", "static website settings", "cos:GetBucketWebsite",
			"未列出静态网站域名", "static website domain not listed")
		return found{warn: w, en: en}
	}
	return found{ds: []vfs.LinkDomain{{Host: b.l.Bucket + ".cos-website." + b.l.Region + ".myqcloud.com", Scheme: "https",
		Kind: vfs.LinkDomainWebsite, Note: webNote, NoteEN: webNoteEN}}}
}

// cdnOrigins 是 CDN 上可能配置的、指向这个存储桶的源站域名。
func (b *Backend) cdnOrigins() []string {
	return []string{
		b.l.Bucket + ".cos." + b.l.Region + ".myqcloud.com",
		b.l.Bucket + ".cos." + b.l.Region + ".tencentcos.cn",
		b.l.Bucket + ".cos-website." + b.l.Region + ".myqcloud.com",
		b.l.Bucket + ".cos.accelerate.myqcloud.com",
	}
}

// cdnDomains：用同一密钥调 CDN 接口 DescribeDomains，按源站过滤出指向这个存储桶的已上线加速域名。
func (b *Backend) cdnDomains(ctx context.Context) found {
	const what, whatEN, missing, missingEN = "CDN 加速域名", "CDN domains", "未列出 CDN 加速域名", "CDN domains not listed"
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	payload, _ := json.Marshal(map[string]any{
		"Offset": 0, "Limit": 1000,
		"Filters": []map[string]any{{"Name": "origin", "Value": b.cdnOrigins()}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+b.cdnHost+"/", bytes.NewReader(payload))
	if err != nil {
		return found{}
	}
	ts := b.now()
	req.Header.Set("Content-Type", tc3JSONType)
	req.Header.Set("X-TC-Action", "DescribeDomains")
	req.Header.Set("X-TC-Version", "2018-06-06")
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(ts.Unix(), 10))
	req.Header.Set("Authorization", TC3Authorization(b.l.SecretID, b.l.SecretKey, "cdn", b.cdnHost, tc3JSONType, payload, ts))
	resp, err := b.hc.Do(req)
	if err != nil {
		w, en := queryWarn(0, "", err, what, whatEN, "", missing, missingEN)
		return found{warn: w, en: en}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		w, en := queryWarn(0, "", err, what, whatEN, "", missing, missingEN)
		return found{warn: w, en: en}
	}
	var r struct {
		Response struct {
			Error *struct {
				Code string `json:"Code"`
			} `json:"Error"`
			Domains []struct {
				Domain string `json:"Domain"`
				Status string `json:"Status"`
			} `json:"Domains"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return found{warn: "CDN 接口返回无法解析，" + missing, en: "Could not parse the CDN API response; " + missingEN}
	}
	if e := r.Response.Error; e != nil {
		switch {
		case strings.Contains(e.Code, "CdnUserNotExists") || strings.Contains(e.Code, "CdnUserIsSuspended"):
			return found{} // 没开通 CDN
		case strings.HasPrefix(e.Code, "AuthFailure.UnauthorizedOperation") || strings.HasPrefix(e.Code, "UnauthorizedOperation"):
			return found{warn: "密钥没有 CDN 读权限（cdn:DescribeDomains），" + missing,
				en: "The key has no CDN read permission (cdn:DescribeDomains); " + missingEN}
		default:
			c := e.Code
			if c == "" {
				c = "HTTP " + strconv.Itoa(resp.StatusCode)
			}
			return found{warn: "查询" + what + "失败（" + c + "），" + missing, en: "Could not query " + whatEN + " (" + c + "); " + missingEN}
		}
	}
	var out found
	for _, d := range r.Response.Domains {
		name := strings.ToLower(strings.TrimSpace(d.Domain))
		if d.Status != "online" || name == "" || strings.ContainsAny(name, "/?#@ ") {
			continue
		}
		out.ds = append(out.ds, vfs.LinkDomain{Host: name, Scheme: "https", Kind: vfs.LinkDomainCDN, Note: cdnNote, NoteEN: cdnNoteEN})
	}
	return out
}

// ---------------- 公共读判断 ----------------

type aclDoc struct {
	Grants []struct {
		Grantee struct {
			URI string `xml:"URI"`
		} `xml:"Grantee"`
		Permission string `xml:"Permission"`
	} `xml:"AccessControlList>Grant"`
}

// allUsersRead 判断 ACL 里匿名用户（AllUsers）有没有 READ / FULL_CONTROL。
func allUsersRead(body []byte) (bool, error) {
	var a aclDoc
	if err := xml.Unmarshal(body, &a); err != nil {
		return false, err
	}
	for _, g := range a.Grants {
		if strings.HasSuffix(strings.TrimSpace(g.Grantee.URI), allUsersGroup) &&
			(g.Permission == "READ" || g.Permission == "FULL_CONTROL") {
			return true, nil
		}
	}
	return false, nil
}

// ObjectPublic 见 objfs.PublicBackend：对象 ACL（匿名有读权限即公共读，否则视为继承存储桶）→ 存储桶 ACL → 存储桶策略。
// 查询没有权限时返回 nil。
func (b *Backend) ObjectPublic(ctx context.Context, key string) (*bool, string, error) {
	objPublic := false
	if key != "" {
		status, _, body, err := b.cosGET(ctx, key, url.Values{"acl": {""}})
		if err != nil || status != http.StatusOK {
			return nil, "", nil
		}
		if ok, err := allUsersRead(body); err != nil {
			return nil, "", nil
		} else {
			objPublic = ok
		}
	}
	bucket, src := b.bucketPublic(ctx, key)
	if key != "" {
		b.mu.Lock()
		now := b.now()
		for k, m := range b.memo {
			if now.Sub(m.at) >= aclMemoTTL {
				delete(b.memo, k)
			}
		}
		if len(b.memo) < 1000 {
			b.memo[key] = aclMemo{at: now, objPublic: objPublic, bucket: bucket}
		}
		b.mu.Unlock()
	}
	if objPublic {
		t := true
		return &t, "object_acl", nil
	}
	return bucket, src, nil
}

// bucketPublic 按存储桶 ACL 与存储桶策略判断 key（为空时整个存储桶）能否匿名读取。
func (b *Backend) bucketPublic(ctx context.Context, key string) (*bool, string) {
	var aclPub *bool
	if status, _, body, err := b.cosGET(ctx, "", url.Values{"acl": {""}}); err == nil && status == http.StatusOK {
		if ok, err := allUsersRead(body); err == nil {
			aclPub = &ok
		}
	}
	// 策略：none=没有策略或没有相关语句；allow；deny；unknown=有条件或查不到
	pol := "unknown"
	status, code, body, err := b.cosGET(ctx, "", url.Values{"policy": {""}})
	switch {
	case err == nil && status == http.StatusOK:
		pol = b.policyVerdict(body, key)
	case err == nil && (status == http.StatusNotFound || code == "NoSuchBucketPolicy"):
		pol = "none"
	}
	t, f := true, false
	switch {
	case pol == "deny":
		return &f, "bucket_policy"
	case aclPub != nil && *aclPub:
		return &t, "bucket_acl"
	case pol == "allow":
		return &t, "bucket_policy"
	case aclPub != nil && pol == "none":
		return &f, "bucket_acl"
	}
	return nil, ""
}

// strs 取出 JSON 值里的全部字符串（字符串、数组、对象的值都算）。
func strs(raw json.RawMessage) []string {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case string:
			out = append(out, t)
		case []any:
			for _, e := range t {
				walk(e)
			}
		case map[string]any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

// policyVerdict 判断存储桶策略对匿名读取 key 的结论：只认「匿名主体（qcs::cam::anyone:anyone 或 *）+ GetObject + 无条件」。
// 匹配的 Deny 优先；匹配的 Allow 带条件时算判断不了。
func (b *Backend) policyVerdict(body []byte, key string) string {
	var doc struct {
		Statement []struct {
			Effect    string          `json:"Effect"`
			Principal json.RawMessage `json:"Principal"`
			Action    json.RawMessage `json:"Action"`
			Resource  json.RawMessage `json:"Resource"`
			Condition json.RawMessage `json:"Condition"`
		} `json:"Statement"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return "unknown"
	}
	verdict := "none"
	for _, st := range doc.Statement {
		anon := false
		for _, p := range strs(st.Principal) {
			if p == "*" || p == "qcs::cam::anyone:anyone" {
				anon = true
			}
		}
		get := false
		for _, a := range strs(st.Action) {
			switch strings.ToLower(a) {
			case "name/cos:getobject", "cos:getobject", "name/cos:*", "cos:*", "*":
				get = true
			}
		}
		res := false
		for _, r := range strs(st.Resource) {
			if b.resourceMatch(r, key) {
				res = true
			}
		}
		if !anon || !get || !res {
			continue
		}
		cond := len(st.Condition) > 0 && string(st.Condition) != "null" && string(st.Condition) != "{}"
		switch {
		case strings.EqualFold(st.Effect, "deny"):
			if !cond {
				return "deny"
			}
			verdict = "unknown"
		case strings.EqualFold(st.Effect, "allow"):
			if cond {
				if verdict == "none" {
					verdict = "unknown"
				}
			} else if verdict != "unknown" {
				verdict = "allow"
			}
		}
	}
	return verdict
}

// resourceMatch 判断策略资源是否覆盖 key（key 为空表示整个存储桶，只认 /*）。
// 资源写法：qcs::cos:<地域>:uid/<APPID>:<存储桶>/<模式>，旧写法 qcs::cos:<地域>:uid/<APPID>:prefix//<APPID>/<短名>/<模式>。
func (b *Backend) resourceMatch(r, key string) bool {
	if r == "*" {
		return true
	}
	pat := ""
	if i := strings.Index(r, ":"+b.l.Bucket+"/"); i >= 0 {
		pat = r[i+len(b.l.Bucket)+2:]
	} else if j := strings.LastIndex(b.l.Bucket, "-"); j > 0 {
		short, app := b.l.Bucket[:j], b.l.Bucket[j+1:]
		marker := "prefix//" + app + "/" + short + "/"
		if i := strings.Index(r, marker); i >= 0 {
			pat = r[i+len(marker):]
		} else {
			return false
		}
	} else {
		return false
	}
	if key == "" {
		return pat == "*"
	}
	return globMatch(pat, key)
}

// globMatch 是只支持 * 的通配匹配（* 可匹配包括 / 在内的任意字符）。
func globMatch(pat, s string) bool {
	parts := strings.Split(pat, "*")
	if len(parts) == 1 {
		return pat == s
	}
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	for i := 1; i < len(parts)-1; i++ {
		k := strings.Index(s, parts[i])
		if k < 0 {
			return false
		}
		s = s[k+len(parts[i]):]
	}
	return strings.HasSuffix(s, parts[len(parts)-1])
}

// PublicWarnings 是刚判断过的 key 的权限提示：对象 ACL 是公共读而存储桶是私有读时，
// 提醒经 CDN / 自定义域名访问以存储桶权限为准（腾讯云文档：对象 ACL 只对默认域名生效）。
func (b *Backend) PublicWarnings(key string) (zh, en []string) {
	b.mu.Lock()
	m, ok := b.memo[key]
	b.mu.Unlock()
	if !ok || b.now().Sub(m.at) >= aclMemoTTL || !m.objPublic || m.bucket == nil || *m.bucket {
		return nil, nil
	}
	return []string{"这个文件单独设成了公共读，但存储桶是私有读：经 CDN / 自定义域名访问时以存储桶权限为准，不带签名的地址只在默认域名与全球加速域名上能打开"},
		[]string{"This file is public-read but its bucket is private: access through CDN or custom domains follows the bucket permission, so unsigned links only work on the default and acceleration domains"}
}
