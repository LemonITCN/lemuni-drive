import { pasteboard } from '@kit.BasicServicesKit';
import { api, errText, q } from '../core/Api';
import {
  clampCardSize, depthOf, isAccountDriver, newViewState, parsePathList, parseTabs, rememberView, SavedTab, SavedTabs,
  sortEntries, topOf, uniqueName, viewStateFor, ViewState, visibleEntries
} from '../core/Browse';
import { DeleteInfo, DeleteInfoBody } from '../core/DeleteChoice';
import { baseName, joinPath, parentPath } from '../core/Format';
import { t } from '../core/I18n';
import { Entry, EntryPage, OpResult, Quota, StorageInfo } from '../core/Types';
import { app, ConflictChoice } from './AppModel';
import { prefs } from './Prefs';

/** 打开目录多久还没返回算「网盘响应较慢」（§6）。 */
const SLOW_MS: number = 10000;
/** 目录缓存最多留多少个目录。 */
const CACHE_LIMIT: number = 80;
/** 每个目录的视图最多记多少条。 */
const VIEWS_LIMIT: number = 400;

class CachedDir {
  entries: Entry[];
  next: string;

  constructor(entries: Entry[], next: string) {
    this.entries = entries;
    this.next = next;
  }
}

/** 应用内剪贴板：复制或剪切的条目（统一路径）。 */
export class Clip {
  mode: string;
  paths: string[];

  constructor(mode: string, paths: string[]) {
    this.mode = mode;
    this.paths = paths;
  }
}

let paneSeq: number = 0;

/**
 * 一个浏览窗格：位置、前进后退历史、列表、选择、搜索、视图（卡片 / 列表、排序、卡片大小）、加载状态。
 * 每个标签页有一个窗格，分屏时两个。
 */
@ObservedV2
export class Pane {
  readonly id: number = ++paneSeq;
  @Trace path: string = '/';
  @Trace backStack: string[] = [];
  @Trace fwdStack: string[] = [];
  /** 当前目录的全部条目（已排序，含隐藏文件；显示时再按设置过滤） */
  @Trace entries: Entry[] = [];
  /** 没有缓存、正在读取（显示骨架） */
  @Trace loading: boolean = false;
  /** 先显示了缓存、后台正在刷新（顶栏细进度条） */
  @Trace refreshing: boolean = false;
  /** 读取超过 10 秒 */
  @Trace slow: boolean = false;
  /** 用户取消了读取 */
  @Trace cancelled: boolean = false;
  @Trace error: string = '';
  @Trace nextCursor: string = '';
  @Trace loadingMore: boolean = false;
  @Trace selecting: boolean = false;
  @Trace selected: string[] = [];
  @Trace searching: boolean = false;
  @Trace query: string = '';
  @Trace results: Entry[] = [];
  @Trace searchBusy: boolean = false;
  @Trace view: string = 'grid';
  @Trace sortKey: string = 'name';
  @Trace sortDesc: boolean = false;
  @Trace cardSize: number = 140;
  @Trace quota: Quota | null = null;
  /** 每个目录离开时的滚动位置（第一个可见条目的序号） */
  scrollIndex: Map<string, number> = new Map();
  /** 自测：用给定的数据，不访问内核 */
  seeded: boolean = false;
  private seq: number = 0;
  private slowTimer: number = -1;

  get atRoot(): boolean {
    return this.path === '/';
  }

  get depth(): number {
    return depthOf(this.path);
  }

  get top(): string {
    return topOf(this.path);
  }

  /** 当前是账号型存储的第一层（存储桶列表）。 */
  get bucketList(): boolean {
    if (this.depth !== 1) {
      return false;
    }
    const s = app.storages.find((x: StorageInfo) => x.name === this.top);
    return s !== undefined && isAccountDriver(s.driver);
  }

  /** 显示的条目（按「显示隐藏文件」过滤）。 */
  shown(): Entry[] {
    if (this.searching && this.query.trim().length > 0) {
      return visibleEntries(this.results, browser.showHidden);
    }
    return visibleEntries(this.entries, browser.showHidden);
  }

  /** 应用这个目录记住的视图。 */
  private applyViewState(): void {
    const v = viewStateFor(this.path, prefs.views, prefs.defaultViewState());
    this.view = v.view;
    this.sortKey = v.sortKey;
    this.sortDesc = v.sortDesc;
    this.cardSize = v.cardSize;
  }

  private rememberViewState(): void {
    prefs.setViews(rememberView(prefs.views, this.path, newViewState(this.view, this.sortKey, this.sortDesc, this.cardSize),
      VIEWS_LIMIT));
  }

  /** 打开目录（记入后退历史）。 */
  open(path: string, push: boolean = true): void {
    const p = path.length > 0 ? path : '/';
    if (push && p !== this.path) {
      this.backStack = this.backStack.concat([this.path]).slice(-50);
      this.fwdStack = [];
    }
    this.path = p;
    this.selecting = false;
    this.selected = [];
    this.searching = false;
    this.query = '';
    this.results = [];
    this.quota = null;
    this.applyViewState();
    browser.pathChanged(this);
    this.load(false);
  }

  canBack(): boolean {
    return this.backStack.length > 0;
  }

  canForward(): boolean {
    return this.fwdStack.length > 0;
  }

  goBack(): void {
    if (this.backStack.length === 0) {
      return;
    }
    const p = this.backStack[this.backStack.length - 1];
    this.backStack = this.backStack.slice(0, this.backStack.length - 1);
    this.fwdStack = this.fwdStack.concat([this.path]);
    this.open(p, false);
  }

  goForward(): void {
    if (this.fwdStack.length === 0) {
      return;
    }
    const p = this.fwdStack[this.fwdStack.length - 1];
    this.fwdStack = this.fwdStack.slice(0, this.fwdStack.length - 1);
    this.backStack = this.backStack.concat([this.path]);
    this.open(p, false);
  }

  /** 上一级；已经在根目录时返回 false。搜索与多选先退出。 */
  up(): boolean {
    if (this.searching) {
      this.closeSearch();
      return true;
    }
    if (this.selecting) {
      this.clearSelection();
      return true;
    }
    if (this.atRoot) {
      return false;
    }
    this.open(parentPath(this.path));
    return true;
  }

  private stopSlowTimer(): void {
    if (this.slowTimer >= 0) {
      clearTimeout(this.slowTimer);
      this.slowTimer = -1;
    }
  }

  /**
   * 读取当前目录（§6）：缓存过的先立即显示上次内容，同时后台刷新；没缓存过的显示骨架。
   * refresh 要求内核跳过驱动的列表缓存（下拉刷新、刷新按钮）。
   */
  async load(refresh: boolean): Promise<void> {
    if (this.seeded) {
      return;
    }
    const gen = ++this.seq;
    const path = this.path;
    const cached = browser.cacheGet(path);
    this.error = '';
    this.cancelled = false;
    this.slow = false;
    if (cached !== undefined) {
      this.entries = sortEntries(cached.entries, this.sortKey, this.sortDesc);
      this.nextCursor = cached.next;
      this.loading = false;
      this.refreshing = true;
    } else {
      this.entries = [];
      this.nextCursor = '';
      this.loading = true;
      this.refreshing = false;
    }
    this.stopSlowTimer();
    this.slowTimer = setTimeout(() => {
      if (gen === this.seq && (this.loading || this.refreshing)) {
        this.slow = true;
      }
    }, SLOW_MS);
    try {
      const r = await api.get<EntryPage>('/fs/list?' + q().add('path', path).add('limit', 500)
        .add('refresh', refresh ? 1 : undefined).toString());
      if (gen !== this.seq) {
        return;
      }
      const items = r.items ?? [];
      browser.cachePut(path, items, r.next_cursor ?? '');
      this.entries = sortEntries(items, this.sortKey, this.sortDesc);
      this.nextCursor = r.next_cursor ?? '';
      if (this.depth === 1) {
        browser.noteStorageListing(this.top, items.length);
      }
    } catch (e) {
      if (gen === this.seq) {
        this.error = errText(e as Error);
      }
    } finally {
      if (gen === this.seq) {
        this.loading = false;
        this.refreshing = false;
        this.slow = false;
        this.stopSlowTimer();
      }
    }
    if (gen === this.seq) {
      this.loadQuota(gen);
    }
  }

  /** 取消正在进行的读取（网盘太慢时）。有缓存内容时保留，没有时显示「已取消」与重试。 */
  cancel(): void {
    this.seq++;
    this.stopSlowTimer();
    this.slow = false;
    this.refreshing = false;
    if (this.loading) {
      this.loading = false;
      this.cancelled = true;
    }
  }

  private async loadQuota(gen: number): Promise<void> {
    if (this.depth !== 1 || this.bucketList) {
      this.quota = null;
      return;
    }
    try {
      const qt = await api.get<Quota>('/quota?' + q().add('path', this.path).toString());
      if (gen === this.seq) {
        this.quota = qt;
        browser.noteQuota(this.top, qt);
      }
    } catch (e) {
      // 不支持容量查询的存储不显示
    }
  }

  async loadMore(): Promise<void> {
    if (this.seeded || this.nextCursor.length === 0 || this.loadingMore || this.loading) {
      return;
    }
    const gen = this.seq;
    this.loadingMore = true;
    try {
      const r = await api.get<EntryPage>('/fs/list?' + q().add('path', this.path).add('limit', 500)
        .add('cursor', this.nextCursor).toString());
      if (gen !== this.seq) {
        return;
      }
      this.entries = sortEntries(this.entries.concat(r.items ?? []), this.sortKey, this.sortDesc);
      this.nextCursor = r.next_cursor ?? '';
    } catch (e) {
      app.fail(e as Error);
    } finally {
      this.loadingMore = false;
    }
  }

  // ---------------- 视图 ----------------

  setView(v: string): void {
    this.view = v === 'list' ? 'list' : 'grid';
    this.rememberViewState();
  }

  setSort(key: string, desc?: boolean): void {
    if (desc !== undefined) {
      this.sortKey = key;
      this.sortDesc = desc;
    } else if (this.sortKey === key) {
      this.sortDesc = !this.sortDesc;
    } else {
      this.sortKey = key;
      this.sortDesc = key === 'time' || key === 'size';
    }
    this.entries = sortEntries(this.entries, this.sortKey, this.sortDesc);
    this.results = sortEntries(this.results, this.sortKey, this.sortDesc);
    this.rememberViewState();
  }

  /** 改卡片大小（滑块拖动、捏合时连续调用；save 为 true 时记下来）。 */
  setCardSize(n: number, save: boolean): void {
    this.cardSize = clampCardSize(n);
    if (save) {
      this.rememberViewState();
    }
  }

  stepCardSize(dir: number): void {
    this.setCardSize(this.cardSize + dir * 24, true);
  }

  // ---------------- 选择 ----------------

  isSelected(p: string): boolean {
    return this.selected.includes(p);
  }

  toggle(p: string): void {
    if (this.isSelected(p)) {
      this.selected = this.selected.filter((x: string) => x !== p);
    } else {
      this.selected = this.selected.concat([p]);
    }
    if (this.selected.length === 0) {
      this.selecting = false;
    }
  }

  startSelect(p: string): void {
    if (this.atRoot) {
      return;
    }
    this.selecting = true;
    this.selected = [p];
  }

  selectAll(): void {
    if (this.atRoot) {
      return;
    }
    this.selecting = true;
    this.selected = this.shown().map((e: Entry) => e.path);
  }

  clearSelection(): void {
    this.selecting = false;
    this.selected = [];
  }

  selectedEntries(): Entry[] {
    const all = this.searching ? this.results : this.entries;
    return all.filter((e: Entry) => this.selected.includes(e.path));
  }

  // ---------------- 搜索（/fs/find，名称通配） ----------------

  openSearch(): void {
    this.searching = true;
  }

  closeSearch(): void {
    this.searching = false;
    this.query = '';
    this.results = [];
    this.searchBusy = false;
  }

  async search(text: string): Promise<void> {
    this.query = text;
    const s = text.trim();
    if (s.length === 0) {
      this.results = [];
      return;
    }
    if (this.seeded) {
      return;
    }
    const gen = ++this.seq;
    this.searchBusy = true;
    try {
      const pattern = s.includes('*') || s.includes('?') ? s : '*' + s + '*';
      const r = await api.get<EntryPage>('/fs/find?' + q().add('path', this.path).add('name', pattern).add('limit', 300).toString());
      if (gen === this.seq) {
        this.results = sortEntries(r.items ?? [], this.sortKey, this.sortDesc);
      }
    } catch (e) {
      if (gen === this.seq) {
        app.fail(e as Error);
      }
    } finally {
      if (gen === this.seq) {
        this.searchBusy = false;
      }
    }
  }

  // ---------------- 文件操作（§8.1；跨存储与大目录由内核转为传输任务） ----------------

  async mkdir(name: string): Promise<void> {
    await api.post<Entry>('/fs/mkdir', new PathBody(joinPath(this.path, name)));
    browser.refreshDir(this.path);
  }

  async rename(e: Entry, name: string): Promise<void> {
    await api.post<Entry>('/fs/rename', new RenameBody(e.path, name));
    browser.refreshDir(parentPath(e.path));
  }

  /** 删除确认框用：每个条目进哪种回收站、能否彻底删除（只读，spec §8.3）。 */
  async deleteInfo(items: Entry[]): Promise<DeleteInfo> {
    return await api.post<DeleteInfo>('/fs/delete-info', new DeleteInfoBody(items.map((e: Entry) => e.path)));
  }

  /** 逐个删除：permanent 为 true 时彻底删除，否则移到回收站。中途出错时已删的照样刷新，再把错误抛给调用方。 */
  async remove(items: Entry[], permanent: boolean = false): Promise<void> {
    try {
      for (let i = 0; i < items.length; i++) {
        await api.post<Object>('/fs/delete', new DeleteBody(items[i].path, permanent));
      }
      this.clearSelection();
    } finally {
      browser.refreshDir(this.path);
    }
  }

  describe(items: Entry[]): string {
    return items.length === 1 ? items[0].name : t('files.nItems', items.length);
  }

  /** 测试数据（自测页用）。 */
  seed(path: string, entries: Entry[], view: string, cardSize: number): void {
    this.seeded = true;
    this.path = path;
    this.entries = sortEntries(entries, 'name', false);
    this.view = view;
    this.cardSize = clampCardSize(cardSize);
  }
}

/** 一个标签页：一个窗格，分屏时两个。 */
@ObservedV2
export class TabState {
  readonly id: number = ++paneSeq;
  @Trace panes: Pane[] = [];
  @Trace focus: number = 0;

  get pane(): Pane {
    return this.panes[Math.min(this.focus, this.panes.length - 1)];
  }
}

/**
 * 文件浏览的全局状态（§4）：标签页、分屏、目录缓存、每个存储上次的目录、应用内剪贴板。
 * 切到传输、设置再回来，标签与位置都还在；退出后重开恢复全部标签。
 */
@ObservedV2
export class Browser {
  @Trace tabs: TabState[] = [];
  @Trace active: number = 0;
  @Trace showHidden: boolean = false;
  @Trace showExt: boolean = true;
  @Trace clip: Clip | null = null;
  /** 账号型存储的桶数量（侧栏「N 个存储桶」） */
  @Trace bucketCounts: Record<string, number> = {};
  /** 存储容量（侧栏容量条） */
  @Trace quotas: Record<string, Quota> = {};
  private cache: Map<string, CachedDir> = new Map();
  /** 目录列表里见过的存储驱动（键：存储的统一路径，如 /服务器名/存储名）：远程服务器上的存储按它判断链接能力 */
  storageDrivers: Map<string, string> = new Map();
  private ready: boolean = false;
  private saveTimer: number = -1;
  /** 自测：不保存、不访问内核 */
  offline: boolean = false;
  /** 应用内剪贴板为空时要读系统剪贴板：读系统剪贴板必须经用户点系统「粘贴」控件授权，这个窗格显示粘贴条 */
  @Trace sysPastePane: number = 0;
  /** 正在拖动的条目（分屏时窗格之间拖拽） */
  dragPaths: string[] = [];
  /** 拖动来自哪个窗格（拖回原窗格不处理） */
  dragFrom: number = 0;
  /** 输入框有焦点时，Ctrl+C / V / X / A 交给输入框，不当作文件操作 */
  textFocus: boolean = false;

  init(): void {
    if (this.ready) {
      return;
    }
    this.ready = true;
    this.showHidden = prefs.showHidden;
    this.showExt = prefs.showExt;
    const saved = parseTabs(prefs.tabs);
    const tabs: TabState[] = [];
    saved.tabs.forEach((st: SavedTab) => {
      const tab = new TabState();
      tab.panes = st.paths.map((p: string) => {
        const pane = new Pane();
        pane.path = p;
        return pane;
      });
      tab.focus = st.focus;
      tabs.push(tab);
    });
    this.tabs = tabs;
    this.active = saved.active;
    app.openHandler = (p: string) => this.openInFocused(p);
    app.storagesHook = (list: StorageInfo[]) => {
      this.loadSidebarInfo(list);
    };
    this.loadSidebarInfo(app.storages);
    app.onEvent((ev: string, data: Record<string, Object>) => {
      if (ev !== 'fs.changed') {
        return;
      }
      const p = data['path'];
      if (typeof p === 'string') {
        this.refreshDir(parentPath(p as string));
        this.refreshDir(p as string);
      }
    });
  }

  /** 窗格第一次显示时读取（恢复的标签页不在启动时一起读）。 */
  ensureLoaded(p: Pane): void {
    if (!p.seeded && p.entries.length === 0 && !p.loading && p.error.length === 0 && !p.cancelled) {
      p.open(p.path, false);
    }
  }

  get tab(): TabState {
    return this.tabs[Math.min(this.active, this.tabs.length - 1)];
  }

  /** 有焦点的窗格（手机上只有这一个）。 */
  get pane(): Pane {
    return this.tab.pane;
  }

  /** 全部可见窗格（活动标签的）。 */
  allPanes(): Pane[] {
    const out: Pane[] = [];
    this.tabs.forEach((tb: TabState) => tb.panes.forEach((p: Pane) => out.push(p)));
    return out;
  }

  // ---------------- 标签页与分屏 ----------------

  newTab(path?: string): void {
    const tab = new TabState();
    const pane = new Pane();
    tab.panes = [pane];
    const list = this.tabs.slice();
    list.splice(this.active + 1, 0, tab);
    this.tabs = list;
    this.active = this.active + 1;
    pane.open(path ?? this.pane.path, false);
    this.save();
  }

  closeTab(i: number): void {
    if (this.tabs.length <= 1 || i < 0 || i >= this.tabs.length) {
      return;
    }
    const list = this.tabs.slice();
    list.splice(i, 1);
    this.tabs = list;
    if (this.active >= i && this.active > 0) {
      this.active = this.active - 1;
    }
    this.save();
  }

  selectTab(i: number): void {
    if (i >= 0 && i < this.tabs.length) {
      this.active = i;
      this.ensureLoaded(this.pane);
      this.save();
    }
  }

  cycleTab(d: number): void {
    const n = this.tabs.length;
    this.selectTab(((this.active + d) % n + n) % n);
  }

  moveTab(from: number, to: number): void {
    const n = this.tabs.length;
    if (from < 0 || from >= n || to < 0 || to >= n || from === to) {
      return;
    }
    const cur = this.tabs[this.active];
    const list = this.tabs.slice();
    const it = list.splice(from, 1)[0];
    list.splice(to, 0, it);
    this.tabs = list;
    this.active = list.indexOf(cur);
    this.save();
  }

  /** 左右分屏：打开时右边是当前位置的副本；关闭时留下有焦点的窗格。 */
  toggleSplit(): void {
    const tab = this.tab;
    if (tab.panes.length === 1) {
      const p = new Pane();
      tab.panes = [tab.panes[0], p];
      tab.focus = 1;
      p.open(tab.panes[0].path, false);
    } else {
      tab.panes = [tab.pane];
      tab.focus = 0;
    }
    this.save();
  }

  focusPane(i: number): void {
    const tab = this.tab;
    if (i >= 0 && i < tab.panes.length && tab.focus !== i) {
      tab.focus = i;
      this.save();
    }
  }

  /** 点侧栏的存储：切到该存储上次打开的目录（按存储记住）；newTab 时在新标签打开。 */
  openStorage(top: string, newTab: boolean = false): void {
    const last = prefs.lastDirs[top];
    const path = last !== undefined && topOf(last) === top ? last : '/' + top;
    if (newTab) {
      this.newTab(path);
    } else {
      this.openInFocused(path);
    }
  }

  openInFocused(path: string): void {
    const p = this.pane;
    if (p.path === path && (p.entries.length > 0 || p.loading)) {
      return;
    }
    p.open(path);
  }

  /** 窗格换了目录：记住该存储的目录，保存标签页。 */
  pathChanged(p: Pane): void {
    if (this.offline) {
      return;
    }
    if (p.depth >= 1) {
      prefs.setLastDir(p.top, p.path);
    }
    this.save();
  }

  /** 保存标签页（合并 300ms 内的多次改动）。 */
  save(): void {
    if (this.offline) {
      return;
    }
    if (this.saveTimer >= 0) {
      clearTimeout(this.saveTimer);
    }
    this.saveTimer = setTimeout(() => {
      this.saveTimer = -1;
      const st = new SavedTabs();
      st.active = this.active;
      this.tabs.forEach((tb: TabState) => {
        const s = new SavedTab();
        s.paths = tb.panes.map((p: Pane) => p.path);
        s.focus = tb.focus;
        st.tabs.push(s);
      });
      prefs.setTabs(JSON.stringify(st));
    }, 300);
  }

  // ---------------- 缓存 ----------------

  cacheGet(path: string): CachedDir | undefined {
    return this.cache.get(path);
  }

  cachePut(path: string, entries: Entry[], next: string): void {
    entries.forEach((e: Entry) => {
      if (e.kind === 'storage' && (e.driver ?? '').length > 0) {
        this.storageDrivers.set(e.path, e.driver ?? '');
      }
    });
    this.cache.delete(path);
    this.cache.set(path, new CachedDir(entries, next));
    if (this.cache.size > CACHE_LIMIT) {
      const first = this.cache.keys().next();
      if (!first.done) {
        this.cache.delete(first.value);
      }
    }
  }

  /** 目录有变化：显示这个目录的窗格安静刷新（缓存内容先留着）。 */
  refreshDir(dir: string): void {
    this.allPanes().forEach((p: Pane) => {
      if (p.path === dir && !p.loading) {
        p.load(false);
      }
    });
  }

  noteStorageListing(top: string, n: number): void {
    const s = app.storages.find((x: StorageInfo) => x.name === top);
    if (s !== undefined && isAccountDriver(s.driver) && this.bucketCounts[top] !== n) {
      const m: Record<string, number> = {};
      Object.keys(this.bucketCounts).forEach((k: string) => {
        m[k] = this.bucketCounts[k];
      });
      m[top] = n;
      this.bucketCounts = m;
    }
  }

  noteQuota(top: string, qt: Quota): void {
    const m: Record<string, Quota> = {};
    Object.keys(this.quotas).forEach((k: string) => {
      m[k] = this.quotas[k];
    });
    m[top] = qt;
    this.quotas = m;
  }

  /** 侧栏卡片的副标题数据：账号型存储读桶数量，其他读容量（每个存储只读一次，按顺序读）。 */
  async loadSidebarInfo(storages: StorageInfo[]): Promise<void> {
    if (this.offline) {
      return;
    }
    for (let i = 0; i < storages.length; i++) {
      const s = storages[i];
      if ((s.status ?? 'ok') !== 'ok' || s.disabled === true || (s.remote_id ?? 0) > 0) {
        continue;
      }
      try {
        if (isAccountDriver(s.driver)) {
          if (this.bucketCounts[s.name] === undefined) {
            const r = await api.get<EntryPage>('/fs/list?' + q().add('path', '/' + s.name).add('limit', 500).toString());
            this.cachePut('/' + s.name, r.items ?? [], r.next_cursor ?? '');
            this.noteStorageListing(s.name, (r.items ?? []).length);
          }
        } else if (this.quotas[s.name] === undefined) {
          const qt = await api.get<Quota>('/quota?' + q().add('path', '/' + s.name).toString());
          this.noteQuota(s.name, qt);
        }
      } catch (e) {
        // 不支持容量查询、暂时读不到的存储不显示副标题
      }
    }
  }

  // ---------------- 复制、剪切、粘贴（§7；手机：应用内 + 系统剪贴板文本路径） ----------------

  /** 复制 / 剪切选中条目：应用内记下，同时把统一路径（每行一个）放到系统剪贴板，可在别处粘贴。 */
  copyEntries(items: Entry[], cut: boolean): void {
    if (items.length === 0) {
      return;
    }
    const paths = items.map((e: Entry) => e.path);
    this.clip = new Clip(cut ? 'move' : 'copy', paths);
    this.writePasteboard(paths.join('\n'));
    app.showToast(cut ? t('clip.cutN', items.length) : t('clip.copiedN', items.length));
  }

  /** 只复制路径（文本）。 */
  copyPaths(items: Entry[]): void {
    if (items.length === 0) {
      return;
    }
    app.copy(items.map((e: Entry) => e.path).join('\n'), t('clip.pathCopied'));
  }

  private writePasteboard(text: string): void {
    try {
      pasteboard.getSystemPasteboard().setDataSync(pasteboard.createData(pasteboard.MIMETYPE_TEXT_PLAIN, text));
    } catch (e) {
      // 系统剪贴板不可用时只留在应用内
    }
  }

  /** 读系统剪贴板里的统一路径。只能在系统「粘贴」控件（PasteButton）授权后调用。 */
  async readPasteboardPaths(): Promise<string[]> {
    return parsePathList(await this.readPasteboardText());
  }

  /** 读系统剪贴板的文字（统一路径或分享链接）。只能在系统「粘贴」控件（PasteButton）授权后调用。 */
  async readPasteboardText(): Promise<string> {
    try {
      const pb = pasteboard.getSystemPasteboard();
      const data = await pb.getData();
      const text = data.getPrimaryText();
      return text !== undefined && text !== null ? text : '';
    } catch (e) {
      return '';
    }
  }

  /**
   * 粘贴到窗格当前目录：应用内剪贴板优先，没有时读系统剪贴板里的统一路径（别的设备或应用复制的）。
   * 同名时询问「替换 / 保留两者 / 跳过」，可勾选「对其余项同样处理」。复制调 /fs/copy、剪切调 /fs/move，
   * 跨存储与大文件由内核转为传输任务。
   */
  async paste(p: Pane, systemPaths?: string[]): Promise<void> {
    if (p.atRoot || p.bucketList) {
      app.showToast(t('clip.cannotPasteHere'), true);
      return;
    }
    let mode = 'copy';
    let paths: string[] = [];
    let fromClip = false;
    if (systemPaths !== undefined) {
      paths = systemPaths;
      this.sysPastePane = 0;
    } else if (this.clip !== null && this.clip.paths.length > 0) {
      mode = this.clip.mode;
      paths = this.clip.paths;
      fromClip = true;
    } else {
      // 应用内没有复制过：在窗格里显示系统「粘贴」控件，用户点了才能读系统剪贴板
      this.sysPastePane = p.id;
      return;
    }
    if (paths.length === 0) {
      app.showToast(t('clip.nothing'));
      return;
    }
    await this.pasteList(p, paths, mode, fromClip);
  }

  /** 分屏时从一个窗格拖到另一个：复制（按住 Alt 移动），与粘贴同样处理同名。 */
  async dropInto(p: Pane, move: boolean): Promise<void> {
    const paths = this.dragPaths;
    this.dragPaths = [];
    if (paths.length === 0 || p.atRoot || p.bucketList || p.id === this.dragFrom) {
      return;
    }
    await this.pasteList(p, paths, move ? 'move' : 'copy', false);
  }

  private async pasteList(p: Pane, paths: string[], mode: string, fromClip: boolean): Promise<void> {
    const dir = p.path;
    const names: string[] = p.entries.map((e: Entry) => e.name);
    let policy = '';
    let started = 0;
    let tasks = 0;
    try {
      for (let i = 0; i < paths.length; i++) {
        const src = paths[i];
        if (src === dir || dir.startsWith(src + '/')) {
          app.showToast(t('clip.intoItself'), true);
          continue;
        }
        let name = baseName(src);
        let conflict = 'error';
        const sameDir = parentPath(src) === dir;
        if (sameDir && mode === 'move') {
          continue;
        }
        if (sameDir) {
          // 原地复制：自动「保留两者」
          name = uniqueName(name, names);
        } else if (names.includes(name)) {
          let action = policy;
          if (action.length === 0) {
            const c = await app.chooseConflict(name, paths.length - i > 1);
            if (c === null) {
              return;
            }
            action = c.action;
            if (c.all) {
              policy = c.action;
            }
          }
          if (action === 'skip') {
            continue;
          }
          if (action === 'replace') {
            conflict = 'overwrite';
          } else {
            name = uniqueName(name, names);
          }
        }
        const r = await api.post<OpResult>('/fs/' + mode, new TransferBody(src, joinPath(dir, name), conflict));
        names.push(name);
        started++;
        if (r !== null && r !== undefined && r.task !== undefined) {
          tasks++;
        }
      }
    } catch (e) {
      app.fail(e as Error);
    } finally {
      if (started > 0) {
        if (fromClip && mode === 'move') {
          this.clip = null;
        }
        app.showToast(tasks > 0 ? t('clip.startedTasks', started) : (mode === 'move' ? t('clip.movedN', started) :
          t('clip.copiedDoneN', started)));
        this.refreshDir(dir);
        if (mode === 'move') {
          paths.forEach((s: string) => this.refreshDir(parentPath(s)));
        }
      }
    }
  }

  /** 复制 / 移动到某个目录（「复制到」「移动到」、分屏之间）；返回转成传输任务的数量。 */
  async transfer(kind: string, items: Entry[], dir: string): Promise<number> {
    let tasks = 0;
    for (let i = 0; i < items.length; i++) {
      const it = items[i];
      const r = await api.post<OpResult>('/fs/' + kind, new TransferBody(it.path, joinPath(dir, baseName(it.path)), 'rename'));
      if (r !== null && r !== undefined && r.task !== undefined) {
        tasks++;
      }
    }
    this.refreshDir(dir);
    if (kind === 'move' && items.length > 0) {
      this.refreshDir(parentPath(items[0].path));
    }
    return tasks;
  }
}

class PathBody {
  path: string;

  constructor(path: string) {
    this.path = path;
  }
}

class RenameBody {
  path: string;
  new_name: string;

  constructor(path: string, name: string) {
    this.path = path;
    this.new_name = name;
  }
}

class TransferBody {
  src: string;
  dst: string;
  conflict: string;

  constructor(src: string, dst: string, conflict: string) {
    this.src = src;
    this.dst = dst;
    this.conflict = conflict;
  }
}

class DeleteBody {
  path: string;
  permanent: boolean;

  constructor(path: string, permanent: boolean) {
    this.path = path;
    this.permanent = permanent;
  }
}

export const browser: Browser = new Browser();

/** 视图状态（导出给自测与设置预览用）。 */
export function defaultViewState(): ViewState {
  return prefs.defaultViewState();
}
