import { app, MenuItem, PageId } from '../../model/AppModel';
import { files } from '../../model/FilesModel';
import { pickFilesAndUpload, pickPhotosAndUpload, saveToDevice, shareFile } from '../../model/FileActions';
import { Crumb, crumbs, fileIcon, formatSize, formatTime, validFileName } from '../../core/Format';
import { t } from '../../core/I18n';
import { Entry, StorageInfo } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Badge2, EmptyState, IconBtn, PageHeader, SelectMark } from '../../components/Controls';
import { PreviewView } from './PreviewView';
import { DirPicker } from './DirPicker';
import { PropertiesSheet } from './PropertiesSheet';
import { ShareLinkSheet } from './ShareLinkSheet';
import { storageMenuItems } from '../storages/StorageRequests';

/**
 * 文件浏览：根目录列出全部存储与远程服务器（§7），其下按目录浏览。
 * 列表 / 图标两种视图、排序、搜索、长按多选；新建文件夹、上传（文件 / 照片）、下载到本机、分享、
 * 改名、复制 / 移动（跨存储自动转为传输任务）、删除进回收站、属性（哈希、直链）、分享链接、预览。
 */
@ComponentV2
export struct FilesView {
  @Local preview: Entry | null = null;
  /** copy / move */
  @Local pickMode: string = '';
  @Local pickItems: Entry[] = [];
  @Local props: Entry | null = null;
  @Local shareItems: Entry[] = [];
  @Local refreshing: boolean = false;

  aboutToAppear(): void {
    files.init();
    app.backHandlers.set(PageId.FILES, () => this.handleBack());
    // 别的页要求打开某个目录（存储页「打开」、传输「打开所在位置」等）：每个请求只处理一次
    if (app.openPathSeq !== files.openSeq && app.openPath.length > 0) {
      files.openSeq = app.openPathSeq;
      files.open(app.openPath);
    } else if (files.entries.length === 0 && !files.loading) {
      files.open(files.path);
    }
  }

  aboutToDisappear(): void {
    app.backHandlers.delete(PageId.FILES);
  }

  private handleBack(): boolean {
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
    return files.up();
  }

  // ---------------- 操作 ----------------

  private openEntry(e: Entry): void {
    if (files.selecting) {
      files.toggle(e.path);
      return;
    }
    if (e.is_dir) {
      files.open(e.path);
    } else {
      this.preview = e;
    }
  }

  private async newFolder(): Promise<void> {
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
      await files.mkdir(n);
    } catch (e) {
      app.fail(e as Error);
    }
  }

  private async rename(e: Entry): Promise<void> {
    const name = await app.prompt(t('files.rename'), e.name, '', t('common.save'));
    if (name === null || name.trim() === e.name) {
      return;
    }
    if (!validFileName(name.trim())) {
      app.showToast(t('files.badName'), true);
      return;
    }
    try {
      await files.rename(e, name.trim());
    } catch (err) {
      app.fail(err as Error);
    }
  }

  private async remove(items: Entry[]): Promise<void> {
    const ok = await app.confirm(t('files.deleteTitle'), t('files.deleteMsg', files.describe(items)), t('common.delete'), true);
    if (!ok) {
      return;
    }
    try {
      await files.remove(items);
      app.showToast(t('files.deleted'));
    } catch (e) {
      app.fail(e as Error);
    }
  }

  private startPick(mode: string, items: Entry[]): void {
    this.pickItems = items;
    this.pickMode = mode;
  }

  private async onPicked(dir: string): Promise<void> {
    const mode = this.pickMode;
    const items = this.pickItems;
    this.pickMode = '';
    try {
      const n = await files.transfer(mode, items, dir);
      files.selecting = false;
      files.selected = [];
      app.showToast(n > 0 ? t('files.becameTask', n) : (mode === 'copy' ? t('files.copied') : t('files.moved')));
    } catch (e) {
      app.fail(e as Error);
    }
  }

  private entryMenu(e: Entry): void {
    if (e.kind === 'storage' || e.kind === 'remote') {
      const items: MenuItem[] = [new MenuItem(t('files.open'), Icons.folder, () => files.open(e.path))];
      const st = e.kind === 'storage' ? app.storages.find((x: StorageInfo) => x.name === e.name) : undefined;
      if (st !== undefined) {
        storageMenuItems(st).forEach((it: MenuItem) => items.push(it));
      } else {
        items.push(new MenuItem(t('storages.manageInSettings'), Icons.settings,
          () => app.openSettings(e.kind === 'remote' ? PageId.REMOTES : PageId.STORAGES)));
      }
      app.showMenu(e.name, items);
      return;
    }
    const items: MenuItem[] = [];
    if (e.is_dir) {
      items.push(new MenuItem(t('files.open'), Icons.folder, () => files.open(e.path)));
    } else {
      items.push(new MenuItem(t('files.preview'), Icons.eye, () => {
        this.preview = e;
      }));
      items.push(new MenuItem(t('files.saveToDevice'), Icons.download, () => saveToDevice(e)));
      items.push(new MenuItem(t('files.shareToApp'), Icons.share, () => shareFile(e)));
    }
    items.push(new MenuItem(t('files.shareLink'), Icons.link, () => {
      this.shareItems = [e];
    }));
    items.push(new MenuItem(t('files.rename'), Icons.edit, () => this.rename(e)));
    items.push(new MenuItem(t('files.copyTo'), Icons.duplicate, () => this.startPick('copy', [e])));
    items.push(new MenuItem(t('files.moveTo'), Icons.move, () => this.startPick('move', [e])));
    items.push(new MenuItem(t('files.select'), Icons.checkbox, () => files.startSelect(e.path)));
    items.push(new MenuItem(t('files.properties'), Icons.info, () => {
      this.props = e;
    }));
    items.push(new MenuItem(t('common.delete'), Icons.trash, () => this.remove([e]), true));
    app.showMenu(e.name, items);
  }

  private addMenu(): void {
    app.showMenu('', [
      new MenuItem(t('files.newFolder'), Icons.folderPlus, () => this.newFolder()),
      new MenuItem(t('files.uploadFiles'), Icons.fileUpload, () => pickFilesAndUpload(files.path)),
      new MenuItem(t('files.uploadPhotos'), Icons.image, () => pickPhotosAndUpload(files.path)),
    ]);
  }

  private sortMenu(): void {
    const mark = (k: string): string => files.sortKey === k ? (files.sortDesc ? Icons.arrowDown : Icons.arrowUp) : '';
    app.showMenu(t('files.sortBy'), [
      new MenuItem(t('files.sortName'), mark('name'), () => files.setSort('name')),
      new MenuItem(t('files.sortTime'), mark('time'), () => files.setSort('time')),
      new MenuItem(t('files.sortSize'), mark('size'), () => files.setSort('size')),
    ]);
  }

  private title(): string {
    if (files.atRoot) {
      return t('nav.files');
    }
    const parts = files.path.split('/').filter((x: string) => x.length > 0);
    return parts[parts.length - 1];
  }

  private subtitle(): string {
    if (files.quota !== null && (files.quota.total ?? 0) > 0) {
      return t('files.quota', formatSize(files.quota.used), formatSize(files.quota.total));
    }
    return files.atRoot ? '' : files.path;
  }

  private entrySub(e: Entry): string {
    if (e.kind === 'storage' || e.kind === 'remote') {
      return e.kind === 'remote' ? t('files.remoteServer') : (app.driver(e.driver ?? '')?.name ?? e.driver ?? '');
    }
    if (e.is_dir) {
      return formatTime(e.mod_time);
    }
    return formatSize(e.size) + '  ·  ' + formatTime(e.mod_time);
  }

  private statusText(s: string | undefined): string {
    if (s === undefined || s.length === 0 || s === 'ok') {
      return '';
    }
    return t('status.' + s);
  }

  // ---------------- 界面 ----------------

  @Builder
  headerActions() {
    if (files.selecting) {
      IconBtn({ icon: Icons.listCheck, label: t('files.selectAll'), onTap: () => files.selectAll() })
      IconBtn({ icon: Icons.close, label: t('common.cancel'), onTap: () => {
        files.selecting = false;
        files.selected = [];
      } })
    } else {
      IconBtn({ icon: Icons.search, active: files.searching, label: t('common.search'), onTap: () => {
        files.searching = !files.searching;
        if (!files.searching) {
          files.query = '';
          files.results = [];
        }
      } })
      if (!files.atRoot) {
        IconBtn({ icon: files.viewMode === 'list' ? Icons.grid : Icons.list, label: t('files.view'), onTap: () => files.toggleView() })
        IconBtn({ icon: Icons.sort, label: t('files.sortBy'), onTap: () => this.sortMenu() })
        IconBtn({ icon: Icons.plus, label: t('files.add'), onTap: () => this.addMenu() })
      } else {
        IconBtn({ icon: Icons.refresh, label: t('common.refresh'), onTap: () => files.reload(false, true) })
      }
    }
  }

  @Builder
  breadcrumb() {
    Scroll() {
      Row({ space: 2 }) {
        ForEach(crumbs(files.path), (c: Crumb, i: number) => {
          if (i > 0) {
            Icon({ d: Icons.chevronRight, iconSize: 13, color: theme.c.text3, weight: 2 })
          }
          Text(i === 0 ? t('files.root') : c.name)
            .fontSize(Type.footnote)
            .fontColor(c.path === files.path ? theme.c.text : theme.c.accent)
            .padding({ left: 6, right: 6, top: 4, bottom: 4 })
            .borderRadius(6)
            .onClick(() => {
              if (c.path !== files.path) {
                files.open(c.path);
              }
            })
        }, (c: Crumb) => c.path)
      }
      .padding({ left: 12, right: 12 })
    }
    .scrollable(ScrollDirection.Horizontal)
    .scrollBar(BarState.Off)
    .width('100%')
    .height(32)
    .align(Alignment.Start)
  }

  @Builder
  searchBar() {
    Row({ space: 8 }) {
      Search({ value: files.query, placeholder: files.atRoot ? t('files.searchAll') : t('files.searchHere') })
        .layoutWeight(1)
        .height(40)
        .fontColor(theme.c.text)
        .placeholderColor(theme.c.text3)
        .backgroundColor(theme.c.surface)
        .defaultFocus(true)
        .onSubmit((v: string) => files.search(v))
      if (files.searchBusy) {
        LoadingProgress().width(22).height(22).color(theme.c.text3)
      }
    }
    .padding({ left: 12, right: 12, bottom: 8 })
    .width('100%')
  }

  @Builder
  rowItem(e: Entry) {
    Row({ space: 12 }) {
      if (files.selecting) {
        SelectMark({ on: files.isSelected(e.path), markSize: 20 })
      }
      Icon({ d: fileIcon(e), iconSize: 26, color: e.is_dir ? theme.c.folder : theme.c.text2, weight: 1.5 })
      Column({ space: 2 }) {
        Row({ space: 6 }) {
          Text(e.name)
            .fontSize(Type.body)
            .fontColor(theme.c.text)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
            .flexShrink(1)
          if (this.statusText(e.status).length > 0) {
            Badge2({ text: this.statusText(e.status), color: e.status === 'auth_expired' ? theme.c.warning : theme.c.danger })
          }
        }
        Text(files.searching ? e.path : this.entrySub(e))
          .fontSize(Type.caption)
          .fontColor(theme.c.text3)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
      if (!files.selecting) {
        IconBtn({ icon: '', fillIcon: Icons.moreVFill, color: theme.c.text3, label: t('common.more'), onTap: () => this.entryMenu(e) })
      }
    }
    .width('100%')
    .height(62)
    .padding({ left: 16, right: 4 })
    .backgroundColor(files.isSelected(e.path) ? theme.c.selected : theme.c.surface)
    .onClick(() => this.openEntry(e))
    .gesture(LongPressGesture().onAction(() => {
      if (!files.selecting && !files.atRoot && !files.searching) {
        files.startSelect(e.path);
      }
    }))
  }

  @Builder
  gridItem(e: Entry) {
    Column({ space: 6 }) {
      Stack({ alignContent: Alignment.TopEnd }) {
        Icon({ d: fileIcon(e), iconSize: 44, color: e.is_dir ? theme.c.folder : theme.c.text2, weight: 1.2 })
          .margin({ top: 8 })
        if (files.selecting) {
          SelectMark({ on: files.isSelected(e.path), markSize: 18 })
        }
      }
      .width(64)
      .height(60)
      Text(e.name)
        .fontSize(Type.footnote)
        .fontColor(theme.c.text)
        .maxLines(2)
        .textOverflow({ overflow: TextOverflow.Ellipsis })
        .textAlign(TextAlign.Center)
      Text(e.is_dir ? formatTime(e.mod_time) : formatSize(e.size))
        .fontSize(Type.caption)
        .fontColor(theme.c.text3)
        .maxLines(1)
    }
    .width('100%')
    .padding({ left: 6, right: 6, top: 6, bottom: 10 })
    .borderRadius(12)
    .backgroundColor(files.isSelected(e.path) ? theme.c.selected : theme.c.surface)
    .onClick(() => this.openEntry(e))
    .gesture(LongPressGesture().onAction(() => {
      if (files.selecting) {
        return;
      }
      this.entryMenu(e);
    }))
  }

  private gridColumns(): string {
    const w = app.wide ? app.windowWidth - 240 : app.windowWidth;
    const n = Math.max(3, Math.min(8, Math.floor(w / 116)));
    const cols: string[] = [];
    for (let i = 0; i < n; i++) {
      cols.push('1fr');
    }
    return cols.join(' ');
  }

  @Builder
  listBody() {
    if (files.searching && files.query.trim().length > 0) {
      if (files.results.length === 0 && !files.searchBusy) {
        EmptyState({ icon: Icons.search, title: t('files.noResults') })
      } else {
        List() {
          ForEach(files.results, (e: Entry) => {
            ListItem() {
              this.rowItem(e)
            }
          }, (e: Entry) => 'r:' + e.path)
        }
        .divider({ strokeWidth: 0.5, color: theme.c.border, startMargin: 54 })
        .width('100%')
        .layoutWeight(1)
      }
    } else if (files.loading) {
      Column() {
        LoadingProgress().width(32).height(32).color(theme.c.text3)
      }
      .width('100%')
      .layoutWeight(1)
      .justifyContent(FlexAlign.Center)
    } else if (files.error.length > 0) {
      EmptyState({
        icon: Icons.warning, title: t('files.loadFailed'), message: files.error, action: t('common.retry'), danger: true,
        onAction: () => files.reload(false)
      })
    } else if (files.entries.length === 0) {
      if (files.atRoot) {
        EmptyState({
          icon: Icons.drive, title: t('files.noStorages'), message: t('files.noStoragesHint'), action: t('storages.add'),
          onAction: () => app.requestStorage('add')
        })
      } else {
        EmptyState({
          icon: Icons.folder, title: t('files.empty'), action: t('files.uploadFiles'),
          onAction: () => pickFilesAndUpload(files.path)
        })
      }
    } else {
      Refresh({ refreshing: this.refreshing }) {
        if (files.viewMode === 'grid' && !files.atRoot) {
          Grid() {
            ForEach(files.entries, (e: Entry) => {
              GridItem() {
                this.gridItem(e)
              }
            }, (e: Entry) => 'g:' + e.path)
          }
          .columnsTemplate(this.gridColumns())
          .columnsGap(10)
          .rowsGap(10)
          .padding(12)
          .width('100%')
          .height('100%')
          .onReachEnd(() => files.loadMore())
        } else {
          List() {
            ForEach(files.entries, (e: Entry) => {
              ListItem() {
                this.rowItem(e)
              }
            }, (e: Entry) => e.path)
            if (files.nextCursor.length > 0) {
              ListItem() {
                Row() {
                  LoadingProgress().width(22).height(22).color(theme.c.text3)
                }
                .width('100%')
                .height(56)
                .justifyContent(FlexAlign.Center)
              }
            }
          }
          .divider({ strokeWidth: 0.5, color: theme.c.border, startMargin: files.selecting ? 86 : 54 })
          .width('100%')
          .height('100%')
          .onReachEnd(() => files.loadMore())
        }
      }
      .onRefreshing(async () => {
        this.refreshing = true;
        await files.reload(true, true);
        this.refreshing = false;
      })
      .layoutWeight(1)
    }
  }

  @Builder
  selectionBar() {
    Row() {
      Text(t('files.selectedN', files.selected.length))
        .fontSize(Type.footnote)
        .fontColor(theme.c.text2)
        .layoutWeight(1)
      IconBtn({ icon: Icons.duplicate, label: t('files.copyTo'), disabled: files.selected.length === 0,
        onTap: () => this.startPick('copy', files.selectedEntries()) })
      IconBtn({ icon: Icons.move, label: t('files.moveTo'), disabled: files.selected.length === 0,
        onTap: () => this.startPick('move', files.selectedEntries()) })
      IconBtn({ icon: Icons.link, label: t('files.shareLink'), disabled: files.selected.length === 0,
        onTap: () => {
          this.shareItems = files.selectedEntries();
        } })
      IconBtn({ icon: Icons.trash, color: theme.c.danger, label: t('common.delete'), disabled: files.selected.length === 0,
        onTap: () => this.remove(files.selectedEntries()) })
    }
    .width('100%')
    .height(52)
    .padding({ left: 16, right: 8 })
    .backgroundColor(theme.c.surface)
    .border({ width: { top: 0.5 }, color: theme.c.border })
  }

  build() {
    Stack() {
      Column() {
        PageHeader({
          title: files.selecting ? t('files.selectedN', files.selected.length) : this.title(),
          subtitle: files.selecting ? '' : this.subtitle(),
          showBack: !files.atRoot && !files.selecting,
          onBack: () => files.up(),
          actions: (): void => this.headerActions()
        })
        if (!files.atRoot && app.wide && !files.searching) {
          this.breadcrumb()
        }
        if (files.searching) {
          this.searchBar()
        }
        this.listBody()
        if (files.selecting) {
          this.selectionBar()
        }
      }
      .width('100%')
      .height('100%')

      if (this.preview !== null) {
        PreviewView({ entry: this.preview, onClose: () => {
          this.preview = null;
        } })
      }
      if (this.pickMode.length > 0) {
        DirPicker({
          title: this.pickMode === 'copy' ? t('files.copyTo') : t('files.moveTo'),
          start: files.path,
          onPick: (dir: string) => this.onPicked(dir),
          onClose: () => {
            this.pickMode = '';
          }
        })
      }
      if (this.props !== null) {
        PropertiesSheet({ entry: this.props, onClose: () => {
          this.props = null;
        } })
      }
      if (this.shareItems.length > 0) {
        ShareLinkSheet({ entries: this.shareItems, onClose: () => {
          this.shareItems = [];
        } })
      }
    }
    .width('100%')
    .height('100%')
  }
}
