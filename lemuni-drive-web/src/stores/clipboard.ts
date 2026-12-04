// 应用内剪贴板（docs/design.md §7）：Ctrl+C / Ctrl+X 记下条目，Ctrl+V 粘贴到当前目录时调 /fs/copy 或 /fs/move。
// 浏览器拿不到「延迟提供的文件」，不能把存储里的文件放进系统剪贴板；系统 → 存储方向走 paste 事件里的文件上传。
import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { Entry } from '@/api/types'

export const useClipboard = defineStore('clipboard', () => {
  const mode = ref<'copy' | 'cut'>('copy')
  const items = ref<Entry[]>([])

  function set(m: 'copy' | 'cut', list: Entry[]) {
    mode.value = m
    items.value = list.slice()
  }
  function clear() {
    items.value = []
  }
  function isCut(path: string) {
    return mode.value === 'cut' && items.value.some((e) => e.path === path)
  }
  return { mode, items, set, clear, isCut }
})
