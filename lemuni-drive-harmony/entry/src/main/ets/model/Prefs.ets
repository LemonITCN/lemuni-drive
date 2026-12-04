import { preferences } from '@kit.ArkData';
import { common } from '@kit.AbilityKit';

/** 本机界面偏好（不含任何凭据）：语言、文件视图、排序、主密钥存放方式。 */
export class Prefs {
  private store: preferences.Preferences | null = null;
  language: string = '';
  viewMode: string = 'list';
  sortKey: string = 'name';
  sortDesc: boolean = false;
  /** 主密钥放在哪：asset（系统关键资产存储）/ file（数据目录里的 master.key）/ ''（还没启动过） */
  masterKeyMode: string = '';

  load(ctx: common.Context): void {
    try {
      this.store = preferences.getPreferencesSync(ctx, { name: 'lemunidrive' });
      this.language = this.store.getSync('language', '') as string;
      this.viewMode = this.store.getSync('view_mode', 'list') as string;
      this.sortKey = this.store.getSync('sort_key', 'name') as string;
      this.sortDesc = this.store.getSync('sort_desc', false) as boolean;
      this.masterKeyMode = this.store.getSync('master_key_mode', '') as string;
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

  setView(mode: string): void {
    this.viewMode = mode;
    this.put('view_mode', mode);
  }

  setSort(key: string, desc: boolean): void {
    this.sortKey = key;
    this.sortDesc = desc;
    this.put('sort_key', key);
    this.put('sort_desc', desc);
  }

  setMasterKeyMode(v: string): void {
    this.masterKeyMode = v;
    this.put('master_key_mode', v);
  }
}

export const prefs: Prefs = new Prefs();
