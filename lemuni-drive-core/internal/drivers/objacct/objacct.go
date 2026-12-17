// Package objacct 是账号型对象存储（cos_account / oss_account / s3_account）的公共层：
// 一个存储对应一个云账号（或子账号）的访问密钥，根目录第一层列出账号下的全部存储桶，
// 进入存储桶后交给各自已有的单桶实现（objfs）。
//
// 路径映射：/ → 存储桶列表；/<桶> → 桶根；/<桶>/<路径> → 桶内 /<路径>。
// 规则（docs/drivers/cos_account.md 等）：
//   - 根目录下不能放文件；建目录 = 建存储桶，默认不允许（驱动配置 allow_create_bucket 打开）；
//   - 不能在这里删除、移动或改名存储桶（误删整个桶的代价太大，请到云控制台操作）；
//   - 跨存储桶的移动 / 复制返回 ErrNotSupported，引擎改用读写复制（大文件、目录转传输任务）；
//   - 回收站：每个桶自己的 /.lemuni-trash（实现 vfs.Trasher，引用里带桶名），列表里隐藏；
//   - 容量（Quotaer）不实现：对象存储没有总容量，引擎返回 ErrNotSupported。
package objacct

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Bucket 是账号下的一个存储桶。
type Bucket struct {
	Name         string
	Region       string    // 地域（各云自己的写法，如 ap-guangzhou、cn-hangzhou、us-east-1），未知为空
	StorageClass string    // 存储桶默认存储类型，未知为空
	Created      time.Time // 创建时间，未知为零值
	// Endpoint 是服务端在列表里直接给出的访问域名（OSS 的 ExtranetEndpoint 等），驱动自用。
	Endpoint string
	// Internal 是内网访问域名（OSS 的 IntranetEndpoint），驱动自用。
	Internal string
}

// Service 是账号级的后端：列存储桶、打开存储桶、（可选）建存储桶。
type Service interface {
	// ListBuckets 列出账号下的全部存储桶，并返回账号 ID / 显示名（拿不到时为空）。
	ListBuckets(ctx context.Context) (buckets []Bucket, account string, err error)
	// OpenBucket 打开一个存储桶（不连网或只做轻量探测，如查地域）。
	OpenBucket(ctx context.Context, b Bucket) (*objfs.FS, error)
	// CreateBucket 新建存储桶；不支持时返回 ErrNotSupported。
	CreateBucket(ctx context.Context, name string) (Bucket, error)
}

// Options 是 FS 的参数。
type Options struct {
	// Label 是给人看的名字（「腾讯云账号」等），用于错误说明。
	Label string
	// AllowCreateBucket 允许在根目录建目录 = 新建存储桶。
	AllowCreateBucket bool
	// AccountKey 是存放账号 ID 的配置键（DriverInfo.AccountField）；列出存储桶后与 Account 不同就经 SaveConfig 回写。
	AccountKey string
	// Account 是配置里已保存的账号 ID。
	Account string
	// SaveConfig 来自 vfs.Deps（可为 nil，例如添加存储前的试打开）。
	SaveConfig func(ctx context.Context, changed map[string]any) error
	// Log 来自 vfs.Deps（可为 nil）。
	Log vfs.Logger
	// BucketTTL 是存储桶列表在内存里的有效期（默认 30 秒）；根目录 List 带 Refresh 时总是重新读取。
	BucketTTL time.Duration
	// Now 用于测试。
	Now func() time.Time
}

// FS 实现 vfs.Storage 以及 Mover、Copier、Linker、Hasher、MultipartPutter、Trasher、Tester。
type FS struct {
	svc Service
	o   Options

	mu       sync.Mutex
	buckets  map[string]Bucket
	order    []string
	loadedAt time.Time
	opened   map[string]*objfs.FS
	account  string

	loadMu sync.Mutex // 串行化列存储桶请求
}

var (
	_ vfs.Storage         = (*FS)(nil)
	_ vfs.Mover           = (*FS)(nil)
	_ vfs.Copier          = (*FS)(nil)
	_ vfs.Linker          = (*FS)(nil)
	_ vfs.Hasher          = (*FS)(nil)
	_ vfs.MultipartPutter = (*FS)(nil)
	_ vfs.PartUploader    = (*upload)(nil)
	_ vfs.Trasher         = (*FS)(nil)
	_ vfs.Tester          = (*FS)(nil)
	_ vfs.PublicLinker    = (*FS)(nil)

	_ objfs.PublicLinkBatcher = (*FS)(nil)
)

// New 创建 FS（不连网）。
func New(svc Service, o Options) *FS {
	if o.BucketTTL <= 0 {
		o.BucketTTL = 30 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Label == "" {
		o.Label = "对象存储账号"
	}
	return &FS{svc: svc, o: o, opened: map[string]*objfs.FS{}, account: o.Account}
}

// ---------------- 路径与存储桶 ----------------

// split 把路径拆成存储桶与桶内路径："/" → ("", "/")；"/b" → ("b", "/")；"/b/x/y" → ("b", "/x/y")。
func split(p string) (bucket, inner string) {
	if p == "/" {
		return "", "/"
	}
	rest := strings.TrimPrefix(p, "/")
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		return rest[:i], rest[i:]
	}
	return rest, "/"
}

// outer 把桶内路径换回存储路径。
func outer(bucket, inner string) string {
	if inner == "/" {
		return "/" + bucket
	}
	return "/" + bucket + inner
}

func (f *FS) mapEntry(bucket string, e vfs.Entry) vfs.Entry {
	e.Path = outer(bucket, e.Path)
	if e.Name == "" || e.Path == "/"+bucket {
		e.Name = bucket
	}
	return e
}

// load 读取存储桶列表（有效期内且不要求刷新时用内存里的）。
func (f *FS) load(ctx context.Context, refresh bool) error {
	f.loadMu.Lock()
	defer f.loadMu.Unlock()
	f.mu.Lock()
	fresh := !f.loadedAt.IsZero() && f.o.Now().Sub(f.loadedAt) < f.o.BucketTTL
	f.mu.Unlock()
	if fresh && !refresh {
		return nil
	}
	list, account, err := f.svc.ListBuckets(ctx)
	if err != nil {
		return err
	}
	m := make(map[string]Bucket, len(list))
	order := make([]string, 0, len(list))
	for _, b := range list {
		if b.Name == "" {
			continue
		}
		if _, dup := m[b.Name]; !dup {
			order = append(order, b.Name)
		}
		m[b.Name] = b
	}
	sort.Strings(order)
	f.mu.Lock()
	// 已经不存在、或地域 / 访问域名变了（删了重建）的存储桶要重新打开
	for name, fs := range f.opened {
		nb, ok := m[name]
		ob := f.buckets[name]
		if !ok || nb.Region != ob.Region || nb.Endpoint != ob.Endpoint || nb.Internal != ob.Internal {
			delete(f.opened, name)
			_ = fs.Close()
		}
	}
	f.buckets, f.order, f.loadedAt = m, order, f.o.Now()
	save := account != "" && account != f.account && f.o.AccountKey != "" && f.o.SaveConfig != nil
	if account != "" {
		f.account = account
	}
	f.mu.Unlock()
	if save {
		// 账号 ID 只用于界面显示，回写失败不影响使用
		if err := f.o.SaveConfig(ctx, map[string]any{f.o.AccountKey: account}); err != nil && f.o.Log != nil {
			f.o.Log.Warn("回写账号 ID 失败", "error", err)
		}
	}
	return nil
}

// Account 返回最近一次列出存储桶时得到的账号 ID（测试与界面用）。
func (f *FS) Account() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.account
}

// bucket 查找存储桶：内存里没有时重新读一次列表（可能是刚在控制台建的）。
func (f *FS) bucket(ctx context.Context, op, p, name string) (Bucket, error) {
	if err := f.load(ctx, false); err != nil {
		return Bucket{}, err
	}
	f.mu.Lock()
	b, ok := f.buckets[name]
	stale := f.o.Now().Sub(f.loadedAt) > time.Second
	f.mu.Unlock()
	if !ok && stale {
		if err := f.load(ctx, true); err != nil {
			return Bucket{}, err
		}
		f.mu.Lock()
		b, ok = f.buckets[name]
		f.mu.Unlock()
	}
	if !ok {
		return Bucket{}, vfs.Errorf(op, p, vfs.ErrNotExist, "存储桶「%s」不存在", name)
	}
	return b, nil
}

// fs 返回存储桶对应的单桶实现。
func (f *FS) fs(ctx context.Context, op, p, name string) (*objfs.FS, error) {
	b, err := f.bucket(ctx, op, p, name)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	x := f.opened[name]
	f.mu.Unlock()
	if x != nil {
		return x, nil
	}
	x, err = f.svc.OpenBucket(ctx, b)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	if y := f.opened[name]; y != nil {
		x = y
	} else {
		f.opened[name] = x
	}
	f.mu.Unlock()
	return x, nil
}

func bucketEntry(b Bucket) vfs.Entry {
	extra := map[string]any{"bucket": true}
	if b.Region != "" {
		extra["region"] = b.Region
	}
	if b.StorageClass != "" {
		extra["storage_class"] = b.StorageClass
	}
	if !b.Created.IsZero() {
		extra["created"] = b.Created.UTC().Format(time.RFC3339)
	}
	return vfs.Entry{Path: "/" + b.Name, Name: b.Name, IsDir: true, ModTime: b.Created, Extra: extra}
}

func (f *FS) rootOnly(op, p string) error {
	return vfs.Errorf(op, p, vfs.ErrNotSupported, "%s的根目录下只能是存储桶，文件请放进某个存储桶", f.o.Label)
}

func (f *FS) bucketOp(op, p string) error {
	return vfs.Errorf(op, p, vfs.ErrPermission, "不能在 LemuniDrive 里删除、移动或改名存储桶，请到云控制台操作")
}

// innerErr 把桶内实现返回的错误里的路径换回存储路径。
func innerErr(bucket string, err error) error {
	var ve *vfs.Error
	if errors.As(err, &ve) && ve.Path != "" && strings.HasPrefix(ve.Path, "/") {
		cp := *ve
		cp.Path = outer(bucket, ve.Path)
		return &cp
	}
	return err
}

// ---------------- vfs.Storage ----------------

// List 见 vfs.Storage。根目录列出存储桶（不分页）；桶内交给单桶实现，并隐藏桶内的回收站目录。
func (f *FS) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	name, inner := split(dir)
	if name == "" {
		if err := f.load(ctx, opt.Refresh); err != nil {
			return vfs.ListPage{}, err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		out := vfs.ListPage{Entries: make([]vfs.Entry, 0, len(f.order))}
		for _, n := range f.order {
			out.Entries = append(out.Entries, bucketEntry(f.buckets[n]))
		}
		return out, nil
	}
	x, err := f.fs(ctx, "list", dir, name)
	if err != nil {
		return vfs.ListPage{}, err
	}
	page, err := x.List(ctx, inner, opt)
	if err != nil {
		return vfs.ListPage{}, innerErr(name, err)
	}
	out := vfs.ListPage{Entries: make([]vfs.Entry, 0, len(page.Entries)), Next: page.Next}
	for _, e := range page.Entries {
		if vfs.IsInternal(e.Path) {
			continue
		}
		out.Entries = append(out.Entries, f.mapEntry(name, e))
	}
	return out, nil
}

// Stat 见 vfs.Storage。
func (f *FS) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	name, inner := split(p)
	if name == "" {
		return vfs.Entry{Path: "/", Name: "", IsDir: true}, nil
	}
	if inner == "/" {
		b, err := f.bucket(ctx, "stat", p, name)
		if err != nil {
			return vfs.Entry{}, err
		}
		return bucketEntry(b), nil
	}
	if vfs.IsInternal(inner) {
		return vfs.Entry{}, vfs.Errorf("stat", p, vfs.ErrNotExist, "路径不存在")
	}
	x, err := f.fs(ctx, "stat", p, name)
	if err != nil {
		return vfs.Entry{}, err
	}
	e, err := x.Stat(ctx, inner)
	if err != nil {
		return vfs.Entry{}, innerErr(name, err)
	}
	return f.mapEntry(name, e), nil
}

// Open 见 vfs.Storage。
func (f *FS) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	name, inner := split(p)
	if name == "" || inner == "/" {
		if name != "" {
			if _, err := f.bucket(ctx, "open", p, name); err != nil {
				return nil, err
			}
		}
		return nil, vfs.Errorf("open", p, vfs.ErrIsDir, "是目录")
	}
	x, err := f.fs(ctx, "open", p, name)
	if err != nil {
		return nil, err
	}
	rc, err := x.Open(ctx, inner, opt)
	return rc, innerErr(name, err)
}

// Put 见 vfs.Storage。根目录下不能放文件；存储桶不存在时不会自动新建。
func (f *FS) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	name, inner := split(p)
	if inner == "/" {
		return vfs.Entry{}, f.rootOnly("put", p)
	}
	x, err := f.fs(ctx, "put", p, name)
	if err != nil {
		return vfs.Entry{}, err
	}
	e, err := x.Put(ctx, inner, r, opt)
	if err != nil {
		return vfs.Entry{}, innerErr(name, err)
	}
	return f.mapEntry(name, e), nil
}

// Mkdir 见 vfs.Storage。在根目录建目录 = 新建存储桶（需要打开 allow_create_bucket）。
func (f *FS) Mkdir(ctx context.Context, p string) error {
	name, inner := split(p)
	if name == "" {
		return nil
	}
	if err := f.ensureBucket(ctx, p, name); err != nil {
		return err
	}
	if inner == "/" {
		return nil
	}
	x, err := f.fs(ctx, "mkdir", p, name)
	if err != nil {
		return err
	}
	return innerErr(name, x.Mkdir(ctx, inner))
}

func (f *FS) ensureBucket(ctx context.Context, p, name string) error {
	_, err := f.bucket(ctx, "mkdir", p, name)
	if err == nil || !errors.Is(err, vfs.ErrNotExist) {
		return err
	}
	if !f.o.AllowCreateBucket {
		return vfs.Errorf("mkdir", p, vfs.ErrNotSupported,
			"存储桶「%s」不存在。在根目录新建文件夹就是新建存储桶，默认不允许；需要时请在存储设置里打开「允许新建存储桶」，或到云控制台创建", name)
	}
	b, err := f.svc.CreateBucket(ctx, name)
	if err != nil {
		return err
	}
	f.mu.Lock()
	if f.buckets == nil {
		f.buckets = map[string]Bucket{}
	}
	if _, ok := f.buckets[b.Name]; !ok {
		f.order = append(f.order, b.Name)
		sort.Strings(f.order)
	}
	f.buckets[b.Name] = b
	f.mu.Unlock()
	return nil
}

// Remove 见 vfs.Storage。不能删除存储桶本身。
func (f *FS) Remove(ctx context.Context, p string) error {
	name, inner := split(p)
	if name == "" || inner == "/" {
		if name != "" {
			if _, err := f.bucket(ctx, "remove", p, name); err != nil {
				return err
			}
		}
		return f.bucketOp("remove", p)
	}
	x, err := f.fs(ctx, "remove", p, name)
	if err != nil {
		return err
	}
	return innerErr(name, x.Remove(ctx, inner))
}

// Close 见 vfs.Storage。
func (f *FS) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, x := range f.opened {
		_ = x.Close()
		delete(f.opened, k)
	}
	return nil
}

// ---------------- 可选接口 ----------------

// pair 检查一对路径：都在同一个存储桶里、都不是存储桶本身时返回桶内实现与桶内路径。
func (f *FS) pair(ctx context.Context, op, src, dst string) (*objfs.FS, string, string, string, error) {
	sb, si := split(src)
	db, di := split(dst)
	if sb == "" || si == "/" {
		return nil, "", "", "", f.bucketOp(op, src)
	}
	if db == "" || di == "/" {
		return nil, "", "", "", f.rootOnly(op, dst)
	}
	if sb != db {
		// 跨存储桶：交给引擎读写复制（不同地域的桶之间没有可靠的服务端复制）
		if _, err := f.bucket(ctx, op, dst, db); err != nil {
			return nil, "", "", "", err
		}
		return nil, "", "", "", vfs.Errorf(op, src, vfs.ErrNotSupported, "跨存储桶不能直接%s", map[string]string{"move": "移动", "copy": "复制"}[op])
	}
	x, err := f.fs(ctx, op, src, sb)
	if err != nil {
		return nil, "", "", "", err
	}
	return x, sb, si, di, nil
}

// Move 见 vfs.Mover。
func (f *FS) Move(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	x, b, si, di, err := f.pair(ctx, "move", src, dst)
	if err != nil {
		return vfs.Entry{}, err
	}
	e, err := x.Move(ctx, si, di, overwrite)
	if err != nil {
		return vfs.Entry{}, innerErr(b, err)
	}
	return f.mapEntry(b, e), nil
}

// Copy 见 vfs.Copier。
func (f *FS) Copy(ctx context.Context, src, dst string, overwrite bool) (vfs.Entry, error) {
	x, b, si, di, err := f.pair(ctx, "copy", src, dst)
	if err != nil {
		return vfs.Entry{}, err
	}
	e, err := x.Copy(ctx, si, di, overwrite)
	if err != nil {
		return vfs.Entry{}, innerErr(b, err)
	}
	return f.mapEntry(b, e), nil
}

func (f *FS) fileFS(ctx context.Context, op, p string) (*objfs.FS, string, string, error) {
	name, inner := split(p)
	if name == "" || inner == "/" {
		return nil, "", "", vfs.Errorf(op, p, vfs.ErrIsDir, "是目录")
	}
	x, err := f.fs(ctx, op, p, name)
	return x, name, inner, err
}

// Link 见 vfs.Linker。
func (f *FS) Link(ctx context.Context, p string, opt vfs.LinkOptions) (vfs.Link, error) {
	x, b, inner, err := f.fileFS(ctx, "link", p)
	if err != nil {
		return vfs.Link{}, err
	}
	l, err := x.Link(ctx, inner, opt)
	return l, innerErr(b, err)
}

// Hash 见 vfs.Hasher。
func (f *FS) Hash(ctx context.Context, p string, algo string) (string, error) {
	x, b, inner, err := f.fileFS(ctx, "hash", p)
	if err != nil {
		return "", err
	}
	h, err := x.Hash(ctx, inner, algo)
	return h, innerErr(b, err)
}

type upload struct {
	vfs.MultipartUpload
	f      *FS
	bucket string
}

// UploadPart 见 vfs.PartUploader：转给桶内的会话，否则外面这层会挡掉并发分片与实时进度。
func (u *upload) UploadPart(ctx context.Context, n int, data io.Reader, size int64, progress func(int64)) error {
	pu, ok := u.MultipartUpload.(vfs.PartUploader)
	if !ok {
		return innerErr(u.bucket, vfs.ErrNotSupported)
	}
	return innerErr(u.bucket, pu.UploadPart(ctx, n, data, size, progress))
}

// PutPart 见 vfs.MultipartUpload。
func (u *upload) PutPart(ctx context.Context, n int, data io.Reader, size int64) error {
	return innerErr(u.bucket, u.MultipartUpload.PutPart(ctx, n, data, size))
}

func (u *upload) Complete(ctx context.Context) (vfs.Entry, error) {
	e, err := u.MultipartUpload.Complete(ctx)
	if err != nil {
		return vfs.Entry{}, innerErr(u.bucket, err)
	}
	return u.f.mapEntry(u.bucket, e), nil
}

// CreateUpload 见 vfs.MultipartPutter。
func (f *FS) CreateUpload(ctx context.Context, p string, opt vfs.PutOptions) (vfs.MultipartUpload, error) {
	name, inner := split(p)
	if inner == "/" {
		return nil, f.rootOnly("put", p)
	}
	x, err := f.fs(ctx, "put", p, name)
	if err != nil {
		return nil, err
	}
	u, err := x.CreateUpload(ctx, inner, opt)
	if err != nil {
		return nil, innerErr(name, err)
	}
	return &upload{MultipartUpload: u, f: f, bucket: name}, nil
}

// ResumeUpload 见 vfs.MultipartPutter（会话 ID 只含桶内信息，存储桶由路径决定）。
func (f *FS) ResumeUpload(ctx context.Context, p string, id string) (vfs.MultipartUpload, error) {
	name, inner := split(p)
	if inner == "/" {
		return nil, f.rootOnly("put", p)
	}
	x, err := f.fs(ctx, "put", p, name)
	if err != nil {
		return nil, err
	}
	u, err := x.ResumeUpload(ctx, inner, id)
	if err != nil {
		return nil, innerErr(name, err)
	}
	return &upload{MultipartUpload: u, f: f, bucket: name}, nil
}

// Test 见 vfs.Tester：列一次存储桶，检查密钥与列存储桶的权限。
func (f *FS) Test(ctx context.Context) error {
	return f.load(ctx, true)
}

// ---------------- 回收站 ----------------
//
// 引擎默认把删除的条目移到存储根的 /.lemuni-trash，账号型存储的根目录只能是存储桶，所以由这里实现 vfs.Trasher：
// 条目移到所在存储桶自己的 /.lemuni-trash/<随机 ID><原路径>，引用为「桶名:<随机 ID>:<原路径>」。
// 桶内回收目录在列表里隐藏；恢复回原位置（已存在同名条目时返回 ErrExist），清空时删除整个 /.lemuni-trash/<ID>。

func newTrashID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func parseTrashRef(ref string) (bucket, id, orig string, err error) {
	parts := strings.SplitN(ref, ":", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || !strings.HasPrefix(parts[2], "/") {
		return "", "", "", vfs.Errorf("trash", "", vfs.ErrInvalidPath, "回收站记录不正确")
	}
	for _, r := range parts[1] {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return "", "", "", vfs.Errorf("trash", "", vfs.ErrInvalidPath, "回收站记录不正确")
		}
	}
	orig, cerr := vfs.CleanPath(parts[2])
	if cerr != nil || orig == "/" || vfs.IsInternal(orig) {
		return "", "", "", vfs.Errorf("trash", "", vfs.ErrInvalidPath, "回收站记录不正确")
	}
	return parts[0], parts[1], orig, nil
}

// Trash 见 vfs.Trasher。
func (f *FS) Trash(ctx context.Context, p string) (string, error) {
	name, inner := split(p)
	if name == "" || inner == "/" {
		return "", f.bucketOp("remove", p)
	}
	x, err := f.fs(ctx, "trash", p, name)
	if err != nil {
		return "", err
	}
	id := newTrashID()
	loc := vfs.TrashDir + "/" + id + inner
	if err := x.Mkdir(ctx, vfs.Dir(loc)); err != nil {
		return "", innerErr(name, err)
	}
	if _, err := x.Move(ctx, inner, loc, false); err != nil {
		_ = x.Remove(context.WithoutCancel(ctx), vfs.TrashDir+"/"+id)
		return "", innerErr(name, err)
	}
	return name + ":" + id + ":" + inner, nil
}

// Restore 见 vfs.Trasher：恢复到原位置。
func (f *FS) Restore(ctx context.Context, ref string) error {
	name, id, orig, err := parseTrashRef(ref)
	if err != nil {
		return err
	}
	x, err := f.fs(ctx, "restore", "/"+name, name)
	if err != nil {
		return err
	}
	if parent := vfs.Dir(orig); parent != "/" {
		if err := x.Mkdir(ctx, parent); err != nil {
			return innerErr(name, err)
		}
	}
	if _, err := x.Move(ctx, vfs.TrashDir+"/"+id+orig, orig, false); err != nil {
		return innerErr(name, err)
	}
	if err := x.Remove(ctx, vfs.TrashDir+"/"+id); err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return innerErr(name, err)
	}
	return nil
}

// Purge 见 vfs.Trasher：永久删除；条目已经不存在时视为成功。
func (f *FS) Purge(ctx context.Context, ref string) error {
	name, id, _, err := parseTrashRef(ref)
	if err != nil {
		return err
	}
	x, err := f.fs(ctx, "purge", "/"+name, name)
	if err != nil {
		if errors.Is(err, vfs.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := x.Remove(ctx, vfs.TrashDir+"/"+id); err != nil && !errors.Is(err, vfs.ErrNotExist) {
		return innerErr(name, err)
	}
	return nil
}

// NativeTrash 见 vfs.NativeTrashChecker：账号型存储的回收站是桶内 /.lemuni-trash，不是对象存储自带的。
func (f *FS) NativeTrash(context.Context, string) bool { return false }

// ---------------- 访问链接 ----------------
//
// 按路径所在的存储桶转给桶内 objfs.FS（docs/spec.md §8.5）。根目录（存储桶列表）不能生成；存储桶本身按桶判断权限，
// 不能生成单个地址（是目录）。桶内实现不支持访问链接时原样返回 ErrNotSupported。

func (f *FS) noRoot(p string) error {
	return vfs.Errorf("public_link", p, vfs.ErrInvalidArgument, "请选择存储桶里的文件")
}

// PublicLinkTarget 返回路径所在存储桶的单桶实现与桶内路径（引擎或测试需要直接操作桶内实现时用）。
// 根目录报 ErrInvalidArgument，存储桶不存在报 ErrNotExist，桶内的回收站目录报 ErrNotExist。
func (f *FS) PublicLinkTarget(ctx context.Context, p string) (*objfs.FS, string, error) {
	name, inner := split(p)
	if name == "" {
		return nil, "", f.noRoot(p)
	}
	if vfs.IsInternal(inner) {
		return nil, "", vfs.Errorf("public_link", p, vfs.ErrNotExist, "路径不存在")
	}
	x, err := f.fs(ctx, "public_link", p, name)
	if err != nil {
		return nil, "", err
	}
	return x, inner, nil
}

// PublicLinkInfo 见 vfs.PublicLinker。
func (f *FS) PublicLinkInfo(ctx context.Context, p string) (vfs.PublicLinkInfo, error) {
	x, inner, err := f.PublicLinkTarget(ctx, p)
	if err != nil {
		return vfs.PublicLinkInfo{}, err
	}
	name, _ := split(p)
	info, err := x.PublicLinkInfo(ctx, inner)
	return info, innerErr(name, err)
}

// PublicLink 见 vfs.PublicLinker。
func (f *FS) PublicLink(ctx context.Context, p string, opt vfs.PublicLinkOptions) (vfs.PublicLink, error) {
	x, inner, err := f.PublicLinkTarget(ctx, p)
	if err != nil {
		return vfs.PublicLink{}, err
	}
	name, _ := split(p)
	l, err := x.PublicLink(ctx, inner, opt)
	return l, innerErr(name, err)
}

// PublicLinkBatch 见 objfs.PublicLinkBatcher：dir 必须是某个存储桶或其中的目录，返回的函数只接受同一个存储桶里的文件。
func (f *FS) PublicLinkBatch(ctx context.Context, dir string, opt vfs.PublicLinkOptions) (vfs.PublicLinkFunc, error) {
	name, _ := split(dir)
	if name == "" {
		return nil, vfs.Errorf("public_link", dir, vfs.ErrInvalidArgument, "请选择存储桶或其中的文件夹")
	}
	x, inner, err := f.PublicLinkTarget(ctx, dir)
	if err != nil {
		return nil, err
	}
	gen, err := x.PublicLinkBatch(ctx, inner, opt)
	if err != nil {
		return nil, innerErr(name, err)
	}
	return func(ctx context.Context, p string) (vfs.PublicLink, error) {
		b, in := split(p)
		if b != name {
			return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrInvalidArgument, "不在存储桶「%s」里", name)
		}
		if in == "/" {
			return vfs.PublicLink{}, vfs.Errorf("public_link", p, vfs.ErrIsDir, "是目录")
		}
		l, err := gen(ctx, in)
		return l, innerErr(name, err)
	}, nil
}
