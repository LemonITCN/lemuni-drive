package api

// 缩略图（GET /api/v1/fs/thumb?path=…&size=…）：
//   1. 存储实现 vfs.Thumbnailer（网盘自己生成的缩略图 / 视频封面）时取它；
//   2. 否则是常见图片格式（jpeg / png / gif / webp / bmp）且不太大时，读原图在内核里缩小；
//   3. 都不行返回 404 not_supported（客户端显示类型图标）。
// 结果统一重新编码成 JPEG（有透明的用 PNG），缓存在数据目录的 thumb-cache/ 下，键含路径、修改时间、大小与规格，
// 文件变了自然换键；「没有缩略图」也缓存一天，避免反复请求。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const (
	thumbSmall      = 320
	thumbLarge      = 1280
	thumbMaxSource  = 40 << 20 // 自己缩小时原图上限
	thumbMaxRemote  = 15 << 20 // 网盘缩略图上限
	thumbCacheMax   = 512 << 20
	thumbCacheKeep  = 400 << 20
	thumbNegTTL     = 24 * time.Hour
	thumbConcurrent = 3
)

type thumbCall struct {
	done chan struct{}
	err  error
}

type thumbCache struct {
	once     sync.Once
	sem      chan struct{}
	mu       sync.Mutex
	inflight map[string]*thumbCall
	writes   int
}

func (c *thumbCache) init() {
	c.once.Do(func() {
		c.sem = make(chan struct{}, thumbConcurrent)
		c.inflight = map[string]*thumbCall{}
	})
}

func (s *Server) thumbDir() string { return filepath.Join(s.opt.Dir.Root, "thumb-cache") }

// thumbable 是内核自己能缩小的图片格式。
func thumbable(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp":
		return true
	}
	return false
}

func (s *Server) hThumb(w http.ResponseWriter, r *http.Request) {
	p, err := qPath(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	size := thumbSmall
	switch v := r.URL.Query().Get("size"); v {
	case "", "small":
	case "large":
		size = thumbLarge
	default:
		if n, err := strconv.Atoi(v); err == nil && n > 400 {
			size = thumbLarge
		}
	}
	ctx := r.Context()
	pr := principal(r)
	st, err := s.eng.Stat(ctx, pr, p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if st.IsDir {
		s.fail(w, r, apierr.New(apierr.CodeIsDir, "目录没有缩略图"))
		return
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d\x00%d", p, st.ModTime.UnixNano(), st.Size, size)))
	key := hex.EncodeToString(sum[:])
	base := filepath.Join(s.thumbDir(), key[:2], key)

	if s.serveThumbFile(w, r, base) {
		return
	}
	if fi, err := os.Stat(base + ".none"); err == nil && time.Since(fi.ModTime()) < thumbNegTTL {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "没有缩略图"))
		return
	}

	c := &s.thumbs
	c.init()
	c.mu.Lock()
	call, running := c.inflight[key]
	if !running {
		call = &thumbCall{done: make(chan struct{})}
		c.inflight[key] = call
	}
	c.mu.Unlock()
	if !running {
		// 生成与请求解耦：请求取消不打断生成，下次直接命中缓存
		go func() {
			gctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			defer cancel()
			call.err = s.makeThumb(gctx, pr, p, st, size, base)
			c.mu.Lock()
			delete(c.inflight, key)
			c.mu.Unlock()
			close(call.done)
		}()
	}
	select {
	case <-call.done:
	case <-ctx.Done():
		return
	}
	if call.err != nil {
		s.fail(w, r, call.err)
		return
	}
	if !s.serveThumbFile(w, r, base) {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "没有缩略图"))
	}
}

func (s *Server) serveThumbFile(w http.ResponseWriter, r *http.Request, base string) bool {
	for _, ext := range []string{".jpg", ".png"} {
		b, err := os.ReadFile(base + ext)
		if err != nil {
			continue
		}
		h := w.Header()
		if ext == ".png" {
			h.Set("Content-Type", "image/png")
		} else {
			h.Set("Content-Type", "image/jpeg")
		}
		h.Set("Cache-Control", "private, max-age=86400")
		h.Set("Content-Length", strconv.Itoa(len(b)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(b)
		}
		return true
	}
	return false
}

// makeThumb 生成缩略图写到 base.jpg / base.png；没有缩略图时写 base.none 并返回 not_supported。
func (s *Server) makeThumb(ctx context.Context, pr *engine.Principal, p string, st engine.Entry, size int, base string) error {
	c := &s.thumbs
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.sem }()

	none := func() error {
		_ = os.MkdirAll(filepath.Dir(base), 0o700)
		_ = os.WriteFile(base+".none", nil, 0o600)
		return apierr.New(apierr.CodeNotSupported, "没有缩略图")
	}

	var img image.Image
	link, _, err := s.eng.Thumbnail(ctx, pr, p, size)
	switch {
	case err == nil:
		img, err = thumbFetch(ctx, link)
		if err != nil {
			s.log.Debug("取网盘缩略图失败，改读原图", "path", p, "err", errString(err))
			img = nil
		}
	case vfs.KindOf(err) == vfs.ErrNotSupported, vfs.KindOf(err) == vfs.ErrNotExist:
	default:
		s.log.Debug("取网盘缩略图失败，改读原图", "path", p, "err", errString(err))
	}
	if img == nil {
		if !thumbable(st.Name) || st.Size > thumbMaxSource {
			return none()
		}
		rc, _, err := s.eng.Open(ctx, pr, p, vfs.ReadOptions{Length: -1})
		if err != nil {
			return err
		}
		img, _, err = image.Decode(io.LimitReader(rc, thumbMaxSource+1))
		rc.Close()
		if err != nil {
			return none()
		}
	}
	img = thumbResize(img, size)
	var buf bytes.Buffer
	ext := ".jpg"
	if thumbHasAlpha(img) {
		ext = ".png"
		err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82})
	}
	if err != nil {
		return none()
	}
	if err := os.MkdirAll(filepath.Dir(base), 0o700); err != nil {
		return err
	}
	tmp := base + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, base+ext); err != nil {
		return err
	}
	c.mu.Lock()
	c.writes++
	prune := c.writes%200 == 1
	c.mu.Unlock()
	if prune {
		go s.pruneThumbs()
	}
	return nil
}

var thumbHTTP = &http.Client{Timeout: 45 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Second}}

func thumbFetch(ctx context.Context, l vfs.Link) (image.Image, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.URL, nil)
	if err != nil {
		return nil, err
	}
	for k, vs := range l.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	hc := thumbHTTP
	if l.Client != nil {
		hc = l.Client
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("缩略图地址返回 %d", resp.StatusCode)
	}
	img, _, err := image.Decode(io.LimitReader(resp.Body, thumbMaxRemote))
	return img, err
}

func thumbResize(img image.Image, size int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return img
	}
	long := max(w, h)
	if long <= size {
		return img
	}
	nw, nh := w*size/long, h*size/long
	dst := image.NewRGBA(image.Rect(0, 0, max(nw, 1), max(nh, 1)))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}

func thumbHasAlpha(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return !o.Opaque()
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y += max(1, b.Dy()/64) {
		for x := b.Min.X; x < b.Max.X; x += max(1, b.Dx()/64) {
			if _, _, _, a := img.At(x, y).RGBA(); a < 0xffff {
				return true
			}
		}
	}
	return false
}

// pruneThumbs 缓存超过上限时按修改时间删掉最旧的，留到 thumbCacheKeep。
func (s *Server) pruneThumbs() {
	type fi struct {
		path string
		size int64
		mod  time.Time
	}
	var files []fi
	var total int64
	_ = filepath.WalkDir(s.thumbDir(), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		files = append(files, fi{p, info.Size(), info.ModTime()})
		total += info.Size()
		return nil
	})
	if total <= thumbCacheMax {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.Before(files[j].mod) })
	for _, f := range files {
		if total <= thumbCacheKeep {
			break
		}
		if err := os.Remove(f.path); err == nil || errors.Is(err, fs.ErrNotExist) {
			total -= f.size
		}
	}
}
