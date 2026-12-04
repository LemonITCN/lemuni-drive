package tokens

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/apierr"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/engine"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/store"
	"github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/vfs"
)

// 授权范围的上限（防止超大 JSON 拖慢每次请求的权限计算）。
const (
	MaxStorageGrants = 256
	MaxHostGrants    = 64
)

// 本文件是纯函数的权限计算（spec §10.3、§13.3），只依赖 engine 的类型，不访问数据库。
//
// 规则：
//   - 授权是对统一命名空间里某个路径「及其下全部」的授权；同一路径被多条授权覆盖时取最大（并集）。
//   - 路径第一段（存储名 / 远程服务器名）不区分大小写比较（名字本身不区分大小写唯一）；其余段逐字节比较，
//     这样在区分大小写的存储上不会因大小写不同而多授权。调用方最好先把路径里的存储名换成规范写法。
//   - 有效权限 = min(账号授权, 令牌授权)。
//   - 「对 AI 隐藏」的存储对令牌永远不可见——这一条由引擎按存储属性判断（Principal.IsAI），不在这里。

// under 判断统一路径 p 是否等于 root 或在 root 之下（都是规范路径）。第一段不区分大小写。
func under(p, root string) bool {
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

// splitFirst 把 "/a/b/c" 拆成 "a" 与 "/b/c"；"/a" 拆成 "a" 与 ""。
func splitFirst(p string) (string, string) {
	p = strings.TrimPrefix(p, "/")
	if i := strings.IndexByte(p, '/'); i >= 0 {
		return p[:i], p[i:]
	}
	return p, ""
}

// PermAt 返回 grants 在统一路径 p 上给出的权限（覆盖 p 的授权取最大）。
func PermAt(grants []engine.PathGrant, p string) engine.Perm {
	best := engine.PermNone
	for _, g := range grants {
		if g.Perm > best && under(p, g.Path) {
			best = g.Perm
		}
	}
	return best
}

// CanTraverse 判断 grants 是否允许「看见」路径 p：p 本身有读权限，或者 p 是某条授权路径的祖先
// （列根目录、列存储根时，只显示通向授权路径的条目）。
func CanTraverse(grants []engine.PathGrant, p string) bool {
	for _, g := range grants {
		if g.Perm < engine.PermRead {
			continue
		}
		if under(p, g.Path) || under(g.Path, p) {
			return true
		}
	}
	return false
}

// MinPerm 返回较小的权限。
func MinPerm(a, b engine.Perm) engine.Perm {
	if a < b {
		return a
	}
	return b
}

// Effective 计算身份在统一路径 p 上的有效权限：account 是账号本身的权限（管理员 / 存储所有者为 manage，
// 其余按 grants 表），以令牌行事时再与令牌授权取最小。
func Effective(p *engine.Principal, account engine.Perm, path string) engine.Perm {
	if p == nil {
		return engine.PermNone
	}
	if p.Token == nil {
		return account
	}
	return MinPerm(account, PermAt(p.Token.Storages, path))
}

// Allows 判断身份在路径上是否至少有 need 权限。
func Allows(p *engine.Principal, account engine.Perm, path string, need engine.Perm) bool {
	return need > engine.PermNone && Effective(p, account, path) >= need
}

// CanManage 判断身份能否做「管理」类操作（存储增删改、挂载、定时任务，spec §13.3 manage）：
// 人直接操作时看 accountManage；以令牌行事时还要求令牌授予 manage。
func CanManage(p *engine.Principal, accountManage bool) bool {
	if p == nil || !accountManage {
		return false
	}
	return p.Token == nil || p.Token.Manage
}

// CanPurge 判断身份能否永久删除（spec §8.3）：人需要 delete 权限；令牌还需要显式授予 purge。
func CanPurge(p *engine.Principal, account engine.Perm, path string) bool {
	if Effective(p, account, path) < engine.PermDelete {
		return false
	}
	return p.Token == nil || p.Token.Purge
}

// AccountPerm 计算账号（不含令牌）在统一路径上的权限：本机所有者、管理员与存储所有者是 manage，其余按授权表。
func AccountPerm(p *engine.Principal, storageOwnerID int64, grants []engine.PathGrant, path string) engine.Perm {
	if p == nil {
		return engine.PermNone
	}
	if p.LocalOwner || p.IsAdmin {
		return engine.PermManage
	}
	if storageOwnerID != 0 && storageOwnerID == p.UserID {
		return engine.PermManage
	}
	return PermAt(grants, path)
}

// GrantsFromStore 把数据库里的授权（存储 ID + 存储内路径）换成统一命名空间的授权。names 是存储 ID → 名字；
// 找不到名字的授权（存储已删除）忽略。
func GrantsFromStore(gs []store.Grant, names map[int64]string) []engine.PathGrant {
	out := make([]engine.PathGrant, 0, len(gs))
	for _, g := range gs {
		name, ok := names[g.StorageID]
		if !ok || name == "" {
			continue
		}
		perm, ok := engine.ParsePerm(g.Perm)
		if !ok || perm == engine.PermNone {
			continue
		}
		sub, err := vfs.CleanPath(g.Path)
		if err != nil {
			continue
		}
		p := "/" + name
		if sub != "/" {
			p += sub
		}
		out = append(out, engine.PathGrant{Path: p, Perm: perm})
	}
	return out
}

// ---------- 授权范围校验 ----------

// NormalizeScope 校验并规范令牌授权范围：路径规范化、权限合法、去重（同一路径取最大）、数量上限。
func NormalizeScope(sc *engine.TokenScope) error {
	if sc == nil {
		return apierr.New(apierr.CodeBadRequest, "缺少授权范围")
	}
	if len(sc.Storages) > MaxStorageGrants {
		return apierr.Newf(apierr.CodeBadRequest, "存储授权最多 %d 条", MaxStorageGrants)
	}
	if len(sc.HostPaths) > MaxHostGrants {
		return apierr.Newf(apierr.CodeBadRequest, "本机路径授权最多 %d 条", MaxHostGrants)
	}
	merged := map[string]engine.PathGrant{}
	var order []string
	for _, g := range sc.Storages {
		if g.Perm <= engine.PermNone || g.Perm > engine.PermManage {
			return apierr.Newf(apierr.CodeBadRequest, "路径 %s 的权限不正确", g.Path)
		}
		p, err := vfs.CleanPath(strings.TrimSpace(g.Path))
		if err != nil {
			return apierr.Newf(apierr.CodeInvalidPath, "授权路径 %q 不正确", g.Path)
		}
		key := canonKey(p)
		if old, ok := merged[key]; ok {
			if g.Perm > old.Perm {
				merged[key] = engine.PathGrant{Path: old.Path, Perm: g.Perm}
			}
			continue
		}
		merged[key] = engine.PathGrant{Path: p, Perm: g.Perm}
		order = append(order, key)
	}
	sc.Storages = sc.Storages[:0]
	for _, k := range order {
		sc.Storages = append(sc.Storages, merged[k])
	}

	hosts := map[string]engine.PathGrant{}
	var horder []string
	for _, g := range sc.HostPaths {
		if g.Perm != engine.PermRead && g.Perm != engine.PermWrite {
			return apierr.Newf(apierr.CodeBadRequest, "本机路径 %s 的权限只能是 read 或 write", g.Path)
		}
		p, err := cleanHostPath(g.Path)
		if err != nil {
			return err
		}
		key := hostKey(p)
		if old, ok := hosts[key]; ok {
			if g.Perm > old.Perm {
				hosts[key] = engine.PathGrant{Path: old.Path, Perm: g.Perm}
			}
			continue
		}
		hosts[key] = engine.PathGrant{Path: p, Perm: g.Perm}
		horder = append(horder, key)
	}
	sc.HostPaths = sc.HostPaths[:0]
	for _, k := range horder {
		sc.HostPaths = append(sc.HostPaths, hosts[k])
	}
	if sc.Storages == nil {
		sc.Storages = []engine.PathGrant{}
	}
	if sc.HostPaths == nil {
		sc.HostPaths = []engine.PathGrant{}
	}
	return nil
}

// canonKey 是统一路径的去重键（第一段不区分大小写）。
func canonKey(p string) string {
	f, rest := splitFirst(p)
	return "/" + strings.ToLower(f) + rest
}

// ---------- 本机文件桥 ----------

// cleanHostPath 规范本机路径：必须是绝对路径，Clean 后返回。
func cleanHostPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || strings.ContainsRune(p, 0) {
		return "", apierr.New(apierr.CodeInvalidPath, "本机路径不能为空")
	}
	if !filepath.IsAbs(p) {
		return "", apierr.Newf(apierr.CodeInvalidPath, "本机路径 %q 必须是绝对路径", p)
	}
	return filepath.Clean(p), nil
}

// hostKey 是本机路径的比较键：Windows 与 macOS（默认文件系统不区分大小写）按小写比较，Windows 统一分隔符。
func hostKey(p string) string {
	switch runtime.GOOS {
	case "windows":
		return strings.ToLower(strings.ReplaceAll(p, "/", `\`))
	case "darwin":
		return strings.ToLower(p)
	}
	return p
}

// hostUnder 判断本机路径 p 是否等于 root 或在 root 之下。
func hostUnder(p, root string) bool {
	pk, rk := hostKey(p), hostKey(root)
	if pk == rk {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(rk, sep) {
		rk += sep
	}
	return strings.HasPrefix(pk, rk)
}

// HostPerm 返回令牌授权范围在本机路径 p 上的权限（read / write / none）。
// p 必须是已经 ResolveHostPath 过的真实路径（否则符号链接可以绕过授权）。
func HostPerm(sc *engine.TokenScope, p string) engine.Perm {
	if sc == nil {
		return engine.PermNone
	}
	best := engine.PermNone
	for _, g := range sc.HostPaths {
		if g.Perm > best && hostUnder(p, g.Path) {
			best = g.Perm
		}
	}
	return best
}

// ResolveHostPath 把本机路径解析成真实绝对路径：Clean 后对最长的已存在前缀做 EvalSymlinks，再接上不存在的部分
// （写入新文件时目标还不存在）。用于本机文件桥的授权检查，防止经符号链接逃出授权目录。
func ResolveHostPath(p string) (string, error) {
	c, err := cleanHostPath(p)
	if err != nil {
		return "", err
	}
	var tail []string
	cur := c
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			parts := append([]string{real}, reverse(tail)...)
			return filepath.Join(parts...), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("解析本机路径失败：%w", err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return c, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func reverse(s []string) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[len(s)-1-i] = v
	}
	return out
}

// DefaultLocalAIScope 是「本机默认 AI 权限」的出厂值（spec §13.1）：全部存储 read/write/delete，
// 本机文件读写限定在用户主目录，不含 manage 与 purge。
func DefaultLocalAIScope(home string) engine.TokenScope {
	sc := engine.TokenScope{Storages: []engine.PathGrant{{Path: "/", Perm: engine.PermDelete}}, HostPaths: []engine.PathGrant{}}
	if home != "" && filepath.IsAbs(home) {
		sc.HostPaths = append(sc.HostPaths, engine.PathGrant{Path: filepath.Clean(home), Perm: engine.PermWrite})
	}
	return sc
}

// SortGrants 按路径排序（显示用）。
func SortGrants(gs []engine.PathGrant) {
	sort.Slice(gs, func(i, j int) bool { return gs[i].Path < gs[j].Path })
}
