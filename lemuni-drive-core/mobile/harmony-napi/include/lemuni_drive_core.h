/*
 * LemuniDrive 内核的 C 接口（libLemuniDriveCore.so，由 lemuni-drive-core/mobile/harmony 以 -buildmode=c-shared 编译）。
 * 与 mobile/harmony/main.go 的导出函数一一对应，改动时两边一起改（scripts/build-mobile-harmony.sh 会核对导出符号）。
 *
 * 约定：
 *   - 返回 int32_t 的函数 0 表示成功、-1 表示失败；失败时 *err 指向说明文字，用 lmd_free 释放；err 可以传 NULL。
 *   - 本库交给调用方的字符串与响应体都用 lmd_free / lmd_response_free 释放。
 *   - 句柄是正整数，用完必须关闭（lmd_stream_close / lmd_upload_finish 或 lmd_upload_abort / lmd_events_close）。
 *   - 全部函数都可能阻塞，不要在 ArkTS 主线程上调用。
 *
 * MIT License. Copyright (c) LemonITCN.
 */
#ifndef LEMUNI_DRIVE_CORE_H
#define LEMUNI_DRIVE_CORE_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct lmd_response {
    int32_t status;       /* HTTP 状态码 */
    char *headers_json;   /* 响应头 JSON：{"Content-Type":["application/json"]} */
    uint8_t *body;        /* 响应体，可能为 NULL（长度 0） */
    int64_t body_len;
} lmd_response;

/* 内核版本号（用 lmd_free 释放）。 */
char *lmd_version(void);

/* 启动内核。data_dir 为 App 私有目录下的绝对路径；options_json 可为 NULL 或 ""（见 mobile.Options）。 */
int32_t lmd_start(const char *data_dir, const char *options_json, char **err);
/* 停止内核（没运行时直接成功）。 */
int32_t lmd_stop(char **err);
/* 1 运行中，0 未运行。 */
int32_t lmd_is_running(void);

/* 进程内调用 /api/v1 接口，响应写进 *out（用 lmd_response_free 释放其中的内存）。 */
int32_t lmd_call(const char *method, const char *path, const char *headers_json,
                 const uint8_t *body, int64_t body_len, lmd_response *out, char **err);
void lmd_response_free(lmd_response *r);
void lmd_free(void *p);

/* 流式响应（大文件下载）：返回句柄，失败返回 -1。*status 与 *headers_out（lmd_free 释放）可传 NULL。 */
int64_t lmd_stream_open(const char *method, const char *path, const char *headers_json,
                        int32_t *status, char **headers_out, char **err);
/* 读最多 cap 字节：返回字节数，0 表示读完，-1 表示出错。 */
int64_t lmd_stream_read(int64_t h, uint8_t *buf, int64_t cap, char **err);
void lmd_stream_close(int64_t h);

/* 流式上传：content_length 未知时传 -1。 */
int64_t lmd_upload_open(const char *method, const char *path, const char *headers_json,
                        int64_t content_length, char **err);
int32_t lmd_upload_write(int64_t h, const uint8_t *p, int64_t n, char **err);
/* 结束请求体并取响应（句柄随之释放）。 */
int32_t lmd_upload_finish(int64_t h, lmd_response *out, char **err);
void lmd_upload_abort(int64_t h);

/* 事件流订阅：query 为附加查询参数（可为 NULL）。 */
int64_t lmd_events_open(const char *query, char **err);
/* 阻塞到下一条事件：1 有事件（*event 用 lmd_free 释放），0 已结束，-1 出错。 */
int32_t lmd_events_next(int64_t h, char **event, char **err);
/* 结束订阅；阻塞在 lmd_events_next 的线程会返回 0。 */
void lmd_events_close(int64_t h);

#ifdef __cplusplus
}
#endif

#endif /* LEMUNI_DRIVE_CORE_H */
