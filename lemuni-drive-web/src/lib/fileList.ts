// 文件列表的排序、列定义与账号型存储（docs/design.md §3、§8）。
import type { Entry } from '@/api/types'
import { readJSON, writeJSON } from './localStore'
import { fileCategory, type FileCategory } from './filetype'
import { extOf, segments } from './path'
import type { SortKey } from './viewState'

// ---- 账号型存储（spec §6）：根目录第一层是存储桶，Entry.extra 里有 region、storage_class、created ----
export const ACCOUNT_DRIVERS = ['cos_account', 'oss_account', 's3_account']

export function isAccountDriver(driver?: string): boolean {
  return !!driver && (ACCOUNT_DRIVERS.includes(driver) || driver.endsWith('_account'))
}

/** 该目录是不是账号型存储的桶列表（存储根目录，深度为 1）。 */
export function isBucketDir(path: string, driver?: string): boolean {
  return isAccountDriver(driver) && segments(path).length === 1
}

export function extraStr(e: Entry, key: string): string {
  const v = e.extra?.[key]
  return v === undefined || v === null ? '' : String(v)
}

// ---- 排序：文件夹始终在前 ----
function timeOf(s: unknown): number {
  const v = typeof s === 'string' ? new Date(s).getTime() : 0
  return Number.isNaN(v) ? 0 : v
}

export function sortEntries(list: Entry[], key: SortKey, desc: boolean, locale = 'zh-CN'): Entry[] {
  const coll = new Intl.Collator(locale, { numeric: true, sensitivity: 'base' })
  const dir = desc ? -1 : 1
  return list.slice().sort((a, b) => {
    if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1
    let r = 0
    switch (key) {
      case 'size': r = (a.size || 0) - (b.size || 0); break
      case 'mod_time': r = timeOf(a.mod_time) - timeOf(b.mod_time); break
      case 'created': r = timeOf(a.extra?.created) - timeOf(b.extra?.created); break
      case 'kind': r = coll.compare(fileCategory(a) + extOf(a.name), fileCategory(b) + extOf(b.name)); break
      case 'path': r = coll.compare(a.path, b.path); break
      case 'region': r = coll.compare(extraStr(a, 'region'), extraStr(b, 'region')); break
      case 'storage_class': r = coll.compare(extraStr(a, 'storage_class'), extraStr(b, 'storage_class')); break
    }
    return (r || coll.compare(a.name, b.name)) * dir
  })
}

// ---- 列表（详细）视图的列 ----
export type ColumnId = 'name' | 'mod_time' | 'size' | 'kind' | 'path' | 'hash' | 'region' | 'storage_class' | 'created'

export interface ColumnDef {
  id: ColumnId
  /** 默认宽度（像素）；名称列为弹性列，此值是最小宽度。 */
  width: number
  min: number
  align?: 'end'
  sort?: SortKey
}

export const COLUMNS: ColumnDef[] = [
  { id: 'name', width: 240, min: 160, sort: 'name' },
  { id: 'mod_time', width: 168, min: 96, sort: 'mod_time' },
  { id: 'size', width: 104, min: 72, align: 'end', sort: 'size' },
  { id: 'kind', width: 128, min: 80, sort: 'kind' },
  { id: 'path', width: 240, min: 120, sort: 'path' },
  { id: 'hash', width: 220, min: 120 },
  { id: 'region', width: 140, min: 90, sort: 'region' },
  { id: 'storage_class', width: 132, min: 90, sort: 'storage_class' },
  { id: 'created', width: 168, min: 96, sort: 'created' },
]

export function columnDef(id: ColumnId): ColumnDef {
  return COLUMNS.find((c) => c.id === id)!
}

/** 列表的场景：普通目录、搜索结果、账号型存储的桶列表。各自记住要显示哪些列。 */
export type ListContext = 'files' | 'search' | 'buckets'

export const DEFAULT_COLUMNS: Record<ListContext, ColumnId[]> = {
  files: ['name', 'mod_time', 'size', 'kind'],
  search: ['name', 'path', 'mod_time', 'size'],
  buckets: ['name', 'region', 'created'],
}

/** 各场景可选的列（右键表头时列出）。名称列总在，不能隐藏。 */
export const OPTIONAL_COLUMNS: Record<ListContext, ColumnId[]> = {
  files: ['mod_time', 'size', 'kind', 'path', 'hash'],
  search: ['path', 'mod_time', 'size', 'kind', 'hash'],
  buckets: ['region', 'storage_class', 'created'],
}

export interface ColumnPrefs {
  visible: Record<ListContext, ColumnId[]>
  widths: Partial<Record<ColumnId, number>>
}

const KEY = 'ld.columns.v1'

export function sanitizeColumns(raw: any): ColumnPrefs {
  const out: ColumnPrefs = { visible: { ...DEFAULT_COLUMNS }, widths: {} }
  for (const ctx of Object.keys(DEFAULT_COLUMNS) as ListContext[]) {
    const v = raw?.visible?.[ctx]
    if (!Array.isArray(v)) continue
    const ok = v.filter((x: unknown) => OPTIONAL_COLUMNS[ctx].includes(x as ColumnId)) as ColumnId[]
    out.visible[ctx] = ['name', ...Array.from(new Set(ok))]
  }
  if (raw?.widths && typeof raw.widths === 'object') {
    for (const c of COLUMNS) {
      const w = Number(raw.widths[c.id])
      if (Number.isFinite(w) && w > 0) out.widths[c.id] = clampWidth(c.id, w)
    }
  }
  return out
}

export function clampWidth(id: ColumnId, w: number): number {
  return Math.round(Math.max(columnDef(id).min, Math.min(640, w)))
}

export function loadColumns(): ColumnPrefs {
  return sanitizeColumns(readJSON(KEY, null))
}

export function saveColumns(p: ColumnPrefs) {
  writeJSON(KEY, p)
}

/** 显示或隐藏某列（名称列不能隐藏），保持定义里的顺序。 */
export function toggleColumn(p: ColumnPrefs, ctx: ListContext, id: ColumnId): ColumnPrefs {
  if (id === 'name' || !OPTIONAL_COLUMNS[ctx].includes(id)) return p
  const cur = new Set(p.visible[ctx])
  if (cur.has(id)) cur.delete(id)
  else cur.add(id)
  const order = ['name', ...OPTIONAL_COLUMNS[ctx]] as ColumnId[]
  return { ...p, visible: { ...p.visible, [ctx]: order.filter((c) => cur.has(c)) } }
}

/** 列表视图「种类」列的词条键：files.kinds.<分类>。 */
export function kindKey(e: Entry, bucket = false): FileCategory {
  return fileCategory(e, bucket)
}

/** 条目的第一个哈希（列表的哈希列），格式「算法:值」。 */
export function firstHash(e: Entry): string {
  const h = e.hashes
  if (!h) return ''
  const k = Object.keys(h).sort()[0]
  return k ? `${k}:${h[k]}` : ''
}
