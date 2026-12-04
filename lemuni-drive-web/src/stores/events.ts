// 事件流（docs/spec.md §15.3）：SSE /api/v1/events，会话 Cookie 鉴权。
// 断线后按 1、2、4…30 秒退避重连；页面隐藏时保持连接（传输进度需要）。
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { BASE } from '@/api/client'

export const EVENT_TYPES = ['task.progress', 'task.done', 'storage.status', 'mount.status', 'upload.progress', 'server.status', 'update.available', 'fs.changed'] as const
type Handler = (data: any, type: string) => void

export const useEvents = defineStore('events', () => {
  const connected = ref(false)
  const handlers = new Map<string, Set<Handler>>()
  let es: EventSource | null = null
  let retry = 0
  let timer: ReturnType<typeof setTimeout> | null = null
  let wanted = false

  function emit(type: string, data: any) {
    handlers.get(type)?.forEach((h) => h(data, type))
    handlers.get('*')?.forEach((h) => h(data, type))
  }

  function open() {
    if (es || typeof EventSource === 'undefined') return
    es = new EventSource(BASE + '/events', { withCredentials: true })
    es.onopen = () => {
      connected.value = true
      retry = 0
    }
    es.onerror = () => {
      connected.value = false
      es?.close()
      es = null
      if (!wanted) return
      const delay = Math.min(30000, 1000 * 2 ** retry++)
      timer = setTimeout(open, delay)
    }
    for (const t of EVENT_TYPES) {
      es.addEventListener(t, (ev) => {
        let data: any = null
        try {
          data = JSON.parse((ev as MessageEvent).data)
        } catch {
          data = null
        }
        emit(t, data)
      })
    }
  }

  function start() {
    wanted = true
    open()
  }

  function stop() {
    wanted = false
    if (timer) clearTimeout(timer)
    es?.close()
    es = null
    connected.value = false
  }

  /** 订阅；返回取消函数。type 为 '*' 时收全部。 */
  function on(type: string, h: Handler): () => void {
    if (!handlers.has(type)) handlers.set(type, new Set())
    handlers.get(type)!.add(h)
    return () => handlers.get(type)?.delete(h)
  }

  return { connected, start, stop, on, emit }
})
