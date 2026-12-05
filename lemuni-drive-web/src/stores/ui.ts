// 界面状态：手机抽屉、正在管理的远程服务器。
// 视图方式、排序与卡片大小按目录记在 lib/viewState.ts，外观偏好在 lib/prefs.ts。
import { defineStore } from 'pinia'
import { ref } from 'vue'

export const useUI = defineStore('ui', () => {
  const drawer = ref(false)
  /** 正在管理的远程服务器（§11 管理服务器）：null 为本机。 */
  const managing = ref<{ id: number; name: string } | null>(null)
  return { drawer, managing }
})
