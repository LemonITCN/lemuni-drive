// 数字、时间的显示格式。
import { i18n } from '@/i18n'

const UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']

export function formatSize(n: number | null | undefined): string {
  if (n == null || n < 0 || !Number.isFinite(n)) return '—'
  if (n < 1024) return `${n} B`
  let i = 0
  let v = n
  while (v >= 1024 && i < UNITS.length - 1) {
    v /= 1024
    i++
  }
  return `${v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(2)} ${UNITS[i]}`
}

export function formatSpeed(n: number | null | undefined): string {
  if (!n || n <= 0) return ''
  return formatSize(n) + '/s'
}

function locale() {
  return i18n.global.locale.value === 'en' ? 'en-US' : 'zh-CN'
}

export function formatTime(s: string | null | undefined): string {
  if (!s) return '—'
  const d = new Date(s)
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 1980) return '—'
  const now = new Date()
  const sameDay = d.toDateString() === now.toDateString()
  if (sameDay) return d.toLocaleTimeString(locale(), { hour: '2-digit', minute: '2-digit' })
  const sameYear = d.getFullYear() === now.getFullYear()
  return d.toLocaleString(locale(), { year: sameYear ? undefined : 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
}

export function formatFullTime(s: string | null | undefined): string {
  if (!s) return '—'
  const d = new Date(s)
  if (Number.isNaN(d.getTime())) return '—'
  return d.toLocaleString(locale())
}

export function percent(done: number, total: number): number {
  if (!total || total <= 0) return 0
  return Math.max(0, Math.min(100, Math.round((done / total) * 100)))
}

/**
 * 交互授权的轮询间隔（vfs.AuthStep.PollAfter）。Go 的 time.Duration 序列化为纳秒；
 * 兼容服务端给秒或毫秒：按数量级判断，并夹在 1~10 秒。
 */
export function pollDelayMs(v: number | undefined | null): number {
  let ms = 2000
  if (typeof v === 'number' && v > 0) {
    if (v >= 1e6) ms = v / 1e6
    else if (v >= 100) ms = v
    else ms = v * 1000
  }
  return Math.max(1000, Math.min(10000, Math.round(ms)))
}
