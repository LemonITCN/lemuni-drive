/*
 * C 接口冒烟测试：在本机把 harmony 包编译成共享库后链接本文件运行（见 ../harmony_test.go）。
 * 用法：smoke <数据目录> <存储根目录>
 */
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include "lemuni_drive_core.h"

#define CHECK(cond, ...)                                  \
    do {                                                  \
        if (!(cond)) {                                    \
            fprintf(stderr, "FAIL %s:%d: ", __FILE__, __LINE__); \
            fprintf(stderr, __VA_ARGS__);                 \
            fprintf(stderr, "\n");                        \
            exit(1);                                      \
        }                                                 \
    } while (0)

static int call_status(const char *m, const char *p, const char *body)
{
    lmd_response r;
    char *err = NULL;
    memset(&r, 0, sizeof(r));
    int rc = lmd_call(m, p, "{\"Content-Type\":\"application/json\"}", (const uint8_t *)body,
                      body ? (int64_t)strlen(body) : 0, &r, &err);
    CHECK(rc == 0, "lmd_call %s %s: %s", m, p, err ? err : "");
    int st = r.status;
    if (st / 100 != 2) {
        fprintf(stderr, "%s %s -> %d %.*s\n", m, p, st, (int)r.body_len, r.body ? (char *)r.body : "");
    }
    lmd_response_free(&r);
    return st;
}

static int64_t g_events;

static void *events_thread(void *arg)
{
    (void)arg;
    int n = 0;
    for (;;) {
        char *ev = NULL, *err = NULL;
        int rc = lmd_events_next(g_events, &ev, &err);
        if (rc != 1) {
            if (err) lmd_free(err);
            break;
        }
        if (strstr(ev, "fs.changed") != NULL) {
            n++;
        }
        lmd_free(ev);
    }
    return (void *)(intptr_t)n;
}

int main(int argc, char **argv)
{
    CHECK(argc == 3, "usage");
    char *err = NULL;
    char *v = lmd_version();
    CHECK(v && *v, "version");
    lmd_free(v);

    CHECK(lmd_is_running() == 0, "not running");
    CHECK(lmd_call("GET", "/api/v1/info", NULL, NULL, 0, NULL, &err) == -1 && err, "call before start");
    lmd_free(err);
    err = NULL;

    CHECK(lmd_start(argv[1], "{\"log_level\":\"warn\"}", &err) == 0, "start: %s", err ? err : "");
    CHECK(lmd_is_running() == 1, "running");
    CHECK(lmd_start(argv[1], NULL, &err) == -1, "second start must fail");
    lmd_free(err);
    err = NULL;

    CHECK(call_status("GET", "/api/v1/info", NULL) == 200, "info");
    char buf[4096];
    snprintf(buf, sizeof(buf), "{\"local_allowed_roots\":[\"%s\"]}", argv[2]);
    CHECK(call_status("PATCH", "/api/v1/settings", buf) == 200, "settings");
    snprintf(buf, sizeof(buf), "{\"name\":\"c\",\"driver\":\"local\",\"config\":{\"root\":\"%s\"}}", argv[2]);
    CHECK(call_status("POST", "/api/v1/storages", buf) == 201, "storage");

    g_events = lmd_events_open(NULL, &err);
    CHECK(g_events > 0, "events_open: %s", err ? err : "");
    pthread_t th;
    pthread_create(&th, NULL, events_thread, NULL);

    /* 流式上传 3 MiB */
    const int64_t size = 3 * 1024 * 1024 + 7;
    uint8_t *data = malloc((size_t)size);
    for (int64_t i = 0; i < size; i++) data[i] = (uint8_t)(i * 131 + 7);
    int64_t up = lmd_upload_open("PUT", "/api/v1/fs/content?path=%2Fc%2Fbig.bin", NULL, size, &err);
    CHECK(up > 0, "upload_open: %s", err ? err : "");
    for (int64_t off = 0; off < size; off += 100000) {
        int64_t n = size - off < 100000 ? size - off : 100000;
        CHECK(lmd_upload_write(up, data + off, n, &err) == 0, "upload_write: %s", err ? err : "");
    }
    lmd_response r;
    memset(&r, 0, sizeof(r));
    CHECK(lmd_upload_finish(up, &r, &err) == 0, "upload_finish: %s", err ? err : "");
    CHECK(r.status / 100 == 2, "upload status %d", r.status);
    lmd_response_free(&r);

    /* 流式下载并比对 */
    int32_t st = 0;
    char *hdr = NULL;
    int64_t s = lmd_stream_open("GET", "/api/v1/fs/content?path=%2Fc%2Fbig.bin", "{\"Range\":[\"bytes=0-\"]}", &st, &hdr, &err);
    CHECK(s > 0, "stream_open: %s", err ? err : "");
    CHECK(st == 200 || st == 206, "stream status %d", st);
    CHECK(hdr && strstr(hdr, "Content-"), "headers %s", hdr ? hdr : "");
    lmd_free(hdr);
    int64_t total = 0;
    uint8_t chunk[65536];
    for (;;) {
        int64_t n = lmd_stream_read(s, chunk, sizeof(chunk), &err);
        CHECK(n >= 0, "stream_read: %s", err ? err : "");
        if (n == 0) break;
        CHECK(memcmp(chunk, data + total, (size_t)n) == 0, "content mismatch at %lld", (long long)total);
        total += n;
    }
    CHECK(total == size, "size %lld", (long long)total);
    lmd_stream_close(s);
    lmd_stream_close(s);
    CHECK(lmd_stream_read(s, chunk, 10, &err) == -1, "read after close");
    lmd_free(err);
    err = NULL;

    CHECK(call_status("POST", "/api/v1/fs/mkdir", "{\"path\":\"/c/d\"}") == 200, "mkdir");
    CHECK(call_status("GET", "/api/v1/host/list", NULL) == 403, "host bridge must be closed");
    usleep(300 * 1000);
    lmd_events_close(g_events);
    void *got = NULL;
    pthread_join(th, &got);
    CHECK((intptr_t)got >= 1, "expected fs.changed events, got %ld", (long)(intptr_t)got);

    CHECK(lmd_stop(&err) == 0, "stop: %s", err ? err : "");
    CHECK(lmd_is_running() == 0, "stopped");
    CHECK(lmd_start(argv[1], "", &err) == 0, "restart: %s", err ? err : "");
    CHECK(call_status("GET", "/api/v1/info", NULL) == 200, "info after restart");
    CHECK(lmd_stop(&err) == 0, "stop2");
    free(data);
    printf("OK\n");
    return 0;
}
