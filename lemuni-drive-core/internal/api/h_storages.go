package api

import (
	"net/http"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

func (s *Server) hDrivers(w http.ResponseWriter, r *http.Request) {
	var out []vfs.DriverInfo
	for _, d := range vfs.Drivers() {
		info := d.Info()
		if info.Hidden {
			continue
		}
		out = append(out, info)
	}
	ok(w, items(out, ""))
}

func (s *Server) hStorages(w http.ResponseWriter, r *http.Request) {
	list, err := s.eng.Storages().List(r.Context(), principal(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, items(list, ""))
}

// adminOnlyDriver 判断驱动是否只能由管理员添加（如本机目录），这类存储的增改是敏感操作（spec §12.1）。
func adminOnlyDriver(id string) bool {
	d, ok := vfs.Lookup(id)
	return ok && d.Info().AdminOnly
}

func (s *Server) hStorageAdd(w http.ResponseWriter, r *http.Request) {
	var in engine.StorageInput
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if adminOnlyDriver(in.Driver) {
		if err := s.requireReauth(r); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	info, err := s.eng.Storages().Add(r.Context(), principal(r), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

func (s *Server) storageID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := pathID(urlParam(r, "id"))
	if err != nil {
		s.fail(w, r, apierr.NotFound("存储"))
		return 0, false
	}
	return id, true
}

func (s *Server) hStorageGet(w http.ResponseWriter, r *http.Request) {
	id, okID := s.storageID(w, r)
	if !okID {
		return
	}
	info, err := s.eng.Storages().Get(r.Context(), principal(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, info)
}

func (s *Server) hStorageUpdate(w http.ResponseWriter, r *http.Request) {
	id, okID := s.storageID(w, r)
	if !okID {
		return
	}
	var in engine.StorageInput
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	cur, err := s.eng.Storages().Get(r.Context(), principal(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if adminOnlyDriver(cur.Driver) && len(in.Config) > 0 {
		if err := s.requireReauth(r); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	info, err := s.eng.Storages().Update(r.Context(), principal(r), id, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, info)
}

func (s *Server) hStorageRemove(w http.ResponseWriter, r *http.Request) {
	id, okID := s.storageID(w, r)
	if !okID {
		return
	}
	if err := s.eng.Storages().Remove(r.Context(), principal(r), id); err != nil {
		s.fail(w, r, err)
		return
	}
	noContent(w)
}

func (s *Server) hStorageTest(w http.ResponseWriter, r *http.Request) {
	id, okID := s.storageID(w, r)
	if !okID {
		return
	}
	if err := s.eng.Storages().Test(r.Context(), principal(r), id); err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, map[string]any{"ok": true, "message": "连接正常"})
}

type loginStartResp struct {
	Session string       `json:"session"`
	Step    vfs.AuthStep `json:"step"`
}

func (s *Server) hLoginStart(w http.ResponseWriter, r *http.Request) {
	id, okID := s.storageID(w, r)
	if !okID {
		return
	}
	// 可选 {"config": {...}}：表单里尚未保存的改动（例如换了登录方式），按「已保存配置 + 补丁」开始登录，
	// 登录成功后补丁与结果一起写回（docs/spec.md §6.2）。没有请求体时沿用已保存配置。
	var in struct {
		Config map[string]any `json:"config"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	sess, step, err := s.eng.Storages().StartLogin(clientCtx(r), principal(r), id, "", in.Config)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, loginStartResp{Session: sess, Step: step})
}

func (s *Server) hLoginStartNew(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Driver string         `json:"driver"`
		Config map[string]any `json:"config"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Driver == "" {
		s.fail(w, r, apierr.BadRequest("缺少 driver"))
		return
	}
	sess, step, err := s.eng.Storages().StartLogin(clientCtx(r), principal(r), 0, in.Driver, in.Config)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, loginStartResp{Session: sess, Step: step})
}

func (s *Server) hLoginPoll(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Session string     `json:"session"`
		Inputs  authInputs `json:"inputs"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Session == "" {
		s.fail(w, r, apierr.BadRequest("缺少 session"))
		return
	}
	step, err := s.eng.Storages().PollLogin(clientCtx(r), principal(r), in.Session, in.Inputs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, loginStartResp{Session: in.Session, Step: step})
}
