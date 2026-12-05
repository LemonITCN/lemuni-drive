// 标签页与分屏的状态模型（docs/design.md §4）。
import { describe, expect, it } from 'vitest'
import * as M from './tabs'

describe('标签页', () => {
  it('窗格导航记历史，后退 / 前进', () => {
    const s = M.createState('/a')
    M.navigate(s, '/a/b')
    M.navigate(s, '/a/b/c')
    expect(M.focusedPane(s).path).toBe('/a/b/c')
    expect(M.goBack(s)).toBe(true)
    expect(M.focusedPane(s).path).toBe('/a/b')
    expect(M.goForward(s)).toBe(true)
    expect(M.focusedPane(s).path).toBe('/a/b/c')
    expect(M.goForward(s)).toBe(false)
    // 新位置清空前进历史
    M.goBack(s)
    M.navigate(s, '/a/x')
    expect(M.focusedPane(s).fwd).toEqual([])
  })

  it('不合法的路径不导航，同一位置不记历史', () => {
    const s = M.createState('/a')
    expect(M.navigate(s, '/a/../b')).toBe(false)
    expect(M.navigate(s, '/a/')).toBe(false)
    expect(M.focusedPane(s).back).toEqual([])
  })

  it('按存储记住上次目录，点存储回到那里而不是根目录', () => {
    const s = M.createState('/')
    M.navigate(s, '/Baidu/资料/2026')
    M.navigate(s, '/oss/releases')
    expect(M.storageTarget(s, 'baidu')).toBe('/Baidu/资料/2026')
    expect(M.storageTarget(s, 'oss')).toBe('/oss/releases')
    expect(M.storageTarget(s, 'nas')).toBe('/nas')
    M.forgetStorages(s, ['oss'])
    expect(M.storageTarget(s, 'Baidu')).toBe('/Baidu')
  })

  it('新标签打开当前位置的副本并插在当前标签之后；最后一个标签不能关', () => {
    const s = M.createState('/a')
    const first = s.active
    const t2 = M.openTab(s)!
    expect(t2.panes[0].path).toBe('/a')
    expect(s.active).toBe(t2.id)
    M.activate(s, first)
    const t3 = M.openTab(s, '/b')!
    expect(s.tabs.map((t) => t.id)).toEqual([first, t3.id, t2.id])
    expect(M.closeTab(s, t3.id)).toBe(true)
    expect(s.active).toBe(t2.id)
    M.closeTab(s, t2.id)
    expect(M.closeTab(s, first)).toBe(false)
    expect(s.tabs).toHaveLength(1)
  })

  it('标签循环切换与拖动排序', () => {
    const s = M.createState('/a')
    const ids = [s.active, M.openTab(s, '/b')!.id, M.openTab(s, '/c')!.id]
    M.cycleTab(s, 1)
    expect(s.active).toBe(ids[0])
    M.cycleTab(s, -1)
    expect(s.active).toBe(ids[2])
    M.moveTab(s, 2, 0)
    expect(s.tabs.map((t) => t.id)).toEqual([ids[2], ids[0], ids[1]])
  })

  it('分屏：打开时右侧为副本并聚焦，关闭时留下有焦点的窗格；每个窗格独立位置', () => {
    const s = M.createState('/a')
    M.toggleSplit(s)
    const t = M.activeTab(s)
    expect(t.panes).toHaveLength(2)
    expect(t.focus).toBe(1)
    M.navigate(s, '/b')
    expect(t.panes[0].path).toBe('/a')
    expect(t.panes[1].path).toBe('/b')
    M.navigate(s, '/a/sub', { pane: t.panes[0].id })
    expect(t.panes[0].path).toBe('/a/sub')
    M.focusPane(s, t.panes[0].id)
    expect(t.focus).toBe(0)
    M.toggleSplit(s)
    expect(t.panes.map((p) => p.path)).toEqual(['/a/sub'])
  })

  it('标题为「存储名 · 当前目录名」', () => {
    const s = M.createState('/oss/releases/v1')
    expect(M.tabTitle(M.activeTab(s), '存储')).toBe('oss · v1')
    M.navigate(s, '/oss')
    expect(M.tabTitle(M.activeTab(s), '存储')).toBe('oss')
    M.navigate(s, '/')
    expect(M.tabTitle(M.activeTab(s), '存储')).toBe('存储')
  })

  it('从存储读回的状态逐项校验，坏数据丢掉', () => {
    expect(M.sanitizeState(null).tabs).toHaveLength(1)
    expect(M.sanitizeState('x').tabs).toHaveLength(1)
    const s = M.sanitizeState({
      active: 'nope',
      tabs: [
        { id: 't1', focus: 1, panes: [{ id: 'p1', path: '/a', back: ['/x', 3, '/../y'], fwd: [] }, { id: 'p2', path: '/b' }, { path: '/c' }] },
        { id: 't2', panes: [{ path: '/bad/../x' }] },
        { id: 't3', panes: 'x' },
      ],
      lastDir: { a: '/a/b', b: '/x/y', c: 42 },
    })
    expect(s.tabs).toHaveLength(1)
    expect(s.tabs[0].panes.map((p) => p.path)).toEqual(['/a', '/b'])
    expect(s.tabs[0].panes[0].back).toEqual(['/x'])
    expect(s.tabs[0].focus).toBe(1)
    expect(s.active).toBe('t1')
    expect(s.lastDir).toEqual({ a: '/a/b' })
  })
})
