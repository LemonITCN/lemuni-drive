package objfs

import (
	"bytes"
	"errors"
	"hash"
	"io"
	"sync"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Body 是一次上传请求的数据（整个对象或一片）：可以从头重复读取（算校验值、失败重发），
// 数据不必整个放在内存里。发送过程中按实际交给网络的字节数报告进度，重发时退回上一次已报的部分。
type Body struct {
	src      io.ReaderAt
	size     int64
	progress func(delta int64)

	mu     sync.Mutex
	gen    int   // 当前发送的序号，旧请求遗留的读取不再计入进度
	sent   int64 // 当前这次发送已报告的字节数
	closed bool
}

var errBodyClosed = errors.New("upload body closed")

// NewBody 用可随机读取的数据源创建 Body；progress 为 nil 时不报告进度，参数是增量（重发时为负）。
func NewBody(src io.ReaderAt, size int64, progress func(delta int64)) *Body {
	return &Body{src: src, size: size, progress: progress}
}

// BytesBody 用内存数据创建 Body。
func BytesBody(data []byte, progress func(delta int64)) *Body {
	return NewBody(bytes.NewReader(data), int64(len(data)), progress)
}

// Size 返回字节数。
func (b *Body) Size() int64 { return b.size }

// Sum 把全部内容写进各个哈希（不计入进度）。数据源比声明的短时返回 io.ErrUnexpectedEOF。
func (b *Body) Sum(hs ...hash.Hash) error {
	ws := make([]io.Writer, len(hs))
	for i, h := range hs {
		ws[i] = h
	}
	n, err := io.Copy(io.MultiWriter(ws...), io.NewSectionReader(b.src, 0, b.size))
	if err == nil && n != b.size {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// SourceErr 把 Sum 的错误（读源数据失败）归类为 vfs 错误，供各后端使用。
func SourceErr(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return vfs.Errorf("put", "", vfs.ErrSizeMismatch, "源数据比声明的短，文件可能在上传途中被修改")
	}
	return &vfs.Error{Op: "put", Message: "读取源数据失败：" + err.Error(), Err: err}
}

// Reader 开始一次新的发送：返回从头读取的 Reader，已报告的进度先退回。
func (b *Body) Reader() io.ReadSeeker {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gen++
	b.setSent(0)
	return &bodyReader{b: b, gen: b.gen}
}

// close 结束上传：之后遗留的读取一律失败，不再报告进度（HTTP 传输层在请求返回后仍可能短暂读取请求体）。
func (b *Body) close() {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
}

// setSent 更新已发送字节数并报告增量。调用方持有 mu。
func (b *Body) setSent(n int64) {
	d := n - b.sent
	b.sent = n
	if d != 0 && b.progress != nil {
		b.progress(d)
	}
}

type bodyReader struct {
	b   *Body
	gen int
	pos int64 // 由 b.mu 保护
}

func (r *bodyReader) Read(p []byte) (int, error) {
	b := r.b
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || r.gen != b.gen {
		return 0, errBodyClosed
	}
	if r.pos >= b.size {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	if left := b.size - r.pos; int64(len(p)) > left {
		p = p[:left]
	}
	n, err := b.src.ReadAt(p, r.pos)
	r.pos += int64(n)
	b.setSent(r.pos)
	if n > 0 {
		return n, nil
	}
	if err == nil || err == io.EOF {
		err = io.ErrUnexpectedEOF // 数据源在上传途中变短了
	}
	return 0, err
}

// Seek 供失败重发时回到开头。
func (r *bodyReader) Seek(off int64, whence int) (int64, error) {
	b := r.b
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || r.gen != b.gen {
		return 0, errBodyClosed
	}
	switch whence {
	case io.SeekCurrent:
		off += r.pos
	case io.SeekEnd:
		off += b.size
	}
	if off < 0 || off > b.size {
		return 0, errors.New("invalid seek offset")
	}
	r.pos = off
	b.setSent(off)
	return off, nil
}
