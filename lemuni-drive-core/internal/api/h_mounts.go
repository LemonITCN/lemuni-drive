package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/mount"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/tokens"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 挂载（spec §9，管理员）：配置持久化在 mounts 表，运行状态在 mount.Manager。
// 挂载 ID 用数据库 ID 的十进制作为 mount.Config.ID（决定缓存目录 <缓存目录>/<ID>）。

const (
	mountTimeout   = 60 * time.Second
	unmountTimeout = 30 * time.Second
)

// mountView 是挂载配置 + 运行状态。
type mountView struct {
	*store.Mount
	State          string            `json:"state"`
	Backend        string            `json:"backend,omitempty"`
	Error          string            `json:"error,omitempty"`
	MountedAt      *time.Time        `json:"mounted_at,omitempty"`
	WebDAV         *mount.WebDAVInfo `json:"webdav,omitempty"`
	CacheUsed      int64             `json:"cache_used"`
	PendingUploads int               `json:"pending_uploads"`
	FailedUploads  int               `json:"failed_uploads"`
}

func mountKey(id int64) string { return strconv.FormatInt(id, 10) }

func (s *Server) viewMount(m *store.Mount) mountView {
	v := mountView{Mount: m, State: m.Status, Error: m.StatusMsg}
	if s.opt.Mounts == nil {
		return v
	}
	if st, found := s.opt.Mounts.Get(mountKey(m.ID)); found {
		v.State, v.Backend, v.Error, v.WebDAV = st.State, st.ActiveBackend, st.Error, st.WebDAV
		if !st.MountedAt.IsZero() {
			t := st.MountedAt
			v.MountedAt = &t
		}
		v.CacheUsed, v.PendingUploads, v.FailedUploads = st.Cache.Used, st.Cache.Dirty+st.Cache.Uploading, st.Cache.Failed
		if st.MountPoint != "" {
			m.Mountpoint = st.MountPoint
		}
	} else if m.Enabled && v.State == mount.StateMounted {
		v.State = "stopped"
	}
	return v
}

func (s *Server) mounts(w http.ResponseWriter, r *http.Request) (*mount.Manager, bool) {
	if s.opt.Mounts == nil {
		s.fail(w, r, apierr.New(apierr.CodeNotSupported, "本机不支持挂载"))
		return nil, false
	}
	return s.opt.Mounts, true
}

func (s *Server) hMounts(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListMounts(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]mountView, 0, len(list))
	for _, m := range list {
		out = append(out, s.viewMount(m))
	}
	ok(w, items(out, ""))
}

func (s *Server) hMountBackends(w http.ResponseWriter, r *http.Request) {
	ok(w, items(mount.Backends(), ""))
}

func (s *Server) mountRecord(w http.ResponseWriter, r *http.Request) (*store.Mount, bool) {
	id, err := pathID(urlParam(r, "id"))
	if err != nil {
		s.fail(w, r, apierr.NotFound("挂载"))
		return nil, false
	}
	m, err := s.st.MountByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = apierr.NotFound("挂载")
		}
		s.fail(w, r, err)
		return nil, false
	}
	return m, true
}

func (s *Server) hMountGet(w http.ResponseWriter, r *http.Request) {
	m, found := s.mountRecord(w, r)
	if !found {
		return
	}
	ok(w, s.viewMount(m))
}

type mountReq struct {
	Name       string `json:"name"`
	Source     string `json:"source"`
	Mountpoint string `json:"mountpoint"`
	MountPoint string `json:"mount_point"`
	CacheMode  string `json:"cache_mode"`
	ReadOnly   bool   `json:"read_only"`
	Backend    string `json:"backend"`
	WebDAVAddr string `json:"webdav_addr"`
}

// mountConfig 把数据库记录转成挂载配置。
func mountConfig(m *store.Mount) (mount.Config, error) {
	cfg := mount.Config{ID: mountKey(m.ID), Name: m.Name, Source: m.Source, MountPoint: m.Mountpoint, CacheMode: m.CacheMode, ReadOnly: m.ReadOnly}
	switch m.Kind {
	case "", "disk":
		if b, _ := m.Options["backend"].(string); b != "" {
			cfg.Backend = b
		}
	case "webdav":
		cfg.Backend = mount.BackendWebDAV
	default:
		return cfg, apierr.New(apierr.CodeNotSupported, "这种挂载方式需要在桌面客户端里设置（系统级占位）")
	}
	if a, _ := m.Options["webdav_addr"].(string); a != "" {
		cfg.WebDAVAddr = a
	}
	return mount.ValidateConfig(cfg)
}

// mountPrincipal 是挂载里全部远端访问使用的身份：创建者（本机所有者或管理员）。
// 创建者已停用或不再是管理员时拒绝。
// 由 MCP 令牌创建的挂载（Options 里有 token_id）还要求令牌仍然有效，并受「令牌当前授权 ∩ 创建时授权」约束。
func (s *Server) mountPrincipal(ctx context.Context, m *store.Mount) (*engine.Principal, error) {
	var p *engine.Principal
	if m.CreatedBy == 0 {
		p = localPrincipal()
	} else {
		u, err := s.st.UserByID(ctx, m.CreatedBy)
		if err != nil || u.Disabled || !u.IsAdmin {
			return nil, apierr.Forbidden("创建这个挂载的账号已停用或不再是管理员")
		}
		p = &engine.Principal{UserID: u.ID, Username: u.Username, IsAdmin: true, Source: engine.SourceLocal, IP: "local"}
	}
	tid := mountTokenID(m)
	if tid == 0 {
		return p, nil
	}
	t, err := s.tok.Grant(ctx, tid, "")
	if err != nil {
		return nil, apierr.Forbidden("创建这个挂载的令牌已失效")
	}
	sc := t.Scope
	if raw, ok := m.Options["scope"]; ok {
		var saved engine.TokenScope
		b, _ := json.Marshal(raw)
		if json.Unmarshal(b, &saved) != nil {
			return nil, apierr.Forbidden("挂载记录里的令牌授权无法解析")
		}
		sc = tokens.IntersectScope(sc, saved)
	}
	p.Token, p.TokenID = &sc, tid
	return p, nil
}

// mountTokenID 返回创建挂载的 MCP 令牌 ID（不是令牌创建的返回 0）。
func mountTokenID(m *store.Mount) int64 {
	switch v := m.Options["token_id"].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	}
	return 0
}

// stopTokenMounts 停掉由给定令牌创建的全部挂载（令牌被吊销或授权被修改时调用），并标记为需要重新启用。
func (s *Server) stopTokenMounts(ctx context.Context, tid int64) {
	if s.opt.Mounts == nil || tid == 0 {
		return
	}
	list, err := s.st.ListMounts(ctx)
	if err != nil {
		s.log.Warn("查找令牌创建的挂载失败", "token", tid, "err", errString(err))
		return
	}
	for _, m := range list {
		if mountTokenID(m) != tid {
			continue
		}
		if _, running := s.opt.Mounts.Get(mountKey(m.ID)); running {
			if err := s.opt.Mounts.Unmount(ctx, mountKey(m.ID), true); err != nil {
				s.log.Warn("停止令牌创建的挂载失败", "mount", m.ID, "err", errString(err))
			}
		}
		m.Enabled = false
		_ = s.st.UpdateMount(ctx, m)
		_ = s.st.SetMountStatus(ctx, m.ID, mount.StateError, "创建它的令牌已被吊销或修改，请确认后重新启用")
	}
}

func (s *Server) hMountCreate(w http.ResponseWriter, r *http.Request) {
	mgr, okM := s.mounts(w, r)
	if !okM {
		return
	}
	ctx := r.Context()
	var in mountReq
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	mp := in.Mountpoint
	if mp == "" {
		mp = in.MountPoint
	}
	if mp != "" && !filepath.IsAbs(mp) && !isDriveLetter(mp) {
		s.fail(w, r, apierr.BadRequest("挂载点必须是绝对路径（Windows 也可以是盘符，如 X:）"))
		return
	}
	src, err := vfs.CleanPath(in.Source)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = vfs.Base(src)
		if name == "" {
			name = "LemuniDrive"
		}
	}
	kind := "disk"
	opts := map[string]any{}
	if in.Backend == mount.BackendWebDAV {
		kind = "webdav"
	} else if in.Backend != "" {
		opts["backend"] = in.Backend
	}
	if in.WebDAVAddr != "" {
		opts["webdav_addr"] = in.WebDAVAddr
	}
	// 先确认创建者能读挂载源
	p := principal(r)
	if _, err := s.eng.Stat(ctx, p, src); err != nil && src != "/" {
		s.fail(w, r, err)
		return
	}
	rec := &store.Mount{Name: name, Kind: kind, Source: src, Mountpoint: mp, CacheMode: in.CacheMode, ReadOnly: in.ReadOnly, Enabled: true,
		Options: opts, Status: mount.StateMounting, CreatedBy: ownerID(ident(r))}
	if rec.CacheMode == "" {
		rec.CacheMode = "full"
	}
	if err := s.st.CreateMount(ctx, rec); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			err = apierr.New(apierr.CodeExists, "这个挂载点已经被另一个挂载使用")
		}
		s.fail(w, r, err)
		return
	}
	cfg, err := mountConfig(rec)
	if err == nil {
		var owner *engine.Principal
		if owner, err = s.mountPrincipal(ctx, rec); err == nil {
			mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mountTimeout)
			var st mount.Status
			st, err = mgr.Mount(mctx, owner, cfg)
			cancel()
			if err == nil && st.MountPoint != "" && rec.Mountpoint == "" {
				rec.Mountpoint = st.MountPoint
			}
		}
	}
	if err != nil {
		_ = s.st.DeleteMount(context.WithoutCancel(ctx), rec.ID)
		s.record(ctx, r, audit.Entry{Action: audit.ActMount, Path: src, OK: false, Error: apierr.From(err).Message})
		if e := apierr.From(err); e.Code == apierr.CodeInternal {
			// 挂载失败的原因（缺少 FUSE、挂载点不空等）对管理员有用，不含凭据
			err = apierr.New(apierr.CodeUnavailable, "挂载失败："+err.Error())
		}
		s.fail(w, r, err)
		return
	}
	rec.Status, rec.StatusMsg = mount.StateMounted, ""
	_ = s.st.UpdateMount(context.WithoutCancel(ctx), rec)
	s.record(ctx, r, audit.Entry{Action: audit.ActMount, Path: src, Path2: rec.Mountpoint, OK: true, Detail: map[string]any{"mount_id": rec.ID}})
	writeJSON(w, http.StatusCreated, s.viewMount(rec))
}

func isDriveLetter(s string) bool {
	return len(s) == 2 && s[1] == ':' && (s[0]|0x20) >= 'a' && (s[0]|0x20) <= 'z'
}

func (s *Server) hMountDelete(w http.ResponseWriter, r *http.Request) {
	m, found := s.mountRecord(w, r)
	if !found {
		return
	}
	ctx := r.Context()
	if s.opt.Mounts != nil {
		if _, running := s.opt.Mounts.Get(mountKey(m.ID)); running {
			uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unmountTimeout)
			err := s.opt.Mounts.Unmount(uctx, mountKey(m.ID), qBool(r, "force"))
			cancel()
			if err != nil {
				s.record(ctx, r, audit.Entry{Action: audit.ActUnmount, Path: m.Source, OK: false, Error: err.Error()})
				s.fail(w, r, apierr.New(apierr.CodeConflict, "卸载失败："+err.Error()+"（确认没有程序在使用挂载点后重试，或加 force=1）"))
				return
			}
		}
	}
	if err := s.st.DeleteMount(ctx, m.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.record(ctx, r, audit.Entry{Action: audit.ActUnmount, Path: m.Source, Path2: m.Mountpoint, OK: true, Detail: map[string]any{"mount_id": m.ID}})
	noContent(w)
}

// relInMount 把请求里的路径换成相对挂载根的路径：可以给相对路径，也可以给挂载源下的统一路径。
func relInMount(m *store.Mount, p string) (string, error) {
	if p == "" || p == "/" {
		return "/", nil
	}
	c, err := vfs.CleanPath(p)
	if err != nil {
		return "", err
	}
	if m.Source != "/" && vfs.IsUnder(c, m.Source) {
		rel := strings.TrimPrefix(c, m.Source)
		if rel == "" {
			rel = "/"
		}
		return rel, nil
	}
	return c, nil
}

func (s *Server) hMountFree(w http.ResponseWriter, r *http.Request) {
	mgr, okM := s.mounts(w, r)
	if !okM {
		return
	}
	m, found := s.mountRecord(w, r)
	if !found {
		return
	}
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rel, err := relInMount(m, in.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := mgr.Free(mountKey(m.ID), rel)
	if err != nil {
		s.fail(w, r, apierr.New(apierr.CodeConflict, err.Error()))
		return
	}
	s.record(r.Context(), r, audit.Entry{Action: audit.ActMountFree, Path: m.Source, Path2: rel, Size: res.Freed, OK: true})
	ok(w, res)
}

func (s *Server) hMountPin(w http.ResponseWriter, r *http.Request) {
	mgr, okM := s.mounts(w, r)
	if !okM {
		return
	}
	m, found := s.mountRecord(w, r)
	if !found {
		return
	}
	var in struct {
		Path   string `json:"path"`
		Pinned *bool  `json:"pinned"`
	}
	if err := decode(r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rel, err := relInMount(m, in.Path)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pin := in.Pinned == nil || *in.Pinned
	if err := mgr.Pin(mountKey(m.ID), rel, pin); err != nil {
		s.fail(w, r, apierr.New(apierr.CodeConflict, err.Error()))
		return
	}
	ok(w, map[string]any{"path": rel, "pinned": pin})
}

func (s *Server) hMountRetry(w http.ResponseWriter, r *http.Request) {
	mgr, okM := s.mounts(w, r)
	if !okM {
		return
	}
	m, found := s.mountRecord(w, r)
	if !found {
		return
	}
	if err := mgr.RetryUploads(mountKey(m.ID)); err != nil {
		s.fail(w, r, apierr.New(apierr.CodeConflict, err.Error()))
		return
	}
	noContent(w)
}

// RestoreMounts 守护进程启动时恢复全部启用的挂载（spec §9.1）。失败的挂载记录错误状态，不影响其他挂载。
func (s *Server) RestoreMounts(ctx context.Context) {
	if s.opt.Mounts == nil {
		return
	}
	list, err := s.st.ListMounts(ctx)
	if err != nil {
		s.log.Warn("读取挂载配置失败", "err", errString(err))
		return
	}
	for _, m := range list {
		if !m.Enabled {
			continue
		}
		if _, running := s.opt.Mounts.Get(mountKey(m.ID)); running {
			continue
		}
		cfg, err := mountConfig(m)
		var p *engine.Principal
		if err == nil {
			p, err = s.mountPrincipal(ctx, m)
		}
		if err == nil {
			mctx, cancel := context.WithTimeout(ctx, mountTimeout)
			_, err = s.opt.Mounts.Mount(mctx, p, cfg)
			cancel()
		}
		if err != nil {
			s.log.Warn("恢复挂载失败", "mount", m.ID, "source", m.Source, "err", errString(err))
			_ = s.st.SetMountStatus(ctx, m.ID, mount.StateError, clip(err.Error(), 500))
			continue
		}
		_ = s.st.SetMountStatus(ctx, m.ID, mount.StateMounted, "")
		s.log.Info("已恢复挂载", "mount", m.ID, "source", m.Source)
	}
}
