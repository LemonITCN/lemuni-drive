import { preferences } from '@kit.ArkData';
import { common } from '@kit.AbilityKit';
import { CARD_DEFAULT, clampCardSize, newViewState, ViewState } from '../core/Browse';

/**
 * 本机界面偏好（不含任何凭据）：语言、外观（§5）、每个目录的视图、每个存储上次打开的目录、标签页、列表列、主密钥存放方式。
 */
export class Prefs {
  private store: preferences.Preferences | null = null;
  language: string = '';
  /** 外观：system / light / dark */
  appearance: string = 'system';
  /** 强调色：lemon / ocean / indigo / coral / graphite / system */
  accent: string = 'lemon';
  /** 密度：comfortable / compact */
  density: string = 'comfortable';
  /** 默认视图（没有记过的目录用它）：grid / list */
  defaultView: string = 'grid';
  defaultCardSize: number = CARD_DEFAULT;
  showHidden: boolean = false;
  showExt: boolean = true;
  /** 每个目录记住的视图（键：统一路径） */
  views: Record<string, ViewState> = {};
  /** 每个存储上次打开的目录（键：存储或远程服务器名） */
  lastDirs: Record<string, string> = {};
  /** 打开分享链接：每个存储上次转存到的目录（键：存储名，值：统一路径） */
  shareDirs: Record<string, string> = {};
  /** 上次转存到的目录（任意存储，同网盘没有可写存储时作为默认目标） */
  shareLastTarget: string = '';
  /** 标签页（JSON，见 core/Browse.ets SavedTabs） */
  tabs: string = '';
  /** 列表视图显示的可选列与列宽（JSON） */
  columns: string = '';
  /** 访问链接上次选的有效期（core/PublicLink.ets encodeExpiry 的格式） */
  linkExpiry: string = '';
  /** 主密钥放在哪：asset（系统关键资产存储）/ file（数据目录里的 master.key）/ ''（还没启动过） */
  masterKeyMode: string = '';

  load(ctx: common.Context): void {
    try {
      this.store = preferences.getPreferencesSync(ctx, { name: 'lemunidrive' });
      this.language = this.store.getSync('language', '') as string;
      this.appearance = this.store.getSync('appearance', 'system') as string;
      this.accent = this.store.getSync('accent', 'lemon') as string;
      this.density = this.store.getSync('density', 'comfortable') as string;
      // 旧版本只存过 view_mode（list / grid）：作为默认视图
      this.defaultView = this.store.getSync('default_view', this.store.getSync('view_mode', 'grid') as string) as string;
      this.defaultCardSize = clampCardSize(this.store.getSync('default_card_size', CARD_DEFAULT) as number);
      this.showHidden = this.store.getSync('show_hidden', false) as boolean;
      this.showExt = this.store.getSync('show_ext', true) as boolean;
      this.views = parseViews(this.store.getSync('dir_views', '{}') as string);
      this.lastDirs = parseStringMap(this.store.getSync('last_dirs', '{}') as string);
      this.shareDirs = parseStringMap(this.store.getSync('share_dirs', '{}') as string);
      this.shareLastTarget = this.store.getSync('share_last_target', '') as string;
      this.tabs = this.store.getSync('tabs', '') as string;
      this.columns = this.store.getSync('list_columns', '') as string;
      this.masterKeyMode = this.store.getSync('master_key_mode', '') as string;
      this.linkExpiry = this.store.getSync('link_expiry', '') as string;
    } catch (e) {
      this.store = null;
    }
  }

  private put(k: string, v: preferences.ValueType): void {
    if (this.store === null) {
      return;
    }
    try {
      this.store.putSync(k, v);
      this.store.flush();
    } catch (e) {
      // 偏好写不进去不影响使用
    }
  }

  setLanguage(v: string): void {
    this.language = v;
    this.put('language', v);
  }

  setAppearance(v: string): void {
    this.appearance = v;
    this.put('appearance', v);
  }

  setAccent(v: string): void {
    this.accent = v;
    this.put('accent', v);
  }

  setDensity(v: string): void {
    this.density = v;
    this.put('density', v);
  }

  setDefaultView(v: string): void {
    this.defaultView = v;
    this.put('default_view', v);
  }

  setDefaultCardSize(v: number): void {
    this.defaultCardSize = clampCardSize(v);
    this.put('default_card_size', this.defaultCardSize);
  }

  setShowHidden(v: boolean): void {
    this.showHidden = v;
    this.put('show_hidden', v);
  }

  setShowExt(v: boolean): void {
    this.showExt = v;
    this.put('show_ext', v);
  }

  defaultViewState(): ViewState {
    return newViewState(this.defaultView, 'name', false, this.defaultCardSize);
  }

  setViews(v: Record<string, ViewState>): void {
    this.views = v;
    this.put('dir_views', JSON.stringify(v));
  }

  setLastDir(top: string, path: string): void {
    if (this.lastDirs[top] === path) {
      return;
    }
    this.lastDirs[top] = path;
    this.put('last_dirs', JSON.stringify(this.lastDirs));
  }

  setShareDir(storage: string, path: string): void {
    if (storage.length === 0) {
      return;
    }
    this.shareDirs[storage] = path;
    this.shareLastTarget = path;
    this.put('share_dirs', JSON.stringify(this.shareDirs));
    this.put('share_last_target', path);
  }

  setTabs(json: string): void {
    if (this.tabs === json) {
      return;
    }
    this.tabs = json;
    this.put('tabs', json);
  }

  setColumns(json: string): void {
    this.columns = json;
    this.put('list_columns', json);
  }

  setLinkExpiry(v: string): void {
    this.linkExpiry = v;
    this.put('link_expiry', v);
  }

  setMasterKeyMode(v: string): void {
    this.masterKeyMode = v;
    this.put('master_key_mode', v);
  }
}

function parseViews(s: string): Record<string, ViewState> {
  const out: Record<string, ViewState> = {};
  try {
    const raw = JSON.parse(s) as Record<string, ViewState>;
    Object.keys(raw).forEach((k: string) => {
      const v = raw[k];
      if (v !== null && v !== undefined && typeof v.view === 'string') {
        out[k] = newViewState(v.view, typeof v.sortKey === 'string' ? v.sortKey : 'name', v.sortDesc === true,
          typeof v.cardSize === 'number' ? v.cardSize : CARD_DEFAULT);
      }
    });
  } catch (e) {
    // 坏数据当作没有
  }
  return out;
}

function parseStringMap(s: string): Record<string, string> {
  const out: Record<string, string> = {};
  try {
    const raw = JSON.parse(s) as Record<string, Object>;
    Object.keys(raw).forEach((k: string) => {
      if (typeof raw[k] === 'string') {
        out[k] = raw[k] as string;
      }
    });
  } catch (e) {
    // 坏数据当作没有
  }
  return out;
}

export const prefs: Prefs = new Prefs();
