package ossaccount

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/objacct"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/oss"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

const (
	testAK = "LTAI5tAccount"
	testSK = "account-secret"
)

var testBuckets = []struct{ name, region, class string }{
	{"notes-hz", "cn-hangzhou", "Standard"},
	{"photos-sh", "cn-shanghai", "IA"},
}

// fakeOSS 校验 V4 签名（测试侧独立实现），服务域名上的 GET / 返回存储桶列表（每页一个），
// 存储桶域名上的请求翻译成 S3 路径风格交给 gofakes3。
type fakeOSS struct {
	mu      sync.Mutex
	badSigs int
	hosts   map[string]bool
	lists   int
	h       http.Handler
}

func enc(s string, slash bool) string {
	const hexd = "0123456789ABCDEF"
	var b []byte
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.~", c) >= 0 || (slash && c == '/') {
			b = append(b, c)
		} else {
			b = append(b, '%', hexd[c>>4], hexd[c&15])
		}
	}
	return string(b)
}

func mac(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

func checkSig(r *http.Request, region, uri string) bool {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "OSS4-HMAC-SHA256 ") {
		return false
	}
	fields := map[string]string{}
	for _, part := range strings.Split(strings.TrimPrefix(auth, "OSS4-HMAC-SHA256 "), ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok {
			fields[k] = v
		}
	}
	cred := strings.Split(fields["Credential"], "/")
	if len(cred) != 5 || cred[0] != testAK || cred[2] != region {
		return false
	}
	var hn []string
	for k := range r.Header {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-oss-") || lk == "content-type" || lk == "content-md5" {
			hn = append(hn, lk)
		}
	}
	sort.Strings(hn)
	var hb strings.Builder
	for _, k := range hn {
		hb.WriteString(k + ":" + strings.TrimSpace(r.Header.Get(k)) + "\n")
	}
	var qs []string
	for k, vs := range r.URL.Query() {
		for _, v := range vs {
			if v == "" {
				qs = append(qs, enc(k, false))
			} else {
				qs = append(qs, enc(k, false)+"="+enc(v, false))
			}
		}
	}
	sort.Strings(qs)
	cr := r.Method + "\n" + uri + "\n" + strings.Join(qs, "&") + "\n" + hb.String() + "\n\nUNSIGNED-PAYLOAD"
	sum := sha256.Sum256([]byte(cr))
	date := cred[1]
	sts := "OSS4-HMAC-SHA256\n" + r.Header.Get("x-oss-date") + "\n" + date + "/" + region + "/oss/aliyun_v4_request\n" + hex.EncodeToString(sum[:])
	k := mac([]byte("aliyun_v4"+testSK), date)
	k = mac(k, region)
	k = mac(k, "oss")
	k = mac(k, "aliyun_v4_request")
	return fields["Signature"] == hex.EncodeToString(mac(k, sts))
}

func (f *fakeOSS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	deny := func() {
		f.mu.Lock()
		f.badSigs++
		f.mu.Unlock()
		w.WriteHeader(403)
		_, _ = io.WriteString(w, `<Error><Code>SignatureDoesNotMatch</Code><Message>x</Message></Error>`)
	}
	if r.Host == "oss-cn-hangzhou.aliyuncs.com" {
		if !checkSig(r, "cn-hangzhou", "/") || r.URL.Path != "/" {
			deny()
			return
		}
		f.mu.Lock()
		f.lists++
		f.mu.Unlock()
		marker := r.URL.Query().Get("marker")
		idx := 0
		for i, b := range testBuckets {
			if b.name == marker {
				idx = i + 1
			}
		}
		var sb strings.Builder
		sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListAllMyBucketsResult>`)
		if idx+1 < len(testBuckets) {
			fmt.Fprintf(&sb, `<IsTruncated>true</IsTruncated><NextMarker>%s</NextMarker>`, testBuckets[idx].name)
		}
		sb.WriteString(`<Owner><ID>1234567890123456</ID><DisplayName>1234567890123456</DisplayName></Owner><Buckets>`)
		if idx < len(testBuckets) {
			b := testBuckets[idx]
			fmt.Fprintf(&sb, `<Bucket><CreationDate>2026-02-0%dT10:00:00.000Z</CreationDate><ExtranetEndpoint>oss-%s.aliyuncs.com</ExtranetEndpoint>`+
				`<IntranetEndpoint>oss-%s-internal.aliyuncs.com</IntranetEndpoint><Location>oss-%s</Location><Name>%s</Name><Region>%s</Region>`+
				`<StorageClass>%s</StorageClass></Bucket>`, idx+1, b.region, b.region, b.region, b.name, b.region, b.class)
		}
		sb.WriteString(`</Buckets></ListAllMyBucketsResult>`)
		_, _ = io.WriteString(w, sb.String())
		return
	}
	// <桶>.oss-<地域>[-internal].aliyuncs.com
	bucket, rest, ok := strings.Cut(r.Host, ".oss-")
	region := strings.TrimSuffix(strings.TrimSuffix(rest, ".aliyuncs.com"), "-internal")
	if !ok || !strings.HasSuffix(rest, ".aliyuncs.com") || !checkSig(r, region, "/"+bucket+"/"+enc(strings.TrimPrefix(r.URL.Path, "/"), true)) {
		deny()
		return
	}
	f.mu.Lock()
	f.hosts[r.Host] = true
	f.mu.Unlock()
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/" + bucket + r.URL.Path
	r2.URL.RawPath = "/" + bucket + r.URL.EscapedPath()
	if r.URL.Path == "/" && r.Method == http.MethodPut {
		r2.URL.Path, r2.URL.RawPath = "/"+bucket, "/"+bucket
	}
	q := r.URL.Query()
	for k := range q {
		if strings.HasPrefix(k, "x-oss-") || k == "encoding-type" {
			q.Del(k)
		}
	}
	r2.URL.RawQuery = q.Encode()
	r2.Header.Del("Authorization")
	for k, vs := range r.Header {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-oss-") {
			r2.Header.Del(k)
			switch lk {
			case "x-oss-copy-source", "x-oss-copy-source-range", "x-oss-storage-class":
				r2.Header["X-Amz-"+http.CanonicalHeaderKey(lk[6:])] = vs
			}
		}
	}
	if r.Method == http.MethodHead {
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, r2)
		for k, vs := range rec.Header() {
			w.Header()[k] = vs
		}
		if rec.Code == 404 {
			w.Header().Set("x-oss-err", base64.StdEncoding.EncodeToString([]byte(`<Error><Code>NoSuchKey</Code></Error>`)))
		}
		w.WriteHeader(rec.Code)
		return
	}
	f.h.ServeHTTP(w, r2)
}

func newFake(t *testing.T) (*fakeOSS, vfs.Deps) {
	t.Helper()
	be := s3mem.New()
	for _, b := range testBuckets {
		if err := be.CreateBucket(b.name); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeOSS{hosts: map[string]bool{}, h: gofakes3.New(be, gofakes3.WithoutVersioning()).Server()}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}}
	return f, vfs.Deps{HTTPClient: &http.Client{Transport: tr}}
}

func open(t *testing.T, deps vfs.Deps, extra vfs.Config) *objacct.FS {
	t.Helper()
	cfg := vfs.Config{"access_key_id": testAK, "access_key_secret": testSK}
	for k, v := range extra {
		cfg[k] = v
	}
	st, err := driver{}.Open(context.Background(), cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	return st.(*objacct.FS)
}

func TestVFSSuiteInsideBucket(t *testing.T) {
	f, deps := newFake(t)
	fs := open(t, deps, nil)
	vfstest.Run(t, fs, vfstest.Options{Root: "/photos-sh/套件", Features: driver{}.Features(nil)})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.badSigs != 0 {
		t.Errorf("有 %d 个请求签名校验失败", f.badSigs)
	}
	if len(f.hosts) != 1 || !f.hosts["photos-sh.oss-cn-shanghai.aliyuncs.com"] {
		t.Errorf("应按 Bucket 所在地域的域名访问：%v", f.hosts)
	}
}

func TestBucketsAcrossRegions(t *testing.T) {
	ctx := context.Background()
	f, deps := newFake(t)
	var saved map[string]any
	deps.SaveConfig = func(ctx context.Context, changed map[string]any) error { saved = changed; return nil }
	fs := open(t, deps, nil)
	pg, err := fs.List(ctx, "/", vfs.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(pg.Entries) != 2 {
		t.Fatalf("应有 2 个 Bucket：%+v", pg.Entries)
	}
	for i, e := range pg.Entries {
		b := testBuckets[i]
		if e.Name != b.name || e.Extra["region"] != b.region || e.Extra["storage_class"] != b.class ||
			e.Extra["created"] != fmt.Sprintf("2026-02-0%dT10:00:00Z", i+1) {
			t.Errorf("Bucket 条目不对：%+v", e)
		}
	}
	if saved["account"] != "1234567890123456" {
		t.Fatalf("账号 ID 应回写：%v", saved)
	}
	f.mu.Lock()
	if f.lists != 2 {
		t.Errorf("ListBuckets 应翻 2 页，实际 %d", f.lists)
	}
	f.mu.Unlock()
	for _, b := range testBuckets {
		if _, err := fs.Put(ctx, "/"+b.name+"/a.txt", strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
			t.Fatal(err)
		}
	}
	f.mu.Lock()
	for _, b := range testBuckets {
		if !f.hosts[b.name+".oss-"+b.region+".aliyuncs.com"] {
			t.Errorf("%s 没有按地域访问：%v", b.name, f.hosts)
		}
	}
	if f.badSigs != 0 {
		t.Errorf("有 %d 个请求签名校验失败", f.badSigs)
	}
	f.mu.Unlock()
}

func TestInternalAndCreate(t *testing.T) {
	ctx := context.Background()
	f, deps := newFake(t)
	fs := open(t, deps, vfs.Config{"internal": true, "allow_create_bucket": true, "create_region": "oss-cn-hangzhou"})
	if _, err := fs.Stat(ctx, "/notes-hz/none"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("Stat：%v", err)
	}
	if err := fs.Mkdir(ctx, "/new-bucket-1/d"); err != nil {
		t.Fatalf("新建 Bucket：%v", err)
	}
	if err := fs.Mkdir(ctx, "/Bad_Name"); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Fatalf("非法名称：%v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hosts["notes-hz.oss-cn-hangzhou-internal.aliyuncs.com"] || !f.hosts["new-bucket-1.oss-cn-hangzhou-internal.aliyuncs.com"] {
		t.Errorf("内网访问应走 -internal 域名：%v", f.hosts)
	}
	if f.badSigs != 0 {
		t.Errorf("有 %d 个请求签名校验失败", f.badSigs)
	}
}

func TestBadKey(t *testing.T) {
	_, deps := newFake(t)
	st, err := driver{}.Open(context.Background(), vfs.Config{"access_key_id": testAK, "access_key_secret": "WRONGSECRET"}, deps)
	if err != nil {
		t.Fatal(err)
	}
	err = st.(vfs.Tester).Test(context.Background())
	if !errors.Is(err, vfs.ErrAuthExpired) || strings.Contains(err.Error(), "WRONGSECRET") {
		t.Fatalf("密钥错误：%v", err)
	}
	if _, err := ParseConfig(vfs.Config{"access_key_id": "x"}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("缺 Secret：%v", err)
	}
}

// 每个存储桶的 objfs.FS 都能生成访问链接，手填的访问域名对每个存储桶生效。
func TestBucketPublicLink(t *testing.T) {
	ctx := context.Background()
	_, deps := newFake(t)
	info := driver{}.Info()
	if len(info.Links) != 1 || info.Links[0] != vfs.LinkCapPublic {
		t.Fatalf("Links %v", info.Links)
	}
	c, err := ParseConfig(vfs.Config{"access_key_id": testAK, "access_key_secret": testSK, "link_domains": "files.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseConfig(vfs.Config{"access_key_id": testAK, "access_key_secret": testSK, "link_domains": "a.com/x"}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("访问域名带路径应报错：%v", err)
	}
	svc := &service{c: c, acct: &oss.Account{AccessKeyID: c.AccessKeyID, AccessKeySecret: c.AccessKeySecret, Client: deps.HTTPClient, LinkDomains: c.LinkDomains}}
	fs, err := svc.OpenBucket(ctx, objacct.Bucket{Name: "notes-hz", Region: "cn-hangzhou"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := fs.Backend().(objfs.PublicBackend); !ok {
		t.Fatal("存储桶后端应实现 objfs.PublicBackend")
	}
	if _, err := fs.Put(ctx, "/a.txt", strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
		t.Fatal(err)
	}
	li, err := fs.PublicLinkInfo(ctx, "/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if li.Domains[0].Host != "notes-hz.oss-cn-hangzhou.aliyuncs.com" || !li.Domains[0].Default || li.Domains[len(li.Domains)-1].Host != "files.example.com" ||
		!li.Domains[len(li.Domains)-1].Signable {
		t.Fatalf("域名 %+v", li.Domains)
	}
	lk, err := fs.PublicLink(ctx, "/a.txt", vfs.PublicLinkOptions{Domain: "files.example.com", Signed: true, Expires: time.Hour})
	if err != nil || !strings.HasPrefix(lk.URL, "https://files.example.com/a.txt?OSSAccessKeyId="+testAK+"&Expires=") {
		t.Fatalf("签名地址 %+v %v", lk, err)
	}
}
