import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { i18n, setLocale } from '@/i18n'
import { Api } from '@/api/endpoints'
import OAuthConsentView from './OAuthConsentView.vue'

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const query = '?response_type=code&client_id=lmdc_x&redirect_uri=http%3A%2F%2F127.0.0.1%3A3333%2Fcb&state=s1&code_challenge=' + 'a'.repeat(43) + '&code_challenge_method=S256&scope=mcp'

async function mountAt(path: string) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/connect/authorize', component: OAuthConsentView }, { path: '/', component: { template: '<div />' } }],
  })
  await router.push(path)
  await router.isReady()
  const w = mount(OAuthConsentView, { global: { plugins: [i18n, createPinia(), router] }, attachTo: document.body })
  await flushPromises()
  return w
}

describe('MCP OAuth 授权页', () => {
  it('显示客户端并提交勾选的授权范围', async () => {
    setLocale('zh-CN')
    const info = vi.spyOn(Api, 'oauthInfo').mockResolvedValue({ ok: true, client_id: 'lmdc_x', client_name: 'Claude', username: 'alice', can_host: false, redirect_host: 'http://127.0.0.1:3333' })
    const consent = vi.spyOn(Api, 'oauthConsent').mockResolvedValue({ redirect: 'http://127.0.0.1:3333/cb?code=c&state=s1' })
    const assign = vi.fn()
    vi.stubGlobal('location', { ...window.location, assign })
    const w = await mountAt('/connect/authorize' + query)
    expect(info).toHaveBeenCalledWith(expect.objectContaining({ client_id: 'lmdc_x', state: 's1', code_challenge_method: 'S256' }))
    expect(w.text()).toContain('授权 Claude')
    expect(w.text()).toContain('alice')
    // 普通账号不显示本机文件
    expect(w.text()).not.toContain('本机文件')
    const btn = w.findAll('button').find((b) => b.text() === '授权')!
    await btn.trigger('click')
    await flushPromises()
    expect(consent).toHaveBeenCalledTimes(1)
    const [q, grant] = consent.mock.calls[0]
    expect(q.redirect_uri).toBe('http://127.0.0.1:3333/cb')
    expect(grant).toEqual({ storages: [{ path: '/', perm: 'read' }], host_paths: [], manage: false, purge: false })
    expect(assign).toHaveBeenCalledWith('http://127.0.0.1:3333/cb?code=c&state=s1')
    w.unmount()
  })

  it('拒绝时不带授权范围', async () => {
    setLocale('zh-CN')
    vi.spyOn(Api, 'oauthInfo').mockResolvedValue({ ok: true, client_id: 'lmdc_x', client_name: 'Claude', username: 'alice', can_host: true })
    const consent = vi.spyOn(Api, 'oauthConsent').mockResolvedValue({ redirect: 'http://127.0.0.1:3333/cb?error=access_denied' })
    vi.stubGlobal('location', { ...window.location, assign: vi.fn() })
    const w = await mountAt('/connect/authorize' + query)
    expect(w.text()).toContain('本机文件')
    await w.findAll('button').find((b) => b.text() === '拒绝')!.trigger('click')
    await flushPromises()
    expect(consent.mock.calls[0][1]).toBeNull()
    w.unmount()
  })

  it('请求无效时显示原因并可返回应用', async () => {
    setLocale('zh-CN')
    vi.spyOn(Api, 'oauthInfo').mockResolvedValue({ ok: false, error: 'invalid_request', error_description: '必须使用 PKCE', redirect: 'http://127.0.0.1:3333/cb?error=invalid_request' })
    const w = await mountAt('/connect/authorize' + query)
    expect(w.text()).toContain('授权请求无效')
    expect(w.text()).toContain('必须使用 PKCE')
    expect(w.text()).toContain('返回应用')
    w.unmount()
  })

  it('缺少参数时不请求后端', async () => {
    setLocale('zh-CN')
    const info = vi.spyOn(Api, 'oauthInfo')
    const w = await mountAt('/connect/authorize')
    expect(info).not.toHaveBeenCalled()
    expect(w.text()).toContain('链接缺少授权参数')
    w.unmount()
  })
})
