// 本浏览器的界面偏好读写：localStorage 在隐私模式、被禁用或配额满时会抛错，
// 一律吞掉并退回默认值，界面照常工作（只是不记住）。
export function readJSON<T>(key: string, def: T): T {
  try {
    const v = globalThis.localStorage?.getItem(key)
    if (v == null) return def
    const parsed = JSON.parse(v)
    return parsed == null ? def : (parsed as T)
  } catch {
    return def
  }
}

export function writeJSON(key: string, v: unknown): boolean {
  try {
    globalThis.localStorage?.setItem(key, JSON.stringify(v))
    return true
  } catch {
    return false
  }
}

/** 合并后再写入：频繁变化的状态（标签页、滚动位置）每 delay 毫秒最多写一次。 */
export function debounced(fn: () => void, delay = 300) {
  let t: ReturnType<typeof setTimeout> | null = null
  const run = () => {
    if (t) clearTimeout(t)
    t = setTimeout(() => {
      t = null
      fn()
    }, delay)
  }
  run.flush = () => {
    if (t) {
      clearTimeout(t)
      t = null
      fn()
    }
  }
  return run
}
