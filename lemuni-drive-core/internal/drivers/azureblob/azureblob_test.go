package azureblob

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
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

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/vfstest"
)

func init() {
	retryBaseDelay = time.Millisecond
	retryMaxDelay = 5 * time.Millisecond
}

// fake 是测试用的最小 Azure Blob 服务（改造自 Lemi 的 fakeAzure）：Put Blob、Put Block、Put Block List、
// Get Block List、Get / HEAD / DELETE Blob（区间）、List Blobs（前缀、分隔符、不透明分页标记）、Copy Blob。
// 每个请求都用测试里独立写的一份 Shared Key 规则重算签名并校验（或校验 SAS 令牌 / 服务 SAS 直链）。
type fake struct {
	t         *testing.T
	account   string
	key       []byte
	base      string // 端点里的路径前缀（模拟 Azurite 的 /<账户>）
	container string
	sas       string // 非空时只接受带这个 sig 的请求

	mu          sync.Mutex
	blobs       map[string][]byte
	meta        map[string]http.Header
	mtimes      map[string]time.Time
	uncommitted map[string]map[string][]byte
	badSigs     int
	blockLists  int
	copies      int
	pendingCopy bool // 下一次复制先返回 pending
	// publicAccess 是容器的公共访问级别（Get Container Properties 的 x-ms-blob-public-access）；propsDenied 时返回 403。
	publicAccess string
	propsDenied  bool
	failBlocks   int
	srv          *httptest.Server
}

func newFake(t *testing.T, base string) *fake {
	f := &fake{t: t, account: "lemunitest", key: []byte("azure-test-key-not-a-real-secret"), base: base, container: "data",
		blobs: map[string][]byte{}, meta: map[string]http.Header{}, mtimes: map[string]time.Time{}, uncommitted: map[string]map[string][]byte{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) config() vfs.Config {
	return vfs.Config{"account": f.account, "account_key": base64.StdEncoding.EncodeToString(f.key), "container": f.container,
		"endpoint": f.srv.URL + f.base}
}

func (f *fake) fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("x-ms-error-code", code)
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, "\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"utf-8\"?><Error><Code>%s</Code><Message>%s\nRequestId:1\nTime:2026-12-04</Message></Error>", code, code)
}

// sharedKey 独立按微软文档拼待签名串（与被测代码分开写，防止两边犯同样的错）。
func (f *fake) sharedKey(r *http.Request) string {
	cl := ""
	if r.ContentLength > 0 {
		cl = strconv.FormatInt(r.ContentLength, 10)
	}
	lines := []string{r.Method, r.Header.Get("Content-Encoding"), r.Header.Get("Content-Language"), cl}
	for _, h := range []string{"Content-MD5", "Content-Type", "Date", "If-Modified-Since", "If-Match", "If-None-Match", "If-Unmodified-Since", "Range"} {
		lines = append(lines, r.Header.Get(h))
	}
	var xms []string
	for k := range r.Header {
		if lk := strings.ToLower(k); strings.HasPrefix(lk, "x-ms-") {
			xms = append(xms, lk+":"+strings.TrimSpace(r.Header.Get(k)))
		}
	}
	sort.Strings(xms)
	sts := strings.Join(lines, "\n") + "\n"
	for _, h := range xms {
		sts += h + "\n"
	}
	sts += "/" + f.account + r.URL.EscapedPath()
	q := r.URL.Query()
	var names []string
	for k := range q {
		names = append(names, strings.ToLower(k))
	}
	sort.Strings(names)
	for _, k := range names {
		vs := q[k]
		sort.Strings(vs)
		sts += "\n" + k + ":" + strings.Join(vs, ",")
	}
	m := hmac.New(sha256.New, f.key)
	m.Write([]byte(sts))
	return "SharedKey " + f.account + ":" + base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// serviceSAS 独立校验服务 SAS（2020-12-06 版本格式）。
func (f *fake) serviceSAS(r *http.Request, blob string) bool {
	q := r.URL.Query()
	if q.Get("sv") != "2020-12-06" || q.Get("sr") != "b" || q.Get("sp") != "r" {
		return false
	}
	se, err := time.Parse("2006-01-02T15:04:05Z", q.Get("se"))
	if err != nil || time.Now().After(se) {
		return false
	}
	fields := []string{q.Get("sp"), q.Get("st"), q.Get("se"), "/blob/" + f.account + "/" + f.container + "/" + blob,
		q.Get("si"), q.Get("sip"), q.Get("spr"), q.Get("sv"), q.Get("sr"), q.Get("snapshot"), q.Get("ses"),
		q.Get("rscc"), q.Get("rscd"), q.Get("rsce"), q.Get("rscl"), q.Get("rsct")}
	m := hmac.New(sha256.New, f.key)
	m.Write([]byte(strings.Join(fields, "\n")))
	return hmac.Equal([]byte(base64.StdEncoding.EncodeToString(m.Sum(nil))), []byte(q.Get("sig")))
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := strings.TrimPrefix(r.URL.Path, f.base+"/")
	container, blob, _ := strings.Cut(p, "/")
	q := r.URL.Query()
	presigned := r.Method == http.MethodGet && q.Get("sr") == "b" && r.Header.Get("Authorization") == "" && f.sas == ""
	switch {
	case presigned:
		if !f.serviceSAS(r, blob) {
			f.badSigs++
			f.fail(w, 403, "AuthenticationFailed")
			return
		}
	case r.Header.Get("x-ms-version") != apiVersion || r.Header.Get("x-ms-date") == "":
		f.fail(w, 400, "MissingRequiredHeader")
		return
	case f.sas != "":
		if q.Get("sig") != f.sas || r.Header.Get("Authorization") != "" {
			f.badSigs++
			f.fail(w, 403, "AuthenticationFailed")
			return
		}
	case r.Header.Get("Authorization") != f.sharedKey(r):
		f.badSigs++
		f.fail(w, 403, "AuthenticationFailed")
		return
	}
	if container != f.container {
		f.fail(w, 404, "ContainerNotFound")
		return
	}
	body, _ := io.ReadAll(r.Body)
	if cm := r.Header.Get("Content-MD5"); cm != "" {
		s := md5.Sum(body)
		if base64.StdEncoding.EncodeToString(s[:]) != cm {
			f.fail(w, 400, "Md5Mismatch")
			return
		}
	}
	switch {
	case blob == "" && r.Method == http.MethodGet && q.Get("restype") == "container" && q.Get("comp") == "list":
		f.list(w, q)
	case blob == "" && r.Method == http.MethodHead && q.Get("restype") == "container" && q.Get("comp") == "":
		if f.propsDenied {
			f.fail(w, 403, "AuthorizationPermissionMismatch")
			return
		}
		if f.publicAccess != "" {
			w.Header().Set("x-ms-blob-public-access", f.publicAccess)
		}
		w.WriteHeader(200)
	case r.Method == http.MethodPut && q.Get("comp") == "block":
		if f.failBlocks > 0 {
			f.failBlocks--
			f.fail(w, 503, "ServerBusy")
			return
		}
		if _, err := base64.StdEncoding.DecodeString(q.Get("blockid")); err != nil {
			f.fail(w, 400, "InvalidQueryParameterValue")
			return
		}
		if f.uncommitted[blob] == nil {
			f.uncommitted[blob] = map[string][]byte{}
		}
		for id := range f.uncommitted[blob] {
			if len(id) != len(q.Get("blockid")) {
				f.fail(w, 400, "InvalidBlobOrBlock")
				return
			}
		}
		f.uncommitted[blob][q.Get("blockid")] = body
		w.WriteHeader(201)
	case r.Method == http.MethodGet && q.Get("comp") == "blocklist":
		blocks := f.uncommitted[blob]
		if _, ok := f.blobs[blob]; !ok && len(blocks) == 0 {
			f.fail(w, 404, "BlobNotFound")
			return
		}
		var b bytes.Buffer
		b.WriteString(`<?xml version="1.0" encoding="utf-8"?><BlockList><CommittedBlocks /><UncommittedBlocks>`)
		for id, d := range blocks {
			fmt.Fprintf(&b, "<Block><Name>%s</Name><Size>%d</Size></Block>", id, len(d))
		}
		b.WriteString("</UncommittedBlocks></BlockList>")
		w.Write(b.Bytes())
	case r.Method == http.MethodPut && q.Get("comp") == "blocklist":
		var bl struct {
			Latest []string `xml:"Latest"`
		}
		if err := xml.Unmarshal(body, &bl); err != nil || len(bl.Latest) == 0 {
			f.fail(w, 400, "InvalidXmlDocument")
			return
		}
		var all []byte
		for _, id := range bl.Latest {
			d, ok := f.uncommitted[blob][id]
			if !ok {
				f.fail(w, 400, "InvalidBlockList")
				return
			}
			all = append(all, d...)
		}
		delete(f.uncommitted, blob)
		f.store(blob, all, http.Header{"Content-Type": {r.Header.Get("x-ms-blob-content-type")}})
		f.blockLists++
		w.WriteHeader(201)
	case r.Method == http.MethodPut && blob != "" && r.Header.Get("x-ms-copy-source") != "":
		su, err := url.Parse(r.Header.Get("x-ms-copy-source"))
		if err != nil {
			f.fail(w, 400, "InvalidHeaderValue")
			return
		}
		src := strings.TrimPrefix(su.Path, f.base+"/"+f.container+"/")
		if f.sas != "" && su.Query().Get("sig") != f.sas {
			f.fail(w, 403, "CannotVerifyCopySource")
			return
		}
		d, ok := f.blobs[src]
		if !ok {
			f.fail(w, 404, "BlobNotFound")
			return
		}
		f.copies++
		h := f.meta[src].Clone()
		status := "success"
		if f.pendingCopy {
			f.pendingCopy = false
			status = "pending"
			h.Set("x-ms-copy-status", "success") // HEAD 时已完成
		}
		f.store(blob, append([]byte(nil), d...), h)
		w.Header().Set("x-ms-copy-status", status)
		w.WriteHeader(202)
	case r.Method == http.MethodPut && blob != "":
		if r.Header.Get("x-ms-blob-type") != "BlockBlob" {
			f.fail(w, 400, "MissingRequiredHeader")
			return
		}
		h := http.Header{"Content-Type": {r.Header.Get("Content-Type")}}
		if cm := r.Header.Get("Content-MD5"); cm != "" {
			h.Set("Content-MD5", cm)
		}
		f.store(blob, body, h)
		delete(f.uncommitted, blob)
		w.Header().Set("Content-MD5", r.Header.Get("Content-MD5"))
		w.WriteHeader(201)
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && blob != "":
		d, ok := f.blobs[blob]
		if !ok {
			if r.Method == http.MethodHead {
				w.Header().Set("x-ms-error-code", "BlobNotFound")
				w.WriteHeader(404)
				return
			}
			f.fail(w, 404, "BlobNotFound")
			return
		}
		for k, vs := range f.meta[blob] {
			w.Header()[k] = vs
		}
		w.Header().Set("Last-Modified", f.mtimes[blob].UTC().Format(http.TimeFormat))
		w.Header().Set("x-ms-blob-type", "BlockBlob")
		if presigned && q.Get("rscd") != "" {
			w.Header().Set("Content-Disposition", q.Get("rscd"))
		}
		rg := r.Header.Get("x-ms-range")
		if rg == "" || r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(d)))
			if r.Method == http.MethodGet {
				w.Write(d)
			}
			return
		}
		var start, end int64 = 0, -1
		spec := strings.TrimPrefix(rg, "bytes=")
		a, bb, _ := strings.Cut(spec, "-")
		start, _ = strconv.ParseInt(a, 10, 64)
		if bb != "" {
			end, _ = strconv.ParseInt(bb, 10, 64)
		}
		if start >= int64(len(d)) {
			f.fail(w, 416, "InvalidRange")
			return
		}
		if end < 0 || end >= int64(len(d)) {
			end = int64(len(d)) - 1
		}
		if cm := w.Header().Get("Content-MD5"); cm != "" {
			w.Header().Del("Content-MD5")
			w.Header().Set("x-ms-blob-content-md5", cm)
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(d)))
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.WriteHeader(206)
		w.Write(d[start : end+1])
	case r.Method == http.MethodDelete && blob != "":
		if _, ok := f.blobs[blob]; !ok {
			f.fail(w, 404, "BlobNotFound")
			return
		}
		delete(f.blobs, blob)
		w.WriteHeader(202)
	default:
		f.fail(w, 400, "UnsupportedHttpVerb")
	}
}

func (f *fake) store(blob string, d []byte, h http.Header) {
	f.blobs[blob] = d
	if h == nil {
		h = http.Header{}
	}
	h.Set("ETag", fmt.Sprintf(`"0x%X"`, time.Now().UnixNano()))
	f.meta[blob] = h
	f.mtimes[blob] = time.Now()
}

type item struct {
	name   string
	prefix bool
}

func (f *fake) list(w http.ResponseWriter, q url.Values) {
	prefix := q.Get("prefix")
	delim := q.Get("delimiter")
	maxN, _ := strconv.Atoi(q.Get("maxresults"))
	if maxN <= 0 || maxN > 4 {
		maxN = 4 // 故意很小，覆盖分页
	}
	seen := map[string]bool{}
	var items []item
	for k := range f.blobs {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		rest := k[len(prefix):]
		if delim != "" {
			if i := strings.Index(rest, delim); i >= 0 {
				pfx := prefix + rest[:i+len(delim)]
				if !seen[pfx] {
					seen[pfx] = true
					items = append(items, item{pfx, true})
				}
				continue
			}
		}
		items = append(items, item{k, false})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].name < items[j].name })
	if m := q.Get("marker"); m != "" {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(m, "2!"))
		if err != nil {
			f.fail(w, 400, "InvalidQueryParameterValue")
			return
		}
		i := sort.Search(len(items), func(i int) bool { return items[i].name >= string(raw) })
		items = items[i:]
	}
	next := ""
	if len(items) > maxN {
		next = "2!" + base64.StdEncoding.EncodeToString([]byte(items[maxN].name)) // 不透明标记
		items = items[:maxN]
	}
	var b bytes.Buffer
	b.WriteString("\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"utf-8\"?><EnumerationResults><Blobs>")
	for _, it := range items {
		if it.prefix {
			b.WriteString("<BlobPrefix><Name>")
			xml.EscapeText(&b, []byte(it.name))
			b.WriteString("</Name></BlobPrefix>")
			continue
		}
		b.WriteString("<Blob><Name>")
		xml.EscapeText(&b, []byte(it.name))
		fmt.Fprintf(&b, "</Name><Properties><Last-Modified>%s</Last-Modified><Content-Length>%d</Content-Length><Content-MD5>%s</Content-MD5><BlobType>BlockBlob</BlobType></Properties><Metadata /></Blob>",
			f.mtimes[it.name].UTC().Format(http.TimeFormat), len(f.blobs[it.name]), f.meta[it.name].Get("Content-MD5"))
	}
	b.WriteString("</Blobs><NextMarker>" + next + "</NextMarker></EnumerationResults>")
	w.Header().Set("Content-Type", "application/xml")
	w.Write(b.Bytes())
}

func openT(t *testing.T, cfg vfs.Config) *objfs.FS {
	t.Helper()
	st, err := driver{}.Open(context.Background(), cfg, vfs.Deps{HTTPClient: &http.Client{}})
	if err != nil {
		t.Fatal(err)
	}
	return st.(*objfs.FS)
}

func TestConformance(t *testing.T) {
	f := newFake(t, "/lemunitest") // 路径风格端点（像 Azurite）
	cfg := f.config()
	cfg["prefix"] = "Lemuni/存储 1"
	st := openT(t, cfg)
	vfstest.Run(t, st, vfstest.Options{BigSize: 33<<20 + 77, Features: driver{}.Features(cfg)})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.badSigs != 0 {
		t.Fatalf("有 %d 个请求签名校验失败", f.badSigs)
	}
	if f.blockLists == 0 || f.copies == 0 {
		t.Fatalf("大文件应分块上传（%d），复制应走服务端复制（%d）", f.blockLists, f.copies)
	}
	for k := range f.blobs {
		if !strings.HasPrefix(k, "Lemuni/存储 1/") {
			t.Errorf("blob %q 不在前缀下", k)
		}
	}
}

func TestSASMode(t *testing.T) {
	f := newFake(t, "")
	f.sas = "fake-sig"
	cfg := f.config()
	delete(cfg, "account_key")
	cfg["sas"] = "?sv=2022-11-02&ss=b&srt=co&sp=rwdlac&se=2099-01-01T00:00:00Z&sig=fake-sig"
	st := openT(t, cfg)
	ctx := context.Background()
	if _, err := st.Put(ctx, "/a/b.txt", strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Copy(ctx, "/a/b.txt", "/a/c.txt", false); err != nil {
		t.Fatalf("SAS 模式复制：%v", err)
	}
	if _, err := st.Link(ctx, "/a/b.txt", vfs.LinkOptions{}); !errors.Is(err, vfs.ErrNotSupported) {
		t.Fatalf("SAS 模式不应生成直链：%v", err)
	}
	if f.badSigs != 0 {
		t.Fatal("SAS 请求被拒")
	}
	cfg["sas"] = "sv=2022-11-02&sig=wrong"
	st = openT(t, cfg)
	if err := st.Test(ctx); !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("SAS 错误应报 ErrAuthExpired：%v", err)
	}
}

func TestPresignAndPendingCopy(t *testing.T) {
	f := newFake(t, "")
	st := openT(t, f.config())
	ctx := context.Background()
	if _, err := st.Put(ctx, "/报告 1.txt", strings.NewReader("hello"), vfs.PutOptions{Size: 5}); err != nil {
		t.Fatal(err)
	}
	lk, err := st.Link(ctx, "/报告 1.txt", vfs.LinkOptions{Download: true, Filename: "下载 测试.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(lk.URL, base64.StdEncoding.EncodeToString(f.key)) {
		t.Fatal("直链里出现了访问密钥")
	}
	resp, err := http.Get(lk.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "hello" || !strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("直链下载：%d %q %q", resp.StatusCode, body, resp.Header.Get("Content-Disposition"))
	}
	f.mu.Lock()
	f.pendingCopy = true
	f.mu.Unlock()
	if _, err := st.Copy(ctx, "/报告 1.txt", "/副本.txt", false); err != nil {
		t.Fatalf("pending 复制：%v", err)
	}
	if h, err := st.Hash(ctx, "/报告 1.txt", vfs.HashMD5); err != nil || h != "5d41402abc4b2a76b9719d911017c592" {
		t.Fatalf("MD5：%s %v", h, err)
	}
}

func TestListMarkerCacheMiss(t *testing.T) {
	f := newFake(t, "")
	st := openT(t, f.config())
	ctx := context.Background()
	for i := 0; i < 11; i++ {
		if _, err := st.Put(ctx, fmt.Sprintf("/d/f%02d", i), strings.NewReader("x"), vfs.PutOptions{Size: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Mkdir(ctx, "/d/sub"); err != nil {
		t.Fatal(err)
	}
	pg, err := st.List(ctx, "/d", vfs.ListOptions{Limit: 3})
	if err != nil || pg.Next == "" {
		t.Fatalf("%+v %v", pg, err)
	}
	// 换一个新实例（分页标记缓存为空），用同一个游标继续
	st2 := openT(t, f.config())
	seen := len(pg.Entries)
	cursor := pg.Next
	for cursor != "" {
		pg, err = st2.List(ctx, "/d", vfs.ListOptions{Cursor: cursor, Limit: 3})
		if err != nil {
			t.Fatal(err)
		}
		seen += len(pg.Entries)
		cursor = pg.Next
	}
	if seen != 12 {
		t.Fatalf("分页共看到 %d 项，应为 12", seen)
	}
}

func TestResumeUpload(t *testing.T) {
	f := newFake(t, "")
	st := openT(t, f.config())
	ctx := context.Background()
	size := int64(40<<20 + 3)
	data := bytes.Repeat([]byte("ab"), int(size/2)+1)[:size]
	up, err := st.CreateUpload(ctx, "/resume.bin", vfs.PutOptions{Size: size})
	if err != nil {
		t.Fatal(err)
	}
	ps := up.PartSize()
	if err := up.PutPart(ctx, 1, bytes.NewReader(data[:ps]), ps); err != nil {
		t.Fatal(err)
	}
	up2, err := st.ResumeUpload(ctx, "/resume.bin", up.ID())
	if err != nil {
		t.Fatal(err)
	}
	if c := up2.Completed(); len(c) != 1 || c[0] != 1 {
		t.Fatalf("续传应看到第 1 片已完成：%v", c)
	}
	n := int((size + ps - 1) / ps)
	for i := 2; i <= n; i++ {
		end := min(int64(i)*ps, size)
		if err := up2.PutPart(ctx, i, bytes.NewReader(data[int64(i-1)*ps:end]), end-int64(i-1)*ps); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := up2.Complete(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	got := f.blobs["resume.bin"]
	f.mu.Unlock()
	if !bytes.Equal(got, data) {
		t.Fatal("续传后内容不对")
	}
}

func TestConfig(t *testing.T) {
	good := vfs.Config{"account": "acct1", "container": "data", "account_key": base64.StdEncoding.EncodeToString([]byte("k"))}
	c, err := ParseConfig(good)
	if err != nil || c.Host != "acct1.blob.core.windows.net" || c.Scheme != "https" {
		t.Fatalf("%+v %v", c, err)
	}
	cn := good.Clone()
	cn["cloud"] = "china"
	if c, _ := ParseConfig(cn); c.Host != "acct1.blob.core.chinacloudapi.cn" {
		t.Fatalf("中国区端点 %s", c.Host)
	}
	for _, mut := range []func(vfs.Config){
		func(c vfs.Config) { c["account"] = "UPPER" },
		func(c vfs.Config) { c["container"] = "a--b" },
		func(c vfs.Config) { c["account_key"] = "not base64!" },
		func(c vfs.Config) { delete(c, "account_key") },
		func(c vfs.Config) { c["sas"] = "foo=bar" },
		func(c vfs.Config) { c["cloud"] = "mars" },
		func(c vfs.Config) { c["endpoint"] = "ftp://x" },
		func(c vfs.Config) { c["access_tier"] = "Frozen" },
		func(c vfs.Config) { c["prefix"] = "a/../b" },
	} {
		cfg := good.Clone()
		mut(cfg)
		if _, err := ParseConfig(cfg); !errors.Is(err, vfs.ErrInvalidConfig) {
			t.Errorf("%v 应报 ErrInvalidConfig：%v", cfg, err)
		}
	}
}

func TestErrorsHaveNoSecrets(t *testing.T) {
	f := newFake(t, "")
	cfg := f.config()
	cfg["account_key"] = base64.StdEncoding.EncodeToString([]byte("wrong-key-value"))
	st := openT(t, cfg)
	err := st.Test(context.Background())
	if !errors.Is(err, vfs.ErrAuthExpired) {
		t.Fatalf("密钥错误应报 ErrAuthExpired：%v", err)
	}
	if strings.Contains(err.Error(), "wrong-key") || strings.Contains(err.Error(), "SharedKey") || strings.Contains(err.Error(), f.srv.URL) {
		t.Fatalf("错误里出现了密钥或地址：%v", err)
	}
	cfg = f.config()
	cfg["container"] = "nope"
	if err := openT(t, cfg).Test(context.Background()); !errors.Is(err, vfs.ErrInvalidConfig) {
		t.Fatalf("容器不存在应报 ErrInvalidConfig：%v", err)
	}
}
