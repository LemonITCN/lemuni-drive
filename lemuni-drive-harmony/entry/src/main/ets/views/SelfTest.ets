import { fileIo } from '@kit.CoreFileKit';
import { image } from '@kit.ImageKit';
import { hilog } from '@kit.PerformanceAnalysisKit';
import { api } from '../core/Api';
import { i18nState } from '../core/I18n';
import { DriverInfo, Entry, Quota, Remote, StorageInfo } from '../core/Types';
import { app, PageId, sleep } from '../model/AppModel';
import { browser, Pane, TabState } from '../model/Browser';
import { theme, Type } from '../theme/Theme';
import { Shell } from './Shell';
import { MenuHost, DialogHost, ToastHost } from '../components/Overlays';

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

function driverInfo(id: string, name: string, en: string): DriverInfo {
  const d: DriverInfo = { id: id, name: name, name_en: en };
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
  app.drivers = [driverInfo('baidu', '百度网盘', 'Baidu Netdisk'), driverInfo('aliyundrive', '阿里云盘', 'Aliyun Drive'),
    driverInfo('cos_account', '腾讯云账号', 'Tencent Cloud account'), driverInfo('s3', 'S3 兼容存储', 'S3 compatible'),
    driverInfo('webdav', 'WebDAV', 'WebDAV')];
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
            app.section = PageId.FILES;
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
