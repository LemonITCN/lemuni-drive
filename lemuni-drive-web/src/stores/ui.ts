// 界面偏好（只存本浏览器）：文件视图方式、排序、侧栏。
import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

function load<T>(key: string, def: T): T {
  try {
    const v = localStorage.getItem(key)
    return v ? (JSON.parse(v) as T) : def
  } catch {
    return def
  }
}
function save(key: string, v: unknown) {
  try {
    localStorage.setItem(key, JSON.stringify(v))
  } catch {
    /* 忽略 */
  }
}

export type SortKey = 'name' | 'size' | 'mod_time' | 'type'

export const useUI = defineStore('ui', () => {
  const view = ref<'list' | 'grid'>(load('ld.view', 'list'))
  const sort = ref<{ key: SortKey; desc: boolean }>(load('ld.sort', { key: 'name', desc: false }))
  const drawer = ref(false)
  /** 正在管理的远程服务器（§11 管理服务器）：null 为本机。 */
  const managing = ref<{ id: number; name: string } | null>(null)
  watch(view, (v) => save('ld.view', v))
  watch(sort, (v) => save('ld.sort', v), { deep: true })
  return { view, sort, drawer, managing }
})
