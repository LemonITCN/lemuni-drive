// 「打开分享链接」对话框（docs/spec.md §8.4「界面」）：识别链接与提取码、目录树按需展开与分页、勾选与统计、
// 默认目标、跨网盘中转、各种错误都在对话框内显示、转存后进传输浮层；以及文件窗格里粘贴分享链接时弹出。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { defineComponent, h, nextTick, reactive } from 'vue'
import { i18n, setLocale } from '@/i18n'
import { Api } from '@/api/endpoints'
import { ApiError } from '@/api/client'
import type { ShareEntry, ShareInspect, ShareInspectQuery, ShareLinkRef, StorageInfo, Task } from '@/api/types'
import { useStorages } from '@/stores/storages'
import { useTransfers } from '@/stores/transfers'
import { useUI } from '@/stores/ui'
import { clearCache } from '@/lib/dirCache'
import DirPicker from '@/components/DirPicker.vue'
import FilePane from '@/components/files/FilePane.vue'
import ShareOpenDialog from './ShareOpenDialog.vue'

const BAIDU_TEXT = '课程 https://pan.baidu.com/s/1LmDemo?pwd=lm8k 速存'
const baiduLink: ShareLinkRef = { provider: 'baidu', provider_name: '百度网盘', supported: true, url: 'https://pan.baidu.com/s/1LmDemo', id: '1LmDemo', has_password: true }

const f = (path: string, size = 100): ShareEntry => ({ path, name: path.split('/').pop()!, is_dir: false, size, id: path, mod_time: '2026-11-01T00:00:00Z' })
const d = (path: string): ShareEntry => ({ path, name: path.split('/').pop()!, is_dir: true, size: -1, id: path })

function inspectResult(entries: ShareEntry[], o: Partial<ShareInspect> = {}): ShareInspect {
  return {
    provider: 'baidu', provider_name: '百度网盘', link: baiduLink.url, path: '/',
    info: { title: '产品设计课程', owner: '林**', file_count: 12, total_size: 5000, expires: null },
    entries, opened_via: '百度网盘-工作', can_save_to: ['百度网盘-工作'], ...o,
  }
}

function storage(name: string, driver: string, o: Partial<StorageInfo> = {}): StorageInfo {
  return { id: 1, name, driver, config: {}, owner_id: 1, read_only: false, hidden_from_ai: false, disabled: false, status: 'ok', my_perm: 'manage', created: '', updated: '', ...o }
}

const dummy = defineComponent({ render: () => h('div') })
async function setup() {
  const pinia = createPinia()
  setActivePinia(pinia)
  const st = useStorages()
  st.items = [storage('百度网盘-工作', 'baidu'), storage('oss-prod', 'oss'), storage('只读盘', 'webdav', { read_only: true })]
  vi.spyOn(st, 'ensure').mockResolvedValue()
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/files/:path(.*)*', name: 'files', component: dummy },
    { path: '/transfers', name: 'transfers', component: dummy },
    { path: '/settings/storages', name: 'storages', component: dummy },
  ] })
  await router.push('/files')
  await router.isReady()
  const w = mount(ShareOpenDialog, { global: { plugins: [i18n, pinia, router] }, attachTo: document.body })
  return { w, ui: useUI(), router, transfers: useTransfers() }
}

const q = (sel: string) => document.body.querySelector(sel) as HTMLElement | null
const qa = (sel: string) => Array.from(document.body.querySelectorAll(sel)) as HTMLElement[]
const rowNames = () => qa('[data-share-path]').map((x) => x.dataset.sharePath)
const check = (path: string) => (q(`[data-share-path="${path}"] input[type=checkbox]`) as HTMLInputElement)

beforeEach(() => {
  setLocale('zh-CN')
  localStorage.clear()
  clearCache()
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.useRealTimers()
  document.body.innerHTML = ''
})

describe('打开与浏览', () => {
  it('打开时先解析再读取：自动识别地址里的提取码，显示分享信息与目录树', async () => {
    const parse = vi.spyOn(Api, 'parseShare').mockResolvedValue([baiduLink])
    const inspect = vi.spyOn(Api, 'inspectShare').mockResolvedValue(inspectResult([d('/课程'), f('/README.txt', 30)]))
    const { w, ui } = await setup()
    ui.openShare(BAIDU_TEXT)
    await flushPromises()
    expect(parse).toHaveBeenCalledWith(BAIDU_TEXT)
    expect(inspect.mock.calls[0][0]).toMatchObject({ text: BAIDU_TEXT, password: 'lm8k', index: 0, depth: 1 })
    expect((q('[data-share-pwd]') as HTMLInputElement).value).toBe('lm8k')
    expect(q('.info .ititle')?.textContent).toBe('产品设计课程')
    expect(q('.info .imeta')?.textContent).toContain('分享者 林**')
    expect(q('.info .imeta')?.textContent).toContain('永久有效')
    expect(q('.info .via')?.textContent).toContain('以「百度网盘-工作」打开')
    expect(rowNames()).toEqual(['/课程', '/README.txt'])
    w.unmount()
  })

  it('目录逐级展开按需加载，分页显示「加载更多」', async () => {
    vi.spyOn(Api, 'parseShare').mockResolvedValue([baiduLink])
    const inspect = vi.spyOn(Api, 'inspectShare').mockImplementation(async (qy: ShareInspectQuery) => {
      if (!qy.path) return inspectResult([d('/素材')])
      if (!qy.cursor) return inspectResult([f('/素材/1.jpg'), f('/素材/2.jpg')], { path: '/素材', next_cursor: '2' })
      return inspectResult([f('/素材/3.jpg')], { path: '/素材' })
    })
    const { w, ui } = await setup()
    ui.openShare(BAIDU_TEXT)
    await flushPromises()
    ;(q('[data-share-path="/素材"] .chev') as HTMLButtonElement).click()
    await flushPromises()
    expect(inspect.mock.calls[1][0]).toMatchObject({ path: '/素材', cursor: undefined })
    expect(rowNames()).toEqual(['/素材', '/素材/1.jpg', '/素材/2.jpg'])
    ;(q('[data-share-more]') as HTMLButtonElement).click()
    await flushPromises()
    expect(inspect.mock.calls[2][0]).toMatchObject({ path: '/素材', cursor: '2' })
    expect(rowNames()).toEqual(['/素材', '/素材/1.jpg', '/素材/2.jpg', '/素材/3.jpg'])
    expect(q('[data-share-more]')).toBeNull()
    w.unmount()
  })
})

describe('勾选、目标与转存', () => {
  it('勾选显示数量与大小，默认存到同网盘第一个存储，转存后关闭并进传输浮层', async () => {
    vi.spyOn(Api, 'parseShare').mockResolvedValue([baiduLink])
    vi.spyOn(Api, 'inspectShare').mockResolvedValue(inspectResult([f('/a.mp4', 1024 * 1024), f('/b.pdf', 1024 * 1024), d('/课程')]))
    const task = { id: 't1', spec: { kind: 'share_save', src: baiduLink.url, dst: '/百度网盘-工作', conflict: 'rename' }, state: 'running', files_total: 2, files_done: 0 } as unknown as Task
    const save = vi.spyOn(Api, 'saveShare').mockResolvedValue(task)
    const { w, ui, transfers } = await setup()
    ui.openShare(BAIDU_TEXT)
    await flushPromises()
    expect(q('[data-share-summary]')?.textContent).toBe('未选择任何项目')
    expect((q('[data-share-save]') as HTMLButtonElement).disabled).toBe(true)
    expect(q('[data-share-target]')?.textContent).toContain('/百度网盘-工作')
    expect(q('.note.ok')?.textContent).toContain('在百度网盘服务端直接转存')
    check('/a.mp4').click()
    check('/b.pdf').click()
    await nextTick()
    expect(q('[data-share-summary]')?.textContent).toBe('已选 2 项 · 2.00 MB')
    ;(q('[data-share-save]') as HTMLButtonElement).click()
    await flushPromises()
    expect(save.mock.calls[0][0]).toMatchObject({ text: BAIDU_TEXT, password: 'lm8k', paths: ['/a.mp4', '/b.pdf'], target: '/百度网盘-工作', conflict: 'rename', via_storage: undefined })
    expect(ui.share.open).toBe(false)
    expect(transfers.followedTasks.map((x) => x.id)).toEqual(['t1'])
    // 记住这次的目录，下次默认还存到这里
    expect(JSON.parse(localStorage.getItem('ld.shareSave.lastDir') || '{}')['百度网盘-工作']).toBe('/百度网盘-工作')
    w.unmount()
  })

  it('全选：根目录读完时转存参数为 all；未展开的目录大小显示为下限', async () => {
    vi.spyOn(Api, 'parseShare').mockResolvedValue([baiduLink])
    vi.spyOn(Api, 'inspectShare').mockResolvedValue(inspectResult([f('/a', 1024), d('/sub')], { info: { file_count: -1, total_size: -1 } }))
    const save = vi.spyOn(Api, 'saveShare').mockResolvedValue({ id: 't2' } as Task)
    const { w, ui } = await setup()
    ui.openShare(BAIDU_TEXT)
    await flushPromises()
    ;(q('[data-share-all]') as HTMLInputElement).click()
    await nextTick()
    expect(check('/a').checked).toBe(true)
    expect(check('/sub').checked).toBe(true)
    expect(q('[data-share-summary]')?.textContent).toBe('已选 2 项 · 至少 1.00 KB')
    ;(q('[data-share-save]') as HTMLButtonElement).click()
    await flushPromises()
    expect(save.mock.calls[0][0]).toMatchObject({ all: true })
    expect(save.mock.calls[0][0]).not.toHaveProperty('paths')
    w.unmount()
  })

  it('目标换成别的网盘：显示经本机中转的提示与中转存储，转存时带 via_storage', async () => {
    vi.spyOn(Api, 'parseShare').mockResolvedValue([baiduLink])
    vi.spyOn(Api, 'inspectShare').mockResolvedValue(inspectResult([f('/a.mp4', 3 * 1024 ** 3)], { info: { file_count: -1, total_size: -1 } }))
    const save = vi.spyOn(Api, 'saveShare').mockResolvedValue({ id: 't3' } as Task)
    const { w, ui } = await setup()
    ui.openShare(BAIDU_TEXT)
    await flushPromises()
    check('/a.mp4').click()
    await nextTick()
    w.findComponent(DirPicker).vm.$emit('pick', '/oss-prod/备份')
    await nextTick()
    expect(q('[data-share-cross]')?.textContent).toContain('先转存到中转存储的临时目录，再经本机复制过去，约 3.00 GB 流量')
    ;(q('[data-share-save]') as HTMLButtonElement).click()
    await flushPromises()
    expect(save.mock.calls[0][0]).toMatchObject({ target: '/oss-prod/备份', via_storage: '百度网盘-工作' })
    w.unmount()
  })

  it('没有同网盘的已登录存储：引导添加，没有中转存储时不能转存到别的网盘；只读位置不能转存', async () => {
    vi.spyOn(Api, 'parseShare').mockResolvedValue([{ ...baiduLink, provider: 'aliyundrive', provider_name: '阿里云盘' }])
    vi.spyOn(Api, 'inspectShare').mockResolvedValue(inspectResult([f('/a')], { provider: 'aliyundrive', provider_name: '阿里云盘', opened_via: 'anonymous', can_save_to: [] }))
    const { w, ui, router } = await setup()
    ui.openShare('https://www.alipan.com/s/abc')
    await flushPromises()
    expect(q('.info .via')?.textContent).toContain('未登录打开')
    expect(q('[data-share-nostorage]')?.textContent).toContain('没有可用的已登录阿里云盘存储')
    check('/a').click()
    w.findComponent(DirPicker).vm.$emit('pick', '/oss-prod')
    await nextTick()
    expect((q('[data-share-save]') as HTMLButtonElement).disabled).toBe(true)
    expect(q('.block')?.textContent).toContain('需要一个已登录的阿里云盘存储作为中转')
    w.findComponent(DirPicker).vm.$emit('pick', '/只读盘/x')
    await nextTick()
    expect(q('.block')?.textContent).toBe('你对这个位置没有写入权限')
    ;(q('[data-share-nostorage] .lnk') as HTMLButtonElement).click()
    await flushPromises()
    expect(router.currentRoute.value.query).toMatchObject({ add: '1', driver: 'aliyundrive' })
    expect(ui.share.open).toBe(false)
    w.unmount()
  })

  it('转存失败的原因显示在对话框里', async () => {
    vi.spyOn(Api, 'parseShare').mockResolvedValue([baiduLink])
    vi.spyOn(Api, 'inspectShare').mockResolvedValue(inspectResult([f('/a')]))
    vi.spyOn(Api, 'saveShare').mockRejectedValue(new ApiError(507, 'quota_exceeded', '百度网盘剩余空间不足'))
    const { w, ui } = await setup()
    ui.openShare(BAIDU_TEXT)
    await flushPromises()
    check('/a').click()
    await nextTick()
    ;(q('[data-share-save]') as HTMLButtonElement).click()
    await flushPromises()
    expect(ui.share.open).toBe(true)
    expect(q('[data-share-save-error]')?.textContent).toContain('百度网盘剩余空间不足')
    w.unmount()
  })
})

describe('错误状态都在对话框内', () => {
  it('需要提取码：提示输入，输入后重新打开；提取码错误另有提示', async () => {
    const quark: ShareLinkRef = { provider: 'quark', provider_name: '夸克网盘', supported: true, url: 'https://pan.quark.cn/s/9f3c', id: '9f3c', has_password: false }
    vi.spyOn(Api, 'parseShare').mockResolvedValue([quark])
    const inspect = vi.spyOn(Api, 'inspectShare')
      .mockRejectedValueOnce(new ApiError(403, 'share_password_required', '这个分享需要提取码'))
      .mockRejectedValueOnce(new ApiError(403, 'share_password_required', '提取码不正确'))
      .mockResolvedValueOnce(inspectResult([f('/x.mkv')], { provider: 'quark', provider_name: '夸克网盘', can_save_to: [] }))
    const { w, ui } = await setup()
    ui.openShare('https://pan.quark.cn/s/9f3c')
    await flushPromises()
    expect(q('[data-share-error]')?.dataset.shareError).toBe('password')
    expect(q('.state .stitle')?.textContent).toBe('这个分享需要提取码')
    const pwd = q('[data-share-pwd]') as HTMLInputElement
    pwd.value = 'bad1'
    pwd.dispatchEvent(new Event('input'))
    await nextTick()
    ;(q('.state .sact button') as HTMLButtonElement).click()
    await flushPromises()
    expect(inspect.mock.calls[1][0].password).toBe('bad1')
    expect(q('[data-share-error]')?.dataset.shareError).toBe('password_wrong')
    expect(q('.state .stitle')?.textContent).toBe('提取码不正确')
    pwd.value = 'q7Zx'
    pwd.dispatchEvent(new Event('input'))
    await nextTick()
    ;(q('.state .sact button') as HTMLButtonElement).click()
    await flushPromises()
    expect(rowNames()).toEqual(['/x.mkv'])
    w.unmount()
  })

  it('已失效、需要人工验证（给「在浏览器打开」）、没有登录存储（引导添加）', async () => {
    vi.spyOn(Api, 'parseShare').mockResolvedValue([baiduLink])
    const inspect = vi.spyOn(Api, 'inspectShare').mockRejectedValue(new ApiError(410, 'share_unavailable', '分享已过期'))
    const { w, ui } = await setup()
    ui.openShare(BAIDU_TEXT)
    await flushPromises()
    expect(q('[data-share-error]')?.dataset.shareError).toBe('unavailable')
    expect(q('.state .stitle')?.textContent).toBe('分享已失效')
    expect(q('.state')?.textContent).toContain('分享已过期')

    inspect.mockRejectedValue(new ApiError(403, 'verification_required', '需要滑块验证'))
    const opened = vi.spyOn(window, 'open').mockReturnValue(null)
    ui.openShare(BAIDU_TEXT)
    await flushPromises()
    expect(q('[data-share-error]')?.dataset.shareError).toBe('verify')
    const btns = qa('.state .sact button')
    expect(btns[0].textContent).toContain('在浏览器打开')
    btns[0].click()
    expect(opened).toHaveBeenCalledWith(baiduLink.url, '_blank', 'noopener,noreferrer')

    inspect.mockRejectedValue(new ApiError(400, 'not_supported', '请先添加一个已登录的百度网盘存储'))
    ui.openShare(BAIDU_TEXT)
    await flushPromises()
    expect(q('[data-share-error]')?.dataset.shareError).toBe('no_storage')
    expect(qa('.state .sact button')[0].textContent).toContain('添加百度网盘存储')
    expect(qa('[role=dialog]')).toHaveLength(1)
    w.unmount()
  })

  it('不支持的网盘显示识别出的网盘名，不去读取；没识别到链接也有提示', async () => {
    vi.spyOn(Api, 'parseShare').mockResolvedValueOnce([{ provider: 'xunlei', provider_name: '迅雷云盘', supported: false, url: 'https://pan.xunlei.com/s/VN1', id: 'VN1', has_password: false }]).mockResolvedValueOnce([])
    const inspect = vi.spyOn(Api, 'inspectShare')
    const { w, ui } = await setup()
    ui.openShare('https://pan.xunlei.com/s/VN1')
    await flushPromises()
    expect(q('[data-share-error]')?.dataset.shareError).toBe('unsupported')
    expect(q('.state .stitle')?.textContent).toBe('暂不支持迅雷云盘的分享链接')
    expect(inspect).not.toHaveBeenCalled()
    ui.openShare('随便一段文字 example.com')
    await flushPromises()
    expect(q('[data-share-error]')?.dataset.shareError).toBe('none_found')
    w.unmount()
  })

  it('一段文字里有多个链接时可以选择打开哪一个', async () => {
    const quark: ShareLinkRef = { provider: 'quark', provider_name: '夸克网盘', supported: true, url: 'https://pan.quark.cn/s/9f3c', id: '9f3c', has_password: true }
    vi.spyOn(Api, 'parseShare').mockResolvedValue([baiduLink, quark])
    const inspect = vi.spyOn(Api, 'inspectShare').mockResolvedValue(inspectResult([f('/a')]))
    const { w, ui } = await setup()
    const text = BAIDU_TEXT + ' 另一个 https://pan.quark.cn/s/9f3c 提取码：q7Zx'
    ui.openShare(text)
    await flushPromises()
    const sel = q('.multi select') as HTMLSelectElement
    expect(sel.options).toHaveLength(2)
    sel.value = '1'
    sel.dispatchEvent(new Event('change'))
    await flushPromises()
    expect(inspect.mock.calls.at(-1)![0]).toMatchObject({ index: 1, password: 'q7Zx' })
    w.unmount()
  })
})

describe('文件窗格粘贴', () => {
  it('粘贴的文本是分享链接时弹出对话框（先调 /shares/parse）；不是时不弹', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const st = useStorages()
    st.items = [storage('s', 'webdav')]
    vi.spyOn(st, 'ensure').mockResolvedValue()
    vi.spyOn(Api, 'list').mockResolvedValue({ items: [] })
    const parse = vi.spyOn(Api, 'parseShare').mockResolvedValueOnce([baiduLink]).mockResolvedValueOnce([])
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/files/:path(.*)*', name: 'files', component: dummy }, { path: '/settings/storages', name: 'storages', component: dummy }, { path: '/transfers', name: 'transfers', component: dummy }] })
    await router.push('/files')
    await router.isReady()
    const pane = reactive({ id: 'p1', path: '/s', back: [] as string[], fwd: [] as string[] })
    const w = mount(FilePane, { props: { pane, focused: true, split: false }, global: { plugins: [i18n, pinia, router] }, attachTo: document.body })
    await flushPromises()
    const paste = (text: string) => {
      const ev = new Event('paste', { bubbles: true, cancelable: true }) as any
      ev.clipboardData = { files: [], getData: (k: string) => (k === 'text/plain' ? text : '') }
      window.dispatchEvent(ev)
    }
    const ui = useUI()
    paste(BAIDU_TEXT)
    await flushPromises()
    expect(parse).toHaveBeenCalledWith(BAIDU_TEXT)
    expect(ui.share).toMatchObject({ open: true, text: BAIDU_TEXT })
    ui.share.open = false
    paste('https://example.com/readme')
    await flushPromises()
    expect(ui.share.open).toBe(false)
    paste('普通文字')
    await flushPromises()
    expect(parse).toHaveBeenCalledTimes(2)
    w.unmount()
  })
})
