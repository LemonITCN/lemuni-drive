// 删除确认框（docs/spec.md §8.3「删除确认」）：三种回收站方式下的按钮与说明图标。
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { i18n, setLocale } from '@/i18n'
import type { DeleteInfo, TrashMode } from '@/api/types'
import { deleteDialog, deleteModel, type DeleteChoice } from '@/lib/deleteConfirm'
import DeleteConfirm from './DeleteConfirm.vue'

const item = (path: string, mode: TrashMode, can_purge = true) => ({ path, mode, days: 30, can_purge })
const info = (mode: TrashMode, items: DeleteInfo['items'], can_purge = true, days = 30): DeleteInfo => ({ mode, days, can_purge, items })

describe('deleteModel', () => {
  it('接口失败时照样给两个按钮，不显示说明图标', () => {
    const m = deleteModel(null)
    expect([m.canTrash, m.canPurge, m.emulated]).toEqual([true, true, false])
  })
  it('native：两个按钮，没有说明图标', () => {
    const m = deleteModel(info('native', [item('/百度网盘/a.txt', 'native')]))
    expect([m.canTrash, m.canPurge, m.emulated, m.days]).toEqual([true, true, false, 30])
  })
  it('emulated：两个按钮，有说明图标，不列存储名', () => {
    const m = deleteModel(info('emulated', [item('/oss/a', 'emulated')]))
    expect([m.canTrash, m.canPurge, m.emulated]).toEqual([true, true, true])
    expect(m.emulatedStorages).toEqual([])
  })
  it('off：只有彻底删除', () => {
    const m = deleteModel(info('off', [item('/oss/a', 'off')], true, 0))
    expect([m.canTrash, m.canPurge, m.emulated, m.off]).toEqual([false, true, false, true])
  })
  it('can_purge=false 时没有彻底删除', () => {
    const m = deleteModel(info('native', [item('/b/a', 'native', false)], false))
    expect([m.canTrash, m.canPurge]).toEqual([true, false])
  })
  it('mixed：列出模拟回收站的存储（去重、最多 3 个）', () => {
    const m = deleteModel(info('mixed', [
      item('/百度网盘/x', 'native'), item('/oss/a', 'emulated'), item('/oss/b', 'emulated'),
      item('/dav/c', 'emulated'), item('/s3/d', 'emulated'), item('/cos/e', 'emulated'),
    ]))
    expect(m.emulated).toBe(true)
    expect(m.emulatedStorages).toEqual(['oss', 'dav', 's3'])
    expect(m.emulatedCount).toBe(4)
  })
  it('mixed 但没有模拟回收站的条目时不显示说明图标', () => {
    const m = deleteModel(info('mixed', [item('/百度网盘/x', 'native'), item('/oss/a', 'off')]))
    expect([m.canTrash, m.emulated]).toEqual([true, false])
  })
})

describe('DeleteConfirm 组件', () => {
  let w: VueWrapper
  beforeEach(() => {
    setLocale('zh-CN')
    w = mount(DeleteConfirm, { global: { plugins: [i18n] }, attachTo: document.body })
  })
  afterEach(() => {
    w.unmount()
    document.body.innerHTML = ''
  })
  const has = (k: string) => !!document.querySelector(`[data-test="${k}"]`)
  const text = () => document.body.textContent || ''
  async function open(i: DeleteInfo | null, title = '删除“a.txt”？') {
    const p = deleteDialog({ title, info: i })
    await flushPromises()
    return { p }
  }

  it('native：移到回收站 + 彻底删除 + 取消，无 i', async () => {
    await open(info('native', [item('/百度网盘/a.txt', 'native')]))
    expect(text()).toContain('删除“a.txt”？')
    expect([has('trash'), has('purge'), has('cancel'), has('emulated-info')]).toEqual([true, true, true, false])
    expect(text()).toContain('保留 30 天')
  })

  it('emulated：有 i，点开显示 .lemuni-trash 说明', async () => {
    await open(info('emulated', [item('/oss/a', 'emulated')]))
    expect([has('trash'), has('purge'), has('emulated-info')]).toEqual([true, true, true])
    ;(document.querySelector('[data-test="emulated-info"] button') as HTMLElement).click()
    await flushPromises()
    expect(text()).toContain('.lemuni-trash')
    expect(text()).toContain('保留 30 天后才真正删除')
  })

  it('mixed：i 的说明里列出存储名', async () => {
    await open(info('mixed', [item('/百度网盘/x', 'native'), item('/oss/a', 'emulated')]))
    ;(document.querySelector('[data-test="emulated-info"] button') as HTMLElement).click()
    await flushPromises()
    expect(document.querySelector('[data-test="emulated-storages"]')?.textContent).toContain('「oss」')
  })

  it('off：只有彻底删除与取消，说明回收站已关闭', async () => {
    await open(info('off', [item('/oss/a', 'off')], true, 0))
    expect([has('trash'), has('purge'), has('cancel'), has('emulated-info')]).toEqual([false, true, true, false])
    expect(text()).toContain('回收站已关闭')
  })

  it('接口失败：两个按钮，无 i', async () => {
    await open(null)
    expect([has('trash'), has('purge'), has('emulated-info')]).toEqual([true, true, false])
  })

  it('按钮返回对应选择', async () => {
    const choices: DeleteChoice[] = []
    let { p } = await open(info('native', [item('/b/a', 'native')]))
    ;(document.querySelector('[data-test="purge"]') as HTMLElement).click()
    choices.push(await p)
    ;({ p } = await open(info('native', [item('/b/a', 'native')])))
    ;(document.querySelector('[data-test="trash"]') as HTMLElement).click()
    choices.push(await p)
    ;({ p } = await open(info('native', [item('/b/a', 'native')])))
    ;(document.querySelector('[data-test="cancel"]') as HTMLElement).click()
    choices.push(await p)
    expect(choices).toEqual(['purge', 'trash', null])
  })
})
