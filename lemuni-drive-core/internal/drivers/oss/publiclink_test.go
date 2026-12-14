package oss

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 阿里云「在 URL 中包含签名（V1）」文档的示例待签字符串（GET、空 MD5 与类型、Expires=1141889120、/examplebucket/oss-api.pdf）。
// 文档里的签名值打了码，期望值用 Python 标准库 hmac/hashlib 独立算出（密钥取文档占位的 yourAccessKeySecret）。
func TestV1SignDocVector(t *testing.T) {
	sts := v1StringToSign("GET", "", "", "1141889120", nil, v1Resource("examplebucket", "oss-api.pdf", nil))
	if sts != "GET\n\n\n1141889120\n/examplebucket/oss-api.pdf" {
		t.Fatalf("待签字符串 %q", sts)
	}
	if got := signV1("yourAccessKeySecret", sts); got != "fFyfIhvVoqXaYqUfsc2Qvfi4mWo=" {
		t.Fatalf("签名 %s", got)
	}
	// CanonicalizedOSSHeaders：x-oss- 头按名称升序排列，每行以换行结束
	sts = v1StringToSign("PUT", "md5", "text/html", "Wed, 28 Dec 2022 10:27:41 GMT",
		map[string]string{"x-oss-meta-magic": "abracadabra", "x-oss-meta-author": "alice"}, "/oss-example/nelson")
	if sts != "PUT\nmd5\ntext/html\nWed, 28 Dec 2022 10:27:41 GMT\nx-oss-meta-author:alice\nx-oss-meta-magic:abracadabra\n/oss-example/nelson" {
		t.Fatalf("带头的待签字符串 %q", sts)
	}
	if r := v1Resource("b", "a b/中.txt", map[string]string{"response-content-type": "text/plain", "response-content-disposition": "attachment"}); r != "/b/a b/中.txt?response-content-disposition=attachment&response-content-type=text/plain" {
		t.Fatalf("CanonicalizedResource %s", r)
	}
}

// testV1Sig 是测试侧独立写的 V1 URL 签名。
func testV1Sig(sk, bucket, key, expires, disposition string) string {
	res := "/" + bucket + "/" + key
	if disposition != "" {
		res += "?response-content-disposition=" + disposition
	}
	m := hmac.New(sha1.New, []byte(sk))
	m.Write([]byte("GET\n\n\n" + expires + "\n" + res))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

func TestPresignURLV1(t *testing.T) {
	now := time.Unix(1700000000, 0)
	cfg, _ := ParseConfig(vfs.Config{"region": "cn-hangzhou", "bucket": "notes", "access_key_id": "LTAI+id", "access_key_secret": "TOPSECRET"})
	b := open(cfg, &http.Client{}, func() time.Time { return now }).Backend().(*backend)
	for _, host := range []string{"notes.oss-cn-hangzhou.aliyuncs.com", "files.example.com:8443"} {
		d := vfs.LinkDomain{Host: host, Scheme: "https", Signable: true}
		disp := objfs.ContentDisposition("报告 1.pdf")
		u, err := b.PresignURL(context.Background(), d, "dir/报告 #1.pdf", 40*time.Minute, disp)
		if err != nil {
			t.Fatal(err)
		}
		pu, err := url.Parse(u)
		if err != nil || pu.Host != host || pu.Path != "/dir/报告 #1.pdf" || strings.Contains(u, "TOPSECRET") {
			t.Fatalf("地址不对：%s", u)
		}
		q := pu.Query()
		exp := strconv.FormatInt(now.Add(40*time.Minute).Unix(), 10)
		if q.Get("OSSAccessKeyId") != "LTAI+id" || q.Get("Expires") != exp || q.Get("response-content-disposition") != disp {
			t.Fatalf("查询参数不对：%s", pu.RawQuery)
		}
		if q.Get("Signature") != testV1Sig("TOPSECRET", "notes", "dir/报告 #1.pdf", exp, disp) {
			t.Fatalf("签名不对：%s", u)
		}
	}
	// 有效期不设上限：一年后也照常签
	if b.MaxPublicExpiry() != 0 || !b.ManualSignable() {
		t.Fatal("OSS V1 签名应不设上限、手填域名可签")
	}
	if got := b.ObjectURL(vfs.LinkDomain{Host: "cdn.example.com", Scheme: "http"}, "a b/c#d.txt"); got != "http://cdn.example.com/a%20b/c%23d.txt" {
		t.Fatalf("公开地址 %s", got)
	}
}

// 经 FS 生成的签名地址能从（校验 V1 签名的）假 OSS 下载。
func TestPublicLinkDownload(t *testing.T) {
	f := newFakeOSS(t)
	fs := openFake(t, f, "p", 0)
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		io.WriteString(w, `{"Code":"Forbidden.RAM","Message":"no"}`)
	}))
	defer cdn.Close()
	fs.Backend().(*backend).cdnBase = cdn.URL
	ctx := context.Background()
	if _, err := fs.Put(ctx, "/a/报告 #1.txt", strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}
	info, err := fs.PublicLinkInfo(ctx, "/a/报告 #1.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Domains) == 0 || !info.Domains[0].Default || !info.Domains[0].Signable || info.MaxExpires != 0 {
		t.Fatalf("域名信息 %+v", info)
	}
	found := false
	for _, w := range info.Warnings {
		found = found || strings.Contains(w, "cdn:DescribeUserDomains")
	}
	if !found {
		t.Fatalf("CDN 没权限时应有提示：%v", info.Warnings)
	}
	lk, err := fs.PublicLink(ctx, "/a/报告 #1.txt", vfs.PublicLinkOptions{Signed: true, Expires: 40 * time.Minute, Download: true})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(lk.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "hello" || f.v1 == 0 {
		t.Fatalf("签名地址下载 %d %q（V1 请求 %d 个）", resp.StatusCode, body, f.v1)
	}
	if f.badSigs != 0 {
		t.Fatalf("有 %d 个请求签名校验失败", f.badSigs)
	}
	plain, err := fs.PublicLink(ctx, "/a/报告 #1.txt", vfs.PublicLinkOptions{})
	if err != nil || plain.Signed || !strings.HasSuffix(plain.URL, "/p/a/%E6%8A%A5%E5%91%8A%20%231.txt") {
		t.Fatalf("不带签名的地址 %+v %v", plain, err)
	}
}

// ---------------- 脚本化的假服务端：所有主机的请求都转到它 ----------------

type rewriteTransport struct{ target *url.URL }

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.URL.Scheme, r2.URL.Host = rt.target.Scheme, rt.target.Host
	r2.Host = r.URL.Host
	return http.DefaultTransport.RoundTrip(r2)
}

type scripted struct {
	mu   sync.Mutex
	hits map[string]int // 主机 + 子资源 → 次数
	// 返回值：状态码与响应体，按子资源（acl、objectAcl、policy、cname、transferAcceleration、publicAccessBlock、cdn）
	resp map[string][2]string
	t    *testing.T
}

func testRPCSign(q url.Values, sk string) string {
	var ks []string
	for k, vs := range q {
		if k == "Signature" {
			continue
		}
		for _, v := range vs {
			ks = append(ks, testURIEncode(k, false)+"="+testURIEncode(v, false))
		}
	}
	sort.Strings(ks)
	m := hmac.New(sha1.New, []byte(sk+"&"))
	m.Write([]byte("GET&%2F&" + testURIEncode(strings.Join(ks, "&"), false)))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

func (s *scripted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sub := ""
	if r.Host == "cdn.aliyuncs.com" {
		sub = "cdn"
		if q.Get("Action") != "DescribeUserDomains" || q.Get("Version") != "2018-05-10" || q.Get("AccessKeyId") != "LTAIx" ||
			q.Get("Signature") != testRPCSign(q, "sk") {
			w.WriteHeader(400)
			io.WriteString(w, `{"Code":"IncompleteSignature"}`)
			return
		}
	} else {
		for _, k := range []string{"acl", "objectAcl", "policy", "cname", "transferAcceleration", "publicAccessBlock"} {
			if q.Has(k) {
				sub = k
			}
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "OSS4-HMAC-SHA256 ") {
			w.WriteHeader(403)
			return
		}
	}
	s.mu.Lock()
	s.hits[r.Host+"?"+sub]++
	rv, ok := s.resp[sub]
	s.mu.Unlock()
	if !ok {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", "5")
			return
		}
		w.WriteHeader(404)
		io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
		return
	}
	code, _ := strconv.Atoi(rv[0])
	w.WriteHeader(code)
	io.WriteString(w, rv[1])
}

func newScripted(t *testing.T, resp map[string][2]string) (*scripted, *http.Client) {
	s := &scripted{hits: map[string]int{}, resp: resp, t: t}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return s, &http.Client{Transport: rewriteTransport{u}}
}

func scriptedBackend(t *testing.T, cfg vfs.Config, resp map[string][2]string) (*scripted, *objfs.FS) {
	base := vfs.Config{"region": "cn-hangzhou", "bucket": "notes", "access_key_id": "LTAIx", "access_key_secret": "sk"}
	for k, v := range cfg {
		base[k] = v
	}
	c, err := ParseConfig(base)
	if err != nil {
		t.Fatal(err)
	}
	s, client := newScripted(t, resp)
	return s, open(c, client, time.Now)
}

const cnameXML = `<?xml version="1.0" encoding="UTF-8"?><ListCnameResult><Bucket>notes</Bucket>
<Cname><Domain>img.example.com</Domain><Status>Enabled</Status><Certificate><Type>CAS</Type><CertId>1-cn-hangzhou</CertId><Status>Enabled</Status></Certificate></Cname>
<Cname><Domain>old.example.com</Domain><Status>Disabled</Status></Cname>
<Cname><Domain>plain.example.com</Domain><Status>Enabled</Status></Cname>
<Cname><Domain>bad/x.com</Domain><Status>Enabled</Status></Cname>
</ListCnameResult>`

const cdnJSON = `{"Domains":{"PageData":[
{"DomainName":"cdn.example.com","DomainStatus":"online","SslProtocol":"on","Sources":{"Source":[{"Type":"oss","Content":"notes.oss-cn-hangzhou.aliyuncs.com"}]}},
{"DomainName":"other.example.com","DomainStatus":"online","SslProtocol":"on","Sources":{"Source":[{"Type":"oss","Content":"other.oss-cn-hangzhou.aliyuncs.com"}]}},
{"DomainName":"off.example.com","DomainStatus":"offline","SslProtocol":"off","Sources":{"Source":[{"Type":"oss","Content":"notes.oss-cn-hangzhou.aliyuncs.com"}]}},
{"DomainName":"http-cdn.example.com","DomainStatus":"online","SslProtocol":"off","Sources":{"Source":[{"Type":"domain","Content":"NOTES.oss-cn-hangzhou.aliyuncs.com"}]}}
]},"TotalCount":4,"PageNumber":1,"PageSize":500}`

func TestLinkDomainsDiscovery(t *testing.T) {
	s, fs := scriptedBackend(t, vfs.Config{"link_domains": "https://mine.example.com\nimg.example.com"}, map[string][2]string{
		"transferAcceleration": {"200", `<TransferAccelerationConfiguration><Enabled>true</Enabled></TransferAccelerationConfiguration>`},
		"cname":                {"200", cnameXML},
		"cdn":                  {"200", cdnJSON},
		"acl":                  {"200", `<AccessControlPolicy><AccessControlList><Grant>private</Grant></AccessControlList></AccessControlPolicy>`},
	})
	ctx := context.Background()
	info, err := fs.PublicLinkInfo(ctx, "/")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range info.Domains {
		got = append(got, d.Kind+":"+d.Scheme+"://"+d.Host+":"+strconv.FormatBool(d.Signable))
	}
	want := []string{
		"default:https://notes.oss-cn-hangzhou.aliyuncs.com:true",
		"accelerate:https://notes.oss-accelerate.aliyuncs.com:true",
		"custom_origin:https://img.example.com:true",
		"custom_origin:http://plain.example.com:true",
		"cdn:https://cdn.example.com:false",
		"cdn:http://http-cdn.example.com:false",
		"manual:https://mine.example.com:true",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("域名：\n%s\n期望\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !info.Domains[0].Default || info.Domains[4].Note == "" || info.Domains[4].NoteEN == "" || len(info.Warnings) != 0 {
		t.Fatalf("默认标记 / 说明 / 提示不对：%+v %v", info.Domains, info.Warnings)
	}
	if info.Public == nil || *info.Public || info.PublicSource != "bucket_acl" {
		t.Fatalf("私有桶判断 %v %s", info.Public, info.PublicSource)
	}
	// 5 分钟内不再查域名
	before := s.hits["cdn.aliyuncs.com?cdn"]
	if _, err := fs.PublicLinkInfo(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	if s.hits["cdn.aliyuncs.com?cdn"] != before || s.hits["notes.oss-cn-hangzhou.aliyuncs.com?cname"] != 1 {
		t.Fatalf("域名列表应缓存：%v", s.hits)
	}
	// CDN 域名上不能签名；CNAME 上签名地址主机正确
	if _, err := fs.PublicLink(ctx, "/x.txt", vfs.PublicLinkOptions{Domain: "cdn.example.com", Signed: true, Expires: time.Hour}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("CDN 域名签名应报 ErrInvalidArgument：%v", err)
	}
	lk, err := fs.PublicLink(ctx, "/x.txt", vfs.PublicLinkOptions{Domain: "img.example.com", Signed: true, Expires: 365 * 24 * time.Hour})
	if err != nil || !strings.HasPrefix(lk.URL, "https://img.example.com/x.txt?OSSAccessKeyId=LTAIx&Expires=") {
		t.Fatalf("CNAME 签名地址 %+v %v", lk, err)
	}
}

func TestLinkDomainsWarnings(t *testing.T) {
	_, fs := scriptedBackend(t, vfs.Config{"internal": true}, map[string][2]string{
		"transferAcceleration": {"403", `<Error><Code>AccessDenied</Code><Message>x</Message></Error>`},
		"cname":                {"403", `<Error><Code>AccessDenied</Code><Message>x</Message></Error>`},
		"cdn":                  {"403", `{"Code":"Forbidden.RAM","Message":"User not authorized"}`},
	})
	ds, warn, warnEN, err := fs.Backend().(*backend).LinkDomains(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 2 || ds[0].Host != "notes.oss-cn-hangzhou.aliyuncs.com" || !ds[0].Default ||
		ds[1].Host != "notes.oss-cn-hangzhou-internal.aliyuncs.com" || ds[1].Default || ds[1].Note == "" {
		t.Fatalf("内网访问时的默认域名 %+v", ds)
	}
	all := strings.Join(warn, "\n")
	if len(warn) != 3 || len(warnEN) != 3 || !strings.Contains(all, "oss:GetBucketTransferAcceleration") ||
		!strings.Contains(all, "oss:ListCname") || !strings.Contains(all, "cdn:DescribeUserDomains") {
		t.Fatalf("提示 %v %v", warn, warnEN)
	}
	// 没开通 CDN、没有配置时不提示
	_, fs2 := scriptedBackend(t, nil, map[string][2]string{
		"cdn": {"400", `{"Code":"CdnServiceNotOpened","Message":"x"}`},
	})
	ds, warn, _, err = fs2.Backend().(*backend).LinkDomains(context.Background())
	if err != nil || len(ds) != 1 || len(warn) != 0 {
		t.Fatalf("没开通时 %+v %v %v", ds, warn, err)
	}
}

const (
	aclPrivate = `<AccessControlPolicy><AccessControlList><Grant>private</Grant></AccessControlList></AccessControlPolicy>`
	aclPublic_ = `<AccessControlPolicy><AccessControlList><Grant>public-read</Grant></AccessControlList></AccessControlPolicy>`
	objDefault = `<AccessControlPolicy><AccessControlList><Grant>default</Grant></AccessControlList></AccessControlPolicy>`
)

func TestObjectPublic(t *testing.T) {
	noCDN := [2]string{"400", `{"Code":"CdnServiceNotOpened"}`}
	pol := func(s string) [2]string { return [2]string{"200", s} }
	cases := []struct {
		name string
		resp map[string][2]string
		p    string
		pub  string // true / false / nil
		src  string
		warn string
	}{
		{"桶公共读、对象继承", map[string][2]string{"acl": {"200", aclPublic_}, "objectAcl": {"200", objDefault}}, "/f.txt", "true", "bucket_acl", ""},
		{"桶公共读、对象私有", map[string][2]string{"acl": {"200", aclPublic_}, "objectAcl": {"200", aclPrivate}}, "/f.txt", "false", "object_acl", "与存储桶"},
		{"桶私有、对象公共读", map[string][2]string{"acl": {"200", aclPrivate}, "objectAcl": {"200", aclPublic_}}, "/f.txt", "true", "object_acl", "与存储桶"},
		{"桶策略匿名可读", map[string][2]string{"acl": {"200", aclPrivate}, "objectAcl": {"200", objDefault},
			"policy": pol(`{"Version":"1","Statement":[{"Effect":"Allow","Principal":["*"],"Action":["oss:GetObject"],"Resource":["acs:oss:*:123:notes/*"]}]}`)}, "/f.txt", "true", "bucket_policy", ""},
		{"桶策略带条件", map[string][2]string{"acl": {"200", aclPrivate}, "objectAcl": {"200", objDefault},
			"policy": pol(`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"oss:*","Resource":"acs:oss:*:*:notes/*","Condition":{"IpAddress":{"acs:SourceIp":["1.2.3.4"]}}}]}`)}, "/f.txt", "nil", "", ""},
		{"桶策略显式拒绝", map[string][2]string{"acl": {"200", aclPublic_}, "objectAcl": {"200", objDefault},
			"policy": pol(`{"Statement":[{"Effect":"Deny","Principal":["*"],"Action":["oss:GetObject"],"Resource":["acs:oss:*:*:notes/*"]}]}`)}, "/f.txt", "false", "bucket_policy", ""},
		{"没权限查对象 ACL", map[string][2]string{"acl": {"200", aclPublic_}, "objectAcl": {"403", `<Error><Code>AccessDenied</Code></Error>`}}, "/f.txt", "nil", "", ""},
		{"没权限查桶策略", map[string][2]string{"acl": {"200", aclPrivate}, "policy": {"403", `<Error><Code>AccessDenied</Code></Error>`}}, "/", "nil", "", ""},
		{"阻止公共访问", map[string][2]string{"acl": {"200", aclPublic_},
			"publicAccessBlock": {"200", `<PublicAccessBlockConfiguration><BlockPublicAccess>true</BlockPublicAccess></PublicAccessBlockConfiguration>`}}, "/", "false", "bucket_acl", "阻止公共访问"},
	}
	for _, c := range cases {
		c.resp["cdn"] = noCDN
		_, fs := scriptedBackend(t, nil, c.resp)
		lfs := &linkFS{FS: fs}
		info, err := lfs.PublicLinkInfo(context.Background(), c.p)
		if err != nil {
			t.Fatalf("%s：%v", c.name, err)
		}
		got := "nil"
		if info.Public != nil {
			got = strconv.FormatBool(*info.Public)
		}
		w := strings.Join(info.Warnings, "\n")
		if got != c.pub || info.PublicSource != c.src || (c.warn == "" && w != "") || !strings.Contains(w, c.warn) || len(info.WarningsEN) != len(info.Warnings) {
			t.Errorf("%s：public=%s source=%s warnings=%q", c.name, got, info.PublicSource, w)
		}
	}
}

func TestPolicyPublic(t *testing.T) {
	cases := []struct {
		policy, key         string
		allow, deny, unsure bool
	}{
		{`{"Statement":[{"Effect":"Allow","Principal":["*"],"Action":["oss:GetObject"],"Resource":["acs:oss:*:*:notes/pub/*"]}]}`, "pub/a/b.txt", true, false, false},
		{`{"Statement":[{"Effect":"Allow","Principal":["*"],"Action":["oss:GetObject"],"Resource":["acs:oss:*:*:notes/pub/*"]}]}`, "priv/a.txt", false, false, false},
		{`{"Statement":[{"Effect":"Allow","Principal":["*"],"Action":["oss:GetObject"],"Resource":["acs:oss:*:*:notes/pub/*"]}]}`, "", false, false, true},
		{`{"Statement":[{"Effect":"Allow","Principal":["123"],"Action":["oss:GetObject"],"Resource":["acs:oss:*:*:notes/*"]}]}`, "a", false, false, false},
		{`{"Statement":[{"Effect":"Allow","Principal":["*"],"Action":["oss:PutObject"],"Resource":["acs:oss:*:*:notes/*"]}]}`, "a", false, false, false},
		{`{"Statement":[{"Effect":"Allow","Principal":["*"],"Action":["oss:Get*"],"Resource":["acs:oss:*:*:other/*"]}]}`, "a", false, false, false},
		{`{"Statement":[{"Effect":"Allow","Principal":["*"],"Action":"*","Resource":"acs:oss:*:*:notes/*"}]}`, "", true, false, false},
		{`{"Statement":[{"Effect":"Allow","Principal":["*"],"Action":["oss:GetObject"],"Resource":["acs:oss:*:*:notes/a.txt"]}]}`, "a.txt", true, false, false},
	}
	for i, c := range cases {
		a, d, u, err := policyPublic([]byte(c.policy), "notes", c.key)
		if err != nil || a != c.allow || d != c.deny || u != c.unsure {
			t.Errorf("第 %d 个：allow=%v deny=%v unsure=%v err=%v", i, a, d, u, err)
		}
	}
}

func TestDriverInfoLinks(t *testing.T) {
	info := driver{}.Info()
	if len(info.Links) != 1 || info.Links[0] != vfs.LinkCapPublic {
		t.Fatalf("Links %v", info.Links)
	}
	found := false
	for _, f := range info.Fields {
		found = found || f.Key == "link_domains"
	}
	if !found {
		t.Fatal("缺少访问域名配置项")
	}
	if _, err := ParseConfig(vfs.Config{"region": "cn-hangzhou", "bucket": "notes", "access_key_id": "a", "access_key_secret": "s",
		"link_domains": "https://x.com/path"}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("访问域名带路径应报错：%v", err)
	}
	st, err := driver{}.Open(context.Background(), vfs.Config{"region": "cn-hangzhou", "bucket": "notes", "access_key_id": "a", "access_key_secret": "s"},
		vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.(vfs.PublicLinker); !ok {
		t.Fatal("oss 存储应实现 vfs.PublicLinker")
	}
}
