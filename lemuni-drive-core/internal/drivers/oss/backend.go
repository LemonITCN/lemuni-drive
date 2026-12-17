package oss

// 阿里云 OSS 原生 REST 后端（不走 S3 兼容接口，原因见 oss.go 包注释）。
// 用到的接口：PutObject / GetObject（Range + x-oss-range-behavior: standard）/ HeadObject / DeleteObject /
// DeleteMultipleObjects / ListObjectsV2（delimiter、start-after、encoding-type=url）/ CopyObject /
// InitiateMultipartUpload / UploadPart / UploadPartCopy / ListParts / CompleteMultipartUpload / AbortMultipartUpload。

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const label = "阿里云 OSS"

// copyPartThreshold 以上的对象用分片复制（OSS CopyObject 单次上限 1 GB）。
var copyPartThreshold int64 = 1 << 30

// copyPartSize 是分片复制每片的大小。
var copyPartSize int64 = 512 << 20

type backend struct {
	s            signer
	scheme, host string // host 是请求的 Host（虚拟主机风格时含 bucket）
	storageClass string
	client       *http.Client

	// 访问链接（publiclink.go）：域名缓存、权限判断的附带提示、CDN 接口地址（测试时替换）。
	link    linkState
	cdnBase string
}

// ---------------- 请求 ----------------

type ossError struct {
	Code      string `xml:"Code"`
	Message   string `xml:"Message"`
	RequestID string `xml:"RequestId"`
	EC        string `xml:"EC"`
	status    int
	retry     time.Duration
}

func (e *ossError) Error() string {
	if e.Message != "" {
		return e.Code + "：" + e.Message
	}
	if e.Code != "" {
		return e.Code
	}
	return http.StatusText(e.status)
}

func (b *backend) objectURL(key string, q url.Values) string {
	u := b.scheme + "://" + b.host + "/" + uriEncode(key, true)
	if len(q) > 0 {
		u += "?" + canonicalQuery(q)
	}
	return u
}

func (b *backend) newReq(ctx context.Context, method, key string, q url.Values, hdr http.Header, body *objfs.Body) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		rd = body.Reader()
	}
	req, err := http.NewRequestWithContext(ctx, method, b.objectURL(key, q), rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = body.Size()
		if body.Size() == 0 {
			req.Body = http.NoBody
		}
	}
	for k, vs := range hdr {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	b.s.signHeader(req, key, q)
	return req, nil
}

// checkResp 把非 2xx 响应转成 *ossError（并关闭响应体）。
func checkResp(resp *http.Response) (*http.Response, error) {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	oe := &ossError{status: resp.StatusCode}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if len(bytes.TrimSpace(data)) == 0 {
		// HEAD 请求没有响应体，OSS 把错误 XML 用 base64 放在 x-oss-err 头里。
		if h := resp.Header.Get("x-oss-err"); h != "" {
			data, _ = base64.StdEncoding.DecodeString(h)
		}
	}
	_ = xml.Unmarshal(data, oe)
	if oe.Code == "" && resp.StatusCode == http.StatusNotFound {
		oe.Code = "NoSuchKey"
	}
	if ra, ok := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
		oe.retry = ra
	}
	return nil, oe
}

// do 发送请求（请求体在内存里，可重放），按通用策略重试。返回的响应状态码一定是 2xx。
func (b *backend) do(ctx context.Context, method, key string, q url.Values, hdr http.Header, body *objfs.Body) (*http.Response, error) {
	resp, err := doRetry(ctx, b.client, func() (*http.Request, error) {
		return b.newReq(ctx, method, key, q, hdr, body)
	})
	if err != nil {
		return nil, err
	}
	return checkResp(resp)
}

const publicEndpointMsg = "阿里云 OSS 拒绝通过默认公网域名读写该存储桶（2025-03-20 之后开通的账号在中国内地地域有此限制）。" +
	"请在 OSS 控制台给存储桶绑定自定义域名并填到「自定义域名」里；服务部署在同地域阿里云 ECS 上时也可以打开「内网访问」"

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
	mk := func(kind error, msg string) error { return &vfs.Error{Op: label, Kind: kind, Message: msg} }
	var oe *ossError
	if errors.As(err, &oe) {
		switch oe.Code {
		case "NoSuchKey", "NoSuchUpload":
			return mk(vfs.ErrNotExist, "对象不存在")
		case "NoSuchBucket":
			return mk(vfs.ErrInvalidConfig, fmt.Sprintf("存储桶「%s」不存在，请检查存储桶名称和地域", b.s.bucket))
		case "InvalidAccessKeyId":
			return mk(vfs.ErrAuthExpired, "AccessKey ID 不存在或已停用")
		case "SignatureDoesNotMatch":
			return mk(vfs.ErrAuthExpired, "AccessKey Secret 不正确")
		case "SecurityTokenExpired", "InvalidSecurityToken":
			return mk(vfs.ErrAuthExpired, "访问凭据已过期")
		case "PublicEndpointForbidden":
			return mk(vfs.ErrPermission, publicEndpointMsg)
		case "AccessDenied":
			if strings.Contains(oe.Message, "PublicEndpointForbidden") {
				return mk(vfs.ErrPermission, publicEndpointMsg)
			}
			return mk(vfs.ErrPermission, "没有权限，请检查 AccessKey 对该存储桶的读写授权："+clip(oe.Message))
		case "RequestTimeTooSkewed":
			return mk(vfs.ErrInvalidConfig, "本机时间与服务器相差太大，请校准系统时间")
		case "InvalidRange":
			return &vfs.Error{Op: label, Message: "请求的区间超出文件大小", Err: objfs.ErrRangeNotSatisfiable}
		case "InvalidDigest", "BadDigest":
			return mk(vfs.ErrUnavailable, "数据在传输中损坏，请重试")
		case "EntityTooLarge", "FileGroupTooLarge":
			return mk(vfs.ErrTooLarge, "文件超过服务端允许的大小")
		case "QpsLimitExceeded", "DownloadTrafficRateLimitExceeded", "UploadTrafficRateLimitExceeded", "SlowDown":
			return &vfs.Error{Op: label, Kind: vfs.ErrRateLimited, Message: "请求太频繁，被服务端限流", Retry: max(oe.retry, 5*time.Second)}
		case "PreconditionFailed":
			return mk(vfs.ErrConflict, "前置条件不满足（对象已被修改）")
		case "InvalidObjectState":
			return mk(vfs.ErrPermission, "归档类型的对象需要先在控制台解冻才能读取")
		}
		switch {
		case oe.status == http.StatusNotFound:
			return mk(vfs.ErrNotExist, "对象不存在")
		case oe.status == http.StatusRequestedRangeNotSatisfiable:
			return &vfs.Error{Op: label, Message: "请求的区间超出文件大小", Err: objfs.ErrRangeNotSatisfiable}
		case oe.status == http.StatusForbidden:
			return mk(vfs.ErrPermission, "没有权限："+clip(oe.Error()))
		case oe.status == http.StatusTooManyRequests:
			return &vfs.Error{Op: label, Kind: vfs.ErrRateLimited, Message: "请求太频繁，被服务端限流", Retry: max(oe.retry, 5*time.Second)}
		case oe.status >= 500:
			return &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "服务端暂时不可用：" + clip(oe.Error()), Retry: 5 * time.Second}
		}
		return mk(nil, clip(oe.Error()))
	}
	return &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "连接阿里云 OSS 失败：" + netErrText(err), Err: stripURL(err)}
}

func clip(s string) string {
	if len(s) > 300 {
		return s[:300]
	}
	return s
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
		return "域名解析失败，请检查地域、端点或自定义域名"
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

func md5Sums(b []byte) (b64, hx string) {
	s := md5.Sum(b)
	return base64.StdEncoding.EncodeToString(s[:]), hex.EncodeToString(s[:])
}

var md5Re = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)

// objectFromHeader 从 HEAD / GET 响应头取元数据。
func objectFromHeader(key string, h http.Header, size int64) objfs.Object {
	o := objfs.Object{Key: key, Size: size, ETag: strings.Trim(h.Get("ETag"), `"`), ContentType: h.Get("Content-Type"),
		StorageClass: h.Get("x-oss-storage-class")}
	o.ModTime, _ = http.ParseTime(h.Get("Last-Modified"))
	if cm := h.Get("Content-MD5"); cm != "" {
		if raw, err := base64.StdEncoding.DecodeString(cm); err == nil && len(raw) == 16 {
			o.MD5 = hex.EncodeToString(raw)
		}
	}
	typ := h.Get("x-oss-object-type")
	sse := strings.ToLower(h.Get("x-oss-server-side-encryption"))
	if o.MD5 == "" && (typ == "" || typ == "Normal") && (sse == "" || sse == "aes256") && md5Re.MatchString(o.ETag) {
		o.MD5 = strings.ToLower(o.ETag)
	}
	if v := h.Get("x-oss-hash-crc64ecma"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			o.CRC64 = fmt.Sprintf("%016x", n)
		}
	}
	return o
}

// ---------------- objfs.Backend ----------------

func (b *backend) Head(ctx context.Context, key string) (objfs.Object, error) {
	resp, err := b.do(ctx, http.MethodHead, key, nil, nil, nil)
	if err != nil {
		return objfs.Object{}, b.err(ctx, err)
	}
	resp.Body.Close()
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
			hdr.Set("Range", fmt.Sprintf("bytes=%d-", off))
		} else {
			hdr.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+n-1))
		}
		// 按标准行为处理越界区间（返回 416），不要整个对象。
		hdr.Set("x-oss-range-behavior", "standard")
	}
	resp, err := b.do(ctx, http.MethodGet, key, nil, hdr, nil)
	if err != nil {
		return nil, objfs.GetInfo{}, b.err(ctx, err)
	}
	info := objfs.GetInfo{Length: resp.ContentLength, Object: objectFromHeader(key, resp.Header, -1)}
	if cr := resp.Header.Get("Content-Range"); resp.StatusCode == http.StatusPartialContent && cr != "" {
		info.Ranged = true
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

func (b *backend) putHeader(ct string) http.Header {
	h := http.Header{}
	if ct == "" {
		ct = "application/octet-stream"
	}
	h.Set("Content-Type", ct)
	if b.storageClass != "" {
		h.Set("x-oss-storage-class", b.storageClass)
	}
	return h
}

func (b *backend) Put(ctx context.Context, key string, body *objfs.Body, opt objfs.PutOptions) (objfs.Object, error) {
	h := b.putHeader(opt.ContentType)
	b64, hx, err := bodyMD5(body)
	if err != nil {
		return objfs.Object{}, err
	}
	h.Set("Content-MD5", b64)
	resp, err := b.do(ctx, http.MethodPut, key, nil, h, body)
	if err != nil {
		return objfs.Object{}, b.err(ctx, err)
	}
	resp.Body.Close()
	o := objfs.Object{Key: key, Size: body.Size(), ETag: strings.Trim(resp.Header.Get("ETag"), `"`), ContentType: opt.ContentType,
		StorageClass: b.storageClass, MD5: hx}
	if v := resp.Header.Get("x-oss-hash-crc64ecma"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			o.CRC64 = fmt.Sprintf("%016x", n)
		}
	}
	return o, nil
}

type listResult struct {
	IsTruncated  bool   `xml:"IsTruncated"`
	EncodingType string `xml:"EncodingType"`
	Contents     []struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
		ETag         string `xml:"ETag"`
		Size         int64  `xml:"Size"`
		StorageClass string `xml:"StorageClass"`
		Type         string `xml:"Type"`
	} `xml:"Contents"`
	CommonPrefixes []struct {
		Prefix string `xml:"Prefix"`
	} `xml:"CommonPrefixes"`
}

func (b *backend) List(ctx context.Context, prefix string, recursive bool, startAfter string, maxKeys int) ([]objfs.ListItem, bool, error) {
	if maxKeys <= 0 || maxKeys > 1000 {
		maxKeys = 1000
	}
	q := url.Values{"list-type": {"2"}, "max-keys": {strconv.Itoa(maxKeys)}, "encoding-type": {"url"}}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	if !recursive {
		q.Set("delimiter", "/")
	}
	if startAfter != "" {
		q.Set("start-after", startAfter)
	}
	resp, err := b.do(ctx, http.MethodGet, "", q, nil, nil)
	if err != nil {
		return nil, false, b.err(ctx, err)
	}
	var res listResult
	derr := xml.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&res)
	resp.Body.Close()
	if derr != nil {
		return nil, false, vfs.Errorf(label, "", vfs.ErrUnavailable, "阿里云 OSS 返回的列表无法解析")
	}
	dec := func(s string) (string, bool) {
		if res.EncodingType != "url" {
			return s, true
		}
		v, err := url.QueryUnescape(s)
		return v, err == nil && utf8.ValidString(v)
	}
	out := make([]objfs.ListItem, 0, len(res.Contents)+len(res.CommonPrefixes))
	for _, c := range res.Contents {
		k, ok := dec(c.Key)
		if !ok {
			continue
		}
		mt, _ := time.Parse(time.RFC3339Nano, c.LastModified)
		o := objfs.Object{Key: k, Size: c.Size, ModTime: mt, ETag: strings.Trim(c.ETag, `"`), StorageClass: c.StorageClass}
		if (c.Type == "" || c.Type == "Normal") && md5Re.MatchString(o.ETag) {
			o.MD5 = strings.ToLower(o.ETag)
		}
		out = append(out, objfs.ListItem{Object: o})
	}
	for _, p := range res.CommonPrefixes {
		k, ok := dec(p.Prefix)
		if !ok {
			continue
		}
		out = append(out, objfs.ListItem{Object: objfs.Object{Key: k}, Prefix: true})
	}
	sortItems(out)
	if len(out) > maxKeys {
		out, res.IsTruncated = out[:maxKeys], true
	}
	return out, res.IsTruncated, nil
}

func sortItems(items []objfs.ListItem) {
	// 插入排序足够（一页最多 1000 项，对象与公共前缀各自已有序）。
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].Key < items[j-1].Key; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

func (b *backend) copySource(key string) string {
	return "/" + b.s.bucket + "/" + uriEncode(key, true)
}

// respError 检查 200 响应体里是不是 <Error>（复制类接口可能先返回 200 再在响应体里报错）。
func respError(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	var oe ossError
	if xml.Unmarshal(data, &oe) == nil && oe.Code != "" && bytes.Contains(data, []byte("<Error>")) {
		oe.status = http.StatusInternalServerError
		return &oe
	}
	return nil
}

func (b *backend) Copy(ctx context.Context, src objfs.Object, dstKey string) error {
	if src.Size > copyPartThreshold {
		return b.copyMultipart(ctx, src, dstKey)
	}
	h := http.Header{}
	h.Set("x-oss-copy-source", b.copySource(src.Key))
	if b.storageClass != "" {
		h.Set("x-oss-storage-class", b.storageClass)
	}
	resp, err := b.do(ctx, http.MethodPut, dstKey, nil, h, objfs.BytesBody(nil, nil))
	if err != nil {
		return b.err(ctx, err)
	}
	return b.err(ctx, respError(resp))
}

// copyMultipart 用 UploadPartCopy 分片复制大对象；合并前目标不可见，失败时放弃。
func (b *backend) copyMultipart(ctx context.Context, src objfs.Object, dstKey string) (err error) {
	id, err := b.InitUpload(ctx, dstKey, objfs.PutOptions{ContentType: src.ContentType})
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			c, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			_ = b.AbortUpload(c, dstKey, id)
		}
	}()
	var parts []objfs.Part
	for n, off := 1, int64(0); off < src.Size; n, off = n+1, off+copyPartSize {
		end := min(off+copyPartSize, src.Size) - 1
		h := http.Header{}
		h.Set("x-oss-copy-source", b.copySource(src.Key))
		h.Set("x-oss-copy-source-range", fmt.Sprintf("bytes=%d-%d", off, end))
		q := url.Values{"partNumber": {strconv.Itoa(n)}, "uploadId": {id}}
		resp, err := b.do(ctx, http.MethodPut, dstKey, q, h, objfs.BytesBody(nil, nil))
		if err != nil {
			return b.err(ctx, err)
		}
		var r struct {
			ETag string `xml:"ETag"`
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if xml.Unmarshal(data, &r) != nil || r.ETag == "" {
			return vfs.Errorf(label, "", vfs.ErrUnavailable, "阿里云 OSS 没有返回分片复制结果")
		}
		parts = append(parts, objfs.Part{Number: n, ETag: strings.Trim(r.ETag, `"`), Size: end - off + 1})
	}
	return b.CompleteUpload(ctx, dstKey, id, parts)
}

func (b *backend) Delete(ctx context.Context, key string) error {
	resp, err := b.do(ctx, http.MethodDelete, key, nil, nil, nil)
	if err != nil {
		e := b.err(ctx, err)
		if errors.Is(e, vfs.ErrNotExist) {
			return nil
		}
		return e
	}
	resp.Body.Close()
	return nil
}

// xmlSafe 判断字符串能否原样放进 XML 1.0。
func xmlSafe(s string) bool {
	for _, r := range s {
		if !(r == 0x09 || r == 0x0A || r == 0x0D || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF)) {
			return false
		}
	}
	return true
}

type deleteReq struct {
	XMLName xml.Name `xml:"Delete"`
	Quiet   bool     `xml:"Quiet"`
	Objects []struct {
		Key string `xml:"Key"`
	} `xml:"Object"`
}

func (b *backend) DeleteBatch(ctx context.Context, keys []string) error {
	var req deleteReq
	req.Quiet = true
	for _, k := range keys {
		if !xmlSafe(k) {
			if err := b.Delete(ctx, k); err != nil {
				return err
			}
			continue
		}
		req.Objects = append(req.Objects, struct {
			Key string `xml:"Key"`
		}{k})
	}
	if len(req.Objects) == 0 {
		return nil
	}
	body, _ := xml.Marshal(req)
	h := http.Header{}
	h.Set("Content-Type", "application/xml")
	b64, _ := md5Sums(body)
	h.Set("Content-MD5", b64)
	resp, err := b.do(ctx, http.MethodPost, "", url.Values{"delete": {""}}, h, objfs.BytesBody(body, nil))
	if err != nil {
		return b.err(ctx, err)
	}
	return b.err(ctx, respError(resp))
}

func (b *backend) InitUpload(ctx context.Context, key string, opt objfs.PutOptions) (string, error) {
	resp, err := b.do(ctx, http.MethodPost, key, url.Values{"uploads": {""}}, b.putHeader(opt.ContentType), objfs.BytesBody(nil, nil))
	if err != nil {
		return "", b.err(ctx, err)
	}
	var r struct {
		UploadID string `xml:"UploadId"`
	}
	derr := xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r)
	resp.Body.Close()
	if derr != nil || r.UploadID == "" {
		return "", vfs.Errorf(label, "", vfs.ErrUnavailable, "阿里云 OSS 返回的分片上传响应无法解析")
	}
	return r.UploadID, nil
}

func (b *backend) UploadPart(ctx context.Context, key, uploadID string, n int, body *objfs.Body) (string, error) {
	h := http.Header{}
	b64, _, err := bodyMD5(body)
	if err != nil {
		return "", err
	}
	h.Set("Content-MD5", b64)
	q := url.Values{"partNumber": {strconv.Itoa(n)}, "uploadId": {uploadID}}
	resp, err := b.do(ctx, http.MethodPut, key, q, h, body)
	if err != nil {
		return "", b.err(ctx, err)
	}
	resp.Body.Close()
	etag := strings.Trim(resp.Header.Get("ETag"), `"`)
	if etag == "" {
		return "", vfs.Errorf(label, "", vfs.ErrUnavailable, "阿里云 OSS 没有返回分片 ETag")
	}
	return etag, nil
}

func (b *backend) ListParts(ctx context.Context, key, uploadID string) ([]objfs.Part, error) {
	var out []objfs.Part
	marker := 0
	for i := 0; i < 100; i++ {
		q := url.Values{"uploadId": {uploadID}, "max-parts": {"1000"}}
		if marker > 0 {
			q.Set("part-number-marker", strconv.Itoa(marker))
		}
		resp, err := b.do(ctx, http.MethodGet, key, q, nil, nil)
		if err != nil {
			return nil, b.err(ctx, err)
		}
		var r struct {
			IsTruncated          bool `xml:"IsTruncated"`
			NextPartNumberMarker int  `xml:"NextPartNumberMarker"`
			Parts                []struct {
				PartNumber int    `xml:"PartNumber"`
				ETag       string `xml:"ETag"`
				Size       int64  `xml:"Size"`
			} `xml:"Part"`
		}
		derr := xml.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&r)
		resp.Body.Close()
		if derr != nil {
			return nil, vfs.Errorf(label, "", vfs.ErrUnavailable, "阿里云 OSS 返回的分片列表无法解析")
		}
		for _, p := range r.Parts {
			out = append(out, objfs.Part{Number: p.PartNumber, ETag: strings.Trim(p.ETag, `"`), Size: p.Size})
		}
		if !r.IsTruncated || r.NextPartNumberMarker <= marker {
			break
		}
		marker = r.NextPartNumberMarker
	}
	return out, nil
}

func (b *backend) CompleteUpload(ctx context.Context, key, uploadID string, parts []objfs.Part) error {
	type part struct {
		PartNumber int    `xml:"PartNumber"`
		ETag       string `xml:"ETag"`
	}
	var c struct {
		XMLName xml.Name `xml:"CompleteMultipartUpload"`
		Parts   []part   `xml:"Part"`
	}
	for _, p := range parts {
		c.Parts = append(c.Parts, part{PartNumber: p.Number, ETag: `"` + p.ETag + `"`})
	}
	body, _ := xml.Marshal(c)
	h := http.Header{}
	h.Set("Content-Type", "application/xml")
	b64, _ := md5Sums(body)
	h.Set("Content-MD5", b64)
	resp, err := b.do(ctx, http.MethodPost, key, url.Values{"uploadId": {uploadID}}, h, objfs.BytesBody(body, nil))
	if err != nil {
		return b.err(ctx, err)
	}
	return b.err(ctx, respError(resp))
}

func (b *backend) AbortUpload(ctx context.Context, key, uploadID string) error {
	resp, err := b.do(ctx, http.MethodDelete, key, url.Values{"uploadId": {uploadID}}, nil, nil)
	if err != nil {
		return b.err(ctx, err)
	}
	resp.Body.Close()
	return nil
}

func (b *backend) Presign(ctx context.Context, key string, expires time.Duration, disposition string) (string, error) {
	q := url.Values{}
	if disposition != "" {
		q.Set("response-content-disposition", disposition)
	}
	return b.objectURL(key, b.s.presignQuery(http.MethodGet, key, q, expires)), nil
}
