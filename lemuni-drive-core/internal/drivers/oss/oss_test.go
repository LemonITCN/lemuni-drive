package oss

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func init() {
	retryBaseDelay, retryMaxDelay, retryAfterCap = time.Millisecond, 5*time.Millisecond, 10*time.Millisecond
}

// 阿里云「在 Header 中包含 V4 签名」文档里的规范请求示例，哈希值是文档给出的。
func TestCanonicalRequestDocVector(t *testing.T) {
	headers := map[string]string{
		"content-disposition":  "attachment",
		"content-length":       "3",
		"content-md5":          "ICy5YqxZB1uWSwcVLSNLcA==",
		"content-type":         "text/plain",
		"x-oss-content-sha256": "UNSIGNED-PAYLOAD",
		"x-oss-date":           "20250411T064124Z",
	}
	cr := canonicalRequest("PUT", "/examplebucket/exampleobject", nil, headers, []string{"content-length", "content-disposition"}, unsignedBody)
	sum := sha256.Sum256([]byte(cr))
	if got := hex.EncodeToString(sum[:]); got != "c46d96390bdbc2d739ac9363293ae9d710b14e48081fcb22cd8ad54b63136eca" {
		t.Fatalf("规范请求哈希与文档不一致：%s\n%s", got, cr)
	}
}

func TestCanonicalQuery(t *testing.T) {
	q := url.Values{"uploads": {""}, "prefix": {"a b/中"}, "list-type": {"2"}, "continuation-token": {"x+y=z"}}
	want := "continuation-token=x%2By%3Dz&list-type=2&prefix=a%20b%2F%E4%B8%AD&uploads"
	if got := canonicalQuery(q); got != want {
		t.Fatalf("规范查询串 %q，期望 %q", got, want)
	}
	if uriEncode("a b/c~d!", true) != "a%20b/c~d%21" {
		t.Fatalf("URI 编码不对：%s", uriEncode("a b/c~d!", true))
	}
}

func TestParseConfig(t *testing.T) {
	base := vfs.Config{"region": "cn-hangzhou", "bucket": "notes", "access_key_id": "LTAI", "access_key_secret": "s"}
	with := func(kv ...any) vfs.Config {
		c := base.Clone()
		for i := 0; i+1 < len(kv); i += 2 {
			c[kv[i].(string)] = kv[i+1]
		}
		return c
	}
	cases := []struct {
		cfg          vfs.Config
		scheme, host string
	}{
		{base, "https", "notes.oss-cn-hangzhou.aliyuncs.com"},
		{with("region", "oss-cn-shanghai", "internal", true), "https", "notes.oss-cn-shanghai-internal.aliyuncs.com"},
		{with("endpoint", "oss-accelerate.aliyuncs.com"), "https", "notes.oss-accelerate.aliyuncs.com"},
		{with("endpoint", "https://notes.oss-cn-hangzhou.aliyuncs.com/"), "https", "notes.oss-cn-hangzhou.aliyuncs.com"},
		{with("endpoint", "backup.example.com"), "https", "backup.example.com"},
		{with("custom_domain", "http://files.example.com:8080", "internal", true), "http", "files.example.com:8080"},
	}
	for _, c := range cases {
		got, err := ParseConfig(c.cfg)
		if err != nil || got.Scheme != c.scheme || got.Host != c.host {
			t.Errorf("%v => %s://%s %v，期望 %s://%s", c.cfg, got.Scheme, got.Host, err, c.scheme, c.host)
		}
	}
	for _, c := range []vfs.Config{
		with("region", "杭州"), with("bucket", "No_Upper"), with("access_key_secret", ""),
		with("endpoint", "https://x.com/path"), with("custom_domain", "a b.com"), with("prefix", "../x"),
	} {
		if _, err := ParseConfig(c); !errors.Is(err, vfs.ErrInvalidConfig) {
			t.Errorf("%v 应报 ErrInvalidConfig，实际 %v", c, err)
		}
	}
	info := driver{}.Info()
	if keys := info.SecretKeys(); len(keys) != 1 || keys[0] != "access_key_secret" {
		t.Fatalf("Secret 字段 %v", keys)
	}
}

// ---------------- 假 OSS：校验 V4 签名后把请求翻译成 S3 交给 gofakes3 ----------------

type fakeOSS struct {
	t      *testing.T
	bucket string
	ak, sk string
	region string
	h      http.Handler
	srv    *httptest.Server

	mu       sync.Mutex
	badSigs  int
	presigns int
	v1       int // V1 签名的访问链接请求
	fail503  int // 接下来这么多个请求返回 503（测试重试）
	failed   int
}

func newFakeOSS(t *testing.T) *fakeOSS {
	be := s3mem.New()
	if err := be.CreateBucket("notes-backup"); err != nil {
		t.Fatal(err)
	}
	f := &fakeOSS{t: t, bucket: "notes-backup", ak: "LTAI5tTest", sk: "test-secret", region: "cn-hangzhou",
		h: gofakes3.New(be, gofakes3.WithoutVersioning()).Server()}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

// testURIEncode 是测试侧独立写的 RFC 3986 编码。
func testURIEncode(s string, slash bool) string {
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

func testHMAC(key []byte, s string) []byte { return hmacSHA256(key, s) }

func (f *fakeOSS) expectSig(method, key string, q url.Values, hdr http.Header, ts, date string) string {
	var hnames []string
	for k := range hdr {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-oss-") || lk == "content-type" || lk == "content-md5" {
			hnames = append(hnames, lk)
		}
	}
	sort.Strings(hnames)
	var hb strings.Builder
	for _, k := range hnames {
		hb.WriteString(k + ":" + strings.TrimSpace(hdr.Get(k)) + "\n")
	}
	var qs []string
	for k, vs := range q {
		if k == "x-oss-signature" {
			continue
		}
		for _, v := range vs {
			if v == "" {
				qs = append(qs, testURIEncode(k, false))
			} else {
				qs = append(qs, testURIEncode(k, false)+"="+testURIEncode(v, false))
			}
		}
	}
	sort.Strings(qs)
	cr := method + "\n/" + f.bucket + "/" + testURIEncode(key, true) + "\n" + strings.Join(qs, "&") + "\n" + hb.String() + "\n\nUNSIGNED-PAYLOAD"
	sum := sha256.Sum256([]byte(cr))
	scope := date + "/" + f.region + "/oss/aliyun_v4_request"
	sts := "OSS4-HMAC-SHA256\n" + ts + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	k := testHMAC([]byte("aliyun_v4"+f.sk), date)
	k = testHMAC(k, f.region)
	k = testHMAC(k, "oss")
	k = testHMAC(k, "aliyun_v4_request")
	return hex.EncodeToString(testHMAC(k, sts))
}

func (f *fakeOSS) checkSig(r *http.Request, key string) bool {
	q := r.URL.Query()
	if q.Has("OSSAccessKeyId") {
		exp, err := strconv.ParseInt(q.Get("Expires"), 10, 64)
		if err != nil || exp < time.Now().Unix() || q.Get("OSSAccessKeyId") != f.ak || r.Method != http.MethodGet {
			return false
		}
		f.v1++
		return q.Get("Signature") == testV1Sig(f.sk, f.bucket, key, q.Get("Expires"), q.Get("response-content-disposition"))
	}
	if q.Get("x-oss-signature-version") != "" {
		cred := strings.Split(q.Get("x-oss-credential"), "/")
		if len(cred) != 5 || cred[0] != f.ak || q.Get("x-oss-signature-version") != "OSS4-HMAC-SHA256" {
			return false
		}
		f.presigns++
		return q.Get("x-oss-signature") == f.expectSig(r.Method, key, q, http.Header{}, q.Get("x-oss-date"), cred[1])
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "OSS4-HMAC-SHA256 ") {
		return false
	}
	fields := map[string]string{}
	for _, part := range strings.Split(strings.TrimPrefix(auth, "OSS4-HMAC-SHA256 "), ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 {
			fields[kv[0]] = kv[1]
		}
	}
	cred := strings.Split(fields["Credential"], "/")
	if len(cred) != 5 || cred[0] != f.ak || cred[2] != f.region || cred[3] != "oss" || cred[4] != "aliyun_v4_request" {
		return false
	}
	ts := r.Header.Get("x-oss-date")
	if !strings.HasPrefix(ts, cred[1]) || r.Header.Get("x-oss-content-sha256") != "UNSIGNED-PAYLOAD" {
		return false
	}
	return fields["Signature"] == f.expectSig(r.Method, key, q, r.Header, ts, cred[1])
}

func (f *fakeOSS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(r.URL.Path, "/")
	f.mu.Lock()
	if !f.checkSig(r, key) {
		f.badSigs++
		f.mu.Unlock()
		w.WriteHeader(403)
		io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>SignatureDoesNotMatch</Code><Message>x</Message></Error>`)
		return
	}
	if f.fail503 > 0 {
		f.fail503--
		f.failed++
		f.mu.Unlock()
		w.WriteHeader(503)
		io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>ServiceUnavailable</Code><Message>busy</Message></Error>`)
		return
	}
	f.mu.Unlock()
	// 翻译成 S3 路径风格请求。
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/" + f.bucket + r.URL.Path
	r2.URL.RawPath = "/" + f.bucket + r.URL.EscapedPath()
	q := r.URL.Query()
	for k := range q {
		if strings.HasPrefix(k, "x-oss-") || k == "encoding-type" || k == "OSSAccessKeyId" || k == "Expires" || k == "Signature" {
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
		// OSS 的 HEAD 错误放在 x-oss-err 头里：这里模拟。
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

func openFake(t *testing.T, f *fakeOSS, prefix string, partSize int64) *objfs.FS {
	cfg := vfs.Config{"region": "oss-cn-hangzhou", "bucket": "notes-backup", "prefix": prefix,
		"access_key_id": f.ak, "access_key_secret": f.sk, "custom_domain": f.srv.URL}
	c, err := ParseConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	fs := open(c, &http.Client{}, time.Now)
	if partSize > 0 {
		fs = objfs.New(fs.Backend(), objfs.Options{Label: label, Prefix: c.Prefix, PartSize: partSize, MinPartSize: 100 << 10})
	}
	return fs
}

func TestVFSSuite(t *testing.T) {
	f := newFakeOSS(t)
	fs := openFake(t, f, "lemuni/备份", 0)
	vfstest.Run(t, fs, vfstest.Options{Features: driver{}.Features(nil)})
	if f.badSigs != 0 {
		t.Fatalf("有 %d 个请求签名校验失败", f.badSigs)
	}
}

func TestVFSSuiteSmallParts(t *testing.T) {
	f := newFakeOSS(t)
	fs := openFake(t, f, "", 256<<10)
	vfstest.Run(t, fs, vfstest.Options{BigSize: 3<<20 + 7, Features: driver{}.Features(nil)})
	if f.badSigs != 0 {
		t.Fatalf("有 %d 个请求签名校验失败", f.badSigs)
	}
}

func TestPresignAndRetry(t *testing.T) {
	f := newFakeOSS(t)
	fs := openFake(t, f, "p", 0)
	ctx := context.Background()
	f.mu.Lock()
	f.fail503 = 3
	f.mu.Unlock()
	if _, err := fs.Put(ctx, "/a/报告 #1.txt", strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatalf("503 后应重试成功：%v", err)
	}
	if f.failed != 3 {
		t.Fatalf("重试次数 %d", f.failed)
	}
	lk, err := fs.Link(ctx, "/a/报告 #1.txt", vfs.LinkOptions{Download: true})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(lk.URL)
	if u.Query().Get("x-oss-expires") != "900" || strings.Contains(lk.URL, f.sk) {
		t.Fatalf("预签名地址不对：%s", lk.URL)
	}
	resp, err := http.Get(lk.URL)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != "hello" || f.presigns == 0 {
		t.Fatalf("预签名下载 %d %q（预签名请求 %d 个）", resp.StatusCode, b, f.presigns)
	}
	if h, err := fs.Hash(ctx, "/a/报告 #1.txt", vfs.HashMD5); err != nil || h != "5d41402abc4b2a76b9719d911017c592" {
		t.Fatalf("Hash %s %v", h, err)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		body   string
		hdr    map[string]string
		kind   error
		text   string
	}{
		{403, `<Error><Code>AccessDenied</Code><Message>PublicEndpointForbidden: ...</Message></Error>`, nil, vfs.ErrPermission, "自定义域名"},
		{403, `<Error><Code>InvalidAccessKeyId</Code><Message>x</Message></Error>`, nil, vfs.ErrAuthExpired, "AccessKey ID"},
		{404, `<Error><Code>NoSuchBucket</Code><Message>x</Message></Error>`, nil, vfs.ErrInvalidConfig, "notes"},
		{503, `<Error><Code>QpsLimitExceeded</Code><Message>x</Message></Error>`, map[string]string{"Retry-After": "7"}, vfs.ErrRateLimited, "限流"},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for k, v := range c.hdr {
				w.Header().Set(k, v)
			}
			w.WriteHeader(c.status)
			io.WriteString(w, c.body)
		}))
		cfg, _ := ParseConfig(vfs.Config{"region": "cn-hangzhou", "bucket": "notes", "access_key_id": "a", "access_key_secret": "TOPSECRET",
			"custom_domain": srv.URL})
		fs := open(cfg, &http.Client{}, time.Now)
		_, err := fs.List(context.Background(), "/", vfs.ListOptions{})
		srv.Close()
		if !errors.Is(err, c.kind) || !strings.Contains(err.Error(), c.text) || strings.Contains(err.Error(), "TOPSECRET") {
			t.Errorf("%d %s => %v", c.status, c.body, err)
		}
		var ve *vfs.Error
		if c.kind == vfs.ErrRateLimited && (!errors.As(err, &ve) || ve.Retry < 7*time.Second) {
			t.Errorf("限流应带 Retry：%v", err)
		}
	}
}

func TestRequestShape(t *testing.T) {
	var mu sync.Mutex
	var reqs []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.Clone(context.Background()))
		mu.Unlock()
		if r.Method == http.MethodHead {
			w.WriteHeader(404)
			return
		}
		io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	defer srv.Close()
	cfg, _ := ParseConfig(vfs.Config{"region": "cn-hangzhou", "bucket": "notes", "prefix": "lemi", "access_key_id": "LTAItest",
		"access_key_secret": "topsecret", "custom_domain": srv.URL})
	fs := open(cfg, &http.Client{}, time.Now)
	if _, err := fs.Stat(context.Background(), "/a b/c.bin"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("对象与目录都不存在时应报 ErrNotExist：%v", err)
	}
	if len(reqs) != 2 {
		t.Fatalf("应先 HEAD 再列目录，实际 %d 个请求", len(reqs))
	}
	got := reqs[0]
	if got.Method != http.MethodHead || got.URL.EscapedPath() != "/lemi/a%20b/c.bin" {
		t.Fatalf("HEAD 请求不对：%s %s", got.Method, got.URL)
	}
	if l := reqs[1].URL.Query(); l.Get("prefix") != "lemi/a b/c.bin/" || l.Get("list-type") != "2" || l.Get("max-keys") != "1" {
		t.Fatalf("列表请求不对：%s", reqs[1].URL.RawQuery)
	}
	auth := got.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "OSS4-HMAC-SHA256 Credential=LTAItest/") || !strings.Contains(auth, "/cn-hangzhou/oss/aliyun_v4_request, Signature=") ||
		strings.Contains(auth, "topsecret") {
		t.Fatalf("签名头不对：%s", auth)
	}
}

// 服务端忽略 Range 返回整个对象时，Open 自己跳过并截断。
func TestRangeIgnoredByServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		w.Header().Set("ETag", `"781e5e245d69b566979b86e28d23f2c7"`)
		if r.Method == http.MethodGet {
			io.WriteString(w, "0123456789")
		}
	}))
	defer srv.Close()
	cfg, _ := ParseConfig(vfs.Config{"region": "cn-hangzhou", "bucket": "notes", "access_key_id": "a", "access_key_secret": "s",
		"custom_domain": srv.URL})
	fs := open(cfg, &http.Client{}, time.Now)
	for _, c := range []struct {
		off, n int64
		want   string
	}{{3, 4, "3456"}, {3, -1, "3456789"}, {8, 100, "89"}, {0, 2, "01"}, {12, 3, ""}} {
		rc, err := fs.Open(context.Background(), "/f", vfs.ReadOptions{Offset: c.off, Length: c.n})
		if err != nil {
			t.Fatalf("%+v: %v", c, err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil || string(b) != c.want {
			t.Errorf("%+v => %q %v", c, b, err)
		}
	}
}

// 大对象分片复制（UploadPartCopy）的请求形状。
func TestCopyMultipartShape(t *testing.T) {
	oldT, oldS := copyPartThreshold, copyPartSize
	copyPartThreshold, copyPartSize = 10, 4
	defer func() { copyPartThreshold, copyPartSize = oldT, oldS }()
	var mu sync.Mutex
	var ranges []string
	var completed string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodPost && q.Has("uploads"):
			io.WriteString(w, `<InitiateMultipartUploadResult><UploadId>U1</UploadId></InitiateMultipartUploadResult>`)
		case r.Method == http.MethodPut && q.Has("uploadId"):
			if r.Header.Get("x-oss-copy-source") != "/notes/src/a%20b.bin" {
				w.WriteHeader(400)
				return
			}
			ranges = append(ranges, q.Get("partNumber")+":"+r.Header.Get("x-oss-copy-source-range"))
			io.WriteString(w, `<CopyPartResult><ETag>"e`+q.Get("partNumber")+`"</ETag></CopyPartResult>`)
		case r.Method == http.MethodPost && q.Has("uploadId"):
			b, _ := io.ReadAll(r.Body)
			completed = string(b)
			io.WriteString(w, `<CompleteMultipartUploadResult></CompleteMultipartUploadResult>`)
		default:
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	cfg, _ := ParseConfig(vfs.Config{"region": "cn-hangzhou", "bucket": "notes", "access_key_id": "a", "access_key_secret": "s",
		"custom_domain": srv.URL})
	b := open(cfg, &http.Client{}, time.Now).Backend()
	if err := b.Copy(context.Background(), objfs.Object{Key: "src/a b.bin", Size: 11}, "dst.bin"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(ranges, ",") != "1:bytes=0-3,2:bytes=4-7,3:bytes=8-10" {
		t.Fatalf("分片区间 %v", ranges)
	}
	if !strings.Contains(completed, `<PartNumber>3</PartNumber><ETag>&#34;e3&#34;</ETag>`) {
		t.Fatalf("合并请求 %s", completed)
	}
}
