package engine

import (
	"context"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 权限计算（spec §10.3、§13.3）。internal/tokens 依赖本包的类型，引擎不能反过来依赖 tokens，
// 所以这里有一份与 tokens/perm.go 同规则的纯函数实现：
//   - 授权是对统一路径「及其下全部」的授权，多条覆盖时取最大；
//   - 第一段（存储名 / 远程服务器名）不区分大小写，其余逐字节比较；
//   - 有效权限 = min(账号权限, 令牌授权)；
//   - 「对 AI 隐藏」的存储对令牌与 MCP 永远不可见。

func underPath(p, root string) bool {
	if root == "/" {
		return true
	}
	pf, prest := splitFirst(p)
	rf, rrest := splitFirst(root)
	if !strings.EqualFold(pf, rf) {
		return false
	}
	if rrest == "" {
		return true
	}
	return prest == rrest || strings.HasPrefix(prest, rrest+"/")
}

func splitFirst(p string) (string, string) {
	p = strings.TrimPrefix(p, "/")
	if i := strings.IndexByte(p, '/'); i >= 0 {
		return p[:i], p[i:]
	}
	return p, ""
}

func permAt(grants []PathGrant, p string) Perm {
	best := PermNone
	for _, g := range grants {
		if g.Perm > best && underPath(p, g.Path) {
			best = g.Perm
		}
	}
	return best
}

func canTraverse(grants []PathGrant, p string) bool {
	for _, g := range grants {
		if g.Perm < PermRead {
			continue
		}
		if underPath(p, g.Path) || underPath(g.Path, p) {
			return true
		}
	}
	return false
}

func minPerm(a, b Perm) Perm {
	if a < b {
		return a
	}
	return b
}

// access 是一次操作里身份的权限上下文（账号授权只读一次数据库）。
type access struct {
	p      *Principal
	grants []PathGrant // 普通账号的授权（统一路径）
}

func (p *Principal) owner() bool { return p != nil && (p.LocalOwner || p.IsAdmin) }

// aiLike 表示以 AI / 令牌身份行事：「对 AI 隐藏」的存储不可见。
func (p *Principal) aiLike() bool { return p != nil && (p.IsAI() || p.Token != nil) }

func (e *Engine) access(ctx context.Context, p *Principal) (*access, error) {
	if p == nil {
		return nil, vfs.Errorf("auth", "", vfs.ErrPermission, "缺少身份")
	}
	a := &access{p: p}
	if p.owner() || p.UserID == 0 {
		return a, nil
	}
	gs, err := e.st.ListGrants(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	if len(gs) == 0 {
		return a, nil
	}
	recs, err := e.records(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(recs))
	for _, r := range recs {
		names[r.ID] = r.Name
	}
	for _, g := range gs {
		name, ok := names[g.StorageID]
		if !ok {
			continue
		}
		perm, ok := ParsePerm(g.Perm)
		if !ok || perm == PermNone {
			continue
		}
		sub, err := vfs.CleanPath(g.Path)
		if err != nil {
			continue
		}
		path := "/" + name
		if sub != "/" {
			path += sub
		}
		a.grants = append(a.grants, PathGrant{Path: path, Perm: perm})
	}
	return a, nil
}

// accountPerm 是账号（不含令牌）在某存储某统一路径上的权限。
func (a *access) accountPerm(in *instance, uni string) Perm {
	rec := in.record()
	if in.isRemote() {
		if !a.p.owner() {
			return PermNone
		}
		in.mu.Lock()
		rp := in.remotePerm
		in.mu.Unlock()
		return rp
	}
	if a.p.owner() {
		return PermManage
	}
	if a.p.UserID != 0 && rec.OwnerID == a.p.UserID {
		return PermManage
	}
	return permAt(a.grants, uni)
}

func (a *access) accountTraverse(in *instance, uni string) bool {
	if in.isRemote() {
		return a.p.owner()
	}
	rec := in.record()
	if a.p.owner() || (a.p.UserID != 0 && rec.OwnerID == a.p.UserID) {
		return true
	}
	return canTraverse(a.grants, uni)
}

// hidden 判断存储对该身份是否完全不可见。
func (a *access) hidden(in *instance) bool {
	rec := in.record()
	return rec.HiddenAI && a.p.aiLike()
}

// perm 返回有效权限（含令牌与「对 AI 隐藏」）。
func (a *access) perm(in *instance, uni string) Perm {
	if a.hidden(in) {
		return PermNone
	}
	pm := a.accountPerm(in, uni)
	if a.p.Token != nil {
		pm = minPerm(pm, permAt(a.p.Token.Storages, uni))
	}
	return pm
}

// traverse 判断能否「看见」该路径（自身可读，或是某条授权路径的祖先）。
func (a *access) traverse(in *instance, uni string) bool {
	if a.hidden(in) {
		return false
	}
	if !a.accountTraverse(in, uni) {
		return false
	}
	if a.p.Token != nil && !canTraverse(a.p.Token.Storages, uni) {
		return false
	}
	return true
}

// remoteVisible 判断根目录下的远程服务器条目是否可见。
func (a *access) remoteVisible(uni string) bool {
	if !a.p.owner() {
		return false
	}
	return a.p.Token == nil || canTraverse(a.p.Token.Storages, uni)
}

// canManage 判断能否做管理类操作：人看账号；令牌还要求授予 manage。
func (a *access) canManage(accountManage bool) bool {
	if !accountManage {
		return false
	}
	return a.p.Token == nil || a.p.Token.Manage
}

// canPurge 判断能否永久删除：需要 delete 权限；令牌还要求显式授予 purge。
func (a *access) canPurge(in *instance, uni string) bool {
	if a.perm(in, uni) < PermDelete {
		return false
	}
	return a.p.Token == nil || a.p.Token.Purge
}

// check 要求在 l 上至少有 need 权限。看不见时报不存在（不暴露存储是否存在），看得见但权限不够时报没有权限。
func (a *access) check(l *loc, need Perm) error {
	uni := l.uni(l.inner)
	if a.perm(l.inst, uni) >= need {
		if need >= PermWrite {
			if err := l.writable(); err != nil {
				return err
			}
		}
		return nil
	}
	if a.traverse(l.inst, uni) {
		return vfs.Errorf("perm", uni, vfs.ErrPermission, "没有%s权限", permText(need))
	}
	return vfs.Errorf("perm", uni, vfs.ErrNotExist, "路径不存在")
}

func permText(p Perm) string {
	switch p {
	case PermRead:
		return "读取"
	case PermWrite:
		return "写入"
	case PermDelete:
		return "删除"
	case PermManage:
		return "管理"
	}
	return ""
}
