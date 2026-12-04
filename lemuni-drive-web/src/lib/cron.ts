// 5 段 cron 表达式（分 时 日 月 周）的校验与下次运行时间计算，供定时任务编辑器预览。
// 语法：* , - / 与数字；周 0~7（0 和 7 都是周日）。不支持 L W # 等扩展语法（后端 robfig/cron 标准解析器同样不支持）。

const RANGES: [number, number][] = [
  [0, 59],
  [0, 23],
  [1, 31],
  [1, 12],
  [0, 7],
]

export interface CronSpec {
  minutes: Set<number>
  hours: Set<number>
  days: Set<number>
  months: Set<number>
  weekdays: Set<number>
  dayStar: boolean
  weekStar: boolean
}

function parseField(s: string, [lo, hi]: [number, number]): Set<number> | null {
  const out = new Set<number>()
  for (const part of s.split(',')) {
    const m = /^(\*|\d+(?:-\d+)?)(?:\/(\d+))?$/.exec(part)
    if (!m) return null
    let a = lo
    let b = hi
    if (m[1] !== '*') {
      const [x, y] = m[1].split('-').map(Number)
      a = x
      b = y === undefined ? (m[2] ? hi : x) : y
    }
    const step = m[2] ? Number(m[2]) : 1
    if (a < lo || b > hi || a > b || step < 1) return null
    for (let v = a; v <= b; v += step) out.add(v)
  }
  return out
}

export function parseCron(expr: string): CronSpec | null {
  const f = expr.trim().split(/\s+/)
  if (f.length !== 5) return null
  const sets = f.map((x, i) => parseField(x, RANGES[i]))
  if (sets.some((s) => !s)) return null
  const weekdays = sets[4]!
  if (weekdays.has(7)) weekdays.add(0)
  return {
    minutes: sets[0]!,
    hours: sets[1]!,
    days: sets[2]!,
    months: sets[3]!,
    weekdays,
    dayStar: f[2] === '*',
    weekStar: f[4] === '*',
  }
}

function dayMatches(c: CronSpec, d: Date) {
  const dom = c.days.has(d.getDate())
  const dow = c.weekdays.has(d.getDay())
  // 与标准 cron 一致：日与周都限定时满足其一即可
  if (!c.dayStar && !c.weekStar) return dom || dow
  if (!c.dayStar) return dom
  if (!c.weekStar) return dow
  return true
}

/** 计算 from 之后的 n 次运行时间（本地时区）。最多向后找 5 年。 */
export function nextRuns(expr: string, n = 3, from = new Date()): Date[] {
  const c = parseCron(expr)
  if (!c) return []
  const out: Date[] = []
  const d = new Date(from.getTime())
  d.setSeconds(0, 0)
  d.setMinutes(d.getMinutes() + 1)
  const limit = from.getTime() + 5 * 366 * 86400000
  while (out.length < n && d.getTime() < limit) {
    if (!c.months.has(d.getMonth() + 1)) {
      d.setMonth(d.getMonth() + 1, 1)
      d.setHours(0, 0, 0, 0)
      continue
    }
    if (!dayMatches(c, d)) {
      d.setDate(d.getDate() + 1)
      d.setHours(0, 0, 0, 0)
      continue
    }
    if (!c.hours.has(d.getHours())) {
      d.setHours(d.getHours() + 1, 0, 0, 0)
      continue
    }
    if (!c.minutes.has(d.getMinutes())) {
      d.setMinutes(d.getMinutes() + 1, 0, 0)
      continue
    }
    out.push(new Date(d.getTime()))
    d.setMinutes(d.getMinutes() + 1, 0, 0)
  }
  return out
}

export const CRON_PRESETS = [
  { key: 'hourly', expr: '0 * * * *' },
  { key: 'daily2', expr: '0 2 * * *' },
  { key: 'weekdays9', expr: '0 9 * * 1-5' },
  { key: 'weekly', expr: '0 3 * * 0' },
  { key: 'monthly', expr: '0 4 1 * *' },
  { key: 'every15', expr: '*/15 * * * *' },
]
