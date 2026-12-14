package s3

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func TestDriverInfoLinks(t *testing.T) {
	info := driver{}.Info()
	if len(info.Links) != 1 || info.Links[0] != vfs.LinkCapPublic {
		t.Fatalf("Links %v", info.Links)
	}
	found := false
	for _, f := range info.Fields {
		if f.Key == "link_domains" {
			found = f.Advanced && strings.Contains(f.Help, "只能生成不带签名")
		}
	}
	if !found {
		t.Fatal("缺少访问域名配置项")
	}
	_, err := ParseConfig(vfs.Config{"provider": "aws", "bucket": "lemuni-test", "access_key": "a", "secret_key": "b",
		"link_domains": "files.example.com/path"})
	if !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("访问域名带路径应报错：%v", err)
	}
}

// 进程内 gofakes3（路径风格）：默认域名、不带签名与带签名的地址都能下载，手填域名只能不带签名。
func TestPublicLinkFake(t *testing.T) {
	srv, _ := fakeS3(t, "lemuni-test")
	st, err := driver{}.Open(context.Background(), vfs.Config{
		"provider": "minio", "endpoint": srv.URL, "bucket": "lemuni-test", "access_key": "AKTEST", "secret_key": "SKTEST",
		"prefix": "根", "link_domains": "files.example.com",
	}, vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := st.Put(ctx, "/a b/报告.txt", strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}
	pl := st.(vfs.PublicLinker)
	info, err := pl.PublicLinkInfo(ctx, "/a b/报告.txt")
	if err != nil {
		t.Fatal(err)
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	if len(info.Domains) != 2 || info.Domains[0].Host != host || info.Domains[0].Scheme != "http" || !info.Domains[0].Default ||
		!info.Domains[0].Signable || info.Domains[1].Host != "files.example.com" || info.Domains[1].Signable {
		t.Fatalf("域名 %+v", info.Domains)
	}
	if info.MaxExpires != 7*24*time.Hour {
		t.Fatalf("上限 %v", info.MaxExpires)
	}
	if info.Public != nil {
		t.Fatalf("gofakes3 不支持 ACL 与策略，应判断不了：%v", *info.Public)
	}

	l, err := pl.PublicLink(ctx, "/a b/报告.txt", vfs.PublicLinkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if l.URL != srv.URL+"/lemuni-test/"+objfs.EscapeKey("根/a b/报告.txt") {
		t.Fatalf("不带签名的地址 %s", l.URL)
	}
	if body := mustGet(t, l.URL); body != "hello" {
		t.Fatalf("下载内容 %q", body)
	}
	l, err = pl.PublicLink(ctx, "/a b/报告.txt", vfs.PublicLinkOptions{Signed: true, Expires: 40 * time.Minute, Download: true})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(l.URL)
	if u.Host != host || u.Query().Get("X-Amz-Expires") != "2400" || !strings.Contains(u.Query().Get("response-content-disposition"), "attachment") {
		t.Fatalf("带签名的地址 %s", l.URL)
	}
	if body := mustGet(t, l.URL); body != "hello" {
		t.Fatalf("下载内容 %q", body)
	}
	// 手填域名：不带签名、直接拼对象键
	l, err = pl.PublicLink(ctx, "/a b/报告.txt", vfs.PublicLinkOptions{Domain: "files.example.com"})
	if err != nil || l.URL != "https://files.example.com/"+objfs.EscapeKey("根/a b/报告.txt") {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := pl.PublicLink(ctx, "/a b/报告.txt", vfs.PublicLinkOptions{Domain: "files.example.com", Signed: true, Expires: time.Hour}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("手填域名不能签名：%v", err)
	}
	if _, err := pl.PublicLink(ctx, "/a b/报告.txt", vfs.PublicLinkOptions{Signed: true, Expires: 7*24*time.Hour + time.Second}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("超过 7 天：%v", err)
	}
	if _, err := pl.PublicLink(ctx, "/a b", vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrIsDir) {
		t.Fatalf("目录：%v", err)
	}
}

func mustGet(t *testing.T, u string) string {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("GET 返回 %d：%s", resp.StatusCode, b)
	}
	return string(b)
}

// 虚拟主机风格与 AWS 地域端点：不连网就能算出默认域名与签名地址。
func TestPublicLinkVirtualHost(t *testing.T) {
	for _, tc := range []struct {
		ep, host string
	}{
		// minio-go 对 AWS 默认用双栈地域端点，与内核自己下载用的直链一致
		{"https://s3.ap-northeast-1.amazonaws.com", "lemuni-test.s3.dualstack.ap-northeast-1.amazonaws.com"},
		{"https://obs.cn-north-4.myhuaweicloud.com:443", "lemuni-test.obs.cn-north-4.myhuaweicloud.com"},
	} {
		b, err := NewBackend(BackendOptions{Label: "S3", Endpoint: strings.TrimPrefix(tc.ep, "https://"), Secure: true, Region: "ap-northeast-1",
			Bucket: "lemuni-test", AccessKey: "AK", SecretKey: "SK", Transport: http.DefaultTransport})
		if err != nil {
			t.Fatal(err)
		}
		lb := WithPublicLinks(b)
		ds, _, _, _ := lb.LinkDomains(context.Background())
		if len(ds) != 1 || ds[0].Host != tc.host || ds[0].Scheme != "https" {
			t.Fatalf("%s 默认域名 %+v", tc.ep, ds)
		}
		if u := lb.ObjectURL(ds[0], "a/b c.txt"); u != "https://"+tc.host+"/a/b%20c.txt" {
			t.Fatalf("地址 %s", u)
		}
		su, err := lb.PresignURL(context.Background(), ds[0], "a/b c.txt", 7*24*time.Hour, "")
		if err != nil || !strings.HasPrefix(su, "https://"+tc.host+"/a/b%20c.txt?") || !strings.Contains(su, "X-Amz-Expires=604800") {
			t.Fatalf("签名地址 %s %v", su, err)
		}
		if _, err := lb.PresignURL(context.Background(), vfs.LinkDomain{Host: "files.example.com", Scheme: "https"}, "a", time.Hour, ""); !errors.Is(err, vfs.ErrInvalidArgument) {
			t.Fatalf("别的域名不能签名：%v", err)
		}
		lb.ManualBucketPath = true
		if u := lb.ObjectURL(vfs.LinkDomain{Host: "files.example.com", Scheme: "https"}, "k"); u != "https://files.example.com/lemuni-test/k" {
			t.Fatalf("账号型手填域名 %s", u)
		}
	}
}

// aclServer 按场景回应桶策略、桶策略状态、对象 ACL、桶 ACL。
type aclScenario struct {
	policy    string // 空：NoSuchBucketPolicy；"403"：没权限
	status    string // 空：不支持（501）
	objectACL string // 空：403
	bucketACL string // 空：403
}

type aclServer struct {
	aclScenario
	mu           sync.Mutex
	unsignedSeen bool
}

func (s *aclServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !strings.Contains(r.Header.Get("Authorization"), "Credential=AK/") {
		s.unsignedSeen = true
	}
	q := r.URL.Query()
	bucketReq := r.URL.Path == "/bkt"
	deny := func() {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code></Error>`)
	}
	switch {
	case bucketReq && q.Has("policy"):
		switch s.policy {
		case "":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `<Error><Code>NoSuchBucketPolicy</Code></Error>`)
		case "403":
			deny()
		default:
			_, _ = io.WriteString(w, s.policy)
		}
	case bucketReq && q.Has("policyStatus"):
		if s.status == "" {
			w.WriteHeader(http.StatusNotImplemented)
			return
		}
		_, _ = io.WriteString(w, `<PolicyStatus><IsPublic>`+s.status+`</IsPublic></PolicyStatus>`)
	case bucketReq && q.Has("acl"):
		if s.bucketACL == "" {
			deny()
			return
		}
		_, _ = io.WriteString(w, s.bucketACL)
	case q.Has("acl"):
		if r.URL.EscapedPath() != "/bkt/dir/%E6%96%87%20%E4%BB%B6.txt" || s.objectACL == "" {
			deny()
			return
		}
		_, _ = io.WriteString(w, s.objectACL)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

func acl(public bool) string {
	g := `<Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="CanonicalUser"><ID>owner</ID></Grantee><Permission>FULL_CONTROL</Permission></Grant>`
	if public {
		g += `<Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="Group"><URI>http://acs.amazonaws.com/groups/global/AllUsers</URI></Grantee><Permission>READ</Permission></Grant>`
	}
	return `<?xml version="1.0" encoding="UTF-8"?><AccessControlPolicy><Owner><ID>owner</ID></Owner><AccessControlList>` + g + `</AccessControlList></AccessControlPolicy>`
}

func TestObjectPublic(t *testing.T) {
	const anonGet = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":["*"]},"Action":["s3:GetObject"],"Resource":["arn:aws:s3:::bkt/*"]}]}`
	const anonPrefix = `{"Statement":{"Effect":"Allow","Principal":"*","Action":"s3:Get*","Resource":"arn:aws:s3:::bkt/pub/*"}}`
	key := "dir/文 件.txt"
	for _, tc := range []struct {
		name string
		srv  aclScenario
		key  string
		want string // true / false / nil
		src  string
	}{
		{"桶策略公开", aclScenario{policy: anonGet}, key, "true", "bucket_policy"},
		{"桶策略只公开别的前缀+对象私有", aclScenario{policy: anonPrefix, objectACL: acl(false)}, key, "false", "object_acl"},
		{"桶策略只公开别的前缀+按桶判断+桶 ACL 私有", aclScenario{policy: anonPrefix, bucketACL: acl(false)}, "", "false", "bucket_acl"},
		{"没有桶策略+对象 ACL 公开", aclScenario{objectACL: acl(true)}, key, "true", "object_acl"},
		{"没有桶策略+对象 ACL 私有", aclScenario{objectACL: acl(false), bucketACL: acl(true)}, key, "false", "object_acl"},
		{"没有桶策略+对象 ACL 无权限+桶 ACL 公开", aclScenario{bucketACL: acl(true)}, key, "true", "bucket_acl"},
		{"桶策略无权限+策略状态公开", aclScenario{policy: "403", status: "true"}, key, "true", "bucket_policy"},
		{"桶策略无权限+策略状态不公开+对象私有", aclScenario{policy: "403", status: "false", objectACL: acl(false)}, key, "false", "object_acl"},
		{"桶策略无权限+不支持状态+对象私有", aclScenario{policy: "403", objectACL: acl(false)}, key, "nil", ""},
		{"全都没权限", aclScenario{policy: "403"}, key, "nil", ""},
		{"有条件的匿名策略", aclScenario{policy: `{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bkt/*","Condition":{"IpAddress":{"aws:SourceIp":"1.2.3.4/32"}}}]}`, objectACL: acl(false)}, key, "nil", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &aclServer{aclScenario: tc.srv}
			srv := httptest.NewServer(s)
			defer srv.Close()
			b, err := NewBackend(BackendOptions{Label: "S3", Endpoint: strings.TrimPrefix(srv.URL, "http://"), Secure: false, Region: "us-east-1",
				Bucket: "bkt", AccessKey: "AK", SecretKey: "SK", PathStyle: true, Transport: http.DefaultTransport})
			if err != nil {
				t.Fatal(err)
			}
			pub, src, err := WithPublicLinks(b).ObjectPublic(context.Background(), tc.key)
			got := "nil"
			if pub != nil {
				got = map[bool]string{true: "true", false: "false"}[*pub]
			}
			if err != nil || got != tc.want || src != tc.src {
				t.Fatalf("得到 %s %q %v，应为 %s %q", got, src, err, tc.want, tc.src)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.unsignedSeen {
				t.Fatal("请求没有签名")
			}
		})
	}
}

func TestPolicyParse(t *testing.T) {
	for _, tc := range []struct {
		policy, key string
		want        tri
	}{
		{`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:*","Resource":"arn:aws:s3:::bkt/*"}]}`, "a/b", yes},
		{`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"*","Resource":"*"}]}`, "", yes},
		{`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bkt/pub/*"}]}`, "", no},
		{`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bkt/pub/*"}]}`, "pub/x", yes},
		{`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:ListBucket","Resource":"arn:aws:s3:::bkt"}]}`, "a", no},
		{`{"Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::1:root"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::bkt/*"}]}`, "a", no},
		{`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bkt/*"},{"Effect":"Deny","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::bkt/secret/*"}]}`, "secret/x", no},
		{`{"Statement":[{"Effect":"Allow","NotPrincipal":{"AWS":"x"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::bkt/*"}]}`, "a", unknown},
		{`not json`, "a", unknown},
	} {
		if got := policyAllowsAnonymousGet([]byte(tc.policy), "bkt", tc.key); got != tc.want {
			t.Errorf("%s key=%q：%v，应为 %v", tc.policy, tc.key, got, tc.want)
		}
	}
	if !wildMatch("a*b?c", "aXXbYc") || wildMatch("a*b", "ab/c") || !wildMatch("*", "") {
		t.Fatal("通配匹配不对")
	}
}
