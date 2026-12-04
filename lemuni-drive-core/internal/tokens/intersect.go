package tokens

import "github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"

// IntersectScope 返回两个授权范围的交集：任何路径上的权限都是两者在该路径上权限的较小值。
//
// 正确性：路径 x 上 PermAt(a,x) = max{g.Perm | g∈a 覆盖 x}；两组授权两两配对，一个路径在另一个之下时
// 交集授权取较深的路径、较小的权限。覆盖 x 的交集授权恰好来自两边都覆盖 x 的配对，所以
// PermAt(交集,x) = max over 配对 min(ga,gb) = min(PermAt(a,x), PermAt(b,x))。
func IntersectScope(a, b engine.TokenScope) engine.TokenScope {
	out := engine.TokenScope{
		Storages: intersectGrants(a.Storages, b.Storages, func(p, root string) bool {
			return PermAt([]engine.PathGrant{{Path: root, Perm: engine.PermManage}}, p) > 0
		}),
		HostPaths: intersectGrants(a.HostPaths, b.HostPaths, func(p, root string) bool {
			return HostPerm(&engine.TokenScope{HostPaths: []engine.PathGrant{{Path: root, Perm: engine.PermWrite}}}, p) > 0
		}),
		Manage: a.Manage && b.Manage,
		Purge:  a.Purge && b.Purge,
	}
	_ = NormalizeScope(&out)
	if out.Storages == nil {
		out.Storages = []engine.PathGrant{}
	}
	if out.HostPaths == nil {
		out.HostPaths = []engine.PathGrant{}
	}
	return out
}

func intersectGrants(a, b []engine.PathGrant, under func(p, root string) bool) []engine.PathGrant {
	var out []engine.PathGrant
	for _, x := range a {
		for _, y := range b {
			perm := x.Perm
			if y.Perm < perm {
				perm = y.Perm
			}
			if perm <= engine.PermNone {
				continue
			}
			switch {
			case under(y.Path, x.Path):
				out = append(out, engine.PathGrant{Path: y.Path, Perm: perm})
			case under(x.Path, y.Path):
				out = append(out, engine.PathGrant{Path: x.Path, Perm: perm})
			}
		}
	}
	return out
}
