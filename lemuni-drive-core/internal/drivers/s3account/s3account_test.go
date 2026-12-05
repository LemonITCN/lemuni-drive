package s3account

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/objacct"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

// fake 是带多个存储桶的 gofakes3，记录 ListBuckets 次数。
type fake struct {
	mu    sync.Mutex
	lists int
	h     http.Handler
	be    *s3mem.Backend
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/" {
		f.mu.Lock()
		f.lists++
		f.mu.Unlock()
		if !strings.Contains(r.Header.Get("Authorization"), "Credential=AKTEST/") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<Error><Code>InvalidAccessKeyId</Code><Message>bad key</Message></Error>`))
			return
		}
	}
	f.h.ServeHTTP(w, r)
}

func newFake(t *testing.T, buckets ...string) (*fake, string) {
	t.Helper()
	be := s3mem.New()
	for _, b := range buckets {
		if err := be.CreateBucket(b); err != nil {
			t.Fatal(err)
		}
	}
	f := &fake{be: be, h: gofakes3.New(be, gofakes3.WithoutVersioning()).Server()}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

type saver struct {
	mu  sync.Mutex
	got map[string]any
}

func (s *saver) save(ctx context.Context, changed map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.got == nil {
		s.got = map[string]any{}
	}
	for k, v := range changed {
		s.got[k] = v
	}
	return nil
}

func open(t *testing.T, url string, extra vfs.Config) (*objacct.FS, *saver) {
	t.Helper()
	cfg := vfs.Config{"provider": "minio", "endpoint": url, "access_key": "AKTEST", "secret_key": "SKTEST"}
	for k, v := range extra {
		cfg[k] = v
	}
	sv := &saver{}
	st, err := driver{}.Open(context.Background(), cfg, vfs.Deps{HTTPClient: &http.Client{}, SaveConfig: sv.save})
	if err != nil {
		t.Fatal(err)
	}
	return st.(*objacct.FS), sv
}

func TestVFSSuiteInsideBucket(t *testing.T) {
	_, url := newFake(t, "alpha", "beta")
	fs, _ := open(t, url, nil)
	vfstest.Run(t, fs, vfstest.Options{Root: "/alpha/vfstest-套件", Features: driver{}.Features(nil)})
}

func TestBucketRoot(t *testing.T) {
	ctx := context.Background()
	fk, url := newFake(t, "alpha", "beta", "gamma")
	fs, sv := open(t, url, nil)

	pg, err := fs.List(ctx, "/", vfs.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range pg.Entries {
		names = append(names, e.Name)
		if !e.IsDir || e.Path != "/"+e.Name || e.Extra["region"] != "us-east-1" || e.Extra["created"] == nil || e.Extra["bucket"] != true {
			t.Errorf("存储桶条目不对：%+v", e)
		}
	}
	if strings.Join(names, ",") != "alpha,beta,gamma" {
		t.Fatalf("存储桶列表：%v", names)
	}
	if sv.got["account"] != "GoFakeS3" || fs.Account() != "GoFakeS3" {
		t.Fatalf("账号显示名应回写：%v", sv.got)
	}

	// 两个桶各写一个文件，互不影响
	for _, b := range []string{"alpha", "beta"} {
		if _, err := fs.Put(ctx, "/"+b+"/d/x.txt", strings.NewReader(b), vfs.PutOptions{Size: int64(len(b))}); err != nil {
			t.Fatal(err)
		}
	}
	rc, err := fs.Open(ctx, "/beta/d/x.txt", vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(rc)
	rc.Close()
	if string(data) != "beta" {
		t.Fatalf("读到 %q", data)
	}
	e, err := fs.Stat(ctx, "/alpha/d")
	if err != nil || !e.IsDir || e.Path != "/alpha/d" || e.Name != "d" {
		t.Fatalf("Stat：%+v %v", e, err)
	}
	if e, err := fs.Stat(ctx, "/alpha"); err != nil || !e.IsDir || e.Extra["region"] == nil {
		t.Fatalf("Stat 存储桶：%+v %v", e, err)
	}

	// 根目录：不能放文件、不能删除 / 移动存储桶、默认不能建存储桶
	if _, err := fs.Put(ctx, "/f.txt", strings.NewReader("x"), vfs.PutOptions{Size: 1}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("根目录放文件：%v", err)
	}
	if err := fs.Remove(ctx, "/alpha"); !errors.Is(err, vfs.ErrPermission) {
		t.Errorf("删除存储桶：%v", err)
	}
	if _, err := fs.Move(ctx, "/alpha", "/delta", false); !errors.Is(err, vfs.ErrPermission) {
		t.Errorf("改名存储桶：%v", err)
	}
	if err := fs.Mkdir(ctx, "/delta"); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("默认不允许建存储桶：%v", err)
	}
	if err := fs.Mkdir(ctx, "/alpha"); err != nil {
		t.Errorf("已有的存储桶 Mkdir 应成功：%v", err)
	}
	if _, err := fs.Stat(ctx, "/nope/x"); !errors.Is(err, vfs.ErrNotExist) {
		t.Errorf("不存在的存储桶：%v", err)
	}
	if _, err := fs.Open(ctx, "/alpha", vfs.ReadOptions{Length: -1}); !errors.Is(err, vfs.ErrIsDir) {
		t.Errorf("打开存储桶：%v", err)
	}

	// 跨存储桶移动交给引擎（ErrNotSupported），同桶内正常
	if _, err := fs.Move(ctx, "/alpha/d/x.txt", "/beta/y.txt", false); !errors.Is(err, vfs.ErrNotSupported) {
		t.Errorf("跨桶移动：%v", err)
	}
	if e, err := fs.Move(ctx, "/alpha/d/x.txt", "/alpha/y.txt", false); err != nil || e.Path != "/alpha/y.txt" {
		t.Errorf("同桶移动：%+v %v", e, err)
	}

	// 存储桶列表有缓存：短时间内重复访问不会每次都列存储桶
	fk.mu.Lock()
	before := fk.lists
	fk.mu.Unlock()
	for i := 0; i < 5; i++ {
		if _, err := fs.Stat(ctx, "/alpha/y.txt"); err != nil {
			t.Fatal(err)
		}
	}
	fk.mu.Lock()
	after := fk.lists
	fk.mu.Unlock()
	if after != before {
		t.Errorf("存储桶列表应缓存，实际多列了 %d 次", after-before)
	}
	// Refresh 强制重列，能看到控制台里新建的桶
	if err := fk.be.CreateBucket("epsilon"); err != nil {
		t.Fatal(err)
	}
	pg, _ = fs.List(ctx, "/", vfs.ListOptions{Refresh: true})
	if len(pg.Entries) != 4 {
		t.Fatalf("刷新后应看到新桶：%d", len(pg.Entries))
	}
}

func TestTrashInsideBucket(t *testing.T) {
	ctx := context.Background()
	_, url := newFake(t, "alpha")
	fs, _ := open(t, url, nil)
	if _, err := fs.Put(ctx, "/alpha/a/b.txt", bytes.NewReader([]byte("hello")), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}
	ref, err := fs.Trash(ctx, "/alpha/a/b.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(ctx, "/alpha/a/b.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("进回收站后原位置应不存在：%v", err)
	}
	pg, _ := fs.List(ctx, "/alpha", vfs.ListOptions{})
	for _, e := range pg.Entries {
		if strings.Contains(e.Path, ".lemuni-trash") {
			t.Fatalf("桶内回收目录应隐藏：%+v", e)
		}
	}
	if err := fs.Restore(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if e, err := fs.Stat(ctx, "/alpha/a/b.txt"); err != nil || e.Size != 5 {
		t.Fatalf("恢复后：%+v %v", e, err)
	}
	ref, _ = fs.Trash(ctx, "/alpha/a/b.txt")
	if err := fs.Purge(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if err := fs.Purge(ctx, ref); err != nil {
		t.Fatalf("重复清空应视为成功：%v", err)
	}
	if err := fs.Restore(ctx, "alpha:zz:/../x"); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Fatalf("非法引用：%v", err)
	}
	if _, err := fs.Trash(ctx, "/alpha"); !errors.Is(err, vfs.ErrPermission) {
		t.Fatalf("存储桶不能进回收站：%v", err)
	}
}

func TestCreateBucketWhenAllowed(t *testing.T) {
	ctx := context.Background()
	_, url := newFake(t, "alpha")
	fs, _ := open(t, url, vfs.Config{"allow_create_bucket": true})
	if err := fs.Mkdir(ctx, "/new-bucket/sub"); err != nil {
		t.Fatal(err)
	}
	pg, _ := fs.List(ctx, "/", vfs.ListOptions{Refresh: true})
	if len(pg.Entries) != 2 {
		t.Fatalf("应新建存储桶：%+v", pg.Entries)
	}
	if e, err := fs.Stat(ctx, "/new-bucket/sub"); err != nil || !e.IsDir {
		t.Fatalf("新桶里的目录：%+v %v", e, err)
	}
	if err := fs.Mkdir(ctx, "/Bad_Name"); !errors.Is(err, vfs.ErrInvalidPath) {
		t.Fatalf("非法桶名：%v", err)
	}
}

func TestBadKey(t *testing.T) {
	_, url := newFake(t, "alpha")
	cfg := vfs.Config{"provider": "minio", "endpoint": url, "access_key": "WRONG", "secret_key": "TOPSECRET"}
	st, err := driver{}.Open(context.Background(), cfg, vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatal(err)
	}
	err = st.(vfs.Tester).Test(context.Background())
	if !errors.Is(err, vfs.ErrAuthExpired) || strings.Contains(err.Error(), "TOPSECRET") {
		t.Fatalf("密钥错误应报 ErrAuthExpired 且不含密钥：%v", err)
	}
}

func TestParseConfig(t *testing.T) {
	c, err := ParseConfig(vfs.Config{"access_key": "a", "secret_key": "b", "region": "eu-west-1"})
	if err != nil || c.Endpoint != "s3.eu-west-1.amazonaws.com" || c.Template == "" || c.Provider != "aws" {
		t.Fatalf("AWS 默认：%+v %v", c, err)
	}
	c, err = ParseConfig(vfs.Config{"provider": "r2", "endpoint": "acc.r2.cloudflarestorage.com", "access_key": "a", "secret_key": "b"})
	if err != nil || c.Template != "" || c.Region != "auto" || !c.PathStyle {
		t.Fatalf("R2：%+v %v", c, err)
	}
	if _, err := ParseConfig(vfs.Config{"provider": "minio", "access_key": "a", "secret_key": "b"}); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("MinIO 缺端点：%v", err)
	}
	info := driver{}.Info()
	if !info.BucketRoot || info.AccountField != "account" {
		t.Fatalf("%+v", info)
	}
	for _, f := range info.Fields {
		if f.Key == "bucket" || f.Key == "prefix" {
			t.Errorf("账号型不应有字段 %s", f.Key)
		}
	}
}
