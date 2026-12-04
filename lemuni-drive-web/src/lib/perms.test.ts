import { describe, expect, it } from 'vitest'
import { defaultScope, minPerm, normalizePerm, normalizeScope, permAllows, permForPath, permRank, validateGrants } from './perms'

describe('权限', () => {
  it('逐级包含', () => {
    expect(permAllows('manage', 'delete')).toBe(true)
    expect(permAllows('delete', 'write')).toBe(true)
    expect(permAllows('write', 'delete')).toBe(false)
    expect(permAllows('read', 'read')).toBe(true)
    expect(permAllows(undefined, 'read')).toBe(false)
    expect(permAllows(3, 'delete')).toBe(true)
  })

  it('整数与名字互转', () => {
    expect(normalizePerm(0)).toBe('none')
    expect(normalizePerm(4)).toBe('manage')
    expect(normalizePerm(9)).toBe('none')
    expect(normalizePerm('write')).toBe('write')
    expect(normalizePerm('admin')).toBe('none')
    expect(permRank('delete')).toBe(3)
  })

  it('有效权限取较小', () => {
    expect(minPerm('manage', 'read')).toBe('read')
    expect(minPerm(2, 'delete')).toBe('write')
  })

  it('校验授权：规范化路径、去掉 none、查重复（不区分大小写）', () => {
    const r = validateGrants([
      { path: '/OSS//releases/', perm: 'write' },
      { path: '/oss/releases', perm: 'read' },
      { path: '/a/../b', perm: 'read' },
      { path: '/oss/Releases', perm: 'read' },
      { path: '/x', perm: 'none' },
      { path: '', perm: 'read' },
    ])
    expect(r.grants).toEqual([{ path: '/OSS/releases', perm: 'write' }, { path: '/oss/Releases', perm: 'read' }, { path: '/', perm: 'read' }])
    expect(r.problems).toEqual([{ index: 1, code: 'path_duplicate' }, { index: 2, code: 'path_invalid' }])
  })

  it('本机路径：必须绝对路径，只允许 read / write', () => {
    const r = validateGrants([
      { path: 'logs', perm: 'read' },
      { path: '/var/log/', perm: 'read' },
      { path: 'C:\\Users\\me', perm: 'write' },
      { path: '/etc', perm: 'delete' },
      { path: '~', perm: 'write' },
    ], true)
    expect(r.grants).toEqual([{ path: '/var/log', perm: 'read' }, { path: 'C:\\Users\\me', perm: 'write' }, { path: '~', perm: 'write' }])
    expect(r.problems.map((p) => p.code)).toEqual(['host_path_relative', 'perm_invalid'])
  })

  it('路径权限：覆盖的授权取最大，第一段不区分大小写（与内核 tokens.PermAt 一致）', () => {
    const g = [{ path: '/', perm: 'read' as const }, { path: '/oss/releases', perm: 'delete' as const }, { path: '/oss/releases/locked', perm: 'write' as const }]
    expect(permForPath(g, '/baidu/x')).toBe('read')
    expect(permForPath(g, '/OSS/releases/v1/a.zip')).toBe('delete')
    expect(permForPath(g, '/oss/Releases/v1')).toBe('read')
    expect(permForPath(g, '/oss/releases-old')).toBe('read')
    expect(permForPath(g, '/oss/releases/locked/a')).toBe('delete')
    expect(permForPath([], '/a')).toBe('none')
  })

  it('令牌范围默认值与规范化', () => {
    expect(defaultScope()).toEqual({ storages: [{ path: '/', perm: 'read' }], host_paths: [], manage: false, purge: false })
    expect(normalizeScope({ storages: [{ path: '/a', perm: 3 }], manage: 1 })).toEqual({ storages: [{ path: '/a', perm: 'delete' }], host_paths: [], manage: true, purge: false })
  })
})
