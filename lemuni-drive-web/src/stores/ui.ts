// 界面状态：手机抽屉、正在管理的远程服务器、「打开分享链接」对话框。
// 视图方式、排序与卡片大小按目录记在 lib/viewState.ts，外观偏好在 lib/prefs.ts。
import { defineStore } from 'pinia'
import { ref } from 'vue'

export const useUI = defineStore('ui', () => {
  const drawer = ref(false)
  /** 正在管理的远程服务器（§11 管理服务器）：null 为本机。 */
  const managing = ref<{ id: number; name: string } | null>(null)
  /** 「打开分享链接」对话框（docs/spec.md §8.4）：text 是预填的文本（粘贴进来的链接）。全局一个，挂在 AppShell。 */
  const share = ref<{ open: boolean; text: string; seq: number }>({ open: false, text: '', seq: 0 })
  function openShare(text = '') {
    share.value = { open: true, text, seq: share.value.seq + 1 }
  }
  return { drawer, managing, share, openShare }
})
