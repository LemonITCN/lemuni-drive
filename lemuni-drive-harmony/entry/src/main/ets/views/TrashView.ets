import { app, MenuItem, PageId } from '../model/AppModel';
import { api, errText, q } from '../core/Api';
import { baseName, formatFullTime, formatSize, formatTime, parentPath } from '../core/Format';
import { t } from '../core/I18n';
import { StorageInfo, TrashItem, TrashPage } from '../core/Types';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from '../components/Icon';
import { EmptyState, IconBtn, PageHeader } from '../components/Controls';

class RestoreBody {
  conflict: string = 'rename';
}

/** 回收站（§8.3）：按存储筛选，还原（重名时自动改名）、永久删除、到期时间。 */
@ComponentV2
export struct TrashView {
  @Local items: TrashItem[] = [];
  @Local storage: string = '';
  @Local loading: boolean = false;
  @Local error: string = '';
  @Local next: string = '';
  @Local refreshing: boolean = false;

  aboutToAppear(): void {
    this.load();
  }

  private async load(more: boolean = false): Promise<void> {
    if (!more) {
      this.loading = this.items.length === 0;
    }
    this.error = '';
    try {
      const r = await api.get<TrashPage>('/trash?' + q().add('storage', this.storage).add('limit', 200)
        .add('cursor', more ? this.next : undefined).toString());
      const list = r.items ?? [];
      this.items = more ? this.items.concat(list) : list;
      this.next = r.next_cursor ?? '';
    } catch (e) {
      this.error = errText(e as Error);
    } finally {
      this.loading = false;
    }
  }

  private async restore(it: TrashItem): Promise<void> {
    try {
      await api.post<Object>('/trash/' + encodeURIComponent(it.id) + '/restore', new RestoreBody());
      app.showToast(t('trash.restored', baseName(it.path)));
      this.items = this.items.filter((x: TrashItem) => x.id !== it.id);
    } catch (e) {
      app.fail(e as Error);
    }
  }

  private async purge(it: TrashItem): Promise<void> {
    const ok = await app.confirm(t('trash.purgeTitle'), t('trash.purgeMsg', baseName(it.path)), t('trash.purge'), true);
    if (!ok) {
      return;
    }
    try {
      await api.del('/trash/' + encodeURIComponent(it.id));
      this.items = this.items.filter((x: TrashItem) => x.id !== it.id);
    } catch (e) {
      app.fail(e as Error);
    }
  }

  private menu(it: TrashItem): void {
    app.showMenu(baseName(it.path), [
      new MenuItem(t('trash.restore'), Icons.restore, () => this.restore(it)),
      new MenuItem(t('trash.openOriginal'), Icons.folder, () => app.openFiles(parentPath(it.path))),
      new MenuItem(t('trash.purge'), Icons.trash, () => this.purge(it), true),
    ]);
  }

  private filterMenu(): void {
    const items: MenuItem[] = [new MenuItem(t('trash.allStorages'), this.storage === '' ? Icons.check : '', () => {
      this.storage = '';
      this.load();
    })];
    app.storages.forEach((s: StorageInfo) => {
      items.push(new MenuItem(s.name, this.storage === s.name ? Icons.check : '', () => {
        this.storage = s.name;
        this.load();
      }));
    });
    app.showMenu(t('trash.filter'), items);
  }

  @Builder
  actions() {
    IconBtn({ icon: Icons.filter, active: this.storage.length > 0, label: t('trash.filter'), onTap: () => this.filterMenu() })
    IconBtn({ icon: Icons.refresh, label: t('common.refresh'), onTap: () => this.load() })
  }

  @Builder
  row(it: TrashItem) {
    Row({ space: 12 }) {
      Icon({ d: it.is_dir ? Icons.folder : Icons.file, iconSize: 24, color: it.is_dir ? theme.c.folder : theme.c.text2, weight: 1.5 })
      Column({ space: 2 }) {
        Text(baseName(it.path)).fontSize(Type.body).fontColor(theme.c.text).maxLines(1).textOverflow({ overflow: TextOverflow.Ellipsis })
        Text(parentPath(it.path)).fontSize(Type.caption).fontColor(theme.c.text3).maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
        Text((it.is_dir ? '' : formatSize(it.size) + '  ·  ') + t('trash.deletedAt', formatTime(it.deleted_at)) +
          ((it.expires_at ?? '').length > 0 ? '  ·  ' + t('trash.expires', formatFullTime(it.expires_at).substring(0, 10)) : ''))
          .fontSize(Type.caption)
          .fontColor(theme.c.text3)
          .maxLines(1)
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
      IconBtn({ icon: Icons.restore, label: t('trash.restore'), onTap: () => this.restore(it) })
      IconBtn({ icon: '', fillIcon: Icons.moreVFill, color: theme.c.text3, label: t('common.more'), onTap: () => this.menu(it) })
    }
    .width('100%')
    .padding({ left: 16, right: 4, top: 10, bottom: 10 })
    .backgroundColor(theme.c.surface)
  }

  build() {
    Column() {
      PageHeader({
        title: t('nav.trash'),
        subtitle: this.storage.length > 0 ? this.storage : t('trash.subtitle'),
        showBack: !app.wide && app.fromMore,
        onBack: () => app.go(PageId.SETTINGS_HOME),
        actions: (): void => this.actions()
      })
      if (this.loading) {
        Column() {
          LoadingProgress().width(32).height(32).color(theme.c.text3)
        }
        .layoutWeight(1)
        .justifyContent(FlexAlign.Center)
      } else if (this.error.length > 0) {
        EmptyState({ icon: Icons.warning, title: t('trash.loadFailed'), message: this.error, danger: true, action: t('common.retry'),
          onAction: () => this.load() })
      } else if (this.items.length === 0) {
        EmptyState({ icon: Icons.trash, title: t('trash.empty'), message: t('trash.emptyHint') })
      } else {
        Refresh({ refreshing: this.refreshing }) {
          List() {
            ForEach(this.items, (it: TrashItem) => {
              ListItem() {
                this.row(it)
              }
            }, (it: TrashItem) => it.id)
          }
          .divider({ strokeWidth: 0.5, color: theme.c.border, startMargin: 52 })
          .width('100%')
          .height('100%')
          .onReachEnd(() => {
            if (this.next.length > 0) {
              this.load(true);
            }
          })
        }
        .onRefreshing(async () => {
          this.refreshing = true;
          await this.load();
          this.refreshing = false;
        })
        .layoutWeight(1)
      }
    }
    .width('100%')
    .height('100%')
  }
}
