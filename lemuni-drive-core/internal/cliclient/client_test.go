package cliclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCallAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/info":
			_, _ = w.Write([]byte(`{"version":"1.0","capabilities":["mounts"]}`))
		case "/api/v1/fs/stat":
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"路径不存在","detail":{"path":"/x"}}}`))
		default:
			w.WriteHeader(502)
			_, _ = w.Write([]byte(`<html>网关错误</html>`))
		}
	}))
	defer srv.Close()
	c := NewHTTP(srv.Client(), srv.URL)
	info, err := c.Info(context.Background())
	if err != nil || info.Version != "1.0" || !info.Has("mounts") || info.Has("mcp") {
		t.Fatalf("%+v %v", info, err)
	}
	_, err = c.Stat(context.Background(), "/x")
	if !IsCode(err, "not_found") || ExitCode(err) != 5 || Message(err) != "路径不存在" {
		t.Fatalf("错误解析不对：%v", err)
	}
	if err := c.Call(context.Background(), "GET", "/other", nil, nil, nil); err == nil || ExitCode(err) != 1 {
		t.Fatalf("非 JSON 错误页：%v", err)
	}
	if ExitCode(ErrNotRunning) != 3 || !strings.Contains(Message(ErrNotRunning), "daemon --detach") {
		t.Fatal("守护进程未运行")
	}
	if !errors.Is(wrapNotRunning(ErrNotRunning), ErrNotRunning) {
		t.Fatal("wrap")
	}
}

func TestEvents(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("retry: 3000\n: ok\n\nevent: update.available\ndata: {\"latest\":\"1.1\"}\n\nevent: task.done\ndata: {\"id\":\"t\"}\n\n"))
	}))
	defer srv.Close()
	c := NewHTTP(srv.Client(), srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ch, err := c.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []Event
	for e := range ch {
		got = append(got, e)
	}
	if len(got) != 2 || got[0].Type != "update.available" || !strings.Contains(string(got[0].Data), "1.1") || got[1].Type != "task.done" {
		t.Fatalf("事件：%+v", got)
	}
}

func TestSnippets(t *testing.T) {
	local := Snippets(SnippetInput{Exe: "/opt/my dir/lemuni-drive", DataDir: "/d", Token: "lmd_x'y"})
	if len(local) != 5 {
		t.Fatalf("本机片段数量 %d", len(local))
	}
	for _, s := range local {
		if strings.Contains(s.Text, "--token") {
			t.Fatalf("令牌不能出现在进程参数里：%s", s.Text)
		}
		if !strings.Contains(s.Text, "LEMUNI_MCP_TOKEN") {
			t.Fatalf("%s 应经环境变量传令牌", s.Client)
		}
		if strings.HasPrefix(strings.TrimSpace(s.Text), "{") {
			var v any
			if err := json.Unmarshal([]byte(s.Text), &v); err != nil {
				t.Fatalf("%s 的 JSON 不合法：%v", s.Client, err)
			}
		}
	}
	if !strings.Contains(local[0].Text, `'/opt/my dir/lemuni-drive'`) || !strings.Contains(local[0].Text, `'LEMUNI_MCP_TOKEN=lmd_x'\''y'`) {
		t.Fatalf("shell 引号：%s", local[0].Text)
	}
	remote := Snippets(SnippetInput{URL: "https://d.example.com/mcp", Token: "lmd_t"})
	if len(remote) != 4 || !strings.Contains(remote[0].Text, "--transport http") || !strings.Contains(remote[1].Text, "Bearer lmd_t") {
		t.Fatalf("远程片段：%+v", remote)
	}
	if strings.Contains(remote[2].Text, "lmd_t") {
		t.Fatal("Codex 片段应从环境变量读令牌")
	}
	noTok := Snippets(SnippetInput{Exe: "lemuni-drive"})
	if strings.Contains(noTok[1].Text, "env") {
		t.Fatal("没有令牌时不写 env")
	}
}
