// Package enginetest 是引擎、传输与定时任务测试共用的环境：临时数据库、审计、引擎，
// 以及几个基于 memfs 的测试驱动（只在测试二进制里被导入）：
//
//   - memtest：完整能力（Mover、Copier、Hasher、Quotaer）；配置 bucket（Endpoint）、secret（密钥）、expired（模拟登录失效）；
//   - memplain：只有必选接口（没有 Mover / Copier，走全部兜底路径）；
//   - memmulti：只有必选接口 + 可续传分片上传（MultipartPutter），可注入分片阻塞；
//   - memparallel：同 memmulti，分片可以并发上传（PartUploader）；
//   - memauth：需要扫码登录（Authenticator），授权结果写进密钥字段 token。
package enginetest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/memfs"
)

// Owner 是本机所有者身份。
var Owner = &engine.Principal{LocalOwner: true, Username: "owner", Source: engine.SourceLocal}

// Env 是一套测试环境。
type Env struct {
	Dir    string
	Store  *store.Store
	Audit  *audit.Log
	Engine *engine.Engine
}

// New 创建测试环境（测试结束时自动关闭）。
func New(t testing.TB) *Env {
	t.Helper()
	dir := t.TempDir()
	box, err := crypt.New(bytes.Repeat([]byte{7}, crypt.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), filepath.Join(dir, "lemuni-drive.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	au := audit.New(st)
	eng, err := engine.New(engine.Options{Store: st, Audit: au, SpoolDir: filepath.Join(dir, "spool"), CacheDir: filepath.Join(dir, "cache"),
		SyncCopyLimit: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		eng.Close()
		st.Close()
	})
	return &Env{Dir: dir, Store: st, Audit: au, Engine: eng}
}

// Add 以本机所有者身份添加存储。
func (e *Env) Add(t testing.TB, name, driver string, cfg map[string]any) engine.StorageInfo {
	t.Helper()
	info, err := e.Engine.Storages().Add(context.Background(), Owner, engine.StorageInput{Name: &name, Driver: driver, Config: cfg})
	if err != nil {
		t.Fatalf("添加存储 %s：%v", name, err)
	}
	return info
}

// User 新建一个账号并返回它的身份（Source = web）。
func (e *Env) User(t testing.TB, name string, admin bool) *engine.Principal {
	t.Helper()
	u := &store.User{Username: name, PasswordHash: "x", IsAdmin: admin, CanAddStorage: true}
	if err := e.Store.CreateUser(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	return &engine.Principal{UserID: u.ID, Username: name, IsAdmin: admin, Source: engine.SourceWeb}
}

// Grant 给账号授权（storagePath 为存储内路径）。
func (e *Env) Grant(t testing.TB, userID int64, storage, storagePath, perm string) {
	t.Helper()
	ctx := context.Background()
	rec, err := e.Store.StorageByName(ctx, storage)
	if err != nil {
		t.Fatal(err)
	}
	gs, _ := e.Store.ListGrants(ctx, userID)
	gs = append(gs, store.Grant{UserID: userID, StorageID: rec.ID, Path: storagePath, Perm: perm})
	if err := e.Store.ReplaceGrants(ctx, userID, gs); err != nil {
		t.Fatal(err)
	}
}

// Put 以本机所有者身份写文件。
func (e *Env) Put(t testing.TB, path, content string) {
	t.Helper()
	if _, err := e.Engine.Write(context.Background(), Owner, path, strings.NewReader(content),
		engine.WriteOptions{Size: int64(len(content)), Conflict: engine.ConflictOverwrite}); err != nil {
		t.Fatalf("写 %s：%v", path, err)
	}
}

// Get 以本机所有者身份读文件。
func (e *Env) Get(t testing.TB, path string) string {
	t.Helper()
	rc, _, err := e.Engine.Open(context.Background(), Owner, path, vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatalf("读 %s：%v", path, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ---------- 测试驱动 ----------

var (
	bmu     sync.Mutex
	buckets = map[string]*memfs.FS{}
)

// Bucket 返回（必要时创建）名为 name 的内存桶。不同测试用不同名字避免互相影响。
func Bucket(name string) *memfs.FS {
	bmu.Lock()
	defer bmu.Unlock()
	b := buckets[name]
	if b == nil {
		b = memfs.New()
		buckets[name] = b
	}
	return b
}

// UniqueBucket 返回一个新的桶名。
func UniqueBucket() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "b" + hex.EncodeToString(b)
}

func init() {
	vfs.Register(memDriver{id: "memtest"})
	vfs.Register(memDriver{id: "memplain"})
	vfs.Register(memDriver{id: "memmulti"})
	vfs.Register(memDriver{id: "memparallel"})
	vfs.Register(memDriver{id: "memtrash"})
	vfs.Register(authDriver{})
	vfs.Register(webViewDriver{})
}

type memDriver struct{ id string }

func (d memDriver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: d.id, Name: "测试内存", NameEN: "Test memory", Group: "object", Icon: "test", Network: false,
		Fields: []vfs.Field{
			{Key: "bucket", Label: "桶", Type: "text", Required: true, Endpoint: true},
			{Key: "secret", Label: "密钥", Type: "password", Secret: true},
			{Key: "expired", Label: "模拟失效", Type: "bool", Advanced: true},
			{Key: "part_size", Label: "分片大小", Type: "number", Advanced: true},
		}}
}

func (d memDriver) Features(cfg vfs.Config) vfs.Features { return vfs.Features{} }

func (d memDriver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if err := cfg.Require("bucket"); err != nil {
		return nil, err
	}
	fs := Bucket(cfg.String("bucket"))
	var st vfs.Storage = fs
	if cfg.Bool("expired", false) {
		return expiredFS{}, nil
	}
	switch d.id {
	case "memplain":
		st = plainFS{fs}
	case "memtrash":
		st = trashFS{plainFS{fs}}
	case "memmulti":
		st = &multiFS{plainFS: plainFS{fs}, partSize: cfg.Int("part_size", 4), bucket: cfg.String("bucket")}
	case "memparallel":
		st = parallelFS{&multiFS{plainFS: plainFS{fs}, partSize: cfg.Int("part_size", 4), bucket: cfg.String("bucket")}}
	}
	return st, nil
}

// plainFS 只暴露必选接口。
type plainFS struct{ s vfs.Storage }

func (p plainFS) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	return p.s.List(ctx, dir, opt)
}
func (p plainFS) Stat(ctx context.Context, path string) (vfs.Entry, error) {
	return p.s.Stat(ctx, path)
}
func (p plainFS) Open(ctx context.Context, path string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	return p.s.Open(ctx, path, opt)
}
func (p plainFS) Put(ctx context.Context, path string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	return p.s.Put(ctx, path, r, opt)
}
func (p plainFS) Mkdir(ctx context.Context, path string) error  { return p.s.Mkdir(ctx, path) }
func (p plainFS) Remove(ctx context.Context, path string) error { return p.s.Remove(ctx, path) }
func (p plainFS) Close() error                                  { return nil }

// trashFS 模拟「网盘自带回收站」：Trash 直接删除（测试只看删除确认框的说明），
// /nodir 开头的路径声明不能进自带回收站（vfs.NativeTrashChecker）。
type trashFS struct{ plainFS }

func (t trashFS) Trash(ctx context.Context, p string) (string, error) { return p, t.s.Remove(ctx, p) }
func (t trashFS) Restore(context.Context, string) error               { return vfs.ErrNotSupported }
func (t trashFS) Purge(context.Context, string) error                 { return nil }
func (t trashFS) NativeTrash(_ context.Context, p string) bool {
	return !strings.HasPrefix(p, "/nodir")
}

// expiredFS 的每个操作都报登录失效。
type expiredFS struct{}

func expired(op string) error { return vfs.Errorf(op, "", vfs.ErrAuthExpired, "登录已失效") }

func (expiredFS) List(context.Context, string, vfs.ListOptions) (vfs.ListPage, error) {
	return vfs.ListPage{}, expired("list")
}
func (expiredFS) Stat(context.Context, string) (vfs.Entry, error) {
	return vfs.Entry{}, expired("stat")
}
func (expiredFS) Open(context.Context, string, vfs.ReadOptions) (io.ReadCloser, error) {
	return nil, expired("open")
}
func (expiredFS) Put(context.Context, string, io.Reader, vfs.PutOptions) (vfs.Entry, error) {
	return vfs.Entry{}, expired("put")
}
func (expiredFS) Mkdir(context.Context, string) error  { return expired("mkdir") }
func (expiredFS) Remove(context.Context, string) error { return expired("remove") }
func (expiredFS) Close() error                         { return nil }

// ---------- 分片上传 ----------

// PartHook 在每个分片上传前调用（测试注入阻塞或失败）；返回错误时该分片失败。
var PartHook atomic.Value // func(ctx context.Context, bucket string, n int) error

// PartCalls 统计成功上传的分片次数（按桶）。
var (
	pmu       sync.Mutex
	partCalls = map[string]int{}
	uploads   = map[string]*mupload{}
)

// PartCalls 返回桶上成功上传过的分片次数。
func PartCalls(bucket string) int {
	pmu.Lock()
	defer pmu.Unlock()
	return partCalls[bucket]
}

type multiFS struct {
	plainFS
	partSize int64
	bucket   string
}

type mupload struct {
	fs    *multiFS
	id    string
	path  string
	opt   vfs.PutOptions
	parts map[int][]byte
}

func (m *multiFS) CreateUpload(ctx context.Context, p string, opt vfs.PutOptions) (vfs.MultipartUpload, error) {
	if opt.Size < 0 {
		return nil, vfs.Errorf("upload", p, vfs.ErrNotSupported, "需要大小")
	}
	if !opt.Overwrite {
		if _, err := m.Stat(ctx, p); err == nil {
			return nil, vfs.Errorf("upload", p, vfs.ErrExist, "已存在")
		}
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	u := &mupload{fs: m, id: hex.EncodeToString(b), path: p, opt: opt, parts: map[int][]byte{}}
	pmu.Lock()
	uploads[u.id] = u
	pmu.Unlock()
	return u, nil
}

func (m *multiFS) ResumeUpload(ctx context.Context, p string, id string) (vfs.MultipartUpload, error) {
	pmu.Lock()
	defer pmu.Unlock()
	u := uploads[id]
	if u == nil || u.path != p {
		return nil, vfs.Errorf("upload", p, vfs.ErrNotExist, "会话不存在")
	}
	u.fs = m
	return u, nil
}

func (u *mupload) ID() string      { return u.id }
func (u *mupload) PartSize() int64 { return u.fs.partSize }
func (u *mupload) Completed() []int {
	pmu.Lock()
	defer pmu.Unlock()
	var out []int
	for n := range u.parts {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

func (u *mupload) PutPart(ctx context.Context, n int, data io.Reader, size int64) error {
	if h, ok := PartHook.Load().(func(context.Context, string, int) error); ok && h != nil {
		if err := h(ctx, u.fs.bucket, n); err != nil {
			return err
		}
	}
	b, err := io.ReadAll(data)
	if err != nil {
		return err
	}
	if int64(len(b)) != size {
		return vfs.Errorf("upload", u.path, vfs.ErrSizeMismatch, "分片长度不符")
	}
	pmu.Lock()
	u.parts[n] = b
	partCalls[u.fs.bucket]++
	pmu.Unlock()
	return nil
}

// parallelFS 的分片会话实现 vfs.PartUploader。
type parallelFS struct{ *multiFS }

type pupload struct{ *mupload }

func (p parallelFS) CreateUpload(ctx context.Context, path string, opt vfs.PutOptions) (vfs.MultipartUpload, error) {
	u, err := p.multiFS.CreateUpload(ctx, path, opt)
	if err != nil {
		return nil, err
	}
	return pupload{u.(*mupload)}, nil
}

func (p parallelFS) ResumeUpload(ctx context.Context, path string, id string) (vfs.MultipartUpload, error) {
	u, err := p.multiFS.ResumeUpload(ctx, path, id)
	if err != nil {
		return nil, err
	}
	return pupload{u.(*mupload)}, nil
}

// UploadPart 先报告已发送一半再执行 PartHook，用来检查失败时的进度退回。
func (u pupload) UploadPart(ctx context.Context, n int, data io.Reader, size int64, progress func(int64)) error {
	progress(size / 2)
	if err := u.PutPart(ctx, n, data, size); err != nil {
		return err
	}
	progress(size - size/2)
	return nil
}

func (u *mupload) Complete(ctx context.Context) (vfs.Entry, error) {
	pmu.Lock()
	keys := make([]int, 0, len(u.parts))
	for n := range u.parts {
		keys = append(keys, n)
	}
	sort.Ints(keys)
	var buf bytes.Buffer
	for _, n := range keys {
		buf.Write(u.parts[n])
	}
	delete(uploads, u.id)
	pmu.Unlock()
	opt := u.opt
	opt.Size = int64(buf.Len())
	return u.fs.plainFS.Put(ctx, u.path, &buf, opt)
}

func (u *mupload) Abort(ctx context.Context) error {
	pmu.Lock()
	delete(uploads, u.id)
	pmu.Unlock()
	return nil
}

// ---------- 扫码登录 ----------

type authDriver struct{}

func (authDriver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: "memauth", Name: "测试扫码", NameEN: "Test QR", Group: "netdisk", Icon: "test",
		Auth: &vfs.AuthInfo{Modes: []string{"qrcode"}},
		Fields: []vfs.Field{
			{Key: "bucket", Label: "桶", Type: "text", Required: true},
			{Key: "token", Label: "令牌", Type: "password", Secret: true, FromAuth: true, Required: true},
		}}
}

func (authDriver) Features(vfs.Config) vfs.Features { return vfs.Features{} }

func (authDriver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if cfg.String("token") == "" {
		return expiredFS{}, nil
	}
	return Bucket(cfg.String("bucket")), nil
}

func (authDriver) StartAuth(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.AuthSession, error) {
	return &authSession{}, nil
}

type authSession struct{ polls int }

func (s *authSession) Current() vfs.AuthStep {
	return vfs.AuthStep{Kind: "qrcode", QRContent: "lemuni-test://login", Status: "waiting_scan"}
}

func (s *authSession) Poll(ctx context.Context, inputs map[string]string) (vfs.AuthStep, error) {
	s.polls++
	if s.polls < 2 {
		return vfs.AuthStep{Kind: "qrcode", QRContent: "lemuni-test://login", Status: "scanned"}, nil
	}
	return vfs.AuthStep{Kind: "done"}, nil
}

func (s *authSession) Result() map[string]any {
	return map[string]any{"token": "tok-secret-value", "unknown_key": "dropped"}
}

func (s *authSession) Close() {}

// ---------- 内嵌登录页（webview）----------

// webViewDriver 有两种登录方式：qrcode（同 memauth）与 web_login（内嵌登录页，Cookie 判定）。
// web_login 成功条件：提交的 Cookie 里有 login.example.test 域下的 SID，令牌取它的值。
type webViewDriver struct{}

func (webViewDriver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: "memwebview", Name: "测试内嵌登录", NameEN: "Test webview", Group: "netdisk", Icon: "test",
		Auth: &vfs.AuthInfo{Modes: []string{"qrcode", "web_login"}, ModeField: "login_mode", WebViewModes: []string{"web_login"}},
		Fields: []vfs.Field{
			{Key: "login_mode", Label: "登录方式", Type: "select", Default: "qrcode",
				Options: []vfs.Option{{Value: "qrcode", Label: "扫码"}, {Value: "web_login", Label: "内嵌登录页"}}},
			{Key: "bucket", Label: "桶", Type: "text", Required: true},
			{Key: "server", Label: "服务器", Type: "text", Endpoint: true},
			{Key: "app_secret", Label: "应用密钥", Type: "password", Secret: true},
			{Key: "token", Label: "令牌", Type: "password", Secret: true, FromAuth: true, Required: true},
		}}
}

var (
	lastAuthMu  sync.Mutex
	lastAuthCfg vfs.Config
)

// LastWebViewAuthConfig 返回 memwebview 最近一次 StartAuth 收到的配置（测试核对「已保存配置 + 补丁」用）。
func LastWebViewAuthConfig() vfs.Config {
	lastAuthMu.Lock()
	defer lastAuthMu.Unlock()
	return lastAuthCfg.Clone()
}

func (webViewDriver) Features(vfs.Config) vfs.Features { return vfs.Features{} }

func (webViewDriver) Open(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.Storage, error) {
	if cfg.String("token") == "" {
		return expiredFS{}, nil
	}
	return Bucket(cfg.String("bucket")), nil
}

// WebViewTestSpec 是 memwebview 下发的内嵌登录页描述（测试核对原样透传用）。
var WebViewTestSpec = vfs.WebViewSpec{URL: "https://login.example.test/sign-in", UserAgent: "LemuniTest/1.0",
	SuccessCookies: []vfs.WebViewCookieRule{{Domain: "example.test", Name: "SID"}},
	AfterURLs:      []string{"https://login.example.test/after"}, CookieDomains: []string{"example.test"}, TimeoutSec: 300}

func (webViewDriver) StartAuth(ctx context.Context, cfg vfs.Config, deps vfs.Deps) (vfs.AuthSession, error) {
	lastAuthMu.Lock()
	lastAuthCfg = cfg.Clone()
	lastAuthMu.Unlock()
	if cfg.String("login_mode") != "web_login" {
		return &authSession{}, nil
	}
	return vfs.NewWebViewSession(WebViewTestSpec, "请在打开的页面里登录", func(ctx context.Context, r vfs.WebViewResult) (map[string]any, error) {
		sid := vfs.PickCookie(r.CookiesFor("example.test"), "SID", nil, func(vfs.WebCookie) bool { return true })
		if sid == "" {
			return nil, vfs.Errorf("auth", "", vfs.ErrAuthExpired, "没有登录凭据")
		}
		return map[string]any{"token": sid + "|" + r.Result}, nil
	}), nil
}
