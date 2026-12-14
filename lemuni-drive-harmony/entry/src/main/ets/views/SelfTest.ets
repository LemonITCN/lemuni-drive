import { fileIo } from '@kit.CoreFileKit';
import { image } from '@kit.ImageKit';
import { hilog } from '@kit.PerformanceAnalysisKit';
import { api } from '../core/Api';
import { i18nState } from '../core/I18n';
import { DriverInfo, Entry, LinkDomain, PublicLinkInfo, Quota, Remote, Share, ShareListError, StorageInfo } from '../core/Types';
import { ExportResult, PublicLinkState, sharesModel } from '../model/PublicLinks';
import { filesUi } from './files/FileOps';
import { app, PageId, sleep } from '../model/AppModel';
import { browser, Pane, TabState } from '../model/Browser';
import { theme, Type } from '../theme/Theme';
import { Shell } from './Shell';
import { MenuHost, DialogHost, ToastHost } from '../components/Overlays';
import { shareHost, ShareOpenState } from '../model/ShareOpen';
import { ShareItem, ShareLinkRef } from '../core/ShareTree';
import { DeleteInfo, DeleteInfoItem, deletePlan, deleteTitle } from '../core/DeleteChoice';

const TAG = 'LemuniDrive';

/** 一个自测场景：名字、窗口尺寸、准备函数。 */
class Scene {
  name: string;
  w: number;
  h: number;
  setup: () => void;

  constructor(name: string, w: number, h: number, setup: () => void) {
    this.name = name;
    this.w = w;
    this.h = h;
    this.setup = setup;
  }
}

class ReportItem {
  name: string = '';
  ok: boolean = false;
  error: string = '';
  width: number = 0;
  height: number = 0;
}

class Report {
  platform: string = 'harmony';
  items: ReportItem[] = [];
  failed: number = 0;
}

/** 当前场景的尺寸（离屏渲染的根节点用）。 */
@ObservedV2
class StageState {
  @Trace w: number = 1280;
  @Trace h: number = 800;
}

const stage: StageState = new StageState();

function entry(dir: string, name: string, isDir: boolean, size: number, days: number): Entry {
  const t = new Date(Date.UTC(2026, 10, 28, 9, 30) - days * 86400000).toISOString();
  const e: Entry = { path: dir + '/' + name, name: name, is_dir: isDir, size: isDir ? 0 : size, mod_time: t };
  return e;
}

function bucket(top: string, name: string, region: string, cls: string, days: number): Entry {
  const e = entry('/' + top, name, true, 0, days);
  const x: Record<string, Object> = {};
  x['region'] = region;
  x['storage_class'] = cls;
  x['created'] = new Date(Date.UTC(2025, 2, 3) + days * 86400000).toISOString();
  e.extra = x;
  return e;
}

const DIR: string = '/百度网盘/项目资料';

/** 示例目录（内容固定）。 */
function sampleEntries(): Entry[] {
  return [
    entry(DIR, '设计稿', true, 0, 1),
    entry(DIR, '合同', true, 0, 12),
    entry(DIR, '照片', true, 0, 30),
    entry(DIR, '季度报告.pdf', false, 3480000, 2),
    entry(DIR, '预算.xlsx', false, 182000, 3),
    entry(DIR, '产品介绍.pptx', false, 12600000, 5),
    entry(DIR, '会议纪要.docx', false, 54000, 6),
    entry(DIR, '源码备份.zip', false, 286000000, 9),
    entry(DIR, 'main.go', false, 8200, 10),
    entry(DIR, '演示视频.mp4', false, 734000000, 14),
    entry(DIR, '封面.png', false, 1840000, 20),
    entry(DIR, '说明.md', false, 4100, 22),
    entry(DIR, '.env', false, 300, 40),
  ];
}

function sampleBuckets(): Entry[] {
  const top = '腾讯云账号';
  return [
    bucket(top, 'lemuni-assets-1250000000', 'ap-guangzhou', 'STANDARD', 0),
    bucket(top, 'logs-archive-1250000000', 'ap-shanghai', 'ARCHIVE', 40),
    bucket(top, 'web-static-1250000000', 'ap-beijing', 'STANDARD_IA', 80),
    bucket(top, 'backup-cold-1250000000', 'ap-chengdu', 'DEEP_ARCHIVE', 120),
    bucket(top, 'media-1250000000', 'ap-hongkong', 'STANDARD', 160),
    bucket(top, 'ml-datasets-1250000000', 'na-siliconvalley', 'INTELLIGENT_TIERING', 200),
  ];
}

function storage(id: number, name: string, driver: string, status: string): StorageInfo {
  const s: StorageInfo = { id: id, name: name, driver: driver, status: status };
  return s;
}

function driverInfo(id: string, name: string, en: string, links: string[]): DriverInfo {
  const d: DriverInfo = { id: id, name: name, name_en: en, links: links };
  return d;
}

function quota(used: number, total: number): Quota {
  const q: Quota = { used: used, total: total };
  return q;
}

/** 准备示例数据：存储、驱动名、容量、桶数量。 */
function seedGlobals(): void {
  app.storages = [
    storage(1, '百度网盘', 'baidu', 'ok'),
    storage(2, '阿里云盘', 'aliyundrive', 'auth_expired'),
    storage(3, '腾讯云账号', 'cos_account', 'ok'),
    storage(4, '备份 S3', 's3', 'ok'),
    storage(5, 'NAS', 'webdav', 'ok'),
  ];
  const r: Remote = { id: 1, name: '公司服务器', url: 'https://drive.example.com', status: 'ok' };
  app.remotes = [r];
  app.drivers = [driverInfo('baidu', '百度网盘', 'Baidu Netdisk', ['share']),
    driverInfo('aliyundrive', '阿里云盘', 'Aliyun Drive', ['share']),
    driverInfo('cos_account', '腾讯云账号', 'Tencent Cloud account', ['public_link']),
    driverInfo('s3', 'S3 兼容存储', 'S3 compatible', ['public_link']), driverInfo('webdav', 'WebDAV', 'WebDAV', [])];
  seedShares();
  const qs: Record<string, Quota> = {};
  qs['百度网盘'] = quota(1320000000000, 2199023255552);
  qs['NAS'] = quota(3600000000000, 4000000000000);
  browser.quotas = qs;
  const bc: Record<string, number> = {};
  bc['腾讯云账号'] = 6;
  browser.bucketCounts = bc;
}

function seededPane(path: string, entries: Entry[], view: string, size: number): Pane {
  const p = new Pane();
  p.seed(path, entries, view, size);
  return p;
}

function oneTab(panes: Pane[], focus: number): void {
  const tab = new TabState();
  tab.panes = panes;
  tab.focus = focus;
  const other = new TabState();
  other.panes = [seededPane('/NAS/影音', [], 'grid', 140)];
  browser.tabs = [other, tab];
  browser.active = 1;
}


// ---------------- 访问链接与我的分享（固定数据，不联网） ----------------

const BUCKET_DIR: string = '/腾讯云账号/lemuni-assets-1250000000/素材';

function domain(host: string, kind: string, signable: boolean, def: boolean, note: string, noteEn: string): LinkDomain {
  const d: LinkDomain = { host: host, scheme: 'https', kind: kind, signable: signable, default: def, note: note, note_en: noteEn };
  return d;
}

function cosInfo(pub: boolean | null, max: number): PublicLinkInfo {
  const info: PublicLinkInfo = {
    public: pub,
    public_source: pub === null ? '' : 'bucket_acl',
    max_expires_seconds: max,
    domains: [
      domain('lemuni-assets-1250000000.cos.ap-guangzhou.myqcloud.com', 'default', true, true, '', ''),
      domain('lemuni-assets-1250000000.cos.accelerate.myqcloud.com', 'accelerate', true, false, '', ''),
      domain('static.example.com', 'custom_origin', true, false, '', ''),
      domain('cdn.example.com', 'cdn', false, false, 'CDN 域名的鉴权密钥拿不到，只能生成不带签名的地址。',
        'The CDN authentication key is not available, so only unsigned links can be created.'),
    ],
    warnings: ['经 CDN 或自定义域名访问时以存储桶权限为准。'],
    warnings_en: ['Access through CDN or custom domains follows the bucket permission.'],
  };
  return info;
}

function linkState(name: string, exportMode: boolean, info: PublicLinkInfo): PublicLinkState {
  const e = entry(BUCKET_DIR, name, exportMode, 1840000, 1);
  const st = new PublicLinkState(e, exportMode);
  st.autoStart = false;
  st.applyInfo(info);
  st.preset = '3600';
  return st;
}

function shareRec(storage: string, paths: string[], pw: string, createdDays: number, expiresDays: number): Share {
  const created = new Date(Date.UTC(2026, 11, 14, 2, 30) - createdDays * 86400000).toISOString();
  const expires = expiresDays === 0 ? '0001-01-01T00:00:00Z' : new Date(Date.UTC(2026, 11, 14, 2, 30) + expiresDays * 86400000).toISOString();
  const s: Share = {
    id: storage + createdDays, url: 'https://pan.baidu.com/s/1Q' + createdDays + 'xYzAbC', password: pw, paths: paths,
    created: created, expires: expires, storage: storage
  };
  return s;
}

function seedShares(): void {
  sharesModel.seeded = true;
  sharesModel.loaded = true;
  sharesModel.items = [
    shareRec('百度网盘', ['/百度网盘/项目资料/季度报告.pdf'], 'x7k2', 0, 7),
    shareRec('百度网盘', ['/百度网盘/项目资料/设计稿', '/百度网盘/项目资料/预算.xlsx', '/百度网盘/项目资料/封面.png'], 'm3p9', 2, 0),
    shareRec('百度网盘', ['/百度网盘/项目资料/演示视频.mp4'], '', 5, 30),
  ];
  const err: ShareListError = { storage: '阿里云盘', code: 'auth_expired', message: '登录已过期，请重新登录' };
  sharesModel.errors = [err];
}

// ---------------- 打开分享链接（固定数据，不联网） ----------------

const SHARE_TEXT: string = '通过百度网盘分享的文件：2026 设计素材合集\n链接：https://pan.baidu.com/s/1AbCdEfGhIjK 提取码：x7k2';
const SHARE_URL: string = 'https://pan.baidu.com/s/1AbCdEfGhIjK';

function sItem(p: string, dir: boolean, size: number, days: number): ShareItem {
  const it: ShareItem = {
    path: p, name: p.substring(p.lastIndexOf('/') + 1), is_dir: dir, size: dir ? -1 : size,
    mod_time: new Date(Date.UTC(2026, 10, 20, 8, 0) - days * 86400000).toISOString()
  };
  return it;
}

function shareLink(provider: string, name: string, url: string, supported: boolean): ShareLinkRef {
  const l: ShareLinkRef = { provider: provider, provider_name: name, supported: supported, url: url, has_password: true };
  return l;
}

/** 分享对话框的固定状态：phase / error 按场景给，ready 时带目录树（展开一个目录、部分勾选、有「加载更多」）。 */
function shareFixture(phase: string, error: string, text: string): ShareOpenState {
  const s = new ShareOpenState(text);
  s.autoStart = false;
  s.provider = 'baidu';
  s.providerName = '百度网盘';
  s.link = SHARE_URL;
  s.links = [shareLink('baidu', '百度网盘', SHARE_URL, true)];
  s.index = 0;
  s.phase = phase;
  s.error = error;
  if (phase !== 'ready') {
    return s;
  }
  s.info = {
    title: '2026 设计素材合集', owner: '林**', created: '2026-11-28T10:00:00Z', expires: '2026-12-28T10:00:00Z',
    file_count: 128, total_size: 6652000000
  };
  s.openedVia = '百度网盘';
  s.canSaveTo = ['百度网盘'];
  s.target = '/百度网盘/我的转存/设计素材';
  s.relay = '百度网盘';
  const tr = s.tree;
  tr.totalFiles = 128;
  tr.totalSize = 6652000000;
  tr.setPage('/', [
    sItem('/UI 设计稿', true, 0, 2), sItem('/品牌规范', true, 0, 5), sItem('/插画', true, 0, 9),
    sItem('/字体包.zip', false, 1240000000, 12), sItem('/使用说明.pdf', false, 2380000, 1), sItem('/封面.png', false, 4100000, 3)
  ], '', false);
  tr.setPage('/UI 设计稿', [
    sItem('/UI 设计稿/首页.fig', false, 86000000, 2), sItem('/UI 设计稿/设置页.fig', false, 42000000, 2),
    sItem('/UI 设计稿/图标', true, 0, 4), sItem('/UI 设计稿/动效演示.mp4', false, 734000000, 6)
  ], 'next-page', false);
  const n = tr.node('/UI 设计稿');
  if (n !== undefined) {
    n.expanded = true;
  }
  tr.toggle('/UI 设计稿/首页.fig');
  tr.toggle('/UI 设计稿/动效演示.mp4');
  tr.toggle('/品牌规范');
  tr.toggle('/使用说明.pdf');
  s.refresh();
  return s;
}

/** 场景列表：卡片、列表、分屏、加载骨架（含「较慢」）、空目录、失败、存储总览、存储桶、外观设置、同名冲突对话框。 */
function scenes(): Scene[] {
  const wide = (name: string, setup: () => void): Scene => new Scene(name, 1280, 800, setup);
  const phone = (name: string, setup: () => void): Scene => new Scene(name, 384, 820, setup);
  return [
    wide('01-cards-tablet', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 156)], 0);
    }),
    wide('02-list-tablet', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'list', 140)], 0);
    }),
    wide('03-split-tablet', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 112), seededPane('/腾讯云账号', sampleBuckets(), 'list', 140)], 0);
    }),
    wide('04-skeleton-cards-slow', () => {
      const p = seededPane(DIR, [], 'grid', 150);
      p.loading = true;
      p.slow = true;
      oneTab([p], 0);
    }),
    wide('05-skeleton-list-refresh', () => {
      const a = seededPane(DIR, [], 'list', 140);
      a.loading = true;
      const b = seededPane(DIR, sampleEntries(), 'grid', 120);
      b.refreshing = true;
      oneTab([a, b], 1);
    }),
    wide('06-buckets-cards', () => {
      oneTab([seededPane('/腾讯云账号', sampleBuckets(), 'grid', 168)], 0);
    }),
    wide('07-empty-and-error', () => {
      const a = seededPane(DIR + '/照片', [], 'grid', 140);
      const b = seededPane('/阿里云盘/文档', [], 'list', 140);
      b.error = '需要重新登录：登录已过期（auth_expired）';
      oneTab([a, b], 0);
    }),
    wide('08-appearance', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      app.section = PageId.APPEARANCE;
    }),
    wide('09-cards-indigo-compact-large', () => {
      theme.accent = 'indigo';
      theme.compact = true;
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 232)], 0);
    }),
    wide('10-conflict-dialog', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'list', 140)], 0);
      app.chooseConflict('季度报告.pdf', true);
    }),
    phone('11-phone-root', () => {
      oneTab([seededPane('/', [], 'grid', 140)], 0);
    }),
    phone('12-phone-cards', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      browser.clip = null;
    }),
    phone('13-phone-list', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'list', 140)], 0);
    }),
    phone('14-phone-skeleton', () => {
      const p = seededPane(DIR, [], 'list', 140);
      p.loading = true;
      oneTab([p], 0);
    }),
    phone('15-phone-select-clip', () => {
      const p = seededPane(DIR, sampleEntries(), 'grid', 140);
      p.selecting = true;
      p.selected = [DIR + '/季度报告.pdf', DIR + '/预算.xlsx'];
      oneTab([p], 0);
    }),
    phone('16-phone-appearance', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      app.section = PageId.APPEARANCE;
    }),
    phone('17-share-loading-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      shareHost.cur = shareFixture('loading', '', SHARE_TEXT);
    }),
    wide('18-share-tree-tablet', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      shareHost.cur = shareFixture('ready', '', SHARE_TEXT);
    }),
    phone('19-share-selected-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      shareHost.cur = shareFixture('ready', '', SHARE_TEXT);
    }),
    wide('20-share-cross-drive-tablet', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'list', 140)], 0);
      const st = shareFixture('ready', '', SHARE_TEXT);
      st.canSaveTo = ['百度网盘', '百度网盘-工作'];
      st.setTarget('/NAS/素材/2026');
      shareHost.cur = st;
    }),
    phone('21-share-password-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      shareHost.cur = shareFixture('error', 'password', 'https://pan.baidu.com/s/1AbCdEfGhIjK');
    }),
    phone('22-share-unavailable-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      shareHost.cur = shareFixture('error', 'unavailable', SHARE_TEXT);
    }),
    wide('23-share-unsupported-tablet', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      const st = shareFixture('error', 'unsupported', 'https://pan.xunlei.com/s/VNa1b2c3d4e5f6');
      st.provider = 'thunder';
      st.providerName = '迅雷云盘';
      st.link = 'https://pan.xunlei.com/s/VNa1b2c3d4e5f6';
      st.links = [shareLink('thunder', '迅雷云盘', st.link, false)];
      shareHost.cur = st;
    }),
    phone('24-share-verify-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      shareHost.cur = shareFixture('error', 'verify', SHARE_TEXT);
    }),
    wide('25-share-no-storage-tablet', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      const st = shareFixture('error', 'nostorage', 'https://pan.quark.cn/s/0a1b2c3d4e5f');
      st.provider = 'quark';
      st.providerName = '夸克网盘';
      st.link = 'https://pan.quark.cn/s/0a1b2c3d4e5f';
      shareHost.cur = st;
    }),
    phone('26-share-idle-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      shareHost.cur = shareFixture('input', '', '');
    }),
    phone('27-delete-emulated-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      const it: DeleteInfoItem = { path: '/腾讯云账号/素材/a.png', mode: 'emulated', days: 30, can_purge: true };
      const info: DeleteInfo = { mode: 'emulated', days: 30, can_purge: true, items: [it] };
      app.chooseDelete(deleteTitle(['季度报告.pdf']), deletePlan(info));
    }),
    wide('28-delete-off-tablet', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'list', 140)], 0);
      const info: DeleteInfo = { mode: 'off', days: 0, can_purge: true, items: [] };
      app.chooseDelete(deleteTitle(['a', 'b', 'c']), deletePlan(info));
    }),
    wide('29-public-link-signed-tablet', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      const st = linkState('封面.png', false, cosInfo(false, 0));
      st.download = true;
      st.result = {
        url: 'https://lemuni-assets-1250000000.cos.ap-guangzhou.myqcloud.com/%E7%B4%A0%E6%9D%90/%E5%B0%81%E9%9D%A2.png?q-sign-algorithm=sha1&q-ak=AKID***&q-sign-time=1765679400%3B1765683000&q-key-time=1765679400%3B1765683000&q-header-list=&q-url-param-list=&q-signature=***',
        domain: 'lemuni-assets-1250000000.cos.ap-guangzhou.myqcloud.com', signed: true,
        expires: new Date(Date.UTC(2026, 11, 14, 7, 40)).toISOString(), public: false
      };
      filesUi.publicLink = st;
    }),
    phone('30-public-link-unsigned-private-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      const st = linkState('封面.png', false, cosInfo(false, 0));
      st.setDomain('cdn.example.com');
      st.result = { url: 'https://cdn.example.com/%E7%B4%A0%E6%9D%90/%E5%B0%81%E9%9D%A2.png', domain: 'cdn.example.com', signed: false,
        public: false };
      filesUi.publicLink = st;
    }),
    phone('31-public-link-custom-limit-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      const info = cosInfo(null, 7 * 86400);
      info.domains = [domain('assets.s3.us-east-1.amazonaws.com', 'default', true, true, '', '')];
      info.warnings = [];
      info.warnings_en = [];
      const st = linkState('封面.png', false, info);
      st.preset = 'custom';
      st.amount = '10';
      st.unit = 'd';
      filesUi.publicLink = st;
    }),
    wide('32-export-links-tablet', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'list', 140)], 0);
      const st = linkState('素材', true, cosInfo(true, 0));
      st.format = 'csv';
      const x = new ExportResult();
      x.name = '素材-links.csv';
      x.count = 100000;
      x.truncated = true;
      st.exported = x;
      filesUi.publicLink = st;
    }),
    phone('33-export-links-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'list', 140)], 0);
      filesUi.publicLink = linkState('素材', true, cosInfo(true, 0));
    }),
    wide('34-my-shares-tablet', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      app.section = PageId.SHARES;
    }),
    phone('35-my-shares-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      app.section = PageId.SHARES;
      app.fromMore = true;
    }),
    phone('36-settings-home-phone', () => {
      oneTab([seededPane(DIR, sampleEntries(), 'grid', 140)], 0);
      app.section = PageId.SETTINGS_HOME;
    }),
  ];
}

/** 离屏渲染的根：按当前场景尺寸摆放整个主界面与弹层。 */
@Builder
function stageBuilder() {
  Stack({ alignContent: Alignment.Top }) {
    Shell()
    MenuHost()
    DialogHost()
    ToastHost()
  }
  .width(stage.w)
  .height(stage.h)
  .backgroundColor(theme.c.background)
}

/**
 * 自测（--ps selftest 1 启动）：不启动内核，用固定的示例数据依次渲染各场景（深浅色 × 中英文），
 * 离屏截图写到 files/selftest/<场景>-<light|dark>-<zh|en>.png，并写 report.json。
 * 取回：scripts/selftest.sh（需要 hdc 连着设备，见 README）。
 */
@ComponentV2
export struct SelfTestPage {
  @Local status: string = '';
  @Local done: boolean = false;

  aboutToAppear(): void {
    api.offline = true;
    browser.offline = true;
    browser.init();
    seedGlobals();
    setTimeout(() => {
      this.run();
    }, 300);
  }

  private async save(name: string, pm: image.PixelMap, dir: string): Promise<void> {
    const packer = image.createImagePacker();
    const buf = await packer.packing(pm, { format: 'image/png', quality: 100 });
    const f = fileIo.openSync(dir + '/' + name + '.png', fileIo.OpenMode.CREATE | fileIo.OpenMode.WRITE_ONLY | fileIo.OpenMode.TRUNC);
    fileIo.writeSync(f.fd, buf);
    fileIo.closeSync(f);
    packer.release();
  }

  private async run(): Promise<void> {
    const ctx = app.context;
    if (ctx === null) {
      return;
    }
    const dir = ctx.filesDir + '/selftest';
    try {
      fileIo.mkdirSync(dir, true);
    } catch (e) {
      // 已存在
    }
    const report = new Report();
    const list = scenes();
    const modes: string[] = ['light', 'dark'];
    const langs: string[] = ['zh', 'en'];
    for (let i = 0; i < list.length; i++) {
      for (let m = 0; m < modes.length; m++) {
        for (let l = 0; l < langs.length; l++) {
          const sc = list[i];
          const name = sc.name + '-' + modes[m] + '-' + langs[l];
          const it = new ReportItem();
          it.name = name;
          it.width = sc.w;
          it.height = sc.h;
          this.status = name;
          try {
            // 每个场景从同一个起点开始
            app.dialog = null;
            app.menu = null;
            app.toast = null;
            shareHost.cur = null;
            filesUi.publicLink = null;
            app.section = PageId.FILES;
            app.fromMore = false;
            theme.accent = 'lemon';
            theme.compact = false;
            theme.mode = modes[m];
            i18nState.apply(langs[l]);
            stage.w = sc.w;
            stage.h = sc.h;
            app.windowWidth = sc.w;
            app.windowHeight = sc.h;
            sc.setup();
            await sleep(120);
            const pm = await this.getUIContext().getComponentSnapshot().createFromBuilder(() => {
              stageBuilder();
            }, 900, false);
            await this.save(name, pm, dir);
            pm.release();
            it.ok = true;
          } catch (e) {
            it.error = (e as Error).message ?? String(e);
            report.failed++;
            hilog.error(0x4c44, TAG, 'selftest %{public}s failed: %{public}s', name, it.error);
          }
          report.items.push(it);
        }
      }
    }
    try {
      const f = fileIo.openSync(dir + '/report.json', fileIo.OpenMode.CREATE | fileIo.OpenMode.WRITE_ONLY | fileIo.OpenMode.TRUNC);
      fileIo.writeSync(f.fd, JSON.stringify(report, null, 2));
      fileIo.closeSync(f);
    } catch (e) {
      hilog.error(0x4c44, TAG, 'selftest report failed');
    }
    hilog.info(0x4c44, TAG, 'selftest done: %{public}d scenes, %{public}d failed', report.items.length, report.failed);
    this.done = true;
    this.status = 'done ' + report.items.length + ' / failed ' + report.failed;
  }

  build() {
    Column({ space: 8 }) {
      Text('LemuniDrive selftest').fontSize(Type.headline).fontColor(theme.c.text)
      Text(this.status).fontSize(Type.footnote).fontColor(theme.c.text2)
      if (!this.done) {
        LoadingProgress().width(28).height(28).color(theme.c.text3)
      }
    }
    .width('100%')
    .height('100%')
    .justifyContent(FlexAlign.Center)
    .backgroundColor(theme.c.background)
  }
}
