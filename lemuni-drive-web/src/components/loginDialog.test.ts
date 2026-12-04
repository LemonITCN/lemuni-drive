import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { i18n, setLocale } from '@/i18n'
import { Api } from '@/api/endpoints'
import StorageLoginDialog from './StorageLoginDialog.vue'

afterEach(() => vi.restoreAllMocks())

describe('StorageLoginDialog 遇到 webview 步骤', () => {
  it('提示改用客户端或别的方式，不轮询', async () => {
    setLocale('zh-CN')
    vi.spyOn(Api, 'loginStart').mockResolvedValue({
      session: 's1',
      step: { kind: 'webview', webview: { url: 'https://passport.example/login', cookie_domains: ['example'] }, message: '请登录' },
    } as any)
    const poll = vi.spyOn(Api, 'loginPoll').mockResolvedValue({ kind: 'done' } as any)
    const w = mount(StorageLoginDialog, {
      props: { open: true, driver: 'baidu', config: { login_mode: 'web_login' } },
      global: { plugins: [i18n, createPinia()] },
      attachTo: document.body,
    })
    await flushPromises()
    expect(document.body.textContent).toContain('LemuniDrive 电脑或手机客户端')
    // 不把登录页地址当链接给浏览器打开
    expect(document.body.innerHTML).not.toContain('passport.example')
    await new Promise((r) => setTimeout(r, 50))
    expect(poll).not.toHaveBeenCalled()
    w.unmount()
  })
})

describe('StorageLoginDialog 已保存为内嵌登录页方式的存储', () => {
  it('不发起登录，给出专门提示，并可改用其他方式', async () => {
    setLocale('zh-CN')
    const start = vi.spyOn(Api, 'loginStart').mockResolvedValue({ session: 's1', step: { kind: 'qrcode' } } as any)
    const w = mount(StorageLoginDialog, {
      props: { open: true, storageId: 5, webviewSaved: 'bd' },
      global: { plugins: [i18n, createPinia()] },
      attachTo: document.body,
    })
    await flushPromises()
    expect(start).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('「bd」保存的登录方式是官方登录页')
    const btn = Array.from(document.body.querySelectorAll('button')).find((b) => b.textContent?.includes('改用其他登录方式'))
    expect(btn).toBeTruthy()
    btn!.click()
    await flushPromises()
    expect(w.emitted('switchMode')).toBeTruthy()
    expect(w.emitted('update:open')?.at(-1)).toEqual([false])
    w.unmount()
  })
})
