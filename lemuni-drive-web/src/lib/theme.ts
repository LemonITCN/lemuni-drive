// 浅色 / 深色：默认跟随系统，可在设置里固定。只是本浏览器的偏好，存 localStorage。
import { ref } from 'vue'

export type ThemePref = 'system' | 'light' | 'dark'
const KEY = 'ld.theme'

function read(): ThemePref {
  try {
    const v = localStorage.getItem(KEY)
    if (v === 'light' || v === 'dark') return v
  } catch {
    /* 忽略 */
  }
  return 'system'
}

export const themePref = ref<ThemePref>(read())
let mq: MediaQueryList | null = null

function apply() {
  const dark = themePref.value === 'dark' || (themePref.value === 'system' && !!mq?.matches)
  document.documentElement.dataset.theme = dark ? 'dark' : 'light'
}

export function initTheme() {
  mq = window.matchMedia?.('(prefers-color-scheme: dark)') ?? null
  mq?.addEventListener?.('change', apply)
  apply()
}

export function setTheme(p: ThemePref) {
  themePref.value = p
  try {
    if (p === 'system') localStorage.removeItem(KEY)
    else localStorage.setItem(KEY, p)
  } catch {
    /* 忽略 */
  }
  apply()
}
