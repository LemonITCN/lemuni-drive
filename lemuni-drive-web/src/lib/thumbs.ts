// 缩略图（docs/spec.md §15.6）：卡片先用 /fs/thumb（small），失败再按原来的办法（小图片直接取原文件），再不行显示类型图形。
// 网页端是 Cookie 会话，<img> 直接请求接口地址即可（远程管理时经本机转发，也由 Cookie 认证）。
// 浏览器同一主机并发连接有限，缩略图同时最多请求 THUMB_CONCURRENCY 张，其余排队，免得挡住列目录等接口请求。
import type { Entry } from '@/api/types'
import { previewKind } from './filetype'

export const THUMB_CONCURRENCY = 4

let active = 0
const waiting: Array<() => void> = []

/** 申请一个请求名额；返回的函数释放名额（可重复调用）。signal 取消时不再占位。 */
export function acquireThumbSlot(signal?: AbortSignal): Promise<() => void> {
  return new Promise((resolve, reject) => {
    const grant = () => {
      active++
      let done = false
      resolve(() => {
        if (done) return
        done = true
        active--
        const next = waiting.shift()
        if (next) next()
      })
    }
    if (active < THUMB_CONCURRENCY) return grant()
    const fn = () => {
      signal?.removeEventListener('abort', onAbort)
      grant()
    }
    const onAbort = () => {
      const i = waiting.indexOf(fn)
      if (i >= 0) waiting.splice(i, 1)
      reject(new DOMException('已取消', 'AbortError'))
    }
    signal?.addEventListener('abort', onAbort, { once: true })
    waiting.push(fn)
  })
}

/** 测试用：当前占用与排队数。 */
export function thumbSlotStats() {
  return { active, waiting: waiting.length }
}

/** 哪些文件值得请求服务端缩略图：图片与视频（网盘的视频封面）。 */
export function wantsServerThumb(e: Pick<Entry, 'name' | 'mime' | 'is_dir'>): boolean {
  if (e.is_dir) return false
  const k = previewKind(e)
  return k === 'image' || k === 'video'
}

/** 缓存键：路径 + 修改时间 + 大小（文件变了就重新请求）。 */
export function thumbKey(e: Pick<Entry, 'path' | 'mod_time' | 'size'>): string {
  return `${e.path}\n${e.mod_time || ''}\n${e.size || 0}`
}

// 本次页面里已知没有服务端缩略图的文件（404 not_supported 等），翻回来不再请求；上限防止无限增长。
const NO_THUMB_MAX = 5000
const noThumb = new Set<string>()
export function markNoThumb(key: string) {
  if (noThumb.size >= NO_THUMB_MAX) noThumb.delete(noThumb.values().next().value as string)
  noThumb.add(key)
}
export function knownNoThumb(key: string): boolean {
  return noThumb.has(key)
}
