// 标签页与分屏的状态模型（docs/design.md §4），纯函数，便于测试；pinia 仓库 stores/tabs.ts 负责持久化。
// - 每个标签有一个或两个窗格（分屏），每个窗格有自己的位置与前进 / 后退历史；
// - lastDir 按存储记住上次打开的目录：点侧栏的存储时回到那里，而不是根目录。
import { isWithin, normalizePath, topName } from './path'

export interface Pane {
  id: string
  path: string
  back: string[]
  fwd: string[]
}

export interface Tab {
  id: string
  panes: Pane[]
  /** 有焦点的窗格下标（0 或 1）。 */
  focus: number
}

export interface TabsState {
  tabs: Tab[]
  active: string
  /** 存储名（小写）→ 上次打开的目录（统一路径）。 */
  lastDir: Record<string, string>
}

export const MAX_TABS = 24
export const MAX_HISTORY = 50

let n = 0
export function uid(prefix = 'p'): string {
  n = (n + 1) % 1e6
  return `${prefix}${Date.now().toString(36)}${n.toString(36)}${Math.random().toString(36).slice(2, 6)}`
}

export function newPane(path = '/'): Pane {
  return { id: uid('p'), path, back: [], fwd: [] }
}

export function newTab(path = '/'): Tab {
  return { id: uid('t'), panes: [newPane(path)], focus: 0 }
}

export function createState(path = '/'): TabsState {
  const t = newTab(path)
  return { tabs: [t], active: t.id, lastDir: {} }
}

export function activeTab(s: TabsState): Tab {
  return s.tabs.find((t) => t.id === s.active) || s.tabs[0]
}

export function focusedPane(s: TabsState): Pane {
  const t = activeTab(s)
  return t.panes[Math.min(t.focus, t.panes.length - 1)]
}

function findPane(s: TabsState, paneId?: string): Pane {
  if (!paneId) return focusedPane(s)
  for (const t of s.tabs) for (const p of t.panes) if (p.id === paneId) return p
  return focusedPane(s)
}

function remember(s: TabsState, path: string) {
  const top = topName(path).toLowerCase()
  if (top) s.lastDir[top] = path
}

/** 窗格转到某个位置；push=false 时不记历史（刷新、地址栏同步）。 */
export function navigate(s: TabsState, path: string, opt: { pane?: string; push?: boolean } = {}): boolean {
  const p = normalizePath(path)
  if (p == null) return false
  const pane = findPane(s, opt.pane)
  if (pane.path === p) {
    remember(s, p)
    return false
  }
  if (opt.push !== false) {
    pane.back.push(pane.path)
    if (pane.back.length > MAX_HISTORY) pane.back.splice(0, pane.back.length - MAX_HISTORY)
    pane.fwd = []
  }
  pane.path = p
  remember(s, p)
  return true
}

export function goBack(s: TabsState, paneId?: string): boolean {
  const pane = findPane(s, paneId)
  const prev = pane.back.pop()
  if (prev === undefined) return false
  pane.fwd.push(pane.path)
  pane.path = prev
  remember(s, prev)
  return true
}

export function goForward(s: TabsState, paneId?: string): boolean {
  const pane = findPane(s, paneId)
  const next = pane.fwd.pop()
  if (next === undefined) return false
  pane.back.push(pane.path)
  pane.path = next
  remember(s, next)
  return true
}

/** 新标签（默认在当前标签之后打开当前位置的副本）。超过上限时不再新建，返回 null。 */
export function openTab(s: TabsState, path?: string, opt: { activate?: boolean } = {}): Tab | null {
  if (s.tabs.length >= MAX_TABS) return null
  const t = newTab(normalizePath(path ?? focusedPane(s).path) ?? '/')
  const i = s.tabs.findIndex((x) => x.id === s.active)
  s.tabs.splice(i < 0 ? s.tabs.length : i + 1, 0, t)
  if (opt.activate !== false) s.active = t.id
  remember(s, t.panes[0].path)
  return t
}

/** 关闭标签；最后一个标签不关（界面上也不显示关闭按钮）。 */
export function closeTab(s: TabsState, id: string): boolean {
  if (s.tabs.length <= 1) return false
  const i = s.tabs.findIndex((t) => t.id === id)
  if (i < 0) return false
  s.tabs.splice(i, 1)
  if (s.active === id) s.active = s.tabs[Math.min(i, s.tabs.length - 1)].id
  return true
}

export function activate(s: TabsState, id: string) {
  if (s.tabs.some((t) => t.id === id)) s.active = id
}

/** 切换到相邻标签（循环）。 */
export function cycleTab(s: TabsState, delta: number) {
  const i = s.tabs.findIndex((t) => t.id === s.active)
  const len = s.tabs.length
  s.active = s.tabs[(((i + delta) % len) + len) % len].id
}

/** 拖动排序：把 from 位置的标签放到 to 位置。 */
export function moveTab(s: TabsState, from: number, to: number) {
  if (from === to || from < 0 || from >= s.tabs.length) return
  const [t] = s.tabs.splice(from, 1)
  s.tabs.splice(Math.max(0, Math.min(to, s.tabs.length)), 0, t)
}

/** 分屏开关：一个窗格时在右边打开当前位置的副本并聚焦；两个时只留有焦点的那个。 */
export function toggleSplit(s: TabsState, tabId?: string) {
  const t = tabId ? s.tabs.find((x) => x.id === tabId) || activeTab(s) : activeTab(s)
  if (t.panes.length === 1) {
    t.panes.push(newPane(t.panes[0].path))
    t.focus = 1
  } else {
    t.panes = [t.panes[Math.min(t.focus, t.panes.length - 1)]]
    t.focus = 0
  }
}

export function focusPane(s: TabsState, paneId: string) {
  for (const t of s.tabs) {
    const i = t.panes.findIndex((p) => p.id === paneId)
    if (i >= 0) {
      t.focus = i
      return
    }
  }
}

/** 点侧栏存储时要去的位置：该存储上次打开的目录（仍在该存储里时），否则存储根目录。 */
export function storageTarget(s: TabsState, storage: string): string {
  const root = '/' + storage
  const last = s.lastDir[storage.toLowerCase()]
  return last && isWithin(last.toLowerCase(), root.toLowerCase()) ? last : root
}

/** 删掉已不存在的存储留下的记忆（存储被删除或改名后）。 */
export function forgetStorages(s: TabsState, keep: string[]) {
  const set = new Set(keep.map((x) => x.toLowerCase()))
  for (const k of Object.keys(s.lastDir)) if (!set.has(k)) delete s.lastDir[k]
}

/** 标签标题：「存储名 · 当前目录名」；在存储根目录时只有存储名；根目录为 rootLabel。 */
export function tabTitle(t: Tab, rootLabel: string, display?: (name: string) => string): string {
  const p = t.panes[Math.min(t.focus, t.panes.length - 1)].path
  const segs = p.split('/').filter(Boolean)
  if (!segs.length) return rootLabel
  const store = display ? display(segs[0]) : segs[0]
  return segs.length === 1 ? store : `${store} · ${segs[segs.length - 1]}`
}

function cleanList(v: unknown): string[] {
  if (!Array.isArray(v)) return []
  return v.filter((x): x is string => typeof x === 'string' && x !== '').map((x) => normalizePath(x)).filter((x): x is string => !!x).slice(-MAX_HISTORY)
}

/** 从 localStorage 读回的状态做校验；任何一处不对就丢掉那一部分，整体坏了返回新状态。 */
export function sanitizeState(raw: unknown, fallbackPath = '/'): TabsState {
  const r = raw as any
  if (!r || typeof r !== 'object' || !Array.isArray(r.tabs)) return createState(fallbackPath)
  const tabs: Tab[] = []
  for (const t of r.tabs.slice(0, MAX_TABS)) {
    if (!t || typeof t !== 'object' || !Array.isArray(t.panes)) continue
    const panes: Pane[] = []
    for (const p of t.panes.slice(0, 2)) {
      const path = typeof p?.path === 'string' && p.path ? normalizePath(p.path) : null
      if (!path) continue
      panes.push({ id: typeof p.id === 'string' && p.id ? p.id : uid('p'), path, back: cleanList(p.back), fwd: cleanList(p.fwd) })
    }
    if (!panes.length) continue
    tabs.push({ id: typeof t.id === 'string' && t.id ? t.id : uid('t'), panes, focus: t.focus === 1 && panes.length > 1 ? 1 : 0 })
  }
  if (!tabs.length) return createState(fallbackPath)
  const lastDir: Record<string, string> = {}
  if (r.lastDir && typeof r.lastDir === 'object') {
    for (const [k, v] of Object.entries(r.lastDir)) {
      const p = typeof v === 'string' && v ? normalizePath(v) : null
      if (p && p !== '/' && topName(p).toLowerCase() === k.toLowerCase()) lastDir[k.toLowerCase()] = p
    }
  }
  const active = tabs.some((t) => t.id === r.active) ? r.active : tabs[0].id
  return { tabs, active, lastDir }
}
