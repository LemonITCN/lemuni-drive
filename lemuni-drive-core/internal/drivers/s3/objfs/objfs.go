package objfs

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Options 是 FS 的参数（由各驱动按后端限制填写）。
type Options struct {
	// Label 是给人看的后端名（「S3」「阿里云 OSS」「腾讯云 COS」），用于错误说明。
	Label string
	// Prefix 是存储根在桶里的前缀（不以 / 开头、不以 / 结尾；空表示桶根）。
	Prefix string
	// PartSize 是分片大小（默认 16 MiB）。大小已知且不超过它的文件用一次 PUT。
	PartSize int64
	// MinPartSize 是后端允许的最小分片（S3 5 MiB、OSS 100 KiB）。
	MinPartSize int64
	// MaxParts 是分片数上限（默认 10000）。
	MaxParts int
	// MaxObjectSize 是单个对象的上限（0 表示不限制）。
	MaxObjectSize int64
	// MaxLinkExpiry 是预签名地址的最长有效期（默认 7 天）。
	MaxLinkExpiry time.Duration
	// Concurrency 是目录复制 / 移动时的并发数（默认 8）。
	Concurrency int
}

// FS 实现 vfs.Storage 以及 Mover、Copier、Linker、Hasher、MultipartPutter、Tester。
type FS struct {
	b      Backend
	o      Options
	prefix string           // 空，或以 / 结尾
	manual []vfs.LinkDomain // 手填的访问域名（publiclink.go）
}

var (
	_ vfs.Storage         = (*FS)(nil)
	_ vfs.Mover           = (*FS)(nil)
	_ vfs.Copier          = (*FS)(nil)
	_ vfs.Linker          = (*FS)(nil)
	_ vfs.Hasher          = (*FS)(nil)
	_ vfs.MultipartPutter = (*FS)(nil)
	_ vfs.PartUploader    = (*upload)(nil)
	_ vfs.Tester          = (*FS)(nil)
	_ vfs.PublicLinker    = (*FS)(nil)
)

// DefaultLinkExpiry 是预签名地址的默认有效期。
const DefaultLinkExpiry = 15 * time.Minute

// New 创建 FS。
func New(b Backend, o Options) *FS {
	if o.PartSize <= 0 {
		o.PartSize = 16 << 20
	}
	if o.MinPartSize <= 0 {
		o.MinPartSize = 5 << 20
	}
	if o.PartSize < o.MinPartSize {
		o.PartSize = o.MinPartSize
	}
	if o.MaxParts <= 0 {
		o.MaxParts = 10000
	}
	if o.MaxLinkExpiry <= 0 {
		o.MaxLinkExpiry = 7 * 24 * time.Hour
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 8
	}
	if o.Label == "" {
		o.Label = "对象存储"
	}
	f := &FS{b: b, o: o}
	if p := strings.Trim(o.Prefix, "/"); p != "" {
		f.prefix = p + "/"
	}
	return f
}

// Backend 返回底层后端（测试用）。
func (f *FS) Backend() Backend { return f.b }

// CleanPrefix 规范化用户填写的桶内前缀：去掉首尾 /，按 vfs 路径规则校验每一段。空表示桶根。
func CleanPrefix(s string) (string, error) {
	s = strings.Trim(strings.TrimSpace(s), "/")
	if s == "" {
		return "", nil
	}
	p, err := vfs.CleanPath("/" + s)
	if err != nil {
		return "", vfs.Errorf("config", "", vfs.ErrInvalidConfig, "桶内前缀「%s」不正确：路径段不能为空、. 或 ..，不能含反斜杠与控制字符", s)
	}
	return strings.TrimPrefix(p, "/"), nil
}

// fileKey 是文件路径对应的对象键。
func (f *FS) fileKey(p string) string { return f.prefix + strings.TrimPrefix(p, "/") }

// dirKey 是目录路径对应的前缀（以 / 结尾；根目录是存储前缀本身，可能为空）。
func (f *FS) dirKey(p string) string {
	if p == "/" {
		return f.prefix
	}
	return f.fileKey(p) + "/"
}

// ---------------- 错误 ----------------

// fsErr 把后端错误套上操作与路径。上下文取消原样保留（errors.Is(err, context.Canceled) 成立）。
func (f *FS) fsErr(op, p string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		kind := error(nil)
		if errors.Is(err, context.DeadlineExceeded) {
			kind = vfs.ErrUnavailable
		}
		return &vfs.Error{Op: op, Path: p, Kind: kind, Message: "操作已取消或超时", Err: err}
	}
	var ve *vfs.Error
	if errors.As(err, &ve) {
		return &vfs.Error{Op: op, Path: p, Kind: ve.Kind, Message: ve.Message, Err: ve.Err, Retry: ve.Retry}
	}
	if k := vfs.KindOf(err); k != nil {
		return &vfs.Error{Op: op, Path: p, Kind: k, Err: err}
	}
	return &vfs.Error{Op: op, Path: p, Kind: vfs.ErrUnavailable, Message: "访问" + f.o.Label + "失败", Err: err}
}

func notExist(err error) bool { return errors.Is(err, vfs.ErrNotExist) }

// ---------------- 条目 ----------------

func (f *FS) fileEntry(p string, o Object) vfs.Entry {
	e := vfs.Entry{Path: p, Name: vfs.Base(p), Size: o.Size, ModTime: o.ModTime}
	if o.MD5 != "" || o.CRC64 != "" {
		e.Hashes = map[string]string{}
		if o.MD5 != "" {
			e.Hashes[vfs.HashMD5] = o.MD5
		}
		if o.CRC64 != "" {
			e.Hashes[vfs.HashCRC64] = o.CRC64
		}
	}
	if o.ContentType != "" && o.ContentType != "application/octet-stream" {
		e.MIME = o.ContentType
	} else if t := mime.TypeByExtension(extOf(p)); t != "" {
		e.MIME = t
	}
	if o.StorageClass != "" {
		e.Extra = map[string]any{"storage_class": o.StorageClass}
	}
	if e.Size < 0 {
		e.Size = -1
	}
	return e
}

func dirEntry(p string, mt time.Time) vfs.Entry {
	return vfs.Entry{Path: p, Name: vfs.Base(p), IsDir: true, ModTime: mt}
}

func extOf(p string) string {
	b := vfs.Base(p)
	if i := strings.LastIndexByte(b, '.'); i > 0 {
		return b[i:]
	}
	return ""
}

// ---------------- Stat ----------------

// Stat 见 vfs.Storage。
func (f *FS) Stat(ctx context.Context, p string) (vfs.Entry, error) {
	if p == "/" {
		return dirEntry("/", time.Time{}), nil
	}
	o, err := f.b.Head(ctx, f.fileKey(p))
	if err == nil {
		return f.fileEntry(p, o), nil
	}
	if !notExist(err) {
		return vfs.Entry{}, f.fsErr("stat", p, err)
	}
	ok, mt, err := f.dirExists(ctx, p)
	if err != nil {
		return vfs.Entry{}, f.fsErr("stat", p, err)
	}
	if !ok {
		return vfs.Entry{}, vfs.Errorf("stat", p, vfs.ErrNotExist, "文件或目录不存在")
	}
	return dirEntry(p, mt), nil
}

// dirExists 判断目录（占位对象或隐含目录）是否存在；有占位对象时返回它的修改时间。
func (f *FS) dirExists(ctx context.Context, p string) (bool, time.Time, error) {
	if p == "/" {
		return true, time.Time{}, nil
	}
	dk := f.dirKey(p)
	items, _, err := f.b.List(ctx, dk, true, "", 1)
	if err != nil {
		return false, time.Time{}, err
	}
	if len(items) == 0 {
		return false, time.Time{}, nil
	}
	if items[0].Key == dk {
		return true, items[0].ModTime, nil
	}
	return true, time.Time{}, nil
}

// ---------------- List ----------------

const maxListLimit = 1000

// List 见 vfs.Storage。游标是下一页的起点（相对桶内前缀的键，base64url 编码）。
func (f *FS) List(ctx context.Context, dir string, opt vfs.ListOptions) (vfs.ListPage, error) {
	dk := f.dirKey(dir)
	limit := opt.Limit
	if limit <= 0 || limit > maxListLimit {
		limit = maxListLimit
	}
	startAfter := ""
	if opt.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(opt.Cursor)
		if err != nil || !strings.HasPrefix(f.prefix+string(raw), dk) {
			return vfs.ListPage{}, vfs.Errorf("list", dir, vfs.ErrInvalidPath, "分页游标无效")
		}
		startAfter = f.prefix + string(raw)
	}
	var page vfs.ListPage
	markerSeen := false
	lastKey, lastDir := "", false
	for {
		items, more, err := f.b.List(ctx, dk, false, startAfter, limit)
		if err != nil {
			return vfs.ListPage{}, f.fsErr("list", dir, err)
		}
		for _, it := range items {
			startAfter = it.Key
			if it.Prefix {
				// 下一页从这个前缀下的全部键之后开始，避免服务端再次返回同一个公共前缀。
				startAfter = it.Key + string(utf8.MaxRune)
			}
			if it.Key == dk {
				markerSeen = true
				continue
			}
			if it.Key == lastKey || it.Key == lastKey+"/" && lastDir {
				continue // 同一个目录既是占位对象又是公共前缀（个别实现会这样返回）
			}
			lastKey, lastDir = strings.TrimSuffix(it.Key, "/"), it.Prefix || strings.HasSuffix(it.Key, "/")
			if !strings.HasPrefix(it.Key, dk) {
				continue
			}
			rel := it.Key[len(dk):]
			isDir := it.Prefix || strings.HasSuffix(rel, "/")
			name := strings.TrimSuffix(rel, "/")
			if name == "" || strings.Contains(name, "/") || vfs.ValidName(name) != nil {
				continue // 不是本程序能表示的名字（空段、.、..、反斜杠等），跳过
			}
			p := vfs.Join(dir, name)
			if isDir {
				page.Entries = append(page.Entries, dirEntry(p, time.Time{}))
			} else {
				page.Entries = append(page.Entries, f.fileEntry(p, it.Object))
			}
		}
		if !more {
			break
		}
		if len(page.Entries) > 0 || len(items) == 0 {
			page.Next = base64.RawURLEncoding.EncodeToString([]byte(strings.TrimPrefix(startAfter, f.prefix)))
			break
		}
		// 这一页全是被跳过的项（如只有占位对象）：继续取下一页，避免返回空页。
	}
	if opt.Cursor == "" && len(page.Entries) == 0 && page.Next == "" && !markerSeen && dir != "/" {
		// 空结果：区分「空目录」「不存在」「是文件」。
		if _, err := f.b.Head(ctx, f.fileKey(dir)); err == nil {
			return vfs.ListPage{}, vfs.Errorf("list", dir, vfs.ErrNotDir, "不是目录")
		} else if !notExist(err) {
			return vfs.ListPage{}, f.fsErr("list", dir, err)
		}
		return vfs.ListPage{}, vfs.Errorf("list", dir, vfs.ErrNotExist, "目录不存在")
	}
	if page.Entries == nil {
		page.Entries = []vfs.Entry{}
	}
	return page, nil
}

// ---------------- Open ----------------

// Open 见 vfs.Storage。
func (f *FS) Open(ctx context.Context, p string, opt vfs.ReadOptions) (io.ReadCloser, error) {
	if p == "/" {
		return nil, vfs.Errorf("open", p, vfs.ErrIsDir, "是目录")
	}
	if opt.Offset < 0 {
		return nil, vfs.Errorf("open", p, vfs.ErrInvalidPath, "读取起点不能为负数")
	}
	key := f.fileKey(p)
	if opt.Length == 0 {
		if _, err := f.b.Head(ctx, key); err != nil {
			return nil, f.openMissing(ctx, p, err)
		}
		return io.NopCloser(strings.NewReader("")), nil
	}
	rc, info, err := f.b.Get(ctx, key, opt.Offset, opt.Length)
	if errors.Is(err, ErrRangeNotSatisfiable) {
		// 起点在文件末尾或之后（含空文件）：确认文件存在后返回空内容。
		o, herr := f.b.Head(ctx, key)
		if herr != nil {
			return nil, f.openMissing(ctx, p, herr)
		}
		if o.Size >= 0 && opt.Offset >= o.Size {
			return io.NopCloser(strings.NewReader("")), nil
		}
		return nil, f.fsErr("open", p, err)
	}
	if err != nil {
		return nil, f.openMissing(ctx, p, err)
	}
	ranged := opt.Offset > 0 || opt.Length >= 0
	if ranged && !info.Ranged {
		// 服务端忽略了 Range、返回了整个对象：跳过前面的字节并截断。
		if opt.Offset > 0 {
			if _, err := io.CopyN(io.Discard, rc, opt.Offset); err != nil {
				rc.Close()
				if errors.Is(err, io.EOF) {
					return io.NopCloser(strings.NewReader("")), nil
				}
				return nil, f.fsErr("open", p, err)
			}
		}
		var r io.Reader = rc
		want := int64(-1)
		if info.Length >= 0 {
			want = max(info.Length-opt.Offset, 0)
		}
		if opt.Length >= 0 {
			r = io.LimitReader(rc, opt.Length)
			if want >= 0 && opt.Length < want {
				want = opt.Length
			}
		}
		return &checkedReader{rc: rc, r: r, want: want, op: "open", p: p}, nil
	}
	want := info.Length
	if want >= 0 && opt.Length >= 0 && want > opt.Length {
		// 服务端多给了（不应发生）：只交出请求的部分。
		return &checkedReader{rc: rc, r: io.LimitReader(rc, opt.Length), want: opt.Length, op: "open", p: p}, nil
	}
	return &checkedReader{rc: rc, r: rc, want: want, op: "open", p: p}, nil
}

// openMissing 处理读取时对象不存在：是目录返回 ErrIsDir。
func (f *FS) openMissing(ctx context.Context, p string, err error) error {
	if !notExist(err) {
		return f.fsErr("open", p, err)
	}
	if ok, _, derr := f.dirExists(ctx, p); derr == nil && ok {
		return vfs.Errorf("open", p, vfs.ErrIsDir, "是目录")
	}
	return vfs.Errorf("open", p, vfs.ErrNotExist, "文件不存在")
}

// checkedReader 在读到 EOF 时核对字节数，短了报错，避免把截断的数据当成完整内容。
type checkedReader struct {
	rc   io.ReadCloser
	r    io.Reader
	want int64 // < 0 表示不核对
	got  int64
	op   string
	p    string
}

func (c *checkedReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.got += int64(n)
	if err == io.EOF && c.want >= 0 && c.got != c.want {
		return n, vfs.Errorf(c.op, c.p, vfs.ErrUnavailable, "读取中断：应读 %d 字节，实际 %d 字节", c.want, c.got)
	}
	if err != nil && err != io.EOF {
		var ve *vfs.Error
		if !errors.As(err, &ve) {
			return n, &vfs.Error{Op: c.op, Path: c.p, Kind: vfs.ErrUnavailable, Message: "读取中断", Err: err}
		}
	}
	return n, err
}

func (c *checkedReader) Close() error { return c.rc.Close() }

// ---------------- Mkdir ----------------

// Mkdir 见 vfs.Storage：给目录本身与每一级父目录写占位对象（已存在的占位对象重写一次是无害的）。
func (f *FS) Mkdir(ctx context.Context, p string) error {
	if p == "/" {
		return nil
	}
	st, err := f.Stat(ctx, p)
	if err == nil {
		if st.IsDir {
			return nil
		}
		return vfs.Errorf("mkdir", p, vfs.ErrExist, "同名文件已存在")
	}
	if !notExist(err) {
		return err
	}
	var chain []string
	for d := p; d != "/"; d = vfs.Dir(d) {
		chain = append(chain, d)
	}
	// 父路径上有同名文件时不能建目录。
	for _, d := range chain[1:] {
		if _, err := f.b.Head(ctx, f.fileKey(d)); err == nil {
			return vfs.Errorf("mkdir", p, vfs.ErrNotDir, "父路径「%s」是文件", d)
		} else if !notExist(err) {
			return f.fsErr("mkdir", p, err)
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		if _, err := f.b.Put(ctx, f.dirKey(chain[i]), BytesBody(nil, nil), PutOptions{ContentType: "application/x-directory"}); err != nil {
			return f.fsErr("mkdir", p, err)
		}
	}
	return nil
}

// keepParent 在删除 / 移走一个条目后，若父目录因此变空（且没有占位对象），补写占位对象，让父目录继续存在。
// 尽力而为：失败不影响主操作。
func (f *FS) keepParent(ctx context.Context, p string) {
	parent := vfs.Dir(p)
	if parent == "/" {
		return
	}
	dk := f.dirKey(parent)
	items, _, err := f.b.List(ctx, dk, true, "", 1)
	if err != nil || len(items) > 0 {
		return
	}
	_, _ = f.b.Put(ctx, dk, BytesBody(nil, nil), PutOptions{ContentType: "application/x-directory"})
}

// ---------------- Remove ----------------

// Remove 见 vfs.Storage。目录递归删除（含占位对象），按 1000 个一批批量删除。
func (f *FS) Remove(ctx context.Context, p string) error {
	if p == "/" {
		return vfs.Errorf("remove", p, vfs.ErrPermission, "不能删除存储根目录")
	}
	_, err := f.b.Head(ctx, f.fileKey(p))
	if err == nil {
		if err := f.b.Delete(ctx, f.fileKey(p)); err != nil {
			return f.fsErr("remove", p, err)
		}
		f.keepParent(ctx, p)
		return nil
	}
	if !notExist(err) {
		return f.fsErr("remove", p, err)
	}
	n, err := f.deletePrefix(ctx, f.dirKey(p))
	if err != nil {
		return f.fsErr("remove", p, err)
	}
	if n == 0 {
		return vfs.Errorf("remove", p, vfs.ErrNotExist, "文件或目录不存在")
	}
	f.keepParent(ctx, p)
	return nil
}

// deletePrefix 删除以 prefix 开头的全部对象，返回删除的个数。每轮从头列一页再删，不依赖翻页标记。
func (f *FS) deletePrefix(ctx context.Context, prefix string) (int, error) {
	if prefix == "" {
		return 0, vfs.Errorf("remove", "/", vfs.ErrPermission, "不能清空整个存储桶")
	}
	total := 0
	lastFirst := ""
	for round := 0; ; round++ {
		items, _, err := f.b.List(ctx, prefix, true, "", maxListLimit)
		if err != nil {
			return total, err
		}
		if len(items) == 0 {
			return total, nil
		}
		keys := make([]string, 0, len(items))
		for _, it := range items {
			keys = append(keys, it.Key)
		}
		if keys[0] == lastFirst {
			// 批量删除后同一个键还在（键里有 XML 不能表示的字符等）：逐个删除。
			for _, k := range keys {
				if err := f.b.Delete(ctx, k); err != nil {
					return total, err
				}
			}
			items2, _, err := f.b.List(ctx, prefix, true, "", 1)
			if err != nil {
				return total, err
			}
			if len(items2) > 0 && items2[0].Key == lastFirst {
				return total, vfs.Errorf("remove", "", vfs.ErrUnavailable, "对象「%s」删除后仍然存在", strings.TrimPrefix(lastFirst, f.prefix))
			}
		} else if err := f.b.DeleteBatch(ctx, keys); err != nil {
			return total, err
		}
		lastFirst = keys[0]
		total += len(keys)
	}
}

// ---------------- Link / Hash / Test ----------------

// Link 见 vfs.Linker：预签名 GET 地址，默认 15 分钟。
func (f *FS) Link(ctx context.Context, p string, opt vfs.LinkOptions) (vfs.Link, error) {
	if p == "/" {
		return vfs.Link{}, vfs.Errorf("link", p, vfs.ErrIsDir, "是目录")
	}
	key := f.fileKey(p)
	if _, err := f.b.Head(ctx, key); err != nil {
		if !notExist(err) {
			return vfs.Link{}, f.fsErr("link", p, err)
		}
		if ok, _, derr := f.dirExists(ctx, p); derr == nil && ok {
			return vfs.Link{}, vfs.Errorf("link", p, vfs.ErrIsDir, "是目录")
		}
		return vfs.Link{}, vfs.Errorf("link", p, vfs.ErrNotExist, "文件不存在")
	}
	exp := opt.Expires
	if exp <= 0 {
		exp = DefaultLinkExpiry
	}
	if exp > f.o.MaxLinkExpiry {
		exp = f.o.MaxLinkExpiry
	}
	if exp < time.Second {
		exp = time.Second
	}
	disp := ""
	if opt.Download {
		name := opt.Filename
		if name == "" {
			name = vfs.Base(p)
		}
		disp = ContentDisposition(name)
	}
	u, err := f.b.Presign(ctx, key, exp, disp)
	if err != nil {
		return vfs.Link{}, f.fsErr("link", p, err)
	}
	return vfs.Link{URL: u, Expires: time.Now().Add(exp)}, nil
}

// ContentDisposition 生成附件下载头（RFC 6266 / RFC 5987，文件名 UTF-8 编码，ASCII 回退名去掉引号与控制字符）。
func ContentDisposition(name string) string {
	var ascii strings.Builder
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			ascii.WriteByte('_')
		} else {
			ascii.WriteRune(r)
		}
	}
	return `attachment; filename="` + ascii.String() + `"; filename*=UTF-8''` + strings.ReplaceAll(url.QueryEscape(name), "+", "%20")
}

// Hash 见 vfs.Hasher：只给后端确认过的 MD5（单次上传的 ETag）与 CRC64。
func (f *FS) Hash(ctx context.Context, p string, algo string) (string, error) {
	if algo != vfs.HashMD5 && algo != vfs.HashCRC64 {
		return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "不支持 %s", algo)
	}
	o, err := f.b.Head(ctx, f.fileKey(p))
	if err != nil {
		if notExist(err) {
			if ok, _, derr := f.dirExists(ctx, p); derr == nil && ok {
				return "", vfs.Errorf("hash", p, vfs.ErrIsDir, "是目录")
			}
		}
		return "", f.fsErr("hash", p, err)
	}
	v := o.MD5
	if algo == vfs.HashCRC64 {
		v = o.CRC64
	}
	if v == "" {
		return "", vfs.Errorf("hash", p, vfs.ErrNotSupported, "%s 没有给出该文件的 %s（分片上传或加密的对象）", f.o.Label, algo)
	}
	return v, nil
}

// Test 见 vfs.Tester：列一次根目录，检查地址、存储桶与密钥。
func (f *FS) Test(ctx context.Context) error {
	if _, _, err := f.b.List(ctx, f.prefix, false, "", 1); err != nil {
		return f.fsErr("test", "/", err)
	}
	return nil
}

// Close 见 vfs.Storage。
func (f *FS) Close() error { return nil }
