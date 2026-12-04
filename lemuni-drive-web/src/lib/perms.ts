// 权限（docs/spec.md §10.3、§13.3）：read < write < delete < manage，逐级包含。
// 后端 engine.Perm 是整数（0..4），也可能序列化成名字；界面里一律用名字。
import type { PathGrant, PermName, TokenScope } from '@/api/types'
import { normalizePath } from './path'

export const PERMS: PermName[] = ['read', 'write', 'delete', 'manage']
const ORDER: PermName[] = ['none', 'read', 'write', 'delete', 'manage']

export function permRank(p: PermName | string | number | undefined | null): number {
  if (typeof p === 'number') return p >= 0 && p <= 4 ? p : 0
  const i = ORDER.indexOf((p || 'none') as PermName)
  return i < 0 ? 0 : i
}

/** 把整数或名字统一成名字。 */
export function normalizePerm(p: unknown): PermName {
  if (typeof p === 'number') return ORDER[p] ?? 'none'
  if (typeof p === 'string' && (ORDER as string[]).includes(p)) return p as PermName
  return 'none'
}

/** have 是否包含 need。 */
export function permAllows(have: PermName | string | number | undefined, need: PermName): boolean {
  return permRank(have) >= permRank(need)
}

/** 两个权限取较小（有效权限 = min(账号授权, 令牌授权)）。 */
export function minPerm(a: PermName | number | string, b: PermName | number | string): PermName {
  return ORDER[Math.min(permRank(a), permRank(b))]
}

export function normalizeGrant(g: any): PathGrant {
  return { path: String(g?.path ?? '/'), perm: normalizePerm(g?.perm) }
}

export function normalizeScope(s: any): TokenScope {
  return {
    storages: Array.isArray(s?.storages) ? s.storages.map(normalizeGrant) : [],
    host_paths: Array.isArray(s?.host_paths) ? s.host_paths.map(normalizeGrant) : [],
    manage: !!s?.manage,
    purge: !!s?.purge,
  }
}

export interface GrantProblem {
  index: number
  code: 'path_invalid' | 'path_duplicate' | 'perm_invalid' | 'host_path_relative'
}

/**
 * 校验并整理授权列表：路径规范化、去掉 none、检查重复。
 * host=true 时为本机文件桥路径：必须是绝对路径，权限只允许 read / write。
 */
export function validateGrants(grants: PathGrant[], host = false): { grants: PathGrant[]; problems: GrantProblem[] } {
  const problems: GrantProblem[] = []
  const out: PathGrant[] = []
  const seen = new Set<string>()
  grants.forEach((g, index) => {
    const raw = (g.path || '').trim()
    let path: string | null
    if (host) {
      const abs = raw.startsWith('/') || /^[A-Za-z]:[\\/]/.test(raw) || raw.startsWith('~')
      if (!abs) {
        problems.push({ index, code: 'host_path_relative' })
        return
      }
      path = raw.length > 1 ? raw.replace(/[\\/]+$/, '') || '/' : raw
    } else {
      path = normalizePath(raw)
      if (path == null) {
        problems.push({ index, code: 'path_invalid' })
        return
      }
    }
    const perm = normalizePerm(g.perm)
    if (perm === 'none') return
    if (host && perm !== 'read' && perm !== 'write') {
      problems.push({ index, code: 'perm_invalid' })
      return
    }
    const key = host ? path : pathKey(path)
    if (seen.has(key)) {
      problems.push({ index, code: 'path_duplicate' })
      return
    }
    seen.add(key)
    out.push({ path, perm })
  })
  return { grants: out, problems }
}

/** 统一路径的比较键：第一段（存储名 / 服务器名）不区分大小写，其余段区分（与内核 tokens.under 一致）。 */
export function pathKey(p: string): string {
  const i = p.indexOf('/', 1)
  return i < 0 ? p.toLowerCase() : p.slice(0, i).toLowerCase() + p.slice(i)
}

/**
 * 某路径在授权列表下的权限：覆盖该路径的授权取最大（并集），与内核 tokens.PermAt 一致。
 * 因此不能用子目录授权「收窄」父目录授权。
 */
export function permForPath(grants: PathGrant[], path: string): PermName {
  const p = pathKey(normalizePath(path) || '/')
  let best = 0
  for (const g of grants) {
    const gp = pathKey(normalizePath(g.path) || '/')
    const covers = gp === '/' || p === gp || p.startsWith(gp + '/')
    if (covers) best = Math.max(best, permRank(g.perm))
  }
  return ORDER[best]
}

/** 新建令牌时的默认范围：全部存储只读，无本机路径，无管理与永久删除。 */
export function defaultScope(): TokenScope {
  return { storages: [{ path: '/', perm: 'read' }], host_paths: [], manage: false, purge: false }
}
