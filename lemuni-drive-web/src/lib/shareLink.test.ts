// 「打开分享链接」的纯逻辑：粘贴预判、提取码识别、目录树勾选（父子联动、拆分）、已选统计、转存参数、默认目标。
import { beforeEach, describe, expect, it } from 'vitest'
import type { ShareEntry } from '@/api/types'
import {
  allSelected, checkState, collapse, defaultTarget, dirsToCompleteBeforeUncheck, emptyTree, extractPassword, isChecked, lastSaveDir, maybeShareText,
  mergePage, providerMark, rememberSaveDir, saveSelection, selectAll, summarize, toggleSelect,
} from './shareLink'

const f = (path: string, size = 10): ShareEntry => ({ path, name: path.split('/').pop()!, is_dir: false, size, id: path })
const d = (path: string): ShareEntry => ({ path, name: path.split('/').pop()!, is_dir: true, size: -1, id: path })

/** /A（a1 a2 /A/B（b1））、/c */
function sample() {
  const tr = emptyTree('/')
  mergePage(tr, '/', [d('/A'), f('/c', 5)], undefined, true)
  mergePage(tr, '/A', [f('/A/a1', 1), f('/A/a2', 2), d('/A/B')], undefined, true)
  mergePage(tr, '/A/B', [f('/A/B/b1', 4)], undefined, true)
  return tr
}

describe('粘贴预判', () => {
  it('有地址或已知网盘域名时才去解析', () => {
    expect(maybeShareText('https://pan.baidu.com/s/1abc')).toBe(true)
    expect(maybeShareText('链接：pan.quark.cn/s/9f3c 提取码：q7Zx')).toBe(true)
    expect(maybeShareText('115cdn.com/s/swz8k1a3n7x')).toBe(true)
    expect(maybeShareText('只是一段普通文字')).toBe(false)
    expect(maybeShareText('')).toBe(false)
    expect(maybeShareText('x'.repeat(9000) + ' https://pan.baidu.com/s/1')).toBe(false)
  })
})

describe('提取码识别', () => {
  it('地址参数优先', () => {
    expect(extractPassword('https://pan.baidu.com/s/1abc?pwd=lm8k 提取码：zzzz')).toBe('lm8k')
    expect(extractPassword('https://115cdn.com/s/swz8k?password=x9k2')).toBe('x9k2')
  })
  it('链接后 60 个字符内的「提取码 / 访问码 / code」', () => {
    expect(extractPassword('链接: https://pan.quark.cn/s/9f3c2a1b7e8d 提取码：q7Zx 复制这段内容后打开夸克')).toBe('q7Zx')
    expect(extractPassword('https://cloud.189.cn/t/abc（访问码：ab12）')).toBe('ab12')
    expect(extractPassword('https://www.alipan.com/s/Xk2 code: 9k2m')).toBe('9k2m')
  })
  it('写在链接前面的也认，太远的不认', () => {
    expect(extractPassword('提取码：w8e2 链接：https://pan.baidu.com/s/1abc')).toBe('w8e2')
    expect(extractPassword('https://pan.baidu.com/s/1abc' + '。'.repeat(70) + '提取码：w8e2')).toBe('')
  })
  it('多个链接时按规范化地址找对应的那一段', () => {
    const text = 'A：https://pan.baidu.com/s/1aaa?pwd=aaaa B：https://pan.quark.cn/s/bbbb 提取码：bq12'
    expect(extractPassword(text, 'https://pan.quark.cn/s/bbbb')).toBe('bq12')
    expect(extractPassword(text, 'https://pan.baidu.com/s/1aaa')).toBe('aaaa')
  })
  it('长度不在 4–8 位的不算', () => {
    expect(extractPassword('https://pan.baidu.com/s/1abc 提取码：ab')).toBe('')
    expect(extractPassword('https://pan.baidu.com/s/1abc 提取码：abcdefghij')).toBe('')
  })
})

describe('目录树勾选', () => {
  it('勾选目录后子孙都显示选中，父目录显示半选', () => {
    const tr = sample()
    const sel = toggleSelect(tr, new Set(), '/A/B')
    expect([...sel]).toEqual(['/A/B'])
    expect(isChecked(sel, '/A/B/b1')).toBe(true)
    expect(checkState(sel, '/A')).toBe('some')
    expect(checkState(sel, '/c')).toBe('none')
  })
  it('勾选父目录时去掉已单独勾选的子孙', () => {
    const tr = sample()
    let sel = toggleSelect(tr, new Set(), '/A/a1')
    sel = toggleSelect(tr, sel, '/A')
    expect([...sel]).toEqual(['/A'])
  })
  it('目录里的子条目全选中时合并为目录', () => {
    const tr = sample()
    let sel = toggleSelect(tr, new Set(), '/A/a1')
    sel = toggleSelect(tr, sel, '/A/a2')
    sel = toggleSelect(tr, sel, '/A/B/b1')
    expect([...sel]).toEqual(['/A'])
  })
  it('取消「因父目录选中而选中」的条目：父目录拆成其余兄弟（逐级）', () => {
    const tr = sample()
    let sel = toggleSelect(tr, new Set(), '/A')
    expect(dirsToCompleteBeforeUncheck(tr, sel, '/A/B/b1')).toEqual([])
    sel = toggleSelect(tr, sel, '/A/B/b1')
    expect([...sel].sort()).toEqual(['/A/a1', '/A/a2'])
    expect(checkState(sel, '/A')).toBe('some')
    expect(checkState(sel, '/A/B')).toBe('none')
  })
  it('父目录还有没读完的分页时，先要读完才能拆', () => {
    const tr = emptyTree('/')
    mergePage(tr, '/', [d('/A')], undefined, true)
    mergePage(tr, '/A', [f('/A/x'), f('/A/y')], '100', true)
    const sel = toggleSelect(tr, new Set(), '/A')
    expect(dirsToCompleteBeforeUncheck(tr, sel, '/A/x')).toEqual(['/A'])
    mergePage(tr, '/A', [f('/A/z')], undefined, false)
    expect(dirsToCompleteBeforeUncheck(tr, sel, '/A/x')).toEqual([])
    expect([...toggleSelect(tr, sel, '/A/x')].sort()).toEqual(['/A/y', '/A/z'])
  })
  it('没读完的目录即使已加载的子条目都选中也不合并', () => {
    const tr = emptyTree('/')
    mergePage(tr, '/', [d('/A')], undefined, true)
    mergePage(tr, '/A', [f('/A/x')], '1', true)
    const sel = collapse(tr, new Set(['/A/x']))
    expect([...sel]).toEqual(['/A/x'])
  })
  it('分页追加不重复', () => {
    const tr = emptyTree('/')
    mergePage(tr, '/', [f('/a'), f('/b')], '2', true)
    mergePage(tr, '/', [f('/b'), f('/c')], undefined, false)
    expect(tr.dirs.get('/')!.children).toEqual(['/a', '/b', '/c'])
    expect(tr.dirs.get('/')!.complete).toBe(true)
  })
})

describe('全选、统计与转存参数', () => {
  it('全选根目录：all=true；部分选择：列出分享内路径', () => {
    const tr = sample()
    const all = selectAll(tr, true)
    expect(allSelected(tr, all)).toBe(true)
    expect(saveSelection(tr, all, false)).toEqual({ all: true })
    expect(saveSelection(tr, new Set(['/c', '/A/a1']), false)).toEqual({ paths: ['/A/a1', '/c'] })
    expect(selectAll(tr, false).size).toBe(0)
  })
  it('根没读完时点「全选」也转存整个分享；链接指向子目录时转存该目录', () => {
    const tr = emptyTree('/')
    mergePage(tr, '/', [f('/a')], '1', true)
    expect(saveSelection(tr, selectAll(tr, true), true)).toEqual({ all: true })
    const sub = emptyTree('/sub')
    mergePage(sub, '/sub', [f('/sub/a')], undefined, true)
    expect(saveSelection(sub, selectAll(sub, true), true)).toEqual({ paths: ['/sub'] })
  })
  it('统计：读完的目录算出大小，没展开的目录标为下限', () => {
    const tr = sample()
    expect(summarize(tr, new Set(['/A']))).toEqual({ files: 0, dirs: 1, size: 7, partial: false })
    expect(summarize(tr, new Set(['/c', '/A/a2']))).toEqual({ files: 2, dirs: 0, size: 7, partial: false })
    const tr2 = emptyTree('/')
    mergePage(tr2, '/', [d('/X'), f('/y', 3)], undefined, true)
    expect(summarize(tr2, new Set(['/X', '/y']))).toEqual({ files: 1, dirs: 1, size: 3, partial: true })
  })
  it('整个分享且网盘给了统计时用网盘的数字', () => {
    const tr = sample()
    const info = { file_count: 159, total_size: 6_000_000, title: 't' }
    expect(summarize(tr, selectAll(tr, true), info, true)).toEqual({ files: 159, dirs: 0, size: 6_000_000, partial: false })
  })
})

describe('默认目标位置', () => {
  beforeEach(() => localStorage.clear())
  it('同网盘第一个可转存的存储；记住每个存储上次转存的目录', () => {
    expect(defaultTarget([])).toBe('')
    expect(defaultTarget(['百度网盘-工作', '百度2'])).toBe('/百度网盘-工作')
    rememberSaveDir('/百度网盘-工作/转存/课程')
    expect(defaultTarget(['百度网盘-工作'])).toBe('/百度网盘-工作/转存/课程')
    expect(lastSaveDir('百度2')).toBe('/百度2')
  })
})

describe('网盘图标上的字', () => {
  it('字母数字开头的用这一段，其余用两字缩写', () => {
    expect(providerMark('115 网盘')).toBe('115')
    expect(providerMark('123 云盘')).toBe('123')
    expect(providerMark('UC 网盘')).toBe('UC')
    expect(providerMark('百度网盘')).toBe('百度')
    expect(providerMark('PikPak')).toBe('Pi')
  })
})
