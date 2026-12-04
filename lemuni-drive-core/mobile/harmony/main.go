// Command harmony 把手机端绑定层编译成 C 接口的共享库（-buildmode=c-shared），给 HarmonyOS NEXT 的 NAPI 适配层
// （../harmony-napi）调用。C 声明见 ../harmony-napi/include/lemuni_drive_core.h，两边必须一致。
//
// 约定：
//   - 返回 int32 的函数 0 表示成功、-1 表示失败；失败时 *err 指向 malloc 出的说明文字（调用方用 lmd_free 释放），
//     err 可以传 NULL。
//   - 所有由本库分配、交给调用方的内存（字符串、响应体）都用 lmd_free / lmd_response_free 释放。
//   - 句柄（流、上传、事件订阅）是正整数，用完必须关闭；同一句柄不要在多个线程上同时调用。
//   - 函数都会阻塞，不要在 ArkTS 主线程上直接调用（NAPI 层放到工作线程）。
package main

/*
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

typedef struct lmd_response {
	int32_t status;
	char *headers_json;
	uint8_t *body;
	int64_t body_len;
} lmd_response;
*/
import "C"

import (
	"errors"
	"sync"
	"unsafe"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/mobile"
)

func main() {}

// ---------- 句柄表 ----------

var (
	hmu     sync.Mutex
	hnext   int64
	handles = map[int64]any{}
)

func put(v any) int64 {
	hmu.Lock()
	defer hmu.Unlock()
	hnext++
	handles[hnext] = v
	return hnext
}

func get[T any](h int64) (T, bool) {
	hmu.Lock()
	defer hmu.Unlock()
	v, ok := handles[h].(T)
	return v, ok
}

func take[T any](h int64) (T, bool) {
	hmu.Lock()
	defer hmu.Unlock()
	v, ok := handles[h].(T)
	if ok {
		delete(handles, h)
	}
	return v, ok
}

var errBadHandle = errors.New("句柄不存在或已关闭")

// ---------- 工具 ----------

func setErr(out **C.char, err error) C.int32_t {
	if out != nil && err != nil {
		*out = C.CString(err.Error())
	}
	return -1
}

func goString(p *C.char) string {
	if p == nil {
		return ""
	}
	return C.GoString(p)
}

func fillResponse(out *C.lmd_response, r *mobile.Response) {
	if out == nil {
		return
	}
	out.status = C.int32_t(r.Status)
	out.headers_json = C.CString(r.HeadersJSON)
	out.body = nil
	out.body_len = 0
	if len(r.Body) > 0 {
		out.body = (*C.uint8_t)(C.CBytes(r.Body))
		out.body_len = C.int64_t(len(r.Body))
	}
}

// ---------- 生命周期 ----------

//export lmd_version
func lmd_version() *C.char { return C.CString(mobile.Version()) }

//export lmd_start
func lmd_start(dataDir, optionsJSON *C.char, err **C.char) C.int32_t {
	if e := mobile.Start(goString(dataDir), goString(optionsJSON)); e != nil {
		return setErr(err, e)
	}
	return 0
}

//export lmd_stop
func lmd_stop(err **C.char) C.int32_t {
	if e := mobile.Stop(); e != nil {
		return setErr(err, e)
	}
	return 0
}

//export lmd_is_running
func lmd_is_running() C.int32_t {
	if mobile.IsRunning() {
		return 1
	}
	return 0
}

// ---------- 普通请求 ----------

//export lmd_call
func lmd_call(method, path, headersJSON *C.char, body *C.uint8_t, bodyLen C.int64_t, out *C.lmd_response, err **C.char) C.int32_t {
	var b []byte
	if body != nil && bodyLen > 0 {
		b = append([]byte(nil), unsafe.Slice((*byte)(unsafe.Pointer(body)), int(bodyLen))...)
	}
	r, e := mobile.Call(goString(method), goString(path), goString(headersJSON), b)
	if e != nil {
		return setErr(err, e)
	}
	fillResponse(out, r)
	return 0
}

//export lmd_response_free
func lmd_response_free(r *C.lmd_response) {
	if r == nil {
		return
	}
	C.free(unsafe.Pointer(r.headers_json))
	C.free(unsafe.Pointer(r.body))
	r.headers_json = nil
	r.body = nil
	r.body_len = 0
}

//export lmd_free
func lmd_free(p unsafe.Pointer) { C.free(p) }

// ---------- 流式响应（下载） ----------

//export lmd_stream_open
func lmd_stream_open(method, path, headersJSON *C.char, status *C.int32_t, headersOut **C.char, err **C.char) C.int64_t {
	s, e := mobile.OpenStream(goString(method), goString(path), goString(headersJSON))
	if e != nil {
		return C.int64_t(setErr(err, e))
	}
	if status != nil {
		*status = C.int32_t(s.Status)
	}
	if headersOut != nil {
		*headersOut = C.CString(s.HeadersJSON)
	}
	return C.int64_t(put(s))
}

// lmd_stream_read 把最多 cap 字节读进 buf：返回读到的字节数，0 表示读完，-1 表示出错。
//
//export lmd_stream_read
func lmd_stream_read(h C.int64_t, buf *C.uint8_t, cap C.int64_t, err **C.char) C.int64_t {
	s, ok := get[*mobile.Stream](int64(h))
	if !ok {
		return C.int64_t(setErr(err, errBadHandle))
	}
	if buf == nil || cap <= 0 {
		return C.int64_t(setErr(err, errors.New("缓冲区不正确")))
	}
	b, e := s.Read(int(min(cap, mobile.MaxReadChunk)))
	if e != nil {
		return C.int64_t(setErr(err, e))
	}
	if len(b) > 0 {
		C.memcpy(unsafe.Pointer(buf), unsafe.Pointer(&b[0]), C.size_t(len(b)))
	}
	return C.int64_t(len(b))
}

//export lmd_stream_close
func lmd_stream_close(h C.int64_t) {
	if s, ok := take[*mobile.Stream](int64(h)); ok {
		_ = s.Close()
	}
}

// ---------- 流式上传 ----------

//export lmd_upload_open
func lmd_upload_open(method, path, headersJSON *C.char, contentLength C.int64_t, err **C.char) C.int64_t {
	u, e := mobile.OpenUpload(goString(method), goString(path), goString(headersJSON), int64(contentLength))
	if e != nil {
		return C.int64_t(setErr(err, e))
	}
	return C.int64_t(put(u))
}

//export lmd_upload_write
func lmd_upload_write(h C.int64_t, p *C.uint8_t, n C.int64_t, err **C.char) C.int32_t {
	u, ok := get[*mobile.Upload](int64(h))
	if !ok {
		return setErr(err, errBadHandle)
	}
	if p == nil || n <= 0 {
		return 0
	}
	// Write 返回前内核已经把这块数据复制走，所以直接引用调用方的内存
	if e := u.Write(unsafe.Slice((*byte)(unsafe.Pointer(p)), int(n))); e != nil {
		return setErr(err, e)
	}
	return 0
}

//export lmd_upload_finish
func lmd_upload_finish(h C.int64_t, out *C.lmd_response, err **C.char) C.int32_t {
	u, ok := take[*mobile.Upload](int64(h))
	if !ok {
		return setErr(err, errBadHandle)
	}
	r, e := u.Finish()
	if e != nil {
		return setErr(err, e)
	}
	fillResponse(out, r)
	return 0
}

//export lmd_upload_abort
func lmd_upload_abort(h C.int64_t) {
	if u, ok := take[*mobile.Upload](int64(h)); ok {
		u.Abort()
	}
}

// ---------- 事件流 ----------

//export lmd_events_open
func lmd_events_open(query *C.char, err **C.char) C.int64_t {
	e, er := mobile.SubscribeEvents(goString(query))
	if er != nil {
		return C.int64_t(setErr(err, er))
	}
	return C.int64_t(put(e))
}

// lmd_events_next 阻塞到下一条事件：返回 1 并把事件 JSON 放进 *event；0 表示事件流已结束；-1 表示出错。
//
//export lmd_events_next
func lmd_events_next(h C.int64_t, event **C.char, err **C.char) C.int32_t {
	e, ok := get[*mobile.Events](int64(h))
	if !ok {
		return setErr(err, errBadHandle)
	}
	s, er := e.Next()
	if er != nil {
		return setErr(err, er)
	}
	if s == "" {
		return 0
	}
	if event != nil {
		*event = C.CString(s)
	}
	return 1
}

// lmd_events_close 结束订阅；阻塞在 lmd_events_next 上的线程会返回 0。
//
//export lmd_events_close
func lmd_events_close(h C.int64_t) {
	if e, ok := take[*mobile.Events](int64(h)); ok {
		_ = e.Close()
	}
}
