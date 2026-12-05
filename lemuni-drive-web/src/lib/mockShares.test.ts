// 模拟接口 mock/shares.ts 的固定数据：保证 dev:mock 与离屏自测看到的各种情况与接口形状（docs/spec.md §8.4）一致。
import { describe, expect, it } from 'vitest'
import { handleShares, parseText } from '../../mock/shares'

const storages = [
  { name: '百度网盘-工作', driver: 'baidu', status: 'ok', my_perm: 'manage', read_only: false, disabled: false },
  { name: '百度网盘', driver: 'baidu', status: 'auth_expired', my_perm: 'manage', read_only: false, disabled: false },
  { name: '夸克', driver: 'quark', status: 'ok', my_perm: 'manage', read_only: false, disabled: false },
  { name: 'oss-prod', driver: 'oss', status: 'ok', my_perm: 'manage', read_only: false, disabled: false },
]

async function call(p: string, body: Record<string, unknown>) {
  let out: { status: number; body: any } = { status: 0, body: null }
  await handleShares(p, 'POST', body, {
    storages: () => storages,
    send: (b) => (out = { status: 200, body: b }),
    fail: (status, code, message) => (out = { status, body: { error: { code, message } } }),
    createTask: (t) => ({ id: 't1', state: 'running', ...t }),
  })
  return out
}

describe('模拟分享接口', () => {
  it('parse：多个链接、不带协议的地址、提取码、暂不支持的网盘；返回里不带提取码本身', () => {
    const links = parseText('A https://pan.baidu.com/s/1LmDemoCourse2026?pwd=lm8k B pan.quark.cn/s/9f3c2a1b7e8d 提取码：q7Zx C https://pan.xunlei.com/s/VNdemoXunlei01')
    expect(links.map((l) => [l.provider, l.supported, l.has_password])).toEqual([['baidu', true, true], ['quark', true, true], ['xunlei', false, false]])
    expect(links[0].url).toBe('https://pan.baidu.com/s/1LmDemoCourse2026')
  })

  it('inspect：百度分享嵌套目录分页，以同网盘已登录存储打开', async () => {
    const text = 'https://pan.baidu.com/s/1LmDemoCourse2026?pwd=lm8k'
    const root = await call('/shares/inspect', { text, max_entries: 100 })
    expect(root.body.opened_via).toBe('百度网盘-工作')
    expect(root.body.can_save_to).toEqual(['百度网盘-工作'])
    expect(root.body.entries.slice(0, 4).map((e: any) => e.name)).toEqual(['01 课程视频', '02 课件与讲义', '03 素材库', '04 作业模板'])
    const p1 = await call('/shares/inspect', { text, path: '/03 素材库', max_entries: 100 })
    expect(p1.body.entries).toHaveLength(100)
    expect(p1.body.next_cursor).toBe('100')
    const p2 = await call('/shares/inspect', { text, path: '/03 素材库', max_entries: 100, cursor: '100' })
    expect(p2.body.entries).toHaveLength(36)
    expect(p2.body.next_cursor).toBeUndefined()
  }, 10_000)

  it('各种错误码', async () => {
    expect((await call('/shares/inspect', { text: 'https://pan.quark.cn/s/9f3c2a1b7e8d' })).body.error.code).toBe('share_password_required')
    expect((await call('/shares/inspect', { text: 'https://www.alipan.com/s/Xk2mPq9Wn4T' })).body.error.code).toBe('share_unavailable')
    expect((await call('/shares/inspect', { text: 'https://www.123pan.com/s/abcd-Ef12' })).body.error.code).toBe('verification_required')
    expect((await call('/shares/inspect', { text: 'https://115cdn.com/s/swz8k1a3n7x?password=x9k2' })).body.error.code).toBe('not_supported')
    expect((await call('/shares/inspect', { text: 'https://pan.xunlei.com/s/VNdemoXunlei01' })).body.error.code).toBe('not_supported')
  }, 10_000)

  it('save：同网盘直接转存；跨网盘带中转存储；任务 kind=share_save', async () => {
    const r = await call('/shares/save', { text: 'https://pan.quark.cn/s/9f3c2a1b7e8d 提取码：q7Zx', all: true, target: '/oss-prod/影视' })
    expect(r.body.task.spec).toMatchObject({ kind: 'share_save', dst: '/oss-prod/影视', via_storage: '夸克' })
    expect(r.body.task.files_total).toBe(15)
    const same = await call('/shares/save', { text: 'https://pan.baidu.com/s/1LmDemoCourse2026?pwd=lm8k', paths: ['/README.txt'], target: '/百度网盘-工作/转存' })
    expect(same.body.task.spec.via_storage).toBeUndefined()
    const bad = await call('/shares/save', { text: 'https://pan.baidu.com/s/1LmDemoCourse2026?pwd=lm8k', paths: ['/不存在'], target: '/百度网盘-工作' })
    expect(bad.status).toBe(400)
  })
})
