package mobile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Host 是进程内请求使用的 Host（只用于报文格式，不参与鉴权）。
const Host = "lemuni-drive.local"

// MaxCallResponse 是 Call 缓冲的响应体上限；更大的响应（下载文件）请用 OpenStream。
const MaxCallResponse = 64 << 20

// Response 是一次进程内请求的结果。
type Response struct {
	// Status 是 HTTP 状态码。
	Status int
	// HeadersJSON 是响应头，JSON 对象：{"Content-Type": ["application/json"], ...}。
	HeadersJSON string
	// Body 是响应体。
	Body []byte
}

// Call 发起一次进程内请求并返回完整响应。method 如 "GET"；path 以 / 开头，可带查询参数，
// 例如 "/api/v1/fs/list?path=%2Foss"；headersJSON 为空或 JSON 对象（值可以是字符串或字符串数组）；
// body 为请求体（可为空）。接口层的错误（4xx/5xx）照常放在 Status 与 Body 里返回，
// 只有内核没运行、参数不正确、响应超过 MaxCallResponse 时才返回 error。
// 事件流（/api/v1/events）请用 SubscribeEvents，大文件读写请用 OpenStream / OpenUpload。
func Call(method, path, headersJSON string, body []byte) (*Response, error) {
	in, err := begin()
	if err != nil {
		return nil, err
	}
	defer in.end()
	if isEventsPath(path) {
		return nil, errors.New("事件流请用 SubscribeEvents")
	}
	r, err := newRequest(in.reqCtx, method, path, headersJSON, bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, err
	}
	rec := &recorder{header: http.Header{}, limit: MaxCallResponse}
	in.handler.ServeHTTP(rec, r)
	if rec.overflow {
		return nil, fmt.Errorf("响应超过 %d 字节，请用 OpenStream 读取", MaxCallResponse)
	}
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	return &Response{Status: rec.status, HeadersJSON: encodeHeaders(rec.sent()), Body: rec.buf.Bytes()}, nil
}

// newRequest 构造进程内请求。contentLength 为 -1 表示未知。
func newRequest(ctx context.Context, method, path, headersJSON string, body io.Reader, contentLength int64) (*http.Request, error) {
	method = strings.ToUpper(strings.TrimSpace(method))
	if method == "" {
		method = http.MethodGet
	}
	for _, c := range method {
		if c < 'A' || c > 'Z' {
			return nil, errors.New("请求方法不正确")
		}
	}
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return nil, errors.New("路径必须以单个 / 开头，例如 /api/v1/info")
	}
	if strings.ContainsAny(path, "\r\n") {
		return nil, errors.New("路径不能包含换行")
	}
	h, err := decodeHeaders(headersJSON)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, method, "http://"+Host+path, body)
	if err != nil {
		return nil, fmt.Errorf("请求地址不正确：%w", err)
	}
	for k, vs := range h {
		for _, v := range vs {
			r.Header.Add(k, v)
		}
	}
	r.Host = Host
	r.RemoteAddr = "local"
	r.RequestURI = path
	r.ContentLength = contentLength
	if contentLength == 0 {
		r.Body = http.NoBody
	}
	return r, nil
}

func isEventsPath(path string) bool {
	p := path
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	return strings.TrimSuffix(p, "/") == "/api/v1/events"
}

// decodeHeaders 解析请求头 JSON：值可以是字符串或字符串数组。
func decodeHeaders(s string) (http.Header, error) {
	h := http.Header{}
	s = strings.TrimSpace(s)
	if s == "" || s == "null" {
		return h, nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return nil, fmt.Errorf("请求头不是合法的 JSON 对象：%w", err)
	}
	for k, v := range raw {
		if k == "" || strings.ContainsAny(k, "\r\n:") {
			return nil, errors.New("请求头名称不正确")
		}
		var one string
		if err := json.Unmarshal(v, &one); err == nil {
			if strings.ContainsAny(one, "\r\n") {
				return nil, errors.New("请求头的值不能包含换行")
			}
			h.Add(k, one)
			continue
		}
		var many []string
		if err := json.Unmarshal(v, &many); err != nil {
			return nil, fmt.Errorf("请求头 %s 的值必须是字符串或字符串数组", k)
		}
		for _, x := range many {
			if strings.ContainsAny(x, "\r\n") {
				return nil, errors.New("请求头的值不能包含换行")
			}
			h.Add(k, x)
		}
	}
	return h, nil
}

func encodeHeaders(h http.Header) string {
	if h == nil {
		h = http.Header{}
	}
	b, err := json.Marshal(h)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// recorder 是缓冲整个响应的 ResponseWriter（实现 Flusher，以便流式处理器也能工作）。
type recorder struct {
	header   http.Header
	snapshot http.Header
	status   int
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(code int) {
	if r.status != 0 {
		return
	}
	if code < 100 || code > 999 {
		code = http.StatusInternalServerError
	}
	if code < 200 {
		// 1xx 信息性响应不是最终状态
		return
	}
	r.status = code
	r.snapshot = r.header.Clone()
}

func (r *recorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.WriteHeader(http.StatusOK)
	}
	if r.limit > 0 && r.buf.Len()+len(p) > r.limit {
		r.overflow = true
		return 0, errors.New("响应过大")
	}
	return r.buf.Write(p)
}

func (r *recorder) Flush() {
	if r.status == 0 {
		r.WriteHeader(http.StatusOK)
	}
}

// sent 返回实际发出的响应头（WriteHeader 时的快照）。
func (r *recorder) sent() http.Header {
	if r.snapshot != nil {
		return r.snapshot
	}
	return r.header
}
