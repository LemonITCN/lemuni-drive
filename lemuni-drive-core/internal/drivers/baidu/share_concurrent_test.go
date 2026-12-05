package baidu

import (
	"context"
	"testing"
)

// 会话要能并发调用：令牌过期时多个并发请求各自重试，只有拿着旧令牌的一方去重新校验。
func TestShareConcurrentList(t *testing.T) {
	m := newMockServer(t)
	sh := addShareA(m)
	ctx := context.Background()
	ss, err := openShareAnonymous(ctx, shareRef(sh.id, "ab12"), testDeps(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	listAll(t, ss, "/")
	listAll(t, ss, "/课程")
	m.expireRandsks()
	done := make(chan error, 16)
	for i := 0; i < 16; i++ {
		go func(i int) {
			_, _, err := ss.List(ctx, []string{"/", "/课程"}[i%2], "")
			done <- err
		}(i)
	}
	for i := 0; i < 16; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if n := m.count("verify"); n != 2 {
		t.Fatalf("并发重新校验应只有一次，实际共校验 %d 次", n)
	}
}
