import { app, MenuItem, PageId } from '../../model/AppModel';
import { t } from '../../core/I18n';
import { StorageInfo } from '../../core/Types';
import { Icons } from '../../theme/Icons';
import { StorageEditor } from './StorageEditor';
import { LoginSheet } from './LoginSheet';

/** 主界面里某个存储的快捷操作（侧栏长按、文件根目录的「更多」）：重新登录、编辑、在设置中管理。 */
export function storageMenuItems(s: StorageInfo): MenuItem[] {
  const d = app.driver(s.driver);
  const manage = (s.my_perm ?? 'manage') === 'manage';
  const remote = (s.remote_id ?? 0) > 0;
  const items: MenuItem[] = [];
  if (d !== undefined && d.auth !== undefined && d.auth !== null) {
    items.push(new MenuItem(t('storages.relogin'), Icons.qrcode, () => app.requestStorage('relogin', s), false, !manage));
  }
  items.push(new MenuItem(t('common.edit'), Icons.edit, () => app.requestStorage('edit', s), false, !manage || remote));
  items.push(new MenuItem(t('storages.manageInSettings'), Icons.settings, () => app.openSettings(PageId.STORAGES)));
  return items;
}

/** 弹出 app.storageReq 请求的面板（添加 / 编辑存储、重新登录），放在 Shell 最上层。 */
@ComponentV2
export struct StorageRequestHost {
  private close(): void {
    app.storageReq = null;
  }

  build() {
    Stack() {
      if (app.storageReq !== null) {
        if (app.storageReq.kind === 'relogin' && app.storageReq.storage !== null) {
          LoginSheet({
            storageId: app.storageReq.storage.id,
            title: t('storages.reloginTitle', app.storageReq.storage.name),
            onClose: () => this.close(),
            onDone: () => {
              app.showToast(t('storages.loginOk'));
              this.close();
              app.refreshStorages();
            }
          })
        } else {
          StorageEditor({
            editing: app.storageReq.kind === 'edit' ? app.storageReq.storage : null,
            onClose: () => this.close(),
            onSaved: () => {
              this.close();
              app.refreshStorages();
            }
          })
        }
      }
    }
    .width('100%')
    .height('100%')
    .hitTestBehavior(app.storageReq !== null ? HitTestMode.Default : HitTestMode.Transparent)
  }
}
