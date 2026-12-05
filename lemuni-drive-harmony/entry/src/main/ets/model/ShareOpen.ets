import { api, ApiError, errText } from '../core/Api';
import { t } from '../core/I18n';
import { Task, StorageInfo } from '../core/Types';
import { topOf } from '../core/Browse';
import {
  extractSharePassword, firstSupported, InspectBody, mayContainLink, SaveBody, Selection, ShareInfoBody, ShareInspectResult,
  ShareLinkRef, ShareParseResult, ShareTree, TreeRow
} from '../core/ShareTree';
import { app, PageId } from './AppModel';
import { prefs } from './Prefs';
import { transfers } from './Transfers';

class ParseBody {
  text: string;

  constructor(text: string) {
    this.text = text;
  }
}

interface SaveResult {
  task?: Task;
}

/**
 * 「打开分享链接」对话框的状态（docs/spec.md §8.4「界面」）。
 * phase：input 等待输入 / loading 正在打开 / ready 显示目录树 / error 错误（都在对话框内显示）。
 * error：password 需要提取码 / password_wrong 提取码错误 / unavailable 已失效 / verify 需要人工验证 /
 * unsupported 不支持的网盘 / nostorage 没有可用的同网盘登录存储 / nolink 没认出链接 / other 其他。
 * 凭据（提取码）只在内存里，不写日志、不落盘。
 */
@ObservedV2
export class ShareOpenState {
  @Trace text: string = '';
  @Trace password: string = '';
  /** 提取码是从文本里自动识别的（文本改了跟着改；用户手动改过就不再覆盖） */
  autoPassword: boolean = true;
  @Trace phase: string = 'input';
  @Trace error: string = '';
  @Trace errorMessage: string = '';
  @Trace links: ShareLinkRef[] = [];
  @Trace index: number = -1;
  @Trace provider: string = '';
  @Trace providerName: string = '';
  @Trace link: string = '';
  @Trace info: ShareInfoBody | null = null;
  @Trace openedVia: string = '';
  @Trace canSaveTo: string[] = [];
  @Trace truncated: boolean = false;
  @Trace rows: TreeRow[] = [];
  @Trace sel: Selection = new Selection();
  /** 目标位置（统一路径 /<存储>/<目录>） */
  @Trace target: string = '';
  /** 跨网盘时的中转存储 */
  @Trace relay: string = '';
  @Trace conflict: string = 'rename';
  @Trace saving: boolean = false;
  @Trace saveError: string = '';
  /** 正在选目标目录 */
  @Trace picking: boolean = false;
  tree: ShareTree = new ShareTree('/');
  /** 打开后自动开始（自测里的固定数据不联网） */
  autoStart: boolean = true;
  private gen: number = 0;

  constructor(text: string) {
    this.setText(text);
  }

  setText(v: string): void {
    this.text = v;
    if (this.autoPassword) {
      this.password = extractSharePassword(v);
    }
  }

  setPassword(v: string): void {
    this.password = v;
    this.autoPassword = v.length === 0;
  }

  get busy(): boolean {
    return this.phase === 'loading';
  }

  /** 当前链接（parse 之后）。 */
  get current(): ShareLinkRef | null {
    return this.index >= 0 && this.index < this.links.length ? this.links[this.index] : null;
  }

  refresh(): void {
    this.rows = this.tree.rows();
    this.sel = this.tree.summary();
  }

  private fail(e: Object, sentPassword: boolean): void {
    if (e instanceof ApiError) {
      const c = e.code;
      this.errorMessage = e.message;
      if (c === 'share_password_required') {
        this.error = sentPassword ? 'password_wrong' : 'password';
      } else if (c === 'share_unavailable') {
        this.error = 'unavailable';
      } else if (c === 'verification_required') {
        this.error = 'verify';
      } else if (c === 'not_supported') {
        this.error = 'nostorage';
      } else {
        this.error = 'other';
        this.errorMessage = errText(e);
      }
    } else {
      this.error = 'other';
      this.errorMessage = errText(e);
    }
    this.phase = 'error';
  }

  /** 识别链接（不联网）并打开第一个可支持的。 */
  async open(): Promise<void> {
    const text = this.text.trim();
    if (text.length === 0) {
      return;
    }
    const gen = ++this.gen;
    this.phase = 'loading';
    this.error = '';
    this.errorMessage = '';
    this.saveError = '';
    try {
      const r = await api.post<ShareParseResult>('/shares/parse', new ParseBody(text));
      if (gen !== this.gen) {
        return;
      }
      this.links = r?.links ?? [];
      if (this.links.length === 0) {
        this.error = 'nolink';
        this.phase = 'error';
        return;
      }
      let i = this.index >= 0 && this.index < this.links.length && this.links[this.index].supported ? this.index :
        firstSupported(this.links);
      if (i < 0) {
        this.index = 0;
        this.provider = this.links[0].provider;
        this.providerName = this.links[0].provider_name ?? this.links[0].provider;
        this.link = this.links[0].url;
        this.error = 'unsupported';
        this.phase = 'error';
        return;
      }
      this.index = i;
      const ln = this.links[i];
      this.provider = ln.provider;
      this.providerName = ln.provider_name ?? ln.provider;
      this.link = ln.url;
      await this.loadRoot(gen);
    } catch (e) {
      if (gen === this.gen) {
        this.fail(e as Object, this.password.trim().length > 0);
      }
    }
  }

  /** 换成文本里的另一个链接。 */
  pick(i: number): void {
    this.index = i;
    this.open();
  }

  private async inspect(path: string, cursor: string): Promise<ShareInspectResult> {
    return await api.post<ShareInspectResult>('/shares/inspect',
      new InspectBody(this.text.trim(), this.password.trim(), this.index, path, cursor, this.openedVia));
  }

  private async loadRoot(gen: number): Promise<void> {
    const sub = this.current?.sub_path ?? '';
    this.openedVia = '';
    const r = await this.inspect(sub, '');
    if (gen !== this.gen) {
      return;
    }
    this.provider = r.provider ?? this.provider;
    this.providerName = r.provider_name ?? this.providerName;
    this.link = r.link ?? this.link;
    this.info = r.info ?? null;
    this.openedVia = r.opened_via ?? '';
    this.canSaveTo = r.can_save_to ?? [];
    this.truncated = r.truncated === true;
    const root = (r.path ?? '').length > 0 ? (r.path ?? '/') : (sub.length > 0 ? sub : '/');
    this.tree = new ShareTree(root);
    this.tree.totalFiles = this.info?.file_count ?? -1;
    this.tree.totalSize = this.info?.total_size ?? -1;
    this.tree.setPage(root, r.entries ?? [], r.next_cursor ?? '', false);
    this.defaultTarget();
    this.phase = 'ready';
    this.refresh();
  }

  /** 展开 / 收起目录（第一次展开时读取）。 */
  async toggleExpand(path: string): Promise<void> {
    const n = this.tree.node(path);
    if (n === undefined) {
      return;
    }
    n.expanded = !n.expanded;
    this.refresh();
    if (n.expanded && !n.loaded && !n.loading) {
      await this.loadDir(path, false);
    }
  }

  /** 读目录的第一页或续读下一页。 */
  async loadDir(path: string, more: boolean): Promise<void> {
    const n = this.tree.node(path);
    if (n === undefined || n.loading) {
      return;
    }
    const gen = this.gen;
    n.loading = true;
    n.error = '';
    this.refresh();
    try {
      const r = await this.inspect(path, more ? n.next : '');
      if (gen !== this.gen) {
        return;
      }
      this.tree.setPage(path, r.entries ?? [], r.next_cursor ?? '', more);
      if (r.truncated === true) {
        this.truncated = true;
      }
    } catch (e) {
      if (gen !== this.gen) {
        return;
      }
      n.loading = false;
      if (e instanceof ApiError && (e.code === 'share_password_required' || e.code === 'share_unavailable' ||
        e.code === 'verification_required')) {
        this.fail(e as Object, this.password.trim().length > 0);
        return;
      }
      n.error = errText(e as Error);
    }
    this.refresh();
  }

  toggle(path: string): void {
    if (!this.tree.toggle(path)) {
      app.showToast(t('shareOpen.loadAllFirst'));
      // 读完这一级，读完后用户再点一次就能单独取消
      const parent = path.substring(0, Math.max(1, path.lastIndexOf('/')));
      const n = this.tree.node(parent);
      if (n !== undefined && n.next.length > 0) {
        this.loadDir(parent, true);
      }
    }
    this.refresh();
  }

  toggleAll(): void {
    if (this.tree.allSelected) {
      this.tree.clear();
    } else {
      this.tree.selectAll();
    }
    this.refresh();
  }

  // ---------------- 目标位置 ----------------

  /** 默认目标：同网盘第一个可写存储的上次转存目录；没有时用上次转存到的任意存储目录。 */
  private defaultTarget(): void {
    if (this.target.length > 0) {
      return;
    }
    if (this.canSaveTo.length > 0) {
      const s = this.canSaveTo[0];
      this.target = prefs.shareDirs[s] ?? ('/' + s);
      this.relay = s;
      return;
    }
    this.target = prefs.shareLastTarget;
  }

  get targetStorage(): string {
    return this.target.length > 0 ? topOf(this.target) : '';
  }

  /** 目标与分享不是同一网盘（或目标存储不能直接转存）：先转存到中转存储再复制。 */
  get crossDrive(): boolean {
    const s = this.targetStorage;
    return s.length > 0 && !this.canSaveTo.includes(s);
  }

  targetDriver(): string {
    const s = this.targetStorage;
    const st = app.storages.find((x: StorageInfo) => x.name === s);
    return st !== undefined ? st.driver : '';
  }

  setTarget(dir: string): void {
    this.target = dir;
    if (this.crossDrive && !this.canSaveTo.includes(this.relay)) {
      this.relay = this.canSaveTo.length > 0 ? this.canSaveTo[0] : '';
    }
  }

  get canSave(): boolean {
    if (this.phase !== 'ready' || this.saving || this.target.length === 0 || this.targetStorage.length === 0) {
      return false;
    }
    if (this.tree.selected.length === 0) {
      return false;
    }
    if (this.canSaveTo.length === 0) {
      return false;
    }
    return !this.crossDrive || this.relay.length > 0;
  }

  /** 转存：建 share_save 任务，关闭对话框，进传输浮层（手机进传输页）。 */
  async save(): Promise<boolean> {
    if (!this.canSave) {
      return false;
    }
    this.saving = true;
    this.saveError = '';
    try {
      const body = new SaveBody(this.text.trim(), this.password.trim(), this.index, this.tree.allSelected && this.tree.root === '/',
        this.tree.allSelected ? [this.tree.root] : this.tree.selectedPaths(), this.target, this.conflict,
        this.crossDrive ? this.relay : '');
      const r = await api.post<SaveResult>('/shares/save', body);
      const tk = r?.task;
      if (tk !== undefined && tk !== null) {
        transfers.applyTask(tk);
      }
      prefs.setShareDir(this.targetStorage, this.target);
      return true;
    } catch (e) {
      this.saveError = errText(e as Error);
      return false;
    } finally {
      this.saving = false;
    }
  }
}

/** 当前打开的「打开分享链接」对话框（为 null 时没有打开）。 */
@ObservedV2
export class ShareHostState {
  @Trace cur: ShareOpenState | null = null;
}

export const shareHost: ShareHostState = new ShareHostState();

/** 打开「打开分享链接」对话框（text 可为空：手动粘贴）。已打开时换成新文本重新识别。 */
export function openShare(text: string = ''): void {
  const cur = shareHost.cur;
  if (cur !== null && text.length > 0) {
    cur.autoPassword = true;
    cur.setText(text);
    cur.index = -1;
    cur.target = '';
    cur.open();
    return;
  }
  if (cur !== null) {
    return;
  }
  shareHost.cur = new ShareOpenState(text);
  if (app.section !== PageId.FILES && !app.wide) {
    app.go(PageId.FILES);
  }
}

/** 文件窗格里粘贴的文本：是分享链接时弹出对话框（先调 /shares/parse，不联网）。返回是否已处理。 */
export async function openShareIfLink(text: string): Promise<boolean> {
  if (!mayContainLink(text)) {
    return false;
  }
  try {
    const r = await api.post<ShareParseResult>('/shares/parse', new ParseBody(text));
    if ((r?.links ?? []).length === 0) {
      return false;
    }
  } catch (e) {
    return false;
  }
  openShare(text);
  return true;
}

/** 转存开始后：关闭对话框；手机进传输页，宽屏留在原处由传输浮层显示进度。 */
export function finishShareSave(): void {
  shareHost.cur = null;
  if (app.wide) {
    app.showToast(t('shareOpen.started'));
  } else {
    app.go(PageId.TRANSFERS);
  }
}
