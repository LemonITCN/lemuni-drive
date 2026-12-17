package objfs

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 写入：对象存储的单次 PUT 与分片合并都是原子的，合并之前对象不可见。
//   - 大小已知且不超过一片：读进内存核对长度后一次 PUT；
//   - 其余（含大小未知）：每读满一片传一片，读到 EOF 后合并；任何错误（数据源出错、长度不符、取消、上传失败）
//     都放弃分片上传，正式路径上不会出现半个文件。
// 大小未知时每 2000 片把分片大小翻倍（S3 / OSS 都允许各片大小不同），分片数上限内可写约 1 TiB。

const growEvery = 2000

// maxBufferedPart 是单片缓冲的上限。
const maxBufferedPart = 512 << 20

func (f *FS) contentType(p, hint string) string {
	if hint != "" {
		return hint
	}
	if t := mime.TypeByExtension(extOf(p)); t != "" {
		return t
	}
	return "application/octet-stream"
}

// partSizeFor 计算大小已知时的分片大小：不小于 PartSize，且分片数不超过 MaxParts（按 1 MiB 取整）。
func (f *FS) partSizeFor(size int64) int64 {
	ps := f.o.PartSize
	if size > 0 {
		need := (size + int64(f.o.MaxParts) - 1) / int64(f.o.MaxParts)
		if need > ps {
			ps = (need + (1 << 20) - 1) &^ ((1 << 20) - 1)
		}
	}
	return ps
}

// putSource 包装数据源：检查取消、累计字节、核对长度（size >= 0 时多了少了都报 ErrSizeMismatch）。
type putSource struct {
	ctx  context.Context
	r    io.Reader
	size int64
	n    int64
}

var errSizeMismatch = errors.New("size mismatch")

func (s *putSource) Read(b []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := s.r.Read(b)
	s.n += int64(n)
	if s.size >= 0 && s.n > s.size {
		return n, errSizeMismatch
	}
	if err == io.EOF && s.size >= 0 && s.n != s.size {
		return n, errSizeMismatch
	}
	return n, err
}

// readChunk 读满 buf（或读到 EOF）。eof 表示数据源已经结束。数据源返回非 EOF 错误时原样返回。
func readChunk(r io.Reader, buf []byte) (n int, eof bool, err error) {
	n, err = io.ReadFull(r, buf)
	switch err {
	case nil:
		return n, false, nil
	case io.EOF, io.ErrUnexpectedEOF:
		return n, true, nil
	}
	return n, false, err
}

func (f *FS) srcErr(p string, s *putSource, err error) error {
	if errors.Is(err, errSizeMismatch) {
		if s.size >= 0 && s.n > s.size {
			return vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据比声明的 %d 字节多", s.size)
		}
		return vfs.Errorf("put", p, vfs.ErrSizeMismatch, "数据长度 %d 与声明的 %d 字节不符", s.n, s.size)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return f.fsErr("put", p, err)
	}
	return &vfs.Error{Op: "put", Path: p, Message: "读取源数据失败：" + err.Error(), Err: err}
}

// Put 见 vfs.Storage。
func (f *FS) Put(ctx context.Context, p string, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if p == "/" {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrIsDir, "是目录")
	}
	if f.o.MaxObjectSize > 0 && opt.Size > f.o.MaxObjectSize {
		return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrTooLarge, "超过%s单个文件上限", f.o.Label)
	}
	key := f.fileKey(p)
	if err := f.checkPutTarget(ctx, "put", p, opt.Overwrite); err != nil {
		return vfs.Entry{}, err
	}
	popt := PutOptions{ContentType: f.contentType(p, opt.MIME)}
	src := &putSource{ctx: ctx, r: r, size: opt.Size}
	partSize := f.partSizeFor(opt.Size)
	bufSize := partSize
	if opt.Size >= 0 && opt.Size < partSize {
		bufSize = opt.Size + 1 // 多留一个字节，用来发现数据比声明的多
	}
	buf := make([]byte, bufSize)
	n, eof, err := readChunk(src, buf)
	if err != nil {
		return vfs.Entry{}, f.srcErr(p, src, err)
	}
	if eof {
		data := buf[:n]
		if want := strings.ToLower(opt.Hashes[vfs.HashMD5]); want != "" {
			sum := md5.Sum(data)
			if hex.EncodeToString(sum[:]) != want {
				return vfs.Entry{}, vfs.Errorf("put", p, vfs.ErrConflict, "内容的 MD5 与调用方给出的不一致")
			}
		}
		body := BytesBody(data, totalProgress(0, opt.Progress))
		o, err := f.b.Put(ctx, key, body, popt)
		body.close()
		if err != nil {
			return vfs.Entry{}, f.fsErr("put", p, err)
		}
		if opt.Progress != nil {
			opt.Progress(int64(n))
		}
		o.Size = int64(n)
		if o.ModTime.IsZero() {
			o.ModTime = time.Now()
		}
		if o.ContentType == "" {
			o.ContentType = popt.ContentType
		}
		return f.fileEntry(p, o), nil
	}
	total, err := f.putMultipart(ctx, p, key, src, buf, n, popt, opt)
	if err != nil {
		return vfs.Entry{}, err
	}
	return f.fileEntry(p, Object{Key: key, Size: total, ModTime: time.Now(), ContentType: popt.ContentType}), nil
}

// checkPutTarget 检查写入目标：不覆盖时已存在报 ErrExist；同名目录存在报 ErrIsDir。
func (f *FS) checkPutTarget(ctx context.Context, op, p string, overwrite bool) error {
	if !overwrite {
		if _, err := f.b.Head(ctx, f.fileKey(p)); err == nil {
			return vfs.Errorf(op, p, vfs.ErrExist, "文件已存在")
		} else if !notExist(err) {
			return f.fsErr(op, p, err)
		}
	}
	ok, _, err := f.dirExists(ctx, p)
	if err != nil {
		return f.fsErr(op, p, err)
	}
	if ok {
		return vfs.Errorf(op, p, vfs.ErrIsDir, "同名目录已存在")
	}
	return nil
}

// totalProgress 把 Body 报告的增量换成从文件开头算起的累计字节数（vfs.PutOptions.Progress 的口径）。
func totalProgress(base int64, fn func(int64)) func(int64) {
	if fn == nil {
		return nil
	}
	total := base
	return func(d int64) {
		total += d
		fn(total)
	}
}

func (f *FS) putMultipart(ctx context.Context, p, key string, src *putSource, buf []byte, n int, popt PutOptions, opt vfs.PutOptions) (total int64, err error) {
	uploadID, err := f.b.InitUpload(ctx, key, popt)
	if err != nil {
		return 0, f.fsErr("put", p, err)
	}
	defer func() {
		if err != nil {
			f.abort(ctx, key, uploadID)
		}
	}()
	var parts []Part
	eof := false
	for num := 1; ; num++ {
		if n > 0 {
			if num > f.o.MaxParts {
				return total, vfs.Errorf("put", p, vfs.ErrTooLarge, "文件太大，超过%s分片数上限 %d", f.o.Label, f.o.MaxParts)
			}
			body := BytesBody(buf[:n], totalProgress(total, opt.Progress))
			etag, uerr := f.b.UploadPart(ctx, key, uploadID, num, body)
			body.close()
			if uerr != nil {
				return total, f.fsErr("put", p, uerr)
			}
			parts = append(parts, Part{Number: num, ETag: etag, Size: int64(n)})
			total += int64(n)
			if opt.Progress != nil {
				opt.Progress(total)
			}
		}
		if eof {
			break
		}
		if opt.Size < 0 && num%growEvery == 0 && len(buf)*2 <= maxBufferedPart {
			buf = make([]byte, len(buf)*2)
		}
		var rerr error
		n, eof, rerr = readChunk(src, buf)
		if rerr != nil {
			return total, f.srcErr(p, src, rerr)
		}
	}
	if err := f.b.CompleteUpload(ctx, key, uploadID, parts); err != nil {
		return total, f.fsErr("put", p, err)
	}
	return total, nil
}

// abort 放弃分片上传，用独立的短超时上下文（ctx 已取消时也执行）。
func (f *FS) abort(ctx context.Context, key, uploadID string) {
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	_ = f.b.AbortUpload(c, key, uploadID)
}

// ---------------- 可续传分片上传 ----------------

type uploadToken struct {
	UploadID string `json:"u"`
	Size     int64  `json:"s"`
	PartSize int64  `json:"ps"`
	MIME     string `json:"m,omitempty"`
}

// upload 实现 vfs.MultipartUpload。
type upload struct {
	f        *FS
	p, key   string
	tok      uploadToken
	numParts int

	mu   sync.Mutex
	done map[int]Part
}

// CreateUpload 见 vfs.MultipartPutter。
func (f *FS) CreateUpload(ctx context.Context, p string, opt vfs.PutOptions) (vfs.MultipartUpload, error) {
	if p == "/" {
		return nil, vfs.Errorf("put", p, vfs.ErrIsDir, "是目录")
	}
	if opt.Size < 0 {
		return nil, vfs.Errorf("put", p, vfs.ErrNotSupported, "分片上传需要预先知道文件大小")
	}
	if f.o.MaxObjectSize > 0 && opt.Size > f.o.MaxObjectSize {
		return nil, vfs.Errorf("put", p, vfs.ErrTooLarge, "超过%s单个文件上限", f.o.Label)
	}
	if err := f.checkPutTarget(ctx, "put", p, opt.Overwrite); err != nil {
		return nil, err
	}
	ct := f.contentType(p, opt.MIME)
	key := f.fileKey(p)
	id, err := f.b.InitUpload(ctx, key, PutOptions{ContentType: ct})
	if err != nil {
		return nil, f.fsErr("put", p, err)
	}
	return f.newUpload(p, uploadToken{UploadID: id, Size: opt.Size, PartSize: f.partSizeFor(opt.Size), MIME: ct}), nil
}

// ResumeUpload 见 vfs.MultipartPutter：从服务端列出已完成的分片。
func (f *FS) ResumeUpload(ctx context.Context, p string, id string) (vfs.MultipartUpload, error) {
	raw, err := base64.RawURLEncoding.DecodeString(id)
	var tok uploadToken
	if err == nil {
		err = json.Unmarshal(raw, &tok)
	}
	if err != nil || tok.UploadID == "" || tok.Size < 0 || tok.PartSize < f.o.MinPartSize {
		return nil, vfs.Errorf("put", p, vfs.ErrInvalidPath, "分片上传会话标识无效")
	}
	u := f.newUpload(p, tok)
	parts, err := f.b.ListParts(ctx, u.key, tok.UploadID)
	if err != nil {
		return nil, f.fsErr("put", p, err)
	}
	for _, pt := range parts {
		if pt.Number >= 1 && pt.Number <= u.numParts && (pt.Size < 0 || pt.Size == u.partLen(pt.Number)) {
			u.done[pt.Number] = pt
		}
	}
	return u, nil
}

func (f *FS) newUpload(p string, tok uploadToken) *upload {
	n := int((tok.Size + tok.PartSize - 1) / tok.PartSize)
	if n < 1 {
		n = 1
	}
	return &upload{f: f, p: p, key: f.fileKey(p), tok: tok, numParts: n, done: map[int]Part{}}
}

func (u *upload) ID() string {
	b, _ := json.Marshal(u.tok)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (u *upload) PartSize() int64 { return u.tok.PartSize }

func (u *upload) partLen(n int) int64 {
	if n < u.numParts {
		return u.tok.PartSize
	}
	return u.tok.Size - int64(u.numParts-1)*u.tok.PartSize
}

func (u *upload) Completed() []int {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]int, 0, len(u.done))
	for n := range u.done {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// PutPart 见 vfs.MultipartUpload。
func (u *upload) PutPart(ctx context.Context, n int, data io.Reader, size int64) error {
	return u.UploadPart(ctx, n, data, size, nil)
}

// UploadPart 见 vfs.PartUploader：数据源可随机读取时边读边传，否则先把这一片读进内存。
func (u *upload) UploadPart(ctx context.Context, n int, data io.Reader, size int64, progress func(int64)) error {
	if n < 1 || n > u.numParts {
		return vfs.Errorf("put", u.p, vfs.ErrInvalidPath, "分片编号 %d 超出范围 1~%d", n, u.numParts)
	}
	want := u.partLen(n)
	if size != want {
		return vfs.Errorf("put", u.p, vfs.ErrSizeMismatch, "第 %d 片应为 %d 字节，实际声明 %d 字节", n, want, size)
	}
	var body *Body
	if ra, ok := data.(vfs.RandomReader); ok && ra.Size() == size {
		body = NewBody(ra, size, progress)
	} else {
		src := &putSource{ctx: ctx, r: data, size: size}
		buf := make([]byte, size+1)
		k, _, err := readChunk(src, buf)
		if err != nil {
			return u.f.srcErr(u.p, src, err)
		}
		if int64(k) != size {
			return vfs.Errorf("put", u.p, vfs.ErrSizeMismatch, "第 %d 片长度不符", n)
		}
		body = BytesBody(buf[:k], progress)
	}
	etag, err := u.f.b.UploadPart(ctx, u.key, u.tok.UploadID, n, body)
	body.close()
	if err != nil {
		return u.f.fsErr("put", u.p, err)
	}
	u.mu.Lock()
	u.done[n] = Part{Number: n, ETag: etag, Size: size}
	u.mu.Unlock()
	return nil
}

func (u *upload) Complete(ctx context.Context) (vfs.Entry, error) {
	u.mu.Lock()
	parts := make([]Part, 0, u.numParts)
	for n := 1; n <= u.numParts; n++ {
		pt, ok := u.done[n]
		if !ok {
			u.mu.Unlock()
			return vfs.Entry{}, vfs.Errorf("put", u.p, vfs.ErrConflict, "第 %d 片还没有上传", n)
		}
		parts = append(parts, pt)
	}
	u.mu.Unlock()
	if err := u.f.b.CompleteUpload(ctx, u.key, u.tok.UploadID, parts); err != nil {
		return vfs.Entry{}, u.f.fsErr("put", u.p, err)
	}
	return u.f.fileEntry(u.p, Object{Key: u.key, Size: u.tok.Size, ModTime: time.Now(), ContentType: u.tok.MIME}), nil
}

func (u *upload) Abort(ctx context.Context) error {
	if err := u.f.b.AbortUpload(ctx, u.key, u.tok.UploadID); err != nil && !notExist(err) {
		return u.f.fsErr("put", u.p, err)
	}
	return nil
}
