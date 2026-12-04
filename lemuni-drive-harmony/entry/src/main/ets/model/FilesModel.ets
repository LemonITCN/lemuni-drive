import { api, errText, q } from '../core/Api';
import { baseName, joinPath, parentPath, timeValue } from '../core/Format';
import { t } from '../core/I18n';
import { Entry, EntryPage, OpResult, Quota } from '../core/Types';
import { app } from './AppModel';
import { prefs } from './Prefs';

/**
 * 文件页的状态（全局一份：切到别的页再回来时位置、列表都还在）。
 * 列表、搜索、选择、排序都在这里；界面在 views/files。
 */
@ObservedV2
export class FilesModel {
  @Trace path: string = '/';
  @Trace entries: Entry[] = [];
  @Trace loading: boolean = false;
  @Trace error: string = '';
  @Trace nextCursor: string = '';
  @Trace loadingMore: boolean = false;
  /** 多选模式与已选路径 */
  @Trace selecting: boolean = false;
  @Trace selected: string[] = [];
  /** 搜索：query 非空时显示结果 */
  @Trace searching: boolean = false;
  @Trace query: string = '';
  @Trace results: Entry[] = [];
  @Trace searchBusy: boolean = false;
  @Trace viewMode: string = 'list';
  @Trace sortKey: string = 'name';
  @Trace sortDesc: boolean = false;
  @Trace quota: Quota | null = null;
  /** 已处理的「打开目录」请求序号（AppModel.openPathSeq） */
  openSeq: number = 0;
  private seq: number = 0;
  private listening: boolean = false;

  init(): void {
    this.viewMode = prefs.viewMode;
    this.sortKey = prefs.sortKey;
    this.sortDesc = prefs.sortDesc;
    if (!this.listening) {
      this.listening = true;
      // 当前目录有变化（上传、别的客户端改动）时刷新
      app.onEvent((ev: string, data: Record<string, Object>) => {
        if (ev !== 'fs.changed') {
          return;
        }
        const p = data['path'];
        if (typeof p === 'string' && (p === this.path || parentPath(p as string) === this.path)) {
          this.reload(true);
        }
      });
    }
  }

  get atRoot(): boolean {
    return this.path === '/';
  }

  /** 当前是不是某个存储（或远程服务器上存储）的根：显示容量。 */
  get depth(): number {
    return this.path.split('/').filter((x: string) => x.length > 0).length;
  }

  sorted(list: Entry[]): Entry[] {
    const key = this.sortKey;
    const desc = this.sortDesc ? -1 : 1;
    return list.slice().sort((a: Entry, b: Entry) => {
      if (a.is_dir !== b.is_dir) {
        return a.is_dir ? -1 : 1;
      }
      let r = 0;
      if (key === 'size') {
        r = (a.size ?? 0) - (b.size ?? 0);
      } else if (key === 'time') {
        r = timeValue(a.mod_time) - timeValue(b.mod_time);
      }
      if (r === 0) {
        r = a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' });
      }
      return r * desc;
    });
  }

  async open(path: string): Promise<void> {
    this.path = path.length > 0 ? path : '/';
    this.selecting = false;
    this.selected = [];
    this.searching = false;
    this.query = '';
    this.results = [];
    await this.reload(false);
  }

  async reload(quiet: boolean, refresh: boolean = false): Promise<void> {
    const gen = ++this.seq;
    if (!quiet) {
      this.loading = true;
      this.entries = [];
    }
    this.error = '';
    try {
      const r = await api.get<EntryPage>('/fs/list?' + q().add('path', this.path).add('limit', 500)
        .add('refresh', refresh ? 1 : undefined).toString());
      if (gen !== this.seq) {
        return;
      }
      this.entries = this.sorted(r.items ?? []);
      this.nextCursor = r.next_cursor ?? '';
    } catch (e) {
      if (gen === this.seq) {
        this.error = errText(e as Error);
      }
    } finally {
      if (gen === this.seq) {
        this.loading = false;
      }
    }
    this.loadQuota(gen);
  }

  private async loadQuota(gen: number): Promise<void> {
    this.quota = null;
    if (this.depth !== 1) {
      return;
    }
    try {
      const qt = await api.get<Quota>('/quota?' + q().add('path', this.path).toString());
      if (gen === this.seq) {
        this.quota = qt;
      }
    } catch (e) {
      // 不支持容量查询的存储不显示
    }
  }

  async loadMore(): Promise<void> {
    if (this.nextCursor.length === 0 || this.loadingMore) {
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
      this.entries = this.sorted(this.entries.concat(r.items ?? []));
      this.nextCursor = r.next_cursor ?? '';
    } catch (e) {
      app.fail(e as Error);
    } finally {
      this.loadingMore = false;
    }
  }

  setSort(key: string): void {
    if (this.sortKey === key) {
      this.sortDesc = !this.sortDesc;
    } else {
      this.sortKey = key;
      this.sortDesc = key !== 'name';
    }
    prefs.setSort(this.sortKey, this.sortDesc);
    this.entries = this.sorted(this.entries);
  }

  toggleView(): void {
    this.viewMode = this.viewMode === 'list' ? 'grid' : 'list';
    prefs.setView(this.viewMode);
  }

  /** 返回上一级；已经在根目录时返回 false。 */
  up(): boolean {
    if (this.searching) {
      this.searching = false;
      this.query = '';
      this.results = [];
      return true;
    }
    if (this.selecting) {
      this.selecting = false;
      this.selected = [];
      return true;
    }
    if (this.atRoot) {
      return false;
    }
    this.open(parentPath(this.path));
    return true;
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
    this.selected = this.entries.map((e: Entry) => e.path);
  }

  selectedEntries(): Entry[] {
    return this.entries.filter((e: Entry) => this.selected.includes(e.path));
  }

  // ---------------- 搜索（/fs/find，名称通配） ----------------

  async search(text: string): Promise<void> {
    this.query = text;
    const s = text.trim();
    if (s.length === 0) {
      this.results = [];
      return;
    }
    const gen = ++this.seq;
    this.searchBusy = true;
    try {
      const pattern = s.includes('*') || s.includes('?') ? s : '*' + s + '*';
      const r = await api.get<EntryPage>('/fs/find?' + q().add('path', this.path).add('name', pattern).add('limit', 300).toString());
      if (gen === this.seq) {
        this.results = r.items ?? [];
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
    await this.reload(true);
  }

  async rename(e: Entry, name: string): Promise<void> {
    await api.post<Entry>('/fs/rename', new RenameBody(e.path, name));
    await this.reload(true);
  }

  /** 复制 / 移动到 dir；返回转成传输任务的数量。 */
  async transfer(kind: string, items: Entry[], dir: string): Promise<number> {
    let tasks = 0;
    for (let i = 0; i < items.length; i++) {
      const it = items[i];
      const r = await api.post<OpResult>('/fs/' + kind, new TransferBody(it.path, joinPath(dir, baseName(it.path)), 'rename'));
      if (r !== null && r.task !== undefined) {
        tasks++;
      }
    }
    await this.reload(true);
    return tasks;
  }

  async remove(items: Entry[]): Promise<void> {
    for (let i = 0; i < items.length; i++) {
      await api.post<Object>('/fs/delete', new DeleteBody(items[i].path, false));
    }
    this.selecting = false;
    this.selected = [];
    await this.reload(true);
  }

  describe(items: Entry[]): string {
    return items.length === 1 ? items[0].name : t('files.nItems', items.length);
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

export const files: FilesModel = new FilesModel();
