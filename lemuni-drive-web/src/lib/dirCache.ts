// 目录内容的内存缓存（docs/design.md §6）：打开读过的目录时先立即显示上次内容，后台刷新后替换。
// 只在本页面内存里，刷新页面即清空；最多 MAX 个目录，超出时丢掉最久没用的。
import type { Entry } from '@/api/types'

export interface CachedDir {
  items: Entry[]
  cursor?: string
  at: number
}

export const MAX = 200
const map = new Map<string, CachedDir>()

function k(path: string) {
  return path.toLowerCase()
}

export function getCached(path: string): CachedDir | undefined {
  const v = map.get(k(path))
  if (v) {
    // 重新插入，保持「最近使用」在最后
    map.delete(k(path))
    map.set(k(path), v)
  }
  return v
}

export function putCached(path: string, items: Entry[], cursor?: string) {
  map.delete(k(path))
  map.set(k(path), { items, cursor, at: Date.now() })
  while (map.size > MAX) map.delete(map.keys().next().value as string)
}

/** 目录有变化（上传、删除、复制完成）：丢掉该目录的缓存，下次打开时重新读。 */
export function invalidate(path: string) {
  map.delete(k(path))
}

export function clearCache() {
  map.clear()
}

export function cacheSize() {
  return map.size
}
