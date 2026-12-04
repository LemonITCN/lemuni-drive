package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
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

// 挂载：list_mounts、mount、unmount、free_space、pin（spec §9；只有本机所有者与管理员，且令牌需要 manage）。
//
// 挂载配置与 internal/api 一样持久化在 mounts 表（守护进程启动时由 api.RestoreMounts 恢复），
// 挂载 ID 为数据库 ID 的十进制。挂载里的远端访问以创建者账号行事，所以 AI 只能挂载
// 「令牌本来就有相应权限、且在单个存储之内」的目录，不能借挂载扩大自己的访问范围。

const (
	mountTimeout   = 60 * time.Second
	unmountTimeout = 30 * time.Second
)

func mountTools() []*tool {
	pMount := str(d("挂载 ID（list_mounts 的 id）或挂载点路径", "mount ID (id from list_mounts) or mount point path"))
	return []*tool{
		{
			name: "list_mounts", title: "列出挂载", readOnly: true, manage: true,
			zh:     "列出把存储挂载成本机磁盘的挂载：源路径、挂载点、方式（fuse / nfs / winfsp / webdav）、状态、缓存占用、待上传文件数。",
			en:     "List mounts that expose storages as local disks: source, mount point, backend (fuse / nfs / winfsp / webdav), state, cache usage, pending uploads.",
			schema: obj(nil),
			run:    listMounts,
		},
		{
			name: "mount", title: "挂载", write: true, manage: true,
			zh: "把存储里的目录挂载成守护进程所在机器上的本机磁盘 / 目录（Linux FUSE、macOS NFS、Windows WinFsp，或回环 WebDAV）。source 必须在单个存储之内，且令牌对它有写权限（read_only=true 时读权限即可）。" +
				"mount_point 为空目录绝对路径或 Windows 盘符（如 X:），不传用默认位置 ~/LemuniDrive/<名字>。cache_mode：full（默认，读写都缓存）/ writes / off。",
			en: "Mount a storage folder as a local disk / folder on the daemon's machine (Linux FUSE, macOS NFS, Windows WinFsp, or loopback WebDAV). source must be inside one storage and the token needs write on it (read for read_only). " +
				"mount_point is an empty folder's absolute path or a Windows drive letter (X:), default ~/LemuniDrive/<name>. cache_mode: full (default) / writes / off.",
			schema: obj(props{
				"source":      pPath("挂载源（存储或其下目录）"),
				"mount_point": str(d("挂载点（空目录绝对路径或盘符）", "mount point (empty folder absolute path or drive letter)")),
				"name":        strMax(d("显示名（默认取源的最后一段）", "display name (default: last segment of source)"), 64),
				"cache_mode":  enum(d("缓存模式", "cache mode"), "full", "writes", "off"),
				"read_only":   boolean(d("只读挂载", "read-only mount")),
				"backend":     enum(d("挂载方式（默认自动）", "backend (default auto)"), "auto", "fuse", "nfs", "winfsp", "webdav"),
			}, "source"),
			run: mountTool,
		},
		{
			name: "unmount", title: "卸载", write: true, manage: true, destructive: true,
			zh:     "卸载并删除一个挂载（先把还没上传的修改上传完）。force=true 在有程序占用时强制卸载。",
			en:     "Unmount and remove a mount (pending writes are uploaded first). force=true forces it when the mount is busy.",
			schema: obj(props{"mount": pMount, "force": boolean(d("强制卸载", "force"))}, "mount"),
			run:    unmountTool,
		},
		{
			name: "free_space", title: "释放本机空间", write: true, manage: true,
			zh:     "释放挂载缓存里某个文件或目录占用的本机空间（文件仍在云端，下次访问时重新下载；还没上传的修改不会被释放）。path 为统一路径。",
			en:     "Free local disk space used by the mount cache for a file or folder (data stays in the cloud and is re-downloaded on access; unsent changes are kept). path is a unified path.",
			schema: obj(props{"path": pPath("文件或目录")}, "path"),
			run:    freeSpace,
		},
		{
			name: "pin", title: "保留在本机", write: true, manage: true, idempotent: true,
			zh:     "把挂载里的文件或目录固定在本机缓存（后台下载并且不会被自动清理），pinned=false 取消固定。path 为统一路径。",
			en:     "Pin a file or folder of a mount in the local cache (downloaded in the background and never evicted); pinned=false unpins. path is a unified path.",
			schema: obj(props{"path": pPath("文件或目录"), "pinned": boolean(d("固定（默认 true）", "pin (default true)"))}, "path"),
			run:    pinTool,
		},
	}
}

// mounts 检查挂载能力与身份：挂载只给本机所有者与管理员。
func (c *call) mounts() (*mount.Manager, error) {
	if c.cfg.Mounts == nil || c.cfg.Store == nil {
		return nil, notSupported("挂载")
	}
	if !c.owner() {
		return nil, apierr.Forbidden("挂载只有管理员可以管理")
	}
	return c.cfg.Mounts, nil
}

// mountView 是挂载配置 + 运行状态（不含 WebDAV 口令）。
type mountView struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	Source         string     `json:"source"`
	MountPoint     string     `json:"mount_point"`
	CacheMode      string     `json:"cache_mode"`
	ReadOnly       bool       `json:"read_only"`
	State          string     `json:"state"`
	Backend        string     `json:"backend,omitempty"`
	Error          string     `json:"error,omitempty"`
	MountedAt      *time.Time `json:"mounted_at,omitempty"`
	WebDAVURL      string     `json:"webdav_url,omitempty"`
	CacheUsed      int64      `json:"cache_used"`
	PendingUploads int        `json:"pending_uploads"`
	FailedUploads  int        `json:"failed_uploads"`
}

func mountKey(id int64) string { return strconv.FormatInt(id, 10) }

func (c *call) viewMount(m *store.Mount) mountView {
	v := mountView{ID: m.ID, Name: m.Name, Source: m.Source, MountPoint: m.Mountpoint, CacheMode: m.CacheMode, ReadOnly: m.ReadOnly,
		State: m.Status, Error: m.StatusMsg}
	if st, found := c.cfg.Mounts.Get(mountKey(m.ID)); found {
		v.State, v.Backend, v.Error = st.State, st.ActiveBackend, st.Error
		if !st.MountedAt.IsZero() {
			t := st.MountedAt
			v.MountedAt = &t
		}
		if st.WebDAV != nil {
			v.WebDAVURL = st.WebDAV.URL
		}
		if st.MountPoint != "" {
			v.MountPoint = st.MountPoint
		}
		v.CacheUsed, v.PendingUploads, v.FailedUploads = st.Cache.Used, st.Cache.Dirty+st.Cache.Uploading, st.Cache.Failed
	} else if m.Enabled && v.State == mount.StateMounted {
		v.State = "stopped"
	}
	return v
}

// mountVisible：挂载源对当前身份可见（对 AI 隐藏的存储、令牌范围之外的挂载不列出）。
func (c *call) mountVisible(m *store.Mount) bool {
	if m.Source == "/" {
		return tokens.PermAt(c.p.Token.Storages, "/") >= engine.PermRead && len(c.hiddenNames()) == 0
	}
	_, err := c.cfg.Engine.Stat(c.ctx, c.p, m.Source)
	return err == nil
}

func listMounts(c *call, args json.RawMessage) (*result, error) {
	if err := decode(args, &struct{}{}); err != nil {
		return nil, err
	}
	if _, err := c.mounts(); err != nil {
		return nil, err
	}
	list, err := c.cfg.Store.ListMounts(c.ctx)
	if err != nil {
		return nil, err
	}
	var out []mountView
	for _, m := range list {
		if c.mountVisible(m) {
			out = append(out, c.viewMount(m))
		}
	}
	return ok(newPage(out, ""))
}

func isDriveLetter(s string) bool {
	return len(s) == 2 && s[1] == ':' && (s[0]|0x20) >= 'a' && (s[0]|0x20) <= 'z'
}

// mountPrincipal 是挂载里远端访问使用的身份：创建者账号（与 internal/api 的恢复逻辑一致）。
func (c *call) mountPrincipal() *engine.Principal {
	// 挂载以创建者账号访问存储，但始终受创建它的令牌授权约束（令牌被吊销或修改时 api 会停掉这些挂载）。
	sc := *c.p.Token
	if c.p.UserID == 0 {
		return &engine.Principal{LocalOwner: true, IsAdmin: true, Username: c.p.Username, Source: engine.SourceLocal, IP: "local", Token: &sc, TokenID: c.p.TokenID}
	}
	return &engine.Principal{UserID: c.p.UserID, Username: c.p.Username, IsAdmin: true, Source: engine.SourceLocal, IP: "local", Token: &sc, TokenID: c.p.TokenID}
}

func mountTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Source     string `json:"source"`
		MountPoint string `json:"mount_point"`
		Name       string `json:"name"`
		CacheMode  string `json:"cache_mode"`
		ReadOnly   bool   `json:"read_only"`
		Backend    string `json:"backend"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	mgr, err := c.mounts()
	if err != nil {
		return nil, err
	}
	src, err := vfs.CleanPath(in.Source)
	if err != nil {
		return nil, err
	}
	if src == "/" {
		return nil, apierr.New(apierr.CodePermission, "AI 不能挂载整个根目录，请指定一个存储或其下的目录")
	}
	ent, err := c.cfg.Engine.Stat(c.ctx, c.p, src)
	if err != nil {
		return nil, err
	}
	if !ent.IsDir {
		return nil, apierr.New(apierr.CodeNotDir, "挂载源必须是目录")
	}
	if ent.Kind == "remote" {
		return nil, apierr.New(apierr.CodePermission, "请挂载远程服务器上的某个存储，而不是整个服务器")
	}
	need := engine.PermWrite
	if in.ReadOnly {
		need = engine.PermRead
	}
	// 挂载以创建者账号访问存储：令牌本身必须对整个挂载源有相应权限
	if tokens.PermAt(c.p.Token.Storages, src) < need {
		return nil, apierr.New(apierr.CodePermission, "令牌对挂载源没有足够的权限（读写挂载需要 write，只读挂载需要 read）")
	}
	mp := strings.TrimSpace(in.MountPoint)
	if mp != "" && !filepath.IsAbs(mp) && !isDriveLetter(mp) {
		return nil, apierr.BadRequest("挂载点必须是绝对路径（Windows 也可以是盘符，如 X:）")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = vfs.Base(src)
	}
	kind := "disk"
	// 记下创建它的令牌与当时生效的授权：守护进程重启恢复挂载时据此重新核对（spec §13.3）。
	opts := map[string]any{"token_id": c.p.TokenID, "scope": *c.p.Token}
	switch in.Backend {
	case "", "auto":
	case mount.BackendWebDAV:
		kind = "webdav"
	default:
		opts["backend"] = in.Backend
	}
	cm := in.CacheMode
	if cm == "" {
		cm = "full"
	}
	rec := &store.Mount{Name: name, Kind: kind, Source: src, Mountpoint: mp, CacheMode: cm, ReadOnly: in.ReadOnly, Enabled: true,
		Options: opts, Status: mount.StateMounting, CreatedBy: c.p.UserID}
	cfg := mount.Config{Name: name, Source: src, MountPoint: mp, CacheMode: cm, ReadOnly: in.ReadOnly}
	if kind == "webdav" {
		cfg.Backend = mount.BackendWebDAV
	} else if b, _ := opts["backend"].(string); b != "" {
		cfg.Backend = b
	}
	cfg.ID = "probe"
	if _, err := mount.ValidateConfig(cfg); err != nil {
		return nil, apierr.BadRequest("%s", err.Error())
	}
	if err := c.cfg.Store.CreateMount(c.ctx, rec); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			err = apierr.New(apierr.CodeExists, "这个挂载点已经被另一个挂载使用")
		}
		return nil, err
	}
	cfg.ID = mountKey(rec.ID)
	cfg, err = mount.ValidateConfig(cfg)
	if err == nil {
		mctx, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), mountTimeout)
		var st mount.Status
		st, err = mgr.Mount(mctx, c.mountPrincipal(), cfg)
		cancel()
		if err == nil && st.MountPoint != "" && rec.Mountpoint == "" {
			rec.Mountpoint = st.MountPoint
		}
	}
	if err != nil {
		_ = c.cfg.Store.DeleteMount(context.WithoutCancel(c.ctx), rec.ID)
		c.cfg.Engine.Audit(c.ctx, c.p, audit.ActMount, src, mp, 0, err, nil)
		if e := apierr.From(err); e.Code == apierr.CodeInternal {
			err = apierr.New(apierr.CodeUnavailable, "挂载失败："+err.Error())
		}
		return nil, err
	}
	rec.Status, rec.StatusMsg = mount.StateMounted, ""
	_ = c.cfg.Store.UpdateMount(context.WithoutCancel(c.ctx), rec)
	c.cfg.Engine.Audit(c.ctx, c.p, audit.ActMount, src, rec.Mountpoint, 0, nil, map[string]any{"mount_id": rec.ID})
	return ok(map[string]any{"mount": c.viewMount(rec)})
}

// findMount 按 ID 或挂载点找挂载。
func (c *call) findMount(ref string) (*store.Mount, error) {
	ref = strings.TrimSpace(ref)
	list, err := c.cfg.Store.ListMounts(c.ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range list {
		if !c.mountVisible(m) {
			continue
		}
		if mountKey(m.ID) == ref || (m.Mountpoint != "" && filepath.Clean(m.Mountpoint) == filepath.Clean(ref)) {
			return m, nil
		}
		if st, found := c.cfg.Mounts.Get(mountKey(m.ID)); found && st.MountPoint != "" && filepath.Clean(st.MountPoint) == filepath.Clean(ref) {
			return m, nil
		}
	}
	return nil, apierr.NotFound("挂载")
}

func unmountTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Mount string `json:"mount"`
		Force bool   `json:"force"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	mgr, err := c.mounts()
	if err != nil {
		return nil, err
	}
	m, err := c.findMount(in.Mount)
	if err != nil {
		return nil, err
	}
	if _, running := mgr.Get(mountKey(m.ID)); running {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), unmountTimeout)
		err := mgr.Unmount(uctx, mountKey(m.ID), in.Force)
		cancel()
		if err != nil {
			c.cfg.Engine.Audit(c.ctx, c.p, audit.ActUnmount, m.Source, m.Mountpoint, 0, err, nil)
			return nil, apierr.New(apierr.CodeConflict, "卸载失败："+err.Error()+"（确认没有程序在使用挂载点后重试，或加 force=true）")
		}
	}
	if err := c.cfg.Store.DeleteMount(c.ctx, m.ID); err != nil {
		return nil, err
	}
	c.cfg.Engine.Audit(c.ctx, c.p, audit.ActUnmount, m.Source, m.Mountpoint, 0, nil, map[string]any{"mount_id": m.ID})
	return ok(map[string]any{"unmounted": m.ID, "source": m.Source})
}

func freeSpace(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	mgr, err := c.mounts()
	if err != nil {
		return nil, err
	}
	p, err := vfs.CleanPath(in.Path)
	if err != nil {
		return nil, err
	}
	if _, err := c.cfg.Engine.Stat(c.ctx, c.p, p); err != nil && p != "/" {
		return nil, err
	}
	res, err := mgr.FreePath(p)
	if err != nil {
		c.cfg.Engine.Audit(c.ctx, c.p, audit.ActMountFree, p, "", 0, err, nil)
		return nil, apierr.New(apierr.CodeConflict, err.Error())
	}
	c.cfg.Engine.Audit(c.ctx, c.p, audit.ActMountFree, p, "", res.Freed, nil, nil)
	return ok(map[string]any{"path": p, "result": res})
}

func pinTool(c *call, args json.RawMessage) (*result, error) {
	var in struct {
		Path   string `json:"path"`
		Pinned *bool  `json:"pinned"`
	}
	if err := decode(args, &in); err != nil {
		return nil, err
	}
	mgr, err := c.mounts()
	if err != nil {
		return nil, err
	}
	p, err := vfs.CleanPath(in.Path)
	if err != nil {
		return nil, err
	}
	if _, err := c.cfg.Engine.Stat(c.ctx, c.p, p); err != nil {
		return nil, err
	}
	pin := in.Pinned == nil || *in.Pinned
	if err := mgr.PinPath(p, pin); err != nil {
		c.cfg.Engine.Audit(c.ctx, c.p, "mount.pin", p, "", 0, err, map[string]any{"pinned": pin})
		return nil, apierr.New(apierr.CodeConflict, err.Error())
	}
	c.cfg.Engine.Audit(c.ctx, c.p, "mount.pin", p, "", 0, nil, map[string]any{"pinned": pin})
	return ok(map[string]any{"path": p, "pinned": pin})
}
