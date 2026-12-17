package objfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// memBackend 是内存里的最小对象存储（只实现访问链接测试用到的部分）。
type memBackend struct {
	mu    sync.Mutex
	objs  map[string][]byte
	heads int
}

func newMem(keys ...string) *memBackend {
	m := &memBackend{objs: map[string][]byte{}}
	for _, k := range keys {
		m.objs[k] = []byte("x")
	}
	return m
}

func (m *memBackend) Head(_ context.Context, key string) (Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.heads++
	d, ok := m.objs[key]
	if !ok {
		return Object{}, vfs.Errorf("head", "", vfs.ErrNotExist, "对象不存在")
	}
	return Object{Key: key, Size: int64(len(d))}, nil
}

func (m *memBackend) Get(_ context.Context, key string, off, n int64) (io.ReadCloser, GetInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.objs[key]
	if !ok {
		return nil, GetInfo{}, vfs.Errorf("get", "", vfs.ErrNotExist, "对象不存在")
	}
	return io.NopCloser(bytes.NewReader(d)), GetInfo{Length: int64(len(d)), Object: Object{Key: key, Size: int64(len(d))}}, nil
}

func (m *memBackend) Put(_ context.Context, key string, body *Body, _ PutOptions) (Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := io.ReadAll(body.Reader())
	if err != nil {
		return Object{}, err
	}
	m.objs[key] = data
	return Object{Key: key, Size: int64(len(data))}, nil
}

func (m *memBackend) List(_ context.Context, prefix string, recursive bool, startAfter string, max int) ([]ListItem, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keys []string
	for k := range m.objs {
		if strings.HasPrefix(k, prefix) && k > startAfter {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []ListItem
	seen := map[string]bool{}
	for _, k := range keys {
		if !recursive {
			if i := strings.IndexByte(k[len(prefix):], '/'); i >= 0 {
				cp := k[:len(prefix)+i+1]
				if !seen[cp] {
					seen[cp] = true
					out = append(out, ListItem{Object: Object{Key: cp}, Prefix: true})
				}
				continue
			}
		}
		out = append(out, ListItem{Object: Object{Key: k, Size: int64(len(m.objs[k]))}})
	}
	more := false
	if max > 0 && len(out) > max {
		out, more = out[:max], true
	}
	return out, more, nil
}

func (m *memBackend) Copy(context.Context, Object, string) error  { return vfs.ErrNotSupported }
func (m *memBackend) Delete(context.Context, string) error        { return nil }
func (m *memBackend) DeleteBatch(context.Context, []string) error { return nil }
func (m *memBackend) InitUpload(context.Context, string, PutOptions) (string, error) {
	return "", vfs.ErrNotSupported
}
func (m *memBackend) UploadPart(context.Context, string, string, int, *Body) (string, error) {
	return "", vfs.ErrNotSupported
}
func (m *memBackend) ListParts(context.Context, string, string) ([]Part, error) {
	return nil, vfs.ErrNotSupported
}
func (m *memBackend) CompleteUpload(context.Context, string, string, []Part) error {
	return vfs.ErrNotSupported
}
func (m *memBackend) AbortUpload(context.Context, string, string) error { return nil }
func (m *memBackend) Presign(context.Context, string, time.Duration, string) (string, error) {
	return "", vfs.ErrNotSupported
}

// linkBackend 在 memBackend 上加 PublicBackend：默认域名 + 一个不可签名的 CDN 域名。
type linkBackend struct {
	*memBackend
	maxExp     time.Duration
	manualSign bool
	public     *bool
	cached     []vfs.LinkDomain
	lastKey    string
	lastDisp   string
}

func newLinkBackend(keys ...string) *linkBackend {
	ds := make([]vfs.LinkDomain, 2, 8) // 故意留出容量：FS 追加手填域名时不能写进这里
	ds[0] = vfs.LinkDomain{Host: "b.example.com", Scheme: "https", Kind: vfs.LinkDomainDefault, Signable: true, Default: true}
	ds[1] = vfs.LinkDomain{Host: "cdn.example.com", Scheme: "https", Kind: vfs.LinkDomainCDN}
	return &linkBackend{memBackend: newMem(keys...), maxExp: 7 * 24 * time.Hour, cached: ds}
}

func (l *linkBackend) LinkDomains(context.Context) ([]vfs.LinkDomain, []string, []string, error) {
	return l.cached, []string{"提示"}, []string{"note"}, nil
}

func (l *linkBackend) ObjectPublic(_ context.Context, key string) (*bool, string, error) {
	l.mu.Lock()
	l.lastKey = key
	l.mu.Unlock()
	if l.public == nil {
		return nil, "", nil
	}
	return l.public, "object_acl", nil
}

func (l *linkBackend) ObjectURL(d vfs.LinkDomain, key string) string {
	return d.Scheme + "://" + d.Host + "/" + EscapeKey(key)
}

func (l *linkBackend) PresignURL(_ context.Context, d vfs.LinkDomain, key string, exp time.Duration, disp string) (string, error) {
	l.mu.Lock()
	l.lastDisp = disp
	l.mu.Unlock()
	q := url.Values{"exp": {exp.String()}}
	if disp != "" {
		q.Set("rscd", disp)
	}
	return d.Scheme + "://" + d.Host + "/" + EscapeKey(key) + "?" + q.Encode(), nil
}

func (l *linkBackend) MaxPublicExpiry() time.Duration { return l.maxExp }
func (l *linkBackend) ManualSignable() bool           { return l.manualSign }

func TestPublicLinkNotSupported(t *testing.T) {
	f := New(newMem("a"), Options{Label: "测试"})
	if _, err := f.PublicLinkInfo(context.Background(), "/a"); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("应不支持：%v", err)
	}
	if _, err := f.PublicLink(context.Background(), "/a", vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("应不支持：%v", err)
	}
	if _, err := f.PublicLinkBatch(context.Background(), "/", vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("应不支持：%v", err)
	}
}

func TestPublicLinkInfoDomains(t *testing.T) {
	ctx := context.Background()
	b := newLinkBackend("p/dir/a b.txt", "p/top.txt")
	pub := true
	b.public = &pub
	f := New(b, Options{Prefix: "p"})
	manual, err := ParseLinkDomains("https://files.example.com\nhttp://CDN.example.com, plain.example.com:8080")
	if err != nil {
		t.Fatal(err)
	}
	f.SetLinkDomains(manual)

	info, err := f.PublicLinkInfo(ctx, "/dir/a b.txt")
	if err != nil {
		t.Fatal(err)
	}
	if info.Public == nil || !*info.Public || info.PublicSource != "object_acl" || b.lastKey != "p/dir/a b.txt" {
		t.Fatalf("权限 %+v key=%q", info, b.lastKey)
	}
	if info.MaxExpires != 7*24*time.Hour || len(info.Warnings) != 1 || len(info.WarningsEN) != 1 {
		t.Fatalf("上限或提示不对：%+v", info)
	}
	var hosts []string
	for _, d := range info.Domains {
		hosts = append(hosts, d.Host)
	}
	// 手填的 cdn.example.com 与查到的重复，以查到的为准（不可签名、kind=cdn）
	if strings.Join(hosts, ",") != "b.example.com,cdn.example.com,files.example.com,plain.example.com:8080" {
		t.Fatalf("域名 %v", hosts)
	}
	if info.Domains[1].Kind != vfs.LinkDomainCDN {
		t.Fatalf("重复域名应以查到的为准：%+v", info.Domains[1])
	}
	m := info.Domains[2]
	if m.Kind != vfs.LinkDomainManual || m.Signable || m.Note == "" || m.NoteEN == "" || m.Default {
		t.Fatalf("手填域名（后端签名绑定主机）%+v", m)
	}
	if len(b.cached) != 2 || cap(b.cached) != 8 || b.cached[:3][2].Host != "" {
		t.Fatal("追加手填域名改到了后端缓存的切片")
	}

	// 目录与根目录按桶判断
	if _, err := f.PublicLinkInfo(ctx, "/dir"); err != nil || b.lastKey != "" {
		t.Fatalf("目录：%v key=%q", err, b.lastKey)
	}
	if _, err := f.PublicLinkInfo(ctx, "/"); err != nil || b.lastKey != "" {
		t.Fatalf("根：%v key=%q", err, b.lastKey)
	}
	if _, err := f.PublicLinkInfo(ctx, "/none.txt"); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("不存在：%v", err)
	}

	// 签名不绑定主机的后端：手填域名可签名、没有说明
	b.manualSign = true
	info, _ = f.PublicLinkInfo(ctx, "/top.txt")
	if d := info.Domains[2]; !d.Signable || d.Note != "" {
		t.Fatalf("手填域名应可签名：%+v", d)
	}
	b.public = nil
	info, _ = f.PublicLinkInfo(ctx, "/top.txt")
	if info.Public != nil || info.PublicSource != "" {
		t.Fatalf("判断不了权限时应为 nil：%+v", info)
	}
}

type notedBackend struct{ *linkBackend }

func (notedBackend) ManualDomainNote() (string, string) { return "自定义说明", "custom note" }

func TestPublicLinkManualNote(t *testing.T) {
	f := New(notedBackend{newLinkBackend("a")}, Options{})
	f.SetLinkDomains([]vfs.LinkDomain{{Host: "x.example.com", Scheme: "https", Kind: vfs.LinkDomainManual}})
	info, err := f.PublicLinkInfo(context.Background(), "/a")
	if err != nil {
		t.Fatal(err)
	}
	if d := info.Domains[2]; d.Note != "自定义说明" || d.NoteEN != "custom note" {
		t.Fatalf("%+v", d)
	}
}

func TestPublicLink(t *testing.T) {
	ctx := context.Background()
	b := newLinkBackend("p/dir/报告 #1.txt", "p/dir/sub/x")
	f := New(b, Options{Prefix: "p"})
	f.SetLinkDomains([]vfs.LinkDomain{{Host: "files.example.com", Scheme: "http", Kind: vfs.LinkDomainManual}})

	// 默认域名、不带签名、键按段编码
	l, err := f.PublicLink(ctx, "/dir/报告 #1.txt", vfs.PublicLinkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if l.URL != "https://b.example.com/p/dir/%E6%8A%A5%E5%91%8A%20%231.txt" || l.Domain != "b.example.com" || l.Signed || !l.Expires.IsZero() {
		t.Fatalf("%+v", l)
	}
	// 指定域名（大小写不敏感）
	l, err = f.PublicLink(ctx, "/dir/报告 #1.txt", vfs.PublicLinkOptions{Domain: "FILES.example.com"})
	if err != nil || !strings.HasPrefix(l.URL, "http://files.example.com/p/dir/") || l.Domain != "files.example.com" {
		t.Fatalf("%+v %v", l, err)
	}
	// 不属于这个桶的域名
	if _, err := f.PublicLink(ctx, "/dir/报告 #1.txt", vfs.PublicLinkOptions{Domain: "evil.example.com"}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("应拒绝：%v", err)
	}
	// 不可签名的域名（CDN、S3 的手填域名）
	for _, h := range []string{"cdn.example.com", "files.example.com"} {
		if _, err := f.PublicLink(ctx, "/dir/报告 #1.txt", vfs.PublicLinkOptions{Domain: h, Signed: true, Expires: time.Hour}); !errors.Is(err, vfs.ErrInvalidArgument) {
			t.Fatalf("%s 应不能签名：%v", h, err)
		}
	}
	// 有效期：没填、超上限
	if _, err := f.PublicLink(ctx, "/dir/报告 #1.txt", vfs.PublicLinkOptions{Signed: true}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("没填有效期：%v", err)
	}
	_, err = f.PublicLink(ctx, "/dir/报告 #1.txt", vfs.PublicLinkOptions{Signed: true, Expires: 8 * 24 * time.Hour})
	if !errors.Is(err, vfs.ErrInvalidArgument) || !strings.Contains(err.Error(), "7 天") {
		t.Fatalf("超上限：%v", err)
	}
	// 带签名 + 附件
	before := time.Now()
	l, err = f.PublicLink(ctx, "/dir/报告 #1.txt", vfs.PublicLinkOptions{Signed: true, Expires: 40 * time.Minute, Download: true})
	if err != nil {
		t.Fatal(err)
	}
	if !l.Signed || l.Expires.Before(before.Add(40*time.Minute)) || l.Expires.After(time.Now().Add(40*time.Minute)) {
		t.Fatalf("%+v", l)
	}
	if b.lastDisp != ContentDisposition("报告 #1.txt") {
		t.Fatalf("附件名 %q", b.lastDisp)
	}
	if _, err = f.PublicLink(ctx, "/dir/报告 #1.txt", vfs.PublicLinkOptions{Signed: true, Expires: time.Hour, Download: true, Filename: "a.txt"}); err != nil || b.lastDisp != ContentDisposition("a.txt") {
		t.Fatalf("自定义附件名 %q %v", b.lastDisp, err)
	}
	// 不限有效期的后端
	b.maxExp = 0
	if _, err := f.PublicLink(ctx, "/dir/报告 #1.txt", vfs.PublicLinkOptions{Signed: true, Expires: 365 * 24 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	// 目录、根目录、不存在
	for _, p := range []string{"/dir", "/dir/sub", "/"} {
		if _, err := f.PublicLink(ctx, p, vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrIsDir) {
			t.Fatalf("%s 应是目录：%v", p, err)
		}
	}
	if _, err := f.PublicLink(ctx, "/none", vfs.PublicLinkOptions{}); !errors.Is(err, vfs.ErrNotExist) {
		t.Fatalf("不存在：%v", err)
	}
}

func TestPublicLinkDefaultDomainChoice(t *testing.T) {
	b := newLinkBackend("a")
	// 默认域名不在第一个时也按 Default 选
	b.cached = []vfs.LinkDomain{
		{Host: "acc.example.com", Scheme: "https", Kind: vfs.LinkDomainAccelerate, Signable: true},
		{Host: "b.example.com", Scheme: "https", Kind: vfs.LinkDomainDefault, Signable: true, Default: true},
	}
	f := New(b, Options{})
	l, err := f.PublicLink(context.Background(), "/a", vfs.PublicLinkOptions{})
	if err != nil || l.Domain != "b.example.com" {
		t.Fatalf("%+v %v", l, err)
	}
	// 都没标 Default 时用第一个
	b.cached = []vfs.LinkDomain{{Host: "acc.example.com", Scheme: "https", Signable: true}, {Host: "b.example.com", Scheme: "https"}}
	l, err = f.PublicLink(context.Background(), "/a", vfs.PublicLinkOptions{})
	if err != nil || l.Domain != "acc.example.com" {
		t.Fatalf("%+v %v", l, err)
	}
}

func TestPublicLinkBatch(t *testing.T) {
	ctx := context.Background()
	b := newLinkBackend("p/d/1.txt", "p/d/2.txt")
	f := New(b, Options{Prefix: "p"})
	// 选项不对时一开始就报错
	if _, err := f.PublicLinkBatch(ctx, "/d", vfs.PublicLinkOptions{Signed: true, Domain: "cdn.example.com", Expires: time.Hour}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("%v", err)
	}
	if _, err := f.PublicLinkBatch(ctx, "/d", vfs.PublicLinkOptions{Signed: true, Expires: 30 * 24 * time.Hour}); !errors.Is(err, vfs.ErrInvalidArgument) {
		t.Fatalf("%v", err)
	}
	gen, err := f.PublicLinkBatch(ctx, "/d", vfs.PublicLinkOptions{Signed: true, Expires: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	heads := b.heads
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := gen(ctx, "/d/1.txt")
			if err != nil || !l.Signed || !strings.HasPrefix(l.URL, "https://b.example.com/p/d/1.txt?") {
				t.Errorf("%+v %v", l, err)
			}
		}()
	}
	wg.Wait()
	if b.heads != heads {
		t.Fatal("批量导出不应逐个 HEAD")
	}
	if _, err := gen(ctx, "/"); !errors.Is(err, vfs.ErrIsDir) {
		t.Fatalf("%v", err)
	}
}

func TestEscapeKey(t *testing.T) {
	for in, want := range map[string]string{
		"a/b c/d.txt":   "a/b%20c/d.txt",
		"报告/#1?.txt":    "%E6%8A%A5%E5%91%8A/%231%3F.txt",
		"a+b/100%":      "a+b/100%25",
		"dir//x":        "dir//x",
		"semi;colon=eq": "semi%3Bcolon=eq",
	} {
		if got := EscapeKey(in); got != want {
			t.Errorf("%q => %q，应为 %q", in, got, want)
		}
	}
}

func TestParseLinkDomains(t *testing.T) {
	ds, err := ParseLinkDomains(" a.example.com/\nHTTP://B.example.com:8080,a.example.com\r\n")
	if err != nil || len(ds) != 2 || ds[0].Scheme != "https" || ds[1].Host != "b.example.com:8080" || ds[1].Scheme != "http" || ds[1].Kind != vfs.LinkDomainManual {
		t.Fatalf("%+v %v", ds, err)
	}
	for _, bad := range []string{"a.example.com/path", "ftp://a.example.com", "u@a.example.com", "a.example.com?x=1", "https://"} {
		if _, err := ParseLinkDomains(bad); !errors.Is(err, vfs.ErrInvalidConfig) {
			t.Errorf("%q 应报错：%v", bad, err)
		}
	}
}
