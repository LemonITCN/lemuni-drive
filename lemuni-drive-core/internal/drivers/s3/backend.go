package s3

// 基于 minio-go 的 S3 兼容后端（腾讯云 COS 也用它）。改编自 Lemi（MIT，同作者）lemi-service/internal/backup/target/s3.go。
//
// 写入走 minio.Core 的底层接口（单次 PUT、分片上传），数据在内存里、带 Content-MD5，minio-go 自带的重试可以重放请求体；
// 签名用 UNSIGNED-PAYLOAD（不用 aws-chunked，兼容性最好），明文 http 端点改为签名整个请求体的 SHA-256。
// 列表用 minio.Client.ListObjects（带 ctx，可取消），起点用 StartAfter，由 objfs 负责分页游标。

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// BackendOptions 是 S3 兼容后端的参数。
type BackendOptions struct {
	Label     string // 给人看的名字：S3 / 腾讯云 COS
	Endpoint  string // host[:port]
	Secure    bool
	Region    string
	Bucket    string
	AccessKey string
	SecretKey string
	PathStyle bool
	// ListV1 用 ListObjects V1（腾讯云 COS 等不完整支持 V2 的实现）。
	ListV1       bool
	StorageClass string
	// Transport 必须来自 vfs.Deps.HTTPClient（出站防护）。
	Transport http.RoundTripper
	// MaxRetries 是 minio-go 的重试次数（默认 5）。
	MaxRetries int
}

// Backend 实现 objfs.Backend。
type Backend struct {
	o    BackendOptions
	cli  *minio.Client
	core minio.Core
}

// NewBackend 创建后端（不连网）。
func NewBackend(o BackendOptions) (*Backend, error) {
	lookup := minio.BucketLookupDNS
	if o.PathStyle {
		lookup = minio.BucketLookupPath
	}
	if o.MaxRetries <= 0 {
		o.MaxRetries = 5
	}
	if o.Transport == nil {
		o.Transport = http.DefaultTransport
	}
	cli, err := minio.New(o.Endpoint, &minio.Options{
		Creds:        credentials.NewStaticV4(o.AccessKey, o.SecretKey, ""),
		Secure:       o.Secure,
		Region:       o.Region,
		BucketLookup: lookup,
		Transport:    o.Transport,
		// 不开尾随校验头：COS、OBS 等兼容实现不一定支持 aws-chunked 尾随校验。
		TrailingHeaders: false,
		MaxRetries:      o.MaxRetries,
	})
	if err != nil {
		return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "%s 配置不正确：服务地址无法解析", o.Label)
	}
	return &Backend{o: o, cli: cli, core: minio.Core{Client: cli}}, nil
}

// Classify 把 minio-go 或服务端返回的错误（minio.ErrorResponse）归类为 vfs 错误，说明里不含密钥与请求地址
// （账号型驱动列存储桶、建存储桶时用）。
func (b *Backend) Classify(ctx context.Context, err error) error { return b.err(ctx, err) }

// Client 返回底层 minio-go 客户端（账号型驱动查地域、建存储桶用）。
func (b *Backend) Client() *minio.Client { return b.cli }

// ---------------- 错误 ----------------

func (b *Backend) err(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var er minio.ErrorResponse
	if errors.As(err, &er) {
		return b.respErr(er)
	}
	return &vfs.Error{Op: b.o.Label, Kind: vfs.ErrUnavailable, Message: "连接 " + b.o.Label + " 失败：" + netErrText(err), Err: stripURL(err)}
}

func (b *Backend) respErr(er minio.ErrorResponse) error {
	mk := func(kind error, msg string) error {
		return &vfs.Error{Op: b.o.Label, Kind: kind, Message: msg}
	}
	switch er.Code {
	case "NoSuchKey", "NotFound", "NoSuchUpload":
		return mk(vfs.ErrNotExist, "对象不存在")
	case "NoSuchBucket":
		return mk(vfs.ErrInvalidConfig, fmt.Sprintf("存储桶「%s」不存在，请检查存储桶名称、地域与服务地址", b.o.Bucket))
	case "InvalidAccessKeyId":
		return mk(vfs.ErrAuthExpired, "Access Key 不存在或已停用")
	case "SignatureDoesNotMatch":
		return mk(vfs.ErrAuthExpired, "Secret Key 不正确")
	case "ExpiredToken", "InvalidToken", "TokenRefreshRequired":
		return mk(vfs.ErrAuthExpired, "访问凭据已过期")
	case "AccessDenied", "AllAccessDisabled", "AccountProblem":
		return mk(vfs.ErrPermission, "没有权限，请检查密钥对该存储桶的读写授权")
	case "RequestTimeTooSkewed":
		return mk(vfs.ErrInvalidConfig, "本机时间与服务器相差太大，请校准系统时间")
	case "AuthorizationHeaderMalformed", "AuthorizationQueryParametersError":
		return mk(vfs.ErrInvalidConfig, "地域（region）填写不正确")
	case "PermanentRedirect", "TemporaryRedirect":
		return mk(vfs.ErrInvalidConfig, "服务地址与存储桶所在地域不一致，请检查地域与服务地址")
	case "InvalidRange":
		return &vfs.Error{Op: b.o.Label, Kind: nil, Message: "请求的区间超出文件大小", Err: objfs.ErrRangeNotSatisfiable}
	case "EntityTooLarge":
		return mk(vfs.ErrTooLarge, "文件超过服务端允许的大小")
	case "QuotaExceeded", "StorageQuotaExceeded":
		return mk(vfs.ErrQuotaExceeded, "存储空间已满")
	case "SlowDown", "TooManyRequests", "RequestLimitExceeded", "Throttling":
		return &vfs.Error{Op: b.o.Label, Kind: vfs.ErrRateLimited, Message: "请求太频繁，被服务端限流", Retry: 5 * time.Second}
	case "BadDigest", "InvalidDigest", "XAmzContentSHA256Mismatch":
		return mk(vfs.ErrUnavailable, "数据在传输中损坏，请重试")
	case "PreconditionFailed":
		return mk(vfs.ErrConflict, "前置条件不满足（对象已被修改）")
	}
	switch {
	case er.StatusCode == http.StatusNotFound:
		return mk(vfs.ErrNotExist, "对象不存在")
	case er.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		return &vfs.Error{Op: b.o.Label, Message: "请求的区间超出文件大小", Err: objfs.ErrRangeNotSatisfiable}
	case er.StatusCode == http.StatusForbidden:
		return mk(vfs.ErrPermission, "没有权限："+safeMsg(er))
	case er.StatusCode == http.StatusTooManyRequests:
		return &vfs.Error{Op: b.o.Label, Kind: vfs.ErrRateLimited, Message: "请求太频繁，被服务端限流", Retry: 5 * time.Second}
	case er.StatusCode >= 500:
		return &vfs.Error{Op: b.o.Label, Kind: vfs.ErrUnavailable, Message: "服务端暂时不可用：" + safeMsg(er), Retry: 5 * time.Second}
	}
	return mk(nil, safeMsg(er))
}

// safeMsg 取服务端错误说明（不含请求地址、签名）。
func safeMsg(er minio.ErrorResponse) string {
	msg := er.Message
	if msg == "" {
		msg = er.Code
	}
	if msg == "" {
		msg = http.StatusText(er.StatusCode)
	}
	if len(msg) > 300 {
		msg = msg[:300]
	}
	return msg
}

// stripURL 去掉 *url.Error 里的地址（预签名地址里有签名，普通地址里有桶名和键，都不必出现在错误里）。
func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// netErrText 把网络错误转成人能看懂的说明。
func netErrText(err error) string {
	err = stripURL(err)
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "域名解析失败，请检查服务地址"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return "无法连接服务器，请检查地址、端口和网络：" + opErr.Err.Error()
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "网络超时"
	}
	msg := err.Error()
	if strings.Contains(msg, "certificate") || strings.Contains(msg, "x509") {
		return "TLS 证书校验失败：" + msg
	}
	return msg
}

// ---------------- 对象 ----------------

var md5Re = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)

// etagMD5 判断 ETag 是否就是内容 MD5：32 位十六进制、不是分片上传、没有用 KMS / 客户自带密钥加密。
func etagMD5(etag string, h http.Header) string {
	etag = strings.Trim(etag, `"`)
	if !md5Re.MatchString(etag) {
		return ""
	}
	if h != nil {
		if sse := strings.ToLower(h.Get("X-Amz-Server-Side-Encryption")); sse != "" && sse != "aes256" {
			return ""
		}
		if h.Get("X-Amz-Server-Side-Encryption-Customer-Algorithm") != "" {
			return ""
		}
		if sse := strings.ToLower(h.Get("X-Cos-Server-Side-Encryption")); sse != "" && sse != "aes256" {
			return ""
		}
	}
	return strings.ToLower(etag)
}

func crc64Hex(h http.Header) string {
	for _, k := range []string{"X-Cos-Hash-Crc64ecma", "X-Amz-Checksum-Crc64nvme-Ecma"} {
		if v := h.Get(k); v != "" {
			if n, err := strconv.ParseUint(v, 10, 64); err == nil {
				return fmt.Sprintf("%016x", n)
			}
		}
	}
	return ""
}

func toObject(oi minio.ObjectInfo, h http.Header) objfs.Object {
	if h == nil {
		h = oi.Metadata
	}
	o := objfs.Object{Key: oi.Key, Size: oi.Size, ModTime: oi.LastModified, ETag: strings.Trim(oi.ETag, `"`),
		StorageClass: oi.StorageClass, ContentType: oi.ContentType}
	o.MD5 = etagMD5(o.ETag, h)
	if h != nil {
		o.CRC64 = crc64Hex(h)
		if o.StorageClass == "" {
			o.StorageClass = h.Get("X-Amz-Storage-Class")
		}
	}
	return o
}

// Head 见 objfs.Backend。
func (b *Backend) Head(ctx context.Context, key string) (objfs.Object, error) {
	oi, err := b.cli.StatObject(ctx, b.o.Bucket, key, minio.StatObjectOptions{})
	if err != nil {
		return objfs.Object{}, b.err(ctx, err)
	}
	return toObject(oi, nil), nil
}

// Get 见 objfs.Backend。
func (b *Backend) Get(ctx context.Context, key string, off, n int64) (io.ReadCloser, objfs.GetInfo, error) {
	var opts minio.GetObjectOptions
	if off > 0 || n >= 0 {
		var err error
		switch {
		case n < 0:
			err = opts.SetRange(off, 0)
		default:
			err = opts.SetRange(off, off+n-1)
		}
		if err != nil {
			return nil, objfs.GetInfo{}, vfs.Errorf(b.o.Label, "", vfs.ErrInvalidPath, "读取区间不正确")
		}
	}
	rc, oi, h, err := b.core.GetObject(ctx, b.o.Bucket, key, opts)
	if err != nil {
		return nil, objfs.GetInfo{}, b.err(ctx, err)
	}
	info := objfs.GetInfo{Length: oi.Size, Object: toObject(oi, h)}
	info.Object.Size = -1
	if cr := h.Get("Content-Range"); cr != "" {
		info.Ranged = true
		if i := strings.LastIndexByte(cr, '/'); i >= 0 {
			if t, perr := strconv.ParseInt(cr[i+1:], 10, 64); perr == nil {
				info.Object.Size = t
			}
		}
	} else {
		info.Object.Size = oi.Size
	}
	return rc, info, nil
}

func (b *Backend) putOpts(ct string) minio.PutObjectOptions {
	return minio.PutObjectOptions{ContentType: ct, StorageClass: b.o.StorageClass, DisableContentSha256: true}
}

// bodySums 返回 Content-MD5 与（明文 http 时）请求体 SHA-256。
func (b *Backend) bodySums(body *objfs.Body) (md5b64, md5hex, sha string, err error) {
	m, s := md5.New(), sha256.New()
	hs := []hash.Hash{m}
	if !b.o.Secure {
		hs = append(hs, s)
	}
	if err = body.Sum(hs...); err != nil {
		return "", "", "", objfs.SourceErr(err)
	}
	sum := m.Sum(nil)
	md5b64, md5hex = base64.StdEncoding.EncodeToString(sum), hex.EncodeToString(sum)
	if !b.o.Secure {
		sha = hex.EncodeToString(s.Sum(nil))
	}
	return
}

// Put 见 objfs.Backend。
func (b *Backend) Put(ctx context.Context, key string, body *objfs.Body, opt objfs.PutOptions) (objfs.Object, error) {
	md5b64, md5hex, sha, err := b.bodySums(body)
	if err != nil {
		return objfs.Object{}, err
	}
	info, err := b.core.PutObject(ctx, b.o.Bucket, key, body.Reader(), body.Size(), md5b64, sha, b.putOpts(opt.ContentType))
	if err != nil {
		return objfs.Object{}, b.err(ctx, err)
	}
	o := objfs.Object{Key: key, Size: body.Size(), ModTime: info.LastModified, ETag: info.ETag, ContentType: opt.ContentType,
		StorageClass: b.o.StorageClass}
	if strings.EqualFold(strings.Trim(info.ETag, `"`), md5hex) {
		o.MD5 = md5hex
	}
	return o, nil
}

// List 见 objfs.Backend。每次调用对应服务端的一页（max-keys = max），对象与公共前缀合并后按键排序。
// minio.Core 的列表接口不带 ctx：放在协程里执行，ctx 取消时立即返回（请求本身由传输层超时收尾）。
func (b *Backend) List(ctx context.Context, prefix string, recursive bool, startAfter string, max int) ([]objfs.ListItem, bool, error) {
	if max <= 0 || max > 1000 {
		max = 1000
	}
	delim := "/"
	if recursive {
		delim = ""
	}
	type result struct {
		objs     []minio.ObjectInfo
		prefixes []string
		more     bool
		err      error
	}
	ch := make(chan result, 1)
	go func() {
		var r result
		if b.o.ListV1 {
			res, err := b.core.ListObjects(b.o.Bucket, prefix, startAfter, delim, max)
			r.err, r.objs, r.more = err, res.Contents, res.IsTruncated
			for _, cp := range res.CommonPrefixes {
				r.prefixes = append(r.prefixes, cp.Prefix)
			}
		} else {
			res, err := b.core.ListObjectsV2(b.o.Bucket, prefix, startAfter, "", delim, max)
			r.err, r.objs, r.more = err, res.Contents, res.IsTruncated
			for _, cp := range res.CommonPrefixes {
				r.prefixes = append(r.prefixes, cp.Prefix)
			}
		}
		ch <- r
	}()
	var r result
	select {
	case r = <-ch:
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	if r.err != nil {
		return nil, false, b.err(ctx, r.err)
	}
	out := make([]objfs.ListItem, 0, len(r.objs)+len(r.prefixes))
	for _, oi := range r.objs {
		out = append(out, objfs.ListItem{Object: toObject(oi, nil)})
	}
	for _, p := range r.prefixes {
		out = append(out, objfs.ListItem{Object: objfs.Object{Key: p, Size: 0}, Prefix: true})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	if len(out) > max {
		out, r.more = out[:max], true
	}
	return out, r.more, nil
}

// Copy 见 objfs.Backend：5 GiB 以内用一次 CopyObject，更大的用分片复制（ComposeObject）。
func (b *Backend) Copy(ctx context.Context, src objfs.Object, dstKey string) error {
	if src.Size > 5<<30 {
		_, err := b.cli.ComposeObject(ctx, minio.CopyDestOptions{Bucket: b.o.Bucket, Object: dstKey},
			minio.CopySrcOptions{Bucket: b.o.Bucket, Object: src.Key})
		return b.err(ctx, err)
	}
	dst := minio.PutObjectOptions{}
	if b.o.StorageClass != "" {
		dst.StorageClass = b.o.StorageClass
	}
	_, err := b.core.CopyObject(ctx, b.o.Bucket, src.Key, b.o.Bucket, dstKey, nil, minio.CopySrcOptions{Bucket: b.o.Bucket, Object: src.Key}, dst)
	return b.err(ctx, err)
}

// Delete 见 objfs.Backend。
func (b *Backend) Delete(ctx context.Context, key string) error {
	err := b.cli.RemoveObject(ctx, b.o.Bucket, key, minio.RemoveObjectOptions{})
	if err != nil {
		e := b.err(ctx, err)
		if errors.Is(e, vfs.ErrNotExist) {
			return nil
		}
		return e
	}
	return nil
}

// DeleteBatch 见 objfs.Backend。
func (b *Backend) DeleteBatch(ctx context.Context, keys []string) error {
	ch := make(chan minio.ObjectInfo, len(keys))
	for _, k := range keys {
		ch <- minio.ObjectInfo{Key: k}
	}
	close(ch)
	var first error
	for e := range b.cli.RemoveObjects(ctx, b.o.Bucket, ch, minio.RemoveObjectsOptions{}) {
		if e.Err == nil {
			continue
		}
		be := b.err(ctx, e.Err)
		if errors.Is(be, vfs.ErrNotExist) {
			continue
		}
		if first == nil {
			first = be
		}
	}
	return first
}

// InitUpload 见 objfs.Backend。
func (b *Backend) InitUpload(ctx context.Context, key string, opt objfs.PutOptions) (string, error) {
	id, err := b.core.NewMultipartUpload(ctx, b.o.Bucket, key, b.putOpts(opt.ContentType))
	if err != nil {
		return "", b.err(ctx, err)
	}
	return id, nil
}

// UploadPart 见 objfs.Backend。
func (b *Backend) UploadPart(ctx context.Context, key, uploadID string, n int, body *objfs.Body) (string, error) {
	md5b64, _, sha, err := b.bodySums(body)
	if err != nil {
		return "", err
	}
	part, err := b.core.PutObjectPart(ctx, b.o.Bucket, key, uploadID, n, body.Reader(), body.Size(),
		minio.PutObjectPartOptions{Md5Base64: md5b64, Sha256Hex: sha, DisableContentSha256: true})
	if err != nil {
		return "", b.err(ctx, err)
	}
	if part.ETag == "" {
		return "", vfs.Errorf(b.o.Label, "", vfs.ErrUnavailable, "服务端没有返回分片 ETag")
	}
	return part.ETag, nil
}

// ListParts 见 objfs.Backend。
func (b *Backend) ListParts(ctx context.Context, key, uploadID string) ([]objfs.Part, error) {
	var out []objfs.Part
	marker := 0
	for i := 0; i < 100; i++ {
		res, err := b.core.ListObjectParts(ctx, b.o.Bucket, key, uploadID, marker, 1000)
		if err != nil {
			return nil, b.err(ctx, err)
		}
		for _, p := range res.ObjectParts {
			out = append(out, objfs.Part{Number: p.PartNumber, ETag: p.ETag, Size: p.Size})
		}
		if !res.IsTruncated || res.NextPartNumberMarker <= marker {
			return out, nil
		}
		marker = res.NextPartNumberMarker
	}
	return out, nil
}

// CompleteUpload 见 objfs.Backend。
func (b *Backend) CompleteUpload(ctx context.Context, key, uploadID string, parts []objfs.Part) error {
	cp := make([]minio.CompletePart, len(parts))
	for i, p := range parts {
		cp[i] = minio.CompletePart{PartNumber: p.Number, ETag: p.ETag}
	}
	_, err := b.core.CompleteMultipartUpload(ctx, b.o.Bucket, key, uploadID, cp, minio.PutObjectOptions{})
	return b.err(ctx, err)
}

// AbortUpload 见 objfs.Backend。
func (b *Backend) AbortUpload(ctx context.Context, key, uploadID string) error {
	return b.err(ctx, b.core.AbortMultipartUpload(ctx, b.o.Bucket, key, uploadID))
}

// Presign 见 objfs.Backend。
func (b *Backend) Presign(ctx context.Context, key string, expires time.Duration, disposition string) (string, error) {
	q := url.Values{}
	if disposition != "" {
		q.Set("response-content-disposition", disposition)
	}
	u, err := b.cli.PresignedGetObject(ctx, b.o.Bucket, key, expires, q)
	if err != nil {
		return "", b.err(ctx, err)
	}
	return u.String(), nil
}
