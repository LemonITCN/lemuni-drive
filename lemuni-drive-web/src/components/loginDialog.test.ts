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

describe('StorageLoginDialog 粘贴 / 授权码步骤', () => {
  it('input 步骤带 url 时显示「打开授权页」，粘贴框在登录步骤里，完成后带上账号', async () => {
    setLocale('zh-CN')
    vi.spyOn(Api, 'loginStart').mockResolvedValue({
      session: 's2',
      step: { kind: 'input', url: 'https://login.example.com/authorize?x=1', message: '粘贴回调地址', fields: [{ key: 'code', label: '授权码', label_en: 'Code', type: 'text', required: true, from_auth: true, help: '授权后地址栏里的完整地址。', help_en: 'The full address after authorizing.' }] },
    } as any)
    const poll = vi.spyOn(Api, 'loginPoll').mockResolvedValue({ kind: 'done', account: 'alice' } as any)
    const w = mount(StorageLoginDialog, {
      props: { open: true, driver: 'onedrive', config: { login_mode: 'auth_code' } },
      global: { plugins: [i18n, createPinia()] },
      attachTo: document.body,
    })
    await flushPromises()
    const a = document.body.querySelector('[data-open-auth]') as HTMLAnchorElement
    expect(a.getAttribute('href')).toBe('https://login.example.com/authorize?x=1')
    expect(a.textContent).toContain('打开授权页面')
    const input = document.body.querySelector('[data-field="code"] input') as HTMLInputElement
    input.value = 'https://cb/?code=1'
    input.dispatchEvent(new Event('input'))
    ;(document.body.querySelector('form.inputs') as HTMLFormElement).dispatchEvent(new Event('submit'))
    await flushPromises()
    expect(poll).toHaveBeenCalledWith(null, 's2', { code: 'https://cb/?code=1' })
    expect(document.body.textContent).toContain('已登录：alice')
    const done = w.emitted('done')?.[0] as any[]
    expect(done[0]).toBe('s2')
    expect(done[1].account).toBe('alice')
    w.unmount()
  })
})
