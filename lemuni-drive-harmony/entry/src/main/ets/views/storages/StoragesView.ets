import { app, MenuItem, PageId } from '../../model/AppModel';
import { api } from '../../core/Api';
import { pick, t } from '../../core/I18n';
import { StorageInfo } from '../../core/Types';
import { savedAccount } from '../../core/DriverForm';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Badge2, EmptyState, IconBtn, PageHeader } from '../../components/Controls';
import { StorageEditor } from './StorageEditor';
import { LoginSheet } from './LoginSheet';

class TestResult {
  ok?: boolean;
  message?: string;
}

/**
 * 存储管理（§6）：列表与状态（需要重新登录的醒目标记）、添加（驱动表单通用渲染 + 扫码 / 官方登录页等交互授权）、
 * 编辑、测试连接、重新登录、删除。存储卡片按断点排成 1 / 2 / 3 列。
 */
@ComponentV2
export struct StoragesView {
  @Local loading: boolean = false;
  @Local error: string = '';
  @Local editorOpen: boolean = false;
  @Local editing: StorageInfo | null = null;
  @Local relogin: StorageInfo | null = null;
  @Local testing: number = 0;

  aboutToAppear(): void {
    this.load();
    app.backHandlers.set(PageId.STORAGES, () => {
      if (this.relogin !== null) {
        this.relogin = null;
        return true;
      }
      if (this.editorOpen) {
        this.editorOpen = false;
        return true;
      }
      return false;
    });
  }

  aboutToDisappear(): void {
    app.backHandlers.delete(PageId.STORAGES);
  }

  private async load(): Promise<void> {
    this.loading = app.storages.length === 0;
    this.error = '';
    try {
      await app.loadDrivers();
      await app.refreshStorages();
    } catch (e) {
      this.error = (e as Error).message;
    } finally {
      this.loading = false;
    }
  }

  private driverName(id: string): string {
    const d = app.driver(id);
    return d !== undefined ? pick(d.name, d.name_en) : id;
  }

  /** 卡片副标题：驱动名，有账号名时附上账号（DriverInfo.account_field）。 */
  private subtitle(s: StorageInfo): string {
    const a = savedAccount(app.driver(s.driver), s.config);
    return a.length > 0 ? this.driverName(s.driver) + ' · ' + a : this.driverName(s.driver);
  }

  private statusColor(s: string | undefined): ResourceColor {
    if (s === 'ok') {
      return theme.c.success;
    }
    if (s === 'auth_expired') {
      return theme.c.warning;
    }
    if (s === 'disabled') {
      return theme.c.text3;
    }
    return theme.c.danger;
  }

  private async test(s: StorageInfo): Promise<void> {
    this.testing = s.id;
    try {
      const r = await api.post<TestResult>('/storages/' + s.id + '/test');
      app.showToast((r !== null && (r.message ?? '').length > 0) ? (r.message ?? '') : t('storages.testOk', s.name));
    } catch (e) {
      app.showToast(s.name + '：' + (e as Error).message, true);
    } finally {
      this.testing = 0;
      app.refreshStorages();
    }
  }

  private async remove(s: StorageInfo): Promise<void> {
    const ok = await app.confirm(t('storages.removeTitle'), t('storages.removeMsg', s.name), t('common.delete'), true);
    if (!ok) {
      return;
    }
    try {
      await api.del('/storages/' + s.id);
      await app.refreshStorages();
    } catch (e) {
      app.fail(e as Error);
    }
  }

  private menu(s: StorageInfo): void {
    const d = app.driver(s.driver);
    const manage = (s.my_perm ?? 'manage') === 'manage';
    const remote = (s.remote_id ?? 0) > 0;
    const items: MenuItem[] = [
      new MenuItem(t('files.open'), Icons.folder, () => app.openFiles('/' + s.name)),
      new MenuItem(t('storages.test'), Icons.activity, () => this.test(s)),
    ];
    if (d !== undefined && d.auth !== undefined && d.auth !== null) {
      items.push(new MenuItem(t('storages.relogin'), Icons.qrcode, () => {
        this.relogin = s;
      }, false, !manage));
    }
    items.push(new MenuItem(t('common.edit'), Icons.edit, () => {
      this.editing = s;
      this.editorOpen = true;
    }, false, !manage || remote));
    items.push(new MenuItem(t('common.delete'), Icons.trash, () => this.remove(s), true, !manage || remote));
    app.showMenu(s.name, items);
  }

  private columns(): number {
    const bp = app.bp;
    return bp === 'lg' ? 3 : (bp === 'md' ? 2 : 1);
  }

  @Builder
  card(s: StorageInfo) {
    Column({ space: 10 }) {
      Row({ space: 12 }) {
        Stack() {
          Icon({ d: (s.remote_id ?? 0) > 0 ? Icons.server : Icons.drive, iconSize: 22, color: theme.c.accent })
        }
        .width(42)
        .height(42)
        .borderRadius(10)
        .backgroundColor(theme.c.accentSoft)
        Column({ space: 2 }) {
          Text(s.name).fontSize(Type.body).fontWeight(FontWeight.Medium).fontColor(theme.c.text).maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
          Text(this.subtitle(s)).fontSize(Type.caption).fontColor(theme.c.text3).maxLines(1)
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
        if (this.testing === s.id) {
          LoadingProgress().width(20).height(20).color(theme.c.text3)
        }
        IconBtn({ icon: '', fillIcon: Icons.moreVFill, color: theme.c.text3, label: t('common.more'), onTap: () => this.menu(s) })
      }
      .width('100%')
      Row({ space: 6 }) {
        Badge2({ text: t('status.' + (s.status ?? 'ok')), color: this.statusColor(s.status) })
        if (s.read_only) {
          Badge2({ text: t('storages.readOnly'), color: theme.c.text3 })
        }
        if (s.hidden_from_ai) {
          Badge2({ text: t('storages.hiddenAI'), color: theme.c.text3 })
        }
      }
      if ((s.status_message ?? '').length > 0 && s.status !== 'ok') {
        Text(s.status_message).fontSize(Type.caption).fontColor(this.statusColor(s.status)).maxLines(3)
      }
      if (s.status === 'auth_expired') {
        Text(t('storages.reloginHint'))
          .fontSize(Type.footnote)
          .fontWeight(FontWeight.Medium)
          .fontColor(theme.c.accent)
          .onClick(() => {
            this.relogin = s;
          })
      }
    }
    .alignItems(HorizontalAlign.Start)
    .width('100%')
    .padding({ left: 14, right: 4, top: 12, bottom: 12 })
    .borderRadius(12)
    .backgroundColor(theme.c.surface)
    .border({ width: s.status === 'auth_expired' ? 1 : 0, color: theme.c.warning })
    .onClick(() => app.openFiles('/' + s.name))
  }

  @Builder
  actions() {
    IconBtn({ icon: Icons.refresh, label: t('common.refresh'), onTap: () => this.load() })
    IconBtn({ icon: Icons.plus, label: t('storages.add'), onTap: () => {
      this.editing = null;
      this.editorOpen = true;
    } })
  }

  build() {
    Stack() {
      Column() {
        PageHeader({
          title: t('nav.storages'),
          subtitle: app.managing !== null ? app.managing.name : '',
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
          EmptyState({ icon: Icons.warning, title: t('storages.loadFailed'), message: this.error, danger: true,
            action: t('common.retry'), onAction: () => this.load() })
        } else if (app.storages.length === 0) {
          EmptyState({ icon: Icons.drive, title: t('storages.empty'), message: t('storages.emptyHint'), action: t('storages.add'),
            onAction: () => {
              this.editing = null;
              this.editorOpen = true;
            } })
        } else {
          Scroll() {
            GridRow({ columns: this.columns(), gutter: { x: 12, y: 12 } }) {
              ForEach(app.storages, (s: StorageInfo) => {
                GridCol({ span: 1 }) {
                  this.card(s)
                }
              }, (s: StorageInfo) => s.id + ':' + (s.status ?? '') + ':' + s.name)
            }
            .padding({ left: 12, right: 12, bottom: 20 })
          }
          .layoutWeight(1)
          .align(Alignment.Top)
          .scrollBar(BarState.Off)
        }
      }
      .width('100%')
      .height('100%')

      if (this.editorOpen) {
        StorageEditor({
          editing: this.editing,
          onClose: () => {
            this.editorOpen = false;
          },
          onSaved: () => {
            this.editorOpen = false;
            app.refreshStorages();
          }
        })
      }
      if (this.relogin !== null) {
        LoginSheet({
          storageId: this.relogin.id,
          title: t('storages.reloginTitle', this.relogin.name),
          onClose: () => {
            this.relogin = null;
          },
          onDone: () => {
            app.showToast(t('storages.loginOk'));
            this.relogin = null;
            app.refreshStorages();
          }
        })
      }
    }
    .width('100%')
    .height('100%')
  }
}
