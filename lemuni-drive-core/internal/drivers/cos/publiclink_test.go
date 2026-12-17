package cos

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 腾讯云文档「请求签名」436/7778 里公开的示例密钥（不是真实凭据）。拆开写，免得被密钥扫描当成泄露。
var (
	docAK = "AKID" + "Qjz3ltompVjBni5LitkWHFlFpwkn9U5q"
	docSK = "BQYIM75p" + "8x0iWVFSIgqEKwFprpRSVHlz"
)

// 腾讯云文档「请求签名」436/7778 的示例：PUT 上传对象，签全部请求头。
func TestSignDocExample(t *testing.T) {
	got := Sign(docAK, docSK, "PUT", "/exampleobject(腾讯云)", nil,
		map[string]string{
			"Date":             "Thu, 16 May 2019 06:45:51 GMT",
			"Host":             "examplebucket-1250000000.cos.ap-beijing.myqcloud.com",
			"Content-Type":     "text/plain",
			"Content-Length":   "13",
			"Content-MD5":      "mQ/fVh815F3k6TAUm8m0eg==",
			"x-cos-acl":        "private",
			"x-cos-grant-read": `uin="100000000011"`,
		}, time.Unix(1557989151, 0), 7200*time.Second)
	want := "q-sign-algorithm=sha1&q-ak=" + docAK + "&q-sign-time=1557989151;1557996351&q-key-time=1557989151;1557996351" +
		"&q-header-list=content-length;content-md5;content-type;date;host;x-cos-acl;x-cos-grant-read&q-url-param-list=" +
		"&q-signature=3b8851a11a569213c17ba8fa7dcf2abec6935172"
	if got != want {
		t.Fatalf("签名与文档示例不一致：\n得到 %s\n应为 %s", got, want)
	}
}

// 文档示例二：GET 带请求参数。
func TestSignDocExampleQuery(t *testing.T) {
	q := url.Values{"response-content-type": {"application/octet-stream"}, "response-cache-control": {"max-age=600"}}
	got := Sign(docAK, docSK, "GET", "/exampleobject(腾讯云)", q,
		map[string]string{"Date": "Thu, 16 May 2019 06:55:53 GMT", "Host": "examplebucket-1250000000.cos.ap-beijing.myqcloud.com"},
		time.Unix(1557989753, 0), 7200*time.Second)
	want := "q-sign-algorithm=sha1&q-ak=" + docAK + "&q-sign-time=1557989753;1557996953&q-key-time=1557989753;1557996953" +
		"&q-header-list=date;host&q-url-param-list=response-cache-control;response-content-type" +
		"&q-signature=01681b8c9d798a678e43b685a9f1bba0f6c0e012"
	if got != want {
		t.Fatalf("签名与文档示例不一致：\n得到 %s\n应为 %s", got, want)
	}
}

// verifyQuerySig 按服务端的做法校验预签名地址：从地址取出 q-* 参数，其余参数与解码后的路径重新计算签名。
func verifyQuerySig(t *testing.T, raw, secretKey string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	rest := url.Values{}
	for k, v := range q {
		if !strings.HasPrefix(k, "q-") {
			rest[k] = v
		}
	}
	kt := strings.Split(q.Get("q-key-time"), ";")
	start, _ := strconv.ParseInt(kt[0], 10, 64)
	end, _ := strconv.ParseInt(kt[1], 10, 64)
	_, hl, pl, sig := signParts(secretKey, "GET", u.Path, rest, nil, time.Unix(start, 0), time.Duration(end-start)*time.Second)
	if q.Get("q-signature") != sig || q.Get("q-header-list") != hl || q.Get("q-url-param-list") != pl {
		t.Fatalf("预签名地址校验失败：%s", raw)
	}
	if hl != "" {
		t.Fatalf("预签名地址不应签任何头部：%s", hl)
	}
	return q
}

func TestPresignURL(t *testing.T) {
	b := NewLinkBackend(nil, LinkOptions{Bucket: "lemuni-1250000000", Region: "ap-guangzhou", SecretID: "AKIDtest", SecretKey: "SECRET", Domain: "tencentcos.cn"})
	now := time.Unix(1765000000, 0)
	b.now = func() time.Time { return now }
	d := vfs.LinkDomain{Host: "files.example.com", Scheme: "https", Kind: vfs.LinkDomainManual, Signable: true}
	key := "照片/a b+c(1).jpg"
	raw, err := b.PresignURL(context.Background(), d, key, 40*time.Minute, objfs.ContentDisposition("报告 1.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, "https://files.example.com/%E7%85%A7%E7%89%87/a%20b%2Bc%281%29.jpg?") &&
		!strings.HasPrefix(raw, "https://files.example.com/%E7%85%A7%E7%89%87/a%20b%2Bc(1).jpg?") {
		t.Fatalf("地址路径不对：%s", raw)
	}
	if strings.Contains(raw, "SECRET") || !strings.Contains(raw, "q-sign-time=1764999940%3B1765002400") {
		t.Fatalf("地址不对：%s", raw)
	}
	q := verifyQuerySig(t, raw, "SECRET")
	if q.Get("q-url-param-list") != "response-content-disposition" || !strings.Contains(q.Get("response-content-disposition"), "attachment") {
		t.Fatalf("附件参数不对：%v", q)
	}
	// 无附件、长有效期（不设上限）
	raw, err = b.PresignURL(context.Background(), d, "a.txt", 365*24*time.Hour, "")
	if err != nil {
		t.Fatal(err)
	}
	q = verifyQuerySig(t, raw, "SECRET")
	if q.Get("q-url-param-list") != "" || strings.Contains(raw, "response-content-disposition") {
		t.Fatalf("不应带附件参数：%s", raw)
	}
	if b.MaxPublicExpiry() != 0 || !b.ManualSignable() {
		t.Fatal("COS 签名不设上限、手填域名可签")
	}
	if u := b.ObjectURL(d, key); u != "https://files.example.com/%E7%85%A7%E7%89%87/a%20b%2Bc%281%29.jpg" &&
		u != "https://files.example.com/%E7%85%A7%E7%89%87/a%20b%2Bc(1).jpg" {
		t.Fatalf("公开地址不对：%s", u)
	}
}

func TestTC3Authorization(t *testing.T) {
	ts := time.Unix(1551113065, 0)
	a := TC3Authorization("AKIDtest", "KEY", "cdn", "cdn.tencentcloudapi.com", tc3JSONType, []byte(`{}`), ts)
	if !strings.HasPrefix(a, "TC3-HMAC-SHA256 Credential=AKIDtest/2019-02-25/cdn/tc3_request, SignedHeaders=content-type;host, Signature=") {
		t.Fatalf("格式不对：%s", a)
	}
	if a == TC3Authorization("AKIDtest", "KEY2", "cdn", "cdn.tencentcloudapi.com", tc3JSONType, []byte(`{}`), ts) ||
		a == TC3Authorization("AKIDtest", "KEY", "cdn", "cdn.tencentcloudapi.com", tc3JSONType, []byte(`{"a":1}`), ts) {
		t.Fatal("密钥或请求体不同签名应不同")
	}
}

// ---------------- 假 COS / CDN 服务端 ----------------

const (
	tBucket = "lemuni-1250000000"
	tHost   = tBucket + ".cos.ap-guangzhou.tencentcos.cn"
	tID     = "AKIDtest"
	tKey    = "TOPSECRETKEY"
)

type fakeServer struct {
	t  *testing.T
	mu sync.Mutex
	// 每个子资源的响应：状态码与响应体；没有设置的子资源返回 404
	resp     map[string][2]string
	objACL   map[string]string // 对象键 → ACL 响应体（没有时返回只有所有者的 ACL）
	cdn      string            // CDN 接口响应体
	cdnBody  map[string]any
	calls    map[string]int
	s3       http.Handler
	badSig   bool
	cdnCalls int
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host == cdnAPIHost {
		f.cdnAPI(w, r)
		return
	}
	q := r.URL.Query()
	sub := ""
	for _, s := range []string{"accelerate", "domaincertificate", "domain", "website", "acl", "policy"} {
		if _, ok := q[s]; ok {
			sub = s
			break
		}
	}
	if sub == "" {
		f.s3.ServeHTTP(w, r)
		return
	}
	// 校验 COS 原生签名（与服务端同样的算法：解码后的路径、全部查询参数、host 头）
	auth := url.Values{}
	for _, kv := range strings.Split(r.Header.Get("Authorization"), "&") {
		k, v, _ := strings.Cut(kv, "=")
		auth.Set(k, v)
	}
	kt := strings.Split(auth.Get("q-key-time"), ";")
	start, _ := strconv.ParseInt(kt[0], 10, 64)
	end, _ := strconv.ParseInt(kt[len(kt)-1], 10, 64)
	want := Sign(tID, tKey, r.Method, r.URL.Path, q, map[string]string{"host": r.Host}, time.Unix(start, 0), time.Duration(end-start)*time.Second)
	if r.Header.Get("Authorization") != want || !strings.HasPrefix(r.Host, tBucket+".cos.ap-guangzhou.") {
		f.badSig = true
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<Error><Code>SignatureDoesNotMatch</Code></Error>`)
		return
	}
	f.mu.Lock()
	f.calls[sub]++
	if sub == "domaincertificate" {
		sub += ":" + q.Get("domainname")
	}
	if sub == "acl" && r.URL.Path != "/" {
		body, ok := f.objACL[strings.TrimPrefix(r.URL.Path, "/")]
		f.mu.Unlock()
		if !ok {
			body = aclXML(false)
		}
		_, _ = io.WriteString(w, body)
		return
	}
	rs, ok := f.resp[sub]
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `<Error><Code>NoSuchConfiguration</Code></Error>`)
		return
	}
	code, _ := strconv.Atoi(rs[0])
	w.WriteHeader(code)
	_, _ = io.WriteString(w, rs[1])
}

func (f *fakeServer) cdnAPI(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	ts, _ := strconv.ParseInt(r.Header.Get("X-TC-Timestamp"), 10, 64)
	want := TC3Authorization(tID, tKey, "cdn", r.Host, r.Header.Get("Content-Type"), body, time.Unix(ts, 0))
	f.mu.Lock()
	f.cdnCalls++
	if r.Header.Get("Authorization") != want || r.Header.Get("X-TC-Action") != "DescribeDomains" || r.Header.Get("X-TC-Version") != "2018-06-06" {
		f.badSig = true
	}
	_ = json.Unmarshal(body, &f.cdnBody)
	resp := f.cdn
	f.mu.Unlock()
	_, _ = io.WriteString(w, resp)
}

func aclXML(public bool) string {
	s := `<AccessControlPolicy><Owner><ID>qcs::cam::uin/100000000001:uin/100000000001</ID></Owner><AccessControlList>` +
		`<Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="CanonicalUser"><ID>qcs::cam::uin/100000000001:uin/100000000001</ID></Grantee><Permission>FULL_CONTROL</Permission></Grant>`
	if public {
		s += `<Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="Group"><URI>http://cam.qcloud.com/groups/global/AllUsers</URI></Grantee><Permission>READ</Permission></Grant>`
	}
	return s + `</AccessControlList></AccessControlPolicy>`
}

func newFakeServer(t *testing.T) (*fakeServer, vfs.Deps) {
	t.Helper()
	be := s3mem.New()
	if err := be.CreateBucket(tBucket); err != nil {
		t.Fatal(err)
	}
	f := &fakeServer{t: t, resp: map[string][2]string{}, objACL: map[string]string{}, calls: map[string]int{},
		cdn: `{"Response":{"Domains":[],"TotalNumber":0,"RequestId":"x"}}`,
		s3:  gofakes3.New(be, gofakes3.WithoutVersioning(), gofakes3.WithHostBucketBase("cos.ap-guangzhou.tencentcos.cn", "cos.ap-guangzhou.myqcloud.com")).Server()}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}}
	return f, vfs.Deps{HTTPClient: &http.Client{Transport: tr}}
}

func openFake(t *testing.T, deps vfs.Deps, extra vfs.Config) *storage {
	t.Helper()
	cfg := vfs.Config{"region": "ap-guangzhou", "bucket": tBucket, "secret_id": tID, "secret_key": tKey}
	for k, v := range extra {
		cfg[k] = v
	}
	st, err := driver{}.Open(context.Background(), cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	return st.(*storage)
}

func TestLinkDomainsDiscovery(t *testing.T) {
	f, deps := newFakeServer(t)
	f.resp["accelerate"] = [2]string{"200", `<AccelerateConfiguration><Status>Enabled</Status><Type>COS</Type></AccelerateConfiguration>`}
	f.resp["domain"] = [2]string{"200", `<DomainConfiguration>` +
		`<DomainRule><Status>ENABLED</Status><Name>Files.Example.com</Name><Type>REST</Type></DomainRule>` +
		`<DomainRule><Status>ENABLED</Status><Name>plain.example.com</Name><Type>REST</Type></DomainRule>` +
		`<DomainRule><Status>DISABLED</Status><Name>off.example.com</Name><Type>REST</Type></DomainRule>` +
		`<DomainRule><Status>ENABLED</Status><Name>www.example.com</Name><Type>WEBSITE</Type></DomainRule>` +
		`</DomainConfiguration>`}
	f.resp["domaincertificate:files.example.com"] = [2]string{"200", `<DomainCertificate><Status>Enabled</Status></DomainCertificate>`}
	f.resp["domaincertificate:www.example.com"] = [2]string{"200", `<DomainCertificate><Status>Enabled</Status></DomainCertificate>`}
	f.resp["website"] = [2]string{"200", `<WebsiteConfiguration><IndexDocument><Suffix>index.html</Suffix></IndexDocument></WebsiteConfiguration>`}
	f.cdn = `{"Response":{"Domains":[{"Domain":"cdn.example.com","Status":"online"},{"Domain":"old.example.com","Status":"offline"},` +
		`{"Domain":"files.example.com","Status":"online"}],"TotalNumber":3,"RequestId":"x"}}`
	st := openFake(t, deps, vfs.Config{"link_domains": "manual.example.com\nhttp://cdn.example.com"})
	ctx := context.Background()
	if _, err := st.Put(ctx, "/a.txt", strings.NewReader("hi"), vfs.PutOptions{Size: 2}); err != nil {
		t.Fatal(err)
	}
	info, err := st.PublicLinkInfo(ctx, "/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	type dd struct {
		host, scheme, kind string
		signable, def      bool
	}
	want := []dd{
		{tHost, "https", vfs.LinkDomainDefault, true, true},
		{tBucket + ".cos.accelerate.tencentcos.cn", "https", vfs.LinkDomainAccelerate, true, false},
		{"files.example.com", "https", vfs.LinkDomainCustomOrigin, true, false},
		{"plain.example.com", "http", vfs.LinkDomainCustomOrigin, true, false},
		{"www.example.com", "https", vfs.LinkDomainWebsite, false, false},
		{tBucket + ".cos-website.ap-guangzhou.myqcloud.com", "https", vfs.LinkDomainWebsite, false, false},
		{"cdn.example.com", "https", vfs.LinkDomainCDN, false, false},
		{"manual.example.com", "https", vfs.LinkDomainManual, true, false},
	}
	if len(info.Domains) != len(want) {
		t.Fatalf("域名数量 %d：%+v", len(info.Domains), info.Domains)
	}
	for i, w := range want {
		d := info.Domains[i]
		if d.Host != w.host || d.Scheme != w.scheme || d.Kind != w.kind || d.Signable != w.signable || d.Default != w.def {
			t.Errorf("第 %d 个域名 %+v，应为 %+v", i, d, w)
		}
	}
	if info.Domains[6].Note == "" || info.Domains[6].NoteEN == "" || !strings.Contains(info.Domains[6].Note, "回源鉴权") {
		t.Errorf("CDN 域名缺少说明：%+v", info.Domains[6])
	}
	if len(info.Warnings) != 0 || info.MaxExpires != 0 {
		t.Errorf("不应有提示：%v，上限 %v", info.Warnings, info.MaxExpires)
	}
	f.mu.Lock()
	origins, _ := json.Marshal(f.cdnBody["Filters"])
	f.mu.Unlock()
	if !strings.Contains(string(origins), `"origin"`) || !strings.Contains(string(origins), tBucket+".cos.ap-guangzhou.myqcloud.com") {
		t.Errorf("CDN 查询没有按源站过滤：%s", origins)
	}
	// 缓存：再查一次不发请求
	f.mu.Lock()
	before := f.calls["accelerate"] + f.calls["domain"] + f.calls["website"] + f.cdnCalls
	f.mu.Unlock()
	if _, err := st.PublicLinkInfo(ctx, "/a.txt"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	after := f.calls["accelerate"] + f.calls["domain"] + f.calls["website"] + f.cdnCalls
	bad := f.badSig
	f.mu.Unlock()
	if after != before {
		t.Errorf("5 分钟内应使用缓存，多发了 %d 次请求", after-before)
	}
	if bad {
		t.Error("有请求签名不正确")
	}
	// 自定义源站域名生成签名地址；CDN 域名不可签名
	l, err := st.PublicLink(ctx, "/a.txt", vfs.PublicLinkOptions{Domain: "files.example.com", Signed: true, Expires: 40 * time.Minute})
	if err != nil || !strings.HasPrefix(l.URL, "https://files.example.com/a.txt?q-sign-algorithm=sha1&q-ak=AKIDtest&") || !l.Signed {
		t.Fatalf("签名地址 %+v %v", l, err)
	}
	verifyQuerySig(t, l.URL, tKey)
	if _, err := st.PublicLink(ctx, "/a.txt", vfs.PublicLinkOptions{Domain: "cdn.example.com", Signed: true, Expires: time.Hour}); err == nil {
		t.Fatal("CDN 域名不应能签名")
	}
	l, err = st.PublicLink(ctx, "/a.txt", vfs.PublicLinkOptions{Domain: "cdn.example.com"})
	if err != nil || l.URL != "https://cdn.example.com/a.txt" {
		t.Fatalf("公开地址 %+v %v", l, err)
	}
	// 有效期不设上限
	if _, err := st.PublicLink(ctx, "/a.txt", vfs.PublicLinkOptions{Signed: true, Expires: 3 * 365 * 24 * time.Hour}); err != nil {
		t.Fatalf("长有效期应可签：%v", err)
	}
}

func TestLinkDomainsWarnings(t *testing.T) {
	f, deps := newFakeServer(t)
	denied := [2]string{"403", `<Error><Code>AccessDenied</Code></Error>`}
	f.resp["accelerate"], f.resp["domain"], f.resp["website"] = denied, denied, denied
	f.cdn = `{"Response":{"Error":{"Code":"UnauthorizedOperation.CdnCamUnauthorized","Message":"x"},"RequestId":"x"}}`
	st := openFake(t, deps, nil)
	info, err := st.PublicLinkInfo(context.Background(), "/")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Domains) != 1 || !info.Domains[0].Default || info.Domains[0].Host != tHost {
		t.Fatalf("应只有默认域名：%+v", info.Domains)
	}
	if len(info.Warnings) != 4 || len(info.WarningsEN) != 4 {
		t.Fatalf("应有 4 条提示：%v / %v", info.Warnings, info.WarningsEN)
	}
	all := strings.Join(info.Warnings, "\n")
	for _, w := range []string{"cos:GetBucketAccelerate", "cos:GetBucketDomain", "cos:GetBucketWebsite", "密钥没有 CDN 读权限（cdn:DescribeDomains）"} {
		if !strings.Contains(all, w) {
			t.Errorf("提示缺少 %s：%s", w, all)
		}
	}
	if strings.Contains(all, tKey) {
		t.Error("提示里不应有密钥")
	}
}

// 没开通 CDN、没配置任何域名：只有默认域名，没有提示。
func TestLinkDomainsNothingConfigured(t *testing.T) {
	f, deps := newFakeServer(t)
	f.cdn = `{"Response":{"Error":{"Code":"ResourceNotFound.CdnUserNotExists","Message":"x"},"RequestId":"x"}}`
	st := openFake(t, deps, vfs.Config{"domain": "myqcloud.com"})
	info, err := st.PublicLinkInfo(context.Background(), "/")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Domains) != 1 || info.Domains[0].Host != tBucket+".cos.ap-guangzhou.myqcloud.com" || len(info.Warnings) != 0 {
		t.Fatalf("%+v %v", info.Domains, info.Warnings)
	}
}

// 自定义端点：它就是默认域名，不查全球加速、静态网站、CDN。
func TestLinkDomainsCustomEndpoint(t *testing.T) {
	b := NewLinkBackend(nil, LinkOptions{Bucket: tBucket, Region: "ap-guangzhou", Domain: "tencentcos.cn", Endpoint: "cos.internal:8080", Secure: false,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != tBucket+".cos.internal:8080" || r.URL.Scheme != "http" || r.URL.Query().Has("accelerate") {
				t.Errorf("不应请求 %s", r.URL)
			}
			return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(`<Error><Code>NoSuchDomainConfiguration</Code></Error>`)), Request: r}, nil
		})})
	ds, warn, _, err := b.LinkDomains(context.Background())
	if err != nil || len(ds) != 1 || ds[0].Host != tBucket+".cos.internal:8080" || ds[0].Scheme != "http" || !ds[0].Default || len(warn) != 0 {
		t.Fatalf("%+v %v %v", ds, warn, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestObjectPublic(t *testing.T) {
	ctx := context.Background()
	anyonePolicy := func(resource, cond string) string {
		s := `{"statement":[{"principal":{"qcs":["qcs::cam::anyone:anyone"]},"effect":"allow","action":["name/cos:GetObject"],` +
			`"resource":["qcs::cos:ap-guangzhou:uid/1250000000:` + resource + `"]`
		if cond != "" {
			s += `,"condition":` + cond
		}
		return s + `}],"version":"2.0"}`
	}
	cases := []struct {
		name      string
		objPublic bool
		bucketACL [2]string
		policy    *[2]string
		key       string
		want      string // true / false / nil
		source    string
		warn      bool
	}{
		{name: "对象公共读、桶私有", objPublic: true, bucketACL: [2]string{"200", aclXML(false)}, key: "a.txt", want: "true", source: "object_acl", warn: true},
		{name: "对象继承、桶公共读", bucketACL: [2]string{"200", aclXML(true)}, key: "a.txt", want: "true", source: "bucket_acl"},
		{name: "对象继承、桶私有无策略", bucketACL: [2]string{"200", aclXML(false)}, key: "a.txt", want: "false", source: "bucket_acl"},
		{name: "策略允许整个桶", bucketACL: [2]string{"200", aclXML(false)}, policy: &[2]string{"200", anyonePolicy(tBucket+"/*", "")}, key: "a.txt", want: "true", source: "bucket_policy"},
		{name: "策略只允许别的目录", bucketACL: [2]string{"200", aclXML(false)}, policy: &[2]string{"200", anyonePolicy(tBucket+"/pub/*", "")}, key: "a.txt", want: "false", source: "bucket_acl"},
		{name: "策略允许本目录", bucketACL: [2]string{"200", aclXML(false)}, policy: &[2]string{"200", anyonePolicy(tBucket+"/pub/*", "")}, key: "pub/a.txt", want: "true", source: "bucket_policy"},
		{name: "旧资源写法", bucketACL: [2]string{"200", aclXML(false)}, policy: &[2]string{"200", anyonePolicy("prefix//1250000000/lemuni/*", "")}, key: "a.txt", want: "true", source: "bucket_policy"},
		{name: "策略带条件", bucketACL: [2]string{"200", aclXML(false)}, policy: &[2]string{"200", anyonePolicy(tBucket+"/*", `{"ip_equal":{"qcs:ip":["10.0.0.0/8"]}}`)}, key: "a.txt", want: "nil"},
		{name: "桶 ACL 无权限", bucketACL: [2]string{"403", `<Error><Code>AccessDenied</Code></Error>`}, key: "a.txt", want: "nil"},
		{name: "按桶判断（目录）", bucketACL: [2]string{"200", aclXML(true)}, key: "", want: "true", source: "bucket_acl"},
		{name: "按桶判断只允许子目录", bucketACL: [2]string{"200", aclXML(false)}, policy: &[2]string{"200", anyonePolicy(tBucket+"/pub/*", "")}, key: "", want: "false", source: "bucket_acl"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, deps := newFakeServer(t)
			f.resp["acl"] = c.bucketACL
			if c.policy != nil {
				f.resp["policy"] = *c.policy
			}
			if c.objPublic {
				f.objACL[c.key] = aclXML(true)
			}
			st := openFake(t, deps, nil)
			be := st.be
			pub, src, err := be.ObjectPublic(ctx, c.key)
			if err != nil {
				t.Fatal(err)
			}
			got := "nil"
			if pub != nil {
				got = strconv.FormatBool(*pub)
			}
			if got != c.want || src != c.source {
				t.Fatalf("得到 %s/%s，应为 %s/%s", got, src, c.want, c.source)
			}
			zh, en := be.PublicWarnings(c.key)
			if (len(zh) > 0) != c.warn || len(zh) != len(en) {
				t.Fatalf("权限提示 %v", zh)
			}
			if f.badSig {
				t.Fatal("有请求签名不正确")
			}
		})
	}
}

// PublicLinkInfo 经驱动包装后带上「对象公共、桶私有」的提示（前缀也要换算对）。
func TestPublicLinkInfoMismatchWarning(t *testing.T) {
	f, deps := newFakeServer(t)
	f.resp["acl"] = [2]string{"200", aclXML(false)}
	f.objACL["备份/x.txt"] = aclXML(true)
	st := openFake(t, deps, vfs.Config{"prefix": "备份"})
	ctx := context.Background()
	if _, err := st.Put(ctx, "/x.txt", strings.NewReader("hi"), vfs.PutOptions{Size: 2}); err != nil {
		t.Fatal(err)
	}
	info, err := st.PublicLinkInfo(ctx, "/x.txt")
	if err != nil {
		t.Fatal(err)
	}
	if info.Public == nil || !*info.Public || info.PublicSource != "object_acl" {
		t.Fatalf("权限 %+v", info)
	}
	if len(info.Warnings) != 1 || !strings.Contains(info.Warnings[0], "以存储桶权限为准") || len(info.WarningsEN) != 1 {
		t.Fatalf("提示 %v", info.Warnings)
	}
	l, err := st.PublicLink(ctx, "/x.txt", vfs.PublicLinkOptions{})
	if err != nil || l.URL != "https://"+tHost+"/%E5%A4%87%E4%BB%BD/x.txt" {
		t.Fatalf("%+v %v", l, err)
	}
}

func TestDriverDeclaresPublicLink(t *testing.T) {
	info := driver{}.Info()
	if len(info.Links) != 1 || info.Links[0] != vfs.LinkCapPublic {
		t.Fatalf("Links %v", info.Links)
	}
	ok := false
	for _, f := range info.Fields {
		if f.Key == "link_domains" {
			ok = f.Advanced && f.Type == "textarea"
		}
	}
	if !ok {
		t.Fatal("缺少访问域名配置项")
	}
	if _, err := ParseConfig(vfs.Config{"region": "ap-guangzhou", "bucket": tBucket, "secret_id": "a", "secret_key": "b", "link_domains": "a.com/path"}); err == nil {
		t.Fatal("带路径的访问域名应报错")
	}
	var _ vfs.PublicLinker = (*storage)(nil)
}
