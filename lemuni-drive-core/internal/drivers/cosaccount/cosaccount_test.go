package cosaccount

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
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

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/cos"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/objacct"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

const (
	testID  = "AKIDtest"
	testKey = "TOPSECRETKEY"
)

// 两个地域、三个存储桶；GET Service 每页只给一个桶，验证翻页。
var testBuckets = []struct{ name, region string }{
	{"alpha-1250000000", "ap-guangzhou"},
	{"beta-1250000000", "ap-shanghai"},
	{"gamma-1250000000", "ap-guangzhou"},
}

type fakeCOS struct {
	t        *testing.T
	mu       sync.Mutex
	services int
	hosts    map[string]bool // 访问过的存储桶域名
	v2       int
	authBad  bool // 让 GET Service 返回签名错误
	h        http.Handler
}

func (f *fakeCOS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host == "service.cos.tencentcos.cn" {
		f.service(w, r)
		return
	}
	f.mu.Lock()
	f.hosts[r.Host] = true
	if r.URL.Query().Get("list-type") == "2" {
		f.v2++
	}
	f.mu.Unlock()
	f.h.ServeHTTP(w, r)
}

// service 模拟 GET Service：校验 COS 原生签名（按同样的规则重算），按 marker 翻页。
func (f *fakeCOS) service(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.services++
	bad := f.authBad
	f.mu.Unlock()
	// Authorization 的值里有分号，url.ParseQuery 会拒绝，按 & 与 = 手工拆
	auth := url.Values{}
	for _, kv := range strings.Split(r.Header.Get("Authorization"), "&") {
		k, v, _ := strings.Cut(kv, "=")
		auth.Set(k, v)
	}
	kt := strings.Split(auth.Get("q-key-time"), ";")
	start, _ := strconv.ParseInt(kt[0], 10, 64)
	end, _ := strconv.ParseInt(kt[len(kt)-1], 10, 64)
	want := cos.Sign(testID, testKey, r.Method, r.URL.Path, r.URL.Query(), map[string]string{"host": r.Host}, time.Unix(start, 0), time.Duration(end-start)*time.Second)
	if bad || auth.Get("q-ak") != testID || r.Header.Get("Authorization") != want || auth.Get("q-header-list") != "host" ||
		time.Now().Unix() < start || time.Now().Unix() > end {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<Error><Code>SignatureDoesNotMatch</Code><Message>sig</Message></Error>`)
		return
	}
	marker := r.URL.Query().Get("marker")
	idx := 0
	for i, b := range testBuckets {
		if b.name == marker {
			idx = i + 1
		}
	}
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListAllMyBucketsResult><Owner><ID>qcs::cam::uin/100000000001:uin/100000000011</ID><DisplayName>100000000001</DisplayName></Owner>`)
	if idx < len(testBuckets) {
		b := testBuckets[idx]
		truncated := idx+1 < len(testBuckets)
		fmt.Fprintf(&sb, `<Marker>%s</Marker><IsTruncated>%v</IsTruncated>`, marker, truncated)
		if truncated {
			fmt.Fprintf(&sb, `<NextMarker>%s</NextMarker>`, b.name)
		}
		fmt.Fprintf(&sb, `<Buckets><Bucket><Name>%s</Name><Location>%s</Location><CreationDate>2026-01-0%dT08:00:00Z</CreationDate><BucketType>cos</BucketType></Bucket></Buckets>`,
			b.name, b.region, idx+1)
	} else {
		sb.WriteString(`<IsTruncated>false</IsTruncated><Buckets></Buckets>`)
	}
	sb.WriteString(`</ListAllMyBucketsResult>`)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, sb.String())
}

func newFake(t *testing.T) (*fakeCOS, vfs.Deps) {
	t.Helper()
	be := s3mem.New()
	for _, b := range testBuckets {
		if err := be.CreateBucket(b.name); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeCOS{t: t, hosts: map[string]bool{},
		h: gofakes3.New(be, gofakes3.WithoutVersioning(),
			gofakes3.WithHostBucketBase("cos.ap-guangzhou.tencentcos.cn", "cos.ap-shanghai.tencentcos.cn")).Server()}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	// 任何主机名都拨到测试服务器（证书不校验），从而按真实域名验证地域路由。
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}}
	return f, vfs.Deps{HTTPClient: &http.Client{Transport: tr}}
}

func open(t *testing.T, deps vfs.Deps, extra vfs.Config) *objacct.FS {
	t.Helper()
	cfg := vfs.Config{"secret_id": testID, "secret_key": testKey}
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
	vfstest.Run(t, fs, vfstest.Options{Root: "/beta-1250000000/套件", Features: driver{}.Features(nil)})
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hosts["beta-1250000000.cos.ap-shanghai.tencentcos.cn"] || len(f.hosts) != 1 {
		t.Errorf("应按存储桶地域的虚拟主机域名访问，实际 %v", f.hosts)
	}
	if f.v2 != 0 {
		t.Errorf("COS 应使用 ListObjects V1，实际发了 %d 次 V2", f.v2)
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
	if len(pg.Entries) != 3 {
		t.Fatalf("翻页后应有 3 个桶：%+v", pg.Entries)
	}
	for i, e := range pg.Entries {
		b := testBuckets[i]
		if e.Name != b.name || e.Extra["region"] != b.region || e.Extra["created"] != fmt.Sprintf("2026-01-0%dT08:00:00Z", i+1) {
			t.Errorf("桶条目不对：%+v", e)
		}
	}
	if saved["account"] != "100000000001" {
		t.Fatalf("账号 ID 应回写：%v", saved)
	}
	f.mu.Lock()
	if f.services != 3 {
		t.Errorf("GET Service 应翻 3 页，实际 %d 次", f.services)
	}
	f.mu.Unlock()
	for _, b := range testBuckets {
		p := "/" + b.name + "/x.txt"
		if _, err := fs.Put(ctx, p, strings.NewReader(b.region), vfs.PutOptions{Size: int64(len(b.region))}); err != nil {
			t.Fatal(err)
		}
	}
	f.mu.Lock()
	for _, b := range testBuckets {
		if !f.hosts[b.name+".cos."+b.region+".tencentcos.cn"] {
			t.Errorf("%s 没有按地域 %s 访问：%v", b.name, b.region, f.hosts)
		}
	}
	f.mu.Unlock()
	// 默认不允许建桶
	if err := fs.Mkdir(ctx, "/new-1250000000"); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("默认不允许建桶：%v", err)
	}
}

func TestCreateBucketName(t *testing.T) {
	ctx := context.Background()
	_, deps := newFake(t)
	fs := open(t, deps, vfs.Config{"allow_create_bucket": true, "create_region": "ap-guangzhou"})
	err := fs.Mkdir(ctx, "/backup")
	if !errors.Is(err, vfs.ErrInvalidPath) || !strings.Contains(err.Error(), "backup-1250000000") {
		t.Fatalf("缺 APPID 时应提示带 APPID 的示例：%v", err)
	}
	if err := fs.Mkdir(ctx, "/delta-1250000000/sub"); err != nil {
		t.Fatalf("新建存储桶：%v", err)
	}
	if e, err := fs.Stat(ctx, "/delta-1250000000/sub"); err != nil || !e.IsDir {
		t.Fatalf("新桶里的目录：%+v %v", e, err)
	}
}

func TestSignatureErrors(t *testing.T) {
	f, deps := newFake(t)
	f.authBad = true
	fs := open(t, deps, nil)
	err := fs.Test(context.Background())
	if !errors.Is(err, vfs.ErrAuthExpired) || strings.Contains(err.Error(), testKey) {
		t.Fatalf("签名错误应报 ErrAuthExpired 且不含密钥：%v", err)
	}
	d := driver{}
	if _, err := d.Open(context.Background(), vfs.Config{"secret_id": "x"}, deps); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("缺 SecretKey：%v", err)
	}
	bad := vfs.Config{"secret_id": "x", "secret_key": "y", "allow_create_bucket": true, "create_region": "广州"}
	if _, err := d.Open(context.Background(), bad, deps); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("非法地域：%v", err)
	}
}

// 签名格式：只签 host，参数键小写排序，值按 COS 规则编码。
func TestSignFormat(t *testing.T) {
	q := url.Values{"Marker": {"a b/c"}, "max-keys": {"10"}}
	got := cos.Sign("AKID", "KEY", "GET", "/", q, map[string]string{"Host": "service.cos.myqcloud.com"}, time.Unix(1700000000, 0), time.Hour)
	for _, want := range []string{"q-sign-algorithm=sha1", "q-ak=AKID", "q-sign-time=1700000000;1700003600", "q-key-time=1700000000;1700003600",
		"q-header-list=host", "q-url-param-list=marker;max-keys"} {
		if !strings.Contains(got, want) {
			t.Errorf("签名缺少 %s：%s", want, got)
		}
	}
	if cos.Encode("a b/c~") != "a%20b%2Fc~" {
		t.Errorf("编码：%s", cos.Encode("a b/c~"))
	}
	if cos.Sign("AKID", "KEY", "GET", "/", q, map[string]string{"host": "x"}, time.Unix(1700000000, 0), time.Hour) ==
		cos.Sign("AKID", "KEY2", "GET", "/", q, map[string]string{"host": "x"}, time.Unix(1700000000, 0), time.Hour) {
		t.Error("不同密钥签名应不同")
	}
}

// 每个存储桶的 objfs.FS 都带访问链接能力（COS 原生签名、按桶所在地域的默认域名）与手填域名。
func TestBucketPublicLink(t *testing.T) {
	_, deps := newFake(t)
	info := driver{}.Info()
	if len(info.Links) != 1 || info.Links[0] != vfs.LinkCapPublic {
		t.Fatalf("Links %v", info.Links)
	}
	c, err := ParseConfig(vfs.Config{"secret_id": testID, "secret_key": testKey, "link_domains": "files.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseConfig(vfs.Config{"secret_id": testID, "secret_key": testKey, "link_domains": "files.example.com/x"}); err == nil {
		t.Fatal("带路径的访问域名应报错")
	}
	svc, err := newService(c, deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	fs, err := svc.OpenBucket(ctx, objacct.Bucket{Name: "beta-1250000000", Region: "ap-shanghai"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := fs.Backend().(objfs.PublicBackend); !ok {
		t.Fatal("存储桶后端应实现 objfs.PublicBackend")
	}
	if _, err := fs.Put(ctx, "/a.txt", strings.NewReader("hi"), vfs.PutOptions{Size: 2}); err != nil {
		t.Fatal(err)
	}
	li, err := fs.PublicLinkInfo(ctx, "/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(li.Domains) < 2 || li.Domains[0].Host != "beta-1250000000.cos.ap-shanghai.tencentcos.cn" || !li.Domains[0].Default ||
		li.Domains[len(li.Domains)-1].Host != "files.example.com" || !li.Domains[len(li.Domains)-1].Signable || li.MaxExpires != 0 {
		t.Fatalf("域名 %+v", li.Domains)
	}
	l, err := fs.PublicLink(ctx, "/a.txt", vfs.PublicLinkOptions{Domain: "files.example.com", Signed: true, Expires: 40 * time.Minute})
	if err != nil || !strings.HasPrefix(l.URL, "https://files.example.com/a.txt?q-sign-algorithm=sha1&q-ak="+testID+"&") {
		t.Fatalf("%+v %v", l, err)
	}
}

// 账号型存储外面多包了一层，分片会话仍要能并发上传并报告实时进度。
func TestUploadPartThroughAccount(t *testing.T) {
	_, deps := newFake(t)
	fs := open(t, deps, nil)
	ctx := context.Background()
	const size = 17 << 20
	up, err := fs.CreateUpload(ctx, "/beta-1250000000/big.bin", vfs.PutOptions{Size: size})
	if err != nil {
		t.Fatal(err)
	}
	pu, ok := up.(vfs.PartUploader)
	if !ok {
		t.Fatal("账号型存储的分片会话没有实现 vfs.PartUploader")
	}
	var total int64
	calls := 0
	for n, off := 1, int64(0); off < size; n, off = n+1, off+up.PartSize() {
		l := min(up.PartSize(), size-off)
		if err := pu.UploadPart(ctx, n, strings.NewReader(strings.Repeat("a", int(l))), l, func(d int64) { total += d; calls++ }); err != nil {
			t.Fatal(err)
		}
	}
	if total != size || calls < 10 {
		t.Fatalf("进度 %d，回调 %d 次", total, calls)
	}
	if e, err := up.Complete(ctx); err != nil || e.Size != size {
		t.Fatalf("%+v %v", e, err)
	}
}
