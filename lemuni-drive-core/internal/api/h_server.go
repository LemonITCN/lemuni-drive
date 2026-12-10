package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/web"
)

// ---------- Web 端 ----------

func (s *Server) hServer(w http.ResponseWriter, r *http.Request) {
	if s.opt.Server == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "本进程不提供 Web 端"))
		return
	}
	ok(w, s.serverStatus(r))
}

func (s *Server) serverStatus(r *http.Request) ServerStatus {
	st := s.opt.Server.Status(r.Context())
	id := ident(r)
	st.CanToggle = id.local
	st.HasUI = web.HasUI()
	if !id.local {
		st.SetupToken = ""
	}
	if st.TrustedProxies == nil {
		st.TrustedProxies = []string{}
	}
	return st
}

// hServerPatch 修改 Web 端。开关只能经本机控制通道修改（spec §10.1）；监听与反向代理设置管理员也可以改，但需要重新验证身份。
func (s *Server) hServerPatch(w http.ResponseWriter, r *http.Request) {
	if s.opt.Server == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "本进程不提供 Web 端"))
		return
	}
	id := ident(r)
	ctx := r.Context()
	var in ServerPatch
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Enabled != nil && !id.local {
		s.fail(w, r, apierr.Forbidden("Web 端的开关只能在本机打开或关闭（桌面客户端、交互式菜单或 lemuni-drive server on|off）"))
		return
	}
	if err := s.requireReauth(r); err != nil {
		s.fail(w, r, err)
		return
	}
	_, err := s.opt.Server.Update(ctx, in)
	detail := map[string]any{}
	if in.Enabled != nil {
		detail["enabled"] = *in.Enabled
	}
	if in.Listen != nil {
		detail["listen"] = *in.Listen
	}
	if in.AllowPlainHTTP != nil {
		detail["allow_plain_http"] = *in.AllowPlainHTTP
	}
	if in.TrustedProxies != nil {
		detail["trusted_proxies"] = *in.TrustedProxies
	}
	action := audit.ActSettings
	if in.Enabled != nil {
		action = audit.ActServerOff
		if *in.Enabled {
			action = audit.ActServerOn
		}
	}
	if err != nil {
		s.record(ctx, r, audit.Entry{Action: action, OK: false, Error: apierr.From(err).Message, Detail: detail})
		s.fail(w, r, err)
		return
	}
	s.record(ctx, r, audit.Entry{Action: action, OK: true, Detail: detail})
	ok(w, s.serverStatus(r))
}

// ---------- 升级 ----------

func (s *Server) hUpdate(w http.ResponseWriter, r *http.Request) {
	if s.opt.Updater == nil {
		ok(w, UpdateInfo{Current: version.Version})
		return
	}
	ok(w, s.opt.Updater.Info(r.Context()))
}

func (s *Server) hUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if s.opt.Updater == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "此版本不支持在线升级"))
		return
	}
	info, err := s.opt.Updater.Check(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, info)
}

func (s *Server) hUpdateApply(w http.ResponseWriter, r *http.Request) {
	if s.opt.Updater == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "此版本不支持在线升级"))
		return
	}
	if err := s.requireReauth(r); err != nil {
		s.fail(w, r, err)
		return
	}
	info, err := s.opt.Updater.Apply(r.Context())
	e := audit.Entry{Action: audit.ActUpdate, OK: err == nil, Detail: map[string]any{"from": version.Version, "to": info.Latest}}
	if err != nil {
		e.Error = apierr.From(err).Message
	}
	s.record(r.Context(), r, e)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, info)
}

// ---------- 事件流 ----------

// hEvents 是 SSE 事件流（spec §15.3）：event: <类型>，data: <JSON>；每 25 秒一行注释保活。
func (s *Server) hEvents(w http.ResponseWriter, r *http.Request) {
	fl, okF := w.(http.Flusher)
	if !okF {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "连接不支持事件流"))
		return
	}
	ctx := r.Context()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	ch := s.eng.Events().Subscribe(ctx, principal(r))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("retry: 3000\n: ok\n\n"))
	fl.Flush()
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			fl.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			b, err := json.Marshal(ev.Data)
			if err != nil {
				continue
			}
			typ := strings.Map(func(r rune) rune {
				if r == '\n' || r == '\r' {
					return -1
				}
				return r
			}, ev.Type)
			if _, err := w.Write([]byte("event: " + typ + "\ndata: " + string(b) + "\n\n")); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

// ---------- 本机文件桥 ----------

type hostEntry struct {
	Path    string    `json:"path"`
	Name    string    `json:"name"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	Symlink bool      `json:"symlink,omitempty"`
}

// hHostList 列出守护进程所在机器上的目录（spec §15.1 /host/list）：本机所有者与管理员可用；
// 路径先解析符号链接再判断授权（令牌的 host_paths）。
func (s *Server) hHostList(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	if !p.HostAllowed() {
		s.fail(w, r, apierr.Forbidden("没有使用本机文件的权限"))
		return
	}
	raw := r.URL.Query().Get("path")
	if raw == "" {
		raw = s.opt.Home
		if raw == "" {
			raw, _ = os.UserHomeDir()
		}
	}
	if !filepath.IsAbs(raw) {
		s.fail(w, r, apierr.BadRequest("本机路径必须是绝对路径"))
		return
	}
	real, err := tokens.ResolveHostPath(raw)
	if err != nil {
		s.fail(w, r, apierr.New(apierr.CodeInvalidPath, "本机路径不正确"))
		return
	}
	if p.Token != nil && tokens.HostPerm(p.Token, real) == 0 {
		s.fail(w, r, apierr.Forbidden("令牌没有这个本机路径的权限"))
		return
	}
	limit, err := qLimit(r, 500)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	off, err := qInt(r, "cursor", 0)
	if err != nil || off < 0 {
		s.fail(w, r, apierr.BadRequest("cursor 不正确"))
		return
	}
	des, err := os.ReadDir(real)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			err = apierr.NotFound("本机目录")
		case errors.Is(err, os.ErrPermission):
			err = apierr.New(apierr.CodePermission, "守护进程没有读取这个目录的权限")
		default:
			err = apierr.New(apierr.CodeNotDir, "不是可读取的目录")
		}
		s.fail(w, r, err)
		return
	}
	sort.Slice(des, func(i, j int) bool { return des[i].Name() < des[j].Name() })
	var out []hostEntry
	for i := int(off); i < len(des) && len(out) < limit; i++ {
		d := des[i]
		e := hostEntry{Path: filepath.Join(real, d.Name()), Name: d.Name(), IsDir: d.IsDir(), Symlink: d.Type()&os.ModeSymlink != 0}
		if fi, err := d.Info(); err == nil {
			e.ModTime = fi.ModTime()
			if !e.IsDir {
				e.Size = fi.Size()
			}
		}
		out = append(out, e)
	}
	next := ""
	if int(off)+len(out) < len(des) {
		next = strconv.Itoa(int(off) + len(out))
	}
	s.record(r.Context(), r, audit.Entry{Action: audit.ActHostRead, Path: real, OK: true})
	ok(w, map[string]any{"path": real, "items": nonNil(out), "next_cursor": next})
}

func nonNil[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}

// ---------- 远程服务器 ----------

func (s *Server) hRemotes(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListRemotes(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok(w, items(list, ""))
}

func (s *Server) remoteID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := pathID(urlParam(r, "id"))
	if err != nil {
		s.fail(w, r, apierr.NotFound("远程服务器"))
		return 0, false
	}
	return id, true
}

func (s *Server) hRemoteAdd(w http.ResponseWriter, r *http.Request) {
	if s.opt.Remotes == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "此版本还不支持添加远程服务器"))
		return
	}
	ctx := r.Context()
	var in RemoteInput
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rem, err := s.opt.Remotes.Add(ctx, in)
	if err != nil {
		s.record(ctx, r, audit.Entry{Action: audit.ActRemoteAdd, Path: "/" + clip(in.Name, 64), OK: false, Error: apierr.From(err).Message})
		s.fail(w, r, err)
		return
	}
	s.eng.Invalidate()
	s.record(ctx, r, audit.Entry{Action: audit.ActRemoteAdd, Path: "/" + rem.Name, OK: true, Detail: map[string]any{"remote_id": rem.ID, "url": rem.URL, "username": rem.Username}})
	writeJSON(w, http.StatusCreated, rem)
}

func (s *Server) hRemoteLogin(w http.ResponseWriter, r *http.Request) {
	if s.opt.Remotes == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "此版本还不支持远程服务器"))
		return
	}
	id, okID := s.remoteID(w, r)
	if !okID {
		return
	}
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rem, err := s.opt.Remotes.Login(r.Context(), id, in.Password, in.Code)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.eng.InvalidateRemote(id)
	ok(w, rem)
}

func (s *Server) hRemoteDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, okID := s.remoteID(w, r)
	if !okID {
		return
	}
	rem, err := s.st.RemoteByID(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = apierr.NotFound("远程服务器")
		}
		s.fail(w, r, err)
		return
	}
	if s.opt.Remotes != nil {
		err = s.opt.Remotes.Remove(ctx, id)
	} else {
		err = s.st.DeleteRemote(ctx, id)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.eng.InvalidateRemote(id)
	s.record(ctx, r, audit.Entry{Action: audit.ActRemoteRemove, Path: "/" + rem.Name, OK: true, Detail: map[string]any{"remote_id": id}})
	noContent(w)
}

func (s *Server) hRemoteProxy(w http.ResponseWriter, r *http.Request) {
	if s.opt.Remotes == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "此版本还不支持管理远程服务器"))
		return
	}
	id, okID := s.remoteID(w, r)
	if !okID {
		return
	}
	rest := "/" + strings.TrimPrefix(chi.URLParam(r, "*"), "/")
	if strings.Contains(rest, "..") || strings.HasPrefix(rest, "/remotes") {
		// 不允许经代理再访问服务器上的远程服务器（防止层层转发）与路径穿越
		s.fail(w, r, apierr.Forbidden("这个接口不能经远程管理访问"))
		return
	}
	s.opt.Remotes.Proxy(w, r, id, rest)
}

// ---------- 守护进程 ----------

func (s *Server) hDaemonStop(w http.ResponseWriter, r *http.Request) {
	if s.opt.Shutdown == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, ""))
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"stopping": true})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	go s.opt.Shutdown()
}
