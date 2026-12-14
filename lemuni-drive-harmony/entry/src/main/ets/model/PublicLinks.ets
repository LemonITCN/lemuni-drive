import { api, errorFrom, errText, itemsOf } from '../core/Api';
import { isZh, t } from '../core/I18n';
import {
  decodeExpiry, defaultDomain, defaultSigned, dispositionName, domainSignable, encodeExpiry, ExpiryChoice, expiryError,
  expirySeconds, exportFileName, linkMenu, LinkMenu, localDriverOf, remoteNames, storageRootOf
} from '../core/PublicLink';
import { Entry, PublicLinkInfo, PublicLinkResult, Share, ShareList, ShareListError } from '../core/Types';
import { app } from './AppModel';
import { browser } from './Browser';
import { writeCacheFile } from './FileActions';
import { prefs } from './Prefs';

/**
 * 访问链接（docs/spec.md §8.5）：「生成访问链接」与「导出访问链接」对话框的状态，以及「我的分享」列表。
 * 界面在 views/files/PublicLinkSheet.ets 与 views/SharesView.ets；纯逻辑在 core/PublicLink.ets。
 */

// ---------------- 菜单入口 ----------------

/** 条目所在存储的驱动：本机存储查存储表，远程服务器上的存储查目录列表里记下的驱动，没记过时读一次存储根目录。 */
export async function driverOfPath(path: string): Promise<string> {
  const root = storageRootOf(path, remoteNames(app.remotes));
  if (root.length === 0) {
    return '';
  }
  const local = localDriverOf(root, app.storages);
  if (local.length > 0) {
    return local;
  }
  const known = browser.storageDrivers.get(root);
  if (known !== undefined) {
    return known;
  }
  if (browser.offline) {
    return '';
  }
  try {
    const e = await api.get<Entry>('/fs/stat?path=' + encodeURIComponent(root));
    const d = e.driver ?? '';
    if (d.length > 0) {
      browser.storageDrivers.set(root, d);
    }
    return d;
  } catch (err) {
    return '';
  }
}

/** 菜单里的链接入口（驱动表还没读时先读一次；读不到按旧服务器处理）。 */
export async function linkMenuFor(path: string, single: boolean): Promise<LinkMenu> {
  try {
    await app.loadDrivers();
  } catch (e) {
    // 驱动表读不到：按旧行为
  }
  return linkMenu(app.drivers, await driverOfPath(path), single);
}

// ---------------- 生成 / 导出对话框 ----------------

class InfoBody {
  path: string;

  constructor(path: string) {
    this.path = path;
  }
}

class LinkBody {
  path: string;
  domain?: string;
  signed: boolean;
  expires_seconds?: number;
  download?: boolean;

  constructor(path: string, domain: string, signed: boolean, expires: number, download: boolean) {
    this.path = path;
    if (domain.length > 0) {
      this.domain = domain;
    }
    this.signed = signed;
    if (signed) {
      this.expires_seconds = expires;
      if (download) {
        this.download = true;
      }
    }
  }
}

class ExportBody extends LinkBody {
  format: string;
  recursive: boolean;

  constructor(path: string, domain: string, signed: boolean, expires: number, format: string, recursive: boolean) {
    super(path, domain, signed, expires, false);
    this.format = format;
    this.recursive = recursive;
  }
}

/** 导出结果：缓存目录里的文件、地址数、是否截断。 */
export class ExportResult {
  path: string = '';
  name: string = '';
  count: number = 0;
  truncated: boolean = false;
}

/** 一个「生成访问链接」/「导出访问链接」对话框的状态。改了选项后结果清空，要重新点「生成」/「导出」。 */
@ObservedV2
export class PublicLinkState {
  entry: Entry;
  /** true 为「导出访问链接」（目录） */
  exportMode: boolean;
  /** loading / ready / error */
  @Trace phase: string = 'loading';
  @Trace error: string = '';
  @Trace info: PublicLinkInfo | null = null;
  @Trace domain: string = '';
  @Trace signed: boolean = true;
  @Trace preset: string = '3600';
  @Trace amount: string = '1';
  @Trace unit: string = 'h';
  @Trace download: boolean = false;
  @Trace format: string = 'txt';
  @Trace recursive: boolean = true;
  @Trace busy: boolean = false;
  @Trace result: PublicLinkResult | null = null;
  @Trace exported: ExportResult | null = null;
  /** 自测用：不联网 */
  autoStart: boolean = true;

  constructor(entry: Entry, exportMode: boolean) {
    this.entry = entry;
    this.exportMode = exportMode;
  }

  get maxSeconds(): number {
    return this.info === null ? 0 : (this.info.max_expires_seconds ?? 0);
  }

  get expiry(): ExpiryChoice {
    const c = new ExpiryChoice();
    c.preset = this.preset;
    c.amount = this.amount;
    c.unit = this.unit;
    return c;
  }

  /** 有效期的错误（不带签名时不检查）。 */
  get expiryError(): string {
    return this.signed ? expiryError(this.expiry, this.maxSeconds) : '';
  }

  get signable(): boolean {
    return this.info === null || domainSignable(this.info, this.domain);
  }

  get warnings(): string[] {
    if (this.info === null) {
      return [];
    }
    const en = this.info.warnings_en ?? [];
    return !isZh() && en.length > 0 ? en : (this.info.warnings ?? []);
  }

  async load(): Promise<void> {
    if (!this.autoStart) {
      return;
    }
    this.phase = 'loading';
    this.error = '';
    try {
      const info = await api.post<PublicLinkInfo>('/fs/public-link/info', new InfoBody(this.entry.path));
      this.applyInfo(info);
    } catch (e) {
      this.error = errText(e as Error);
      this.phase = 'error';
    }
  }

  /** 拿到域名与权限后的默认选项：默认域名、按公共读与否选链接类型、上次的有效期。 */
  applyInfo(info: PublicLinkInfo): void {
    this.info = info;
    this.domain = defaultDomain(info);
    this.signed = defaultSigned(info, this.domain);
    const c = decodeExpiry(prefs.linkExpiry, info.max_expires_seconds ?? 0);
    this.preset = c.preset;
    this.amount = c.amount;
    this.unit = c.unit;
    this.phase = 'ready';
  }

  private changed(): void {
    this.result = null;
    this.exported = null;
  }

  setDomain(host: string): void {
    this.domain = host;
    if (!this.signable) {
      this.signed = false;
    }
    this.changed();
  }

  setSigned(v: boolean): void {
    if (v && !this.signable) {
      return;
    }
    this.signed = v;
    this.changed();
  }

  setPreset(v: string): void {
    this.preset = v;
    this.changed();
  }

  setAmount(v: string): void {
    this.amount = v;
    this.changed();
  }

  setUnit(v: string): void {
    this.unit = v;
    this.changed();
  }

  setDownload(v: boolean): void {
    this.download = v;
    this.changed();
  }

  setFormat(v: string): void {
    this.format = v;
    this.changed();
  }

  setRecursive(v: boolean): void {
    this.recursive = v;
    this.changed();
  }

  /** 可以点「生成」/「导出」。 */
  get canSubmit(): boolean {
    return this.phase === 'ready' && !this.busy && this.expiryError.length === 0;
  }

  private rememberExpiry(): void {
    if (this.signed) {
      prefs.setLinkExpiry(encodeExpiry(this.expiry));
    }
  }

  async generate(): Promise<void> {
    if (!this.canSubmit) {
      return;
    }
    this.busy = true;
    try {
      const r = await api.post<PublicLinkResult>('/fs/public-link',
        new LinkBody(this.entry.path, this.domain, this.signed, expirySeconds(this.expiry), this.download));
      this.rememberExpiry();
      this.result = r;
    } catch (e) {
      app.fail(e as Error);
    } finally {
      this.busy = false;
    }
  }

  async exportLinks(): Promise<void> {
    if (!this.canSubmit) {
      return;
    }
    this.busy = true;
    try {
      const extra: Record<string, string> = {};
      extra['Content-Type'] = 'application/json';
      const body = new ExportBody(this.entry.path, this.domain, this.signed, expirySeconds(this.expiry), this.format, this.recursive);
      const r = await api.raw('POST', '/fs/public-link/export', JSON.stringify(body), extra);
      if (r.status < 200 || r.status >= 300) {
        throw errorFrom(r.status, r.text());
      }
      const name = dispositionName(r.header('Content-Disposition'), exportFileName(this.entry.path, this.format));
      const out = new ExportResult();
      out.name = name;
      out.path = writeCacheFile('links', name, r.body);
      const n = Number(r.header('X-Lemuni-Count'));
      out.count = Number.isFinite(n) ? n : 0;
      out.truncated = r.header('X-Lemuni-Truncated') === 'true';
      this.rememberExpiry();
      this.exported = out;
    } catch (e) {
      app.fail(e as Error);
    } finally {
      this.busy = false;
    }
  }
}

// ---------------- 我的分享 ----------------

/** 「我的分享」：GET /shares 列出所有声明了原生分享的本机存储里的分享；某个存储失败放进 errors。 */
@ObservedV2
export class SharesModel {
  @Trace items: Share[] = [];
  @Trace errors: ShareListError[] = [];
  @Trace loading: boolean = false;
  @Trace loaded: boolean = false;
  @Trace error: string = '';
  /** 自测：用固定数据，不联网 */
  seeded: boolean = false;
  private seq: number = 0;

  async load(): Promise<void> {
    if (this.seeded) {
      return;
    }
    const gen = ++this.seq;
    this.loading = true;
    this.error = '';
    try {
      const r = await api.get<ShareList>('/shares');
      if (gen !== this.seq) {
        return;
      }
      const list = itemsOf<Share>(r);
      list.sort((a: Share, b: Share) => (b.created ?? '').localeCompare(a.created ?? ''));
      this.items = list;
      this.errors = r === null || r === undefined ? [] : (r.errors ?? []);
      this.loaded = true;
    } catch (e) {
      if (gen === this.seq) {
        this.error = errText(e as Error);
      }
    } finally {
      if (gen === this.seq) {
        this.loading = false;
      }
    }
  }

  async cancel(s: Share): Promise<void> {
    const ok = await app.confirm(t('shares.cancelTitle'), t('shares.cancelMessage'), t('shares.cancelOk'), true);
    if (!ok) {
      return;
    }
    try {
      await api.del('/shares/' + encodeURIComponent(s.id ?? '') + '?storage=' + encodeURIComponent(s.storage ?? ''));
      this.items = this.items.filter((x: Share) => !(x.id === s.id && x.storage === s.storage));
      app.showToast(t('shares.cancelled'));
    } catch (e) {
      app.fail(e as Error);
    }
  }
}

export const sharesModel: SharesModel = new SharesModel();
