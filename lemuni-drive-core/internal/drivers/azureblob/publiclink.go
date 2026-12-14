package azureblob

// Azure Blob 的访问链接（docs/spec.md §8.5）：服务 SAS（只读、只这个 blob），不设有效期上限，签名与主机无关，
// 手填域名（自己配的 CDN / 自定义域名，指向存储账户）上也能签名。域名只有默认域名（<账户>.blob.core.windows.net
// 或填写的端点）+ 手填。公共读看容器的公共访问级别（blob / container 为公共）。
// 用 SAS 令牌认证时不能签名（不把用户的令牌放进分享出去的地址），只能生成不带签名的地址。

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3/objfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var (
	_ objfs.PublicBackend     = (*backend)(nil)
	_ objfs.ManualDomainNoter = (*backend)(nil)
)

const (
	sasOnlyNote   = "使用 SAS 令牌认证时不能生成带签名的地址，请在存储设置里改用访问密钥"
	sasOnlyNoteEN = "Signed links need the account key; they are unavailable with SAS token authentication"
)

func (b *backend) defaultDomain() vfs.LinkDomain {
	d := vfs.LinkDomain{Host: strings.ToLower(b.c.Host), Scheme: b.c.Scheme, Kind: vfs.LinkDomainDefault, Signable: len(b.c.Key) > 0, Default: true}
	if !d.Signable {
		d.Note, d.NoteEN = sasOnlyNote, sasOnlyNoteEN
	}
	return d
}

// LinkDomains 见 objfs.PublicBackend。
func (b *backend) LinkDomains(context.Context) ([]vfs.LinkDomain, []string, []string, error) {
	return []vfs.LinkDomain{b.defaultDomain()}, nil, nil, nil
}

// linkPath 是 key 在域名 d 上的路径（编码与未编码）：默认域名带端点里的路径（Azurite 等），
// 手填域名指向存储账户，路径是 /<容器>/<blob>。
func (b *backend) linkPath(d vfs.LinkDomain, key string) (p, esc string) {
	if strings.EqualFold(d.Host, b.c.Host) {
		return b.resource(key)
	}
	return "/" + b.c.Container + "/" + key, "/" + b.c.Container + "/" + uriEncode(key, true)
}

// ObjectURL 见 objfs.PublicBackend。
func (b *backend) ObjectURL(d vfs.LinkDomain, key string) string {
	p, esc := b.linkPath(d, key)
	return (&url.URL{Scheme: d.Scheme, Host: d.Host, Path: p, RawPath: esc}).String()
}

// PresignURL 见 objfs.PublicBackend：服务 SAS。域名是 https 时限定只能用 https 访问。
func (b *backend) PresignURL(_ context.Context, d vfs.LinkDomain, key string, expires time.Duration, disposition string) (string, error) {
	if len(b.c.Key) == 0 {
		return "", &vfs.Error{Op: label, Kind: vfs.ErrInvalidArgument, Message: sasOnlyNote}
	}
	p, esc := b.linkPath(d, key)
	u := &url.URL{Scheme: d.Scheme, Host: d.Host, Path: p, RawPath: esc,
		RawQuery: encodeQuery(b.sasQuery(key, expires, disposition, d.Scheme == "https"))}
	return u.String(), nil
}

// MaxPublicExpiry 见 objfs.PublicBackend：服务 SAS 不设上限。
func (b *backend) MaxPublicExpiry() time.Duration { return 0 }

// ManualSignable 见 objfs.PublicBackend：SAS 与主机无关；用 SAS 令牌认证时不能签名。
func (b *backend) ManualSignable() bool { return len(b.c.Key) > 0 }

// ManualDomainNote 见 objfs.ManualDomainNoter。
func (b *backend) ManualDomainNote() (string, string) { return sasOnlyNote, sasOnlyNoteEN }

// ObjectPublic 见 objfs.PublicBackend：Get Container Properties 的 x-ms-blob-public-access（blob / container 为公共，
// 没有这个头为私有）。没有权限或请求失败时判断不了。存储账户关闭了「允许 Blob 匿名访问」时容器设置不生效，
// 这一点数据面接口查不到。
func (b *backend) ObjectPublic(ctx context.Context, _ string) (*bool, string, error) {
	resp, err := b.do(ctx, http.MethodHead, "", url.Values{"restype": {"container"}}, nil, nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", nil
	}
	resp.Body.Close()
	pub := false
	switch strings.ToLower(resp.Header.Get("x-ms-blob-public-access")) {
	case "blob", "container":
		pub = true
	}
	return &pub, "container_access", nil
}
