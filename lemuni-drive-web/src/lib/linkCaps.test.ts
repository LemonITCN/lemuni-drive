import { beforeEach, describe, expect, it } from 'vitest'
import type { DriverInfo, StorageInfo } from '@/api/types'
import { dispositionName } from '@/api/endpoints'
import {
  allowedPresets, checkCustom, defaultDomain, defaultSigned, effectivePreset, hasShareStorage, linkCapsFor, loadExpiryPref,
  privateUnsignedWarning, realTime, remoteKey, saveExpiryPref, shareTitle, splitDuration,
} from './linkCaps'
import { exportText, listShares, makeLink, resolve, seedShares } from '../../mock/publicLinks'

const drv = (id: string, links?: string[]): DriverInfo => ({ id, name: id, name_en: id, group: 'object', fields: [], network: true, icon: id, ...(links ? { links } : {}) })
const st = (name: string, driver: string, extra: Partial<StorageInfo> = {}): StorageInfo =>
  ({ id: 1, name, driver, config: {}, owner_id: 1, read_only: false, hidden_from_ai: false, disabled: false, status: 'ok', my_perm: 'manage', created: '', updated: '', ...extra })

const drivers = [drv('oss', ['public_link']), drv('baidu', ['share']), drv('webdav'), drv('lemuni', ['share']), drv('s3', ['public_link'])]
const byName = new Map([['oss-prod', st('oss-prod', 'oss')], ['百度网盘', st('百度网盘', 'baidu')], ['nas', st('nas', 'webdav')]])

describe('菜单按驱动声明出现（§8.5 第 4 条）', () => {
  const none = () => undefined
  it('对象存储只有访问链接，网盘只有分享，其他都没有', () => {
    expect(linkCapsFor('/oss-prod/a.txt', byName, drivers, none)).toEqual({ share: false, publicLink: true })
    expect(linkCapsFor('/百度网盘/x', byName, drivers, none)).toEqual({ share: true, publicLink: false })
    expect(linkCapsFor('/NAS/文档/a', byName, drivers, none)).toEqual({ share: false, publicLink: false })
  })
  it('远程服务器下的存储按远程那边的驱动 ID 查，查不到时按 lemuni', () => {
    const remote = (k: string) => (k === remoteKey('home-server', 'S3-Backup') ? 's3' : undefined)
    expect(linkCapsFor('/home-server/s3-backup/db.sql', byName, drivers, remote)).toEqual({ share: false, publicLink: true })
    expect(linkCapsFor('/home-server/其他/a', byName, drivers, remote)).toEqual({ share: true, publicLink: false })
  })
  it('旧服务器（驱动表没有 links）保持「分享…」总显示', () => {
    const old = drivers.map(({ links: _l, ...d }) => d as DriverInfo)
    expect(linkCapsFor('/nas/a', byName, old, none)).toEqual({ share: true, publicLink: false })
    expect(hasShareStorage([...byName.values()], old)).toBe(false)
  })
  it('「我的分享」入口只在有声明 share 的本机存储时出现', () => {
    expect(hasShareStorage([...byName.values()], drivers)).toBe(true)
    expect(hasShareStorage([st('oss-prod', 'oss'), st('r', 'baidu', { remote_id: 2 })], drivers)).toBe(false)
  })
})

describe('有效期', () => {
  beforeEach(() => localStorage.clear())
  it('档位按上限过滤：S3 最长 7 天', () => {
    expect(allowedPresets(0).length).toBe(9)
    expect(allowedPresets(7 * 86400)).toEqual([600, 1800, 3600, 7200, 43200, 86400, 604800])
  })
  it('记住的档位超限时退回 1 小时', () => {
    expect(effectivePreset(365 * 86400, 7 * 86400)).toBe(3600)
    expect(effectivePreset(365 * 86400, 0)).toBe(365 * 86400)
    expect(effectivePreset(0, 7 * 86400)).toBe(0)
    expect(effectivePreset(3600, 1200)).toBe(600)
  })
  it('自定义：正整数，超过上限报 too_long', () => {
    expect(checkCustom('40', 'm', 0)).toEqual({ ok: true, seconds: 2400 })
    expect(checkCustom('8', 'd', 7 * 86400)).toEqual({ ok: false, reason: 'too_long' })
    expect(checkCustom('7', 'd', 7 * 86400)).toEqual({ ok: true, seconds: 604800 })
    for (const v of ['', '0', '-1', '1.5', 'abc']) expect(checkCustom(v, 'h', 0).ok).toBe(false)
  })
  it('显示时拆成最大的整除单位', () => {
    expect(splitDuration(604800)).toEqual({ n: 7, unit: 'd' })
    expect(splitDuration(7200)).toEqual({ n: 2, unit: 'h' })
    expect(splitDuration(5400)).toEqual({ n: 90, unit: 'm' })
  })
  it('记住上次选择（本机偏好），坏数据回到默认', () => {
    expect(loadExpiryPref()).toEqual({ preset: 3600, value: 40, unit: 'm' })
    saveExpiryPref({ preset: 0, value: 3, unit: 'd' })
    expect(loadExpiryPref()).toEqual({ preset: 0, value: 3, unit: 'd' })
    localStorage.setItem('ld.publicLink.expiry.v1', '{"preset":123,"value":-1,"unit":"y"}')
    expect(loadExpiryPref()).toEqual({ preset: 3600, value: 40, unit: 'm' })
  })
})

describe('链接类型', () => {
  const sign = { host: 'a', scheme: 'https', kind: 'default', signable: true, default: true }
  const cdn = { host: 'c', scheme: 'https', kind: 'cdn', signable: false }
  it('公共读默认不带签名，私有读与未知默认带签名，不可签名的域名只能不带签名', () => {
    expect(defaultSigned({ public: true }, sign)).toBe(false)
    expect(defaultSigned({ public: false }, sign)).toBe(true)
    expect(defaultSigned({ public: null }, sign)).toBe(true)
    expect(defaultSigned({ public: null }, cdn)).toBe(false)
  })
  it('默认域名取 default 标记', () => {
    expect(defaultDomain([cdn, sign])?.host).toBe('a')
    expect(defaultDomain([cdn])?.host).toBe('c')
  })
  it('不带签名且私有读时警告', () => {
    expect(privateUnsignedWarning(false, false)).toBe(true)
    expect(privateUnsignedWarning(false, null)).toBe(false)
    expect(privateUnsignedWarning(true, false)).toBe(false)
  })
})

describe('我的分享与导出文件名', () => {
  it('名称取第一个路径，多项计数；零值时间当作没有', () => {
    expect(shareTitle({ id: '1', url: 'u', paths: ['/a/b.zip', '/a/c'] })).toEqual({ name: 'b.zip', count: 2 })
    expect(shareTitle({ id: '1', url: 'u', paths: [] })).toEqual({ name: 'u', count: 0 })
    expect(realTime('0001-01-01T00:00:00Z')).toBe('')
    expect(realTime('2026-12-14T07:40:00Z')).toBe('2026-12-14T07:40:00Z')
  })
  it('Content-Disposition 取中文文件名', () => {
    expect(dispositionName(`attachment; filename*=utf-8''${encodeURIComponent('发布-links.csv')}`)).toBe('发布-links.csv')
    expect(dispositionName('attachment; filename="logs-links.txt"')).toBe('logs-links.txt')
    expect(dispositionName(null)).toBe('')
  })
})

describe('模拟接口（mock/publicLinks.ts）与内核契约一致', () => {
  const region = () => 'ap-guangzhou'
  it('S3 签名最长 7 天、手填域名不可签名；OSS 不限', () => {
    const s3 = resolve('/home-server/s3-backup/db.sql.gz', region)
    if (!s3.ok) throw new Error('s3')
    expect(s3.body.info.max_expires_seconds).toBe(604800)
    expect(makeLink(s3.body, 'db.sql.gz', { signed: true, expires_seconds: 8 * 86400 }).ok).toBe(false)
    expect(makeLink(s3.body, 'db.sql.gz', { signed: true, expires_seconds: 3600, domain: 'files.example.net' }).ok).toBe(false)
    const r = makeLink(s3.body, 'db.sql.gz', { signed: false, domain: 'files.example.net' })
    expect(r.ok && r.body.url).toBe('https://files.example.net/db.sql.gz')
    const oss = resolve('/oss-prod/releases/README.md', region)
    if (!oss.ok) throw new Error('oss')
    const signed = makeLink(oss.body, 'README.md', { signed: true, expires_seconds: 365 * 86400, download: true })
    expect(signed.ok && signed.body.expires).toBeTruthy()
    expect(resolve('/腾讯云', region).ok).toBe(false)
    expect(resolve('/nas-webdav/a', region)).toMatchObject({ ok: false, code: 'not_supported' })
  })
  it('CSV 带 BOM 与表头，超过上限截断', () => {
    const files = [{ path: '/oss-prod/a,b.txt', name: 'a,b.txt', size: 1 }, { path: '/oss-prod/c.txt', name: 'c.txt', size: 2 }]
    const out = exportText((p) => resolve(p, region), files, 'csv', { signed: false }, 1)
    expect(out.ok).toBe(true)
    if (!out.ok) return
    expect(out.body.text.startsWith('﻿path,name,size,url,expires\n')).toBe(true)
    expect(out.body.text).toContain('"/oss-prod/a,b.txt"')
    expect(out.body).toMatchObject({ count: 1, truncated: true })
  })
  it('GET /shares 返回 {items, errors}，登录失效的存储进 errors', () => {
    const all = seedShares()
    const r = listShares(all, [{ name: '百度网盘-工作', driver: 'baidu', status: 'ok' }, { name: '百度网盘', driver: 'baidu', status: 'auth_expired' }, { name: 'oss-prod', driver: 'oss', status: 'ok' }], new Set(['baidu']))
    expect(r.items.length).toBe(2)
    expect(r.errors).toEqual([{ storage: '百度网盘', code: 'auth_expired', message: expect.any(String) }])
  })
})
