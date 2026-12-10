package lemuni

// 在线播放与缩略图：转发到服务器（spec §15.6）。
//
// 在线播放：服务器 POST /api/v1/fs/play {path} 签发播放令牌，返回 streams[]（网盘转码后的 HLS，按清晰度从高到低）、
// default 与 transcoding。每一档的 path 是服务器上的 /play/<令牌>/index.m3u8（令牌即授权，不需要登录），
// 本机给出「服务器地址 + path」，列表里的子列表与分片都是相对地址，按它解析后仍在服务器同源下，不需要额外的请求头。
// 服务器的响应按路径缓存几分钟（令牌 12 小时有效），切换清晰度时不用重新签发。
// 服务器版本较旧、没有这个接口时返回 ErrNotSupported。
//
// 缩略图：服务器 GET /api/v1/fs/thumb?path=…&size=small|large（服务器已经缩放并缓存好），
// 带设备令牌（只发给这台服务器）。

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/remote"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var (
	_ vfs.Player      = (*Storage)(nil)
	_ vfs.Thumbnailer = (*Storage)(nil)
)

// playCacheTTL 是服务器签发的播放地址在本机缓存多久（远短于令牌的 12 小时有效期）。
const playCacheTTL = 5 * time.Minute

type remoteStream struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Path   string `json:"path"`
}

type playResp struct {
	Streams     []remoteStream `json:"streams"`
	Default     string         `json:"default"`
	Transcoding bool           `json:"transcoding"`
}

type playCached struct {
	resp playResp
	at   time.Time
}

// playInfo 取服务器的播放信息（优先用缓存）。fresh 为 true 时总是重新签发。
func (s *Storage) playInfo(ctx context.Context, p string, fresh bool) (playResp, error) {
	s.playMu.Lock()
	if c, ok := s.playCache[p]; ok && !fresh && time.Since(c.at) < playCacheTTL {
		s.playMu.Unlock()
		return c.resp, nil
	}
	s.playMu.Unlock()
	var r playResp
	err := s.c.JSON(ctx, remote.Request{Method: http.MethodPost, Path: "/fs/play", JSON: map[string]any{"path": s.uni(p)}}, &r)
	if err != nil {
		var ae *remote.APIError
		if errors.As(err, &ae) && (ae.Status == http.StatusMethodNotAllowed || ae.Status == http.StatusNotImplemented) {
			return playResp{}, vfs.Errorf("play", p, vfs.ErrNotSupported, "服务器版本较旧，不支持在线播放")
		}
		if errors.Is(err, vfs.ErrNotExist) {
			// 旧版服务器没有这个接口也是 404：文件还在就说明是接口不存在
			if _, serr := s.Stat(ctx, p); serr == nil {
				return playResp{}, vfs.Errorf("play", p, vfs.ErrNotSupported, "服务器版本较旧，不支持在线播放")
			}
		}
		return playResp{}, remote.WrapError("play", p, err)
	}
	s.playMu.Lock()
	if s.playCache == nil {
		s.playCache = map[string]playCached{}
	}
	now := time.Now()
	for k, c := range s.playCache {
		if now.Sub(c.at) >= playCacheTTL {
			delete(s.playCache, k)
		}
	}
	s.playCache[p] = playCached{resp: r, at: now}
	s.playMu.Unlock()
	return r, nil
}

// streamURL 把服务器给的相对路径拼成服务器上的绝对地址；路径不是 /play/ 下的地址时返回空。
func (s *Storage) streamURL(path string) string {
	if !strings.HasPrefix(path, "/play/") || strings.Contains(path, "..") {
		return ""
	}
	return strings.TrimRight(s.c.Base().String(), "/") + path
}

func (s *Storage) Play(ctx context.Context, p string, id string) ([]vfs.PlayStream, error) {
	r, err := s.playInfo(ctx, p, false)
	if err != nil {
		return nil, err
	}
	if id != "" && !hasStream(r, id) {
		// 缓存里没有这一档（服务器那边可能刚转码完成）：重新签发一次
		if r, err = s.playInfo(ctx, p, true); err != nil {
			return nil, err
		}
	}
	if len(r.Streams) == 0 {
		if r.Transcoding {
			s.dropPlay(p) // 转码完成后要能马上取到
			return nil, vfs.Errorf("play", p, vfs.ErrUnavailable, "网盘正在转码这个视频，请稍后再试")
		}
		return nil, vfs.Errorf("play", p, vfs.ErrNotSupported, "这个文件没有在线播放流")
	}
	out := make([]vfs.PlayStream, 0, len(r.Streams))
	for _, st := range r.Streams {
		ps := vfs.PlayStream{ID: st.ID, Label: st.Label, Width: st.Width, Height: st.Height, Default: st.ID == r.Default}
		if id == "" {
			out = append(out, ps)
			continue
		}
		if st.ID == id {
			if ps.URL = s.streamURL(st.Path); ps.URL == "" {
				return nil, vfs.Errorf("play", p, vfs.ErrUnavailable, "服务器返回的播放地址不正确")
			}
			return []vfs.PlayStream{ps}, nil
		}
	}
	if id != "" {
		return nil, vfs.Errorf("play", p, vfs.ErrNotExist, "没有这个清晰度")
	}
	return out, nil
}

func hasStream(r playResp, id string) bool {
	for _, st := range r.Streams {
		if st.ID == id {
			return true
		}
	}
	return false
}

func (s *Storage) dropPlay(p string) {
	s.playMu.Lock()
	delete(s.playCache, p)
	s.playMu.Unlock()
}

func (s *Storage) Thumbnail(ctx context.Context, p string, size int) (vfs.Link, error) {
	sz := "small"
	if size > 400 {
		sz = "large"
	}
	u := s.c.URL("/fs/thumb", url.Values{"path": {s.uni(p)}, "size": {sz}})
	return vfs.Link{URL: u.String(), Header: s.c.AuthHeader(), Client: s.c.HTTPClient(), Expires: time.Now().Add(10 * time.Minute)}, nil
}
