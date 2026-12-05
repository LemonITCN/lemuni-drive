// 每个目录记住自己的视图、排序与卡片大小（docs/design.md §3，按「存储 + 目录」即统一路径持久化）。
// 没记过的目录沿用最近的上级目录的设置（进子文件夹不会突然变回默认），再没有就用外观设置里的默认值。
import { readJSON, writeJSON, debounced } from './localStore'
import { clampCard, prefs, type ViewMode } from './prefs'
import { parentPath } from './path'

export type SortKey = 'name' | 'mod_time' | 'size' | 'kind' | 'path' | 'region' | 'storage_class' | 'created'

export interface DirView {
  view: ViewMode
  sort: { key: SortKey; desc: boolean }
  size: number
}

const KEY = 'ld.dirview.v1'
/** 最多记住的目录数，超出时丢掉最久没用过的。 */
export const MAX_DIRS = 400
const SORT_KEYS: SortKey[] = ['name', 'mod_time', 'size', 'kind', 'path', 'region', 'storage_class', 'created']

type Saved = Record<string, DirView & { at: number }>

let saved: Saved = load()
const persist = debounced(() => writeJSON(KEY, saved), 400)

function load(): Saved {
  const raw = readJSON<Record<string, any>>(KEY, {})
  const out: Saved = {}
  if (!raw || typeof raw !== 'object') return out
  for (const [k, v] of Object.entries(raw)) {
    if (!k.startsWith('/') || !v || typeof v !== 'object') continue
    out[k] = { ...sanitize(v), at: Number(v.at) || 0 }
  }
  return out
}

export function sanitize(v: any, def?: DirView): DirView {
  const d = def || defaults()
  return {
    view: v?.view === 'list' || v?.view === 'card' ? v.view : d.view,
    sort: {
      key: SORT_KEYS.includes(v?.sort?.key) ? v.sort.key : d.sort.key,
      desc: typeof v?.sort?.desc === 'boolean' ? v.sort.desc : d.sort.desc,
    },
    size: v?.size === undefined ? d.size : clampCard(v.size),
  }
}

export function defaults(): DirView {
  return { view: prefs.defaultView, sort: { key: 'name', desc: false }, size: prefs.defaultCardSize }
}

function key(path: string) {
  return path.toLowerCase()
}

/** 某目录的视图设置：自己的 → 最近上级的 → 默认。 */
export function getDirView(path: string): DirView {
  let p = path
  for (;;) {
    const v = saved[key(p)]
    if (v) return { view: v.view, sort: { ...v.sort }, size: v.size }
    if (p === '/') break
    p = parentPath(p)
  }
  return defaults()
}

/** 只记录这个目录（不改上级）。 */
export function setDirView(path: string, patch: Partial<DirView>) {
  const cur = getDirView(path)
  const next = sanitize({ ...cur, ...patch, sort: { ...cur.sort, ...(patch.sort || {}) } })
  saved[key(path)] = { ...next, at: Date.now() }
  const keys = Object.keys(saved)
  if (keys.length > MAX_DIRS) {
    keys.sort((a, b) => saved[a].at - saved[b].at)
    for (const k of keys.slice(0, keys.length - MAX_DIRS)) delete saved[k]
  }
  persist()
  return next
}

/** 清空全部目录记忆（外观设置里「恢复默认」）。 */
export function clearDirViews() {
  saved = {}
  persist()
  persist.flush()
}

/** 测试用：从存储重新读取。 */
export function _reloadDirViews() {
  saved = load()
}
