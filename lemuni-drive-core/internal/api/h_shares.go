package api

import (
	"net/http"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/sharelink"
)

// ---------- 分享链接：解析、浏览、转存（spec §8.4） ----------

// shareService 返回分享链接服务：Options.Shares，或传输引擎自带的（transfer.Manager.Shares）。
func (s *Server) shareService(w http.ResponseWriter, r *http.Request) (*sharelink.Service, bool) {
	svc := s.opt.Shares
	if svc == nil {
		if sp, ok := s.opt.Tasks.(interface{ Shares() *sharelink.Service }); ok {
			svc = sp.Shares()
		}
	}
	if svc == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "分享链接功能未启用"))
		return nil, false
	}
	return svc, true
}

// hShareParse 只解析文本，不联网：POST /shares/parse {text} → {links}。
func (s *Server) hShareParse(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, map[string]any{"links": sharelink.Parse(in.Text)})
}

// hShareInspect 打开分享并列出内容：POST /shares/inspect。
func (s *Server) hShareInspect(w http.ResponseWriter, r *http.Request) {
	svc, okS := s.shareService(w, r)
	if !okS {
		return
	}
	var in sharelink.InspectRequest
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := svc.Inspect(r.Context(), principal(r), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, res)
}

// hShareSave 把选中的条目转存到自己的存储：POST /shares/save → {task}（任务类型 share_save）。
func (s *Server) hShareSave(w http.ResponseWriter, r *http.Request) {
	svc, okS := s.shareService(w, r)
	if !okS {
		return
	}
	var in sharelink.SaveRequest
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	task, err := svc.Save(r.Context(), principal(r), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, map[string]engine.Task{"task": task})
}
