package s3

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

// fakeS3 启动进程内 gofakes3 并建好存储桶，返回地址。
func fakeS3(t *testing.T, bucket string) (*httptest.Server, *s3mem.Backend) {
	t.Helper()
	be := s3mem.New()
	if err := be.CreateBucket(bucket); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gofakes3.New(be, gofakes3.WithoutVersioning()).Server())
	t.Cleanup(srv.Close)
	return srv, be
}

func openFake(t *testing.T, srv *httptest.Server, prefix string, partSize int64) *objfs.FS {
	t.Helper()
	st, err := driver{}.Open(context.Background(), vfs.Config{
		"provider": "minio", "endpoint": srv.URL, "bucket": "lemuni-test", "access_key": "AKTEST", "secret_key": "SKTEST",
		"prefix": prefix,
	}, vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatal(err)
	}
	fs := st.(*objfs.FS)
	if partSize > 0 {
		o := FSOptions("S3", prefix)
		o.PartSize, o.MinPartSize = partSize, partSize
		fs = objfs.New(fs.Backend(), o)
	}
	return fs
}

func TestVFSSuite(t *testing.T) {
	srv, _ := fakeS3(t, "lemuni-test")
	fs := openFake(t, srv, "根/前缀", 0)
	vfstest.Run(t, fs, vfstest.Options{Features: driver{}.Features(nil)})
}

// 分片很小：未知大小写入、中断、长度不符都走分片路径。
func TestVFSSuiteSmallParts(t *testing.T) {
	srv, _ := fakeS3(t, "lemuni-test")
	fs := openFake(t, srv, "", 1<<20)
	vfstest.Run(t, fs, vfstest.Options{BigSize: 5<<20 + 123, Features: driver{}.Features(nil)})
}

func TestImplicitDirsAndMarkers(t *testing.T) {
	srv, _ := fakeS3(t, "lemuni-test")
	fs := openFake(t, srv, "", 0)
	ctx := context.Background()
	// 别的工具写进来的对象：没有目录占位对象。
	for _, k := range []string{"x/y/z.txt", "x/a.txt", "bad//name.txt", "x/../evil"} {
		if _, err := fs.Backend().Put(ctx, k, objfs.BytesBody([]byte("d"), nil), objfs.PutOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	st, err := fs.Stat(ctx, "/x/y")
	if err != nil || !st.IsDir {
		t.Fatalf("隐含目录应可 Stat：%+v %v", st, err)
	}
	pg, err := fs.List(ctx, "/x", vfs.ListOptions{})
	if err != nil || len(pg.Entries) != 2 {
		t.Fatalf("List /x = %+v %v", pg.Entries, err)
	}
	root, _ := fs.List(ctx, "/", vfs.ListOptions{})
	for _, e := range root.Entries {
		if e.Name == "" || e.Name == ".." {
			t.Errorf("根目录出现非法名字 %q", e.Name)
		}
	}
	// 删掉隐含目录里唯一的文件后，父目录应保留（补写占位对象）。
	if err := fs.Remove(ctx, "/x/y/z.txt"); err != nil {
		t.Fatal(err)
	}
	if st, err := fs.Stat(ctx, "/x/y"); err != nil || !st.IsDir {
		t.Fatalf("删除最后一个文件后父目录消失：%v", err)
	}
	// Mkdir 写占位对象，空目录可列出。
	if err := fs.Mkdir(ctx, "/e/f"); err != nil {
		t.Fatal(err)
	}
	if pg, err := fs.List(ctx, "/e/f", vfs.ListOptions{}); err != nil || len(pg.Entries) != 0 {
		t.Fatalf("空目录列表 %+v %v", pg, err)
	}
	if err := fs.Mkdir(ctx, "/x/a.txt/sub"); !errors.Is(err, vfs.ErrNotDir) {
		t.Fatalf("父路径是文件时 Mkdir 应报 ErrNotDir：%v", err)
	}
	if _, err := fs.Put(ctx, "/e", strings.NewReader("x"), vfs.PutOptions{Size: 1, Overwrite: true}); !errors.Is(err, vfs.ErrIsDir) {
		t.Fatalf("向目录写文件应报 ErrIsDir：%v", err)
	}
	if err := fs.Remove(ctx, "/"); err == nil {
		t.Fatal("不应允许删除根目录")
	}
}

func TestMultipartResume(t *testing.T) {
	srv, _ := fakeS3(t, "lemuni-test")
	fs := openFake(t, srv, "p", 1<<20)
	ctx := context.Background()
	data := bytes.Repeat([]byte("0123456789abcdef"), (2<<20+1000)/16)
	up, err := fs.CreateUpload(ctx, "/mp/big.bin", vfs.PutOptions{Size: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	ps := up.PartSize()
	if err := up.PutPart(ctx, 1, bytes.NewReader(data[:ps]), ps); err != nil {
		t.Fatal(err)
	}
	if err := up.PutPart(ctx, 2, bytes.NewReader(data[:10]), ps); !errors.Is(err, vfs.ErrSizeMismatch) {
		t.Fatalf("短分片应报 ErrSizeMismatch：%v", err)
	}
	// 合并前不可见。
	if _, err := fs.Stat(ctx, "/mp/big.bin"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("合并前对象可见：%v", err)
	}
	up2, err := fs.ResumeUpload(ctx, "/mp/big.bin", up.ID())
	if err != nil {
		t.Fatal(err)
	}
	if c := up2.Completed(); len(c) != 1 || c[0] != 1 {
		t.Fatalf("续传应看到第 1 片已完成：%v", c)
	}
	for n := 2; int64(n-1)*ps < int64(len(data)); n++ {
		end := min(int64(n)*ps, int64(len(data)))
		if err := up2.PutPart(ctx, n, bytes.NewReader(data[int64(n-1)*ps:end]), end-int64(n-1)*ps); err != nil {
			t.Fatal(err)
		}
	}
	e, err := up2.Complete(ctx)
	if err != nil || e.Size != int64(len(data)) {
		t.Fatalf("Complete %+v %v", e, err)
	}
	rc, err := fs.Open(ctx, "/mp/big.bin", vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, data) {
		t.Fatal("续传合并后内容不一致")
	}
	if _, err := fs.ResumeUpload(ctx, "/mp/x", "!!!"); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Fatalf("非法会话标识应报错：%v", err)
	}
}

func TestLinkAndHash(t *testing.T) {
	srv, _ := fakeS3(t, "lemuni-test")
	fs := openFake(t, srv, "", 0)
	ctx := context.Background()
	if _, err := fs.Put(ctx, "/d/报告 1.txt", strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}
	lk, err := fs.Link(ctx, "/d/报告 1.txt", vfs.LinkOptions{Download: true})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(lk.URL)
	if u.Query().Get("X-Amz-Expires") != "900" || !strings.Contains(u.Query().Get("response-content-disposition"), "attachment") {
		t.Fatalf("预签名地址参数不对：%s", lk.URL)
	}
	if strings.Contains(lk.URL, "SKTEST") {
		t.Fatal("预签名地址里出现了密钥")
	}
	resp, err := http.Get(lk.URL)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "hello" {
		t.Fatalf("预签名下载内容 %q", b)
	}
	if _, err := fs.Link(ctx, "/d", vfs.LinkOptions{}); !errors.Is(err, vfs.ErrIsDir) {
		t.Fatalf("目录直链应报 ErrIsDir：%v", err)
	}
	if _, err := fs.Hash(ctx, "/d/报告 1.txt", vfs.HashSHA256); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("sha256 应不支持：%v", err)
	}
}

func TestErrorsHideSecrets(t *testing.T) {
	// 服务端返回 403 SignatureDoesNotMatch：应归为 ErrAuthExpired，错误文字里不含密钥。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(403)
		io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>SignatureDoesNotMatch</Code><Message>bad</Message></Error>`)
	}))
	defer srv.Close()
	st, err := driver{}.Open(context.Background(), vfs.Config{"provider": "minio", "endpoint": srv.URL, "bucket": "b-1",
		"access_key": "AKTEST", "secret_key": "TOPSECRET"}, vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.List(context.Background(), "/", vfs.ListOptions{})
	if !errors.Is(err, vfs.ErrAuthExpired) || strings.Contains(err.Error(), "TOPSECRET") {
		t.Fatalf("错误归类或内容不对：%v", err)
	}
	if err := st.(vfs.Tester).Test(context.Background()); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("Test 应报 ErrAuthExpired：%v", err)
	}
}

func TestNeedsHTTPClient(t *testing.T) {
	_, err := driver{}.Open(context.Background(), vfs.Config{"provider": "aws", "bucket": "b-1", "access_key": "a", "secret_key": "s"}, vfs.Deps{})
	if !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("没有 HTTPClient 时应拒绝打开：%v", err)
	}
}

func TestParseConfig(t *testing.T) {
	base := func(kv ...string) vfs.Config {
		c := vfs.Config{"bucket": "my-bucket", "access_key": "a", "secret_key": "s"}
		for i := 0; i+1 < len(kv); i += 2 {
			c[kv[i]] = kv[i+1]
		}
		return c
	}
	cases := []struct {
		cfg    vfs.Config
		host   string
		secure bool
		path   bool
		region string
	}{
		{base("provider", "aws", "region", "ap-northeast-1"), "s3.ap-northeast-1.amazonaws.com", true, false, "ap-northeast-1"},
		{base("provider", "aws"), "s3.us-east-1.amazonaws.com", true, false, "us-east-1"},
		{base("provider", "qiniu", "region", "cn-south-1"), "s3.cn-south-1.qiniucs.com", true, false, "cn-south-1"},
		{base("provider", "huawei"), "obs.cn-north-4.myhuaweicloud.com", true, false, "cn-north-4"},
		{base("provider", "volcengine", "region", "cn-shanghai"), "tos-s3-cn-shanghai.volces.com", true, false, "cn-shanghai"},
		{base("provider", "ksyun"), "ks3-cn-beijing.ksyuncs.com", true, false, "cn-beijing"},
		{base("provider", "digitalocean", "region", "sgp1"), "sgp1.digitaloceanspaces.com", true, false, "sgp1"},
		{base("provider", "b2"), "s3.us-west-004.backblazeb2.com", true, false, "us-west-004"},
		{base("provider", "jdcloud"), "s3.cn-north-1.jdcloud-oss.com", true, false, "cn-north-1"},
		{base("provider", "wasabi"), "s3.us-east-1.wasabisys.com", true, false, "us-east-1"},
		{base("provider", "upyun"), "s3.api.upyun.com", true, false, "us-east-1"},
		{base("provider", "minio", "endpoint", "http://10.0.0.2:9000"), "10.0.0.2:9000", false, true, "us-east-1"},
		{base("provider", "minio", "endpoint", "minio.example.com", "path_style", "virtual"), "minio.example.com", true, false, "us-east-1"},
		{base("provider", "r2", "endpoint", "https://abc.r2.cloudflarestorage.com/"), "abc.r2.cloudflarestorage.com", true, true, "auto"},
	}
	for _, c := range cases {
		got, err := ParseConfig(c.cfg)
		if err != nil || got.Endpoint != c.host || got.Secure != c.secure || got.PathStyle != c.path || got.Region != c.region {
			t.Errorf("%v => %+v %v", c.cfg, got, err)
		}
	}
	for _, c := range []vfs.Config{
		base("provider", "r2"), // R2 必须填地址
		base("provider", "minio", "endpoint", "https://x.com/path"),
		base("provider", "minio", "endpoint", "https://user:pw@x.com"),
		base("provider", "minio", "endpoint", "ftp://x.com"),
		base("provider", "aws", "region", "美国"),
		base("provider", "nope"),
		base("provider", "aws", "bucket", "Bad_Bucket"),
		base("provider", "aws", "secret_key", ""),
		base("provider", "aws", "prefix", "a/../b"),
		base("provider", "aws", "path_style", "maybe"),
	} {
		if _, err := ParseConfig(c); !errors.Is(err, vfs.ErrInvalidConfig) {
			t.Errorf("%v 应报 ErrInvalidConfig，实际 %v", c, err)
		}
	}
	info := driver{}.Info()
	secret := 0
	for _, f := range info.Fields {
		if f.Secret {
			secret++
		}
		if (f.Key == "endpoint" || f.Key == "bucket") && !f.Endpoint {
			t.Errorf("%s 应标记 Endpoint", f.Key)
		}
	}
	if secret != 1 || len(info.SecretKeys()) != 1 || info.SecretKeys()[0] != "secret_key" {
		t.Fatalf("Secret 字段不对：%v", info.SecretKeys())
	}
}
