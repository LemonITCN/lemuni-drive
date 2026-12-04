// 命令式输入框（新建文件夹、改名等）。
import { reactive } from 'vue'

const state = reactive({ open: false, title: '', label: '', value: '', okText: '', selectBase: false })
let resolver: ((v: string | null) => void) | null = null

export function promptDialog(opts: { title: string; label?: string; value?: string; okText?: string; selectBase?: boolean }): Promise<string | null> {
  resolver?.(null)
  Object.assign(state, { open: true, title: opts.title, label: opts.label || '', value: opts.value || '', okText: opts.okText || '', selectBase: !!opts.selectBase })
  return new Promise((res) => {
    resolver = res
  })
}

export function usePrompt() {
  return {
    state,
    resolve(v: string | null) {
      state.open = false
      const r = resolver
      resolver = null
      r?.(v)
    },
  }
}
