package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/audit"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

const maxConfigValue = 64 << 10

// storagesAPI 实现 Storages。
type storagesAPI struct{ e *Engine }

// ---------- 配置表单 ----------

// fieldMap 按 key 索引驱动字段。
func fieldMap(info vfs.DriverInfo) map[string]vfs.Field {
	m := make(map[string]vfs.Field, len(info.Fields))
	for _, f := range info.Fields {
		m[f.Key] = f
	}
	return m
}

// secretKeep 判断输入是不是「保持原值」的占位（界面回传的 {"set": true}）。
func secretKeep(v any) bool {
	m, ok := v.(map[string]any)
	return ok && len(m) <= 1 && m["set"] != nil
}

// coerce 按字段类型规范输入值。
func coerce(f vfs.Field, v any) (any, error) {
	bad := func() error {
		return vfs.Errorf("config", "", vfs.ErrInvalidConfig, "配置项 %s 的值不正确", f.Key)
	}
	switch f.Type {
	case "number":
		switch x := v.(type) {
		case float64:
			return x, nil
		case int:
			return float64(x), nil
		case int64:
			return float64(x), nil
		case string:
			if strings.TrimSpace(x) == "" {
				return nil, nil
			}
			n, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			if err != nil {
				return nil, bad()
			}
			return n, nil
		}
		return nil, bad()
	case "bool":
		switch x := v.(type) {
		case bool:
			return x, nil
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(x))
			if err != nil {
				return nil, bad()
			}
			return b, nil
		}
		return nil, bad()
	default:
		var s string
		switch x := v.(type) {
		case string:
			s = x
		case float64:
			s = strconv.FormatFloat(x, 'f', -1, 64)
		case bool:
			s = strconv.FormatBool(x)
		default:
			return nil, bad()
		}
		if len(s) > maxConfigValue {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "配置项 %s 过长", f.Key)
		}
		if f.Type == "select" && len(f.Options) > 0 && s != "" {
			ok := false
			for _, o := range f.Options {
				if o.Value == s {
					ok = true
					break
				}
			}
			if !ok {
				return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "配置项 %s 的取值不在可选范围内", f.Key)
			}
		}
		if !f.Secret && f.Type != "textarea" {
			s = strings.TrimSpace(s)
		}
		return s, nil
	}
}

// shown 判断字段在当前配置下是否显示（ShowIf）。
func shown(f vfs.Field, cfg vfs.Config) bool {
	for k, want := range f.ShowIf {
		have, hit := cfg.String(k), false
		for _, w := range vfs.ShowIfValues(want) {
			if have == (vfs.Config{"v": w}).String("v") {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

// configPatch 是规范后的配置修改。
type configPatch struct {
	set        map[string]any    // 非密钥字段：值为 nil 表示删除
	secrets    map[string]string // 密钥字段：值为 "" 表示清除
	keep       map[string]bool   // 密钥字段：显式保持
	changedKey []string
}

func parsePatch(info vfs.DriverInfo, in map[string]any) (*configPatch, error) {
	fm := fieldMap(info)
	pt := &configPatch{set: map[string]any{}, secrets: map[string]string{}, keep: map[string]bool{}}
	for k, v := range in {
		f, ok := fm[k]
		if !ok {
			return nil, vfs.Errorf("config", "", vfs.ErrInvalidConfig, "驱动 %s 没有配置项 %s", info.ID, k)
		}
		pt.changedKey = append(pt.changedKey, k)
		if f.Secret {
			switch {
			case v == nil:
				pt.secrets[k] = ""
			case secretKeep(v):
				pt.keep[k] = true
			default:
				s, err := coerce(f, v)
				if err != nil {
					return nil, err
				}
				str, _ := s.(string)
				pt.secrets[k] = fmt.Sprint(str)
			}
			continue
		}
		if v == nil {
			pt.set[k] = nil
			continue
		}
		c, err := coerce(f, v)
		if err != nil {
			return nil, err
		}
		pt.set[k] = c
	}
	sort.Strings(pt.changedKey)
	return pt, nil
}

// checkRequired 检查必填项（交互授权自动填写的字段与未显示的字段除外）。
func checkRequired(info vfs.DriverInfo, cfg vfs.Config) error {
	var miss []string
	for _, f := range info.Fields {
		if !f.Required || f.FromAuth || !shown(f, cfg) {
			continue
		}
		if cfg.String(f.Key) == "" {
			miss = append(miss, f.Label)
		}
	}
	if len(miss) > 0 {
		return vfs.Errorf("config", "", vfs.ErrInvalidConfig, "缺少必填项：%s", strings.Join(miss, "、"))
	}
	return nil
}

// splitConfig 把完整配置拆成明文与密钥两部分。
func splitConfig(info vfs.DriverInfo, cfg vfs.Config) (map[string]any, map[string]string) {
	fm := fieldMap(info)
	plain, sec := map[string]any{}, map[string]string{}
	for k, v := range cfg {
		f, ok := fm[k]
		if !ok {
			continue
		}
		if f.Secret {
			if s, ok := v.(string); ok && s != "" {
				sec[k] = s
			}
			continue
		}
		if v != nil {
			plain[k] = v
		}
	}
	return plain, sec
}

// ---------- 权限 ----------

// ownerFor 返回新存储的所有者（本机所有者为 0）。
func ownerFor(p *Principal) int64 {
	if p.LocalOwner {
		return 0
	}
	return p.UserID
}

func (s *storagesAPI) canAdd(ctx context.Context, a *access, info vfs.DriverInfo) error {
	p := a.p
	if !a.canManage(true) {
		return vfs.Errorf("storage", "", vfs.ErrPermission, "令牌没有管理（manage）权限")
	}
	if info.Hidden {
		return vfs.Errorf("storage", "", vfs.ErrNotSupported, "这种存储不能直接添加")
	}
	if p.owner() {
		return nil
	}
	if info.AdminOnly {
		return vfs.Errorf("storage", "", vfs.ErrPermission, "只有管理员可以添加%s", info.Name)
	}
	if p.UserID == 0 {
		return vfs.Errorf("storage", "", vfs.ErrPermission, "没有添加存储的权限")
	}
	u, err := s.e.st.UserByID(ctx, p.UserID)
	if err != nil || u.Disabled || !u.CanAddStorage {
		return vfs.Errorf("storage", "", vfs.ErrPermission, "管理员没有允许这个账号添加自己的存储")
	}
	return nil
}

// manageable 返回存储实例，要求有管理权限（令牌还要求 manage）。
func (s *storagesAPI) manageable(ctx context.Context, a *access, id int64) (*store.Storage, *instance, error) {
	rec, in, err := s.visible(ctx, a, id)
	if err != nil {
		return nil, nil, err
	}
	if a.perm(in, "/"+rec.Name) < PermManage || !a.canManage(true) {
		return nil, nil, vfs.Errorf("storage", "/"+rec.Name, vfs.ErrPermission, "没有管理这个存储的权限")
	}
	if in.info.AdminOnly && !a.p.owner() {
		return nil, nil, vfs.Errorf("storage", "/"+rec.Name, vfs.ErrPermission, "只有管理员可以管理%s", in.info.Name)
	}
	return rec, in, nil
}

// visible 返回身份能看见的存储。
func (s *storagesAPI) visible(ctx context.Context, a *access, id int64) (*store.Storage, *instance, error) {
	rec, err := s.e.recordByID(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if rec == nil {
		// 缓存可能过期：直接查一次
		if r, err := s.e.st.StorageByID(ctx, id); err == nil && r.RemoteID == 0 {
			s.e.Invalidate()
			rec = r
		}
	}
	if rec == nil || rec.RemoteID != 0 {
		return nil, nil, vfs.Errorf("storage", strconv.FormatInt(id, 10), vfs.ErrNotExist, "存储不存在")
	}
	in, err := s.e.instanceFor(rec)
	if err != nil {
		return nil, nil, err
	}
	if !a.traverse(in, "/"+rec.Name) {
		return nil, nil, vfs.Errorf("storage", strconv.FormatInt(id, 10), vfs.ErrNotExist, "存储不存在")
	}
	return rec, in, nil
}

// info 构造对外信息：配置只给有管理权限的身份看，密钥字段一律替换为 {"set": true}。
func (s *storagesAPI) info(a *access, rec *store.Storage, in *instance) StorageInfo {
	perm := a.perm(in, "/"+rec.Name)
	status, msg := in.statusOf()
	si := StorageInfo{
		ID: rec.ID, Name: rec.Name, Driver: rec.Driver, OwnerID: rec.OwnerID, ReadOnly: rec.ReadOnly, HiddenAI: rec.HiddenAI,
		Disabled: rec.Disabled, Status: status, StatusMsg: msg, Remote: rec.RemoteID, MyPerm: perm.String(),
		Created: rec.Created, Updated: rec.Updated,
	}
	if perm >= PermManage && a.canManage(true) {
		cfg := map[string]any{}
		fm := fieldMap(in.info)
		for k, v := range rec.Config {
			if f, ok := fm[k]; ok && !f.Secret {
				cfg[k] = v
			}
		}
		for k, v := range rec.Secrets {
			if v != "" {
				cfg[k] = map[string]any{"set": true}
			}
		}
		si.Config = cfg
	}
	return si
}

// List 实现 Storages：只列本机存储（远程服务器上的存储出现在 /<服务器名>/ 下）。
func (s *storagesAPI) List(ctx context.Context, p *Principal) ([]StorageInfo, error) {
	a, err := s.e.access(ctx, p)
	if err != nil {
		return nil, err
	}
	recs, err := s.e.records(ctx)
	if err != nil {
		return nil, err
	}
	out := []StorageInfo{}
	for _, rec := range recs {
		in, err := s.e.instanceFor(rec)
		if err != nil {
			continue
		}
		if !a.traverse(in, "/"+rec.Name) {
			continue
		}
		out = append(out, s.info(a, rec, in))
	}
	return out, nil
}

// Get 实现 Storages。
func (s *storagesAPI) Get(ctx context.Context, p *Principal, id int64) (StorageInfo, error) {
	a, err := s.e.access(ctx, p)
	if err != nil {
		return StorageInfo{}, err
	}
	rec, in, err := s.visible(ctx, a, id)
	if err != nil {
		return StorageInfo{}, err
	}
	return s.info(a, rec, in), nil
}

// testOpen 用配置打开一次驱动（只校验配置、不连网），失败报 invalid_config。
func (s *storagesAPI) testOpen(ctx context.Context, drv vfs.Driver, rec *store.Storage, cfg vfs.Config) error {
	deps := s.e.depsFor(&store.Storage{Name: rec.Name, Driver: rec.Driver, OwnerID: rec.OwnerID}, drv.Info())
	st, err := drv.Open(ctx, cfg, deps)
	if err != nil {
		if vfs.KindOf(err) == nil {
			return vfs.Errorf("config", "", vfs.ErrInvalidConfig, "配置不正确")
		}
		return err
	}
	_ = st.Close()
	return nil
}

// Add 实现 Storages。
func (s *storagesAPI) Add(ctx context.Context, p *Principal, in StorageInput) (StorageInfo, error) {
	e := s.e
	a, err := e.access(ctx, p)
	if err != nil {
		return StorageInfo{}, err
	}
	name := ""
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
	}
	var out StorageInfo
	err = func() error {
		if err := ValidStorageName(name); err != nil {
			return err
		}
		drv, ok := vfs.Lookup(in.Driver)
		if !ok {
			return vfs.Errorf("storage", "", vfs.ErrInvalidConfig, "没有这种存储驱动：%s", in.Driver)
		}
		info := drv.Info()
		if err := s.canAdd(ctx, a, info); err != nil {
			return err
		}
		taken, err := e.st.NameTaken(ctx, name)
		if err != nil {
			return err
		}
		if taken {
			return vfs.Errorf("storage", name, vfs.ErrExist, "名字 %s 已被使用", name)
		}
		pt, err := parsePatch(info, in.Config)
		if err != nil {
			return err
		}
		cfg := vfs.Config{}
		for k, v := range pt.set {
			if v != nil {
				cfg[k] = v
			}
		}
		for k, v := range pt.secrets {
			if v != "" {
				cfg[k] = v
			}
		}
		var pending *store.PendingAuth
		if in.AuthSession != "" {
			pending, err = s.e.logins.completed(ctx, a.p, in.AuthSession, info.ID)
			if err != nil {
				return err
			}
			res, err := decodeResult(pending.Data)
			if err != nil {
				return err
			}
			fm := fieldMap(info)
			for k, v := range res {
				if _, ok := fm[k]; ok {
					cfg[k] = v
				}
			}
		}
		if err := checkRequired(info, cfg); err != nil {
			return err
		}
		plain, sec := splitConfig(info, cfg)
		rec := &store.Storage{Name: name, Driver: info.ID, Config: plain, Secrets: sec, OwnerID: ownerFor(a.p), Status: "ok", Options: map[string]any{}}
		if in.ReadOnly != nil {
			rec.ReadOnly = *in.ReadOnly
		}
		if in.HiddenAI != nil {
			rec.HiddenAI = *in.HiddenAI
		}
		if in.Disabled != nil {
			rec.Disabled = *in.Disabled
		}
		if a.p.aiLike() && rec.HiddenAI {
			return vfs.Errorf("storage", name, vfs.ErrPermission, "AI 不能添加对 AI 隐藏的存储")
		}
		if err := s.testOpen(ctx, drv, rec, cfg); err != nil {
			return err
		}
		if err := e.st.CreateStorage(ctx, rec); err != nil {
			if errors.Is(err, store.ErrDuplicate) {
				return vfs.Errorf("storage", name, vfs.ErrExist, "名字 %s 已被使用", name)
			}
			return err
		}
		if pending != nil {
			_ = e.st.DeletePendingAuth(context.WithoutCancel(ctx), pending.ID)
		}
		e.Invalidate()
		nin, err := e.instanceFor(rec)
		if err != nil {
			return err
		}
		out = s.info(a, rec, nin)
		return nil
	}()
	e.audit(ctx, p, auditRec{action: audit.ActStorageAdd, path: "/" + name, detail: map[string]any{"driver": in.Driver, "storage_id": out.ID}}, err)
	return out, err
}

// Update 实现 Storages。修改了 Endpoint 字段（地址、主机、根目录等）时必须重新输入全部密钥字段（spec §12.3）。
func (s *storagesAPI) Update(ctx context.Context, p *Principal, id int64, in StorageInput) (StorageInfo, error) {
	e := s.e
	a, err := e.access(ctx, p)
	if err != nil {
		return StorageInfo{}, err
	}
	var out StorageInfo
	var oldName string
	var changed []string
	err = func() error {
		rec0, inst, err := s.manageable(ctx, a, id)
		if err != nil {
			return err
		}
		// 以数据库为准（缓存里的可能稍旧）
		rec, err := e.st.StorageByID(ctx, rec0.ID)
		if err != nil {
			return err
		}
		oldName = rec.Name
		info := inst.info
		if in.Driver != "" && in.Driver != rec.Driver {
			return vfs.Errorf("storage", "/"+rec.Name, vfs.ErrInvalidConfig, "不能修改存储的驱动")
		}
		if in.Name != nil && strings.TrimSpace(*in.Name) != rec.Name {
			name := strings.TrimSpace(*in.Name)
			if err := ValidStorageName(name); err != nil {
				return err
			}
			if !strings.EqualFold(name, rec.Name) {
				taken, err := e.st.NameTaken(ctx, name)
				if err != nil {
					return err
				}
				if taken {
					return vfs.Errorf("storage", name, vfs.ErrExist, "名字 %s 已被使用", name)
				}
			}
			rec.Name = name
			changed = append(changed, "name")
		}
		configChanged := false
		if len(in.Config) > 0 {
			pt, err := parsePatch(info, in.Config)
			if err != nil {
				return err
			}
			fm := fieldMap(info)
			endpointChanged := false
			newCfg := map[string]any{}
			for k, v := range rec.Config {
				newCfg[k] = v
			}
			for k, v := range pt.set {
				old := vfs.Config(rec.Config).String(k)
				if v == nil {
					delete(newCfg, k)
				} else {
					newCfg[k] = v
				}
				if fm[k].Endpoint && vfs.Config(newCfg).String(k) != old {
					endpointChanged = true
				}
			}
			newSec := map[string]string{}
			if endpointChanged {
				var missing []string
				for _, f := range info.Fields {
					if !f.Secret {
						continue
					}
					v := pt.secrets[f.Key]
					if v != "" {
						newSec[f.Key] = v
						continue
					}
					if rec.Secrets[f.Key] != "" && !f.FromAuth {
						missing = append(missing, f.Label)
					}
				}
				if len(missing) > 0 {
					return vfs.Errorf("config", "", vfs.ErrInvalidConfig, "修改了连接地址，必须重新输入：%s", strings.Join(missing, "、"))
				}
			} else {
				for k, v := range rec.Secrets {
					newSec[k] = v
				}
				for k, v := range pt.secrets {
					if v == "" {
						delete(newSec, k)
					} else {
						newSec[k] = v
					}
				}
			}
			full := vfs.Config{}
			for k, v := range newCfg {
				full[k] = v
			}
			for k, v := range newSec {
				full[k] = v
			}
			if err := checkRequired(info, full); err != nil {
				return err
			}
			if err := s.testOpen(ctx, inst.drv, rec, full); err != nil {
				return err
			}
			rec.Config, rec.Secrets = newCfg, newSec
			configChanged = true
			changed = append(changed, pt.changedKey...)
			if endpointChanged {
				changed = append(changed, "(endpoint)")
			}
		}
		if in.ReadOnly != nil && *in.ReadOnly != rec.ReadOnly {
			rec.ReadOnly = *in.ReadOnly
			changed = append(changed, "read_only")
		}
		if in.HiddenAI != nil && *in.HiddenAI != rec.HiddenAI {
			rec.HiddenAI = *in.HiddenAI
			changed = append(changed, "hidden_from_ai")
		}
		if in.Disabled != nil && *in.Disabled != rec.Disabled {
			rec.Disabled = *in.Disabled
			changed = append(changed, "disabled")
		}
		if configChanged || rec.Disabled {
			rec.Status, rec.StatusMsg = "ok", ""
			if rec.Disabled {
				rec.Status = "disabled"
			}
		} else if rec.Status == "disabled" {
			rec.Status = "ok"
		}
		if err := e.st.UpdateStorage(ctx, rec); err != nil {
			if errors.Is(err, store.ErrDuplicate) {
				return vfs.Errorf("storage", rec.Name, vfs.ErrExist, "名字 %s 已被使用", rec.Name)
			}
			return err
		}
		e.dropInstance(rec.ID)
		e.Invalidate()
		nin, err := e.instanceFor(rec)
		if err != nil {
			return err
		}
		out = s.info(a, rec, nin)
		return nil
	}()
	e.audit(ctx, p, auditRec{action: audit.ActStorageEdit, path: "/" + oldName, path2: "/" + out.Name, detail: map[string]any{"storage_id": id, "changed": changed}}, err)
	return out, err
}

// Remove 实现 Storages：删除存储配置（存储里的数据不动）。
func (s *storagesAPI) Remove(ctx context.Context, p *Principal, id int64) error {
	e := s.e
	a, err := e.access(ctx, p)
	if err != nil {
		return err
	}
	name := ""
	err = func() error {
		rec, _, err := s.manageable(ctx, a, id)
		if err != nil {
			return err
		}
		name = rec.Name
		if err := e.st.DeleteStorage(ctx, rec.ID); err != nil {
			return err
		}
		e.dropInstance(rec.ID)
		if e.opt.CacheDir != "" {
			_ = os.RemoveAll(filepath.Join(e.opt.CacheDir, strconv.FormatInt(rec.ID, 10)))
		}
		return nil
	}()
	e.audit(ctx, p, auditRec{action: audit.ActStorageRemove, path: "/" + name, detail: map[string]any{"storage_id": id}}, err)
	return err
}

// Test 实现 Storages：驱动实现 Tester 时调用它，否则列一次根目录。结果写进存储状态。
func (s *storagesAPI) Test(ctx context.Context, p *Principal, id int64) error {
	a, err := s.e.access(ctx, p)
	if err != nil {
		return err
	}
	rec, in, err := s.visible(ctx, a, id)
	if err != nil {
		return err
	}
	if a.perm(in, "/"+rec.Name) < PermRead {
		return vfs.Errorf("storage", "/"+rec.Name, vfs.ErrPermission, "没有读取权限")
	}
	if rec.Disabled {
		return vfs.Errorf("storage", "/"+rec.Name, vfs.ErrUnavailable, "存储已停用")
	}
	st, err := in.storage(ctx)
	if err != nil {
		return err
	}
	if t, ok := st.(vfs.Tester); ok {
		err = t.Test(ctx)
	} else {
		_, err = st.List(ctx, "/", vfs.ListOptions{Limit: 1})
	}
	switch {
	case err == nil:
		in.setStatus("ok", "")
	case errors.Is(err, vfs.ErrAuthExpired):
		in.setStatus("auth_expired", "登录已失效，请重新登录该存储")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
	default:
		in.setStatus("error", safeMsg(err))
	}
	return err
}

// StartLogin 实现 Storages。
func (s *storagesAPI) StartLogin(ctx context.Context, p *Principal, id int64, driver string, cfg map[string]any) (string, vfs.AuthStep, error) {
	return s.e.logins.start(ctx, s, p, id, driver, cfg)
}

// PollLogin 实现 Storages。
func (s *storagesAPI) PollLogin(ctx context.Context, p *Principal, session string, inputs map[string]string) (vfs.AuthStep, error) {
	return s.e.logins.poll(ctx, p, session, inputs)
}
