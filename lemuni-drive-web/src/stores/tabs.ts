// 应用内标签页与分屏（docs/design.md §4）。状态模型见 lib/tabs.ts；
// 这里负责响应式与持久化（localStorage，读写失败时照常工作，只是刷新后不恢复）。
import { defineStore } from 'pinia'
import { computed, reactive, watch } from 'vue'
import * as M from '@/lib/tabs'
import { readJSON, writeJSON, debounced } from '@/lib/localStore'

const KEY = 'ld.tabs.v1'

export const useTabs = defineStore('tabs', () => {
  const saved = readJSON<unknown>(KEY, null)
  const state = reactive<M.TabsState>(M.sanitizeState(saved))
  /** 本浏览器第一次打开（没有保存过标签）：文件页据此直接打开第一个存储。 */
  let fresh = saved == null
  const persist = debounced(() => writeJSON(KEY, state), 300)
  watch(state, persist, { deep: true })
  if (typeof window !== 'undefined') window.addEventListener('pagehide', () => persist.flush())

  const active = computed(() => M.activeTab(state))
  const focused = computed(() => M.focusedPane(state))

  return {
    state,
    /** 取一次「是否第一次打开」，之后恒为 false。 */
    takeFresh: () => {
      const f = fresh
      fresh = false
      return f
    },
    active,
    focused,
    navigate: (path: string, opt?: { pane?: string; push?: boolean }) => M.navigate(state, path, opt),
    back: (pane?: string) => M.goBack(state, pane),
    forward: (pane?: string) => M.goForward(state, pane),
    openTab: (path?: string, activate = true) => M.openTab(state, path, { activate }),
    closeTab: (id: string) => M.closeTab(state, id),
    activate: (id: string) => M.activate(state, id),
    cycle: (d: number) => M.cycleTab(state, d),
    move: (from: number, to: number) => M.moveTab(state, from, to),
    toggleSplit: () => M.toggleSplit(state),
    focusPane: (id: string) => M.focusPane(state, id),
    storageTarget: (name: string) => M.storageTarget(state, name),
    forgetStorages: (keep: string[]) => M.forgetStorages(state, keep),
  }
})
