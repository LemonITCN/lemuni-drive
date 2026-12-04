package audit

import (
	"bytes"
	"context"
	"encoding/csv"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/crypt"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
)

func newLog(t *testing.T) (*Log, *store.Store) {
	t.Helper()
	box, _ := crypt.New(bytes.Repeat([]byte{5}, crypt.KeySize))
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "a.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return New(st), st
}

func TestRecordAndQuery(t *testing.T) {
	l, _ := newLog(t)
	ctx := context.Background()
	id1, err := l.Record(ctx, Entry{UserID: 1, Username: "alice", Source: "web", Action: ActLogin, OK: true, IP: "1.2.3.4"})
	if err != nil || id1 == 0 {
		t.Fatal(err)
	}
	_, _ = l.Record(ctx, Entry{UserID: 1, Username: "alice", Source: "mcp", TokenID: 7, Action: ActFSWrite, Path: "/oss/releases/app.zip", Size: 100, OK: true})
	_, _ = l.Record(ctx, Entry{UserID: 2, Username: "bob", Source: "web", Action: ActFSDelete, Path: "/oss/tmp/x", OK: false, Error: "没有权限"})
	_, _ = l.Record(ctx, Entry{Source: "job", Action: ActFSCopy, Path: "/baidu/备份/a.log", Path2: "/oss/a.log", OK: true})
	if _, err := l.Record(ctx, Entry{}); err == nil {
		t.Fatal("没有动作应报错")
	}

	cases := []struct {
		q    Query
		want int
	}{
		{Query{}, 4},
		{Query{Action: "fs."}, 3},
		{Query{Source: "mcp"}, 1},
		{Query{TokenID: 7}, 1},
		{Query{Username: "ALICE"}, 2},
		{Query{Path: "/oss/"}, 3},
		{Query{Text: "权限"}, 1},
		{Query{OK: ptr(false)}, 1},
		{Query{UserID: ptr(int64(0))}, 1},
		{Query{IP: "1.2.3.4"}, 1},
		{Query{Since: time.Now().Add(time.Hour)}, 0},
		{Query{Path: "/oss%"}, 0}, // 通配符要转义
	}
	for i, c := range cases {
		es, _, err := l.List(ctx, c.q)
		if err != nil || len(es) != c.want {
			t.Errorf("用例 %d：得到 %d 条，期望 %d（%v）", i, len(es), c.want, err)
		}
	}
	// 分页
	page, next, _ := l.List(ctx, Query{Limit: 3})
	if len(page) != 3 || next == 0 {
		t.Fatalf("第一页 %d 条，游标 %d", len(page), next)
	}
	rest, next2, _ := l.List(ctx, Query{Limit: 3, Before: next})
	if len(rest) != 1 || next2 != 0 || rest[0].ID != id1 {
		t.Fatalf("第二页 %+v %d", rest, next2)
	}
	e, err := l.Get(ctx, id1)
	if err != nil || e.Action != ActLogin {
		t.Fatal(err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestRedaction(t *testing.T) {
	l, _ := newLog(t)
	ctx := context.Background()
	id, _ := l.Record(ctx, Entry{Action: ActFSLink, Source: "mcp",
		Path:   "https://bucket.oss-cn-hangzhou.aliyuncs.com/a.zip?OSSAccessKeyId=AK&Expires=1&Signature=abcdef",
		Error:  "请求失败 Authorization: Bearer abcdefghijklmnop password=hunter2 令牌 lmd_ABCDEFGHIJKLMNOPQRSTUVWXYZ",
		Detail: map[string]any{"secret_key": "SK", "token_id": 3, "note": "https://u:p@h.example.com/x?token=zzz", "nested": map[string]any{"password": "p"}}})
	e, _ := l.Get(ctx, id)
	all := e.Path + e.Error
	for _, leak := range []string{"abcdef", "hunter2", "abcdefghijklmnop", "lmd_ABCDEF"} {
		if strings.Contains(all, leak) {
			t.Errorf("审计里出现了凭据 %q：%s", leak, all)
		}
	}
	if !strings.Contains(e.Path, "a.zip") {
		t.Errorf("路径本身应保留：%s", e.Path)
	}
	if e.Detail["secret_key"] != "[已隐藏]" || e.Detail["token_id"] != float64(3) {
		t.Errorf("详情去敏不对：%v", e.Detail)
	}
	if s, _ := e.Detail["note"].(string); strings.Contains(s, "zzz") || strings.Contains(s, "u:p") {
		t.Errorf("详情里的地址应去敏：%s", s)
	}
	if n, _ := e.Detail["nested"].(map[string]any); n["password"] != "[已隐藏]" {
		t.Errorf("嵌套详情应去敏：%v", e.Detail["nested"])
	}
}

func TestCSVFormulaInjection(t *testing.T) {
	l, _ := newLog(t)
	ctx := context.Background()
	_, _ = l.Record(ctx, Entry{Action: ActFSWrite, Source: "web", Path: "=HYPERLINK(\"http://evil\")", Username: "+cmd", Error: "@SUM(1)"})
	_, _ = l.Record(ctx, Entry{Action: ActFSWrite, Source: "web", Path: "/normal/文件.txt"})
	var buf bytes.Buffer
	if err := l.ExportCSV(ctx, &buf, Query{}, 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(buf.Bytes(), []byte("\xef\xbb\xbf")) {
		t.Fatal("应带 UTF-8 BOM")
	}
	recs, err := csv.NewReader(bytes.NewReader(buf.Bytes()[3:])).ReadAll()
	if err != nil || len(recs) != 3 {
		t.Fatalf("%v %d", err, len(recs))
	}
	for _, rec := range recs[1:] {
		for _, cell := range rec {
			if cell != "" && strings.ContainsRune("=+@", rune(cell[0])) {
				t.Errorf("单元格可能被当成公式：%q", cell)
			}
		}
	}
	if recs[2][7] != "'=HYPERLINK(\"http://evil\")" || recs[1][7] != "/normal/文件.txt" {
		t.Errorf("%q %q", recs[2][7], recs[1][7])
	}
	if SafeCell("-1") != "'-1" || SafeCell("＝1") != "'＝1" || SafeCell("abc") != "abc" || SafeCell(" =x") != "' =x" {
		t.Error("SafeCell 规则不对")
	}
}

func TestPrune(t *testing.T) {
	l, st := newLog(t)
	ctx := context.Background()
	_, _ = l.Record(ctx, Entry{Action: ActLogin, At: time.Now().Add(-366 * 24 * time.Hour)})
	_, _ = l.Record(ctx, Entry{Action: ActLogin, At: time.Now().Add(-364 * 24 * time.Hour)})
	n, err := l.Prune(ctx)
	if err != nil || n != 1 {
		t.Fatalf("应删除 1 条：%d %v", n, err)
	}
	var left int
	_ = st.R.QueryRow(`SELECT count(*) FROM audit`).Scan(&left)
	if left != 1 {
		t.Fatalf("剩 %d 条", left)
	}
}
