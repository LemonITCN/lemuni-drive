import { t } from './I18n';

/**
 * 删除确认（spec §8.3「删除确认」）：按 POST /fs/delete-info 的返回决定确认框里显示哪些按钮、说明与「i」。
 * 纯逻辑，不依赖界面，单元测试覆盖（scripts/test-logic.js）。
 */

/** 回收站方式：native 网盘自带 / emulated LemuniDrive 模拟（/.lemuni-trash）/ off 已关闭 / mixed 多个条目不同。 */
export class TrashMode {
  static readonly NATIVE: string = 'native';
  static readonly EMULATED: string = 'emulated';
  static readonly OFF: string = 'off';
  static readonly MIXED: string = 'mixed';
}

/** 确认框的结果：移到回收站 / 彻底删除。 */
export class DeleteAction {
  static readonly TRASH: string = 'trash';
  static readonly PURGE: string = 'purge';
}

export interface DeleteInfoItem {
  path?: string;
  mode?: string;
  days?: number;
  can_purge?: boolean;
}

export interface DeleteInfo {
  mode?: string;
  days?: number;
  can_purge?: boolean;
  items?: DeleteInfoItem[];
}

export class DeleteInfoBody {
  paths: string[];

  constructor(paths: string[]) {
    this.paths = paths;
  }
}

/** 「i」里最多列出几个存储名。 */
export const MAX_TIP_STORAGES: number = 3;

/** 确认框的显示方案。 */
export class DeletePlan {
  /** 显示「移到回收站」（主按钮） */
  showTrash: boolean = true;
  /** 显示「彻底删除」（警示色） */
  showPurge: boolean = true;
  /** 回收站已关闭（保留 0 天） */
  trashOff: boolean = false;
  /** 在「移到回收站」说明旁显示「i」（有 emulated 条目时） */
  showTip: boolean = false;
  /** 回收站保留天数；0 表示不知道（delete-info 失败）或已关闭 */
  days: number = 0;
  /** 模拟回收站的保留天数（「i」里用） */
  tipDays: number = 0;
  /** 汇总方式是 mixed 时，用模拟回收站的存储名（去重，最多 MAX_TIP_STORAGES 个） */
  tipStorages: string[] = [];
  /** 用模拟回收站的存储总数（超过 MAX_TIP_STORAGES 时说明里加「等」） */
  tipStorageCount: number = 0;
}

/** 统一路径的第一段是存储名（/百度网盘/a/b → 百度网盘）。 */
export function storageOfPath(p: string): string {
  const s = p.startsWith('/') ? p.substring(1) : p;
  const i = s.indexOf('/');
  return i < 0 ? s : s.substring(0, i);
}

/**
 * 按 delete-info 的返回算显示方案。info 为 null（接口失败）时照样给两个按钮，不显示「i」，不写保留天数。
 * - off：只有「彻底删除」（没有 purge 权限时连它也没有，界面说明无法删除）；
 * - can_purge 为 false：不显示「彻底删除」；
 * - 有 emulated 条目（emulated，或 mixed 里有）：显示「i」；native 不显示。
 */
export function deletePlan(info: DeleteInfo | null): DeletePlan {
  const plan = new DeletePlan();
  if (info === null) {
    return plan;
  }
  const items: DeleteInfoItem[] = info.items ?? [];
  plan.trashOff = info.mode === TrashMode.OFF;
  plan.showTrash = !plan.trashOff;
  plan.showPurge = info.can_purge === true;
  plan.days = plan.trashOff ? 0 : (info.days ?? 0);

  const names: string[] = [];
  let tipDays = 0;
  let emulated = info.mode === TrashMode.EMULATED;
  for (let i = 0; i < items.length; i++) {
    const it = items[i];
    if (it.mode !== TrashMode.EMULATED) {
      continue;
    }
    emulated = true;
    const d = it.days ?? 0;
    if (d > 0 && (tipDays === 0 || d < tipDays)) {
      tipDays = d;
    }
    const name = storageOfPath(it.path ?? '');
    if (name.length > 0 && names.indexOf(name) < 0) {
      names.push(name);
    }
  }
  plan.showTip = plan.showTrash && emulated;
  if (plan.showTip) {
    plan.tipDays = tipDays > 0 ? tipDays : plan.days;
    if (info.mode === TrashMode.MIXED) {
      plan.tipStorageCount = names.length;
      plan.tipStorages = names.slice(0, MAX_TIP_STORAGES);
    }
  }
  return plan;
}

/** 标题：删除“名字”？/ 删除 N 项？ */
export function deleteTitle(names: string[]): string {
  return names.length === 1 ? t('del.titleOne', names[0]) : t('del.titleMany', names.length);
}

/** 「移到回收站」的说明。 */
export function trashNote(plan: DeletePlan): string {
  return plan.days > 0 ? t('del.trashNoteDays', plan.days) : t('del.trashNote');
}

/** 「彻底删除」或回收站关闭时的说明。 */
export function purgeNote(plan: DeletePlan): string {
  if (plan.trashOff) {
    return plan.showPurge ? t('del.offNote') : t('del.offNoPurge');
  }
  return t('del.purgeNote');
}

/** 「i」里的说明；mixed 时先列出用模拟回收站的存储。 */
export function emulatedTip(plan: DeletePlan): string {
  const days = plan.tipDays > 0 ? plan.tipDays : 30;
  if (plan.tipStorages.length === 0) {
    return t('del.tipOne', days);
  }
  let list = plan.tipStorages.join(t('del.listSep'));
  if (plan.tipStorageCount > plan.tipStorages.length) {
    list = t('del.listMore', list);
  }
  return t('del.tipMixed', list, days);
}
