// 侧栏存储卡片（docs/design.md §2、§4、§8）与标签页持久化；列表视图的列设置。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { defineComponent, h } from 'vue'
import { i18n, setLocale } from '@/i18n'
import { Api } from '@/api/endpoints'
import type { Entry } from '@/api/types'
import { useTabs } from '@/stores/tabs'
import { useStorages } from '@/stores/storages'
import SideStorages from './SideStorages.vue'
import ListTable from '@/components/files/ListTable.vue'

const ent = (path: string, o: Partial<Entry> = {}): Entry => ({ path, name: path.split('/').pop()!, is_dir: true, size: 0, mod_time: '', ...o })

async function setup() {
  const pinia = createPinia()
  setActivePinia(pinia)
  vi.spyOn(useStorages(), 'ensure').mockResolvedValue()
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/files/:path(.*)*', name: 'files', component: defineComponent({ render: () => h('div') }) },
    { path: '/transfers', name: 'transfers', component: defineComponent({ render: () => h('div') }) },
    { path: '/settings/storages', name: 'storages', component: defineComponent({ render: () => h('div') }) },
  ] })
  await router.push('/transfers')
  await router.isReady()
  return { pinia, router }
}

beforeEach(() => {
  setLocale('zh-CN')
  localStorage.clear()
})
afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

describe('侧栏存储卡片', () => {
  it('每个存储一张卡片：缩写方块、容量或「N 个存储桶」、需要重新登录徽标；没有「全部文件」', async () => {
    const { pinia, router } = await setup()
    vi.spyOn(Api, 'list').mockImplementation(async (p) => {
      if (p === '/') return { items: [
        ent('/oss-prod', { kind: 'storage', driver: 'oss', status: 'ok' }),
        ent('/腾讯云', { kind: 'storage', driver: 'cos_account', status: 'ok' }),
        ent('/百度网盘', { kind: 'storage', driver: 'baidu', status: 'auth_expired' }),
      ] }
      if (p === '/腾讯云') return { items: [ent('/腾讯云/a'), ent('/腾讯云/b'), ent('/腾讯云/c')] }
      return { items: [] }
    })
    vi.spyOn(Api, 'quota').mockResolvedValue({ total: 1000 * 1024 ** 3, used: 250 * 1024 ** 3, free: 0, trash: 0 })
    const w = mount(SideStorages, { global: { plugins: [i18n, pinia, router] }, attachTo: document.body })
    await flushPromises()
    const cards = Array.from(document.querySelectorAll('[data-storage]')) as HTMLElement[]
    expect(cards.map((c) => c.dataset.storage)).toEqual(['oss-prod', '腾讯云', '百度网盘'])
    expect(cards[0].querySelector('.sq')?.textContent?.trim()).toBe('OP')
    expect(cards[0].querySelector('.sub')?.textContent).toBe('已用 250 GB / 1000 GB')
    expect(cards[0].querySelector('.bar span')?.getAttribute('style')).toContain('width: 25%')
    expect(cards[1].querySelector('.sub')?.textContent).toBe('3 个存储桶')
    expect(cards[2].querySelector('.warnb')).not.toBeNull()
    expect(document.body.textContent).not.toContain('全部文件')
    expect(document.querySelector('[data-add-storage]')).not.toBeNull()
    w.unmount()
  })

  it('点存储回到它上次打开的目录；⌘ / Ctrl 点击在新标签打开', async () => {
    const { pinia, router } = await setup()
    vi.spyOn(Api, 'list').mockResolvedValue({ items: [ent('/oss', { kind: 'storage', driver: 's3' }), ent('/nas', { kind: 'storage', driver: 'webdav' })] })
    vi.spyOn(Api, 'quota').mockRejectedValue(new Error('x'))
    const tabs = useTabs()
    tabs.navigate('/oss/releases/v2')
    tabs.navigate('/nas')
    const w = mount(SideStorages, { global: { plugins: [i18n, pinia, router] }, attachTo: document.body })
    await flushPromises()
    ;(document.querySelector('[data-storage="oss"]') as HTMLElement).click()
    await flushPromises()
    expect(tabs.focused.path).toBe('/oss/releases/v2')
    expect(router.currentRoute.value.name).toBe('files')
    ;(document.querySelector('[data-storage="nas"]') as HTMLElement).dispatchEvent(new MouseEvent('click', { bubbles: true, ctrlKey: true }))
    await flushPromises()
    expect(tabs.state.tabs).toHaveLength(2)
    expect(tabs.focused.path).toBe('/nas')
    expect(document.querySelector('[data-storage="nas"]')?.classList.contains('on')).toBe(true)
    w.unmount()
  })
})

describe('标签页持久化', () => {
  it('标签、分屏与各存储上次目录写入 localStorage，重开恢复；存储读写失败时照常工作', async () => {
    vi.useFakeTimers()
    setActivePinia(createPinia())
    const a = useTabs()
    a.navigate('/oss/x')
    a.openTab('/nas/photos')
    a.toggleSplit()
    await Promise.resolve()
    vi.advanceTimersByTime(500)
    vi.useRealTimers()
    setActivePinia(createPinia())
    const b = useTabs()
    expect(b.state.tabs).toHaveLength(2)
    expect(b.active.panes.map((p) => p.path)).toEqual(['/nas/photos', '/nas/photos'])
    expect(b.storageTarget('oss')).toBe('/oss/x')
    expect(b.takeFresh()).toBe(false)

    const deny = () => {
      throw new Error('denied')
    }
    vi.stubGlobal('localStorage', { getItem: deny, setItem: deny, removeItem: deny })
    try {
      setActivePinia(createPinia())
      const c = useTabs()
      expect(c.state.tabs).toHaveLength(1)
      expect(c.navigate('/oss')).toBe(true)
    } finally {
      vi.unstubAllGlobals()
    }
  })
})

describe('列表视图的列', () => {
  it('右键表头选择显示的列、双击分隔线恢复默认宽度、表头显示排序方向', async () => {
    setActivePinia(createPinia())
    const w = mount(ListTable, {
      props: {
        entries: [ent('/s/a', { is_dir: false, size: 3, hashes: { md5: 'abc' } })], selected: [], columns: ['name', 'size', 'hash'], widths: { size: 300 },
        sort: { key: 'size', desc: true }, context: 'files', menuFor: () => [],
      },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
    expect(w.find('.ltable').attributes('style')).toContain('300px')
    expect(w.find('.th.on').attributes('aria-sort')).toBe('descending')
    expect(w.find('.td.mono').text()).toBe('md5:abc')
    await w.find('[data-resize="size"]').trigger('dblclick')
    expect(w.emitted('resize')?.[0]).toEqual(['size', 104])
    await w.find('[data-sort="size"]').trigger('click')
    expect(w.emitted('sort')?.[0]).toEqual(['size'])
    await w.find('.thead').trigger('contextmenu', { clientX: 10, clientY: 10 })
    await flushPromises()
    const items = Array.from(document.querySelectorAll('.ld-menu-item')) as HTMLElement[]
    expect(items.map((x) => x.textContent?.trim())).toContain('种类')
    items.find((x) => x.textContent?.trim() === '种类')!.click()
    await flushPromises()
    expect(w.emitted('toggleColumn')?.[0]).toEqual(['kind'])
    w.unmount()
  })
})
