package lemuni

import (
	"context"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var _ vfs.PublicLinker = (*Storage)(nil)

// publicLinkInfoView 是服务器 POST /fs/public-link/info 的返回（max_expires_seconds 换回 MaxExpires）。
type publicLinkInfoView struct {
	vfs.PublicLinkInfo
	MaxExpiresSeconds int64 `json:"max_expires_seconds"`
}

// PublicLinkInfo 实现 vfs.PublicLinker：转给服务器（服务器上的驱动不支持时返回 ErrNotSupported）。
func (s *Storage) PublicLinkInfo(ctx context.Context, p string) (vfs.PublicLinkInfo, error) {
	var v publicLinkInfoView
	if err := s.post(ctx, "public_link", p, "/fs/public-link/info", map[string]any{"path": s.uni(p)}, &v); err != nil {
		return vfs.PublicLinkInfo{}, err
	}
	info := v.PublicLinkInfo
	info.MaxExpires = time.Duration(v.MaxExpiresSeconds) * time.Second
	if info.Domains == nil {
		info.Domains = []vfs.LinkDomain{}
	}
	return info, nil
}

// PublicLink 实现 vfs.PublicLinker：转给服务器生成（签名用服务器上保存的密钥）。
func (s *Storage) PublicLink(ctx context.Context, p string, opt vfs.PublicLinkOptions) (vfs.PublicLink, error) {
	in := map[string]any{"path": s.uni(p), "domain": opt.Domain, "signed": opt.Signed,
		"expires_seconds": int64(opt.Expires / time.Second), "download": opt.Download, "filename": opt.Filename}
	var out struct {
		URL     string     `json:"url"`
		Domain  string     `json:"domain"`
		Signed  bool       `json:"signed"`
		Expires *time.Time `json:"expires"`
	}
	if err := s.post(ctx, "public_link", p, "/fs/public-link", in, &out); err != nil {
		return vfs.PublicLink{}, err
	}
	l := vfs.PublicLink{URL: out.URL, Domain: out.Domain, Signed: out.Signed}
	if out.Expires != nil {
		l.Expires = *out.Expires
	}
	return l, nil
}
