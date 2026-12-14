package mcpserver_test

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/api"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/auth"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/datadir"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine/enginetest"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/jobs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/mcpserver"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/mount"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/transfer"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs/memfs"
)

// ---------- 测试驱动：带直链与原生分享的内存存储 ----------

type linkDriver struct{}

var (
	linkMu     sync.Mutex
	linkShares = map[string]vfs.Share{}
)

func init() { vfs.Register(linkDriver{}) }

func (linkDriver) Info() vfs.DriverInfo {
	return vfs.DriverInfo{ID: "mcplink", Name: "测试直链", NameEN: "Test link", Group: "netdisk", Icon: "test",
		Fields: []vfs.Field{{Key: "bucket", Label: "桶", Type: "text", Required: true, Endpoint: true}}}
}
func (linkDriver) Features(vfs.Config) vfs.Features { return vfs.Features{} }
func (linkDriver) Open(_ context.Context, cfg vfs.Config, _ vfs.Deps) (vfs.Storage, error) {
	return &linkFS{FS: enginetest.Bucket(cfg.String("bucket"))}, nil
}

type linkFS struct{ *memfs.FS }

func (l *linkFS) Link(_ context.Context, p string, opt vfs.LinkOptions) (vfs.Link, error) {
	return vfs.Link{URL: "https://dl.example.test" + p + "?sig=x", Expires: time.Now().Add(opt.Expires)}, nil
}
func (l *linkFS) CreateShare(_ context.Context, paths []string, opt vfs.ShareOptions) (vfs.Share, error) {
	linkMu.Lock()
	defer linkMu.Unlock()
	id := fmt.Sprintf("sh%d", len(linkShares)+1)
	sh := vfs.Share{ID: id, URL: "https://share.example.test/" + id, Password: opt.Password, Paths: paths, Created: time.Now()}
	linkShares[id] = sh
	return sh, nil
}
func (l *linkFS) ListShares(context.Context) ([]vfs.Share, error) {
	linkMu.Lock()
	defer linkMu.Unlock()
	var out []vfs.Share
	for _, s := range linkShares {
		out = append(out, s)
	}
	return out, nil
}
func (l *linkFS) CancelShare(_ context.Context, id string) error {
	linkMu.Lock()
	defer linkMu.Unlock()
	if _, ok := linkShares[id]; !ok {
		return vfs.Errorf("share", "", vfs.ErrNotExist, "分享不存在")
	}
	delete(linkShares, id)
	return nil
}

// ---------- 测试环境 ----------

type fx struct {
	t     *testing.T
	env   *enginetest.Env
	tok   *tokens.Service
	srv   *api.Server
	pub   *httptest.Server
	local *httptest.Server
	home  string
	mgr   *mount.Manager
}

func setup(t *testing.T) *fx {
	t.Helper()
	env := enginetest.New(t)
	dir := datadir.Dir{Root: env.Dir}
	if err := dir.Ensure(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tok := tokens.New(env.Store)
	tm := transfer.New(transfer.Options{Engine: env.Engine})
	if err := tm.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tm.Close)
	js := jobs.New(jobs.Options{Engine: env.Engine, Transfer: tm, Tokens: tok})
	if err := js.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(js.Close)
	mgr, err := mount.NewManager(mount.Options{FS: env.Engine, CacheDir: filepath.Join(env.Dir, "mcache")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := mcpserver.Handler(mcpserver.Config{Engine: env.Engine, Tasks: tm, Jobs: js, Mounts: mgr, Store: env.Store, Home: home})
	srv := api.New(api.Options{Dir: dir, Store: env.Store, Engine: env.Engine, Auth: auth.New(env.Store), Tokens: tok, Audit: env.Audit,
		Tasks: tm, Jobs: js, Mounts: mgr, MCP: h, Home: home})
	x := &fx{t: t, env: env, tok: tok, srv: srv, home: home, mgr: mgr}
	x.pub = httptest.NewServer(srv.PublicHandler())
	x.local = httptest.NewServer(srv.LocalHandler())
	t.Cleanup(x.pub.Close)
	t.Cleanup(x.local.Close)
	env.User(t, "admin", true) // 已有管理员：Web 端不再处于初始化状态
	env.Add(t, "s1", "memtest", map[string]any{"bucket": enginetest.UniqueBucket()})
	env.Add(t, "s2", "memplain", map[string]any{"bucket": enginetest.UniqueBucket()})
	return x
}

// token 签发 MCP 令牌（userID 0 = 本机所有者）。
func (x *fx) token(userID int64, sc engine.TokenScope) (string, *tokens.Token) {
	x.t.Helper()
	if sc.HostPaths == nil {
		sc.HostPaths = []engine.PathGrant{}
	}
	raw, tk, err := x.tok.Create(context.Background(), userID, tokens.CreateInput{Name: "测试", Scope: sc})
	if err != nil {
		x.t.Fatal(err)
	}
	return raw, tk
}

func (x *fx) fullScope() engine.TokenScope {
	return engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermManage}},
		HostPaths: []engine.PathGrant{{Path: x.home, Perm: engine.PermWrite}}, Manage: true, Purge: true}
}

type hdrTransport struct{ h map[string]string }

func (a hdrTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range a.h {
		r.Header.Set(k, v)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// connect 用 go-sdk 客户端连 base 上的 /mcp。
func (x *fx) connect(base, token string, hdr map[string]string, opts *mcp.ClientSessionOptions) *mcp.ClientSession {
	x.t.Helper()
	h := map[string]string{}
	for k, v := range hdr {
		h[k] = v
	}
	if token != "" {
		h["Authorization"] = "Bearer " + token
	}
	cl := mcp.NewClient(&mcp.Implementation{Name: "lemuni-test", Version: "1"}, nil)
	s, err := cl.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: base + "/mcp", HTTPClient: &http.Client{Transport: hdrTransport{h}}}, opts)
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { _ = s.Close() })
	return s
}

// res 是一次工具调用的结果。
type res struct {
	isErr  bool
	data   map[string]any
	text   string
	images int
}

func (r res) code() string {
	if e, ok := r.data["error"].(map[string]any); ok {
		s, _ := e["code"].(string)
		return s
	}
	return ""
}

func (r res) str(path ...string) string {
	v := r.get(path...)
	s, _ := v.(string)
	return s
}

func (r res) get(path ...string) any {
	var cur any = r.data
	for _, k := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[k]
	}
	return cur
}

func (r res) items() []map[string]any {
	arr, _ := r.data["items"].([]any)
	var out []map[string]any
	for _, a := range arr {
		m, _ := a.(map[string]any)
		out = append(out, m)
	}
	return out
}

func callTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) res {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	r, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s：调用失败：%v", name, err)
	}
	out := res{isErr: r.IsError}
	for _, c := range r.Content {
		switch v := c.(type) {
		case *mcp.TextContent:
			if out.text == "" {
				out.text = v.Text
				if err := json.Unmarshal([]byte(v.Text), &out.data); err != nil {
					t.Fatalf("%s：返回不是 JSON：%s", name, v.Text)
				}
			}
		case *mcp.ImageContent:
			out.images++
		}
	}
	return out
}

func mustOK(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) res {
	t.Helper()
	r := callTool(t, s, name, args)
	if r.isErr {
		t.Fatalf("%s 应成功：%s", name, r.text)
	}
	return r
}

func mustErr(t *testing.T, s *mcp.ClientSession, name string, args map[string]any, codes ...string) res {
	t.Helper()
	r := callTool(t, s, name, args)
	if !r.isErr {
		t.Fatalf("%s 应失败：%s", name, r.text)
	}
	if len(codes) > 0 {
		for _, c := range codes {
			if r.code() == c {
				return r
			}
		}
		t.Fatalf("%s 错误码应为 %v：%s", name, codes, r.text)
	}
	return r
}

func auditIDs(t *testing.T, r res) {
	t.Helper()
	ids, ok := r.data["audit_ids"].([]any)
	if !ok || len(ids) == 0 {
		t.Fatalf("写类工具应返回审计 ID：%s", r.text)
	}
}

// ---------- 工具清单 ----------

// spec §13.2 的全部工具。
var specTools = []string{
	"list_drivers", "list_storages", "get_storage", "add_storage", "update_storage", "remove_storage", "test_storage",
	"start_storage_login", "poll_storage_login", "get_quota", "system_info",
	"list_dir", "stat", "tree", "find", "read_file", "write_file", "edit_file", "append_file", "mkdir", "rename", "move", "copy",
	"delete", "hash_file", "get_download_link", "create_share_link", "list_shares", "cancel_share",
	"get_public_link_info", "create_public_link", "export_public_links",
	"host_list_dir", "upload_from_host", "download_to_host", "upload_from_url",
	"transfer", "list_tasks", "get_task", "wait_task", "cancel_task", "retry_task",
	"parse_share_text", "inspect_share", "save_share",
	"list_trash", "restore_trash", "purge_trash",
	"list_jobs", "create_job", "update_job", "delete_job", "run_job", "list_job_runs",
	"list_mounts", "mount", "unmount", "free_space", "pin",
	"list_remotes",
	"query_audit",
}

func TestToolsListComplete(t *testing.T) {
	x := setup(t)
	raw, _ := x.token(0, x.fullScope())
	s := x.connect(x.pub.URL, raw, nil, nil)
	if ir := s.InitializeResult(); ir == nil || !strings.Contains(ir.Instructions, "list_storages") || !strings.Contains(ir.Instructions, "English") {
		t.Fatalf("initialize 应带使用说明：%+v", ir)
	}
	got := map[string]*mcp.Tool{}
	for tl, err := range s.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		got[tl.Name] = tl
	}
	for _, n := range specTools {
		tl := got[n]
		if tl == nil {
			t.Errorf("缺少工具 %s", n)
			continue
		}
		if !strings.Contains(tl.Description, "English:") || !containsHan(tl.Description) {
			t.Errorf("%s 的说明应有中英文：%s", n, tl.Description)
		}
		b, _ := json.Marshal(tl.InputSchema)
		var sc map[string]any
		_ = json.Unmarshal(b, &sc)
		if sc["type"] != "object" || sc["additionalProperties"] != false {
			t.Errorf("%s 的 JSON Schema 不完整：%s", n, b)
		}
		if props, _ := sc["properties"].(map[string]any); props != nil {
			for k, v := range props {
				pm, _ := v.(map[string]any)
				if desc, _ := pm["description"].(string); !strings.Contains(desc, " / ") {
					t.Errorf("%s.%s 参数说明应有中英文：%v", n, k, pm)
				}
			}
		}
		if tl.Annotations == nil {
			t.Errorf("%s 缺少注解", n)
		}
	}
	if len(got) != len(specTools) {
		var names []string
		for n := range got {
			names = append(names, n)
		}
		sort.Strings(names)
		t.Errorf("工具数 %d，应为 %d：%v", len(got), len(specTools), names)
	}
	if len(mcpserver.ToolNames()) != len(specTools) {
		t.Errorf("ToolNames 数量不对")
	}
	if !got["read_file"].Annotations.ReadOnlyHint || got["delete"].Annotations.ReadOnlyHint || !*got["delete"].Annotations.DestructiveHint {
		t.Error("只读 / 破坏性注解不对")
	}
}

func containsHan(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

// ---------- 文件工具 ----------

func TestFileTools(t *testing.T) {
	x := setup(t)
	raw, _ := x.token(0, x.fullScope())
	s := x.connect(x.pub.URL, raw, nil, nil)

	// 写
	r := mustOK(t, s, "write_file", map[string]any{"path": "/s1/docs/a.txt", "content": "hello\nworld\n"})
	auditIDs(t, r)
	mustErr(t, s, "write_file", map[string]any{"path": "/s1/docs/a.txt", "content": "x"}, "already_exists")
	mustErr(t, s, "write_file", map[string]any{"path": "/s1/docs/a.txt", "content": "x", "bogus": 1}, "bad_request")
	mustOK(t, s, "write_file", map[string]any{"path": "/s1/docs/a.txt", "content": "hello\nworld\n", "conflict": "overwrite"})

	// 读：整文件、区间、按行
	r = mustOK(t, s, "read_file", map[string]any{"path": "/s1/docs/a.txt"})
	sum := sha256.Sum256([]byte("hello\nworld\n"))
	if r.str("content") != "hello\nworld\n" || r.str("encoding") != "text" || r.str("sha256") != hex.EncodeToString(sum[:]) || r.get("eof") != true {
		t.Fatalf("read_file 整文件不对：%s", r.text)
	}
	r = mustOK(t, s, "read_file", map[string]any{"path": "/s1/docs/a.txt", "offset": 6, "length": 5})
	if r.str("content") != "world" || r.get("eof") == true {
		t.Fatalf("read_file 区间不对：%s", r.text)
	}
	r = mustOK(t, s, "read_file", map[string]any{"path": "/s1/docs/a.txt", "start_line": 2, "line_count": 1})
	if r.str("content") != "world\n" || r.get("lines") != float64(1) {
		t.Fatalf("read_file 按行不对：%s", r.text)
	}
	r = mustOK(t, s, "read_file", map[string]any{"path": "/s1/docs/a.txt", "offset": 100})
	if r.str("content") != "" {
		t.Fatalf("超出末尾应返回空：%s", r.text)
	}
	// 二进制
	bin := []byte{0, 1, 2, 0xff, 0xfe}
	mustOK(t, s, "write_file", map[string]any{"path": "/s1/bin.dat", "content": base64.StdEncoding.EncodeToString(bin), "encoding": "base64"})
	r = mustOK(t, s, "read_file", map[string]any{"path": "/s1/bin.dat"})
	if r.str("encoding") != "base64" || r.str("content") != base64.StdEncoding.EncodeToString(bin) {
		t.Fatalf("二进制应返回 base64：%s", r.text)
	}
	// 多字节字符被区间切开时退回字符边界
	mustOK(t, s, "write_file", map[string]any{"path": "/s1/zh.txt", "content": "中文内容"})
	r = mustOK(t, s, "read_file", map[string]any{"path": "/s1/zh.txt", "length": 4})
	if r.str("encoding") != "text" || r.str("content") != "中" || r.get("next_offset") != float64(3) {
		t.Fatalf("UTF-8 边界处理不对：%s", r.text)
	}
	mustErr(t, s, "read_file", map[string]any{"path": "/s1/docs"}, "is_a_directory")
	mustErr(t, s, "read_file", map[string]any{"path": "/s1/nope.txt"}, "not_found")

	// if_match
	mustErr(t, s, "write_file", map[string]any{"path": "/s1/docs/a.txt", "content": "v2", "if_match": strings.Repeat("0", 64)}, "conflict")
	mustOK(t, s, "write_file", map[string]any{"path": "/s1/docs/a.txt", "content": "hello\nworld\n", "if_match": hex.EncodeToString(sum[:])})
	mustErr(t, s, "write_file", map[string]any{"path": "/s1/docs/a.txt", "content": "x", "if_absent": true, "conflict": "overwrite"})

	// 编辑与追加
	mustErr(t, s, "edit_file", map[string]any{"path": "/s1/docs/a.txt", "old_text": "o", "new_text": "0"}, "conflict", "bad_request")
	r = mustOK(t, s, "edit_file", map[string]any{"path": "/s1/docs/a.txt", "old_text": "world", "new_text": "there"})
	auditIDs(t, r)
	if r.get("replacements") != float64(1) || x.env.Get(t, "/s1/docs/a.txt") != "hello\nthere\n" {
		t.Fatalf("edit_file 不对：%s", r.text)
	}
	r = mustOK(t, s, "edit_file", map[string]any{"path": "/s1/docs/a.txt", "old_text": "e", "new_text": "E", "replace_all": true})
	if r.get("replacements") != float64(3) {
		t.Fatalf("replace_all 次数不对：%s", r.text)
	}
	mustOK(t, s, "append_file", map[string]any{"path": "/s1/docs/a.txt", "content": "tail\n"})
	mustOK(t, s, "append_file", map[string]any{"path": "/s1/logs/new.log", "content": "first\n"})
	if x.env.Get(t, "/s1/docs/a.txt") != "hEllo\nthErE\ntail\n" || x.env.Get(t, "/s1/logs/new.log") != "first\n" {
		t.Fatal("append_file 内容不对")
	}

	// 目录
	mustOK(t, s, "mkdir", map[string]any{"path": "/s1/docs/sub"})
	mustOK(t, s, "write_file", map[string]any{"path": "/s1/docs/b.txt", "content": "bbbbbbbb"})
	r = mustOK(t, s, "rename", map[string]any{"path": "/s1/docs/b.txt", "new_name": "c.txt"})
	if r.str("entry", "name") != "c.txt" {
		t.Fatalf("rename 不对：%s", r.text)
	}
	mustErr(t, s, "rename", map[string]any{"path": "/s1/docs/c.txt", "new_name": "x/y"}, "invalid_path")
	r = mustOK(t, s, "stat", map[string]any{"path": "/s1/docs/c.txt"})
	if r.get("size") != float64(8) || r.get("is_dir") != false {
		t.Fatalf("stat 不对：%s", r.text)
	}
	r = mustOK(t, s, "list_dir", map[string]any{"path": "/s1/docs", "sort": "name", "order": "desc"})
	its := r.items()
	if len(its) != 3 || its[0]["name"] != "sub" || its[2]["name"] != "a.txt" {
		t.Fatalf("list_dir 排序不对：%s", r.text)
	}
	r = mustOK(t, s, "list_dir", map[string]any{"path": "/s1/docs", "name": "*.TXT", "type": "file", "limit": 1})
	if len(r.items()) != 1 || r.str("next_cursor") == "" {
		t.Fatalf("list_dir 过滤分页不对：%s", r.text)
	}
	r2 := mustOK(t, s, "list_dir", map[string]any{"path": "/s1/docs", "name": "*.TXT", "type": "file", "limit": 1, "cursor": r.str("next_cursor")})
	if len(r2.items()) != 1 || r2.items()[0]["name"] == r.items()[0]["name"] || r2.str("next_cursor") != "" {
		t.Fatalf("list_dir 第二页不对：%s", r2.text)
	}
	r = mustOK(t, s, "list_dir", map[string]any{"path": "/"})
	if len(r.items()) != 2 {
		t.Fatalf("根目录应列出两个存储：%s", r.text)
	}
	r = mustOK(t, s, "tree", map[string]any{"path": "/s1", "depth": 5, "limit": 2})
	if len(r.items()) != 2 || r.str("next_cursor") == "" {
		t.Fatalf("tree 分页不对：%s", r.text)
	}
	r = mustOK(t, s, "find", map[string]any{"path": "/s1", "name": "*.txt"})
	if len(r.items()) != 3 {
		t.Fatalf("find 结果不对：%s", r.text)
	}
	r = mustOK(t, s, "find", map[string]any{"path": "/s1", "regex": `^c\.`, "min_size": 1, "type": "file"})
	if len(r.items()) != 1 {
		t.Fatalf("find 正则不对：%s", r.text)
	}
	mustErr(t, s, "find", map[string]any{"path": "/s1", "modified_after": "昨天"}, "bad_request")
	r = mustOK(t, s, "hash_file", map[string]any{"path": "/s1/docs/c.txt", "algo": "md5"})
	if m := md5.Sum([]byte("bbbbbbbb")); r.str("hash") != hex.EncodeToString(m[:]) {
		t.Fatalf("hash_file 不对：%s", r.text)
	}

	// 复制、移动（同存储同步完成；跨存储转为任务）
	r = mustOK(t, s, "copy", map[string]any{"src": "/s1/docs/c.txt", "dst": "/s1/docs/d.txt"})
	if r.get("async") != false || x.env.Get(t, "/s1/docs/d.txt") != "bbbbbbbb" {
		t.Fatalf("同存储复制不对：%s", r.text)
	}
	auditIDs(t, r)
	r = mustOK(t, s, "copy", map[string]any{"src": "/s1/docs", "dst": "/s2/docs", "wait_seconds": 30})
	if r.get("async") != true || r.str("task", "state") != "done" {
		t.Fatalf("跨存储复制应为任务并完成：%s", r.text)
	}
	if x.env.Get(t, "/s2/docs/d.txt") != "bbbbbbbb" {
		t.Fatal("跨存储复制内容不对")
	}
	r = mustOK(t, s, "move", map[string]any{"src": "/s1/docs/d.txt", "dst": "/s1/moved/d.txt"})
	if r.str("entry", "path") != "/s1/moved/d.txt" {
		t.Fatalf("move 不对：%s", r.text)
	}
	mustErr(t, s, "copy", map[string]any{"src": "/s1/docs/c.txt", "dst": "/s1/moved/d.txt"}, "already_exists")
	mustOK(t, s, "copy", map[string]any{"src": "/s1/docs/c.txt", "dst": "/s1/moved/d.txt", "conflict": "rename"})
	if x.env.Get(t, "/s1/moved/d (1).txt") != "bbbbbbbb" {
		t.Fatal("rename 冲突策略不对")
	}

	// 删除、回收站
	r = mustOK(t, s, "delete", map[string]any{"path": "/s1/moved"})
	auditIDs(t, r)
	mustErr(t, s, "stat", map[string]any{"path": "/s1/moved"}, "not_found")
	r = mustOK(t, s, "list_trash", map[string]any{"storage": "s1"})
	if len(r.items()) != 1 || r.items()[0]["path"] != "/s1/moved" {
		t.Fatalf("list_trash 不对：%s", r.text)
	}
	tid := r.items()[0]["id"].(string)
	mustOK(t, s, "restore_trash", map[string]any{"id": tid})
	if x.env.Get(t, "/s1/moved/d.txt") != "bbbbbbbb" {
		t.Fatal("restore_trash 后文件应回来")
	}
	mustOK(t, s, "delete", map[string]any{"path": "/s1/moved"})
	tid = mustOK(t, s, "list_trash", nil).items()[0]["id"].(string)
	mustOK(t, s, "purge_trash", map[string]any{"id": tid})
	if len(mustOK(t, s, "list_trash", nil).items()) != 0 {
		t.Fatal("purge_trash 后回收站应为空")
	}
	mustOK(t, s, "delete", map[string]any{"path": "/s1/bin.dat", "permanent": true})
	if len(mustOK(t, s, "list_trash", nil).items()) != 0 {
		t.Fatal("永久删除不应进回收站")
	}

	// 容量、直链、分享
	r = mustOK(t, s, "get_quota", map[string]any{"path": "/s1"})
	if r.get("quota") == nil {
		t.Fatalf("get_quota 不对：%s", r.text)
	}
	mustErr(t, s, "get_download_link", map[string]any{"path": "/s1/docs/a.txt"}, "not_supported")
	mustOK(t, s, "add_storage", map[string]any{"name": "lk", "driver": "mcplink", "config": map[string]any{"bucket": enginetest.UniqueBucket()}})
	mustOK(t, s, "write_file", map[string]any{"path": "/lk/f.bin", "content": "link"})
	r = mustOK(t, s, "get_download_link", map[string]any{"path": "/lk/f.bin", "expires_seconds": 120})
	if !strings.HasPrefix(r.str("link", "url"), "https://dl.example.test/f.bin") {
		t.Fatalf("get_download_link 不对：%s", r.text)
	}
	mustErr(t, s, "get_download_link", map[string]any{"path": "/lk/f.bin", "expires_seconds": 30 * 86400}, "bad_request")
	r = mustOK(t, s, "create_share_link", map[string]any{"paths": []string{"/lk/f.bin"}, "expires_days": 7, "password": "ab12"})
	shID := r.str("share", "id")
	if shID == "" || r.str("share", "password") != "ab12" {
		t.Fatalf("create_share_link 不对：%s", r.text)
	}
	r = mustOK(t, s, "list_shares", map[string]any{"storage": "lk"})
	if len(r.items()) == 0 {
		t.Fatalf("list_shares 不对：%s", r.text)
	}
	mustOK(t, s, "cancel_share", map[string]any{"storage": "lk", "id": shID})
	mustErr(t, s, "cancel_share", map[string]any{"storage": "lk", "id": shID}, "not_found")
}

// ---------- 存储与系统 ----------

func TestStorageTools(t *testing.T) {
	x := setup(t)
	raw, _ := x.token(0, x.fullScope())
	s := x.connect(x.pub.URL, raw, nil, nil)

	r := mustOK(t, s, "list_drivers", nil)
	var ids []string
	for _, it := range r.items() {
		ids = append(ids, it["id"].(string))
	}
	if !strings.Contains(strings.Join(ids, ","), "memtest") {
		t.Fatalf("list_drivers 应包含 memtest：%v", ids)
	}
	r = mustOK(t, s, "add_storage", map[string]any{"name": "新存储", "driver": "memtest", "config": map[string]any{"bucket": enginetest.UniqueBucket(), "secret": "S3cr3t-value"}})
	auditIDs(t, r)
	if strings.Contains(r.text, "S3cr3t-value") {
		t.Fatal("返回里不能出现密钥明文")
	}
	mustErr(t, s, "add_storage", map[string]any{"name": "新存储", "driver": "memtest", "config": map[string]any{"bucket": "x"}}, "already_exists")
	r = mustOK(t, s, "list_storages", nil)
	if len(r.items()) != 3 || strings.Contains(r.text, "S3cr3t-value") {
		t.Fatalf("list_storages 不对：%s", r.text)
	}
	r = mustOK(t, s, "get_storage", map[string]any{"storage": "新存储"})
	if r.get("config", "secret", "set") != true {
		t.Fatalf("密钥字段应只显示 set：%s", r.text)
	}
	mustOK(t, s, "test_storage", map[string]any{"storage": "新存储"})
	// 改端点不重填密钥被拒
	mustErr(t, s, "update_storage", map[string]any{"storage": "新存储", "config": map[string]any{"bucket": enginetest.UniqueBucket()}})
	r = mustOK(t, s, "update_storage", map[string]any{"storage": "新存储", "new_name": "改名后", "read_only": true})
	if r.str("storage", "name") != "改名后" {
		t.Fatalf("update_storage 不对：%s", r.text)
	}
	mustErr(t, s, "write_file", map[string]any{"path": "/改名后/x.txt", "content": "x"})
	mustOK(t, s, "remove_storage", map[string]any{"storage": "改名后"})
	mustErr(t, s, "get_storage", map[string]any{"storage": "改名后"}, "not_found")

	r = mustOK(t, s, "system_info", nil)
	if r.str("product") != "LemuniDrive" || r.get("identity", "scope", "manage") != true || r.get("identity", "local_owner") != true {
		t.Fatalf("system_info 不对：%s", r.text)
	}
	r = mustOK(t, s, "list_remotes", nil)
	if len(r.items()) != 0 {
		t.Fatalf("list_remotes 应为空：%s", r.text)
	}
	r = mustOK(t, s, "query_audit", map[string]any{"action": "storage.", "source": "mcp", "limit": 2})
	if len(r.items()) != 2 || r.str("next_cursor") == "" {
		t.Fatalf("query_audit 不对：%s", r.text)
	}
	r2 := mustOK(t, s, "query_audit", map[string]any{"action": "storage.", "source": "mcp", "limit": 2, "cursor": r.str("next_cursor")})
	if len(r2.items()) == 0 || r2.items()[0]["id"] == r.items()[0]["id"] {
		t.Fatalf("query_audit 翻页不对：%s", r2.text)
	}
}

func TestStorageLogin(t *testing.T) {
	x := setup(t)
	raw, _ := x.token(0, x.fullScope())
	s := x.connect(x.pub.URL, raw, nil, nil)
	r := mustOK(t, s, "start_storage_login", map[string]any{"driver": "memauth", "config": map[string]any{"bucket": "qb"}})
	if r.str("step", "kind") != "qrcode" || r.str("step", "qr_content") != "lemuni-test://login" || !strings.Contains(r.str("step", "qr_text"), "█") ||
		r.images != 1 || r.str("user_message") == "" {
		t.Fatalf("start_storage_login 不对：%s（图片 %d）", r.text, r.images)
	}
	sess := r.str("session")
	r = mustOK(t, s, "poll_storage_login", map[string]any{"session": sess})
	if r.str("step", "status") != "scanned" {
		t.Fatalf("poll 第一次应为已扫码：%s", r.text)
	}
	r = mustOK(t, s, "poll_storage_login", map[string]any{"session": sess})
	if r.str("step", "kind") != "done" {
		t.Fatalf("poll 第二次应完成：%s", r.text)
	}
	if strings.Contains(r.text, "tok-secret-value") {
		t.Fatal("登录结果里的密钥不能返回给 AI")
	}
	mustOK(t, s, "add_storage", map[string]any{"name": "qr", "driver": "memauth", "config": map[string]any{"bucket": "qb"}, "auth_session": sess})
	mustOK(t, s, "write_file", map[string]any{"path": "/qr/ok.txt", "content": "ok"})
	// 已有存储重新登录
	r = mustOK(t, s, "start_storage_login", map[string]any{"storage": "qr"})
	if r.str("session") == "" {
		t.Fatalf("重新登录应返回会话：%s", r.text)
	}
	mustErr(t, s, "start_storage_login", nil, "bad_request")
}

// ---------- 本机文件桥与传输 ----------

func TestHostAndTasks(t *testing.T) {
	x := setup(t)
	raw, _ := x.token(0, x.fullScope())
	s := x.connect(x.pub.URL, raw, nil, nil)
	src := filepath.Join(x.home, "build")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(src, "app.bin"), []byte("binary-content"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "sub", "notes.log"), []byte("log"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "skip.tmp"), []byte("tmp"), 0o644)

	r := mustOK(t, s, "host_list_dir", map[string]any{"path": src})
	if len(r.items()) != 3 {
		t.Fatalf("host_list_dir 不对：%s", r.text)
	}
	r = mustOK(t, s, "host_list_dir", nil)
	if r.str("path") != x.home {
		t.Fatalf("不传路径应为主目录：%s", r.text)
	}
	outside := t.TempDir()
	mustErr(t, s, "host_list_dir", map[string]any{"path": outside}, "permission_denied")
	mustErr(t, s, "host_list_dir", map[string]any{"path": "relative/path"}, "invalid_path")
	// 经符号链接逃逸
	if err := os.Symlink(outside, filepath.Join(x.home, "escape")); err == nil {
		mustErr(t, s, "host_list_dir", map[string]any{"path": filepath.Join(x.home, "escape")}, "permission_denied")
	}

	r = mustOK(t, s, "upload_from_host", map[string]any{"src": src, "dst": "/s1/releases/v1", "exclude": []string{"*.tmp"}, "wait_seconds": 30})
	auditIDs(t, r)
	if r.str("task", "state") != "done" || r.get("finished") != true {
		t.Fatalf("upload_from_host 应完成：%s", r.text)
	}
	if x.env.Get(t, "/s1/releases/v1/app.bin") != "binary-content" || x.env.Get(t, "/s1/releases/v1/sub/notes.log") != "log" {
		t.Fatal("上传内容不对")
	}
	mustErr(t, s, "stat", map[string]any{"path": "/s1/releases/v1/skip.tmp"}, "not_found")
	mustErr(t, s, "upload_from_host", map[string]any{"src": outside, "dst": "/s1/x"}, "permission_denied")

	dl := filepath.Join(x.home, "dl")
	r = mustOK(t, s, "download_to_host", map[string]any{"src": "/s1/releases/v1", "dst": dl, "wait_seconds": 30})
	if r.str("task", "state") != "done" {
		t.Fatalf("download_to_host 应完成：%s", r.text)
	}
	if b, _ := os.ReadFile(filepath.Join(dl, "app.bin")); string(b) != "binary-content" {
		t.Fatalf("下载内容不对：%q", b)
	}
	mustErr(t, s, "download_to_host", map[string]any{"src": "/s1/releases/v1", "dst": filepath.Join(outside, "x")}, "permission_denied")

	// upload_from_url：回环 / 内网地址被出站防护拒绝（任务失败），网址带口令直接拒绝
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "internal") }))
	defer ts.Close()
	mustErr(t, s, "upload_from_url", map[string]any{"url": "ftp://example.com/a", "dst": "/s1/u"}, "bad_request")
	mustErr(t, s, "upload_from_url", map[string]any{"url": "https://u:p@example.com/a", "dst": "/s1/u"}, "bad_request")
	r = mustOK(t, s, "upload_from_url", map[string]any{"url": ts.URL + "/file.txt", "dst": "/s1/u/file.txt", "wait_seconds": 30})
	if r.str("task", "state") != "failed" {
		t.Fatalf("回环地址应被拒绝：%s", r.text)
	}
	failedID := r.str("task", "id")
	mustErr(t, s, "stat", map[string]any{"path": "/s1/u/file.txt"}, "not_found")

	// 传输任务
	r = mustOK(t, s, "transfer", map[string]any{"kind": "copy", "src": "/s1/releases", "dst": "/s2/releases", "include": []string{"**/*.bin"}, "wait_seconds": 30})
	if r.str("task", "state") != "done" || x.env.Get(t, "/s2/releases/v1/app.bin") != "binary-content" {
		t.Fatalf("transfer copy 不对：%s", r.text)
	}
	taskID := r.str("task", "id")
	mustErr(t, s, "stat", map[string]any{"path": "/s2/releases/v1/sub/notes.log"}, "not_found")
	mustErr(t, s, "transfer", map[string]any{"kind": "upload", "src": "/s1/a", "dst": "/s2/a"}, "bad_request")
	r = mustOK(t, s, "transfer", map[string]any{"kind": "sync", "src": "/s1/releases", "dst": "/s2/releases", "mirror": true, "wait_seconds": 30})
	if r.str("task", "state") != "done" || x.env.Get(t, "/s2/releases/v1/sub/notes.log") != "log" {
		t.Fatalf("transfer sync 不对：%s", r.text)
	}
	r = mustOK(t, s, "list_tasks", map[string]any{"limit": 2})
	if len(r.items()) != 2 || r.str("next_cursor") == "" {
		t.Fatalf("list_tasks 分页不对：%s", r.text)
	}
	r2 := mustOK(t, s, "list_tasks", map[string]any{"limit": 2, "cursor": r.str("next_cursor")})
	if len(r2.items()) == 0 || r2.items()[0]["id"] == r.items()[0]["id"] {
		t.Fatalf("list_tasks 第二页不对：%s", r2.text)
	}
	r = mustOK(t, s, "list_tasks", map[string]any{"state": "failed"})
	if len(r.items()) != 1 || r.items()[0]["id"] != failedID {
		t.Fatalf("按状态过滤不对：%s", r.text)
	}
	r = mustOK(t, s, "get_task", map[string]any{"id": taskID})
	if r.str("task", "id") != taskID || r.get("finished") != true {
		t.Fatalf("get_task 不对：%s", r.text)
	}
	r = mustOK(t, s, "wait_task", map[string]any{"id": taskID, "timeout_seconds": 5})
	if r.get("finished") != true {
		t.Fatalf("wait_task 不对：%s", r.text)
	}
	mustErr(t, s, "get_task", map[string]any{"id": "01NOPE"}, "not_found")
	r = mustOK(t, s, "retry_task", map[string]any{"id": failedID})
	auditIDs(t, r)
	rw := mustOK(t, s, "wait_task", map[string]any{"id": failedID, "timeout_seconds": 30})
	if rw.str("task", "state") != "failed" {
		t.Fatalf("重试后应再次失败：%s", rw.text)
	}
	// 取消：已结束的任务取消不会出错或给出明确错误
	rc := callTool(t, s, "cancel_task", map[string]any{"id": taskID})
	if rc.isErr && rc.code() == "" {
		t.Fatalf("cancel_task 错误不是结构化的：%s", rc.text)
	}
}

// ---------- 定时任务 ----------

func TestJobTools(t *testing.T) {
	x := setup(t)
	raw, _ := x.token(0, x.fullScope())
	s := x.connect(x.pub.URL, raw, nil, nil)
	x.env.Put(t, "/s1/data/a.log", "aaa")
	x.env.Put(t, "/s1/data/b.txt", "bbb")

	r := mustOK(t, s, "create_job", map[string]any{"name": "备份日志", "kind": "copy", "src": "/s1/data", "dst": "/s2/backup",
		"schedule": "0 2 * * *", "timezone": "Asia/Shanghai", "include": []string{"*.log"}})
	auditIDs(t, r)
	id := r.get("job", "id").(float64)
	if r.str("job", "next_run") == "" {
		t.Fatalf("create_job 应给出下次运行时间：%s", r.text)
	}
	mustErr(t, s, "create_job", map[string]any{"kind": "copy", "src": "/s1/data", "dst": "/s2/b", "schedule": "* * *"})
	mustErr(t, s, "create_job", map[string]any{"kind": "copy", "src": "/s1/data", "dst": "/s2/b", "schedule": "@every 10s"})
	mustErr(t, s, "create_job", map[string]any{"kind": "upload", "src": t.TempDir(), "dst": "/s2/b", "schedule": "@daily"}, "permission_denied")
	r = mustOK(t, s, "list_jobs", nil)
	if len(r.items()) != 1 {
		t.Fatalf("list_jobs 不对：%s", r.text)
	}
	r = mustOK(t, s, "update_job", map[string]any{"id": id, "include": []string{"*.log", "*.txt"}, "enabled": false})
	if r.get("job", "enabled") != false || r.str("job", "spec", "src") != "/s1/data" {
		t.Fatalf("update_job 应合并定义：%s", r.text)
	}
	r = mustOK(t, s, "run_job", map[string]any{"id": id})
	taskID := r.str("run", "task_id")
	if taskID == "" {
		t.Fatalf("run_job 应返回任务：%s", r.text)
	}
	mustOK(t, s, "wait_task", map[string]any{"id": taskID, "timeout_seconds": 30})
	if x.env.Get(t, "/s2/backup/a.log") != "aaa" || x.env.Get(t, "/s2/backup/b.txt") != "bbb" {
		t.Fatal("定时任务运行结果不对")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		r = mustOK(t, s, "list_job_runs", map[string]any{"id": id})
		if len(r.items()) == 1 && r.items()[0]["state"] != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("list_job_runs 不对：%s", r.text)
		}
		time.Sleep(50 * time.Millisecond)
	}
	mustOK(t, s, "delete_job", map[string]any{"id": id})
	mustErr(t, s, "run_job", map[string]any{"id": id}, "not_found")

	// 本机目录 → 存储（spec §17 的典型用法）
	logs := filepath.Join(x.home, "logs")
	_ = os.MkdirAll(logs, 0o755)
	_ = os.WriteFile(filepath.Join(logs, "app.log"), []byte("line"), 0o644)
	r = mustOK(t, s, "create_job", map[string]any{"kind": "upload", "src": logs, "dst": "/s1/备份/日志", "schedule": "@every 1h", "include": []string{"*.log"}})
	r = mustOK(t, s, "run_job", map[string]any{"id": r.get("job", "id")})
	mustOK(t, s, "wait_task", map[string]any{"id": r.str("run", "task_id"), "timeout_seconds": 30})
	if x.env.Get(t, "/s1/备份/日志/app.log") != "line" {
		t.Fatal("上传类定时任务结果不对")
	}
}

// ---------- 挂载 ----------

func TestMountTools(t *testing.T) {
	x := setup(t)
	raw, _ := x.token(0, x.fullScope())
	s := x.connect(x.pub.URL, raw, nil, nil)
	x.env.Put(t, "/s1/docs/a.txt", "hello mount")

	mustErr(t, s, "mount", map[string]any{"source": "/", "backend": "webdav"}, "permission_denied")
	mustErr(t, s, "mount", map[string]any{"source": "/s1/nope", "backend": "webdav"}, "not_found")
	mustErr(t, s, "mount", map[string]any{"source": "/s1/docs", "mount_point": "rel/dir", "backend": "webdav"}, "bad_request")
	r := mustOK(t, s, "mount", map[string]any{"source": "/s1/docs", "backend": "webdav", "name": "docs"})
	auditIDs(t, r)
	if r.str("mount", "state") != mount.StateMounted || r.str("mount", "webdav_url") == "" || strings.Contains(r.text, "password") {
		t.Fatalf("mount 不对（不能返回 WebDAV 口令）：%s", r.text)
	}
	mid := fmt.Sprint(int64(r.get("mount", "id").(float64)))
	r = mustOK(t, s, "list_mounts", nil)
	if len(r.items()) != 1 {
		t.Fatalf("list_mounts 不对：%s", r.text)
	}
	mustOK(t, s, "pin", map[string]any{"path": "/s1/docs/a.txt"})
	mustOK(t, s, "free_space", map[string]any{"path": "/s1/docs/a.txt"})
	mustErr(t, s, "free_space", map[string]any{"path": "/s2"})
	mustOK(t, s, "pin", map[string]any{"path": "/s1/docs/a.txt", "pinned": false})
	mustOK(t, s, "unmount", map[string]any{"mount": mid})
	if len(mustOK(t, s, "list_mounts", nil).items()) != 0 {
		t.Fatal("卸载后应没有挂载")
	}
	mustErr(t, s, "unmount", map[string]any{"mount": mid}, "not_found")

	// 令牌被吊销后，它创建的挂载立即停止且不会被自动恢复（本机控制通道上以所有者身份吊销）
	raw3, tk3 := x.token(0, x.fullScope())
	s3 := x.connect(x.pub.URL, raw3, nil, nil)
	r = mustOK(t, s3, "mount", map[string]any{"source": "/s1/docs", "backend": "webdav", "name": "docs2"})
	if r.str("mount", "state") != mount.StateMounted {
		t.Fatalf("mount 不对：%s", r.text)
	}
	req, _ := http.NewRequest(http.MethodDelete, x.local.URL+"/api/v1/me/tokens/"+fmt.Sprint(tk3.ID), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("吊销令牌返回 %d", resp.StatusCode)
	}
	if n := len(mustOK(t, s, "list_mounts", nil).items()); n != 1 {
		t.Fatalf("令牌吊销后挂载应只剩记录、不再运行：list_mounts 有 %d 项", n)
	}
	for _, it := range mustOK(t, s, "list_mounts", nil).items() {
		if it["state"] == mount.StateMounted {
			t.Fatalf("令牌吊销后挂载仍在运行：%v", it)
		}
	}

	// 只读令牌不能挂载可写挂载
	ro, _ := x.token(0, engine.TokenScope{Storages: []engine.PathGrant{{Path: "/s1", Perm: engine.PermRead}}, Manage: true})
	s2 := x.connect(x.pub.URL, ro, nil, nil)
	mustErr(t, s2, "mount", map[string]any{"source": "/s1/docs", "backend": "webdav"}, "permission_denied")
}

// ---------- 权限 ----------

func TestPermissions(t *testing.T) {
	x := setup(t)
	ctx := context.Background()
	x.env.Put(t, "/s1/a.txt", "a")
	x.env.Put(t, "/s2/b.txt", "b")

	// 只读、只给 s1 的令牌
	ro, _ := x.token(0, engine.TokenScope{Storages: []engine.PathGrant{{Path: "/s1", Perm: engine.PermRead}}})
	s := x.connect(x.pub.URL, ro, nil, nil)
	r := mustOK(t, s, "list_dir", map[string]any{"path": "/"})
	if len(r.items()) != 1 || r.items()[0]["name"] != "s1" {
		t.Fatalf("只应看到 s1：%s", r.text)
	}
	mustOK(t, s, "read_file", map[string]any{"path": "/s1/a.txt"})
	mustErr(t, s, "read_file", map[string]any{"path": "/s2/b.txt"}, "not_found")
	mustErr(t, s, "write_file", map[string]any{"path": "/s1/x.txt", "content": "x"}, "permission_denied")
	mustErr(t, s, "delete", map[string]any{"path": "/s1/a.txt"}, "permission_denied")
	mustErr(t, s, "transfer", map[string]any{"kind": "copy", "src": "/s1", "dst": "/s2/c"})
	// 没有 manage
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"add_storage", map[string]any{"name": "x", "driver": "memtest", "config": map[string]any{"bucket": "x"}}},
		{"update_storage", map[string]any{"storage": "s1", "read_only": true}},
		{"remove_storage", map[string]any{"storage": "s1"}},
		{"start_storage_login", map[string]any{"driver": "memauth"}},
		{"create_job", map[string]any{"kind": "copy", "src": "/s1", "dst": "/s1/b", "schedule": "@daily"}},
		{"list_mounts", nil},
		{"mount", map[string]any{"source": "/s1"}},
		{"query_audit", nil},
	} {
		mustErr(t, s, tc.name, tc.args, "permission_denied")
	}
	// 没有 purge
	mustErr(t, s, "purge_trash", map[string]any{"id": "x"}, "permission_denied")
	w, _ := x.token(0, engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermDelete}}})
	sw := x.connect(x.pub.URL, w, nil, nil)
	mustErr(t, sw, "delete", map[string]any{"path": "/s1/a.txt", "permanent": true}, "permission_denied")
	mustOK(t, sw, "delete", map[string]any{"path": "/s1/a.txt"})
	// 没有本机路径
	mustErr(t, sw, "host_list_dir", map[string]any{"path": x.home}, "permission_denied")
	mustErr(t, sw, "upload_from_host", map[string]any{"src": x.home, "dst": "/s1/h"}, "permission_denied")

	// 对 AI 隐藏的存储：完全不可见
	hid := "hidden1"
	tr := true
	if _, err := x.env.Engine.Storages().Add(ctx, enginetest.Owner, engine.StorageInput{Name: &hid, Driver: "memtest",
		Config: map[string]any{"bucket": enginetest.UniqueBucket()}, HiddenAI: &tr}); err != nil {
		t.Fatal(err)
	}
	x.env.Put(t, "/hidden1/secret.txt", "secret")
	full, _ := x.token(0, x.fullScope())
	sf := x.connect(x.pub.URL, full, nil, nil)
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"list_storages", nil},
		{"list_dir", map[string]any{"path": "/"}},
		{"find", map[string]any{"path": "/", "name": "*secret*"}},
		{"tree", map[string]any{"path": "/", "depth": 3}},
	} {
		r := mustOK(t, sf, tc.name, tc.args)
		if strings.Contains(r.text, "hidden1") || strings.Contains(r.text, "secret.txt") {
			t.Fatalf("%s 不应看到对 AI 隐藏的存储：%s", tc.name, r.text)
		}
	}
	mustErr(t, sf, "stat", map[string]any{"path": "/hidden1/secret.txt"}, "not_found")
	mustErr(t, sf, "read_file", map[string]any{"path": "/hidden1/secret.txt"}, "not_found")
	mustErr(t, sf, "get_storage", map[string]any{"storage": "hidden1"}, "not_found")
	mustErr(t, sf, "write_file", map[string]any{"path": "/hidden1/x.txt", "content": "x"}, "not_found")
	mustErr(t, sf, "transfer", map[string]any{"kind": "copy", "src": "/hidden1", "dst": "/s1/leak"}, "not_found")
	mustErr(t, sf, "list_trash", map[string]any{"storage": "hidden1"}, "not_found")
	r = mustOK(t, sf, "query_audit", map[string]any{"limit": 1000})
	if strings.Contains(r.text, "hidden1") {
		t.Fatalf("审计里不应出现对 AI 隐藏的存储：%s", r.text)
	}

	// 普通账号的令牌：账号授权与令牌取最小，本机路径不生效
	u := x.env.User(t, "alice", false)
	x.env.Grant(t, u.UserID, "s2", "/", "write")
	ut, _ := x.token(u.UserID, engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermManage}},
		HostPaths: []engine.PathGrant{{Path: x.home, Perm: engine.PermWrite}}, Manage: true, Purge: true})
	su := x.connect(x.pub.URL, ut, nil, nil)
	r = mustOK(t, su, "list_dir", map[string]any{"path": "/"})
	if len(r.items()) != 1 || r.items()[0]["name"] != "s2" {
		t.Fatalf("普通账号只应看到被授权的 s2：%s", r.text)
	}
	mustOK(t, su, "write_file", map[string]any{"path": "/s2/alice.txt", "content": "a"})
	mustErr(t, su, "delete", map[string]any{"path": "/s2/alice.txt"}, "permission_denied")
	mustErr(t, su, "host_list_dir", map[string]any{"path": x.home}, "permission_denied")
	mustErr(t, su, "list_mounts", nil, "forbidden")
	r = mustOK(t, su, "list_remotes", nil)
	if len(r.items()) != 0 {
		t.Fatal("普通账号看不到远程服务器")
	}
	r = mustOK(t, su, "query_audit", nil)
	for _, it := range r.items() {
		if it["username"] != "alice" {
			t.Fatalf("普通账号只能看自己的审计：%s", r.text)
		}
	}
	r = mustOK(t, su, "system_info", nil)
	if r.get("identity", "admin") != false || r.get("hostname") != nil {
		t.Fatalf("普通账号的 system_info 不对：%s", r.text)
	}
}

// TestTokenRevokedMidSession 吊销令牌后，已经建立的会话也立即失效（有会话的旧协议与无会话的新协议）。
func TestTokenRevokedMidSession(t *testing.T) {
	x := setup(t)
	for _, ver := range []string{"2025-06-18", ""} {
		raw, tk := x.token(0, x.fullScope())
		var opts *mcp.ClientSessionOptions
		if ver != "" {
			opts = &mcp.ClientSessionOptions{ProtocolVersion: ver}
		}
		s := x.connect(x.pub.URL, raw, nil, opts)
		mustOK(t, s, "list_storages", nil)
		if err := x.tok.Revoke(context.Background(), 0, tk.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_storages", Arguments: map[string]any{}}); err == nil {
			t.Fatalf("协议 %q：吊销后调用应失败", ver)
		}
	}
}

// TestSessionBoundToIdentity 有会话的协议：另一个令牌不能接管别人的会话。
func TestSessionBoundToIdentity(t *testing.T) {
	x := setup(t)
	a, _ := x.token(0, x.fullScope())
	b, _ := x.token(0, x.fullScope())
	post := func(tok, sid, body string) (int, string) {
		req, _ := http.NewRequest("POST", x.pub.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+tok)
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
			req.Header.Set("Mcp-Protocol-Version", "2025-06-18")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode, resp.Header.Get("Mcp-Session-Id")
	}
	code, sid := post(a, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if code != 200 || sid == "" {
		t.Fatalf("initialize 失败：%d", code)
	}
	if code, _ := post(b, sid, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`); code != http.StatusForbidden {
		t.Fatalf("换令牌使用别人的会话应 403：%d", code)
	}
	if code, _ := post(a, sid, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`); code != 200 {
		t.Fatalf("原令牌应可继续使用会话：%d", code)
	}
}

// ---------- 限速、Host 与来源校验 ----------

func rawPost(t *testing.T, url string, hdr map[string]string) (int, http.Header, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

func TestRateLimit(t *testing.T) {
	x := setup(t)
	raw, _ := x.token(0, x.fullScope())
	other, _ := x.token(0, x.fullScope())
	h := map[string]string{"Authorization": "Bearer " + raw}
	for i := 0; i < tokens.RatePerMinute; i++ {
		if code, _, body := rawPost(t, x.pub.URL+"/mcp", h); code == http.StatusTooManyRequests {
			t.Fatalf("第 %d 次就被限速：%s", i+1, body)
		}
	}
	code, hdr, _ := rawPost(t, x.pub.URL+"/mcp", h)
	if code != http.StatusTooManyRequests || hdr.Get("Retry-After") == "" {
		t.Fatalf("超过每分钟 %d 次应 429：%d", tokens.RatePerMinute, code)
	}
	// 限速按令牌计：另一个令牌不受影响
	if code, _, body := rawPost(t, x.pub.URL+"/mcp", map[string]string{"Authorization": "Bearer " + other}); code != 200 {
		t.Fatalf("另一个令牌不应被限速：%d %s", code, body)
	}
}

func TestHostAndOriginChecks(t *testing.T) {
	x := setup(t)
	raw, _ := x.token(0, x.fullScope())
	auth := map[string]string{"Authorization": "Bearer " + raw}
	if code, _, body := rawPost(t, x.pub.URL+"/mcp", auth); code != 200 || !strings.Contains(body, "lemuni-drive") {
		t.Fatalf("正常请求应成功：%d %s", code, body)
	}
	// DNS 重绑定：Host 不是回环名也不是 IP
	if code, _, _ := rawPost(t, x.pub.URL+"/mcp", map[string]string{"Authorization": "Bearer " + raw, "Host": "evil.example"}); code != http.StatusForbidden {
		t.Fatalf("外来 Host 应 403：%d", code)
	}
	// 配置了对外地址：Host 必须匹配
	pu, _ := url.Parse("https://drive.example.com")
	x.srv.SetExposure(api.Exposure{PublicURL: pu, PrivateOnly: true})
	if code, _, _ := rawPost(t, x.pub.URL+"/mcp", map[string]string{"Authorization": "Bearer " + raw, "Host": "other.example.com"}); code != http.StatusForbidden {
		t.Fatalf("与对外地址不符的 Host 应 403：%d", code)
	}
	x.srv.SetExposure(api.Exposure{PrivateOnly: true})
	// 跨站 Origin
	if code, _, _ := rawPost(t, x.pub.URL+"/mcp", map[string]string{"Authorization": "Bearer " + raw, "Origin": "https://evil.example"}); code != http.StatusForbidden {
		t.Fatalf("跨站 Origin 应 403：%d", code)
	}
	// 没有令牌、错误令牌
	code, hdr, _ := rawPost(t, x.pub.URL+"/mcp", nil)
	if code != http.StatusUnauthorized || !strings.Contains(hdr.Get("WWW-Authenticate"), "Bearer") {
		t.Fatalf("没有令牌应 401：%d", code)
	}
	if code, _, _ := rawPost(t, x.pub.URL+"/mcp", map[string]string{"Authorization": "Bearer lmd_" + strings.Repeat("x", 43)}); code != http.StatusUnauthorized {
		t.Fatalf("错误令牌应 401：%d", code)
	}
	// 本机通道：任何 Origin 都拒绝；Web 端不接受收窄头
	if code, _, _ := rawPost(t, x.local.URL+"/mcp", map[string]string{"Origin": "http://127.0.0.1"}); code != http.StatusForbidden {
		t.Fatalf("本机通道带 Origin 应 403：%d", code)
	}
	hv, _ := mcpserver.EncodeScopeHeader(engine.TokenScope{Storages: []engine.PathGrant{{Path: "/s1", Perm: engine.PermRead}}})
	if code, _, _ := rawPost(t, x.pub.URL+"/mcp", map[string]string{"Authorization": "Bearer " + raw, mcpserver.ScopeHeader: hv}); code != http.StatusBadRequest {
		t.Fatalf("Web 端上的收窄头应 400：%d", code)
	}
	if code, _, _ := rawPost(t, x.local.URL+"/mcp", map[string]string{mcpserver.ScopeHeader: "!!!"}); code != http.StatusBadRequest {
		t.Fatalf("非法收窄头应 400：%d", code)
	}
}

// TestLocalChannel 本机控制通道：不带令牌即本机所有者 + 本机默认 AI 权限；收窄头只能缩小权限。
func TestLocalChannel(t *testing.T) {
	x := setup(t)
	s := x.connect(x.local.URL, "", nil, nil)
	r := mustOK(t, s, "system_info", nil)
	if r.get("identity", "via") != "local_stdio" || r.get("identity", "scope", "manage") != false {
		t.Fatalf("本机默认 AI 权限不对：%s", r.text)
	}
	mustOK(t, s, "write_file", map[string]any{"path": "/s1/local.txt", "content": "x"})
	mustErr(t, s, "add_storage", map[string]any{"name": "x", "driver": "memtest", "config": map[string]any{"bucket": "x"}}, "permission_denied")
	mustErr(t, s, "delete", map[string]any{"path": "/s1/local.txt", "permanent": true}, "permission_denied")
	mustOK(t, s, "host_list_dir", nil)

	hv, _ := mcpserver.EncodeScopeHeader(engine.TokenScope{Storages: []engine.PathGrant{{Path: "/s1", Perm: engine.PermManage}}, Manage: true, Purge: true})
	sn := x.connect(x.local.URL, "", map[string]string{mcpserver.ScopeHeader: hv}, nil)
	r = mustOK(t, sn, "system_info", nil)
	if r.get("identity", "scope", "manage") != false || r.get("identity", "scope", "purge") != false {
		t.Fatalf("收窄不能放大 manage / purge：%s", r.text)
	}
	r = mustOK(t, sn, "list_dir", map[string]any{"path": "/"})
	if len(r.items()) != 1 {
		t.Fatalf("收窄后只应看到 s1：%s", r.text)
	}
	mustErr(t, sn, "host_list_dir", nil, "permission_denied")
	mustOK(t, sn, "write_file", map[string]any{"path": "/s1/n.txt", "content": "x"})
}

// ---------- stdio 桥 ----------

func TestBridge(t *testing.T) {
	x := setup(t)
	raw, _ := x.token(0, x.fullScope())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ct, st := mcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() {
		done <- mcpserver.RunBridge(ctx, mcpserver.BridgeOptions{Endpoint: x.local.URL + "/mcp", Transport: st,
			Header: http.Header{"Authorization": []string{"Bearer " + raw}}})
	}()
	cl := mcp.NewClient(&mcp.Implementation{Name: "ai", Version: "1"}, nil)
	s, err := cl.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, err := range s.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n != len(specTools) {
		t.Fatalf("桥应转出全部工具：%d", n)
	}
	r := mustOK(t, s, "write_file", map[string]any{"path": "/s1/bridge.txt", "content": "via bridge"})
	auditIDs(t, r)
	if x.env.Get(t, "/s1/bridge.txt") != "via bridge" {
		t.Fatal("经桥写入失败")
	}
	r = mustOK(t, s, "system_info", nil)
	if r.get("identity", "scope", "manage") != true {
		t.Fatalf("带令牌时应以令牌权限行事：%s", r.text)
	}
	mustErr(t, s, "read_file", map[string]any{"path": "/s1/none"}, "not_found")
	_ = s.Close()
	cancel()
	<-done

	// 守护进程没有运行：仍能列出内置工具清单，调用返回可读的错误
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	ct2, st2 := mcp.NewInMemoryTransports()
	go func() {
		_ = mcpserver.RunBridge(ctx2, mcpserver.BridgeOptions{Endpoint: "http://127.0.0.1:1/mcp", Transport: st2})
	}()
	s2, err := cl.Connect(ctx2, ct2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if ir := s2.InitializeResult(); ir == nil || !strings.Contains(ir.Instructions, "LemuniDrive") {
		t.Fatal("离线时也应有使用说明")
	}
	r = mustErr(t, s2, "list_storages", nil, "unavailable")
	_ = r
}

// ---------- 授权范围交集 ----------

func TestIntersectScope(t *testing.T) {
	a := engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermDelete}, {Path: "/s1/admin", Perm: engine.PermManage}},
		HostPaths: []engine.PathGrant{{Path: "/home/u", Perm: engine.PermWrite}}, Manage: true}
	b := engine.TokenScope{Storages: []engine.PathGrant{{Path: "/S1", Perm: engine.PermManage}, {Path: "/s2/docs", Perm: engine.PermRead}},
		HostPaths: []engine.PathGrant{{Path: "/home/u/proj", Perm: engine.PermRead}}, Manage: true, Purge: true}
	c := mcpserver.IntersectScope(a, b)
	for _, tc := range []struct {
		p    string
		want engine.Perm
	}{
		{"/s1/x", engine.PermDelete}, {"/s1/admin/y", engine.PermManage}, {"/s2/docs/a", engine.PermRead}, {"/s2/other", engine.PermNone}, {"/s3", engine.PermNone},
	} {
		if got := tokens.PermAt(c.Storages, tc.p); got != tc.want {
			t.Errorf("%s：得到 %v，应为 %v（%+v）", tc.p, got, tc.want, c.Storages)
		}
		if want := tokens.MinPerm(tokens.PermAt(a.Storages, tc.p), tokens.PermAt(b.Storages, tc.p)); want != tc.want {
			t.Errorf("%s：期望值与逐项取最小不一致", tc.p)
		}
	}
	if !c.Manage || c.Purge {
		t.Errorf("manage / purge 应取与：%+v", c)
	}
	if tokens.HostPerm(&c, "/home/u/proj/a") != engine.PermRead || tokens.HostPerm(&c, "/home/u/other") != engine.PermNone {
		t.Errorf("本机路径交集不对：%+v", c.HostPaths)
	}
}
