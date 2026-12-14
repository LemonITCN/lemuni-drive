// 访问链接与原生分享（docs/spec.md §8.5）界面用到的纯逻辑：菜单按驱动声明出现、有效期档位与校验、
// 默认链接类型、「我的分享」的名称与复制文案。组件只调这里，便于单元测试。
import type { DriverInfo, LinkDomain, PublicLinkInfo, Share, StorageInfo } from '@/api/types'
import { readJSON, writeJSON } from './localStore'
import { baseName, segments } from './path'

export const LINK_SHARE = 'share'
export const LINK_PUBLIC = 'public_link'

export interface LinkCaps {
  share: boolean
  publicLink: boolean
}

/** 驱动表里有没有链接能力字段：内核省略空数组，整张表都没有时是旧服务器。 */
export function driversDeclareLinks(drivers: DriverInfo[]): boolean {
  return drivers.some((d) => Array.isArray(d.links))
}

/**
 * 路径所在存储的链接能力。本机存储按存储的驱动查；远程服务器下的存储（/<服务器>/<存储>/…）按远程那边的驱动 ID 查
 * （remoteDriver，来自列表或 stat 的 driver 字段），查不到时按 lemuni 驱动。旧服务器（驱动表没有 links）保持
 * 原来的行为：「分享…」总显示，不出现访问链接。
 */
export function linkCapsFor(
  path: string,
  storages: Map<string, StorageInfo>,
  drivers: DriverInfo[],
  remoteDriver: (key: string) => string | undefined,
): LinkCaps {
  if (!driversDeclareLinks(drivers)) return { share: true, publicLink: false }
  const segs = segments(path)
  if (!segs.length) return { share: false, publicLink: false }
  let id: string | undefined
  const local = storages.get(segs[0].toLowerCase())
  if (local) id = local.driver
  else if (segs.length >= 2) id = remoteDriver(remoteKey(segs[0], segs[1])) || 'lemuni'
  else id = 'lemuni'
  const links = drivers.find((d) => d.id === id)?.links || []
  return { share: links.includes(LINK_SHARE), publicLink: links.includes(LINK_PUBLIC) }
}

/** 远程服务器下的存储在缓存里的键：「服务器/存储」（与条目的 storage 字段一致，不区分大小写）。 */
export function remoteKey(server: string, storage: string) {
  return (server + '/' + storage).toLowerCase()
}

/** 有没有声明了原生分享的本机存储（决定「我的分享」入口出不出现；旧服务器不出现）。 */
export function hasShareStorage(storages: StorageInfo[], drivers: DriverInfo[]): boolean {
  if (!driversDeclareLinks(drivers)) return false
  return storages.some((s) => !s.remote_id && !!drivers.find((d) => d.id === s.driver)?.links?.includes(LINK_SHARE))
}

// ---- 有效期 ----

export const MINUTE = 60
export const HOUR = 3600
export const DAY = 86400
/** 常用档位：10 分钟、30 分钟、1 小时、2 小时、12 小时、1 天、7 天、30 天、1 年。 */
export const EXPIRY_PRESETS = [10 * MINUTE, 30 * MINUTE, HOUR, 2 * HOUR, 12 * HOUR, DAY, 7 * DAY, 30 * DAY, 365 * DAY]
export const DEFAULT_EXPIRY = HOUR
export type ExpiryUnit = 'm' | 'h' | 'd'
export const UNIT_SECONDS: Record<ExpiryUnit, number> = { m: MINUTE, h: HOUR, d: DAY }

/** 上限内的档位（max 为 0 表示不限）。 */
export function allowedPresets(max: number): number[] {
  return max > 0 ? EXPIRY_PRESETS.filter((s) => s <= max) : EXPIRY_PRESETS.slice()
}

/** 本机记住的有效期选择：preset 为档位秒数，或 0 表示自定义。 */
export interface ExpiryPref {
  preset: number
  value: number
  unit: ExpiryUnit
}
const PREF_KEY = 'ld.publicLink.expiry.v1'
export const DEFAULT_PREF: ExpiryPref = { preset: DEFAULT_EXPIRY, value: 40, unit: 'm' }

export function loadExpiryPref(): ExpiryPref {
  const p = readJSON<Partial<ExpiryPref>>(PREF_KEY, {})
  const unit: ExpiryUnit = p.unit === 'h' || p.unit === 'd' || p.unit === 'm' ? p.unit : DEFAULT_PREF.unit
  const preset = p.preset === 0 || EXPIRY_PRESETS.includes(Number(p.preset)) ? Number(p.preset) : DEFAULT_PREF.preset
  const value = Number.isInteger(p.value) && Number(p.value) > 0 ? Number(p.value) : DEFAULT_PREF.value
  return { preset, value, unit }
}
export function saveExpiryPref(p: ExpiryPref) {
  writeJSON(PREF_KEY, p)
}

/** 记住的档位超过这个存储的上限时退回 1 小时（1 小时也超限时取最大的可用档位）。 */
export function effectivePreset(pref: number, max: number): number {
  if (pref === 0) return 0
  const allowed = allowedPresets(max)
  if (allowed.includes(pref)) return pref
  if (allowed.includes(DEFAULT_EXPIRY)) return DEFAULT_EXPIRY
  return allowed.length ? allowed[allowed.length - 1] : 0
}

export type ExpiryCheck = { ok: true; seconds: number } | { ok: false; reason: 'invalid' | 'too_long' }

/** 自定义有效期：正整数 × 单位，超过上限报 too_long。 */
export function checkCustom(value: string | number, unit: ExpiryUnit, max: number): ExpiryCheck {
  const s = String(value).trim()
  if (!/^\d+$/.test(s)) return { ok: false, reason: 'invalid' }
  const n = Number(s)
  if (!Number.isSafeInteger(n) || n <= 0) return { ok: false, reason: 'invalid' }
  const seconds = n * UNIT_SECONDS[unit]
  if (max > 0 && seconds > max) return { ok: false, reason: 'too_long' }
  return { ok: true, seconds }
}

/** 把秒数拆成「数量 + 单位」用于显示（取能整除的最大单位：天、小时、分钟）。 */
export function splitDuration(seconds: number): { n: number; unit: ExpiryUnit | 's' } {
  if (seconds >= DAY && seconds % DAY === 0) return { n: seconds / DAY, unit: 'd' }
  if (seconds >= HOUR && seconds % HOUR === 0) return { n: seconds / HOUR, unit: 'h' }
  if (seconds >= MINUTE && seconds % MINUTE === 0) return { n: seconds / MINUTE, unit: 'm' }
  return { n: seconds, unit: 's' }
}

// ---- 域名与链接类型 ----

/** 默认选中的域名：标了 default 的，没有就第一个。 */
export function defaultDomain(domains: LinkDomain[]): LinkDomain | undefined {
  return domains.find((d) => d.default) || domains[0]
}

/** 默认链接类型：公共读 → 不带签名；私有读或未知 → 带签名（选中的域名不可签名时只能不带签名）。 */
export function defaultSigned(info: Pick<PublicLinkInfo, 'public'>, domain: LinkDomain | undefined): boolean {
  if (domain && !domain.signable) return false
  return info.public !== true
}

/** 不带签名且已知是私有读时，别人打不开地址，要给警告。 */
export function privateUnsignedWarning(signed: boolean, isPublic: boolean | null | undefined): boolean {
  return !signed && isPublic === false
}

// ---- 我的分享 ----

/** 名称：第一个路径的文件名，多项时由调用方加「等 N 项」。 */
export function shareTitle(s: Share): { name: string; count: number } {
  const paths = Array.isArray(s.paths) ? s.paths.filter(Boolean) : []
  const name = paths.length ? baseName(paths[0]) || paths[0] : s.url || s.id
  return { name, count: paths.length }
}

/** 内核零值时间（0001-01-01）与空值都当作没有。 */
export function realTime(t: string | undefined | null): string {
  if (!t || t.startsWith('0001-')) return ''
  const d = new Date(t)
  return Number.isNaN(d.getTime()) || d.getFullYear() < 1980 ? '' : t
}
