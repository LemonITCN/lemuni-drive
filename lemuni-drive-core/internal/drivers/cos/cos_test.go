package cos

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

const testBucket = "lemuni-1250000000"

// recorder 记录请求的 Host 与查询串，并把请求转给 gofakes3（按虚拟主机风格从 Host 里取存储桶）。
type recorder struct {
	mu    sync.Mutex
	hosts map[string]bool
	v2    int
	h     http.Handler
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.hosts[req.Host] = true
	if req.URL.Query().Get("list-type") == "2" {
		r.v2++
	}
	r.mu.Unlock()
	r.h.ServeHTTP(w, req)
}

func fakeCOS(t *testing.T) (vfs.Deps, *recorder) {
	t.Helper()
	be := s3mem.New()
	if err := be.CreateBucket(testBucket); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{hosts: map[string]bool{},
		h: gofakes3.New(be, gofakes3.WithoutVersioning(), gofakes3.WithHostBucketBase("cos.test.local")).Server()}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	// 任何主机名都拨到测试服务器：这样能验证真实的虚拟主机风格域名。
	tr := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	return vfs.Deps{HTTPClient: &http.Client{Transport: tr}}, rec
}

func TestVFSSuite(t *testing.T) {
	deps, rec := fakeCOS(t)
	st, err := driver{}.Open(context.Background(), vfs.Config{"region": "ap-guangzhou", "bucket": testBucket,
		"secret_id": "AKIDtest", "secret_key": "secret", "prefix": "/备份/lemuni/", "endpoint": "http://cos.test.local"}, deps)
	if err != nil {
		t.Fatal(err)
	}
	vfstest.Run(t, st, vfstest.Options{Features: driver{}.Features(nil)})
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.hosts) != 1 || !rec.hosts[testBucket+".cos.test.local"] {
		t.Errorf("应只用虚拟主机风格域名访问，实际 %v", rec.hosts)
	}
	if rec.v2 != 0 {
		t.Errorf("COS 应使用 ListObjects V1，实际发了 %d 次 V2", rec.v2)
	}
}

func TestParseConfig(t *testing.T) {
	base := vfs.Config{"region": "ap-shanghai", "bucket": "backup-1250000000", "secret_id": "id", "secret_key": "key"}
	c, err := ParseConfig(base)
	if err != nil || c.Domain != DomainAuto || c.Endpoint != "cos.ap-shanghai.myqcloud.com" || !c.Secure {
		t.Fatalf("%+v %v", c, err)
	}
	legacy := base.Clone()
	legacy["domain"] = "myqcloud.com"
	if c, err := ParseConfig(legacy); err != nil || c.Endpoint != "cos.ap-shanghai.myqcloud.com" {
		t.Fatalf("旧域名 %+v %v", c, err)
	}
	fixed := base.Clone()
	fixed["domain"] = "tencentcos.cn"
	if c, err := ParseConfig(fixed); err != nil || c.Endpoint != "cos.ap-shanghai.tencentcos.cn" {
		t.Fatalf("指定新域名 %+v %v", c, err)
	}
	acc := base.Clone()
	acc["accelerate"] = true
	if c, err := ParseConfig(acc); err != nil || c.Endpoint != "cos.accelerate.myqcloud.com" || c.Region != "ap-shanghai" {
		t.Fatalf("全球加速 %+v %v", c, err)
	}
	for k, v := range map[string]any{"region": "上海", "bucket": "backup", "secret_key": "", "endpoint": "https://x.com/a",
		"prefix": "a/./b", "storage_class": "bad class"} {
		c := base.Clone()
		c[k] = v
		if _, err := ParseConfig(c); !errors.Is(err, vfs.ErrInvalidConfig) {
			t.Errorf("%s=%v 应报 ErrInvalidConfig，实际 %v", k, v, err)
		}
	}
	info := driver{}.Info()
	if keys := info.SecretKeys(); len(keys) != 1 || keys[0] != "secret_key" {
		t.Fatalf("Secret 字段 %v", keys)
	}
	for _, f := range info.Fields {
		if (f.Key == "region" || f.Key == "bucket" || f.Key == "endpoint") && !f.Endpoint {
			t.Errorf("%s 应标记 Endpoint", f.Key)
		}
	}
}

func TestErrorMessages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`<?xml version="1.0"?><Error><Code>NoSuchBucket</Code><Message>The specified bucket does not exist.</Message></Error>`))
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	tr := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	st, err := driver{}.Open(context.Background(), vfs.Config{"region": "ap-guangzhou", "bucket": testBucket,
		"secret_id": "AKIDtest", "secret_key": "TOPSECRET", "endpoint": "http://cos.test.local"}, vfs.Deps{HTTPClient: &http.Client{Transport: tr}})
	if err != nil {
		t.Fatal(err)
	}
	err = st.(vfs.Tester).Test(context.Background())
	if !errors.Is(err, vfs.ErrInvalidConfig) || !strings.Contains(err.Error(), testBucket) || strings.Contains(err.Error(), "TOPSECRET") {
		t.Fatalf("存储桶不存在的提示不对：%v", err)
	}
}
