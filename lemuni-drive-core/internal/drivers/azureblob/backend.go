package azureblob

// Azure Blob REST 后端（objfs.Backend）。用到的接口（2026-12 按微软 Blob 服务 REST 文档实现）：
// Put Blob / Get Blob（x-ms-range）/ Get Blob Properties / Delete Blob / List Blobs（delimiter、marker、include=metadata）/
// Copy Blob（同账户同步完成，pending 时轮询）/ Put Block / Get Block List / Put Block List。
// x-ms-version 用 2024-11-04（与 Lemi 相同，2026-10 查证仍在支持列表里，中国区与 Azurite 3.33+ 都认）。

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// apiVersion 是请求头 x-ms-version 的值。
const apiVersion = "2024-11-04"

// sasVersion 是直链（服务 SAS）的 sv；待签名串格式按 2020-12-06 及以后的版本拼。
const sasVersion = "2020-12-06"

const (
	maxBlocks    = 50000
	maxBlockSize = 4000 << 20
	listMax      = 5000
	deleteConc   = 8
	maxMarkers   = 4096
)

// copyPollMax 是等待 pending 状态复制完成的最长时间（测试里改短）。
var copyPollMax = 30 * time.Minute

type backend struct {
	c      Config
	client *http.Client
	now    func() time.Time

	// markers 记录「下一页从哪个键之后开始」→ Azure 的 NextMarker。Azure 的分页标记是不透明的，不能从键算出来，
	// objfs 的游标是键，所以在这里对应起来；查不到（重启后、缓存挤掉）时从头扫到该键之后。
	mu      sync.Mutex
	markers map[string]string
}

// ---------------- 签名与请求 ----------------

func uriEncode(s string, keepSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' || (keepSlash && c == '/') {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

// resource 返回请求路径（解码与编码两种形式）。blob 为空时是容器本身。
func (b *backend) resource(blob string) (p, esc string) {
	p = b.c.BasePath + "/" + b.c.Container
	esc = b.c.BaseEsc + "/" + b.c.Container
	if blob != "" {
		p += "/" + blob
		esc += "/" + uriEncode(blob, true)
	}
	return p, esc
}

// encodeQuery 把查询参数按 RFC 3986 编码（空格编成 %20），按名称排序。
func encodeQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		for _, v := range q[k] {
			parts = append(parts, uriEncode(k, false)+"="+uriEncode(v, false))
		}
	}
	return strings.Join(parts, "&")
}

// canonicalHeaders 拼规范化的 x-ms-* 头：名称小写、按名称排序、值里的连续空白换成一个空格、去掉首尾空白。
func canonicalHeaders(h http.Header) string {
	m := map[string]string{}
	for k, vs := range h {
		lk := strings.ToLower(k)
		if !strings.HasPrefix(lk, "x-ms-") {
			continue
		}
		vals := make([]string, len(vs))
		for i, v := range vs {
			vals[i] = strings.Join(strings.Fields(v), " ")
		}
		m[lk] = strings.Join(vals, ",")
	}
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	var sb strings.Builder
	for _, k := range names {
		sb.WriteString(k + ":" + m[k] + "\n")
	}
	return sb.String()
}

// canonicalResource 拼规范化资源：/<账户><编码后的请求路径>，再接每个查询参数
// （名称小写、按名称排序、值按字典序用逗号连接），每个参数前一个换行。
func canonicalResource(account, escPath string, q url.Values) string {
	var sb strings.Builder
	sb.WriteString("/" + account + escPath)
	lower := map[string][]string{}
	for k, vs := range q {
		lk := strings.ToLower(k)
		lower[lk] = append(lower[lk], vs...)
	}
	names := make([]string, 0, len(lower))
	for k := range lower {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		vs := append([]string(nil), lower[k]...)
		sort.Strings(vs)
		sb.WriteString("\n" + k + ":" + strings.Join(vs, ","))
	}
	return sb.String()
}

// stringToSign 按 Shared Key（2009-09-19 及以后的 Blob 服务）规则拼待签名串。Content-Length 为 0 时是空串。
func stringToSign(req *http.Request, account, escPath string, q url.Values) string {
	cl := ""
	if req.ContentLength > 0 {
		cl = strconv.FormatInt(req.ContentLength, 10)
	}
	h := req.Header
	return strings.Join([]string{
		req.Method, h.Get("Content-Encoding"), h.Get("Content-Language"), cl, h.Get("Content-MD5"), h.Get("Content-Type"),
		h.Get("Date"), h.Get("If-Modified-Since"), h.Get("If-Match"), h.Get("If-None-Match"), h.Get("If-Unmodified-Since"), h.Get("Range"),
	}, "\n") + "\n" + canonicalHeaders(h) + canonicalResource(account, escPath, q)
}

func (b *backend) sign(s string) string {
	m := hmac.New(sha256.New, b.c.Key)
	m.Write([]byte(s))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// blobURL 返回 blob 的完整地址（SAS 模式下带令牌，复制源用）。
func (b *backend) blobURL(blob string, withSAS bool) string {
	p, esc := b.resource(blob)
	u := &url.URL{Scheme: b.c.Scheme, Host: b.c.Host, Path: p, RawPath: esc}
	if withSAS && b.c.SAS != "" {
		u.RawQuery = b.c.SAS
	}
	return u.String()
}

func (b *backend) newReq(ctx context.Context, method, blob string, q url.Values, hdr http.Header, body *objfs.Body) (*http.Request, error) {
	p, esc := b.resource(blob)
	raw := encodeQuery(q)
	if b.c.SAS != "" {
		if raw != "" {
			raw += "&"
		}
		raw += b.c.SAS
	}
	u := &url.URL{Scheme: b.c.Scheme, Host: b.c.Host, Path: p, RawPath: esc, RawQuery: raw}
	var rd io.Reader
	if body != nil {
		rd = body.Reader()
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, vfs.Errorf(label, "", vfs.ErrInvalidConfig, "请求地址不正确")
	}
	if body != nil {
		req.ContentLength = body.Size()
		if body.Size() == 0 {
			req.Body = http.NoBody
		}
	}
	for k, vs := range hdr {
		req.Header[http.CanonicalHeaderKey(k)] = vs
	}
	req.Header.Set("x-ms-date", b.now().UTC().Format(http.TimeFormat))
	req.Header.Set("x-ms-version", apiVersion)
	if b.c.SAS == "" {
		req.Header.Set("Authorization", "SharedKey "+b.c.Account+":"+b.sign(stringToSign(req, b.c.Account, esc, q)))
	}
	return req, nil
}

type azError struct {
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
	status  int
	retry   time.Duration
}

func (e *azError) Error() string {
	msg := e.Message
	if i := strings.Index(msg, "\n"); i >= 0 {
		msg = msg[:i] // 去掉 RequestId 与时间
	}
	msg = strings.TrimSpace(msg)
	switch {
	case e.Code != "" && msg != "":
		return e.Code + "：" + msg
	case e.Code != "":
		return e.Code
	}
	return http.StatusText(e.status)
}

// do 发送可重放的请求，网络错误、408/429/5xx 时重试。返回的响应一定是 2xx。
func (b *backend) do(ctx context.Context, method, blob string, q url.Values, hdr http.Header, body *objfs.Body) (*http.Response, error) {
	resp, err := doRetry(ctx, b.client, func() (*http.Request, error) {
		return b.newReq(ctx, method, blob, q, hdr, body)
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	ae := &azError{status: resp.StatusCode}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	_ = xml.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), ae)
	if ae.Code == "" {
		ae.Code = resp.Header.Get("x-ms-error-code") // HEAD 响应没有响应体
	}
	if ra, ok := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
		ae.retry = ra
	}
	return nil, ae
}

func clip(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
}

// err 把错误归类为 vfs 错误，说明里不含密钥、签名与请求地址。
func (b *backend) err(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var ve *vfs.Error
	if errors.As(err, &ve) {
		return err
	}
	mk := func(kind error, msg string) error { return &vfs.Error{Op: label, Kind: kind, Message: msg} }
	var ae *azError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "BlobNotFound", "ResourceNotFound":
			return mk(vfs.ErrNotExist, "对象不存在")
		case "ContainerNotFound":
			return mk(vfs.ErrInvalidConfig, fmt.Sprintf("容器「%s」不存在，请先在 Azure 门户里创建", b.c.Container))
		case "AuthenticationFailed":
			if b.c.SAS != "" {
				return mk(vfs.ErrAuthExpired, "身份验证失败，请检查 SAS 令牌是否正确、是否已过期，以及本机时间是否准确")
			}
			return mk(vfs.ErrAuthExpired, "身份验证失败，请检查存储账户名与访问密钥，以及本机时间是否准确")
		case "AuthorizationFailure", "AuthorizationPermissionMismatch", "AuthorizationResourceTypeMismatch",
			"AuthorizationServiceMismatch", "AuthorizationProtocolMismatch", "AuthorizationSourceIPMismatch", "InsufficientAccountPermissions":
			return mk(vfs.ErrPermission, "没有权限，请检查访问密钥或 SAS 令牌的读、写、删除、列出授权（"+ae.Code+"）")
		case "AccountIsDisabled":
			return mk(vfs.ErrPermission, "存储账户已被禁用")
		case "InvalidRange":
			return &vfs.Error{Op: label, Message: "请求的区间超出文件大小", Err: objfs.ErrRangeNotSatisfiable}
		case "Md5Mismatch", "InvalidMd5":
			return mk(vfs.ErrUnavailable, "数据在传输中损坏，请重试")
		case "RequestBodyTooLarge", "BlockCountExceedsLimit":
			return mk(vfs.ErrTooLarge, "文件超过服务端允许的大小")
		case "BlobArchived", "BlobBeingRehydrated":
			return mk(vfs.ErrPermission, "存档层的 blob 需要先在 Azure 门户里解除冻结（改为热或冷层）才能读取")
		case "ServerBusy", "OperationTimedOut":
			return &vfs.Error{Op: label, Kind: vfs.ErrRateLimited, Message: "请求太频繁或服务端繁忙", Retry: max(ae.retry, 5*time.Second)}
		case "ConditionNotMet", "LeaseIdMissing", "LeaseIdMismatchWithBlobOperation", "LeaseIsPresentWithBlobOperation":
			return mk(vfs.ErrConflict, "对象被修改或被租用（"+ae.Code+"）")
		case "InvalidHeaderValue", "UnsupportedHeader", "InvalidQueryParameterValue":
			if strings.Contains(ae.Message, "x-ms-version") {
				return mk(vfs.ErrNotSupported, "服务端不支持 API 版本 "+apiVersion+"（Azurite 请升级或加 --skipApiVersionCheck）")
			}
		}
		switch {
		case ae.status == http.StatusNotFound:
			return mk(vfs.ErrNotExist, "对象不存在")
		case ae.status == http.StatusRequestedRangeNotSatisfiable:
			return &vfs.Error{Op: label, Message: "请求的区间超出文件大小", Err: objfs.ErrRangeNotSatisfiable}
		case ae.status == http.StatusForbidden:
			return mk(vfs.ErrPermission, "没有权限："+clip(ae.Error()))
		case ae.status == http.StatusConflict || ae.status == http.StatusPreconditionFailed:
			return mk(vfs.ErrConflict, clip(ae.Error()))
		case ae.status == http.StatusTooManyRequests:
			return &vfs.Error{Op: label, Kind: vfs.ErrRateLimited, Message: "请求太频繁", Retry: max(ae.retry, 5*time.Second)}
		case ae.status >= 500:
			return &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "服务端暂时不可用：" + clip(ae.Error()), Retry: 5 * time.Second}
		}
		return mk(nil, clip(ae.Error()))
	}
	return &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "连接 Azure Blob 失败：" + netErrText(err), Err: stripURL(err)}
}

func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func netErrText(err error) string {
	err = stripURL(err)
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "域名解析失败，请检查存储账户名、云环境或自定义端点"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return "无法连接服务器：" + opErr.Err.Error()
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "网络超时"
	}
	return err.Error()
}

func bodyMD5(body *objfs.Body) (b64, hx string, err error) {
	h := md5.New()
	if err := body.Sum(h); err != nil {
		return "", "", objfs.SourceErr(err)
	}
	s := h.Sum(nil)
	return base64.StdEncoding.EncodeToString(s), hex.EncodeToString(s), nil
}

func md5Sums(data []byte) (b64, hx string) {
	s := md5.Sum(data)
	return base64.StdEncoding.EncodeToString(s[:]), hex.EncodeToString(s[:])
}

func md5FromB64(v string) string {
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil || len(raw) != 16 {
		return ""
	}
	return hex.EncodeToString(raw)
}

func isFolder(h http.Header) bool { return strings.EqualFold(h.Get("x-ms-meta-hdi_isfolder"), "true") }

// objectFromHeader 从 HEAD / GET 响应头取元数据。
func objectFromHeader(key string, h http.Header, size int64) objfs.Object {
	o := objfs.Object{Key: key, Size: size, ETag: strings.Trim(h.Get("ETag"), `"`), ContentType: h.Get("Content-Type"),
		StorageClass: h.Get("x-ms-access-tier"), MD5: md5FromB64(h.Get("Content-MD5"))}
	if o.MD5 == "" {
		o.MD5 = md5FromB64(h.Get("x-ms-blob-content-md5")) // 区间读取时整个 blob 的 MD5 在这个头里
	}
	o.ModTime, _ = http.ParseTime(h.Get("Last-Modified"))
	return o
}

// ---------------- objfs.Backend ----------------

func (b *backend) Head(ctx context.Context, key string) (objfs.Object, error) {
	resp, err := b.do(ctx, http.MethodHead, key, nil, nil, nil)
	if err != nil {
		return objfs.Object{}, b.err(ctx, err)
	}
	resp.Body.Close()
	if isFolder(resp.Header) {
		// 开了分层命名空间（Data Lake）的账户里目录也是一个 blob，按目录处理（不当成文件）
		return objfs.Object{}, &vfs.Error{Op: label, Kind: vfs.ErrNotExist, Message: "是目录"}
	}
	size, perr := strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64)
	if perr != nil {
		size = -1
	}
	return objectFromHeader(key, resp.Header, size), nil
}

func (b *backend) Get(ctx context.Context, key string, off, n int64) (io.ReadCloser, objfs.GetInfo, error) {
	var hdr http.Header
	if off > 0 || n >= 0 {
		hdr = http.Header{}
		if n < 0 {
			hdr.Set("x-ms-range", fmt.Sprintf("bytes=%d-", off))
		} else {
			hdr.Set("x-ms-range", fmt.Sprintf("bytes=%d-%d", off, off+n-1))
		}
	}
	resp, err := b.do(ctx, http.MethodGet, key, nil, hdr, nil)
	if err != nil {
		return nil, objfs.GetInfo{}, b.err(ctx, err)
	}
	if isFolder(resp.Header) {
		resp.Body.Close()
		return nil, objfs.GetInfo{}, &vfs.Error{Op: label, Kind: vfs.ErrNotExist, Message: "是目录"}
	}
	info := objfs.GetInfo{Length: resp.ContentLength, Object: objectFromHeader(key, resp.Header, -1)}
	if cr := resp.Header.Get("Content-Range"); resp.StatusCode == http.StatusPartialContent && cr != "" {
		info.Ranged = true
		info.Object.MD5 = md5FromB64(resp.Header.Get("x-ms-blob-content-md5"))
		if i := strings.LastIndexByte(cr, '/'); i >= 0 {
			if t, perr := strconv.ParseInt(cr[i+1:], 10, 64); perr == nil {
				info.Object.Size = t
			}
		}
	} else {
		info.Object.Size = resp.ContentLength
	}
	return resp.Body, info, nil
}

func (b *backend) Put(ctx context.Context, key string, body *objfs.Body, opt objfs.PutOptions) (objfs.Object, error) {
	h := http.Header{}
	ct := opt.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	h.Set("x-ms-blob-type", "BlockBlob")
	h.Set("Content-Type", ct)
	b64, hx, err := bodyMD5(body)
	if err != nil {
		return objfs.Object{}, err
	}
	h.Set("Content-MD5", b64)
	if b.c.Tier != "" && !strings.HasSuffix(key, "/") {
		h.Set("x-ms-access-tier", b.c.Tier)
	}
	resp, err := b.do(ctx, http.MethodPut, key, nil, h, body)
	if err != nil {
		return objfs.Object{}, b.err(ctx, err)
	}
	resp.Body.Close()
	o := objfs.Object{Key: key, Size: body.Size(), ETag: strings.Trim(resp.Header.Get("ETag"), `"`), ContentType: ct, MD5: hx,
		StorageClass: b.c.Tier}
	o.ModTime, _ = http.ParseTime(resp.Header.Get("Last-Modified"))
	return o, nil
}

// listXML 是 List Blobs 的响应。Blob 与 BlobPrefix 交错出现，用 Items 保留两种元素。
type listXML struct {
	Blobs struct {
		Items []listElem `xml:",any"`
	} `xml:"Blobs"`
	NextMarker string `xml:"NextMarker"`
}

type listElem struct {
	XMLName    xml.Name
	Name       string `xml:"Name"`
	Properties struct {
		LastModified  string `xml:"Last-Modified"`
		ContentLength int64  `xml:"Content-Length"`
		ContentType   string `xml:"Content-Type"`
		ContentMD5    string `xml:"Content-MD5"`
		ETag          string `xml:"Etag"`
		AccessTier    string `xml:"AccessTier"`
		ResourceType  string `xml:"ResourceType"`
	} `xml:"Properties"`
	Metadata struct {
		IsFolder string `xml:"hdi_isfolder"`
	} `xml:"Metadata"`
}

// nextStart 按 objfs 的规则算出下一页的起点：对象是它的键，公共前缀是前缀后接最大码点。
func nextStart(it objfs.ListItem) string {
	if it.Prefix {
		return it.Key + string(utf8.MaxRune)
	}
	return it.Key
}

func markerKey(prefix string, recursive bool, start string) string {
	return prefix + "\x00" + strconv.FormatBool(recursive) + "\x00" + start
}

// listPage 取一页（Azure 原生分页）。
func (b *backend) listPage(ctx context.Context, prefix string, recursive bool, marker string, maxKeys int) ([]objfs.ListItem, string, error) {
	q := url.Values{"restype": {"container"}, "comp": {"list"}, "include": {"metadata"}, "maxresults": {strconv.Itoa(maxKeys)}}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	if !recursive {
		q.Set("delimiter", "/")
	}
	if marker != "" {
		q.Set("marker", marker)
	}
	resp, err := b.do(ctx, http.MethodGet, "", q, nil, nil)
	if err != nil {
		return nil, "", b.err(ctx, err)
	}
	data, rerr := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	resp.Body.Close()
	if rerr != nil {
		return nil, "", b.err(ctx, rerr)
	}
	var res listXML
	if err := xml.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &res); err != nil {
		return nil, "", &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "列表响应无法解析"}
	}
	items := make([]objfs.ListItem, 0, len(res.Blobs.Items))
	for _, e := range res.Blobs.Items {
		switch e.XMLName.Local {
		case "BlobPrefix":
			items = append(items, objfs.ListItem{Object: objfs.Object{Key: e.Name}, Prefix: true})
		case "Blob":
			if strings.EqualFold(e.Metadata.IsFolder, "true") || strings.EqualFold(e.Properties.ResourceType, "directory") {
				// 分层命名空间账户里的目录 blob：递归列表里跳过（子项各自出现），分隔列表里当成公共前缀
				if !recursive {
					items = append(items, objfs.ListItem{Object: objfs.Object{Key: e.Name + "/"}, Prefix: true})
				}
				continue
			}
			o := objfs.Object{Key: e.Name, Size: e.Properties.ContentLength, ETag: strings.Trim(e.Properties.ETag, `"`),
				ContentType: e.Properties.ContentType, StorageClass: e.Properties.AccessTier, MD5: md5FromB64(e.Properties.ContentMD5)}
			o.ModTime, _ = http.ParseTime(e.Properties.LastModified)
			items = append(items, objfs.ListItem{Object: o})
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Key < items[j].Key })
	// 同一个目录既是公共前缀又是目录 blob 时只留一个
	out := items[:0]
	for i, it := range items {
		if i > 0 && it.Key == out[len(out)-1].Key {
			continue
		}
		out = append(out, it)
	}
	return out, res.NextMarker, nil
}

func (b *backend) List(ctx context.Context, prefix string, recursive bool, startAfter string, maxKeys int) ([]objfs.ListItem, bool, error) {
	if maxKeys <= 0 || maxKeys > listMax {
		maxKeys = listMax
	}
	marker := ""
	scan := false
	if startAfter != "" {
		b.mu.Lock()
		m, ok := b.markers[markerKey(prefix, recursive, startAfter)]
		b.mu.Unlock()
		if ok {
			marker = m
		} else {
			scan = true // 没有对应的分页标记：从头扫，跳过不大于 startAfter 的项
		}
	}
	for {
		items, next, err := b.listPage(ctx, prefix, recursive, marker, maxKeys)
		if err != nil {
			return nil, false, err
		}
		if scan {
			kept := items[:0]
			for _, it := range items {
				if it.Key > startAfter {
					kept = append(kept, it)
				}
			}
			items = kept
		}
		if len(items) == 0 && next != "" {
			if next == marker {
				return nil, false, &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "列表分页标记异常"}
			}
			marker = next
			continue
		}
		if next != "" && len(items) > 0 {
			b.mu.Lock()
			if len(b.markers) >= maxMarkers {
				b.markers = map[string]string{}
			}
			b.markers[markerKey(prefix, recursive, nextStart(items[len(items)-1]))] = next
			b.mu.Unlock()
		}
		return items, next != "", nil
	}
}

func (b *backend) Copy(ctx context.Context, src objfs.Object, dstKey string) error {
	h := http.Header{}
	h.Set("x-ms-copy-source", b.blobURL(src.Key, true))
	if b.c.Tier != "" && !strings.HasSuffix(dstKey, "/") {
		h.Set("x-ms-access-tier", b.c.Tier)
	}
	resp, err := b.do(ctx, http.MethodPut, dstKey, nil, h, objfs.BytesBody(nil, nil))
	if err != nil {
		return b.err(ctx, err)
	}
	status := resp.Header.Get("x-ms-copy-status")
	resp.Body.Close()
	// 同账户复制通常同步完成；pending 时轮询目标的复制状态
	deadline := time.Now().Add(copyPollMax)
	wait := 200 * time.Millisecond
	for status == "pending" {
		if time.Now().After(deadline) {
			return &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "服务端复制超时"}
		}
		if err := sleepCtx(ctx, wait); err != nil {
			return err
		}
		wait = min(wait*2, 5*time.Second)
		r, err := b.do(ctx, http.MethodHead, dstKey, nil, nil, nil)
		if err != nil {
			return b.err(ctx, err)
		}
		status = r.Header.Get("x-ms-copy-status")
		desc := r.Header.Get("x-ms-copy-status-description")
		r.Body.Close()
		if status == "failed" || status == "aborted" {
			return &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "服务端复制失败：" + clip(desc)}
		}
	}
	if status == "failed" || status == "aborted" {
		return &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "服务端复制失败"}
	}
	return nil
}

func (b *backend) Delete(ctx context.Context, key string) error {
	h := http.Header{}
	h.Set("x-ms-delete-snapshots", "include")
	resp, err := b.do(ctx, http.MethodDelete, key, nil, h, nil)
	if err != nil {
		if e := b.err(ctx, err); !errors.Is(e, vfs.ErrNotExist) {
			return e
		}
		return nil
	}
	resp.Body.Close()
	return nil
}

func (b *backend) DeleteBatch(ctx context.Context, keys []string) error {
	sem := make(chan struct{}, deleteConc)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	for _, k := range keys {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		}
		wg.Add(1)
		go func(k string) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := b.Delete(ctx, k); err != nil {
				mu.Lock()
				if first == nil {
					first = err
				}
				mu.Unlock()
			}
		}(k)
	}
	wg.Wait()
	return first
}

// 分片上传：Azure 没有「上传会话」，块直接挂在目标 blob 上（未提交，7 天后自动清理），Put Block List 提交。
// 会话 ID 是随机串，块 ID 是 base64(<会话 ID>-<8 位序号>)，同一个 blob 的块 ID 长度一致。

func blockID(uploadID string, n int) string {
	return base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%s-%08d", uploadID, n)))
}

func (b *backend) InitUpload(ctx context.Context, key string, opt objfs.PutOptions) (string, error) {
	raw := make([]byte, 8)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "生成上传会话失败", Err: err}
	}
	return hex.EncodeToString(raw), nil
}

func validUploadID(id string) bool {
	if len(id) != 16 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (b *backend) UploadPart(ctx context.Context, key, uploadID string, n int, body *objfs.Body) (string, error) {
	if !validUploadID(uploadID) || n < 1 || n > maxBlocks {
		return "", &vfs.Error{Op: label, Kind: vfs.ErrInvalidPath, Message: "分片上传会话无效"}
	}
	id := blockID(uploadID, n)
	h := http.Header{}
	b64, _, err := bodyMD5(body)
	if err != nil {
		return "", err
	}
	h.Set("Content-MD5", b64)
	resp, err := b.do(ctx, http.MethodPut, key, url.Values{"comp": {"block"}, "blockid": {id}}, h, body)
	if err != nil {
		return "", b.err(ctx, err)
	}
	resp.Body.Close()
	return id, nil
}

type blockListXML struct {
	Committed []struct {
		Name string `xml:"Name"`
		Size int64  `xml:"Size"`
	} `xml:"CommittedBlocks>Block"`
	Uncommitted []struct {
		Name string `xml:"Name"`
		Size int64  `xml:"Size"`
	} `xml:"UncommittedBlocks>Block"`
}

func (b *backend) ListParts(ctx context.Context, key, uploadID string) ([]objfs.Part, error) {
	if !validUploadID(uploadID) {
		return nil, &vfs.Error{Op: label, Kind: vfs.ErrNotExist, Message: "分片上传会话无效"}
	}
	resp, err := b.do(ctx, http.MethodGet, key, url.Values{"comp": {"blocklist"}, "blocklisttype": {"uncommitted"}}, nil, nil)
	if err != nil {
		e := b.err(ctx, err)
		if errors.Is(e, vfs.ErrNotExist) {
			return nil, nil // 还没有上传任何块（blob 不存在）
		}
		return nil, e
	}
	data, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	resp.Body.Close()
	if rerr != nil {
		return nil, b.err(ctx, rerr)
	}
	var bl blockListXML
	if err := xml.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &bl); err != nil {
		return nil, &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "块列表响应无法解析"}
	}
	var parts []objfs.Part
	for _, blk := range bl.Uncommitted {
		raw, err := base64.StdEncoding.DecodeString(blk.Name)
		if err != nil {
			continue
		}
		sid, num, ok := strings.Cut(string(raw), "-")
		if !ok || sid != uploadID || len(num) != 8 {
			continue
		}
		n, err := strconv.Atoi(num)
		if err != nil || n < 1 {
			continue
		}
		parts = append(parts, objfs.Part{Number: n, ETag: blk.Name, Size: blk.Size})
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].Number < parts[j].Number })
	return parts, nil
}

func (b *backend) CompleteUpload(ctx context.Context, key, uploadID string, parts []objfs.Part) error {
	var body bytes.Buffer
	body.WriteString(`<?xml version="1.0" encoding="utf-8"?><BlockList>`)
	for _, p := range parts {
		id := p.ETag
		if id == "" {
			id = blockID(uploadID, p.Number)
		}
		body.WriteString("<Latest>" + id + "</Latest>")
	}
	body.WriteString("</BlockList>")
	h := http.Header{}
	h.Set("Content-Type", "application/xml")
	b64, _ := md5Sums(body.Bytes())
	h.Set("Content-MD5", b64)
	h.Set("x-ms-blob-content-type", "application/octet-stream")
	if b.c.Tier != "" {
		h.Set("x-ms-access-tier", b.c.Tier)
	}
	resp, err := b.do(ctx, http.MethodPut, key, url.Values{"comp": {"blocklist"}}, h, objfs.BytesBody(body.Bytes(), nil))
	if err != nil {
		return b.err(ctx, err)
	}
	resp.Body.Close()
	return nil
}

// AbortUpload：Azure 不能单独删除未提交的块，服务端 7 天后自动清理；正式文件名下不会出现内容。
func (b *backend) AbortUpload(ctx context.Context, key, uploadID string) error { return nil }

// Presign 生成服务 SAS 直链（只读）。用 SAS 令牌认证时不支持（不能把用户的令牌放进分享出去的地址）。
func (b *backend) Presign(ctx context.Context, key string, expires time.Duration, disposition string) (string, error) {
	if len(b.c.Key) == 0 {
		return "", &vfs.Error{Op: label, Kind: vfs.ErrNotSupported, Message: "使用 SAS 令牌认证时不能生成直链，请改用访问密钥"}
	}
	p, esc := b.resource(key)
	u := &url.URL{Scheme: b.c.Scheme, Host: b.c.Host, Path: p, RawPath: esc, RawQuery: encodeQuery(b.sasQuery(key, expires, disposition, b.c.Scheme == "https"))}
	return u.String(), nil
}

// sasQuery 是 key 的服务 SAS 参数：只读（sp=r）、只这个 blob（sr=b）。httpsOnly 时带 spr=https。
// 签名与访问用的主机无关，所以 CDN / 自定义域名上也能用。
func (b *backend) sasQuery(key string, expires time.Duration, disposition string, httpsOnly bool) url.Values {
	now := b.now().UTC()
	st := now.Add(-5 * time.Minute).Format("2006-01-02T15:04:05Z") // 容忍时钟偏差
	se := now.Add(expires).Format("2006-01-02T15:04:05Z")
	spr := ""
	if httpsOnly {
		spr = "https"
	}
	canon := "/blob/" + b.c.Account + "/" + b.c.Container + "/" + key
	sts := strings.Join([]string{
		"r", st, se, canon, "", "", spr, sasVersion, "b", "", "", "", disposition, "", "", "",
	}, "\n")
	q := url.Values{"sv": {sasVersion}, "sr": {"b"}, "sp": {"r"}, "st": {st}, "se": {se}, "sig": {b.sign(sts)}}
	if spr != "" {
		q.Set("spr", spr)
	}
	if disposition != "" {
		q.Set("rscd", disposition)
	}
	return q
}
