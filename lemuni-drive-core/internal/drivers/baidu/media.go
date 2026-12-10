package baidu

// 在线播放（百度服务器转码后的 HLS）与缩略图。
//
// 在线播放：
//   网页扫码模式  GET https://pan.baidu.com/api/streaming?path=…&type=M3U8_AUTO_720（带 Cookie，网页播放器用的接口）
//   开放平台模式  GET https://pan.baidu.com/rest/2.0/xpan/file?method=streaming&path=…&type=M3U8_AUTO_720
//                 （User-Agent 须为 xpanvideo;…，开放平台文档要求）
//   成功时响应体就是 m3u8；非会员第一次请求返回 {"errno":133,"adTime":秒,"adToken":"…"}，等 adTime 秒后带 adToken 再请求
//   （官方客户端在这段时间放广告）；errno 31341 表示还在转码。
// 缩略图：filemetas 带 thumb=1 返回 thumbs.url1/url2/url3（不同尺寸），地址里的 size=cW_uH 参数可改成需要的规格。
//   视频的 filemetas 常常不带 thumbs（2026-12 实测网页模式如此），而目录列表（web=1）带：拿不到时从所在目录的列表里找，
//   目录列表缓存 thumbDirTTL，一屏缩略图只列一次目录。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

var (
	_ vfs.Player      = (*storage)(nil)
	_ vfs.Thumbnailer = (*storage)(nil)
)

// 百度转码清晰度：非会员最高 480P（更高的会返回会员限制错误），会员可到 1080P。
var playQualities = []struct{ id, typ, label string }{
	{"1080", "M3U8_AUTO_1080", "1080P"},
	{"720", "M3U8_AUTO_720", "720P"},
	{"480", "M3U8_AUTO_480", "480P"},
	{"360", "M3U8_AUTO_360", "360P"},
}

const (
	playUserAgentOpen = "xpanvideo;netdisk;3.0.0;pc;win;ts"
	// 广告等待最长多少秒（非会员一般十几秒）；更长就不等了，报暂不可用
	playMaxAdWait = 45
	// 正在转码时最多再要几次（每次隔 3 秒）
	playTranscodeRetries = 6
)

// videoExts 是百度能转码的常见视频扩展名（category 不准时的兜底）。
var videoExts = map[string]bool{".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".wmv": true, ".flv": true, ".rmvb": true,
	".rm": true, ".ts": true, ".m4v": true, ".3gp": true, ".mpg": true, ".mpeg": true, ".webm": true, ".vob": true, ".asf": true, ".f4v": true, ".m2ts": true, ".mts": true}

func (s *storage) Play(ctx context.Context, p string, id string) ([]vfs.PlayStream, error) {
	full := s.full(p)
	f, err := s.remoteStat(ctx, full)
	if err != nil {
		return nil, wrapErr("play", p, err)
	}
	if f.IsDir != 0 {
		return nil, vfs.Errorf("play", p, vfs.ErrIsDir, "是目录")
	}
	if f.Category != 1 && !videoExts[strings.ToLower(path.Ext(full))] {
		return nil, vfs.Errorf("play", p, vfs.ErrNotSupported, "不是视频")
	}
	if id == "" {
		out := make([]vfs.PlayStream, 0, len(playQualities))
		for _, q := range playQualities {
			out = append(out, vfs.PlayStream{ID: q.id, Label: q.label, Default: q.id == "480"})
		}
		return out, nil
	}
	for _, q := range playQualities {
		if q.id != id {
			continue
		}
		body, err := s.streaming(ctx, full, q.typ)
		if err != nil {
			return nil, wrapPlayErr(p, err)
		}
		return []vfs.PlayStream{{ID: q.id, Label: q.label, Playlist: body, URL: s.c.ep.Pan + "/", HeaderFor: s.playHeader}}, nil
	}
	return nil, vfs.Errorf("play", p, vfs.ErrNotExist, "没有这个清晰度")
}

// playHeader：分片在百度自己的域名上时带 Cookie（网页模式）与 User-Agent；别的域名只带 User-Agent。
func (s *storage) playHeader(u string) http.Header {
	h := http.Header{}
	if s.c.web {
		h.Set("User-Agent", webAPIUserAgent)
		h.Set("Referer", "https://pan.baidu.com/")
		if s.c.cookie != "" && s.c.trusted(u) {
			h.Set("Cookie", s.c.cookie)
		}
	} else {
		h.Set("User-Agent", playUserAgentOpen)
	}
	return h
}

type playErr struct {
	Errno   bdInt  `json:"errno"`
	AdTime  bdInt  `json:"adTime"`
	AdToken string `json:"adToken"`
}

// streaming 取一个清晰度的 m3u8 内容（必要时等广告时间后带 adToken 再取一次）。
func (s *storage) streaming(ctx context.Context, full, typ string) ([]byte, error) {
	adToken := ""
	waits := 0 // 首次播放时百度现转码（31341），等一会儿再要
	for attempt := 0; attempt < 3+playTranscodeRetries; attempt++ {
		var ep string
		q := url.Values{"path": {full}, "type": {typ}}
		if s.c.web {
			ep = s.c.ep.Pan + "/api/streaming"
			q.Set("isplayer", "1")
			q.Set("check_blue", "1")
			q.Set("vip", "0")
		} else {
			ep = s.c.ep.Pan + "/rest/2.0/xpan/file"
			q.Set("method", "streaming")
		}
		if adToken != "" {
			q.Set("adToken", adToken)
		}
		body, err := s.rawGet(ctx, ep, q)
		if err != nil {
			return nil, err
		}
		t := bytes.TrimSpace(body)
		if bytes.HasPrefix(t, []byte("#EXTM3U")) {
			return t, nil
		}
		var pe playErr
		if json.Unmarshal(t, &pe) != nil {
			return nil, fmt.Errorf("百度网盘返回了无法识别的播放内容")
		}
		switch pe.Errno {
		case 133:
			if pe.AdToken == "" || int64(pe.AdTime) > playMaxAdWait {
				return nil, &apiError{Code: 133}
			}
			adToken = pe.AdToken
			if err := sleepCtx(ctx, time.Duration(pe.AdTime)*time.Second+300*time.Millisecond); err != nil {
				return nil, err
			}
		case 31341:
			if waits >= playTranscodeRetries {
				return nil, &apiError{Code: 31341}
			}
			waits++
			if err := sleepCtx(ctx, 3*time.Second); err != nil {
				return nil, err
			}
		default:
			return nil, &apiError{Code: int64(pe.Errno)}
		}
	}
	return nil, &apiError{Code: 133}
}

// wrapPlayErr 把转码接口的错误换成调用方能区分的类型。
func wrapPlayErr(p string, err error) error {
	var ae *apiError
	if errors.As(err, &ae) {
		switch ae.Code {
		case 31341, 31024, 133:
			return vfs.Errorf("play", p, vfs.ErrUnavailable, "%s（错误码 %d）", "百度网盘正在转码这个视频，请稍后再试", ae.Code)
		case 31339, 31346, 31066:
			return vfs.Errorf("play", p, vfs.ErrNotSupported, "%s（错误码 %d）", "百度网盘不能在线播放这个文件", ae.Code)
		case 31338, 31304, 31023:
			return vfs.Errorf("play", p, vfs.ErrPermission, "%s（错误码 %d）", "这个清晰度需要百度网盘会员", ae.Code)
		}
	}
	return wrapErr("play", p, err)
}

// rawGet 带凭据请求百度接口，原样返回响应体（streaming 成功时不是 JSON）。
func (s *storage) rawGet(ctx context.Context, endpoint string, q url.Values) ([]byte, error) {
	var tok string
	if !s.c.web {
		var err error
		if tok, err = s.c.tok.token(ctx); err != nil {
			return nil, err
		}
	}
	if !s.c.trusted(endpoint) {
		return nil, errors.New("百度网盘接口地址不可信")
	}
	resp, err := doHTTP(ctx, s.c.hc, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		s.c.authorize(req, cloneValues(q), tok)
		if !s.c.web {
			req.Header.Set("User-Agent", playUserAgentOpen)
		}
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}

type thumbResp struct {
	Errno bdInt `json:"errno"`
	Info  []struct {
		Errno  bdInt             `json:"errno"`
		Thumbs map[string]string `json:"thumbs"`
	} `json:"info"`
	List []struct {
		Thumbs map[string]string `json:"thumbs"`
	} `json:"list"`
}

func (s *storage) Thumbnail(ctx context.Context, p string, size int) (vfs.Link, error) {
	full := s.full(p)
	var thumbs map[string]string
	if s.c.web {
		target, _ := json.Marshal([]string{full})
		var res thumbResp
		if err := s.c.call(ctx, http.MethodGet, s.c.ep.Pan+"/api/filemetas", url.Values{"target": {string(target)}, "thumb": {"1"}, "dlink": {"0"}}, nil, false, &res); err != nil {
			return vfs.Link{}, wrapErr("thumbnail", p, err)
		}
		if len(res.Info) == 1 {
			thumbs = res.Info[0].Thumbs
		}
	} else {
		f, err := s.remoteStat(ctx, full)
		if err != nil {
			return vfs.Link{}, wrapErr("thumbnail", p, err)
		}
		var res thumbResp
		q := url.Values{"method": {"filemetas"}, "fsids": {"[" + itoa(int64(f.FsID)) + "]"}, "thumb": {"1"}}
		if err := s.c.call(ctx, http.MethodGet, s.c.ep.Pan+"/rest/2.0/xpan/multimedia", q, nil, false, &res); err != nil {
			return vfs.Link{}, wrapErr("thumbnail", p, err)
		}
		if len(res.List) == 1 {
			thumbs = res.List[0].Thumbs
		}
	}
	if thumbURL(thumbs) == "" {
		if m, err := s.dirThumbList(ctx, path.Dir(full)); err == nil {
			thumbs = m[path.Base(full)]
		}
	}
	u := thumbURL(thumbs)
	if u == "" {
		return vfs.Link{}, vfs.Errorf("thumbnail", p, vfs.ErrNotSupported, "没有缩略图")
	}
	// 地址里的 size=c宽_u高 决定规格：换成需要的长边
	if pu, err := url.Parse(u); err == nil {
		qv := pu.Query()
		if qv.Has("size") {
			qv.Set("size", fmt.Sprintf("c%d_u%d", size, size))
			pu.RawQuery = qv.Encode()
			u = pu.String()
		}
	}
	h := http.Header{}
	h.Set("User-Agent", webAPIUserAgent)
	h.Set("Referer", "https://pan.baidu.com/")
	return vfs.Link{URL: u, Header: h, Expires: time.Now().Add(time.Hour)}, nil
}

func thumbURL(thumbs map[string]string) string {
	for _, k := range []string{"url3", "url2", "url1", "icon"} {
		if v := thumbs[k]; v != "" {
			return v
		}
	}
	return ""
}

const (
	thumbDirTTL   = 10 * time.Minute
	thumbDirPages = 20 // 最多列这么多页（每页 1000 项）；更大的目录找不到就算没有缩略图
)

type dirThumbs struct {
	at time.Time
	m  map[string]map[string]string // 文件名 → thumbs
}

// dirThumbList 列出目录（web=1 带 thumbs），返回文件名 → 缩略图地址；结果缓存 thumbDirTTL。
func (s *storage) dirThumbList(ctx context.Context, dir string) (map[string]map[string]string, error) {
	s.thumbMu.Lock()
	if d, ok := s.thumbDirs[dir]; ok && time.Since(d.at) < thumbDirTTL {
		s.thumbMu.Unlock()
		return d.m, nil
	}
	s.thumbMu.Unlock()

	out := map[string]map[string]string{}
	for page := 0; page < thumbDirPages; page++ {
		var res struct {
			List []struct {
				Path           string            `json:"path"`
				ServerFilename string            `json:"server_filename"`
				Thumbs         map[string]string `json:"thumbs"`
			} `json:"list"`
		}
		var ep string
		var q url.Values
		if s.c.web {
			ep = s.c.ep.Pan + "/api/list"
			q = url.Values{"dir": {dir}, "page": {itoa(int64(page + 1))}, "num": {"1000"}, "order": {"name"}, "desc": {"0"}, "web": {"1"}}
		} else {
			ep, q = s.c.panFile("list")
			q.Set("dir", dir)
			q.Set("start", itoa(int64(page*1000)))
			q.Set("limit", "1000")
			q.Set("order", "name")
			q.Set("web", "1")
		}
		if err := s.c.call(ctx, http.MethodGet, ep, q, nil, false, &res); err != nil {
			return nil, err
		}
		for _, f := range res.List {
			name := f.ServerFilename
			if name == "" {
				name = path.Base(f.Path)
			}
			if len(f.Thumbs) > 0 {
				out[name] = f.Thumbs
			}
		}
		if len(res.List) < 1000 {
			break
		}
	}
	s.thumbMu.Lock()
	if s.thumbDirs == nil {
		s.thumbDirs = map[string]dirThumbs{}
	}
	for k, d := range s.thumbDirs { // 顺手清掉过期的
		if time.Since(d.at) >= thumbDirTTL {
			delete(s.thumbDirs, k)
		}
	}
	s.thumbDirs[dir] = dirThumbs{at: time.Now(), m: out}
	s.thumbMu.Unlock()
	return out, nil
}
