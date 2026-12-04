import { describe, expect, it } from 'vitest'
import zh from './zh-CN'
import en from './en'

function keys(o: any, prefix = ''): string[] {
  return Object.entries(o).flatMap(([k, v]) => (v && typeof v === 'object' ? keys(v, prefix + k + '.') : [prefix + k]))
}

describe('词条', () => {
  it('中英文结构一致', () => {
    expect(keys(en).sort()).toEqual(keys(zh).sort())
  })
  it('不含 emoji', () => {
    const re = /[\u{1F300}-\u{1FAFF}\u{2600}-\u{27BF}]/u
    for (const s of [JSON.stringify(zh), JSON.stringify(en)]) expect(re.test(s)).toBe(false)
  })
})
