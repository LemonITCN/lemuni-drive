package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinkCommands(t *testing.T) {
	f, out, errOut := setup(t, "", false)
	f.on("POST /fs/public-link/info", `{"public":false,"public_source":"bucket_acl","domains":[{"host":"b.cos.test","scheme":"https","kind":"default","signable":true,"default":true},{"host":"cdn.test","scheme":"https","kind":"cdn","signable":false,"note":"只能生成公开地址"}],"max_expires_seconds":0,"warnings":["密钥没有 CDN 读权限"]}`)
	f.on("POST /fs/public-link", `{"url":"https://b.cos.test/a.txt","domain":"b.cos.test","signed":false,"public":false}`)
	f.routes["POST /fs/public-link/export"] = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Lemuni-Count", "2")
		w.Header().Set("X-Lemuni-Truncated", "true")
		_, _ = w.Write([]byte("https://b.cos.test/1\nhttps://b.cos.test/2\n"))
	}

	if code := run([]string{"link", "info", "/cos/a.txt"}); code != 0 {
		t.Fatalf("info 退出码 %d：%s", code, errOut)
	}
	if !strings.Contains(out.String(), "私有读") || !strings.Contains(out.String(), "CDN 加速域名") || !strings.Contains(errOut.String(), "CDN 读权限") {
		t.Fatalf("info 输出：%s / %s", out, errOut)
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"link", "create", "/cos/a.txt"}); code != 0 {
		t.Fatalf("create 退出码 %d", code)
	}
	if strings.TrimSpace(out.String()) != "https://b.cos.test/a.txt" || !strings.Contains(errOut.String(), "私有读") {
		t.Fatalf("create 输出：%s / %s", out, errOut)
	}
	// --signed 默认 1 小时；--expires 必须配 --signed
	if code := run([]string{"link", "create", "/cos/a.txt", "--signed", "--domain", "b.cos.test", "--download"}); code != 0 {
		t.Fatalf("create --signed 退出码 %d", code)
	}
	var body map[string]any
	reqs := f.reqs
	_ = json.Unmarshal(reqs[len(reqs)-1].Body, &body)
	if body["signed"] != true || body["expires_seconds"] != float64(3600) || body["domain"] != "b.cos.test" || body["download"] != true {
		t.Fatalf("请求体：%v", body)
	}
	if code := run([]string{"link", "create", "/cos/a.txt", "--expires", "40m"}); code != 2 {
		t.Fatalf("--expires 不配 --signed 应是参数错误，实际 %d", code)
	}

	// export 写文件
	errOut.Reset()
	dst := filepath.Join(t.TempDir(), "links.txt")
	if code := run([]string{"link", "export", "/cos/dir", "--csv", "--no-recursive", "--signed", "--expires", "7d", "-o", dst}); code != 0 {
		t.Fatalf("export 退出码 %d：%s", code, errOut)
	}
	b, _ := os.ReadFile(dst)
	if string(b) != "https://b.cos.test/1\nhttps://b.cos.test/2\n" || !strings.Contains(errOut.String(), "只导出了前 2 个") {
		t.Fatalf("export：%q / %s", b, errOut)
	}
	body = nil
	_ = json.Unmarshal(f.find("POST", "/fs/public-link/export").Body, &body)
	if body["format"] != "csv" || body["recursive"] != false || body["expires_seconds"] != float64(7*86400) {
		t.Fatalf("export 请求体：%v", body)
	}

	// 原来的直链命令不受影响
	f.on("POST /fs/link", `{"url":"https://direct.test/x"}`)
	out.Reset()
	if code := run([]string{"link", "/cos/a.txt"}); code != 0 || !strings.Contains(out.String(), "direct.test") {
		t.Fatalf("直链：%d %s", code, out)
	}
}

func TestShareListErrors(t *testing.T) {
	f, out, errOut := setup(t, "", false)
	f.on("GET /shares", `{"items":[{"id":"1","storage":"bd","url":"https://pan.test/s/1","paths":["/bd/a"]}],"errors":[{"storage":"ali","code":"unavailable","message":"网盘暂时不可用"}]}`)
	if code := run([]string{"share", "list"}); code != 0 {
		t.Fatalf("退出码 %d", code)
	}
	if !strings.Contains(out.String(), "pan.test/s/1") || !strings.Contains(errOut.String(), "ali") {
		t.Fatalf("输出：%s / %s", out, errOut)
	}
}
