package main

import (
	"encoding/json"
	"strings"
	"testing"
)

const inspectResp = `{"provider":"baidu","provider_name":"百度网盘","link":"https://pan.baidu.com/s/1abc",
"info":{"title":"课程","owner":"张三","file_count":-1,"total_size":-1},"path":"/",
"entries":[{"path":"/第一章","name":"第一章","is_dir":true,"size":-1,"id":"1"},{"path":"/第一章/1.mp4","name":"1.mp4","is_dir":false,"size":2048,"id":"2"},
{"path":"/说明.txt","name":"说明.txt","is_dir":false,"size":10,"id":"3"}],
"truncated":true,"next_cursor":"CUR","stats":{"files":2,"dirs":1,"size":2058},"opened_via":"百度","can_save_to":["百度"]}`

func TestShareInspectTree(t *testing.T) {
	f, out, _ := setup(t, "", false)
	f.on("POST /shares/inspect", inspectResp)
	if code := run([]string{"share", "inspect", "链接", "https://pan.baidu.com/s/1abc", "提取码", "abcd", "--depth", "2"}); code != 0 {
		t.Fatalf("退出码 %d", code)
	}
	r := f.find("POST", "/shares/inspect")
	var body map[string]any
	_ = json.Unmarshal(r.Body, &body)
	if body["text"] != "链接 https://pan.baidu.com/s/1abc 提取码 abcd" || body["depth"] != float64(2) {
		t.Fatalf("请求体：%s", r.Body)
	}
	s := out.String()
	for _, want := range []string{"百度网盘  课程", "第一章/\n  1.mp4  2.0 KiB", "说明.txt", "--cursor CUR", "可直接转存到：百度"} {
		if !strings.Contains(s, want) {
			t.Fatalf("输出缺少 %q：\n%s", want, s)
		}
	}
}

func TestShareSaveAndNativeShare(t *testing.T) {
	f, out, _ := setup(t, "", false)
	f.on("POST /shares/save", `{"task":{"id":"T1","state":"queued","spec":{"kind":"share_save","src":"https://pan.baidu.com/s/1abc","dst":"/阿里/x","share":{"provider":"baidu","id":"1abc","opener":"百度","staged":true}}}}`)
	if code := run([]string{"share", "save", "https://pan.baidu.com/s/1abc", "--to", "/阿里/x", "--path", "/第一章", "--path", "/说明.txt",
		"--include", "*.mp4", "--via", "百度", "--no-wait"}); code != 0 {
		t.Fatalf("退出码 %d", code)
	}
	r := f.find("POST", "/shares/save")
	var body map[string]any
	_ = json.Unmarshal(r.Body, &body)
	paths, _ := body["paths"].([]any)
	if len(paths) != 2 || body["target"] != "/阿里/x" || body["via_storage"] != "百度" || body["conflict"] != "rename" {
		t.Fatalf("请求体：%s", r.Body)
	}
	if !strings.Contains(out.String(), "T1") {
		t.Fatalf("输出：%s", out.String())
	}
	// 缺 --to 是参数错误
	if code := run([]string{"share", "save", "https://pan.baidu.com/s/1abc", "--all"}); code != 2 {
		t.Fatalf("缺 --to：%d", code)
	}
	// share list 仍是原生分享
	f.on("GET /shares", `[]`)
	_ = run([]string{"share", "list"})
	if f.find("GET", "/shares") == nil {
		t.Fatal("share list 应走原生分享接口")
	}
	// parse 不连守护进程
	out.Reset()
	if code := run([]string{"share", "parse", "https://pan.xunlei.com/s/abc"}); code != 0 || !strings.Contains(out.String(), "迅雷云盘") {
		t.Fatalf("parse：%d %s", code, out.String())
	}
}
