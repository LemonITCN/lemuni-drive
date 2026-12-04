// 中英文：词条在 zh-CN.ts 与 en.ts，结构必须一致（i18n.test.ts 校验）。
import { createI18n } from 'vue-i18n'
import { ApiError } from '@/api/client'
import zh from './zh-CN'
import en from './en'

export type Locale = 'zh-CN' | 'en'

function initialLocale(): Locale {
  try {
    const saved = localStorage.getItem('ld.locale')
    if (saved === 'en' || saved === 'zh-CN') return saved
  } catch {
    /* 忽略 */
  }
  return typeof navigator !== 'undefined' && navigator.language?.toLowerCase().startsWith('zh') ? 'zh-CN' : 'en'
}

// 词条结构很深，类型推断没有意义，统一按 any 处理
export const i18n: any = createI18n({ legacy: false, locale: initialLocale(), fallbackLocale: 'zh-CN', messages: { 'zh-CN': zh, en } as any })

export function setLocale(l: string) {
  const loc: Locale = l === 'en' ? 'en' : 'zh-CN'
  i18n.global.locale.value = loc
  document.documentElement.lang = loc
  try {
    localStorage.setItem('ld.locale', loc)
  } catch {
    /* 忽略 */
  }
}

export function isZh() {
  return i18n.global.locale.value !== 'en'
}

export function t(key: string, args?: Record<string, unknown>): string {
  return i18n.global.t(key, args || {})
}

/** 接口错误转成当前语言的提示：英文界面优先用词条，其余用服务端的中文说明。 */
export function errorText(e: unknown): string {
  if (e instanceof ApiError) {
    const key = 'errors.' + e.code
    if (!isZh() && i18n.global.te(key)) return i18n.global.t(key)
    return e.message || (i18n.global.te(key) ? i18n.global.t(key) : e.code)
  }
  if (e instanceof Error) return e.message
  return String(e)
}
