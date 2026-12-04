package mobile

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
)

// ErrClosed 表示流已经关闭。
var ErrClosed = errors.New("流已关闭")

// MaxReadChunk 是 Stream.Read 单次最多返回的字节数。
const MaxReadChunk = 4 << 20

// ---------- 下载与其他流式响应 ----------

// Stream 是一个流式响应（大文件下载、任意长响应）。OpenStream 返回时响应头已经就绪，
// 之后用 Read 分块取响应体，读完或不再需要时必须 Close。
type Stream struct {
	// Status 是 HTTP 状态码。
	Status int
	// HeadersJSON 是响应头 JSON（同 Response.HeadersJSON）。
	HeadersJSON string

	in     *instance
	cancel context.CancelFunc
	pr     *io.PipeReader
	pw     *io.PipeWriter
	done   chan struct{}
	once   sync.Once
	readMu sync.Mutex
}

// OpenStream 发起请求并在响应头就绪后返回，响应体经 Read 分块读取（例如 GET /api/v1/fs/content?path=…，
// 可带 Range 请求头）。接口层的错误同样以 Status 与响应体给出。
func OpenStream(method, path, headersJSON string) (*Stream, error) {
	return openStream(method, path, headersJSON)
}

func openStream(method, path, headersJSON string) (*Stream, error) {
	in, err := begin()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(in.reqCtx)
	r, err := newRequest(ctx, method, path, headersJSON, http.NoBody, 0)
	if err != nil {
		cancel()
		in.end()
		return nil, err
	}
	pr, pw := io.Pipe()
	s := &Stream{in: in, cancel: cancel, pr: pr, pw: pw, done: make(chan struct{})}
	if !in.track(s) {
		cancel()
		in.end()
		return nil, ErrNotRunning
	}
	w := &pipeWriter{header: http.Header{}, pw: pw, ready: make(chan struct{})}
	go func() {
		defer close(s.done)
		defer in.end()
		in.handler.ServeHTTP(w, r)
		w.markReady(http.StatusOK)
		_ = pw.Close()
	}()
	select {
	case <-w.ready:
	case <-ctx.Done():
		s.Close()
		return nil, ErrNotRunning
	}
	s.Status = w.status
	s.HeadersJSON = encodeHeaders(w.snapshot)
	return s, nil
}

// Read 读取最多 max 字节的响应体（max <= 0 或超过 MaxReadChunk 时按 MaxReadChunk）。
// 返回空切片表示响应体已经读完。
func (s *Stream) Read(max int) ([]byte, error) {
	if max <= 0 || max > MaxReadChunk {
		max = MaxReadChunk
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()
	buf := make([]byte, max)
	n, err := s.pr.Read(buf)
	if n > 0 {
		return buf[:n], nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		return []byte{}, nil
	}
	if errors.Is(err, io.ErrClosedPipe) {
		return nil, ErrClosed
	}
	return nil, err
}

// Close 结束请求并释放资源（可重复调用）。
func (s *Stream) Close() error {
	s.abort(ErrClosed)
	return nil
}

func (s *Stream) abort(err error) {
	s.once.Do(func() {
		s.cancel()
		// 关闭读端让处理器卡住的 Write 立即返回
		_ = s.pr.CloseWithError(err)
		s.in.untrack(s)
	})
}

// pipeWriter 是把响应体写进管道的 ResponseWriter。写入会阻塞到对方读走（天然背压）。
type pipeWriter struct {
	header   http.Header
	snapshot http.Header
	status   int
	pw       *io.PipeWriter
	ready    chan struct{}
	once     sync.Once
}

func (w *pipeWriter) Header() http.Header { return w.header }

func (w *pipeWriter) markReady(code int) {
	w.once.Do(func() {
		w.status = code
		w.snapshot = w.header.Clone()
		close(w.ready)
	})
}

func (w *pipeWriter) WriteHeader(code int) {
	if code >= 100 && code < 200 {
		return
	}
	if code < 100 || code > 999 {
		code = http.StatusInternalServerError
	}
	w.markReady(code)
}

func (w *pipeWriter) Write(p []byte) (int, error) {
	w.markReady(http.StatusOK)
	return w.pw.Write(p)
}

func (w *pipeWriter) Flush() { w.markReady(http.StatusOK) }

// ---------- 上传 ----------

// Upload 是一个流式上传请求（PUT /api/v1/fs/content?path=…、PUT /api/v1/uploads/{id}?offset=… 等）：
// 用 Write 分块写请求体，写完调用 Finish 取响应；中途放弃调用 Abort。
type Upload struct {
	in     *instance
	cancel context.CancelFunc
	pr     *io.PipeReader
	pw     *io.PipeWriter
	rec    *recorder
	done   chan struct{}
	once   sync.Once
	wmu    sync.Mutex
}

// OpenUpload 发起一个请求体流式写入的请求。contentLength 为请求体总长度，未知时传 -1。
func OpenUpload(method, path, headersJSON string, contentLength int64) (*Upload, error) {
	in, err := begin()
	if err != nil {
		return nil, err
	}
	if isEventsPath(path) {
		in.end()
		return nil, errors.New("事件流请用 SubscribeEvents")
	}
	if contentLength < 0 {
		contentLength = -1
	}
	ctx, cancel := context.WithCancel(in.reqCtx)
	pr, pw := io.Pipe()
	r, err := newRequest(ctx, method, path, headersJSON, pr, contentLength)
	if err != nil {
		cancel()
		in.end()
		return nil, err
	}
	if contentLength == 0 {
		// newRequest 把空请求体换成了 NoBody，这里仍然保留管道以便 Finish 统一处理
		r.Body = pr
	}
	u := &Upload{in: in, cancel: cancel, pr: pr, pw: pw, rec: &recorder{header: http.Header{}, limit: MaxCallResponse}, done: make(chan struct{})}
	if !in.track(u) {
		cancel()
		in.end()
		return nil, ErrNotRunning
	}
	go func() {
		defer close(u.done)
		defer in.end()
		in.handler.ServeHTTP(u.rec, r)
		// 处理器提前结束（出错或不需要请求体）：让后续 Write 立即失败而不是永远阻塞
		_ = pr.CloseWithError(errUploadEnded)
	}()
	return u, nil
}

var errUploadEnded = errors.New("服务端已结束请求，请调用 Finish 查看结果")

// Write 写一块请求体，阻塞到内核读走。服务端已经结束请求时返回错误（调用 Finish 取结果）。
func (u *Upload) Write(p []byte) error {
	u.wmu.Lock()
	defer u.wmu.Unlock()
	if len(p) == 0 {
		return nil
	}
	_, err := u.pw.Write(p)
	return err
}

// Finish 结束请求体，等待处理完成并返回响应。
func (u *Upload) Finish() (*Response, error) {
	u.wmu.Lock()
	_ = u.pw.Close()
	u.wmu.Unlock()
	<-u.done
	u.once.Do(func() {
		u.cancel()
		u.in.untrack(u)
	})
	if u.rec.overflow {
		return nil, errors.New("响应过大")
	}
	if u.rec.status == 0 {
		// 被 Abort 或内核停止时处理器可能没写任何响应
		select {
		case <-u.in.reqCtx.Done():
			return nil, ErrNotRunning
		default:
		}
		u.rec.status = http.StatusOK
	}
	return &Response{Status: u.rec.status, HeadersJSON: encodeHeaders(u.rec.sent()), Body: u.rec.buf.Bytes()}, nil
}

// Abort 放弃上传（可重复调用）。
func (u *Upload) Abort() { u.abort(ErrClosed) }

func (u *Upload) abort(err error) {
	u.once.Do(func() {
		u.cancel()
		_ = u.pw.CloseWithError(err)
		u.in.untrack(u)
	})
}

// ---------- 事件流 ----------

// Events 是事件流订阅（GET /api/v1/events，SSE）。用 Next 逐条取事件，不再需要时必须 Close。
type Events struct {
	s  *Stream
	br *bufio.Reader
	mu sync.Mutex
}

// SubscribeEvents 订阅事件流。query 为附加的查询参数（不带 ?，可为空）。
func SubscribeEvents(query string) (*Events, error) {
	path := "/api/v1/events"
	if q := strings.TrimPrefix(strings.TrimSpace(query), "?"); q != "" {
		path += "?" + q
	}
	s, err := openStream(http.MethodGet, path, "")
	if err != nil {
		return nil, err
	}
	if s.Status != http.StatusOK {
		b, _ := s.Read(64 << 10)
		s.Close()
		return nil, errors.New("订阅事件流失败：" + strings.TrimSpace(string(b)))
	}
	return &Events{s: s, br: bufio.NewReaderSize(&streamReader{s: s}, 64<<10)}, nil
}

// Next 阻塞到下一条事件，返回 JSON：{"event": "task.updated", "data": {...}}（data 为接口给出的原始 JSON）。
// 事件流结束（Close、内核停止）时返回空字符串与 nil。
func (e *Events) Next() (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var typ string
	var data []string
	for {
		line, err := e.br.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, ErrClosed) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, ErrNotRunning) {
				return "", nil
			}
			return "", err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if len(data) == 0 {
				typ = ""
				continue
			}
			raw := strings.Join(data, "\n")
			if typ == "" {
				typ = "message"
			}
			var payload json.RawMessage
			if json.Valid([]byte(raw)) {
				payload = json.RawMessage(raw)
			} else {
				b, _ := json.Marshal(raw)
				payload = b
			}
			out, err := json.Marshal(struct {
				Event string          `json:"event"`
				Data  json.RawMessage `json:"data"`
			}{typ, payload})
			if err != nil {
				return "", err
			}
			return string(out), nil
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			typ = value
		case "data":
			data = append(data, value)
		}
	}
}

// Close 结束订阅（可重复调用；会让阻塞中的 Next 返回）。
func (e *Events) Close() error { return e.s.Close() }

// streamReader 把 Stream 适配成 io.Reader。
type streamReader struct{ s *Stream }

func (r *streamReader) Read(p []byte) (int, error) {
	n, err := r.s.pr.Read(p)
	if n == 0 && err == nil {
		return 0, io.EOF
	}
	return n, err
}
