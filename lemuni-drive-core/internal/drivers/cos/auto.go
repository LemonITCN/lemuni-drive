package cos

// 访问域名「自动」：读写先走 myqcloud.com，用不了时换 tencentcos.cn。
//
// 2026-12 实测：同一个 COS 入口 IP、8 条连接上传，只换域名，myqcloud.com 约 5.5 MB/s，tencentcos.cn 几乎没有增量（按域名限速）；
// 而 myqcloud.com 在部分网络下返回过期 / 不匹配的证书。两个域名指向同一个存储桶，分片上传的 UploadId 也通用，可以随时换。
//
// SigV4 签名包含主机名，所以换域名要重新签名；在传输层做，minio-go 与上层不用知道。
// 访问链接（给别人用的地址）、内核下载用的预签名地址与列出存储桶不走这里，自动时一律用 tencentcos.cn。

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/minio/minio-go/v7/pkg/signer"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/drivers/s3"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 「访问域名」的取值。
const (
	DomainAuto = "auto"
	domainOld  = "myqcloud.com"
	domainNew  = "tencentcos.cn"
)

const (
	probeTimeout = 10 * time.Second
	// recheckAfter 是换到 tencentcos.cn 后，多久再试一次 myqcloud.com（可能换了网络）。
	recheckAfter = 10 * time.Minute
)

// DomainField 是「访问域名」配置项（cos 与 cos_account 共用）。
func DomainField() vfs.Field {
	return vfs.Field{Key: "domain", Label: "访问域名", LabelEN: "Domain", Type: "select", Default: DomainAuto, Advanced: true, Endpoint: true,
		Options: []vfs.Option{
			{Value: DomainAuto, Label: "自动（推荐）", LabelEN: "Automatic (recommended)"},
			{Value: domainOld, Label: domainOld, LabelEN: domainOld},
			{Value: domainNew, Label: domainNew, LabelEN: domainNew},
		},
		Help: "腾讯云 COS 的访问域名，两个域名访问的是同一个存储桶。自动：上传下载优先用 myqcloud.com（部分网络下明显更快），" +
			"它的证书有问题或连不上时改用 tencentcos.cn。只有网络限定了域名（如内网专线）时才需要指定。",
		HelpEN: "COS access domain; both reach the same bucket. Automatic prefers myqcloud.com for transfers (much faster on some networks) " +
			"and switches to tencentcos.cn when its certificate is invalid or it cannot be reached. Pick one only if your network allows just that domain."}
}

// Domain 返回配置的「访问域名」：myqcloud.com、tencentcos.cn，其余（含未设置）为 DomainAuto。
func Domain(c vfs.Config) string {
	switch d := c.String("domain"); d {
	case domainOld, domainNew:
		return d
	}
	return DomainAuto
}

// FixedDomain 把「自动」换成 tencentcos.cn：访问链接、预签名地址与列出存储桶用。
func FixedDomain(d string) string {
	if d == DomainAuto {
		return domainNew
	}
	return d
}

// firstDomain 是读写先用的域名。
func firstDomain(d string) string {
	if d == DomainAuto {
		return domainOld
	}
	return d
}

// NewDataBackend 创建读写用的后端。host 是不含域名后缀的端点（如 cos.ap-guangzhou），domain 见 Domain。
func NewDataBackend(o s3.BackendOptions, host, domain string) (*s3.Backend, error) {
	o.Endpoint, o.Secure = host+"."+firstDomain(domain), true
	if domain == DomainAuto {
		if o.Transport == nil {
			o.Transport = http.DefaultTransport
		}
		o.Transport = &autoTransport{base: o.Transport, accessKey: o.AccessKey, secretKey: o.SecretKey, now: time.Now}
	}
	return s3.NewBackend(o)
}

// autoTransport 把发往 myqcloud.com 的请求在需要时改发到 tencentcos.cn。每个存储桶一个。
type autoTransport struct {
	base                 http.RoundTripper
	accessKey, secretKey string
	now                  func() time.Time

	mu       sync.Mutex
	oldOK    bool      // myqcloud.com 已确认可用
	newUntil time.Time // 在这之前用 tencentcos.cn
}

// RoundTrip 实现 http.RoundTripper。
func (t *autoTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(req.URL.Host, "."+domainOld) {
		return t.base.RoundTrip(req)
	}
	if t.useNew(req) {
		return t.base.RoundTrip(t.rewrite(req))
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil && isCertErr(err) {
		// 用着用着证书变了（换了网络）：握手没完成，请求没有发出去。没有请求体的直接重发，有的交给上层重试。
		t.mu.Lock()
		t.oldOK, t.newUntil = false, t.now().Add(recheckAfter)
		t.mu.Unlock()
		if req.Body == nil || req.Body == http.NoBody {
			return t.base.RoundTrip(t.rewrite(req))
		}
	}
	return resp, err
}

// useNew 决定这次请求用哪个域名；没有结论时先探测（并发的请求等同一次探测）。
func (t *autoTransport) useNew(req *http.Request) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.oldOK {
		return false
	}
	if t.now().Before(t.newUntil) {
		return true
	}
	err := t.probe(req.Context(), req.URL.Host)
	if err == nil {
		t.oldOK = true
		return false
	}
	// 证书不对直接换；其他错误（连不上、超时）只在 tencentcos.cn 通的时候才换，都不通就是网络断了，下次再判断。
	if req.Context().Err() != nil || (!isCertErr(err) && t.probe(req.Context(), newHost(req.URL.Host)) != nil) {
		return false
	}
	t.newUntil = t.now().Add(recheckAfter)
	return true
}

// probe 发一个不带签名的 HEAD：有响应（通常是 403）就说明域名和证书可用。
func (t *autoTransport) probe(ctx context.Context, host string) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "https://"+host+"/", nil)
	if err != nil {
		return err
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.Body.Close()
}

func newHost(h string) string { return strings.TrimSuffix(h, domainOld) + domainNew }

// rewrite 把请求改到 tencentcos.cn 并重新签名（地域取自原签名）。
func (t *autoTransport) rewrite(req *http.Request) *http.Request {
	r := req.Clone(req.Context())
	r.URL.Host = newHost(req.URL.Host)
	r.Host = r.URL.Host
	_, cred, ok := strings.Cut(req.Header.Get("Authorization"), "Credential=")
	if !ok {
		return r
	}
	cred, _, _ = strings.Cut(cred, ",")
	scope := strings.Split(cred, "/") // <密钥>/<日期>/<地域>/s3/aws4_request
	if len(scope) < 4 {
		return r
	}
	r.Header.Del("Authorization")
	return signer.SignV4(*r, t.accessKey, t.secretKey, "", scope[len(scope)-3])
}

func isCertErr(err error) bool {
	var (
		ve *tls.CertificateVerificationError
		he x509.HostnameError
		ce x509.CertificateInvalidError
		ue x509.UnknownAuthorityError
	)
	return errors.As(err, &ve) || errors.As(err, &he) || errors.As(err, &ce) || errors.As(err, &ue)
}
