package engine

import (
	"context"
	"io"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// Target 是给 internal/transfer 与 internal/jobs 用的「已校验位置」：统一路径解析到某个存储实例里的路径，
// 并且在创建时已经确认身份至少有 Perm 权限。Child 返回的子路径继承同样的权限
// （授权是「路径及其下全部」，子路径的权限不会低于父路径），内部目录（回收站）一律拒绝。
//
// 上层（api、mcpserver）不要用它，统一走 FS 接口。
type Target struct {
	e    *Engine
	a    *access
	l    *loc
	Perm Perm
}

// Locate 解析统一路径并要求至少有 need 权限（need >= write 时还要求存储可写）。
func (e *Engine) Locate(ctx context.Context, p *Principal, path string, need Perm) (*Target, error) {
	a, err := e.access(ctx, p)
	if err != nil {
		return nil, err
	}
	l, err := e.locate(ctx, a, path, need)
	if err != nil {
		return nil, err
	}
	return &Target{e: e, a: a, l: l, Perm: a.perm(l.inst, l.uni(l.inner))}, nil
}

// Path 返回统一路径。
func (t *Target) Path() string { return t.l.uni(t.l.inner) }

// Inner 返回存储内路径。
func (t *Target) Inner() string { return t.l.inner }

// StorageName 返回所属存储名（远程为「服务器名/存储名」）。
func (t *Target) StorageName() string { return t.l.name }

// StorageKey 是存储实例的稳定标识（用于按存储限制并发）。
func (t *Target) StorageKey() string {
	rec := t.l.inst.record()
	if t.l.inst.isRemote() {
		return "r" + strconv.FormatInt(rec.RemoteID, 10) + "/" + strings.ToLower(rec.Name)
	}
	return "s" + strconv.FormatInt(rec.ID, 10)
}

// Concurrency 返回存储级传输并发设置（0 表示用默认值）。
func (t *Target) Concurrency() int {
	rec := t.l.inst.record()
	if rec != nil && rec.Options != nil {
		if v, ok := rec.Options[StorageOptConcurrency].(float64); ok && v >= 1 && v <= 64 {
			return int(v)
		}
	}
	return 0
}

// SameStorage 判断两个位置是否在同一个存储实例上。
func (t *Target) SameStorage(o *Target) bool { return t.l.inst == o.l.inst }

// Features 返回驱动特性。
func (t *Target) Features() vfs.Features { return t.l.inst.features() }

// Storage 返回驱动实例（懒连接）。调用方拿到错误后应 Note 一下，以便更新存储状态。
func (t *Target) Storage(ctx context.Context) (vfs.Storage, error) { return t.l.storage(ctx) }

// Note 按操作结果更新存储状态（凭据失效 → 需要重新登录；成功 → 恢复）。返回 err 本身。
func (t *Target) Note(err error) error {
	t.l.inst.noteErr(err)
	return err
}

// Child 返回相对路径 rel（"a/b" 或 "/a/b"）对应的子位置。
func (t *Target) Child(rel string) (*Target, error) {
	rel = strings.Trim(rel, "/")
	if rel == "" {
		return t, nil
	}
	inner, err := vfs.CleanPath(vfs.Join(t.l.inner, rel))
	if err != nil {
		return nil, err
	}
	if !vfs.IsUnder(inner, t.l.inner) || vfs.IsInternal(inner) {
		return nil, vfs.Errorf("resolve", t.l.uni(inner), vfs.ErrInvalidPath, "路径不正确")
	}
	return &Target{e: t.e, a: t.a, l: t.l.at(inner), Perm: t.Perm}, nil
}

// Sibling 返回同目录下另一个名字的位置（冲突改名用）。
func (t *Target) Sibling(name string) (*Target, error) {
	if err := t.l.checkName(name); err != nil {
		return nil, err
	}
	inner := vfs.Join(vfs.Dir(t.l.inner), name)
	return &Target{e: t.e, a: t.a, l: t.l.at(inner), Perm: t.Perm}, nil
}

// Rel 返回 o 相对 t 的路径（o 必须在 t 之下）；o 等于 t 时返回 ""。
func (t *Target) Rel(o *Target) string {
	if o.l.inner == t.l.inner {
		return ""
	}
	if t.l.inner == "/" {
		return strings.TrimPrefix(o.l.inner, "/")
	}
	return strings.TrimPrefix(o.l.inner, t.l.inner+"/")
}

// Entry 把驱动条目换成统一命名空间条目。
func (t *Target) Entry(ve vfs.Entry) Entry { return t.l.toEntry(ve) }

// Stat 查询条目（存储根返回目录条目）。
func (t *Target) Stat(ctx context.Context) (vfs.Entry, error) {
	st, err := t.Storage(ctx)
	if err != nil {
		return vfs.Entry{}, err
	}
	ve, err := st.Stat(ctx, t.l.inner)
	return ve, t.Note(err)
}

// ListAll 列出目录全部直接子项（跟随分页，过滤内部目录）。max > 0 时最多取这么多。
func (t *Target) ListAll(ctx context.Context, max int) ([]vfs.Entry, error) {
	st, err := t.Storage(ctx)
	if err != nil {
		return nil, err
	}
	return listAll(ctx, t.l.inst, st, t.l.inner, max)
}

// Open 读取文件（区间）。
func (t *Target) Open(ctx context.Context, opt vfs.ReadOptions) (io.ReadCloser, error) {
	st, err := t.Storage(ctx)
	if err != nil {
		return nil, err
	}
	rc, err := st.Open(ctx, t.l.inner, opt)
	return rc, t.Note(err)
}

// Put 写入文件（带暂存、哈希、空文件、单文件上限等兜底）。需要 write 权限。
func (t *Target) Put(ctx context.Context, r io.Reader, opt vfs.PutOptions) (vfs.Entry, error) {
	if err := t.need(PermWrite); err != nil {
		return vfs.Entry{}, err
	}
	if err := t.l.checkWritePath(); err != nil {
		return vfs.Entry{}, err
	}
	st, err := t.Storage(ctx)
	if err != nil {
		return vfs.Entry{}, err
	}
	ve, err := t.e.putFile(ctx, t.l.inst, st, t.l.inner, r, opt)
	if err == nil {
		t.e.publishChanged(t.l, t.l.inner)
	}
	return ve, err
}

// PrepareWrite 检查写权限与路径，并确保父目录存在（分片上传等不经 Put 的写入前调用）。
func (t *Target) PrepareWrite(ctx context.Context) error {
	if err := t.need(PermWrite); err != nil {
		return err
	}
	if err := t.l.checkWritePath(); err != nil {
		return err
	}
	st, err := t.Storage(ctx)
	if err != nil {
		return err
	}
	return t.e.ensureParent(ctx, t.l, st)
}

// Name 返回最后一段名字（存储根返回存储名）。
func (t *Target) Name() string {
	if t.l.inner == "/" {
		return t.l.name
	}
	return vfs.Base(t.l.inner)
}

// Mkdir 创建目录（含父目录）。需要 write 权限。存储根视为已存在。
func (t *Target) Mkdir(ctx context.Context) error {
	if err := t.need(PermWrite); err != nil {
		return err
	}
	if t.l.inner == "/" {
		return nil
	}
	if err := t.l.checkWritePath(); err != nil {
		return err
	}
	st, err := t.Storage(ctx)
	if err != nil {
		return err
	}
	return t.Note(st.Mkdir(ctx, t.l.inner))
}

// ServerCopy 尝试服务端复制到同一存储的 dst；驱动不支持时返回 ErrNotSupported。
func (t *Target) ServerCopy(ctx context.Context, dst *Target, overwrite bool) (vfs.Entry, error) {
	if !t.SameStorage(dst) {
		return vfs.Entry{}, vfs.ErrNotSupported
	}
	if err := dst.need(PermWrite); err != nil {
		return vfs.Entry{}, err
	}
	st, err := t.Storage(ctx)
	if err != nil {
		return vfs.Entry{}, err
	}
	c, ok := st.(vfs.Copier)
	if !ok {
		return vfs.Entry{}, vfs.ErrNotSupported
	}
	if parent := vfs.Dir(dst.l.inner); parent != "/" {
		if err := t.Note(st.Mkdir(ctx, parent)); err != nil {
			return vfs.Entry{}, err
		}
	}
	ve, err := c.Copy(ctx, t.l.inner, dst.l.inner, overwrite)
	if err == nil {
		t.e.publishChanged(dst.l, dst.l.inner)
	}
	return ve, t.Note(err)
}

// ServerMove 尝试服务端移动到同一存储的 dst；驱动不支持时返回 ErrNotSupported。
func (t *Target) ServerMove(ctx context.Context, dst *Target, overwrite bool) (vfs.Entry, error) {
	if !t.SameStorage(dst) {
		return vfs.Entry{}, vfs.ErrNotSupported
	}
	if err := t.need(PermWrite); err != nil {
		return vfs.Entry{}, err
	}
	if err := dst.need(PermWrite); err != nil {
		return vfs.Entry{}, err
	}
	st, err := t.Storage(ctx)
	if err != nil {
		return vfs.Entry{}, err
	}
	m, ok := st.(vfs.Mover)
	if !ok {
		return vfs.Entry{}, vfs.ErrNotSupported
	}
	if parent := vfs.Dir(dst.l.inner); parent != "/" {
		if err := t.Note(st.Mkdir(ctx, parent)); err != nil {
			return vfs.Entry{}, err
		}
	}
	ve, err := m.Move(ctx, t.l.inner, dst.l.inner, overwrite)
	if err == nil {
		t.e.publishChanged(t.l, t.l.inner)
		t.e.publishChanged(dst.l, dst.l.inner)
	}
	return ve, t.Note(err)
}

// Remove 永久删除（移动任务删除已复制完的源文件时用）。需要 write 权限（数据已在目标处，属于移动的一部分）。
func (t *Target) Remove(ctx context.Context) error {
	if err := t.need(PermWrite); err != nil {
		return err
	}
	if t.l.inner == "/" {
		return vfs.Errorf("delete", t.Path(), vfs.ErrInvalidPath, "不能删除存储根目录")
	}
	st, err := t.Storage(ctx)
	if err != nil {
		return err
	}
	err = st.Remove(ctx, t.l.inner)
	if err == nil {
		t.e.publishChanged(t.l, t.l.inner)
	}
	return t.Note(err)
}

// Delete 按回收站规则删除（sync 镜像删除多余文件时用）。需要 delete 权限；permanent 需要 purge。
func (t *Target) Delete(ctx context.Context, p *Principal, permanent bool) error {
	if err := t.a.check(t.l, PermDelete); err != nil {
		return err
	}
	purged, size, err := t.e.delete(ctx, t.a, t.l, permanent)
	act := "fs.delete"
	if purged {
		act = "fs.purge"
	}
	t.e.audit(ctx, p, auditRec{action: act, path: t.Path(), size: size}, err)
	return err
}

// Hash 计算哈希（Hasher → 条目自带 → 读全文）。
func (t *Target) Hash(ctx context.Context, algo string) (string, error) {
	st, err := t.Storage(ctx)
	if err != nil {
		return "", err
	}
	return t.e.hashOf(ctx, t.l, st, algo)
}

func (t *Target) need(p Perm) error {
	if t.Perm < p {
		return vfs.Errorf("perm", t.Path(), vfs.ErrPermission, "没有%s权限", permText(p))
	}
	if p >= PermWrite {
		return t.l.writable()
	}
	return nil
}

// hostBridgeDisabled 为 true 时本进程内的本机文件桥对所有身份关闭。
var hostBridgeDisabled atomic.Bool

// DisableHostBridge 关闭本进程内的本机文件桥（接口 /host/*、MCP host_* 工具、本机路径的传输任务与定时任务一律拒绝），
// 不可恢复。手机端绑定层在启动内核前调用（spec §14.3）。
func DisableHostBridge() { hostBridgeDisabled.Store(true) }

// HostAllowed 判断身份能否使用本机文件桥：账号本身必须是本机所有者或管理员（本机文件属于守护进程所在机器，
// 普通账号无论令牌怎么写都不能碰）；以令牌行事时，令牌还必须授予了 host 路径。
// 具体路径的授权由调用方用 tokens.HostPerm 判断。接口层在创建令牌与构造 MCP 身份时也会拦，这里是最后一道。
func (p *Principal) HostAllowed() bool {
	if p == nil || hostBridgeDisabled.Load() || !(p.LocalOwner || p.IsAdmin) {
		return false
	}
	if p.Token != nil {
		return len(p.Token.HostPaths) > 0
	}
	return true
}

// ContentsChanged 在绕过引擎写入了本目录（如网盘服务端转存）之后调用：丢弃本目录的列表缓存并发目录变更事件。
func (t *Target) ContentsChanged() {
	t.l.inst.dirs.drop(t.l.inner, "")
	t.e.runChangeHooks(t.l.uni(t.l.inner))
	rec := t.l.inst.record()
	t.e.bus.Publish(Event{Type: "fs.changed", UserID: rec.OwnerID, Data: map[string]any{"path": t.l.uni(t.l.inner)}})
}
