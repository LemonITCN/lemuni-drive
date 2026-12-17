package oss

// 账号级接口（oss_account 驱动用，internal/drivers/ossaccount）：ListBuckets（GetService）、按存储桶打开、PutBucket。
// 依据阿里云文档「ListBuckets（GetService）」「PutBucket」（2026-12 查证）：
//   - ListBuckets：GET / 发到任一地域的服务域名（如 oss-cn-hangzhou.aliyuncs.com），返回账号下全部地域的存储桶，
//     每个桶带 Location（oss-cn-hangzhou）、Region（cn-hangzhou）、ExtranetEndpoint、IntranetEndpoint、StorageClass、CreationDate；
//     prefix / marker / max-keys（1~1000）翻页，IsTruncated + NextMarker；
//   - V4 签名的规范 URI 在服务级请求里是 "/"（没有存储桶）。

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// BucketInfo 是 ListBuckets 返回的一个存储桶。
type BucketInfo struct {
	Name             string
	Region           string // 通用地域 ID，如 cn-hangzhou（没有时由 Location 去掉 oss- 得到）
	StorageClass     string
	ExtranetEndpoint string // 如 oss-cn-hangzhou.aliyuncs.com
	IntranetEndpoint string // 如 oss-cn-hangzhou-internal.aliyuncs.com
	Created          time.Time
}

// Account 是用一对 AccessKey 访问账号级接口的客户端。
type Account struct {
	AccessKeyID     string
	AccessKeySecret string
	// Client 必须来自 vfs.Deps.HTTPClient（出站防护）。
	Client *http.Client
	// Region 是服务域名所在地域（签名用），默认 cn-hangzhou。
	Region string
	// Scheme / Host 是服务域名，默认 https://oss-<Region>.aliyuncs.com。
	Scheme, Host string
	// Now 用于测试。
	Now func() time.Time
	// LinkDomains 是手填的访问域名（每个存储桶都可选），见 objfs.ParseLinkDomains。
	LinkDomains []vfs.LinkDomain
}

func (a *Account) now() func() time.Time {
	if a.Now != nil {
		return a.Now
	}
	return time.Now
}

func (a *Account) service() *backend {
	region := a.Region
	if region == "" {
		region = "cn-hangzhou"
	}
	scheme, host := a.Scheme, a.Host
	if host == "" {
		scheme, host = "https", "oss-"+region+".aliyuncs.com"
	}
	if scheme == "" {
		scheme = "https"
	}
	return &backend{s: signer{ak: a.AccessKeyID, sk: a.AccessKeySecret, region: region, now: a.now()}, scheme: scheme, host: host, client: a.Client}
}

type listBucketsResult struct {
	IsTruncated bool   `xml:"IsTruncated"`
	NextMarker  string `xml:"NextMarker"`
	Owner       struct {
		ID          string `xml:"ID"`
		DisplayName string `xml:"DisplayName"`
	} `xml:"Owner"`
	Buckets []struct {
		Name             string `xml:"Name"`
		Location         string `xml:"Location"`
		Region           string `xml:"Region"`
		StorageClass     string `xml:"StorageClass"`
		ExtranetEndpoint string `xml:"ExtranetEndpoint"`
		IntranetEndpoint string `xml:"IntranetEndpoint"`
		CreationDate     string `xml:"CreationDate"`
	} `xml:"Buckets>Bucket"`
}

// ListBuckets 列出账号下全部存储桶（自动翻页），并返回账号 ID（Owner.ID，没有时用 DisplayName）。
func (a *Account) ListBuckets(ctx context.Context) ([]BucketInfo, string, error) {
	b := a.service()
	var out []BucketInfo
	owner, marker := "", ""
	for page := 0; page < 100; page++ {
		q := url.Values{"max-keys": {"1000"}}
		if marker != "" {
			q.Set("marker", marker)
		}
		resp, err := b.do(ctx, http.MethodGet, "", q, nil, nil)
		if err != nil {
			return nil, "", b.err(ctx, err)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if err != nil {
			return nil, "", b.err(ctx, err)
		}
		var r listBucketsResult
		if err := xml.Unmarshal(data, &r); err != nil {
			return nil, "", &vfs.Error{Op: label, Kind: vfs.ErrUnavailable, Message: "阿里云 OSS 返回的存储桶列表无法解析"}
		}
		if owner == "" {
			owner = r.Owner.ID
			if owner == "" {
				owner = r.Owner.DisplayName
			}
		}
		for _, x := range r.Buckets {
			ct, _ := time.Parse(time.RFC3339, x.CreationDate)
			region := x.Region
			if region == "" {
				region = strings.TrimPrefix(x.Location, "oss-")
			}
			out = append(out, BucketInfo{Name: x.Name, Region: region, StorageClass: x.StorageClass,
				ExtranetEndpoint: x.ExtranetEndpoint, IntranetEndpoint: x.IntranetEndpoint, Created: ct})
		}
		if !r.IsTruncated || r.NextMarker == "" || r.NextMarker == marker {
			break
		}
		marker = r.NextMarker
	}
	return out, owner, nil
}

// validEndpoint 只接受阿里云官方的 OSS 服务域名（列表里返回的地址不可信时不拿去发带签名的请求）。
func validEndpoint(h string) bool {
	h = strings.ToLower(h)
	return strings.HasPrefix(h, "oss-") && strings.HasSuffix(h, ".aliyuncs.com") && !strings.ContainsAny(h, "/@:? ")
}

// BucketHost 返回访问存储桶的 Host：<桶>.<服务域名>；internal 时用内网域名。
func (a *Account) BucketHost(bi BucketInfo, internal bool) (string, error) {
	ep := bi.ExtranetEndpoint
	suffix := ""
	if internal {
		ep, suffix = bi.IntranetEndpoint, "-internal"
	}
	if ep == "" || !validEndpoint(ep) {
		if !regionRe.MatchString(bi.Region) {
			return "", vfs.Errorf("open", "/"+bi.Name, vfs.ErrUnavailable, "存储桶「%s」的地域「%s」无法识别", bi.Name, bi.Region)
		}
		ep = "oss-" + bi.Region + suffix + ".aliyuncs.com"
	}
	return bi.Name + "." + ep, nil
}

// OpenBucket 按存储桶所在地域打开（与 oss 驱动的单桶实现相同）。scheme 为空时用 https。
func (a *Account) OpenBucket(bi BucketInfo, scheme, host string) (*objfs.FS, error) {
	if !bucketRe.MatchString(bi.Name) {
		return nil, vfs.Errorf("open", "/"+bi.Name, vfs.ErrInvalidPath, "存储桶名称「%s」不正确", bi.Name)
	}
	if !regionRe.MatchString(bi.Region) {
		return nil, vfs.Errorf("open", "/"+bi.Name, vfs.ErrUnavailable, "存储桶「%s」的地域「%s」无法识别", bi.Name, bi.Region)
	}
	if scheme == "" {
		scheme = "https"
	}
	return open(Config{Region: bi.Region, Bucket: bi.Name, AccessKeyID: a.AccessKeyID, AccessKeySecret: a.AccessKeySecret,
		Scheme: scheme, Host: host, LinkDomains: a.LinkDomains}, a.Client, a.now()), nil
}

// CreateBucket 在 region 新建存储桶（PutBucket，私有读写，存储类型为 storageClass，空为标准存储）。
func (a *Account) CreateBucket(ctx context.Context, name, region, storageClass, scheme, host string) error {
	if !bucketRe.MatchString(name) {
		return vfs.Errorf("mkdir", "/"+name, vfs.ErrInvalidPath, "存储桶名称「%s」不正确：3~63 位小写字母、数字与 -，首尾不能是 -", name)
	}
	if scheme == "" {
		scheme = "https"
	}
	b := &backend{s: signer{ak: a.AccessKeyID, sk: a.AccessKeySecret, region: region, bucket: name, now: a.now()},
		scheme: scheme, host: host, client: a.Client}
	body := []byte{}
	if storageClass != "" {
		body = []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?><CreateBucketConfiguration><StorageClass>" + storageClass +
			"</StorageClass></CreateBucketConfiguration>")
	}
	resp, err := b.do(ctx, http.MethodPut, "", nil, nil, objfs.BytesBody(body, nil))
	if err != nil {
		var oe *ossError
		if errors.As(err, &oe) && oe.Code == "BucketAlreadyExists" {
			return vfs.Errorf("mkdir", "/"+name, vfs.ErrExist, "存储桶名称「%s」已被占用（存储桶名称全局唯一）", name)
		}
		return b.err(ctx, err)
	}
	resp.Body.Close()
	return nil
}
