// 删除确认框（docs/spec.md §8.3「删除确认」）：先问内核每个条目进哪种回收站，再让用户选「移到回收站」或「彻底删除」。
import { reactive } from 'vue'
import type { DeleteInfo } from '@/api/types'
import { topName } from './path'

/** 用户的选择：移到回收站 / 彻底删除 / 取消（null）。 */
export type DeleteChoice = 'trash' | 'purge' | null

/** 确认框要显示的内容（纯数据，便于测试）。 */
export interface DeleteModel {
  /** 是否有「移到回收站」按钮（回收站关闭时没有）。 */
  canTrash: boolean
  /** 是否有「彻底删除」按钮（没有彻底删除权限时没有）。 */
  canPurge: boolean
  /** 回收站保留天数（0 表示未知或关闭）。 */
  days: number
  /** 是否显示「回收站由 LemuniDrive 模拟」的说明图标。 */
  emulated: boolean
  /** mixed 时用 LemuniDrive 模拟回收站的存储名（最多 3 个）。 */
  emulatedStorages: string[]
  /** 模拟回收站的存储总数（超过 3 个时用于显示「等 N 个」）。 */
  emulatedCount: number
  /** 回收站已关闭（只能彻底删除）。 */
  off: boolean
}

/** 按 delete-info 的结果算出确认框内容；info 为空（接口失败）时照样给两个按钮，不显示说明图标。 */
export function deleteModel(info: DeleteInfo | null): DeleteModel {
  if (!info) return { canTrash: true, canPurge: true, days: 0, emulated: false, emulatedStorages: [], emulatedCount: 0, off: false }
  const items = info.items || []
  const off = info.mode === 'off' || (items.length > 0 && items.every((i) => i.mode === 'off'))
  const emItems = items.filter((i) => i.mode === 'emulated')
  const names = [...new Set(emItems.map((i) => topName(i.path)).filter(Boolean))]
  return {
    canTrash: !off,
    canPurge: !!info.can_purge,
    days: off ? 0 : Math.max(0, info.days || 0),
    emulated: !off && (info.mode === 'emulated' || emItems.length > 0),
    emulatedStorages: info.mode === 'mixed' ? names.slice(0, 3) : [],
    emulatedCount: info.mode === 'mixed' ? names.length : 0,
    off,
  }
}

const state = reactive({
  open: false,
  title: '',
  model: deleteModel(null),
  /** 打开时默认焦点在「彻底删除」（Shift+Delete）。 */
  preferPurge: false,
})
let resolver: ((v: DeleteChoice) => void) | null = null

/** 弹出删除确认框，返回用户的选择。 */
export function deleteDialog(opts: { title: string; info: DeleteInfo | null; preferPurge?: boolean }): Promise<DeleteChoice> {
  resolver?.(null)
  Object.assign(state, { open: true, title: opts.title, model: deleteModel(opts.info), preferPurge: !!opts.preferPurge })
  return new Promise((res) => { resolver = res })
}

export function useDeleteDialog() {
  return {
    state,
    resolve(v: DeleteChoice) {
      state.open = false
      const r = resolver
      resolver = null
      r?.(v)
    },
  }
}
