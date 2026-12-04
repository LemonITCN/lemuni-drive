package api

// Windows 同步根（系统级占位，docs/desktop.md §9.3、§12；spec §15.1）：只在本机控制通道上提供（调用方已套上 needLocal），
// 以本机所有者身份访问存储。Windows 客户端在「挂载 → 系统级占位」新建与移除，资源管理器右键菜单经 pin / free 处理。
//
//	GET    /api/v1/fp/syncroots                 {items, supported, reason}
//	POST   /api/v1/fp/syncroots                 {name, source, path?} → 新建并连接
//	DELETE /api/v1/fp/syncroots/{id}            断开、注销并删除配置（已下载的文件留在原处）
//	POST   /api/v1/fp/syncroots/{id}/reconnect  重新连接
//	POST   /api/v1/fp/syncroots/pin             {path, pinned}：本机路径「始终保留在此设备上」/ 取消
//	POST   /api/v1/fp/syncroots/free            {path}：本机路径释放空间

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/placeholder"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

// SyncRootsFile 是同步根配置在数据目录里的文件名。
const SyncRootsFile = "syncroots.json"

// srLazy 在第一次使用时打开同步根管理（并连接已配置的同步根），引擎关闭时一并断开。
type srLazy struct {
	s    *Server
	once sync.Once
	m    *placeholder.Manager
	err  error
}

func (l *srLazy) get() (*placeholder.Manager, error) {
	l.once.Do(func() {
		if l.s.opt.Dir.Root == "" || l.s.eng == nil {
			l.err = apierr.New(apierr.CodeNotSupported, "本进程不提供系统级占位")
			return
		}
		m, err := placeholder.OpenManager(context.Background(), placeholder.ManagerOptions{
			File: l.s.opt.Dir.Path(SyncRootsFile), FS: l.s.eng, Principal: localPrincipal(), Events: l.s.eng.Events(),
			Logger: l.s.log, ProviderVersion: version.Version,
		})
		if err != nil {
			l.err = err
			return
		}
		l.s.eng.OnClose(func() { _ = m.Close() })
		l.m = m
	})
	return l.m, l.err
}

// syncRootRoutes 注册同步根接口（desktopRoutes 调用，已在 needLocal 之内）。
func (s *Server) syncRootRoutes(r chi.Router) {
	l := &srLazy{s: s}
	r.Get("/fp/syncroots", l.hList)
	r.Post("/fp/syncroots", l.hAdd)
	r.Post("/fp/syncroots/pin", l.hPin)
	r.Post("/fp/syncroots/free", l.hFree)
	r.Delete("/fp/syncroots/{id}", l.hRemove)
	r.Post("/fp/syncroots/{id}/reconnect", l.hReconnect)
}

func (l *srLazy) fail(w http.ResponseWriter, r *http.Request, err error) {
	var inv *placeholder.ErrInvalid
	switch {
	case errors.As(err, &inv):
		l.s.fail(w, r, apierr.BadRequest("%s", inv.Msg))
	case errors.Is(err, placeholder.ErrNotFound):
		l.s.fail(w, r, apierr.NotFound("同步根"))
	case errors.Is(err, placeholder.ErrUnsupported):
		l.s.fail(w, r, apierr.New(apierr.CodeNotSupported, err.Error()))
	default:
		l.s.fail(w, r, err)
	}
}

func (l *srLazy) hList(w http.ResponseWriter, r *http.Request) {
	m, err := l.get()
	if err != nil {
		l.fail(w, r, err)
		return
	}
	reason := ""
	if e := placeholder.Supported(); e != nil {
		reason = e.Error()
	}
	ok(w, map[string]any{"items": m.List(), "supported": reason == "", "reason": reason})
}

func (l *srLazy) hAdd(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name   string `json:"name"`
		Source string `json:"source"`
		Path   string `json:"path"`
	}
	if err := decode(r, &in); err != nil {
		l.fail(w, r, err)
		return
	}
	m, err := l.get()
	if err != nil {
		l.fail(w, r, err)
		return
	}
	v, err := m.Add(r.Context(), in.Name, in.Source, in.Path)
	if err != nil {
		l.fail(w, r, err)
		return
	}
	l.s.eng.Events().Publish(engine.Event{Type: "fp.syncroot", Data: map[string]any{"id": v.ID, "type": "added"}})
	ok(w, v)
}

func (l *srLazy) hRemove(w http.ResponseWriter, r *http.Request) {
	m, err := l.get()
	if err != nil {
		l.fail(w, r, err)
		return
	}
	id := urlParam(r, "id")
	if err := m.Remove(id); err != nil {
		l.fail(w, r, err)
		return
	}
	l.s.eng.Events().Publish(engine.Event{Type: "fp.syncroot", Data: map[string]any{"id": id, "type": "removed"}})
	noContent(w)
}

func (l *srLazy) hReconnect(w http.ResponseWriter, r *http.Request) {
	m, err := l.get()
	if err != nil {
		l.fail(w, r, err)
		return
	}
	v, err := m.Reconnect(r.Context(), urlParam(r, "id"))
	if err != nil {
		l.fail(w, r, err)
		return
	}
	ok(w, v)
}

type pinReq struct {
	Path   string `json:"path"`
	Pinned *bool  `json:"pinned"`
}

func (l *srLazy) hPin(w http.ResponseWriter, r *http.Request) {
	var in pinReq
	if err := decode(r, &in); err != nil {
		l.fail(w, r, err)
		return
	}
	if strings.TrimSpace(in.Path) == "" || in.Pinned == nil {
		l.fail(w, r, apierr.BadRequest("缺少 path 或 pinned"))
		return
	}
	m, err := l.get()
	if err != nil {
		l.fail(w, r, err)
		return
	}
	if err := m.Pin(in.Path, *in.Pinned); err != nil {
		l.fail(w, r, err)
		return
	}
	ok(w, map[string]any{"ok": true})
}

func (l *srLazy) hFree(w http.ResponseWriter, r *http.Request) {
	var in pinReq
	if err := decode(r, &in); err != nil {
		l.fail(w, r, err)
		return
	}
	if strings.TrimSpace(in.Path) == "" {
		l.fail(w, r, apierr.BadRequest("缺少 path"))
		return
	}
	m, err := l.get()
	if err != nil {
		l.fail(w, r, err)
		return
	}
	if err := m.Free(in.Path); err != nil {
		l.fail(w, r, err)
		return
	}
	ok(w, map[string]any{"ok": true})
}
