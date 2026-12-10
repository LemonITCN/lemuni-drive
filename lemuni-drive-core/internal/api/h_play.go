package api

// 在线播放（边下边播）：
//
//   POST /api/v1/fs/play {path} → 原文件与网盘转码流的播放地址。
//   播放地址形如 /play/<令牌>/<文件名>（原文件，支持 Range）或 /play/<令牌>/index.m3u8（网盘转码的 HLS，
//   列表里的分片与子列表改写成 /play/<令牌>/s<n>、p<n>.m3u8，由内核带上网盘要求的请求头代取）。
//   令牌即授权（128 位随机，只能读签发时指定的那一个文件、以签发者的身份读，过期作废），所以 /play/* 不需要登录：
//   原生播放器（AVPlayer、MediaElement、GStreamer、MediaPlayer、ArkUI Video）带不了我们的会话与请求头。
//   守护进程另开一个只听 127.0.0.1 的端口专门提供 /play/*（本机控制通道是 unix socket / 命名管道，播放器连不上），
//   Web 端上同样挂着 /play/*，网页用相对地址。

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	playTokenTTL  = 12 * time.Hour
	playMaxTokens = 2000
	// 网盘转码流的列表缓存多久后重新向网盘取（分片地址通常带时效）
	playListTTL = 20 * time.Minute
)

// playItem 是一个播放令牌。
type playItem struct {
	p       *engine.Principal
	path    string
	name    string
	stream  string // 空表示原文件；否则是网盘转码流的清晰度 ID
	expires time.Time

	mu        sync.Mutex
	headerFor func(string) http.Header
	listAt    time.Time
	master    []byte   // 改写后的主列表；playMasterTTL 内重复请求直接返回（网盘取列表慢，百度非会员还要等广告时间）
	refs      []string // 改写后的编号 → 网盘上的绝对地址（分片、子列表、密钥）
	refIdx    map[string]int
	lists     map[int]bool // refs 里哪些是子列表
	baseURL   string
}

// hdr 是取地址 u 时要带的请求头。
func (it *playItem) hdr(u string) http.Header {
	if it.headerFor == nil {
		return nil
	}
	return it.headerFor(u)
}

type playRegistry struct {
	mu sync.Mutex
	m  map[string]*playItem
}

func (g *playRegistry) put(it *playItem) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m == nil {
		g.m = map[string]*playItem{}
	}
	now := time.Now()
	if len(g.m) >= playMaxTokens {
		for k, v := range g.m {
			if now.After(v.expires) {
				delete(g.m, k)
			}
		}
		// 仍然太多：丢掉最早过期的一批
		for len(g.m) >= playMaxTokens {
			var oldK string
			var oldT time.Time
			for k, v := range g.m {
				if oldK == "" || v.expires.Before(oldT) {
					oldK, oldT = k, v.expires
				}
			}
			delete(g.m, oldK)
		}
	}
	g.m[tok] = it
	return tok
}

func (g *playRegistry) get(tok string) *playItem {
	g.mu.Lock()
	defer g.mu.Unlock()
	it := g.m[tok]
	if it == nil {
		return nil
	}
	if time.Now().After(it.expires) {
		delete(g.m, tok)
		return nil
	}
	return it
}

// SetPlayBase 设置本机播放端口的地址（如 http://127.0.0.1:53211），空表示没有。
func (s *Server) SetPlayBase(base string) {
	s.playBase.Store(&base)
}

func (s *Server) playBaseURL() string {
	if b := s.playBase.Load(); b != nil {
		return *b
	}
	return ""
}

// PlayHandler 只提供 /play/*，挂在守护进程只听 127.0.0.1 的播放端口上。
func (s *Server) PlayHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/play/", s.hPlayServe)
	return s.recoverer(mux)
}

// playURLs 是一个播放地址：url 为本机播放端口上的绝对地址（没有播放端口时为空），path 为相对 Web 端 / 本机端口的路径。
type playURLs struct {
	URL  string `json:"url,omitempty"`
	Path string `json:"path"`
}

func (s *Server) playURLs(tok, file string) playURLs {
	p := "/play/" + tok + "/" + url.PathEscape(file)
	out := playURLs{Path: p}
	if b := s.playBaseURL(); b != "" {
		out.URL = b + p
	}
	return out
}

type playStreamOut struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	playURLs
}

// hPlay 签发播放地址（POST /fs/play {path}）。
// 返回 original（原文件，按区段边下边播）与 streams（网盘转码后的 HLS，按清晰度从高到低；没有时为空数组）。
// transcoding 为真表示网盘正在转码，稍后再取会有 streams。
func (s *Server) hPlay(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	ctx := r.Context()
	p := principal(r)
	st, err := s.eng.Stat(ctx, p, in.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if st.IsDir {
		s.fail(w, r, apierr.New(apierr.CodeIsDir, "这是目录，不能播放"))
		return
	}
	exp := time.Now().Add(playTokenTTL)
	tok := s.plays.put(&playItem{p: p, path: in.Path, name: st.Name, expires: exp})
	out := map[string]any{"name": st.Name, "size": st.Size, "mime": st.MIME, "expires": exp.UTC(),
		"original": s.playURLs(tok, st.Name)}

	streams := []playStreamOut{}
	transcoding := false
	list, _, err := s.eng.Play(ctx, p, in.Path, "")
	switch {
	case err == nil:
		for _, ps := range list {
			t := s.plays.put(&playItem{p: p, path: in.Path, name: st.Name, stream: ps.ID, expires: exp})
			streams = append(streams, playStreamOut{ID: ps.ID, Label: ps.Label, Width: ps.Width, Height: ps.Height, playURLs: s.playURLs(t, "index.m3u8")})
			if ps.Default && out["default"] == nil {
				out["default"] = ps.ID
			}
		}
		if out["default"] == nil && len(streams) > 0 {
			out["default"] = streams[0].ID
		}
	case vfs.KindOf(err) == vfs.ErrUnavailable:
		transcoding = true
		s.log.Debug("网盘转码流暂不可用", "path", in.Path, "err", errString(err))
	case vfs.KindOf(err) != vfs.ErrNotSupported:
		// 取转码流失败不影响原文件播放
		s.log.Info("取网盘在线播放流失败", "path", in.Path, "err", errString(err))
	}
	out["streams"] = streams
	out["transcoding"] = transcoding
	ok(w, out)
}

// hPlayServe 提供 /play/<令牌>/<…>。
func (s *Server) hPlayServe(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/play/")
	tok, sub, _ := strings.Cut(rest, "/")
	it := s.plays.get(tok)
	if it == nil {
		http.Error(w, "播放地址已失效", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "不支持的请求方法", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if it.stream == "" {
		s.serveContent(w, r, it.p, it.path, false)
		return
	}
	switch {
	case sub == "index.m3u8":
		s.playList(w, r, it, -1)
	case strings.HasPrefix(sub, "p") && strings.HasSuffix(sub, ".m3u8"):
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(sub, "p"), ".m3u8"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		s.playList(w, r, it, n)
	case strings.HasPrefix(sub, "s"):
		n, err := strconv.Atoi(strings.TrimPrefix(sub, "s"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		s.playSegment(w, r, it, n)
	default:
		http.NotFound(w, r)
	}
}

var playHTTP = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Second,
	MaxIdleConnsPerHost: 8, IdleConnTimeout: 90 * time.Second}}

func playFetch(ctx context.Context, u string, h http.Header, rangeHdr string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	for k, vs := range h {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if rangeHdr != "" {
		req.Header.Set("Range", rangeHdr)
	}
	return playHTTP.Do(req)
}

// playList 输出改写后的播放列表；n < 0 为主列表，否则为 refs[n] 指向的子列表。
func (s *Server) playList(w http.ResponseWriter, r *http.Request, it *playItem, n int) {
	ctx := r.Context()
	it.mu.Lock()
	defer it.mu.Unlock()
	var body []byte
	var base string
	if n < 0 && it.master != nil && time.Since(it.listAt) < playMasterTTL {
		writePlaylist(w, r, it.master)
		return
	}
	if n < 0 {
		list, _, err := s.eng.Play(ctx, it.p, it.path, it.stream)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		var ps *vfs.PlayStream
		for i := range list {
			if list[i].ID == it.stream {
				ps = &list[i]
				break
			}
		}
		if ps == nil {
			s.fail(w, r, apierr.New(apierr.CodeNotFound, "这个清晰度已不可用"))
			return
		}
		it.headerFor = ps.HeaderFor
		it.listAt = time.Now()
		it.refs, it.refIdx, it.lists = nil, map[string]int{}, map[int]bool{}
		body, base = ps.Playlist, ps.URL
		if len(body) == 0 {
			b, u, err := playGet(ctx, ps.URL, it.hdr(ps.URL))
			if err != nil {
				s.fail(w, r, err)
				return
			}
			body, base = b, u
		}
	} else {
		if n >= len(it.refs) || !it.lists[n] {
			http.NotFound(w, r)
			return
		}
		b, u, err := playGet(ctx, it.refs[n], it.hdr(it.refs[n]))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		body, base = b, u
	}
	it.baseURL = base
	out := it.rewrite(body, base)
	if n < 0 {
		it.master = out
	}
	writePlaylist(w, r, out)
}

// playMasterTTL：主列表缓存多久（网盘给的分片地址一般几小时内有效）。
const playMasterTTL = 10 * time.Minute

func writePlaylist(w http.ResponseWriter, r *http.Request, out []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/vnd.apple.mpegurl")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(out)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(out)
}

// playGet 取一个播放列表（最多 8 MB），返回内容与跟随跳转后的最终地址（相对地址按它解析）。
func playGet(ctx context.Context, u string, h http.Header) ([]byte, string, error) {
	resp, err := playFetch(ctx, u, h, "")
	if err != nil {
		return nil, "", vfs.Wrap("play", "", vfs.ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", vfs.Errorf("play", "", vfs.ErrUnavailable, "网盘返回 %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, "", vfs.Wrap("play", "", vfs.ErrUnavailable, err)
	}
	return b, resp.Request.URL.String(), nil
}

// rewrite 把列表里的地址（分片行、URI="…" 属性）换成本令牌下的编号。调用方持有 it.mu。
func (it *playItem) rewrite(body []byte, base string) []byte {
	bu, _ := url.Parse(base)
	ref := func(raw string) string {
		raw = strings.TrimSpace(raw)
		u, err := url.Parse(raw)
		if err != nil {
			return raw
		}
		if bu != nil {
			u = bu.ResolveReference(u)
		}
		abs := u.String()
		if !strings.HasPrefix(abs, "http://") && !strings.HasPrefix(abs, "https://") {
			return raw
		}
		n, ok := it.refIdx[abs]
		if !ok {
			n = len(it.refs)
			it.refs = append(it.refs, abs)
			it.refIdx[abs] = n
			if strings.Contains(strings.ToLower(u.Path), ".m3u8") {
				it.lists[n] = true
			}
		}
		if it.lists[n] {
			return fmt.Sprintf("p%d.m3u8", n)
		}
		return fmt.Sprintf("s%d", n)
	}
	var out bytes.Buffer
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		t := strings.TrimSpace(line)
		switch {
		case t == "":
		case strings.HasPrefix(t, "#"):
			if i := strings.Index(line, `URI="`); i >= 0 {
				j := strings.Index(line[i+5:], `"`)
				if j >= 0 {
					line = line[:i+5] + ref(line[i+5:i+5+j]) + line[i+5+j:]
				}
			}
		default:
			line = ref(t)
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

// playSegment 代取一个分片（转发 Range）。
func (s *Server) playSegment(w http.ResponseWriter, r *http.Request, it *playItem, n int) {
	it.mu.Lock()
	if n >= len(it.refs) {
		it.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	u := it.refs[n]
	h := it.hdr(u)
	it.mu.Unlock()
	resp, err := playFetch(r.Context(), u, h, r.Header.Get("Range"))
	if err != nil {
		if !errors.Is(err, r.Context().Err()) {
			s.log.Debug("取播放分片失败", "err", errString(err))
		}
		http.Error(w, "取分片失败", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		http.Error(w, "网盘返回 "+strconv.Itoa(resp.StatusCode), http.StatusBadGateway)
		return
	}
	for _, k := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	// 网盘常把 ts 分片标成 image/png 之类伪装类型；播放器按列表格式识别，统一改成 MPEG-TS
	if ct := w.Header().Get("Content-Type"); ct == "" || !strings.HasPrefix(ct, "video/") && !strings.HasPrefix(ct, "audio/") {
		w.Header().Set("Content-Type", "video/mp2t")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, resp.Body)
}
