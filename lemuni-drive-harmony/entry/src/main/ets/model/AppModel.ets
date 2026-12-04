import core from 'liblemunidrive_napi.so';
import { common } from '@kit.AbilityKit';
import { window } from '@kit.ArkUI';
import { pasteboard } from '@kit.BasicServicesKit';
import { hilog } from '@kit.PerformanceAnalysisKit';
import { api, errText, itemsOf } from '../core/Api';
import { i18nState, t } from '../core/I18n';
import { masterKey } from '../core/MasterKey';
import { DriverInfo, Info, Remote, StorageInfo } from '../core/Types';
import { theme } from '../theme/Theme';
import { prefs } from './Prefs';

const TAG = 'LemuniDrive';

/**
 * 页面（docs/desktop.md §6.1）：主界面只有文件、传输、回收站；存储、远程服务器、对外服务、MCP 令牌、通用设置、关于
 * 都收在「设置」里。手机上「设置」是底部标签栏的一页（SETTINGS_HOME，列出各分类）；宽屏上点侧栏底部齿轮进入设置，
 * 侧栏换成设置分类列表。
 */
export enum PageId {
  FILES = 'files',
  TRANSFERS = 'transfers',
  TRASH = 'trash',
  STORAGES = 'storages',
  REMOTES = 'remotes',
  TOKENS = 'tokens',
  SERVER = 'server',
  SETTINGS = 'settings',
  ABOUT = 'about',
  /** 手机上的设置首页（分类列表） */
  SETTINGS_HOME = 'settings_home'
}

/** 设置里的分类页（顺序与桌面端设置窗口一致）。 */
export const SETTINGS_PAGES: string[] = [PageId.SETTINGS, PageId.STORAGES, PageId.REMOTES, PageId.SERVER, PageId.TOKENS,
  PageId.ABOUT];

/** 主界面的页。 */
export const MAIN_PAGES: string[] = [PageId.FILES, PageId.TRANSFERS, PageId.TRASH];

/** 从侧栏、文件页等处发起的存储操作（添加 / 编辑 / 重新登录），由 Shell 统一弹出对应面板。 */
export class StorageReq {
  kind: string;
  storage: StorageInfo | null;

  constructor(kind: string, storage: StorageInfo | null) {
    this.kind = kind;
    this.storage = storage;
  }
}

export class ToastItem {
  text: string;
  error: boolean;
  id: number;

  constructor(text: string, error: boolean, id: number) {
    this.text = text;
    this.error = error;
    this.id = id;
  }
}

/** 对话框：确认或输入一行文字。 */
@ObservedV2
export class DialogReq {
  title: string = '';
  message: string = '';
  input: boolean = false;
  @Trace value: string = '';
  placeholder: string = '';
  okText: string = '';
  danger: boolean = false;
  resolve: (v: string | null) => void = () => {};
}

export class MenuItem {
  label: string;
  icon: string;
  danger: boolean;
  disabled: boolean;
  run: () => void;

  constructor(label: string, icon: string, run: () => void, danger: boolean = false, disabled: boolean = false) {
    this.label = label;
    this.icon = icon;
    this.run = run;
    this.danger = danger;
    this.disabled = disabled;
  }
}

/** 操作菜单（手机底部弹出，宽屏居中）。 */
export class MenuReq {
  title: string;
  items: MenuItem[];

  constructor(title: string, items: MenuItem[]) {
    this.title = title;
    this.items = items;
  }
}

export type EventListener = (event: string, data: Record<string, Object>) => void;

class EventMsg {
  event: string = '';
  data: Record<string, Object> = {};
}

/** 全局状态：内核启停、窗口尺寸与断点、当前页、管理目标、提示与对话框、事件分发。 */
@ObservedV2
export class AppModel {
  /** starting / ready / failed */
  @Trace phase: string = 'starting';
  @Trace startError: string = '';
  @Trace info: Info | null = null;
  @Trace windowWidth: number = 360;
  @Trace windowHeight: number = 780;
  @Trace section: string = PageId.FILES;
  /** 手机上从「设置」首页进入的分类页（返回回到设置首页） */
  @Trace fromMore: boolean = false;
  /** 进入设置前所在的主界面页（宽屏退出设置时回到这里） */
  @Trace lastMain: string = PageId.FILES;
  @Trace storageReq: StorageReq | null = null;
  @Trace remotes: Remote[] = [];
  @Trace managing: Remote | null = null;
  @Trace toast: ToastItem | null = null;
  @Trace dialog: DialogReq | null = null;
  @Trace menu: MenuReq | null = null;
  @Trace drivers: DriverInfo[] = [];
  @Trace storages: StorageInfo[] = [];
  /** 文件页要打开的目录（从存储页「打开」等跳转时设置） */
  @Trace openPath: string = '';
  @Trace openPathSeq: number = 0;
  /** 返回键交给当前页处理（文件页回上一级等）：返回 true 表示已处理 */
  backHandlers: Map<string, () => boolean> = new Map();

  context: common.UIAbilityContext | null = null;
  window: window.Window | null = null;
  dataDir: string = '';
  private toastSeq: number = 0;
  private listeners: EventListener[] = [];
  private eventsHandle: number = 0;
  private eventsGen: number = 0;

  /** 断点：sm 手机竖屏、md 折叠屏展开 / 小平板、lg 平板横屏。 */
  get bp(): string {
    if (this.windowWidth >= 840) {
      return 'lg';
    }
    if (this.windowWidth >= 600) {
      return 'md';
    }
    return 'sm';
  }

  /** 宽屏：左侧栏 + 右侧内容。 */
  get wide(): boolean {
    return this.windowWidth >= 600;
  }

  setWindowSize(w: number, h: number): void {
    this.windowWidth = w;
    this.windowHeight = h;
    // 折叠屏展开、分屏变宽：设置首页在宽屏上没有单独的页，换成第一个分类
    if (this.wide && this.section === PageId.SETTINGS_HOME) {
      this.go(PageId.SETTINGS);
    }
  }

  /** 当前是否在设置里（宽屏时侧栏换成设置分类）。 */
  get inSettings(): boolean {
    return this.section === PageId.SETTINGS_HOME || SETTINGS_PAGES.includes(this.section);
  }

  // ---------------- 内核 ----------------

  init(ctx: common.UIAbilityContext): void {
    this.context = ctx;
    prefs.load(ctx);
    i18nState.apply(prefs.language);
    this.dataDir = ctx.filesDir + '/lemuni-drive';
    this.start();
  }

  /** 启动进程内内核并读取 /info。失败时显示错误页（可重试）。 */
  async start(): Promise<void> {
    this.phase = 'starting';
    this.startError = '';
    try {
      if (core === undefined || core === null) {
        throw new Error(t('boot.noNative'));
      }
      if (!core.isRunning()) {
        const key = await masterKey(this.dataDir);
        const opts: Record<string, string> = { 'log_level': 'info' };
        if (key.length > 0) {
          opts['master_key'] = key;
        }
        await core.start(this.dataDir, JSON.stringify(opts));
      }
      this.info = await api.get<Info>('/info', true);
      this.phase = 'ready';
      this.startEvents();
      this.refreshStorages();
    } catch (e) {
      hilog.error(0x4c44, TAG, 'core start failed: %{public}s', errText(e as Error));
      this.startError = errText(e as Error);
      this.phase = 'failed';
    }
  }

  async stop(): Promise<void> {
    this.eventsGen++;
    try {
      if (this.eventsHandle > 0) {
        core.eventsClose(this.eventsHandle);
        this.eventsHandle = 0;
      }
      await core.stop();
    } catch (e) {
      // 退出时内核已经停了
    }
  }

  coreVersion(): string {
    try {
      return core.version();
    } catch (e) {
      return '';
    }
  }

  // ---------------- 事件流（spec §15.3） ----------------

  onEvent(fn: EventListener): () => void {
    this.listeners.push(fn);
    return () => {
      const i = this.listeners.indexOf(fn);
      if (i >= 0) {
        this.listeners.splice(i, 1);
      }
    };
  }

  private async startEvents(): Promise<void> {
    const gen = ++this.eventsGen;
    while (gen === this.eventsGen && core.isRunning()) {
      try {
        this.eventsHandle = await core.eventsOpen('');
        for (; ;) {
          const s = await core.eventsNext(this.eventsHandle);
          if (s.length === 0 || gen !== this.eventsGen) {
            break;
          }
          this.dispatch(s);
        }
      } catch (e) {
        hilog.warn(0x4c44, TAG, 'events: %{public}s', errText(e as Error));
      }
      if (gen !== this.eventsGen) {
        return;
      }
      await sleep(2000);
    }
  }

  private dispatch(s: string): void {
    let m: EventMsg;
    try {
      m = JSON.parse(s) as EventMsg;
    } catch (e) {
      return;
    }
    if (m.event === 'storage.status') {
      this.refreshStorages();
    }
    const data: Record<string, Object> = m.data ?? {};
    this.listeners.slice().forEach((fn: EventListener) => {
      try {
        fn(m.event, data);
      } catch (e) {
        hilog.warn(0x4c44, TAG, 'event listener failed');
      }
    });
  }

  // ---------------- 存储与驱动缓存 ----------------

  async refreshStorages(): Promise<void> {
    try {
      const list = itemsOf<StorageInfo>(await api.get<Object>('/storages'));
      list.sort((a: StorageInfo, b: StorageInfo) => a.name.localeCompare(b.name));
      this.storages = list;
    } catch (e) {
      // 页面自己会显示错误
    }
    this.refreshRemotes();
  }

  /** 侧栏「位置」里的远程服务器（管理服务器模式下没有）。 */
  async refreshRemotes(): Promise<void> {
    if (this.managing !== null) {
      this.remotes = [];
      return;
    }
    try {
      const list = itemsOf<Remote>(await api.get<Object>('/remotes'));
      list.sort((a: Remote, b: Remote) => a.name.localeCompare(b.name));
      this.remotes = list;
    } catch (e) {
      // 侧栏不显示错误；设置里的远程服务器页会显示
    }
  }

  async loadDrivers(): Promise<DriverInfo[]> {
    if (this.drivers.length === 0) {
      this.drivers = itemsOf<DriverInfo>(await api.get<Object>('/drivers'));
    }
    return this.drivers;
  }

  driver(id: string): DriverInfo | undefined {
    for (let i = 0; i < this.drivers.length; i++) {
      if (this.drivers[i].id === id) {
        return this.drivers[i];
      }
    }
    return undefined;
  }

  // ---------------- 导航 ----------------

  go(section: string, fromMore: boolean = false): void {
    this.section = section;
    this.fromMore = fromMore;
    if (MAIN_PAGES.includes(section)) {
      this.lastMain = section;
    }
  }

  /** 打开设置里的某个分类：手机上从设置首页进入（返回回到首页），宽屏上直接切到该分类。 */
  openSettings(page: string = PageId.SETTINGS): void {
    if (this.wide) {
      this.go(page === PageId.SETTINGS_HOME ? PageId.SETTINGS : page);
    } else {
      this.go(page, page !== PageId.SETTINGS_HOME);
    }
  }

  /** 退出设置，回到进入前的主界面页。 */
  closeSettings(): void {
    this.go(this.lastMain);
  }

  /** 添加存储 / 编辑 / 重新登录（Shell 弹出对应面板）。 */
  requestStorage(kind: string, s: StorageInfo | null = null): void {
    this.loadDrivers().catch(() => {});
    this.storageReq = new StorageReq(kind, s);
  }

  openFiles(path: string): void {
    this.openPath = path;
    this.openPathSeq++;
    this.go(PageId.FILES);
  }

  /** 进入 / 退出「管理服务器」模式（spec §11）：之后的请求经 /remotes/{id}/proxy 转发。 */
  manage(r: Remote | null): void {
    api.target = r === null ? 0 : r.id;
    this.managing = r;
    this.drivers = [];
    this.storages = [];
    this.refreshStorages();
    this.openSettings(r === null ? PageId.REMOTES : PageId.STORAGES);
  }

  /** 系统返回键：先关弹层，再交给当前页，再回到「更多」。 */
  back(): boolean {
    if (this.menu !== null) {
      this.menu = null;
      return true;
    }
    if (this.dialog !== null) {
      this.dialog.resolve(null);
      this.dialog = null;
      return true;
    }
    if (this.storageReq !== null) {
      this.storageReq = null;
      return true;
    }
    const h = this.backHandlers.get(this.section);
    if (h !== undefined && h()) {
      return true;
    }
    if (!this.wide && this.fromMore) {
      this.go(PageId.SETTINGS_HOME);
      return true;
    }
    if (this.wide && this.inSettings) {
      this.closeSettings();
      return true;
    }
    // 手机上其他标签页按返回先回到「文件」，再按才退出
    if (!this.wide && this.section !== PageId.FILES) {
      this.go(PageId.FILES);
      return true;
    }
    return false;
  }

  // ---------------- 提示、对话框、菜单 ----------------

  showToast(text: string, error: boolean = false): void {
    const id = ++this.toastSeq;
    this.toast = new ToastItem(text, error, id);
    setTimeout(() => {
      if (this.toast !== null && this.toast.id === id) {
        this.toast = null;
      }
    }, error ? 4200 : 2400);
  }

  fail(e: Object | null | undefined): void {
    this.showToast(errText(e), true);
  }

  confirm(title: string, message: string, okText: string, danger: boolean = false): Promise<boolean> {
    return new Promise<boolean>((resolve) => {
      const d = new DialogReq();
      d.title = title;
      d.message = message;
      d.okText = okText;
      d.danger = danger;
      d.resolve = (v: string | null) => resolve(v !== null);
      this.dialog = d;
    });
  }

  prompt(title: string, value: string, placeholder: string = '', okText: string = ''): Promise<string | null> {
    return new Promise<string | null>((resolve) => {
      const d = new DialogReq();
      d.title = title;
      d.input = true;
      d.value = value;
      d.placeholder = placeholder;
      d.okText = okText.length > 0 ? okText : t('common.ok');
      d.resolve = resolve;
      this.dialog = d;
    });
  }

  showMenu(title: string, items: MenuItem[]): void {
    this.menu = new MenuReq(title, items);
  }

  copy(text: string, toastText: string = ''): void {
    try {
      const data = pasteboard.createData(pasteboard.MIMETYPE_TEXT_PLAIN, text);
      pasteboard.getSystemPasteboard().setDataSync(data);
      this.showToast(toastText.length > 0 ? toastText : t('common.copied'));
    } catch (e) {
      this.fail(e as Error);
    }
  }

  /** 用系统浏览器打开 https 地址（授权页等）；打不开时复制地址。 */
  openUrl(u: string): void {
    const c = this.context;
    if (c === null || !u.startsWith('https://')) {
      this.copy(u);
      return;
    }
    c.openLink(u, { appLinkingOnly: false }).catch(() => this.copy(u, t('login.urlCopied')));
  }

  applySystemBars(): void {
    const win = this.window;
    if (win === null) {
      return;
    }
    const c = theme.c;
    try {
      win.setWindowBackgroundColor(c.background);
      win.setWindowSystemBarProperties({
        statusBarContentColor: c.dark ? '#FFFFFF' : '#000000',
        navigationBarContentColor: c.dark ? '#FFFFFF' : '#000000'
      });
    } catch (e) {
      hilog.warn(0x4c44, TAG, 'system bar style failed');
    }
  }
}

export function sleep(ms: number): Promise<void> {
  return new Promise<void>((resolve) => setTimeout(resolve, ms));
}

export const app: AppModel = new AppModel();
