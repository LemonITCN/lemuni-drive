package s3

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 并发上传分片：服务端中途返回 503 时自动重发，进度退回后重新累计，最后正好等于文件大小，内容一致。
func TestUploadPartParallelProgress(t *testing.T) {
	up, _ := fakeS3(t, "lemuni-test")
	var failed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Query().Get("partNumber") == "2" && failed.CompareAndSwap(false, true) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		up.Config.Handler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	fs := openFake(t, srv, "", 1<<20)
	ctx := context.Background()
	data := bytes.Repeat([]byte("0123456789abcdef"), (5<<20+4096)/16)
	u, err := fs.CreateUpload(ctx, "/big.bin", vfs.PutOptions{Size: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	pu := u.(vfs.PartUploader)
	var total, back, calls atomic.Int64
	var wg sync.WaitGroup
	ps := u.PartSize()
	for n := 1; int64(n-1)*ps < int64(len(data)); n++ {
		off := int64(n-1) * ps
		size := min(ps, int64(len(data))-off)
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := pu.UploadPart(ctx, n, io.NewSectionReader(bytes.NewReader(data), off, size), size, func(d int64) {
				total.Add(d)
				calls.Add(1)
				if d < 0 {
					back.Add(d)
				}
			})
			if err != nil {
				t.Errorf("第 %d 片：%v", n, err)
			}
		}()
	}
	wg.Wait()
	if total.Load() != int64(len(data)) || back.Load() != -ps || calls.Load() < 20 {
		t.Fatalf("进度合计 %d（应为 %d），退回 %d，回调 %d 次", total.Load(), len(data), back.Load(), calls.Load())
	}
	if _, err := u.Complete(ctx); err != nil {
		t.Fatal(err)
	}
	rc, err := fs.Open(ctx, "/big.bin", vfs.ReadOptions{Length: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if got, _ := io.ReadAll(rc); !bytes.Equal(got, data) {
		t.Fatal("内容不一致")
	}
}
