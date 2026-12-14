// 访问链接与「我的分享」的纯逻辑（docs/spec.md §8.5）：菜单入口按驱动链接能力决定、有效期档位与校验、
// 域名类别名、默认链接类型、导出文件名、分享列表的名称与复制文案。不依赖界面，scripts/test-logic.js 覆盖。
import { t } from './I18n';
import { baseName } from './Format';
import { DriverInfo, LinkDomain, PublicLinkInfo, Remote, Share, StorageInfo } from './Types';

export const LINK_SHARE: string = 'share';
export const LINK_PUBLIC: string = 'public_link';

/** 驱动表里有没有链接能力声明（旧服务器的 /drivers 没有 links 字段）。 */
export function linksKnown(drivers: DriverInfo[]): boolean {
  return drivers.some((d: DriverInfo) => d.links !== undefined && d.links !== null);
}

export function driverHasLink(drivers: DriverInfo[], id: string, cap: string): boolean {
  for (let i = 0; i < drivers.length; i++) {
    if (drivers[i].id === id) {
      const l = drivers[i].links;
      return l !== undefined && l !== null && l.includes(cap);
    }
  }
  return false;
}

/** 文件菜单里出现哪些链接入口。 */
export class LinkMenu {
  /** 「分享…」 */
  share: boolean = false;
  /** 文件「生成访问链接…」/ 目录「导出访问链接…」（只对单个条目） */
  publicLink: boolean = false;
}

/**
 * 按驱动的链接能力决定菜单入口：driver 为空表示不知道这个存储的驱动。
 * 驱动表没有 links 字段（旧服务器）时保持原来「分享…」总显示、没有访问链接。
 */
export function linkMenu(drivers: DriverInfo[], driver: string, single: boolean): LinkMenu {
  const m = new LinkMenu();
  if (!linksKnown(drivers)) {
    m.share = true;
    return m;
  }
  if (driver.length === 0) {
    return m;
  }
  m.share = driverHasLink(drivers, driver, LINK_SHARE);
  m.publicLink = single && driverHasLink(drivers, driver, LINK_PUBLIC);
  return m;
}

/**
 * 统一路径所在存储的键：本机存储是 「/存储名」，远程服务器上的存储是「/服务器名/存储名」。
 * 路径在远程服务器根目录（只有服务器名）时返回空。
 */
export function storageRootOf(path: string, remotes: string[]): string {
  const parts = path.split('/').filter((s: string) => s.length > 0);
  if (parts.length === 0) {
    return '';
  }
  if (remotes.includes(parts[0])) {
    return parts.length >= 2 ? '/' + parts[0] + '/' + parts[1] : '';
  }
  return '/' + parts[0];
}

/** 本机存储的驱动（远程服务器的存储由调用方从目录列表里记下的驱动查）。 */
export function localDriverOf(root: string, storages: StorageInfo[]): string {
  const name = root.startsWith('/') ? root.substring(1) : root;
  for (let i = 0; i < storages.length; i++) {
    const s = storages[i];
    if ((s.remote_id ?? 0) === 0 && s.name === name) {
      return s.driver;
    }
  }
  return '';
}

export function remoteNames(remotes: Remote[]): string[] {
  return remotes.map((r: Remote) => r.name);
}

/** 有没有声明了原生分享的本机存储（决定「我的分享」入口；驱动表没有 links 字段时不显示）。 */
export function hasShareStorages(drivers: DriverInfo[], storages: StorageInfo[]): boolean {
  if (!linksKnown(drivers)) {
    return false;
  }
  return storages.some((s: StorageInfo) => (s.remote_id ?? 0) === 0 && s.disabled !== true &&
    driverHasLink(drivers, s.driver, LINK_SHARE));
}

// ---------------- 有效期 ----------------

export const MINUTE: number = 60;
export const HOUR: number = 3600;
export const DAY: number = 86400;

/** 常用档位：10 分钟、30 分钟、1 小时、2 小时、12 小时、1 天、7 天、30 天、1 年。 */
export const EXPIRY_PRESETS: number[] = [10 * MINUTE, 30 * MINUTE, HOUR, 2 * HOUR, 12 * HOUR, DAY, 7 * DAY, 30 * DAY, 365 * DAY];
export const EXPIRY_DEFAULT: number = HOUR;
export const EXPIRY_CUSTOM: string = 'custom';

/** 不超过上限的档位（max 为 0 表示不限）。 */
export function expiryPresets(max: number): number[] {
  return EXPIRY_PRESETS.filter((s: number) => max <= 0 || s <= max);
}

/** 时长的显示：整天「N 天」（365 天为「1 年」）、整小时「N 小时」，否则「N 分钟」。 */
export function durationLabel(sec: number): string {
  if (sec > 0 && sec % (365 * DAY) === 0) {
    return unitLabel('year', sec / (365 * DAY));
  }
  if (sec > 0 && sec % DAY === 0) {
    return unitLabel('day', sec / DAY);
  }
  if (sec > 0 && sec % HOUR === 0) {
    return unitLabel('hour', sec / HOUR);
  }
  return unitLabel('minute', Math.max(1, Math.round(sec / MINUTE)));
}

/** 「N 单位」：英文区分单复数（1 hour / 2 hours）。 */
function unitLabel(unit: string, n: number): string {
  return n === 1 ? t('plink.one.' + unit) : t('plink.many.' + unit, n);
}

/** 自定义的单位（分钟 / 小时 / 天）对应的秒数。 */
export function unitSeconds(unit: string): number {
  if (unit === 'd') {
    return DAY;
  }
  if (unit === 'h') {
    return HOUR;
  }
  return MINUTE;
}

/** 有效期选择（档位或自定义）。 */
export class ExpiryChoice {
  /** 档位的秒数（字符串），或 'custom' */
  preset: string = String(EXPIRY_DEFAULT);
  /** 自定义的数字（输入框原文） */
  amount: string = '1';
  /** 自定义的单位：m / h / d */
  unit: string = 'h';
}

/** 解析自定义数字：正整数，否则 0。 */
export function parseAmount(s: string): number {
  const v = s.trim();
  if (!/^[0-9]{1,9}$/.test(v)) {
    return 0;
  }
  return Number(v);
}

/** 选择对应的秒数（自定义数字不合法时为 0）。 */
export function expirySeconds(c: ExpiryChoice): number {
  if (c.preset === EXPIRY_CUSTOM) {
    return parseAmount(c.amount) * unitSeconds(c.unit);
  }
  const n = Number(c.preset);
  return Number.isFinite(n) && n > 0 ? n : 0;
}

/** 校验：空串表示可以；否则是要显示的原因（「请输入有效期」「最长 7 天」）。 */
export function expiryError(c: ExpiryChoice, max: number): string {
  const sec = expirySeconds(c);
  if (sec <= 0) {
    return t('plink.expiryInvalid');
  }
  if (max > 0 && sec > max) {
    return t('plink.expiryMax', durationLabel(max));
  }
  return '';
}

/** 偏好里存的上次选择：档位秒数，或 c:<数字>:<单位>。 */
export function encodeExpiry(c: ExpiryChoice): string {
  if (c.preset === EXPIRY_CUSTOM) {
    return 'c:' + c.amount.trim() + ':' + c.unit;
  }
  return c.preset;
}

/** 读上次的选择并按上限调整：坏数据、超出上限的档位回到默认（默认也超限时取最长的档位）。 */
export function decodeExpiry(s: string, max: number): ExpiryChoice {
  const c = new ExpiryChoice();
  const presets = expiryPresets(max);
  const fallback = presets.includes(EXPIRY_DEFAULT) ? EXPIRY_DEFAULT : (presets.length > 0 ? presets[presets.length - 1] : 0);
  c.preset = String(fallback);
  if (s.startsWith('c:')) {
    const parts = s.split(':');
    if (parts.length === 3 && parseAmount(parts[1]) > 0 && ['m', 'h', 'd'].includes(parts[2])) {
      c.preset = EXPIRY_CUSTOM;
      c.amount = parts[1];
      c.unit = parts[2];
    }
    if (fallback === 0 && c.preset !== EXPIRY_CUSTOM) {
      c.preset = EXPIRY_CUSTOM;
    }
    return c;
  }
  const n = Number(s);
  if (presets.includes(n)) {
    c.preset = String(n);
  } else if (fallback === 0) {
    // 上限比最短的档位还短：只能自定义
    c.preset = EXPIRY_CUSTOM;
    c.amount = String(Math.max(1, Math.floor(max / MINUTE)));
    c.unit = 'm';
  }
  return c;
}

// ---------------- 域名与链接类型 ----------------

/** 域名类别名（按 kind 本地化；不认识的类别显示原样）。 */
export function domainKindLabel(kind: string | undefined): string {
  const k = kind ?? '';
  switch (k) {
    case 'default':
      return t('plink.kind.default');
    case 'accelerate':
      return t('plink.kind.accelerate');
    case 'custom_origin':
      return t('plink.kind.custom_origin');
    case 'website':
      return t('plink.kind.website');
    case 'cdn':
      return t('plink.kind.cdn');
    case 'manual':
      return t('plink.kind.manual');
    default:
      return k.length > 0 ? k : t('plink.kind.default');
  }
}

/** 下拉里一项的文字：「类别名 · 主机」。 */
export function domainLabel(d: LinkDomain): string {
  return domainKindLabel(d.kind) + ' · ' + d.host;
}

/** 默认选中的域名：标了 default 的，否则第一个；没有域名时为空。 */
export function defaultDomain(info: PublicLinkInfo): string {
  const ds = info.domains ?? [];
  for (let i = 0; i < ds.length; i++) {
    if (ds[i].default === true) {
      return ds[i].host;
    }
  }
  return ds.length > 0 ? ds[0].host : '';
}

export function findDomain(info: PublicLinkInfo, host: string): LinkDomain | undefined {
  const ds = info.domains ?? [];
  for (let i = 0; i < ds.length; i++) {
    if (ds[i].host === host) {
      return ds[i];
    }
  }
  return undefined;
}

/** 这个域名能不能生成带签名的地址（没有域名信息时按能处理，由内核报错）。 */
export function domainSignable(info: PublicLinkInfo, host: string): boolean {
  const d = findDomain(info, host);
  return d === undefined || d.signable !== false;
}

/** 默认链接类型：公共读 → 不带签名；私有读或未知 → 带签名（域名不可签名时只能不带签名）。 */
export function defaultSigned(info: PublicLinkInfo, host: string): boolean {
  if (!domainSignable(info, host)) {
    return false;
  }
  return info.public !== true;
}

/** 权限标签：public / private / unknown。 */
export function accessState(pub: boolean | null | undefined): string {
  if (pub === true) {
    return 'public';
  }
  if (pub === false) {
    return 'private';
  }
  return 'unknown';
}

/** 不带签名且明确是私有读：地址上方给警告。 */
export function unsignedPrivate(signed: boolean, pub: boolean | null | undefined): boolean {
  return !signed && pub === false;
}

// ---------------- 导出 ----------------

/** 从 Content-Disposition 取文件名（filename* 优先）；取不到用 fallback。 */
export function dispositionName(h: string, fallback: string): string {
  const star = /filename\*\s*=\s*(?:UTF-8|utf-8)''([^;]+)/.exec(h);
  if (star !== null) {
    try {
      const v = decodeURIComponent(star[1].trim());
      if (v.length > 0) {
        return safeName(v, fallback);
      }
    } catch (e) {
      // 退到 filename
    }
  }
  const plain = /filename\s*=\s*"?([^";]+)"?/.exec(h);
  if (plain !== null && plain[1].trim().length > 0) {
    return safeName(plain[1].trim(), fallback);
  }
  return fallback;
}

function safeName(s: string, fallback: string): string {
  const v = s.replace(/[\/\\:*?"<>|\u0000-\u001f]/g, '_').trim();
  return v.length > 0 && v !== '.' && v !== '..' ? v : fallback;
}

/** 导出的默认文件名「<目录名>-links.txt/.csv」。 */
export function exportFileName(dir: string, format: string): string {
  const n = baseName(dir);
  return (n.length > 0 && n !== '/' ? n : 'links') + '-links.' + (format === 'csv' ? 'csv' : 'txt');
}

// ---------------- 我的分享 ----------------

/** 分享的名称：第一个路径的文件名，多项时「等 N 项」。 */
export function shareTitle(s: Share): string {
  const ps = s.paths ?? [];
  if (ps.length === 0) {
    return s.id ?? '';
  }
  const first = baseName(ps[0]);
  return ps.length > 1 ? t('shares.andMore', first, ps.length) : first;
}

/** 复制的文案：「链接：… 提取码：…」（没有提取码时只有链接）。 */
export function shareCopyText(s: Share): string {
  const pw = s.password ?? '';
  const url = s.url ?? '';
  return pw.length > 0 ? t('shares.copyText', url, pw) : url;
}

/** 分享是否永久有效（没有过期时间或零值时间）。 */
export function shareForever(expires: string | undefined): boolean {
  if (expires === undefined || expires.length === 0) {
    return true;
  }
  const d = new Date(expires);
  return Number.isNaN(d.getTime()) || d.getUTCFullYear() < 1980;
}
