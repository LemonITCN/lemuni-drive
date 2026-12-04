import { describe, expect, it } from 'vitest'
import { baseName, isWithin, joinPath, normalizePath, parentPath, validName } from './path'
import { nextRuns, parseCron } from './cron'
import { pollDelayMs } from './format'
import { mcpSnippets, mcpURL } from './mcpSnippets'
import { previewKind } from './filetype'

describe('路径', () => {
  it('规范化与校验', () => {
    expect(normalizePath('')).toBe('/')
    expect(normalizePath('//a//b/')).toBe('/a/b')
    expect(normalizePath('/a/./b')).toBeNull()
    expect(normalizePath('/a/../b')).toBeNull()
    expect(normalizePath('/a\\b')).toBeNull()
    expect(normalizePath('/a\u0000b')).toBeNull()
  })
  it('拼接与拆分', () => {
    expect(joinPath('/', 'a')).toBe('/a')
    expect(joinPath('/a/', 'b/c')).toBe('/a/b/c')
    expect(parentPath('/a/b')).toBe('/a')
    expect(parentPath('/a')).toBe('/')
    expect(baseName('/a/b.txt')).toBe('b.txt')
    expect(isWithin('/a/b', '/a')).toBe(true)
    expect(isWithin('/ab', '/a')).toBe(false)
    expect(validName('a.txt')).toBe(true)
    expect(validName('a/b')).toBe(false)
    expect(validName('..')).toBe(false)
  })
})

describe('cron', () => {
  it('校验', () => {
    expect(parseCron('0 2 * * *')).not.toBeNull()
    expect(parseCron('*/15 9-18 * * 1-5')).not.toBeNull()
    expect(parseCron('60 * * * *')).toBeNull()
    expect(parseCron('0 2 * *')).toBeNull()
    expect(parseCron('a b c d e')).toBeNull()
  })
  it('下次运行时间', () => {
    const from = new Date(2026, 11, 4, 10, 30)
    const r = nextRuns('0 2 * * *', 2, from)
    expect(r.map((d) => [d.getDate(), d.getHours(), d.getMinutes()])).toEqual([[5, 2, 0], [6, 2, 0]])
    const w = nextRuns('0 9 * * 1', 1, from) // 2026-12-04 是周五
    expect([w[0].getDate(), w[0].getDay()]).toEqual([7, 1])
    expect(nextRuns('*/15 * * * *', 1, from)[0].getMinutes()).toBe(45)
  })
})

describe('其他', () => {
  it('轮询间隔兼容纳秒、毫秒、秒', () => {
    expect(pollDelayMs(2_000_000_000)).toBe(2000)
    expect(pollDelayMs(1500)).toBe(1500)
    expect(pollDelayMs(3)).toBe(3000)
    expect(pollDelayMs(undefined)).toBe(2000)
    expect(pollDelayMs(1e12)).toBe(10000)
  })
  it('MCP 接入配置片段', () => {
    expect(mcpURL('https://d.example.com/', 'http://x')).toBe('https://d.example.com/mcp')
    expect(mcpURL('', 'https://h:8443')).toBe('https://h:8443/mcp')
    const s = mcpSnippets('https://d/mcp', 'lmd_abc')
    expect(s.map((x) => x.id)).toEqual(['claude-code', 'cursor', 'codex', 'stdio'])
    expect(s[0].text).toContain('claude mcp add --transport http lemuni-drive https://d/mcp')
    expect(s[0].text).toContain('Authorization: Bearer lmd_abc')
    expect(JSON.parse(s[1].text).mcpServers['lemuni-drive'].headers.Authorization).toBe('Bearer lmd_abc')
    expect(s[2].text).toContain('[mcp_servers.lemuni-drive]')
    expect(JSON.parse(s[3].text).mcpServers['lemuni-drive'].args).toEqual(['mcp', '--token', 'lmd_abc'])
  })
  it('预览类型', () => {
    expect(previewKind({ name: 'a.PNG', is_dir: false })).toBe('image')
    expect(previewKind({ name: 'README.md', is_dir: false })).toBe('markdown')
    expect(previewKind({ name: 'main.go', is_dir: false })).toBe('code')
    expect(previewKind({ name: 'x.pdf', is_dir: false })).toBe('pdf')
    expect(previewKind({ name: 'a.zip', is_dir: false })).toBe('none')
    expect(previewKind({ name: 'dir', is_dir: true })).toBe('none')
  })
})
