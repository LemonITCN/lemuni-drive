package cloud115

// 上传数据走阿里云对象存储（OSS）：115 开放平台下发临时凭据（STS），驱动按 OSS V1 签名分片上传，
// 合并时带上 115 给出的回调，OSS 把回调结果（新文件信息）原样作为合并请求的响应返回。

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/netdisk"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// partSize 是分片大小（测试里调小）。
var partSize int64 = 8 << 20

type ossCred struct {
	Endpoint        string `json:"endpoint"`
	AccessKeyID     string `json:"AccessKeyId"`
	AccessKeySecret string `json:"AccessKeySecret"`
	SecurityToken   string `json:"SecurityToken"`
	Expiration      string `json:"Expiration"`
}

type ossClient struct {
	hc     *http.Client
	cred   ossCred
	bucket string
	object string
	base   string // 对象存储根地址（不含对象名）
}

func escapeObject(k string) string {
	segs := strings.Split(k, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// sign 计算 OSS V1 签名。sub 是参与签名的子资源（如 uploads、partNumber、uploadId），按名字排序。
func (o *ossClient) sign(method, contentMD5, contentType, date string, h http.Header, sub url.Values) string {
	var keys []string
	for k := range h {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-oss-") {
			keys = append(keys, lk)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n%s\n%s\n", method, contentMD5, contentType, date)
	for _, k := range keys {
		fmt.Fprintf(&b, "%s:%s\n", k, strings.TrimSpace(h.Get(k)))
	}
	b.WriteString("/" + o.bucket + "/" + o.object)
	if len(sub) > 0 {
		var sk []string
		for k := range sub {
			sk = append(sk, k)
		}
		sort.Strings(sk)
		for i, k := range sk {
			if i == 0 {
				b.WriteString("?")
			} else {
				b.WriteString("&")
			}
			b.WriteString(k)
			if v := sub.Get(k); v != "" {
				b.WriteString("=" + v)
			}
		}
	}
	mac := hmac.New(sha1.New, []byte(o.cred.AccessKeySecret))
	mac.Write([]byte(b.String()))
	return "OSS " + o.cred.AccessKeyID + ":" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// do 发送一个签名请求，返回状态码、响应头与响应体（最多 1 MiB）。
func (o *ossClient) do(ctx context.Context, method string, sub url.Values, body io.Reader, size int64, extra http.Header) (int, http.Header, []byte, error) {
	u := o.base + "/" + escapeObject(o.object)
	if len(sub) > 0 {
		var parts []string
		var ks []string
		for k := range sub {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		for _, k := range ks {
			if v := sub.Get(k); v != "" {
				parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
			} else {
				parts = append(parts, url.QueryEscape(k))
			}
		}
		u += "?" + strings.Join(parts, "&")
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return 0, nil, nil, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s返回的上传地址不正确", name)
	}
	if body != nil {
		req.ContentLength = size
	}
	for k, vs := range extra {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	date := time.Now().UTC().Format(http.TimeFormat)
	req.Header.Set("Date", date)
	if o.cred.SecurityToken != "" {
		req.Header.Set("x-oss-security-token", o.cred.SecurityToken)
	}
	req.Header.Set("Authorization", o.sign(method, req.Header.Get("Content-MD5"), req.Header.Get("Content-Type"), date, req.Header, sub))
	resp, err := o.hc.Do(req)
	if err != nil {
		return 0, nil, nil, netdisk.NetErr("put", "", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, resp.Header, b, nil
}

// multipartUpload 分片上传并带回调合并，返回回调结果（115 的 JSON）。
func (o *ossClient) multipartUpload(ctx context.Context, u *netdisk.Upload, callback, callbackVar string) ([]byte, error) {
	st, _, body, err := o.do(ctx, http.MethodPost, url.Values{"uploads": {""}}, nil, 0, nil)
	if err != nil {
		return nil, err
	}
	var init struct {
		UploadID string `xml:"UploadId"`
	}
	if st != http.StatusOK || xml.Unmarshal(body, &init) != nil || init.UploadID == "" {
		return nil, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s：初始化分片上传失败（HTTP %d）", name, st)
	}
	abort := func() {
		_, _, _, _ = o.do(context.WithoutCancel(ctx), http.MethodDelete, url.Values{"uploadId": {init.UploadID}}, nil, 0, nil)
	}
	var etags []string
	var sent int64
	for n, off := 1, int64(0); ; n, off = n+1, off+partSize {
		size := min(partSize, u.Size-off)
		etag, err := o.putPart(ctx, init.UploadID, n, u.Section(off, size), size)
		if err != nil {
			abort()
			return nil, err
		}
		etags = append(etags, etag)
		sent += size
		u.Report(sent)
		if off+size >= u.Size {
			break
		}
	}
	var x strings.Builder
	x.WriteString("<CompleteMultipartUpload>")
	for i, e := range etags {
		fmt.Fprintf(&x, "<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", i+1, e)
	}
	x.WriteString("</CompleteMultipartUpload>")
	h := http.Header{}
	h.Set("Content-Type", "application/xml")
	h.Set("x-oss-callback", base64.StdEncoding.EncodeToString([]byte(callback)))
	if callbackVar != "" {
		h.Set("x-oss-callback-var", base64.StdEncoding.EncodeToString([]byte(callbackVar)))
	}
	xb := []byte(x.String())
	st, _, body, err = o.do(ctx, http.MethodPost, url.Values{"uploadId": {init.UploadID}}, bytes.NewReader(xb), int64(len(xb)), h)
	if err != nil {
		abort()
		return nil, err
	}
	if st != http.StatusOK {
		abort()
		if st == 203 {
			return nil, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s：上传回调失败", name)
		}
		return nil, vfs.Errorf("put", "", vfs.ErrUnavailable, "%s：合并分片失败（HTTP %d）", name, st)
	}
	return body, nil
}

func (o *ossClient) putPart(ctx context.Context, uploadID string, n int, r *io.SectionReader, size int64) (string, error) {
	for attempt := 0; ; attempt++ {
		if _, err := r.Seek(0, io.SeekStart); err != nil {
			return "", vfs.Errorf("put", "", vfs.ErrUnavailable, "读取暂存数据失败")
		}
		st, h, _, err := o.do(ctx, http.MethodPut, url.Values{"partNumber": {fmt.Sprint(n)}, "uploadId": {uploadID}}, r, size, nil)
		if err == nil && st == http.StatusOK && h.Get("ETag") != "" {
			return h.Get("ETag"), nil
		}
		if attempt < 2 && ctx.Err() == nil && (err != nil || st >= 500 || st == http.StatusTooManyRequests) {
			if netdisk.Backoff(ctx, attempt, 0) != nil {
				return "", netdisk.NetErr("put", "", ctx.Err())
			}
			continue
		}
		if err != nil {
			return "", err
		}
		return "", vfs.Errorf("put", "", vfs.ErrUnavailable, "%s：上传分片失败（HTTP %d）", name, st)
	}
}
