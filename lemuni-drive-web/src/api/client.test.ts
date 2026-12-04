import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, api, apiURL, clearCsrf, getCsrf, itemsOf, onAuthError, setCsrf, setTarget } from './client'
import { Api } from './endpoints'

type Call = { url: string; init: RequestInit }
let calls: Call[] = []

function respond(status: number, body: unknown, headers: Record<string, string> = {}) {
  return vi.fn(async (url: string, init: RequestInit) => {
    calls.push({ url, init })
    return new Response(body === undefined ? null : typeof body === 'string' ? body : JSON.stringify(body), { status, headers })
  })
}

beforeEach(() => {
  calls = []
  clearCsrf()
  setTarget(null)
})
afterEach(() => vi.unstubAllGlobals())

describe('api client', () => {
  it('GET 不带 CSRF 头，带同源凭据', async () => {
    setCsrf('tok')
    vi.stubGlobal('fetch', respond(200, { ok: 1 }))
    await api.get('/info', { a: 1, b: '', c: undefined })
    expect(calls[0].url).toBe('/api/v1/info?a=1')
    const h = calls[0].init.headers as Record<string, string>
    expect(h['X-Lemuni-CSRF']).toBeUndefined()
    expect(calls[0].init.credentials).toBe('same-origin')
  })

  it('非 GET 带 X-Lemuni-CSRF 与 JSON 请求体', async () => {
    setCsrf('tok123')
    vi.stubGlobal('fetch', respond(200, { ok: 1 }))
    await api.post('/fs/mkdir', { path: '/a/b' })
    const h = calls[0].init.headers as Record<string, string>
    expect(h['X-Lemuni-CSRF']).toBe('tok123')
    expect(h['Content-Type']).toBe('application/json')
    expect(calls[0].init.body).toBe(JSON.stringify({ path: '/a/b' }))
  })

  it('从响应体与响应头更新 CSRF 令牌', async () => {
    vi.stubGlobal('fetch', respond(200, { state: 'ok', csrf: 'fromBody' }))
    await api.post('/auth/login', {})
    expect(getCsrf()).toBe('fromBody')
    vi.stubGlobal('fetch', respond(200, { ok: 1 }, { 'X-Lemuni-CSRF': 'fromHeader' }))
    await api.get('/info')
    expect(getCsrf()).toBe('fromHeader')
  })

  it('错误统一成 ApiError（code / message / detail）', async () => {
    vi.stubGlobal('fetch', respond(409, { error: { code: 'offset_mismatch', message: '偏移不一致', detail: { offset: 42 } } }))
    const e = await api.put('/uploads/x').catch((x) => x)
    expect(e).toBeInstanceOf(ApiError)
    expect(e.status).toBe(409)
    expect(e.code).toBe('offset_mismatch')
    expect(e.detail.offset).toBe(42)
  })

  it('非 JSON 的网关错误也能给出 http_<状态码>', async () => {
    vi.stubGlobal('fetch', respond(502, '<html>bad gateway</html>'))
    const e = await api.get('/info').catch((x) => x)
    expect(e.code).toBe('http_502')
  })

  it('网络错误给出 network', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => { throw new TypeError('failed') }))
    const e = await api.get('/info').catch((x) => x)
    expect(e.code).toBe('network')
    expect(e.status).toBe(0)
  })

  it('会话失效触发全局监听，reauth_required 不触发', async () => {
    const seen: string[] = []
    onAuthError((e) => seen.push(e.code))
    vi.stubGlobal('fetch', respond(401, { error: { code: 'unauthorized', message: '请先登录' } }))
    await api.get('/me').catch(() => {})
    vi.stubGlobal('fetch', respond(403, { error: { code: 'reauth_required', message: '需要验证' } }))
    await api.post('/me/tokens', {}).catch(() => {})
    expect(seen).toEqual(['unauthorized'])
  })

  it('管理远程服务器时经 /remotes/{id}/proxy 转发，本机接口不转发', async () => {
    setTarget(7)
    expect(apiURL('/storages')).toBe('/api/v1/remotes/7/proxy/storages')
    expect(apiURL('/remotes', undefined, true)).toBe('/api/v1/remotes')
    vi.stubGlobal('fetch', respond(200, { items: [] }))
    await Api.remotes()
    await Api.storages()
    expect(calls.map((c) => c.url)).toEqual(['/api/v1/remotes', '/api/v1/remotes/7/proxy/storages'])
  })

  it('204 返回 undefined', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(null, { status: 204 })))
    expect(await api.del('/me/tokens/1')).toBeUndefined()
  })

  it('itemsOf 兼容数组与分页对象', () => {
    expect(itemsOf([1, 2])).toEqual([1, 2])
    expect(itemsOf({ items: [3] })).toEqual([3])
    expect(itemsOf(null)).toEqual([])
  })

  it('读取授权时把整数权限转成名字，写入时发送名字', async () => {
    setCsrf('t')
    vi.stubGlobal('fetch', respond(200, { items: [{ path: '/a', perm: 2 }, { path: '/b', perm: 'manage' }] }))
    expect(await Api.grants(3)).toEqual([{ path: '/a', perm: 'write' }, { path: '/b', perm: 'manage' }])
    vi.stubGlobal('fetch', respond(200, {}))
    await Api.setGrants(3, [{ path: '/a', perm: 'delete' }])
    expect(calls[1].url).toBe('/api/v1/admin/users/3/grants')
    expect(JSON.parse(String(calls[1].init.body))).toEqual({ items: [{ path: '/a', perm: 'delete' }] })
  })

  it('文件内容地址对路径做查询参数编码', () => {
    expect(Api.contentURL('/百度网盘/a b&c.txt', true)).toBe('/api/v1/fs/content?path=%2F%E7%99%BE%E5%BA%A6%E7%BD%91%E7%9B%98%2Fa+b%26c.txt&download=1')
  })

  it('交互授权轮询兼容 {step} 包装与直接返回', async () => {
    vi.stubGlobal('fetch', respond(200, { step: { kind: 'done' } }))
    expect((await Api.loginPoll(1, 's')).kind).toBe('done')
    vi.stubGlobal('fetch', respond(200, { kind: 'expired' }))
    expect((await Api.loginPoll(null, 's')).kind).toBe('expired')
    expect(calls[1].url).toBe('/api/v1/storages/login/poll')
  })
})

describe('与内核字段对齐', () => {
  it('令牌：token_hint / expires / last_used_ip 与零值时间', async () => {
    const { normalizeToken } = await import('./endpoints')
    const t = normalizeToken({ id: 1, name: 'a', token_hint: 'lmd_ab', expires: '0001-01-01T00:00:00Z', last_used_ip: '1.2.3.4', scope: { storages: [{ path: '/', perm: 1 }] } })
    expect(t.prefix).toBe('lmd_ab')
    expect(t.expires_at).toBeNull()
    expect(t.last_ip).toBe('1.2.3.4')
    expect(t.scope.storages).toEqual([{ path: '/', perm: 'read' }])
  })
  it('创建令牌：永不过期发送 never_expire', async () => {
    setCsrf('t')
    vi.stubGlobal('fetch', respond(200, { token: 'lmd_x', item: { id: 2, name: 'n', expires: '2027-01-01T00:00:00Z', scope: {} } }))
    const r = await Api.createToken({ name: 'n', scope: { storages: [{ path: '/', perm: 'read' }], host_paths: [], manage: false, purge: false }, expires_at: null })
    const body = JSON.parse(String(calls[0].init.body))
    expect(body.never_expire).toBe(true)
    expect(body.expires_at).toBeUndefined()
    expect(r.item.expires_at).toBe('2027-01-01T00:00:00Z')
  })
})
