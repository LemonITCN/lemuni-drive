// 浏览窗格（docs/design.md §3、§6、§7、§8）：加载骨架、缓存先显后刷、失败与空状态、卡片 / 列表切换、
// 表头排序、卡片大小快捷键、账号型存储的桶列表、应用内复制粘贴。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { defineComponent, h, reactive } from 'vue'
import { i18n, setLocale } from '@/i18n'
import { Api } from '@/api/endpoints'
import { ApiError } from '@/api/client'
import type { Entry, Page, StorageInfo } from '@/api/types'
import { clearCache } from '@/lib/dirCache'
import { _reloadDirViews, getDirView } from '@/lib/viewState'
import { resetPrefs } from '@/lib/prefs'
import { useStorages } from '@/stores/storages'
import { useClipboard } from '@/stores/clipboard'
import { useToast } from '@/stores/toast'
import { useDeleteDialog, type DeleteChoice } from '@/lib/deleteConfirm'
import FilePane from './FilePane.vue'

const ent = (path: string, o: Partial<Entry> = {}): Entry => ({ path, name: path.split('/').pop()!, is_dir: false, size: 10, mod_time: '2026-01-02T00:00:00Z', ...o })

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((a, b) => ((resolve = a), (reject = b)))
  return { promise, resolve, reject }
}

function storage(name: string, driver = 'webdav'): StorageInfo {
  return { id: 1, name, driver, config: {}, owner_id: 1, read_only: false, hidden_from_ai: false, disabled: false, status: 'ok', my_perm: 'manage', created: '', updated: '' }
}

async function mountPane(path: string, storages: StorageInfo[] = [storage('s')]) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const st = useStorages()
  st.items = storages
  vi.spyOn(st, 'ensure').mockResolvedValue()
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/files/:path(.*)*', name: 'files', component: defineComponent({ render: () => h('div') }) },
    { path: '/transfers', name: 'transfers', component: defineComponent({ render: () => h('div') }) },
    { path: '/settings/storages', name: 'storages', component: defineComponent({ render: () => h('div') }) },
  ] })
  await router.push('/files')
  await router.isReady()
  const pane = reactive({ id: 'p1', path, back: [] as string[], fwd: [] as string[] })
  const w = mount(FilePane, { props: { pane, focused: true, split: false }, global: { plugins: [i18n, pinia, router] }, attachTo: document.body })
  return { w, pane }
}

const q = (sel: string) => document.body.querySelector(sel) as HTMLElement | null
const qa = (sel: string) => Array.from(document.body.querySelectorAll(sel)) as HTMLElement[]

beforeEach(() => {
  setLocale('zh-CN')
  localStorage.clear()
  _reloadDirViews()
  resetPrefs()
  clearCache()
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.useRealTimers()
  document.body.innerHTML = ''
})

describe('加载状态', () => {
  it('没缓存过的目录显示骨架与「正在读取」，读到后显示卡片', async () => {
    const d = deferred<Page<Entry>>()
    vi.spyOn(Api, 'list').mockReturnValue(d.promise)
    const { w } = await mountPane('/s/docs')
    expect(qa('.sk-card').length).toBeGreaterThan(0)
    expect(q('.loadmsg')?.textContent).toContain('正在读取「docs」')
    d.resolve({ items: [ent('/s/docs/a.pdf'), ent('/s/docs/sub', { is_dir: true })] })
    await flushPromises()
    expect(qa('.sk-card')).toHaveLength(0)
    expect(qa('.cgrid .card').map((x) => x.dataset.path)).toEqual(['/s/docs/sub', '/s/docs/a.pdf'])
    w.unmount()
  })

  it('超过 10 秒显示「仍在读取」与取消；取消后显示原因与重试', async () => {
    vi.useFakeTimers()
    const d = deferred<Page<Entry>>()
    let signal: AbortSignal | undefined
    vi.spyOn(Api, 'list').mockImplementation((_p, o) => {
      signal = o?.signal
      signal?.addEventListener('abort', () => d.reject(new DOMException('x', 'AbortError')))
      return d.promise
    })
    const { w } = await mountPane('/s/slow')
    vi.advanceTimersByTime(10_500)
    await flushPromises()
    expect(q('.loadmsg')?.textContent).toContain('仍在读取，网盘响应较慢')
    ;(q('.loadmsg .lnk') as HTMLButtonElement).click()
    await flushPromises()
    expect(signal?.aborted).toBe(true)
    expect(q('.state .state-text')?.textContent).toBe('已取消读取')
    w.unmount()
  })

  it('读过的目录先立即显示上次内容，同时顶部显示进度条，刷新后替换', async () => {
    const first = vi.spyOn(Api, 'list').mockResolvedValue({ items: [ent('/s/c/old.txt')] })
    let m = await mountPane('/s/c')
    await flushPromises()
    m.w.unmount()
    first.mockRestore()
    const d = deferred<Page<Entry>>()
    vi.spyOn(Api, 'list').mockReturnValue(d.promise)
    m = await mountPane('/s/c')
    expect(qa('.card').map((x) => x.dataset.path)).toEqual(['/s/c/old.txt'])
    expect(q('.progress')?.classList.contains('on')).toBe(true)
    d.resolve({ items: [ent('/s/c/new.txt')] })
    await flushPromises()
    expect(qa('.card').map((x) => x.dataset.path)).toEqual(['/s/c/new.txt'])
    expect(q('.progress')?.classList.contains('on')).toBe(false)
    m.w.unmount()
  })

  it('失败时在内容区显示原因与重试，不弹对话框', async () => {
    const list = vi.spyOn(Api, 'list').mockRejectedValue(new ApiError(502, 'upstream', '网盘接口超时'))
    const { w } = await mountPane('/s/bad')
    await flushPromises()
    expect(q('.state .state-text')?.textContent).toBe('网盘接口超时')
    list.mockResolvedValue({ items: [ent('/s/bad/ok.txt')] })
    ;(q('.state-act button') as HTMLButtonElement).click()
    await flushPromises()
    expect(qa('.card')).toHaveLength(1)
    w.unmount()
  })

  it('空目录显示插图与「拖入文件或按 ⌘V / Ctrl+V 粘贴」', async () => {
    vi.spyOn(Api, 'list').mockResolvedValue({ items: [] })
    const { w } = await mountPane('/s/empty')
    await flushPromises()
    expect(q('.state.empty .illus')).not.toBeNull()
    expect(q('.state.empty .state-text')?.textContent).toMatch(/拖入文件或按 (⌘|Ctrl\+)V 粘贴/)
    w.unmount()
  })
})

describe('视图', () => {
  const items = [ent('/s/v/b.txt', { size: 300 }), ent('/s/v/a.txt', { size: 5 }), ent('/s/v/.hidden', { size: 1 })]

  it('切换到列表视图后点表头排序，按目录记住；隐藏文件默认不显示', async () => {
    vi.spyOn(Api, 'list').mockResolvedValue({ items })
    const { w } = await mountPane('/s/v')
    await flushPromises()
    expect(qa('.card').map((x) => x.dataset.path)).toEqual(['/s/v/a.txt', '/s/v/b.txt'])
    ;(q('[data-view="list"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(q('.ltable')).not.toBeNull()
    expect(qa('.ltable .th').map((x) => x.textContent?.trim())).toEqual(['名称', '修改日期', '大小', '种类'])
    ;(q('[data-sort="size"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(qa('.tr').map((x) => x.dataset.path)).toEqual(['/s/v/b.txt', '/s/v/a.txt'])
    expect(getDirView('/s/v')).toMatchObject({ view: 'list', sort: { key: 'size', desc: true } })
    w.unmount()
  })

  it('⌘+ / ⌘- 与 ⌘ 滚轮调卡片大小，⌘2 切到列表', async () => {
    vi.spyOn(Api, 'list').mockResolvedValue({ items })
    const { w } = await mountPane('/s/v')
    await flushPromises()
    const size = () => Number((q('.cgrid') as HTMLElement).style.getPropertyValue('--card-w').replace('px', ''))
    const before = size()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: '=', code: 'Equal', ctrlKey: true }))
    await flushPromises()
    expect(size()).toBe(before + 16)
    const wheel = new Event('wheel', { cancelable: true })
    Object.defineProperties(wheel, { deltaY: { value: 100 }, ctrlKey: { value: true }, metaKey: { value: false } })
    q('.area')!.dispatchEvent(wheel)
    await flushPromises()
    expect(size()).toBe(before + 8)
    for (let i = 0; i < 30; i++) window.dispatchEvent(new KeyboardEvent('keydown', { key: '=', code: 'Equal', ctrlKey: true }))
    await flushPromises()
    expect(size()).toBe(240)
    window.dispatchEvent(new KeyboardEvent('keydown', { key: '2', code: 'Digit2', ctrlKey: true }))
    await flushPromises()
    expect(q('.ltable')).not.toBeNull()
    w.unmount()
  })

  it('账号型存储根目录是桶列表：卡片显示地域与存储类别，列表默认列为桶名、地域、创建时间', async () => {
    vi.spyOn(Api, 'list').mockResolvedValue({ items: [
      ent('/tc/web-125', { is_dir: true, extra: { region: 'ap-guangzhou', storage_class: 'STANDARD', created: '2024-03-02T08:00:00Z' } }),
    ] })
    const { w } = await mountPane('/tc', [storage('tc', 'cos_account')])
    await flushPromises()
    expect(q('.card .meta')?.textContent).toBe('ap-guangzhou · STANDARD')
    expect(q('.card .bucket')).not.toBeNull()
    ;(q('[data-view="list"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(qa('.ltable .th').map((x) => x.textContent?.trim())).toEqual(['名称', '地域', '创建时间'])
    expect(q('.tr .td.c-region')?.textContent?.trim()).toBe('ap-guangzhou')
    expect(q('.tr .c-name .ld-ellipsis')?.textContent?.trim()).toBe('web-125')
    w.unmount()
  })
})

describe('应用内复制粘贴', () => {
  it('⌘C 记下选中的条目，在另一个目录 ⌘V 调 /fs/copy；跨存储转任务时提示已开始复制', async () => {
    vi.spyOn(Api, 'list').mockResolvedValue({ items: [ent('/s/a/x.txt')] })
    const m1 = await mountPane('/s/a')
    await flushPromises()
    ;(q('.card') as HTMLElement).click()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'c', code: 'KeyC', ctrlKey: true }))
    const clip = useClipboard()
    expect(clip.items.map((e) => e.path)).toEqual(['/s/a/x.txt'])
    expect(clip.mode).toBe('copy')
    // 第二个窗格（同一 pinia）粘贴到别处
    m1.pane.path = '/s/b'
    await flushPromises()
    vi.useFakeTimers()
    const copy = vi.spyOn(Api, 'copy').mockResolvedValue({ task: { id: 't1', spec: { kind: 'copy', src: '/s/a/x.txt', dst: '/s/b/x.txt' }, state: 'running' } as any })
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'v', code: 'KeyV', ctrlKey: true }))
    vi.advanceTimersByTime(100)
    vi.useRealTimers()
    await flushPromises()
    expect(copy).toHaveBeenCalledWith('/s/a/x.txt', '/s/b/x.txt', 'error')
    expect(JSON.stringify(useToast().items)).toContain('已开始复制 1 项')
    m1.w.unmount()
  })
})

describe('删除', () => {
  async function pressDelete(shift: boolean, choice: DeleteChoice, infoFails = false) {
    vi.spyOn(Api, 'list').mockResolvedValue({ items: [ent('/s/a/x.txt'), ent('/s/a/y.txt')] })
    const m = await mountPane('/s/a')
    await flushPromises()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'a', code: 'KeyA', ctrlKey: true }))
    await flushPromises()
    const info = infoFails
      ? vi.spyOn(Api, 'deleteInfo').mockRejectedValue(new ApiError(500, 'x', 'x'))
      : vi.spyOn(Api, 'deleteInfo').mockResolvedValue({ mode: 'native', days: 30, can_purge: true, items: [] })
    const remove = vi.spyOn(Api, 'remove').mockResolvedValue({})
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Delete', code: 'Delete', shiftKey: shift }))
    await flushPromises()
    const d = useDeleteDialog()
    expect(d.state.open).toBe(true)
    expect(d.state.title).toBe('删除 2 项？')
    const st = { preferPurge: d.state.preferPurge, model: { ...d.state.model } }
    d.resolve(choice)
    await flushPromises()
    m.w.unmount()
    return { info, remove, st }
  }

  it('Delete 先问 delete-info 再弹确认框；选「移到回收站」逐个删除且不带 permanent', async () => {
    const { info, remove, st } = await pressDelete(false, 'trash')
    expect(info).toHaveBeenCalledWith(['/s/a/x.txt', '/s/a/y.txt'])
    expect(st.preferPurge).toBe(false)
    expect(remove.mock.calls).toEqual([['/s/a/x.txt', false], ['/s/a/y.txt', false]])
    expect(JSON.stringify(useToast().items)).toContain('已将 2 个项目移到回收站')
  })

  it('Shift+Delete 默认焦点在彻底删除；选「彻底删除」带 permanent', async () => {
    const { remove, st } = await pressDelete(true, 'purge')
    expect(st.preferPurge).toBe(true)
    expect(remove.mock.calls).toEqual([['/s/a/x.txt', true], ['/s/a/y.txt', true]])
    expect(JSON.stringify(useToast().items)).toContain('已彻底删除 2 个项目')
  })

  it('delete-info 失败时照样给两个按钮；取消则不删除', async () => {
    const { remove, st } = await pressDelete(false, null, true)
    expect([st.model.canTrash, st.model.canPurge, st.model.emulated]).toEqual([true, true, false])
    expect(remove).not.toHaveBeenCalled()
  })
})
