// 外观偏好、目录视图记忆、目录缓存、文件列表排序与列、冲突处理、品牌色（docs/design.md §3、§5、§6、§7、§8）。
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Entry } from '@/api/types'
import { ApiError } from '@/api/client'
import { CARD_DEFAULT, CARD_MAX, CARD_MIN, clampCard, displayName, prefs, resetPrefs, sanitizePrefs, visibleByPrefs } from './prefs'
import { _reloadDirViews, clearDirViews, getDirView, setDirView, MAX_DIRS } from './viewState'
import { getCached, invalidate, putCached, clearCache, cacheSize, MAX } from './dirCache'
import { DEFAULT_COLUMNS, isBucketDir, sanitizeColumns, sortEntries, toggleColumn, firstHash } from './fileList'
import { runWithConflicts } from './conflict'
import { fileCategory, fileTagLabel, hasThumb } from './filetype'
import { abbrev, brandColor } from './brand'

const e = (name: string, o: Partial<Entry> = {}): Entry => ({ path: '/s/' + name, name, is_dir: false, size: 0, mod_time: '2026-01-01T00:00:00Z', ...o })

describe('外观偏好', () => {
  it('卡片大小限制在 96–240，非法值回到默认', () => {
    expect(clampCard(50)).toBe(CARD_MIN)
    expect(clampCard(999)).toBe(CARD_MAX)
    expect(clampCard(150.4)).toBe(150)
    expect(clampCard('abc')).toBe(CARD_DEFAULT)
    expect(clampCard(null)).toBe(CARD_DEFAULT)
  })
  it('读回的偏好逐项校验', () => {
    expect(sanitizePrefs({ accent: 'pink', density: 'x', defaultView: 'list', defaultCardSize: 10, showHidden: 'yes', showExt: false })).toEqual({
      accent: 'lemon', density: 'comfortable', defaultView: 'list', defaultCardSize: CARD_MIN, showHidden: false, showExt: false,
    })
    expect(sanitizePrefs(null).defaultView).toBe('card')
    expect(sanitizePrefs({ accent: 'indigo' }).accent).toBe('indigo')
  })
  it('隐藏文件与扩展名', () => {
    expect(visibleByPrefs('.env', false)).toBe(false)
    expect(visibleByPrefs('.env', true)).toBe(true)
    expect(displayName('报告.docx', false, false)).toBe('报告')
    expect(displayName('archive.tar.gz', false, false)).toBe('archive.tar')
    expect(displayName('.env', false, false)).toBe('.env')
    expect(displayName('a.b', true, false)).toBe('a.b')
    expect(displayName('报告.docx', false, true)).toBe('报告.docx')
  })
})

describe('每个目录记住视图、排序与卡片大小', () => {
  beforeEach(() => {
    localStorage.clear()
    _reloadDirViews()
    resetPrefs()
  })
  it('没记过的目录用默认，子目录沿用最近上级的设置', () => {
    prefs.defaultView = 'list'
    expect(getDirView('/oss/a').view).toBe('list')
    setDirView('/oss', { view: 'card', size: 200 })
    expect(getDirView('/oss/a/b')).toMatchObject({ view: 'card', size: 200 })
    setDirView('/oss/a', { sort: { key: 'size', desc: true } })
    expect(getDirView('/oss/a/b')).toMatchObject({ view: 'card', size: 200, sort: { key: 'size', desc: true } })
    expect(getDirView('/oss')).toMatchObject({ sort: { key: 'name', desc: false } })
    expect(getDirView('/OSS/A').sort.key).toBe('size')
  })
  it('写入 localStorage 并能读回；超过上限丢掉最久的', async () => {
    vi.useFakeTimers()
    setDirView('/x', { view: 'list', size: 9999 })
    vi.advanceTimersByTime(1000)
    vi.useRealTimers()
    _reloadDirViews()
    expect(getDirView('/x')).toMatchObject({ view: 'list', size: CARD_MAX })
    for (let i = 0; i < MAX_DIRS + 5; i++) setDirView('/d' + i, { size: 100 })
    expect(getDirView('/d' + (MAX_DIRS + 4)).size).toBe(100)
    clearDirViews()
    expect(getDirView('/d1').size).toBe(prefs.defaultCardSize)
  })
  it('localStorage 抛错时照常工作', () => {
    vi.useFakeTimers()
    vi.stubGlobal('localStorage', { getItem: () => { throw new Error('denied') }, setItem: () => { throw new Error('quota') } })
    try {
      expect(() => setDirView('/y', { view: 'list' })).not.toThrow()
      expect(() => vi.advanceTimersByTime(1000)).not.toThrow()
      expect(getDirView('/y').view).toBe('list')
    } finally {
      vi.unstubAllGlobals()
      vi.useRealTimers()
    }
  })
})

describe('目录缓存（先显示上次内容）', () => {
  it('存取、失效、超出上限丢最久没用的', () => {
    clearCache()
    putCached('/A', [e('x')], 'c1')
    expect(getCached('/a')?.items[0].name).toBe('x')
    expect(getCached('/a')?.cursor).toBe('c1')
    invalidate('/a')
    expect(getCached('/a')).toBeUndefined()
    for (let i = 0; i < MAX + 3; i++) putCached('/d' + i, [])
    expect(cacheSize()).toBe(MAX)
    expect(getCached('/d0')).toBeUndefined()
    expect(getCached('/d' + (MAX + 2))).toBeDefined()
  })
})

describe('排序与列', () => {
  const list = [e('b.txt', { size: 5 }), e('A', { is_dir: true }), e('a10.pdf', { size: 50 }), e('a2.zip', { size: 1 })]
  it('文件夹在前，名称自然排序，可按大小倒序', () => {
    expect(sortEntries(list, 'name', false).map((x) => x.name)).toEqual(['A', 'a2.zip', 'a10.pdf', 'b.txt'])
    expect(sortEntries(list, 'size', true).map((x) => x.name)).toEqual(['A', 'a10.pdf', 'b.txt', 'a2.zip'])
  })
  it('桶列表按地域与创建时间排序', () => {
    const b = [e('x', { is_dir: true, extra: { region: 'ap-shanghai', created: '2024-01-01' } }), e('y', { is_dir: true, extra: { region: 'ap-beijing', created: '2025-01-01' } })]
    expect(sortEntries(b, 'region', false).map((x) => x.name)).toEqual(['y', 'x'])
    expect(sortEntries(b, 'created', true).map((x) => x.name)).toEqual(['y', 'x'])
  })
  it('账号型存储的根目录是桶列表', () => {
    expect(isBucketDir('/腾讯云', 'cos_account')).toBe(true)
    expect(isBucketDir('/腾讯云/bkt', 'cos_account')).toBe(false)
    expect(isBucketDir('/oss', 'oss')).toBe(false)
    expect(isBucketDir('/s3', 's3_account')).toBe(true)
  })
  it('列设置：名称列不能隐藏，未知列丢弃，顺序按定义', () => {
    const p = sanitizeColumns({ visible: { files: ['kind', 'bogus', 'size'] }, widths: { name: 5, size: 120, x: 3 } })
    expect(p.visible.files).toEqual(['name', 'kind', 'size'])
    expect(p.visible.buckets).toEqual(DEFAULT_COLUMNS.buckets)
    expect(p.widths).toEqual({ name: 160, size: 120 })
    const q = toggleColumn(p, 'files', 'mod_time')
    expect(q.visible.files).toEqual(['name', 'mod_time', 'size', 'kind'])
    expect(toggleColumn(q, 'files', 'name')).toBe(q)
    expect(toggleColumn(q, 'files', 'kind').visible.files).toEqual(['name', 'mod_time', 'size'])
  })
  it('哈希列取第一个算法', () => {
    expect(firstHash(e('x', { hashes: { sha1: 'b', md5: 'a' } }))).toBe('md5:a')
    expect(firstHash(e('x'))).toBe('')
  })
})

describe('文件标签与缩略图', () => {
  it('按类型分类着色', () => {
    expect(fileCategory(e('a.pdf'))).toBe('pdf')
    expect(fileCategory(e('a.docx'))).toBe('doc')
    expect(fileCategory(e('a.xlsx'))).toBe('sheet')
    expect(fileCategory(e('a.pptx'))).toBe('slide')
    expect(fileCategory(e('a.7z'))).toBe('archive')
    expect(fileCategory(e('a.go'))).toBe('code')
    expect(fileCategory(e('a.mp4'))).toBe('video')
    expect(fileCategory(e('a.bin'))).toBe('other')
    expect(fileCategory(e('d', { is_dir: true }))).toBe('folder')
    expect(fileCategory(e('d', { is_dir: true }), true)).toBe('bucket')
    expect(fileTagLabel('archive.tar.gz')).toBe('GZ')
    expect(fileTagLabel('x.markdown')).toBe('MARK')
  })
  it('只给不太大的图片取缩略图', () => {
    expect(hasThumb(e('a.png', { size: 1000 }))).toBe(true)
    expect(hasThumb(e('a.png', { size: 50 * 1024 * 1024 }))).toBe(false)
    expect(hasThumb(e('a.pdf'))).toBe(false)
  })
})

describe('同名冲突', () => {
  const exists = () => new ApiError(409, 'already_exists', '已存在')
  it('遇到同名才问；勾选「对其余项同样处理」后不再问', async () => {
    const ask = vi.fn().mockResolvedValue({ choice: 'rename', all: true })
    const calls: string[] = []
    const mk = (name: string, clash: boolean) => ({
      name, dir: 'd', run: async (c: string) => {
        calls.push(`${name}:${c}`)
        if (clash && c === 'error') throw exists()
        return name
      },
    })
    const r = await runWithConflicts([mk('a', false), mk('b', true), mk('c', true)], ask)
    expect(ask).toHaveBeenCalledTimes(1)
    expect(calls).toEqual(['a:error', 'b:error', 'b:rename', 'c:rename'])
    expect(r.done).toEqual(['a', 'b', 'c'])
  })
  it('跳过、取消与其他错误', async () => {
    const ask = vi.fn().mockResolvedValueOnce({ choice: 'skip', all: false }).mockResolvedValueOnce({ choice: 'cancel', all: false })
    const clash = (name: string) => ({ name, dir: 'd', run: async (c: string) => { if (c === 'error') throw exists(); return name } })
    const boom = { name: 'x', dir: 'd', run: async () => { throw new ApiError(500, 'internal', 'x') } }
    const r = await runWithConflicts([boom, clash('a'), clash('b'), clash('c')], ask)
    expect(r.failed.map((f) => f.name)).toEqual(['x'])
    expect(r.skipped).toBe(1 + 2)
    expect(r.canceled).toBe(true)
  })
})

describe('侧栏品牌色方块', () => {
  it('两字以内缩写', () => {
    expect(abbrev('百度网盘')).toBe('百度')
    expect(abbrev('oss-prod')).toBe('OP')
    expect(abbrev('nas')).toBe('Na')
    expect(abbrev('')).toBe('?')
  })
  it('已知驱动用品牌色，未知的按名字稳定取色', () => {
    expect(brandColor('baidu', 'x')).toBe('#2468F2')
    expect(brandColor('unknown', 'abc')).toBe(brandColor('unknown', 'abc'))
  })
})
