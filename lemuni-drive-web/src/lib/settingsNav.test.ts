import { describe, expect, it } from 'vitest'
import { MAIN_NAV, SETTINGS_ROUTES, activityNav, settingsNav } from './settingsNav'

const names = (g: ReturnType<typeof settingsNav>) => g.flatMap((x) => x.items.map((i) => i.name))

describe('导航（docs/desktop.md §6.1）', () => {
  it('侧栏活动分组只有传输、回收站、定时任务（没有「全部文件」）', () => {
    expect(MAIN_NAV.map((x) => x.name)).toEqual(['transfers', 'trash', 'jobs'])
  })
  it('有声明原生分享的存储时活动分组末尾加「我的分享」', () => {
    expect(activityNav(false).map((x) => x.name)).toEqual(['transfers', 'trash', 'jobs'])
    expect(activityNav(true).map((x) => x.name)).toEqual(['transfers', 'trash', 'jobs', 'shares'])
  })
  it('管理员在设置页里看到全部管理功能', () => {
    const g = settingsNav({ isAdmin: true, localOwner: true, hasUser: false, managing: false })
    expect(names(g)).toEqual(['settings', 'appearance', 'about', 'storages', 'mounts', 'remotes', 'server', 'users', 'tokens', 'audit'])
    for (const n of names(g)) expect(SETTINGS_ROUTES as readonly string[]).toContain(n)
  })
  it('普通用户只有通用、我的账号、关于、存储、MCP 令牌', () => {
    const g = settingsNav({ isAdmin: false, localOwner: false, hasUser: true, managing: false })
    expect(names(g)).toEqual(['settings', 'appearance', 'me', 'about', 'storages', 'tokens'])
  })
  it('管理远程服务器时不显示远程服务器项', () => {
    expect(names(settingsNav({ isAdmin: true, localOwner: true, hasUser: false, managing: true }))).not.toContain('remotes')
  })
})
