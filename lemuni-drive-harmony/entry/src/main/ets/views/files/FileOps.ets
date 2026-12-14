import { app, MenuItem, PageId } from '../../model/AppModel';
import { browser, Pane } from '../../model/Browser';
import { pickFilesAndUpload, pickPhotosAndUpload, saveToDevice, shareFiles } from '../../model/FileActions';
import { DeleteAction, DeleteInfo, deletePlan, deleteTitle } from '../../core/DeleteChoice';
import { previewKind, validFileName } from '../../core/Format';
import { t } from '../../core/I18n';
import { Entry, StorageInfo } from '../../core/Types';
import { Icons } from '../../theme/Icons';
import { storageMenuItems } from '../storages/StorageRequests';
import { linkMenuFor, PublicLinkState } from '../../model/PublicLinks';

/** 文件页上层面板的状态（预览、在线播放、复制到 / 移动到、属性、分享链接）；播放窗口在应用根（Index）弹出，其余由 FilesView 弹出。 */
@ObservedV2
export class FilesUi {
  @Trace preview: Entry | null = null;
  /** 在线播放中的音视频文件 */
  @Trace play: Entry | null = null;
  /** 播放窗口自己的返回处理（全屏时先退出全屏） */
  playerBack: (() => boolean) | null = null;
  /** copy / move */
  @Trace pickMode: string = '';
  @Trace pickItems: Entry[] = [];
  @Trace pickStart: string = '/';
  @Trace props: Entry | null = null;
  @Trace shareItems: Entry[] = [];
  /** 「生成访问链接」/「导出访问链接」对话框 */
  @Trace publicLink: PublicLinkState | null = null;

  /** 返回键：先关面板。 */
  back(): boolean {
    if (this.play !== null) {
      if (this.playerBack !== null && this.playerBack()) {
        return true;
      }
      this.play = null;
      return true;
    }
    if (this.preview !== null) {
      this.preview = null;
      return true;
    }
    if (this.pickMode.length > 0) {
      this.pickMode = '';
      return true;
    }
    if (this.props !== null) {
      this.props = null;
      return true;
    }
    if (this.shareItems.length > 0) {
      this.shareItems = [];
      return true;
    }
    if (this.publicLink !== null) {
      this.publicLink = null;
      return true;
    }
    return false;
  }
}

export const filesUi: FilesUi = new FilesUi();

/** 音频、视频文件（点开时在线播放，不先下载）。 */
export function isMedia(e: Entry): boolean {
  const k = previewKind(e);
  return k === 'video' || k === 'audio';
}

/** 打开文件：音视频在线播放，其他类型预览。 */
export function openFile(e: Entry): void {
  if (isMedia(e)) {
    filesUi.play = e;
  } else {
    filesUi.preview = e;
  }
}

/** 点开条目：目录进入，文件预览；多选时切换选中。 */
export function openEntry(p: Pane, e: Entry): void {
  if (p.selecting) {
    p.toggle(e.path);
    return;
  }
  if (e.kind === 'storage' || e.kind === 'remote') {
    browser.openStorage(e.name);
    return;
  }
  if (e.is_dir) {
    p.open(e.path);
  } else {
    openFile(e);
  }
}

export async function newFolder(p: Pane): Promise<void> {
  const name = await app.prompt(t('files.newFolder'), '', t('files.folderName'), t('common.create'));
  if (name === null) {
    return;
  }
  const n = name.trim();
  if (!validFileName(n)) {
    app.showToast(t('files.badName'), true);
    return;
  }
  try {
    await p.mkdir(n);
  } catch (e) {
    app.fail(e as Error);
  }
}

export async function renameEntry(p: Pane, e: Entry): Promise<void> {
  const name = await app.prompt(t('files.rename'), e.name, '', t('common.save'));
  if (name === null || name.trim() === e.name) {
    return;
  }
  if (!validFileName(name.trim())) {
    app.showToast(t('files.badName'), true);
    return;
  }
  try {
    await p.rename(e, name.trim());
  } catch (err) {
    app.fail(err as Error);
  }
}

export async function removeEntries(p: Pane, items: Entry[]): Promise<void> {
  if (items.length === 0) {
    return;
  }
  // 先问内核每个条目进哪种回收站（失败时照样给两个按钮，不显示「i」）
  let info: DeleteInfo | null = null;
  try {
    info = await p.deleteInfo(items);
  } catch (e) {
    info = null;
  }
  const action = await app.chooseDelete(deleteTitle(items.map((x: Entry) => x.name)), deletePlan(info));
  if (action === null) {
    return;
  }
  const permanent = action === DeleteAction.PURGE;
  try {
    await p.remove(items, permanent);
    app.showToast(permanent ? t('files.purged') : t('files.deleted'));
  } catch (e) {
    app.fail(e as Error);
  }
}

export function startPick(p: Pane, mode: string, items: Entry[]): void {
  if (items.length === 0) {
    return;
  }
  filesUi.pickItems = items;
  filesUi.pickStart = p.path;
  filesUi.pickMode = mode;
}

export async function finishPick(dir: string): Promise<void> {
  const mode = filesUi.pickMode;
  const items = filesUi.pickItems;
  filesUi.pickMode = '';
  try {
    const n = await browser.transfer(mode, items, dir);
    browser.allPanes().forEach((x: Pane) => x.clearSelection());
    app.showToast(n > 0 ? t('files.becameTask', n) : (mode === 'copy' ? t('files.copied') : t('files.moved')));
  } catch (e) {
    app.fail(e as Error);
  }
}

/** 存储 / 远程服务器的菜单（侧栏、存储卡片）。 */
export function storageMenu(name: string, kind: string): void {
  const items: MenuItem[] = [new MenuItem(t('files.open'), Icons.folder, () => browser.openStorage(name))];
  if (app.wide) {
    items.push(new MenuItem(t('tabs.openInNew'), Icons.tabs, () => browser.openStorage(name, true)));
  }
  items.push(new MenuItem(t('files.openRoot'), Icons.home, () => browser.openInFocused('/' + name)));
  const st = kind === 'storage' ? app.storages.find((x: StorageInfo) => x.name === name) : undefined;
  if (st !== undefined) {
    storageMenuItems(st).forEach((it: MenuItem) => items.push(it));
  } else {
    items.push(new MenuItem(t('storages.manageInSettings'), Icons.settings,
      () => app.openSettings(kind === 'remote' ? PageId.REMOTES : PageId.STORAGES)));
  }
  app.showMenu(name, items);
}

/**
 * 条目的操作菜单（「更多」按钮、长按、右键）。链接入口按驱动声明的能力（spec §8.5）：
 * public_link → 文件「生成访问链接…」、目录「导出访问链接…」（只对单个条目）；share → 「分享…」。
 */
export async function entryMenu(p: Pane, e: Entry): Promise<void> {
  if (e.kind === 'storage' || e.kind === 'remote') {
    storageMenu(e.name, e.kind);
    return;
  }
  // 右键已选中的条目之一：对整个选择操作
  const group = p.selecting && p.isSelected(e.path) && p.selected.length > 1 ? p.selectedEntries() : [e];
  const links = await linkMenuFor(e.path, group.length === 1);
  const items: MenuItem[] = [];
  if (group.length === 1) {
    if (e.is_dir) {
      items.push(new MenuItem(t('files.open'), Icons.folder, () => p.open(e.path)));
      if (app.wide) {
        items.push(new MenuItem(t('tabs.openInNew'), Icons.tabs, () => browser.newTab(e.path)));
      }
    } else {
      if (isMedia(e)) {
        items.push(new MenuItem(t('files.playOnline'), Icons.play, () => {
          filesUi.play = e;
        }));
      } else {
        items.push(new MenuItem(t('files.preview'), Icons.eye, () => {
          filesUi.preview = e;
        }));
      }
      items.push(new MenuItem(t('files.saveToDevice'), Icons.download, () => saveToDevice(e)));
    }
  }
  items.push(new MenuItem(t('clip.copy'), Icons.copy, () => browser.copyEntries(group, false)));
  items.push(new MenuItem(t('clip.cut'), Icons.move, () => browser.copyEntries(group, true)));
  if (e.is_dir && browser.clip !== null) {
    items.push(new MenuItem(t('clip.pasteInto'), Icons.paste, () => {
      p.open(e.path);
      browser.paste(p);
    }));
  }
  items.push(new MenuItem(t('clip.copyPath'), Icons.link, () => browser.copyPaths(group)));
  if (group.some((x: Entry) => !x.is_dir)) {
    items.push(new MenuItem(t('files.shareToApp'), Icons.share, () => shareFiles(group)));
  }
  if (links.publicLink) {
    items.push(new MenuItem(e.is_dir ? t('plink.exportMenu') : t('plink.menu'), Icons.link, () => {
      filesUi.publicLink = new PublicLinkState(e, e.is_dir);
    }));
  }
  if (links.share) {
    items.push(new MenuItem(t('files.shareLink'), Icons.globe, () => {
      filesUi.shareItems = group;
    }));
  }
  if (group.length === 1) {
    items.push(new MenuItem(t('files.rename'), Icons.edit, () => renameEntry(p, e)));
  }
  items.push(new MenuItem(t('files.copyTo'), Icons.duplicate, () => startPick(p, 'copy', group)));
  items.push(new MenuItem(t('files.moveTo'), Icons.move, () => startPick(p, 'move', group)));
  if (!p.selecting) {
    items.push(new MenuItem(t('files.select'), Icons.checkbox, () => p.startSelect(e.path)));
  }
  if (group.length === 1) {
    items.push(new MenuItem(t('files.properties'), Icons.info, () => {
      filesUi.props = e;
    }));
  }
  items.push(new MenuItem(t('common.delete'), Icons.trash, () => removeEntries(p, group), true));
  app.showMenu(group.length === 1 ? e.name : t('files.nItems', group.length), items);
}

export function addMenu(p: Pane): void {
  const items: MenuItem[] = [
    new MenuItem(t('files.newFolder'), Icons.folderPlus, () => newFolder(p)),
    new MenuItem(t('files.uploadFiles'), Icons.fileUpload, () => pickFilesAndUpload(p.path)),
    new MenuItem(t('files.uploadPhotos'), Icons.image, () => pickPhotosAndUpload(p.path)),
  ];
  items.push(new MenuItem(t('clip.paste'), Icons.paste, () => browser.paste(p)));
  app.showMenu('', items);
}

export function sortMenu(p: Pane): void {
  const mark = (k: string): string => p.sortKey === k ? (p.sortDesc ? Icons.arrowDown : Icons.arrowUp) : '';
  const items: MenuItem[] = [
    new MenuItem(t('files.sortName'), mark('name'), () => p.setSort('name')),
    new MenuItem(t('files.sortTime'), mark('time'), () => p.setSort('time')),
    new MenuItem(t('files.sortSize'), mark('size'), () => p.setSort('size')),
    new MenuItem(t('files.sortKind'), mark('kind'), () => p.setSort('kind')),
  ];
  if (p.bucketList) {
    items.push(new MenuItem(t('col.region'), mark('region'), () => p.setSort('region')));
  }
  app.showMenu(t('files.sortBy'), items);
}

/** 远程服务器与本机存储（存储卡片、侧栏用）。 */
export function localStorages(): StorageInfo[] {
  return app.storages.filter((s: StorageInfo) => (s.remote_id ?? 0) === 0);
}
