package netdisk

import (
	"context"
	"net/url"
	"path"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var (
	_ vfs.Player      = (*Storage)(nil)
	_ vfs.Thumbnailer = (*Storage)(nil)
)

// Play 实现 vfs.Player：后端实现 PlayBackend 时转给它，否则返回 ErrNotSupported。
func (s *Storage) Play(ctx context.Context, p string, id string) ([]vfs.PlayStream, error) {
	pb, ok := s.b.(PlayBackend)
	if !ok {
		return nil, vfs.Errorf("play", p, vfs.ErrNotSupported, "%s不提供在线播放", s.o.Name)
	}
	it, err := s.resolve(ctx, p)
	if err != nil {
		return nil, relabelNotExist(err, "play", p)
	}
	if it.IsDir {
		return nil, vfs.Errorf("play", p, vfs.ErrIsDir, "是目录")
	}
	list, err := pb.Play(ctx, it, id)
	if err != nil {
		return nil, Relabel(err, "play", p)
	}
	return list, nil
}

// Thumbnail 实现 vfs.Thumbnailer：后端实现 ThumbBackend 时转给它，否则返回 ErrNotSupported。
func (s *Storage) Thumbnail(ctx context.Context, p string, size int) (vfs.Link, error) {
	tb, ok := s.b.(ThumbBackend)
	if !ok {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrNotSupported, "%s不提供缩略图", s.o.Name)
	}
	it, err := s.resolve(ctx, p)
	if err != nil {
		return vfs.Link{}, relabelNotExist(err, "thumbnail", p)
	}
	if it.IsDir {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrIsDir, "是目录")
	}
	l, err := tb.Thumbnail(ctx, it, size)
	if err != nil {
		return vfs.Link{}, Relabel(err, "thumbnail", p)
	}
	return l, nil
}

// videoExts 是常见视频扩展名（网盘没有给出类型时用来判断能否在线播放）。
var videoExts = map[string]bool{".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".wmv": true, ".flv": true, ".rmvb": true,
	".rm": true, ".ts": true, ".m4v": true, ".3gp": true, ".mpg": true, ".mpeg": true, ".webm": true, ".vob": true, ".asf": true,
	".f4v": true, ".m2ts": true, ".mts": true}

// IsVideo 按 MIME 或扩展名判断文件是不是视频。
func IsVideo(name, mime string) bool {
	if strings.HasPrefix(strings.ToLower(mime), "video/") {
		return true
	}
	return videoExts[strings.ToLower(path.Ext(name))]
}

// HostUnder 判断地址 u 是不是 https（或 http）且主机是 domain 本身或它的子域名；用于决定是否给这个地址带账号 Cookie。
func HostUnder(u, domain string) bool {
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "https" && pu.Scheme != "http") {
		return false
	}
	h := strings.ToLower(pu.Hostname())
	domain = strings.ToLower(strings.TrimPrefix(domain, "."))
	return domain != "" && (h == domain || strings.HasSuffix(h, "."+domain))
}
