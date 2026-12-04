import { useToast } from '@/stores/toast'
import { i18n } from '@/i18n'

/** 复制文本并提示；非安全上下文（明文 HTTP）下退回 execCommand。 */
export async function copyText(text: string) {
  const toast = useToast()
  try {
    if (navigator.clipboard && window.isSecureContext) await navigator.clipboard.writeText(text)
    else {
      const ta = document.createElement('textarea')
      ta.value = text
      ta.setAttribute('readonly', '')
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      document.body.appendChild(ta)
      ta.select()
      document.execCommand('copy')
      ta.remove()
    }
    toast.success(i18n.global.t('common.copied'))
  } catch {
    toast.error(i18n.global.t('common.copyFailed'))
  }
}
