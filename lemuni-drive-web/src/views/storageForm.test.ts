// 存储表单（docs/desktop.md §6.1.1、docs/drivers.md §3.3）：登录按钮紧跟登录方式、状态显示账号、from_auth 字段不画、「i」有内容。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { defineComponent, h } from 'vue'
import { i18n, setLocale } from '@/i18n'
import { Api } from '@/api/endpoints'
import type { DriverInfo, StorageInfo } from '@/api/types'
import StoragesView from './StoragesView.vue'

// 与百度网盘驱动同构的声明（字段规则见 docs/drivers.md §3.3）
const baidu: DriverInfo = {
  id: 'baidu', name: '百度网盘', name_en: 'Baidu Netdisk', group: 'netdisk', network: true, icon: 'baidu', account_field: 'username',
  auth: { modes: ['web_qrcode', 'web_login', 'paste_cookie', 'openapi_device'], mode_field: 'login_mode', webview_modes: ['web_login'] },
  fields: [
    { key: 'login_mode', label: '登录方式', label_en: 'Sign-in method', type: 'select', default: 'web_qrcode', required: true,
      options: [
        { value: 'web_qrcode', label: '网页扫码登录', label_en: 'Scan QR code (web)' },
        { value: 'web_login', label: '百度官方登录页', label_en: 'Baidu sign-in page' },
        { value: 'paste_cookie', label: '粘贴 Cookie', label_en: 'Paste cookie' },
        { value: 'openapi_device', label: '开放平台设备码', label_en: 'Open platform device code' },
      ],
      help: '网页扫码登录：用百度网盘 App 扫码。', help_en: 'QR login uses the web endpoints.' },
    { key: 'cookie', label: '登录 Cookie', label_en: 'Cookie', type: 'textarea', secret: true, from_auth: true, show_if: { login_mode: ['web_qrcode', 'web_login', 'paste_cookie'] }, help: '登录后自动填写。', help_en: 'Filled in after sign-in.' },
    { key: 'username', label: '百度账号', label_en: 'Account', type: 'text', from_auth: true, show_if: { login_mode: ['web_qrcode', 'web_login', 'paste_cookie'] }, help: '登录后自动填写。', help_en: 'Filled in after sign-in.' },
    { key: 'app_key', label: 'AppKey', label_en: 'AppKey', type: 'text', show_if: { login_mode: 'openapi_device' }, help: '开放平台应用的 AppKey。', help_en: 'AppKey of your app.' },
    { key: 'root_path', label: '根目录', label_en: 'Root folder', type: 'path', default: '/' },
  ],
}

function storage(over: Partial<StorageInfo>): StorageInfo {
  return { id: 3, name: 'bd', driver: 'baidu', config: { login_mode: 'web_qrcode', cookie: { set: true }, username: 'bob', root_path: '/' }, owner_id: 1, read_only: false,
    hidden_from_ai: false, disabled: false, status: 'ok', my_perm: 'manage', created: '', updated: '', ...over }
}

async function mountView(items: StorageInfo[], query: Record<string, string>) {
  vi.spyOn(Api, 'storages').mockResolvedValue(items)
  vi.spyOn(Api, 'drivers').mockResolvedValue([baidu])
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/settings/storages', name: 'storages', component: StoragesView },
    { path: '/files/:path(.*)*', name: 'files', component: defineComponent({ render: () => h('div') }) },
  ] })
  await router.push({ name: 'storages', query })
  await router.isReady()
  const pinia = createPinia()
  setActivePinia(pinia)
  const w = mount(defineComponent({ render: () => h('div', [h(StoragesView)]) }), { global: { plugins: [i18n, pinia, router] }, attachTo: document.body })
  await flushPromises()
  return w
}

const q = (sel: string) => document.body.querySelector(sel) as HTMLElement | null
const text = (sel: string) => (q(sel)?.textContent || '').trim()

beforeEach(() => setLocale('zh-CN'))
afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

describe('添加存储表单', () => {
  it('登录按钮在登录方式下拉同一行，文字随方式变化；不画 Cookie / 账号输入框；Web 不显示官方登录页方式', async () => {
    const w = await mountView([], { add: '1' })
    const card = Array.from(document.body.querySelectorAll('.dcard')).find((b) => b.textContent?.includes('百度网盘')) as HTMLElement
    card.click()
    await flushPromises()

    const row = q('[data-field="login_mode"] .authrow')!
    expect(row.querySelector('select')).toBeTruthy()
    expect(row.querySelector('[data-login-btn]')?.textContent?.trim()).toBe('扫码登录')
    expect(row.querySelector('[data-auth-state]')?.textContent?.trim()).toBe('未登录')
    expect(q('[data-field="cookie"]')).toBeNull()
    expect(q('[data-field="username"]')).toBeNull()
    const opts = Array.from(row.querySelectorAll('option')).map((o) => o.getAttribute('value'))
    expect(opts).toEqual(['web_qrcode', 'paste_cookie', 'openapi_device'])

    const sel = row.querySelector('select') as HTMLSelectElement
    sel.value = 'paste_cookie'
    sel.dispatchEvent(new Event('change'))
    await flushPromises()
    expect(text('[data-field="login_mode"] [data-login-btn]')).toBe('粘贴 Cookie')
    sel.value = 'openapi_device'
    sel.dispatchEvent(new Event('change'))
    await flushPromises()
    expect(text('[data-field="login_mode"] [data-login-btn]')).toBe('设备码授权')
    expect(q('[data-field="app_key"]')).toBeTruthy()
    w.unmount()
  })

  it('登录完成后状态显示「已登录：<账号>」', async () => {
    const w = await mountView([], { add: '1' })
    ;(Array.from(document.body.querySelectorAll('.dcard')).find((b) => b.textContent?.includes('百度网盘')) as HTMLElement).click()
    await flushPromises()
    const start = vi.spyOn(Api, 'loginStart').mockResolvedValue({ session: 's9', step: { kind: 'done', account: 'alice' } } as any)
    q('[data-field="login_mode"] [data-login-btn]')!.click()
    await flushPromises()
    expect(start).toHaveBeenCalledWith(null, 'baidu', expect.objectContaining({ login_mode: 'web_qrcode' }))
    expect(text('[data-field="login_mode"] [data-auth-state]')).toBe('已登录：alice')
    w.unmount()
  })

  it('字段的「i」弹出该字段的说明，没有说明的字段不显示「i」', async () => {
    const w = await mountView([], { add: '1' })
    ;(Array.from(document.body.querySelectorAll('.dcard')).find((b) => b.textContent?.includes('百度网盘')) as HTMLElement).click()
    await flushPromises()
    expect(q('[data-field="root_path"] .info-trigger')).toBeNull()
    const trig = q('[data-field="login_mode"] .info-trigger')!
    trig.click()
    await flushPromises()
    const pop = q('.info-pop')
    expect(pop?.textContent?.trim()).toBe('网页扫码登录：用百度网盘 App 扫码。')
    w.unmount()
  })
})

describe('编辑存储表单', () => {
  it('已登录时显示已保存的账号', async () => {
    const w = await mountView([storage({})], { edit: 'bd' })
    expect(text('[data-field="login_mode"] [data-auth-state]')).toBe('已登录：bob')
    expect(text('[data-field="login_mode"] [data-login-btn]')).toBe('扫码登录')
    expect(q('[data-field="username"]')).toBeNull()
    w.unmount()
  })

  it('登录失效时显示「需要重新登录」；改了登录方式后不必保存，直接带上未保存的配置登录', async () => {
    const w = await mountView([storage({ status: 'auth_expired' })], { edit: 'bd' })
    expect(text('[data-field="login_mode"] [data-auth-state]')).toBe('需要重新登录')
    const sel = q('[data-field="login_mode"] select') as HTMLSelectElement
    sel.value = 'paste_cookie'
    sel.dispatchEvent(new Event('change'))
    await flushPromises()
    expect(text('[data-field="login_mode"] [data-auth-state]')).toBe('未登录')
    const btn = q('[data-field="login_mode"] [data-login-btn]') as HTMLButtonElement
    expect(btn.disabled).toBe(false)
    expect(btn.textContent?.trim()).toBe('粘贴 Cookie')
    const start = vi.spyOn(Api, 'loginStart').mockResolvedValue({ session: 's1', step: { kind: 'input', fields: [] } })
    btn.click()
    await flushPromises()
    expect(start).toHaveBeenCalled()
    const [id, , config] = start.mock.calls[0]
    expect(id).toBe(3)
    expect(config).toMatchObject({ login_mode: 'paste_cookie' })
    w.unmount()
  })

  it('内核给了 mode_actions 时按它决定按钮文字', async () => {
    const orig = baidu.auth
    baidu.auth = { ...orig!, mode_actions: { web_qrcode: 'paste_token' } }
    try {
      const w = await mountView([storage({})], { edit: 'bd' })
      expect(text('[data-field="login_mode"] [data-login-btn]')).toBe('粘贴令牌')
      w.unmount()
    } finally {
      baidu.auth = orig
    }
  })
})
