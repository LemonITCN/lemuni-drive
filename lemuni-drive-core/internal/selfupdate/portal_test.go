package selfupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// twoSides 是一台 TLS 服务器同时充当 GitHub（/api 版本列表、/gh/<文件名> 下载）与官网镜像（/releases/current.json、
// /releases/<版本>/<文件名>）。各边的文件可以分别改动或删掉，用来测「取较新」「下载回退」「验签失败拒装」。
type twoSides struct {
	srv          *httptest.Server
	ghVersion    string
	ghFiles      map[string][]byte
	ghStatus     int
	portalVer    string
	portalFiles  map[string][]byte
	portalStatus int
	portalHits   atomic.Int64
	ghHits       atomic.Int64
}

func newTwoSides(t *testing.T) *twoSides {
	t.Helper()
	s := &twoSides{}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api":
			if s.ghStatus != 0 {
				w.WriteHeader(s.ghStatus)
				return
			}
			var list []map[string]any
			if s.ghVersion != "" {
				var as []map[string]any
				for n, b := range s.ghFiles {
					as = append(as, map[string]any{"name": n, "size": len(b), "browser_download_url": s.srv.URL + "/gh/" + n})
				}
				list = append(list, map[string]any{"tag_name": "v" + s.ghVersion, "name": "LemuniDrive " + s.ghVersion, "body": "GitHub 说明",
					"html_url": s.srv.URL + "/tag/v" + s.ghVersion, "published_at": "2026-12-05T00:00:00Z", "assets": as})
			}
			_ = json.NewEncoder(w).Encode(list)
		case strings.HasPrefix(r.URL.Path, "/gh/"):
			s.ghHits.Add(1)
			b, ok := s.ghFiles[strings.TrimPrefix(r.URL.Path, "/gh/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(b)
		case r.URL.Path == "/releases/current.json":
			if s.portalStatus != 0 {
				w.WriteHeader(s.portalStatus)
				return
			}
			var fs []map[string]any
			for n, b := range s.portalFiles {
				fs = append(fs, map[string]any{"name": n, "size": len(b)})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"version": s.portalVer, "tag": "v" + s.portalVer, "dir": s.portalVer + "/",
				"notes": "官网说明", "publishedAt": "2026-12-05T00:00:00Z", "files": fs})
		case strings.HasPrefix(r.URL.Path, "/releases/"+s.portalVer+"/"):
			s.portalHits.Add(1)
			b, ok := s.portalFiles[strings.TrimPrefix(r.URL.Path, "/releases/"+s.portalVer+"/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(b)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *twoSides) updater(k *kit, current string) *Updater {
	return &Updater{APIURL: s.srv.URL + "/api", PortalBase: s.srv.URL + "/releases/", Client: s.srv.Client(), PublicKey: k.pub,
		Current: current, GOOS: "linux", GOARCH: "amd64", ExePath: k.exe, SkipExecCheck: true}
}

func copyFiles(m map[string][]byte) map[string][]byte {
	out := map[string][]byte{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func TestCheckSameVersionPrefersPortal(t *testing.T) {
	k := newKit(t, "linux")
	files := k.release(t, "0.2.0", "linux", "amd64", "new").files
	s := newTwoSides(t)
	s.ghVersion, s.ghFiles = "0.2.0", copyFiles(files)
	s.ghFiles["extra.txt"] = []byte("only on github")
	s.portalVer, s.portalFiles = "0.2.0", copyFiles(files)
	rel, err := s.updater(k, "0.1.0").Check(context.Background())
	if err != nil || rel == nil || rel.Version != "0.2.0" || rel.Notes != "官网说明" {
		t.Fatalf("一样新时应用官网：%+v %v", rel, err)
	}
	pkg := rel.Asset(PackageName("0.2.0", "linux", "amd64"))
	if pkg == nil || !strings.HasPrefix(pkg.URL, s.srv.URL+"/releases/0.2.0/") || !strings.HasPrefix(pkg.Fallback, s.srv.URL+"/gh/") {
		t.Fatalf("官网地址与 GitHub 备用地址：%+v", pkg)
	}
	if e := rel.Asset("extra.txt"); e == nil || !strings.HasPrefix(e.URL, s.srv.URL+"/gh/") {
		t.Fatalf("官网没镜像的文件应补上 GitHub 的：%+v", e)
	}
	if rel.URL != s.srv.URL+"/tag/v0.2.0" {
		t.Fatalf("发布页应用 GitHub 的：%s", rel.URL)
	}
}

func TestCheckPicksNewerSide(t *testing.T) {
	k := newKit(t, "linux")
	s := newTwoSides(t)
	s.ghVersion, s.ghFiles = "0.2.0", k.release(t, "0.2.0", "linux", "amd64", "a").files
	s.portalVer, s.portalFiles = "0.3.0", k.release(t, "0.3.0", "linux", "amd64", "b").files
	rel, err := s.updater(k, "0.1.0").Check(context.Background())
	if err != nil || rel == nil || rel.Version != "0.3.0" || !strings.Contains(rel.Asset(SumsName).URL, "/releases/0.3.0/") {
		t.Fatalf("官网更新时用官网：%+v %v", rel, err)
	}
	if fb := rel.Asset(SumsName).Fallback; fb != GitHubDownloadBase+"v0.3.0/SHA256SUMS" {
		t.Fatalf("官网独有的版本，备用地址应指向 GitHub 同标签：%s", fb)
	}
	s.ghVersion, s.ghFiles = "0.4.0", k.release(t, "0.4.0", "linux", "amd64", "c").files
	rel, err = s.updater(k, "0.1.0").Check(context.Background())
	if err != nil || rel == nil || rel.Version != "0.4.0" || rel.Asset(SumsName).Fallback != "" || !strings.Contains(rel.Asset(SumsName).URL, "/gh/") {
		t.Fatalf("GitHub 更新时用 GitHub：%+v %v", rel, err)
	}
}

func TestCheckOneSideFails(t *testing.T) {
	k := newKit(t, "linux")
	s := newTwoSides(t)
	s.ghVersion, s.ghFiles = "0.2.0", k.release(t, "0.2.0", "linux", "amd64", "a").files
	s.portalStatus = http.StatusInternalServerError
	if rel, err := s.updater(k, "0.1.0").Check(context.Background()); err != nil || rel == nil || rel.Version != "0.2.0" {
		t.Fatalf("官网出错时用 GitHub：%+v %v", rel, err)
	}
	s.portalStatus = http.StatusNotFound
	if rel, err := s.updater(k, "0.1.0").Check(context.Background()); err != nil || rel == nil || rel.Version != "0.2.0" {
		t.Fatalf("官网 404（还没有这个产品）时用 GitHub：%+v %v", rel, err)
	}
	s.portalStatus, s.portalVer, s.portalFiles = 0, "0.2.0", s.ghFiles
	s.ghStatus = http.StatusForbidden // GitHub 限流
	if rel, err := s.updater(k, "0.1.0").Check(context.Background()); err != nil || rel == nil || rel.Version != "0.2.0" ||
		!strings.Contains(rel.Asset(SumsName).URL, "/releases/") {
		t.Fatalf("GitHub 失败时用官网：%+v %v", rel, err)
	}
	s.portalStatus = http.StatusBadGateway
	if _, err := s.updater(k, "0.1.0").Check(context.Background()); err == nil || !strings.Contains(err.Error(), "限流") {
		t.Fatalf("两边都失败才报错（报 GitHub 的原因）：%v", err)
	}
	s.portalStatus = http.StatusNotFound
	if _, err := s.updater(k, "0.1.0").Check(context.Background()); err == nil {
		t.Fatal("官网 404 + GitHub 失败应报错")
	}
}

func TestPortalOffChecksGitHubOnly(t *testing.T) {
	k := newKit(t, "linux")
	s := newTwoSides(t)
	s.ghVersion, s.ghFiles = "0.2.0", k.release(t, "0.2.0", "linux", "amd64", "a").files
	s.portalVer, s.portalFiles = "0.9.0", k.release(t, "0.9.0", "linux", "amd64", "b").files
	u := s.updater(k, "0.1.0")
	u.PortalBase = ""
	if rel, err := u.Check(context.Background()); err != nil || rel == nil || rel.Version != "0.2.0" {
		t.Fatalf("关闭官网后只看 GitHub：%+v %v", rel, err)
	}
}

// 官网的文件下载失败（这里是镜像缺了安装包）：改从 GitHub 下载同一个文件，照样验签、核对哈希后安装。
func TestApplyFallsBackToGitHub(t *testing.T) {
	k := newKit(t, "linux")
	files := k.release(t, "0.2.0", "linux", "amd64", "new-from-github").files
	s := newTwoSides(t)
	s.ghVersion, s.ghFiles = "0.2.0", copyFiles(files)
	s.portalVer, s.portalFiles = "0.2.0", copyFiles(files)
	s.portalStatus = 0
	u := s.updater(k, "0.1.0")
	rel, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	delete(s.portalFiles, PackageName("0.2.0", "linux", "amd64")) // 镜像里这个文件没了（current.json 已读过）
	if _, err := u.Apply(context.Background(), rel); err != nil {
		t.Fatalf("官网下载失败应改从 GitHub 下载：%v", err)
	}
	if k.content(t) != "new-from-github" {
		t.Fatal("没有装上新版本")
	}
	if s.portalHits.Load() < 3 || s.ghHits.Load() != 1 {
		t.Fatalf("清单与签名应从官网取、安装包回退到 GitHub：官网 %d 次、GitHub %d 次", s.portalHits.Load(), s.ghHits.Load())
	}
}

// 官网上的清单被换成别人签的：验签失败直接拒装，不会去 GitHub 再试，也不改动程序。
func TestApplyPortalBadSignatureRejected(t *testing.T) {
	k := newKit(t, "linux")
	files := k.release(t, "0.2.0", "linux", "amd64", "x").files
	s := newTwoSides(t)
	s.ghVersion, s.ghFiles = "0.2.0", copyFiles(files)
	s.portalVer, s.portalFiles = "0.2.0", copyFiles(files)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	s.portalFiles[SigName] = SignSums(other, files[SumsName])
	u := s.updater(k, "0.1.0")
	rel, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Apply(context.Background(), rel); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("官网签名不对应拒绝：%v", err)
	}
	if k.content(t) != "old-binary" {
		t.Fatal("验签失败不能改动程序")
	}
}

// 官网版本比 GitHub 新、GitHub 上也还没有这个标签：官网的文件全取不到时报错，程序不变。
func TestApplyPortalOnlyAndUnavailable(t *testing.T) {
	k := newKit(t, "linux")
	s := newTwoSides(t)
	s.portalStatus = 0
	s.portalVer, s.portalFiles = "0.3.0", k.release(t, "0.3.0", "linux", "amd64", "x").files
	s.ghStatus = http.StatusNotFound
	u := s.updater(k, "0.1.0")
	rel, err := u.Check(context.Background())
	if err != nil || rel == nil || rel.Version != "0.3.0" {
		t.Fatalf("只有官网有：%+v %v", rel, err)
	}
	for i := range rel.Assets { // 备用地址指向真实 GitHub，测试里换成本机不存在的地址
		rel.Assets[i].Fallback = s.srv.URL + "/gh/none-" + rel.Assets[i].Name
	}
	s.portalFiles = map[string][]byte{}
	if _, err := u.Apply(context.Background(), rel); err == nil {
		t.Fatal("两边都下载不到应失败")
	}
	if k.content(t) != "old-binary" {
		t.Fatal("失败时不能改动程序")
	}
}

func TestParsePortalRejects(t *testing.T) {
	for _, b := range []string{
		`{"version":"0.2.0","dir":"0.1.0/"}`,
		`{"version":"0.2.0","dir":"0.2.0"}`,
		`{"version":"../x","dir":"../x/"}`,
		`{"version":"0.2.0","tag":"v0.3.0","dir":"0.2.0/"}`,
		`{"version":"abc","dir":"abc/"}`,
		`not json`,
	} {
		if _, err := parsePortal(strings.NewReader(b), "https://p/"); err == nil {
			t.Errorf("应拒绝 %s", b)
		}
	}
	rel, err := parsePortal(strings.NewReader(`{"version":"0.2.0","dir":"0.2.0/","files":[{"name":"../evil"},{"name":"a\\b"},{"name":".hidden"},{"name":""},{"name":"ok.zip"}]}`), "https://p/")
	if err != nil || len(rel.Assets) != 1 || rel.Assets[0].URL != "https://p/0.2.0/ok.zip" ||
		rel.Assets[0].Fallback != GitHubDownloadBase+"v0.2.0/ok.zip" || rel.Tag != "v0.2.0" {
		t.Fatalf("文件名过滤：%+v %v", rel, err)
	}
	if rel, err := parsePortal(strings.NewReader(`{"version":"0.3.0-beta.1","dir":"0.3.0-beta.1/"}`), "https://p/"); rel != nil || err != nil {
		t.Fatalf("预发布版当作没有：%v %v", rel, err)
	}
}

func TestPortalBaseEnv(t *testing.T) {
	t.Setenv(PortalEnv, "")
	if PortalBase() != DefaultPortalBase {
		t.Fatal(PortalBase())
	}
	t.Setenv(PortalEnv, "off")
	if PortalBase() != "" {
		t.Fatal("off 应关闭")
	}
	t.Setenv(PortalEnv, "https://mirror.example/x")
	if PortalBase() != "https://mirror.example/x/" {
		t.Fatal(PortalBase())
	}
	if New().PortalBase != "https://mirror.example/x/" {
		t.Fatal("New 应使用环境变量里的镜像")
	}
}

func TestPortalNotHTTPS(t *testing.T) {
	u := &Updater{PortalBase: "http://p/", APIURL: "https://127.0.0.1:1/api", Client: http.DefaultClient}
	if _, err := u.checkPortal(context.Background()); err == nil {
		t.Fatal("非 HTTPS 镜像应拒绝")
	}
}
