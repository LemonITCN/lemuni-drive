/*
 * LemuniDrive 内核的 NAPI 适配层（HarmonyOS NEXT）：把 libLemuniDriveCore.so 的 C 接口暴露给 ArkTS。
 * ArkTS 用法与类型见 ../types/liblemunidrive_napi/Index.d.ts。
 *
 * 线程模型：内核函数都会阻塞（事件流会一直阻塞到有事件），所以每个异步调用起一个独立的分离线程执行，
 * 完成后经线程安全函数回到 ArkTS 线程兑现 Promise；不占用系统的工作线程池，长时间阻塞也不会饿死其他任务。
 *
 * MIT License. Copyright (c) LemonITCN.
 */
#include <pthread.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include "napi/native_api.h"
#include "lemuni_drive_core.h"

#define LMD_MAX_READ (4 * 1024 * 1024)

typedef enum {
    OP_START,
    OP_STOP,
    OP_CALL,
    OP_STREAM_OPEN,
    OP_STREAM_READ,
    OP_UPLOAD_OPEN,
    OP_UPLOAD_WRITE,
    OP_UPLOAD_FINISH,
    OP_EVENTS_OPEN,
    OP_EVENTS_NEXT,
} op_kind;

typedef struct op {
    op_kind kind;
    napi_deferred deferred;
    napi_threadsafe_function tsfn;

    /* 输入 */
    char *a; /* method / data_dir / query */
    char *b; /* path / options_json */
    char *c; /* headers_json */
    uint8_t *data;
    int64_t len;
    int64_t handle;

    /* 输出 */
    int32_t rc;
    int64_t rc64;
    char *err;
    lmd_response resp;
    int32_t status;
    char *headers;
    char *event;
} op;

static void op_free(op *o)
{
    if (o == NULL) {
        return;
    }
    free(o->a);
    free(o->b);
    free(o->c);
    free(o->data);
    if (o->err != NULL) {
        lmd_free(o->err);
    }
    if (o->headers != NULL) {
        lmd_free(o->headers);
    }
    if (o->event != NULL) {
        lmd_free(o->event);
    }
    lmd_response_free(&o->resp);
    free(o);
}

/* ---------- 参数工具 ---------- */

static napi_value throw_type(napi_env env, const char *msg)
{
    napi_throw_type_error(env, NULL, msg);
    return NULL;
}

/* 读字符串参数；undefined / null 返回 NULL 且 *ok=1；类型不对 *ok=0。返回值用 free 释放。 */
static char *arg_string(napi_env env, napi_value v, int *ok)
{
    napi_valuetype t;
    *ok = 1;
    if (v == NULL || napi_typeof(env, v, &t) != napi_ok || t == napi_undefined || t == napi_null) {
        return NULL;
    }
    if (t != napi_string) {
        *ok = 0;
        return NULL;
    }
    size_t n = 0;
    if (napi_get_value_string_utf8(env, v, NULL, 0, &n) != napi_ok) {
        *ok = 0;
        return NULL;
    }
    char *s = (char *)malloc(n + 1);
    if (s == NULL) {
        *ok = 0;
        return NULL;
    }
    if (napi_get_value_string_utf8(env, v, s, n + 1, &n) != napi_ok) {
        free(s);
        *ok = 0;
        return NULL;
    }
    s[n] = '\0';
    return s;
}

static int arg_int64(napi_env env, napi_value v, int64_t *out)
{
    napi_valuetype t;
    if (v == NULL || napi_typeof(env, v, &t) != napi_ok || t != napi_number) {
        return 0;
    }
    return napi_get_value_int64(env, v, out) == napi_ok;
}

/* 读二进制参数（ArrayBuffer、TypedArray 或字符串），复制一份；undefined / null 为空。 */
static int arg_bytes(napi_env env, napi_value v, uint8_t **out, int64_t *len)
{
    napi_valuetype t;
    bool is = false;
    void *p = NULL;
    size_t n = 0;
    *out = NULL;
    *len = 0;
    if (v == NULL || napi_typeof(env, v, &t) != napi_ok || t == napi_undefined || t == napi_null) {
        return 1;
    }
    if (t == napi_string) {
        int ok = 0;
        char *s = arg_string(env, v, &ok);
        if (!ok) {
            return 0;
        }
        *out = (uint8_t *)s;
        *len = (int64_t)strlen(s);
        return 1;
    }
    if (napi_is_arraybuffer(env, v, &is) == napi_ok && is) {
        if (napi_get_arraybuffer_info(env, v, &p, &n) != napi_ok) {
            return 0;
        }
    } else if (napi_is_typedarray(env, v, &is) == napi_ok && is) {
        napi_typedarray_type tt;
        size_t elems = 0, off = 0;
        napi_value ab;
        if (napi_get_typedarray_info(env, v, &tt, &elems, &p, &ab, &off) != napi_ok) {
            return 0;
        }
        size_t width = 1;
        switch (tt) {
            case napi_int16_array:
            case napi_uint16_array:
                width = 2;
                break;
            case napi_int32_array:
            case napi_uint32_array:
            case napi_float32_array:
                width = 4;
                break;
            case napi_float64_array:
            case napi_bigint64_array:
            case napi_biguint64_array:
                width = 8;
                break;
            default:
                width = 1;
                break;
        }
        n = elems * width;
    } else {
        return 0;
    }
    if (n == 0) {
        return 1;
    }
    *out = (uint8_t *)malloc(n);
    if (*out == NULL) {
        return 0;
    }
    memcpy(*out, p, n);
    *len = (int64_t)n;
    return 1;
}

static napi_value make_string(napi_env env, const char *s)
{
    napi_value v;
    napi_create_string_utf8(env, s != NULL ? s : "", NAPI_AUTO_LENGTH, &v);
    return v;
}

static napi_value make_buffer(napi_env env, const uint8_t *p, int64_t n)
{
    napi_value ab;
    void *dst = NULL;
    if (n < 0) {
        n = 0;
    }
    napi_create_arraybuffer(env, (size_t)n, &dst, &ab);
    if (n > 0 && dst != NULL && p != NULL) {
        memcpy(dst, p, (size_t)n);
    }
    return ab;
}

static napi_value make_response(napi_env env, const lmd_response *r)
{
    napi_value obj, st;
    napi_create_object(env, &obj);
    napi_create_int32(env, r->status, &st);
    napi_set_named_property(env, obj, "status", st);
    napi_set_named_property(env, obj, "headersJSON", make_string(env, r->headers_json));
    napi_set_named_property(env, obj, "body", make_buffer(env, r->body, r->body_len));
    return obj;
}

/* ---------- 异步执行 ---------- */

static void op_exec(op *o)
{
    switch (o->kind) {
        case OP_START:
            o->rc = lmd_start(o->a, o->b, &o->err);
            break;
        case OP_STOP:
            o->rc = lmd_stop(&o->err);
            break;
        case OP_CALL:
            o->rc = lmd_call(o->a, o->b, o->c, o->data, o->len, &o->resp, &o->err);
            break;
        case OP_STREAM_OPEN:
            o->rc64 = lmd_stream_open(o->a, o->b, o->c, &o->status, &o->headers, &o->err);
            o->rc = o->rc64 > 0 ? 0 : -1;
            break;
        case OP_STREAM_READ:
            o->data = (uint8_t *)malloc((size_t)o->len);
            if (o->data == NULL) {
                o->rc = -1;
                break;
            }
            o->rc64 = lmd_stream_read(o->handle, o->data, o->len, &o->err);
            o->rc = o->rc64 >= 0 ? 0 : -1;
            break;
        case OP_UPLOAD_OPEN:
            o->rc64 = lmd_upload_open(o->a, o->b, o->c, o->len, &o->err);
            o->rc = o->rc64 > 0 ? 0 : -1;
            break;
        case OP_UPLOAD_WRITE:
            o->rc = lmd_upload_write(o->handle, o->data, o->len, &o->err);
            break;
        case OP_UPLOAD_FINISH:
            o->rc = lmd_upload_finish(o->handle, &o->resp, &o->err);
            break;
        case OP_EVENTS_OPEN:
            o->rc64 = lmd_events_open(o->a, &o->err);
            o->rc = o->rc64 > 0 ? 0 : -1;
            break;
        case OP_EVENTS_NEXT:
            o->rc = lmd_events_next(o->handle, &o->event, &o->err);
            break;
    }
}

/* 在 ArkTS 线程上兑现 Promise。 */
static void op_complete(napi_env env, napi_value js_cb, void *context, void *data)
{
    (void)js_cb;
    (void)context;
    op *o = (op *)data;
    if (env == NULL) {
        /* 环境已经销毁（Ability 退出），只释放内存 */
        op_free(o);
        return;
    }
    if (o->rc < 0) {
        napi_value err;
        napi_create_error(env, NULL, make_string(env, o->err != NULL ? o->err : "LemuniDrive 内核调用失败"), &err);
        napi_reject_deferred(env, o->deferred, err);
        op_free(o);
        return;
    }
    napi_value result = NULL;
    switch (o->kind) {
        case OP_START:
        case OP_STOP:
        case OP_UPLOAD_WRITE:
            napi_get_undefined(env, &result);
            break;
        case OP_CALL:
        case OP_UPLOAD_FINISH:
            result = make_response(env, &o->resp);
            break;
        case OP_STREAM_OPEN: {
            napi_value h, st;
            napi_create_object(env, &result);
            napi_create_int64(env, o->rc64, &h);
            napi_create_int32(env, o->status, &st);
            napi_set_named_property(env, result, "handle", h);
            napi_set_named_property(env, result, "status", st);
            napi_set_named_property(env, result, "headersJSON", make_string(env, o->headers));
            break;
        }
        case OP_STREAM_READ:
            result = make_buffer(env, o->data, o->rc64);
            break;
        case OP_UPLOAD_OPEN:
        case OP_EVENTS_OPEN:
            napi_create_int64(env, o->rc64, &result);
            break;
        case OP_EVENTS_NEXT:
            result = make_string(env, o->rc == 1 ? o->event : "");
            break;
    }
    napi_resolve_deferred(env, o->deferred, result);
    op_free(o);
}

static void *op_thread(void *arg)
{
    op *o = (op *)arg;
    op_exec(o);
    napi_call_threadsafe_function(o->tsfn, o, napi_tsfn_blocking);
    napi_release_threadsafe_function(o->tsfn, napi_tsfn_release);
    return NULL;
}

/* 起线程执行 o，返回 Promise；失败时释放 o 并抛错。 */
static napi_value op_run(napi_env env, op *o)
{
    napi_value promise, name;
    if (napi_create_promise(env, &o->deferred, &promise) != napi_ok) {
        op_free(o);
        napi_throw_error(env, NULL, "创建 Promise 失败");
        return NULL;
    }
    napi_create_string_utf8(env, "LemuniDriveCore", NAPI_AUTO_LENGTH, &name);
    if (napi_create_threadsafe_function(env, NULL, NULL, name, 0, 1, NULL, NULL, NULL, op_complete, &o->tsfn) != napi_ok) {
        napi_value err;
        napi_create_error(env, NULL, make_string(env, "创建线程安全函数失败"), &err);
        napi_reject_deferred(env, o->deferred, err);
        op_free(o);
        return promise;
    }
    pthread_attr_t attr;
    pthread_t th;
    pthread_attr_init(&attr);
    pthread_attr_setdetachstate(&attr, PTHREAD_CREATE_DETACHED);
    int rc = pthread_create(&th, &attr, op_thread, o);
    pthread_attr_destroy(&attr);
    if (rc != 0) {
        napi_value err;
        napi_release_threadsafe_function(o->tsfn, napi_tsfn_abort);
        napi_create_error(env, NULL, make_string(env, "创建线程失败"), &err);
        napi_reject_deferred(env, o->deferred, err);
        op_free(o);
    }
    return promise;
}

static op *op_new(op_kind k)
{
    op *o = (op *)calloc(1, sizeof(op));
    if (o != NULL) {
        o->kind = k;
    }
    return o;
}

/* ---------- 导出函数 ---------- */

#define GET_ARGS(n)                                              \
    size_t argc = (n);                                           \
    napi_value argv[(n) > 0 ? (n) : 1] = {0};                    \
    napi_get_cb_info(env, info, &argc, argv, NULL, NULL);        \
    for (size_t i_ = argc; i_ < (size_t)(n); i_++) {             \
        argv[i_] = NULL;                                         \
    }

#define NEW_OP(var, kind)                                        \
    op *var = op_new(kind);                                      \
    if (var == NULL) {                                           \
        napi_throw_error(env, NULL, "内存不足");                 \
        return NULL;                                             \
    }

static napi_value js_version(napi_env env, napi_callback_info info)
{
    (void)info;
    char *v = lmd_version();
    napi_value r = make_string(env, v);
    lmd_free(v);
    return r;
}

static napi_value js_is_running(napi_env env, napi_callback_info info)
{
    (void)info;
    napi_value r;
    napi_get_boolean(env, lmd_is_running() == 1, &r);
    return r;
}

/* start(dataDir: string, optionsJSON?: string): Promise<void> */
static napi_value js_start(napi_env env, napi_callback_info info)
{
    GET_ARGS(2);
    int ok1, ok2;
    char *dir = arg_string(env, argv[0], &ok1);
    char *opt = arg_string(env, argv[1], &ok2);
    if (!ok1 || !ok2 || dir == NULL) {
        free(dir);
        free(opt);
        return throw_type(env, "start(dataDir: string, optionsJSON?: string)");
    }
    NEW_OP(o, OP_START);
    o->a = dir;
    o->b = opt;
    return op_run(env, o);
}

/* stop(): Promise<void> */
static napi_value js_stop(napi_env env, napi_callback_info info)
{
    (void)info;
    NEW_OP(o, OP_STOP);
    return op_run(env, o);
}

/* 解析 (method, path, headersJSON?) 三个字符串参数。 */
static int req_args(napi_env env, napi_value *argv, char **m, char **p, char **h)
{
    int ok1, ok2, ok3;
    *m = arg_string(env, argv[0], &ok1);
    *p = arg_string(env, argv[1], &ok2);
    *h = arg_string(env, argv[2], &ok3);
    if (!ok1 || !ok2 || !ok3 || *m == NULL || *p == NULL) {
        free(*m);
        free(*p);
        free(*h);
        return 0;
    }
    return 1;
}

/* call(method, path, headersJSON?, body?): Promise<Response> */
static napi_value js_call(napi_env env, napi_callback_info info)
{
    GET_ARGS(4);
    char *m, *p, *h;
    if (!req_args(env, argv, &m, &p, &h)) {
        return throw_type(env, "call(method: string, path: string, headersJSON?: string, body?: ArrayBuffer | Uint8Array | string)");
    }
    uint8_t *body = NULL;
    int64_t len = 0;
    if (!arg_bytes(env, argv[3], &body, &len)) {
        free(m);
        free(p);
        free(h);
        return throw_type(env, "body 必须是 ArrayBuffer、Uint8Array 或字符串");
    }
    NEW_OP(o, OP_CALL);
    o->a = m;
    o->b = p;
    o->c = h;
    o->data = body;
    o->len = len;
    return op_run(env, o);
}

/* streamOpen(method, path, headersJSON?): Promise<{handle, status, headersJSON}> */
static napi_value js_stream_open(napi_env env, napi_callback_info info)
{
    GET_ARGS(3);
    char *m, *p, *h;
    if (!req_args(env, argv, &m, &p, &h)) {
        return throw_type(env, "streamOpen(method: string, path: string, headersJSON?: string)");
    }
    NEW_OP(o, OP_STREAM_OPEN);
    o->a = m;
    o->b = p;
    o->c = h;
    return op_run(env, o);
}

/* streamRead(handle, max?): Promise<ArrayBuffer>（长度 0 表示读完） */
static napi_value js_stream_read(napi_env env, napi_callback_info info)
{
    GET_ARGS(2);
    int64_t h = 0, max = 1024 * 1024;
    if (!arg_int64(env, argv[0], &h)) {
        return throw_type(env, "streamRead(handle: number, max?: number)");
    }
    if (argc > 1 && argv[1] != NULL) {
        napi_valuetype t;
        napi_typeof(env, argv[1], &t);
        if (t != napi_undefined && t != napi_null && !arg_int64(env, argv[1], &max)) {
            return throw_type(env, "max 必须是数字");
        }
    }
    if (max <= 0 || max > LMD_MAX_READ) {
        max = LMD_MAX_READ;
    }
    NEW_OP(o, OP_STREAM_READ);
    o->handle = h;
    o->len = max;
    return op_run(env, o);
}

/* streamClose(handle): void */
static napi_value js_stream_close(napi_env env, napi_callback_info info)
{
    GET_ARGS(1);
    int64_t h = 0;
    if (arg_int64(env, argv[0], &h)) {
        lmd_stream_close(h);
    }
    return NULL;
}

/* uploadOpen(method, path, headersJSON?, contentLength?): Promise<number> */
static napi_value js_upload_open(napi_env env, napi_callback_info info)
{
    GET_ARGS(4);
    char *m, *p, *h;
    if (!req_args(env, argv, &m, &p, &h)) {
        return throw_type(env, "uploadOpen(method: string, path: string, headersJSON?: string, contentLength?: number)");
    }
    int64_t cl = -1;
    if (argv[3] != NULL && !arg_int64(env, argv[3], &cl)) {
        napi_valuetype t;
        napi_typeof(env, argv[3], &t);
        if (t != napi_undefined && t != napi_null) {
            free(m);
            free(p);
            free(h);
            return throw_type(env, "contentLength 必须是数字");
        }
        cl = -1;
    }
    NEW_OP(o, OP_UPLOAD_OPEN);
    o->a = m;
    o->b = p;
    o->c = h;
    o->len = cl;
    return op_run(env, o);
}

/* uploadWrite(handle, data): Promise<void> */
static napi_value js_upload_write(napi_env env, napi_callback_info info)
{
    GET_ARGS(2);
    int64_t h = 0;
    if (!arg_int64(env, argv[0], &h)) {
        return throw_type(env, "uploadWrite(handle: number, data: ArrayBuffer | Uint8Array)");
    }
    uint8_t *data = NULL;
    int64_t len = 0;
    if (!arg_bytes(env, argv[1], &data, &len)) {
        return throw_type(env, "data 必须是 ArrayBuffer、Uint8Array 或字符串");
    }
    NEW_OP(o, OP_UPLOAD_WRITE);
    o->handle = h;
    o->data = data;
    o->len = len;
    return op_run(env, o);
}

/* uploadFinish(handle): Promise<Response> */
static napi_value js_upload_finish(napi_env env, napi_callback_info info)
{
    GET_ARGS(1);
    int64_t h = 0;
    if (!arg_int64(env, argv[0], &h)) {
        return throw_type(env, "uploadFinish(handle: number)");
    }
    NEW_OP(o, OP_UPLOAD_FINISH);
    o->handle = h;
    return op_run(env, o);
}

/* uploadAbort(handle): void */
static napi_value js_upload_abort(napi_env env, napi_callback_info info)
{
    GET_ARGS(1);
    int64_t h = 0;
    if (arg_int64(env, argv[0], &h)) {
        lmd_upload_abort(h);
    }
    return NULL;
}

/* eventsOpen(query?): Promise<number> */
static napi_value js_events_open(napi_env env, napi_callback_info info)
{
    GET_ARGS(1);
    int ok;
    char *qs = arg_string(env, argv[0], &ok);
    if (!ok) {
        return throw_type(env, "eventsOpen(query?: string)");
    }
    NEW_OP(o, OP_EVENTS_OPEN);
    o->a = qs;
    return op_run(env, o);
}

/* eventsNext(handle): Promise<string>（空字符串表示事件流已结束） */
static napi_value js_events_next(napi_env env, napi_callback_info info)
{
    GET_ARGS(1);
    int64_t h = 0;
    if (!arg_int64(env, argv[0], &h)) {
        return throw_type(env, "eventsNext(handle: number)");
    }
    NEW_OP(o, OP_EVENTS_NEXT);
    o->handle = h;
    return op_run(env, o);
}

/* eventsClose(handle): void */
static napi_value js_events_close(napi_env env, napi_callback_info info)
{
    GET_ARGS(1);
    int64_t h = 0;
    if (arg_int64(env, argv[0], &h)) {
        lmd_events_close(h);
    }
    return NULL;
}

static napi_value Init(napi_env env, napi_value exports)
{
    napi_property_descriptor desc[] = {
        {"version", NULL, js_version, NULL, NULL, NULL, napi_default, NULL},
        {"isRunning", NULL, js_is_running, NULL, NULL, NULL, napi_default, NULL},
        {"start", NULL, js_start, NULL, NULL, NULL, napi_default, NULL},
        {"stop", NULL, js_stop, NULL, NULL, NULL, napi_default, NULL},
        {"call", NULL, js_call, NULL, NULL, NULL, napi_default, NULL},
        {"streamOpen", NULL, js_stream_open, NULL, NULL, NULL, napi_default, NULL},
        {"streamRead", NULL, js_stream_read, NULL, NULL, NULL, napi_default, NULL},
        {"streamClose", NULL, js_stream_close, NULL, NULL, NULL, napi_default, NULL},
        {"uploadOpen", NULL, js_upload_open, NULL, NULL, NULL, napi_default, NULL},
        {"uploadWrite", NULL, js_upload_write, NULL, NULL, NULL, napi_default, NULL},
        {"uploadFinish", NULL, js_upload_finish, NULL, NULL, NULL, napi_default, NULL},
        {"uploadAbort", NULL, js_upload_abort, NULL, NULL, NULL, napi_default, NULL},
        {"eventsOpen", NULL, js_events_open, NULL, NULL, NULL, napi_default, NULL},
        {"eventsNext", NULL, js_events_next, NULL, NULL, NULL, napi_default, NULL},
        {"eventsClose", NULL, js_events_close, NULL, NULL, NULL, napi_default, NULL},
    };
    napi_define_properties(env, exports, sizeof(desc) / sizeof(desc[0]), desc);
    return exports;
}

static napi_module lemunidrive_module = {
    .nm_version = 1,
    .nm_flags = 0,
    .nm_filename = NULL,
    .nm_register_func = Init,
    .nm_modname = "lemunidrive_napi",
    .nm_priv = NULL,
    .reserved = {0},
};

__attribute__((constructor)) static void lemunidrive_register(void)
{
    napi_module_register(&lemunidrive_module);
}
