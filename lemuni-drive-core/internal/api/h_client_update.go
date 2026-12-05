package api

// 桌面客户端整包升级（docs/desktop.md §10，spec §16）：检查、后台下载并验签、启动替换程序。只在本机控制通道上提供（needLocal）。

import (
	"net/http"
	"strconv"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
)

func (s *Server) clientUpdater() (ClientUpdater, error) {
	if cu, ok := s.opt.Updater.(ClientUpdater); ok {
		return cu, nil
	}
	return nil, apierr.New(apierr.CodeNotSupported, "此版本不支持客户端在线升级")
}

func clientUpdateQuery(r *http.Request) ClientUpdateRequest {
	q := r.URL.Query()
	pid, _ := strconv.Atoi(q.Get("pid"))
	return ClientUpdateRequest{Kind: q.Get("kind"), AppImage: q.Get("appimage"), PID: pid}
}

func (s *Server) clientUpdateBody(w http.ResponseWriter, r *http.Request) (ClientUpdateRequest, bool) {
	in := clientUpdateQuery(r)
	if r.ContentLength != 0 {
		var body ClientUpdateRequest
		if err := decode(r, &body); err != nil {
			s.fail(w, r, err)
			return in, false
		}
		if body.Kind != "" {
			in.Kind = body.Kind
		}
		if body.AppImage != "" {
			in.AppImage = body.AppImage
		}
		if body.PID != 0 {
			in.PID = body.PID
		}
	}
	return in, true
}

// GET /client/update?kind=&appimage= ：最近一次检查的结果与下载状态（不联网）。
func (s *Server) hClientUpdate(w http.ResponseWriter, r *http.Request) {
	cu, err := s.clientUpdater()
	if err != nil {
		ok(w, ClientUpdateInfo{Current: version.Version, Action: "restart", Download: ClientUpdateDownload{State: "idle"}, Reason: apierr.From(err).Message})
		return
	}
	ok(w, cu.ClientInfo(r.Context(), clientUpdateQuery(r)))
}

// POST /client/update {kind?, appimage?}：立即联网检查（官网与 GitHub 两边都查）。
func (s *Server) hClientUpdateCheck(w http.ResponseWriter, r *http.Request) {
	cu, err := s.clientUpdater()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in, good := s.clientUpdateBody(w, r)
	if !good {
		return
	}
	info, err := cu.ClientCheck(r.Context(), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, info)
}

// POST /client/update/download {kind?, appimage?}：在后台下载安装包并验签，立即返回（进度看 download 字段与 client.update 事件）。
func (s *Server) hClientUpdateDownload(w http.ResponseWriter, r *http.Request) {
	cu, err := s.clientUpdater()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in, good := s.clientUpdateBody(w, r)
	if !good {
		return
	}
	info, err := cu.ClientDownload(r.Context(), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, info)
}

// DELETE /client/update/download：取消正在进行的下载。
func (s *Server) hClientUpdateCancel(w http.ResponseWriter, r *http.Request) {
	cu, err := s.clientUpdater()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, cu.ClientCancel(r.Context(), clientUpdateQuery(r)))
}

// POST /client/update/apply {kind?, appimage?, pid}：启动替换程序；返回 quit 时界面立即退出，守护进程随后自行退出。
func (s *Server) hClientUpdateApply(w http.ResponseWriter, r *http.Request) {
	cu, err := s.clientUpdater()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in, good := s.clientUpdateBody(w, r)
	if !good {
		return
	}
	res, err := cu.ClientApply(r.Context(), in)
	e := audit.Entry{Action: audit.ActUpdate, OK: err == nil, Detail: map[string]any{"from": version.Version, "to": res.Version, "client": true, "action": res.Action}}
	if err != nil {
		e.Error = apierr.From(err).Message
	}
	s.record(r.Context(), r, e)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, res)
}
