// 粘贴 / 拖放时的同名冲突（docs/design.md §7）：询问「替换 / 保留两者 / 跳过」，可勾选「对其余项同样处理」。
import { reactive } from 'vue'
import { ApiError } from '@/api/client'
import type { Conflict } from '@/api/types'

export type ConflictChoice = 'overwrite' | 'rename' | 'skip' | 'cancel'

const state = reactive({ open: false, name: '', dir: '', rest: 0, applyRest: false })
let resolver: ((v: { choice: ConflictChoice; all: boolean }) => void) | null = null

export function askConflict(o: { name: string; dir: string; rest: number }): Promise<{ choice: ConflictChoice; all: boolean }> {
  resolver?.({ choice: 'cancel', all: false })
  Object.assign(state, { open: true, name: o.name, dir: o.dir, rest: o.rest, applyRest: false })
  return new Promise((res) => (resolver = res))
}

export function useConflict() {
  return {
    state,
    resolve(choice: ConflictChoice) {
      state.open = false
      const r = resolver
      resolver = null
      r?.({ choice, all: state.applyRest })
    },
  }
}

/** 接口返回的是不是「目标已存在」。 */
export function isExistsError(e: unknown): boolean {
  return e instanceof ApiError && (e.status === 409 || ['already_exists', 'exists', 'conflict'].includes(e.code))
}

/**
 * 逐项执行复制 / 移动：先按 error 试，遇到同名再询问；勾了「对其余项同样处理」后不再问。
 * 返回各项结果，调用方据此提示「已开始复制 N 项」。
 */
export async function runWithConflicts<T>(
  items: { name: string; dir: string; run: (c: Conflict) => Promise<T> }[],
  ask: typeof askConflict = askConflict,
): Promise<{ done: T[]; skipped: number; failed: { name: string; error: unknown }[]; canceled: boolean }> {
  const done: T[] = []
  const failed: { name: string; error: unknown }[] = []
  let skipped = 0
  let remembered: Conflict | null = null
  for (let i = 0; i < items.length; i++) {
    const it = items[i]
    try {
      done.push(await it.run(remembered ?? 'error'))
    } catch (e) {
      if (!isExistsError(e) || remembered) {
        failed.push({ name: it.name, error: e })
        continue
      }
      const r = await ask({ name: it.name, dir: it.dir, rest: items.length - i - 1 })
      if (r.choice === 'cancel') return { done, skipped: skipped + items.length - i, failed, canceled: true }
      if (r.all) remembered = r.choice
      if (r.choice === 'skip') {
        skipped++
        continue
      }
      try {
        done.push(await it.run(r.choice))
      } catch (e2) {
        failed.push({ name: it.name, error: e2 })
      }
    }
  }
  return { done, skipped, failed, canceled: false }
}
