package api

// 桌面客户端专用接口（docs/desktop.md §4、§9；spec §15.1）：界面与守护进程的版本协商、系统级占位（macOS File Provider /
// Windows Cloud Files）用的条目标识、版本与增量变更。全部只在本机控制通道上提供（needLocal），以本机所有者身份访问存储。

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/fileprovider"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/placeholder"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

// 本机控制通道协议版本（docs/desktop.md §4.3）。界面与守护进程的发布版本可以不同，只要协议版本兼容。
// 接口只增不改时不升 ClientProtocol；删改了界面依赖的接口或语义时升 ClientProtocol，并把 MinClientProtocol 提到
// 仍然兼容的最低值。
const (
	ClientProtocol    = 1
	MinClientProtocol = 1
)

// CodeSyncAnchorExpired 是同步锚点失效的错误码（HTTP 410），客户端应丢弃本地状态重新全量枚举。
const CodeSyncAnchorExpired = "sync_anchor_expired"

// processStart 近似守护进程启动时间（本包初始化时刻）。
var processStart = time.Now().UTC()

// FileProviderDBFile 是占位同步数据库在数据目录里的文件名。
const FileProviderDBFile = "fileprovider.db"

type helloReq struct {
	Name     string `json:"name"`     // 界面程序名，例如 LemuniDrive
	Platform string `json:"platform"` // macos / windows / linux
	Version  string `json:"version"`  // 界面版本
	Protocol int    `json:"protocol"` // 界面实现的协议版本
	// CorePath 界面安装包里自带的内核路径（用来判断正在运行的守护进程是不是本安装包的内核）。
	CorePath string `json:"core_path,omitempty"`
}

type helloResp struct {
	Product           string    `json:"product"`
	Version           string    `json:"version"`
	Commit            string    `json:"commit,omitempty"`
	Protocol          int       `json:"protocol"`
	MinClientProtocol int       `json:"min_client_protocol"`
	OS                string    `json:"os"`
	Arch              string    `json:"arch"`
	PID               int       `json:"pid"`
	Executable        string    `json:"executable"`
	DataDir           string    `json:"data_dir"`
	StartedAt         time.Time `json:"started_at"`
	Features          []string  `json:"features"`
	// Compatible 为 false 时界面不能继续使用（按 Action 提示）。
	Compatible bool `json:"compatible"`
	// SameVersion 界面与守护进程版本完全相同。
	SameVersion bool `json:"same_version"`
	// BundledCore 正在运行的守护进程就是界面安装包里的内核。
	BundledCore bool `json:"bundled_core"`
	// Action：none / restart_daemon（守护进程是本安装包的旧内核，重启即可换成新的）/ upgrade_client（界面太旧）/
	// upgrade_daemon（守护进程是另外安装的旧版本，需要升级它）。
	Action  string `json:"action"`
	Message string `json:"message,omitempty"`
}

// hClientHello 界面启动后的第一个请求：交换版本，决定能否继续、是否要重启 / 升级守护进程。
func (s *Server) hClientHello(w http.ResponseWriter, r *http.Request) {
	var in helloReq
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	exe, _ := os.Executable()
	exe = realPath(exe)
	resp := helloResp{Product: version.Product, Version: version.Version, Commit: version.Commit, Protocol: ClientProtocol,
		MinClientProtocol: MinClientProtocol, OS: runtime.GOOS, Arch: runtime.GOARCH, PID: os.Getpid(), Executable: exe,
		DataDir: s.opt.Dir.Root, StartedAt: processStart, Features: s.desktopFeatures(), Action: "none"}
	resp.SameVersion = in.Version != "" && in.Version == version.Version
	resp.BundledCore = in.CorePath != "" && exe != "" && samePath(realPath(in.CorePath), exe)
	switch {
	case in.Protocol <= 0:
		s.fail(w, r, apierr.BadRequest("缺少 protocol"))
		return
	case in.Protocol < MinClientProtocol:
		resp.Action, resp.Message = "upgrade_client", "界面版本过旧，请升级 LemuniDrive"
	case in.Protocol > ClientProtocol:
		if resp.BundledCore {
			resp.Action, resp.Message = "restart_daemon", "后台服务仍是旧版本，需要重新启动"
		} else {
			resp.Action, resp.Message = "upgrade_daemon", "后台服务（另外安装的 lemuni-drive）版本过旧，请升级后再试"
		}
	default:
		resp.Compatible = true
		if !resp.SameVersion && resp.BundledCore {
			resp.Action, resp.Message = "restart_daemon", "后台服务与界面版本不同，建议重新启动后台服务"
		}
	}
	ok(w, resp)
}

func (s *Server) desktopFeatures() []string {
	f := []string{"fileprovider"}
	if placeholder.Supported() == nil {
		f = append(f, "syncroots") // Windows Cloud Files 同步根（h_syncroots.go）
	}
	if s.opt.Mounts != nil {
		f = append(f, "mounts")
	}
	if s.opt.Updater != nil {
		f = append(f, "update")
	}
	if _, ok := s.opt.Updater.(ClientUpdater); ok {
		f = append(f, "client_update")
	}
	if s.opt.Server != nil {
		f = append(f, "server")
	}
	if s.opt.Jobs != nil {
		f = append(f, "jobs")
	}
	return f
}

func realPath(p string) string {
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if rp, err := filepath.EvalSymlinks(p); err == nil {
		p = rp
	}
	return filepath.Clean(p)
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b) // 默认文件系统不区分大小写
	}
	return a == b
}

// ---------- 系统级占位 ----------

// fpLazy 在第一次使用时打开占位同步服务（<数据目录>/fileprovider.db），引擎关闭时一并关闭。
type fpLazy struct {
	s    *Server
	once sync.Once
	svc  *fileprovider.Service
	err  error
}

func (l *fpLazy) get(_ *http.Request) (*fileprovider.Service, error) {
	l.once.Do(func() {
		if l.s.opt.Dir.Root == "" || l.s.eng == nil {
			l.err = apierr.New(apierr.CodeNotSupported, "本进程不提供系统级占位")
			return
		}
		svc, err := fileprovider.Open(context.Background(), fileprovider.Options{
			Path: l.s.opt.Dir.Path(FileProviderDBFile), FS: l.s.eng, Events: l.s.eng.Events(),
			Principal: localPrincipal(), Log: l.s.log,
		})
		if err != nil {
			l.err = err
			return
		}
		svc.Start()
		l.s.eng.OnClose(func() { _ = svc.Close() })
		l.svc = svc
	})
	return l.svc, l.err
}

// desktopRoutes 注册桌面客户端专用接口（调用方已套上 needLocal）。
func (s *Server) desktopRoutes(r chi.Router) {
	r.Post("/client/hello", s.hClientHello)
	r.Get("/client/update", s.hClientUpdate)
	r.Post("/client/update", s.hClientUpdateCheck)
	r.Post("/client/update/download", s.hClientUpdateDownload)
	r.Delete("/client/update/download", s.hClientUpdateCancel)
	r.Post("/client/update/apply", s.hClientUpdateApply)
	l := &fpLazy{s: s}
	r.Get("/fp/roots", l.hRoots)
	r.Post("/fp/roots", l.hRootAdd)
	r.Delete("/fp/roots", l.hRootRemove)
	r.Get("/fp/list", l.hList)
	r.Get("/fp/item", l.hItem)
	r.Get("/fp/changes", l.hChanges)
	r.Put("/fp/content", l.hWrite)
	s.syncRootRoutes(r) // Windows 同步根（h_syncroots.go）
}

func (l *fpLazy) fail(w http.ResponseWriter, r *http.Request, err error) {
	var ce *fileprovider.ConflictError
	switch {
	case errors.Is(err, fileprovider.ErrAnchorExpired):
		apierr.Write(w, &apierr.Error{Status: http.StatusGone, Code: CodeSyncAnchorExpired, Message: "同步锚点已失效，请重新枚举"})
	case errors.Is(err, fileprovider.ErrBadAnchor):
		l.s.fail(w, r, apierr.BadRequest("同步锚点格式不正确"))
	case errors.Is(err, fileprovider.ErrClosed):
		l.s.fail(w, r, apierr.New(apierr.CodeUnavailable, "守护进程正在停止"))
	case errors.As(err, &ce):
		e := apierr.Conflict(ce.Error())
		if ce.Current != nil {
			e = e.WithDetail("current", ce.Current)
		} else {
			e = e.WithDetail("deleted", true)
		}
		l.s.fail(w, r, e)
	default:
		l.s.fail(w, r, err)
	}
}

func qRoot(r *http.Request) (string, error) {
	v := strings.TrimSpace(r.URL.Query().Get("root"))
	if v == "" {
		return "", apierr.BadRequest("缺少参数 root")
	}
	return v, nil
}

func (l *fpLazy) hRoots(w http.ResponseWriter, r *http.Request) {
	svc, err := l.get(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	roots, err := svc.Roots(r.Context())
	if err != nil {
		l.fail(w, r, err)
		return
	}
	ok(w, items(roots, ""))
}

func (l *fpLazy) hRootAdd(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(r, &in); err != nil {
		l.fail(w, r, err)
		return
	}
	if strings.TrimSpace(in.Path) == "" {
		l.fail(w, r, apierr.BadRequest("缺少 path"))
		return
	}
	svc, err := l.get(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	root, err := svc.Register(r.Context(), in.Path)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	ok(w, root)
}

func (l *fpLazy) hRootRemove(w http.ResponseWriter, r *http.Request) {
	root, err := qRoot(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	svc, err := l.get(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	if err := svc.Forget(r.Context(), root); err != nil {
		l.fail(w, r, err)
		return
	}
	noContent(w)
}

func (l *fpLazy) hList(w http.ResponseWriter, r *http.Request) {
	root, err := qRoot(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	limit, err := qLimit(r, fileprovider.MaxPage)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	svc, err := l.get(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	res, err := svc.List(r.Context(), root, q.Get("path"), q.Get("id"), q.Get("cursor"), limit)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	ok(w, res)
}

func (l *fpLazy) hItem(w http.ResponseWriter, r *http.Request) {
	root, err := qRoot(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	if q.Get("path") == "" && q.Get("id") == "" {
		l.fail(w, r, apierr.BadRequest("缺少参数 path 或 id"))
		return
	}
	svc, err := l.get(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	it, err := svc.Item(r.Context(), root, q.Get("path"), q.Get("id"))
	if err != nil {
		l.fail(w, r, err)
		return
	}
	ok(w, it)
}

func (l *fpLazy) hChanges(w http.ResponseWriter, r *http.Request) {
	root, err := qRoot(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	limit, err := qLimit(r, fileprovider.MaxPage)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	svc, err := l.get(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	res, err := svc.Changes(r.Context(), root, strings.TrimSpace(r.URL.Query().Get("anchor")), limit)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	ok(w, res)
}

// hWrite 条件写入（本地修改上传 / 新建文件）：if_version=<内容版本> 或 if_absent=1；冲突时 409，detail.current 为云端当前条目
// （云端已删除时 detail.deleted=true）。
func (l *fpLazy) hWrite(w http.ResponseWriter, r *http.Request) {
	root, err := qRoot(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	path, err := qPath(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	size := r.ContentLength
	if size < 0 {
		size = -1
	}
	if n, err := qInt(r, "size", -1); err != nil {
		l.fail(w, r, err)
		return
	} else if n >= 0 {
		size = n
	}
	mod, err := qTime(r, "mod_time")
	if err != nil {
		l.fail(w, r, err)
		return
	}
	opt := fileprovider.WriteOptions{Size: size, IfVersion: strings.TrimSpace(r.URL.Query().Get("if_version")), IfAbsent: qBool(r, "if_absent")}
	if mod != nil {
		opt.ModTime = *mod
	}
	body := io.Reader(r.Body)
	if lim := l.s.opt.MaxUploadSize; lim > 0 {
		if size > lim {
			l.fail(w, r, apierr.New(apierr.CodeTooLarge, "文件超出上传大小上限"))
			return
		}
		body = http.MaxBytesReader(w, r.Body, lim)
	}
	svc, err := l.get(r)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	it, err := svc.Write(r.Context(), root, path, body, opt)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			err = apierr.New(apierr.CodeTooLarge, "文件超出上传大小上限")
		}
		l.fail(w, r, err)
		return
	}
	ok(w, it)
}
