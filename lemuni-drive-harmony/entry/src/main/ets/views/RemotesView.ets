import { scanBarcode, scanCore } from '@kit.ScanKit';
import { app, MenuItem, PageId } from '../model/AppModel';
import { api, ApiError, errText, itemsOf } from '../core/Api';
import { formatTime } from '../core/Format';
import { t } from '../core/I18n';
import { Remote } from '../core/Types';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from '../components/Icon';
import { Badge2, Btn, BtnKind, EmptyState, Field2, IconBtn, Note, PageHeader } from '../components/Controls';
import { SheetFrame } from '../components/Sheet';

class AddRemoteBody {
  name: string = '';
  url: string = '';
  username: string = '';
  password: string = '';
  code: string = '';
  confirm_plain_http?: boolean;
}

class LoginRemoteBody {
  password: string;
  code: string;

  constructor(password: string, code: string) {
    this.password = password;
    this.code = code;
  }
}

/** 明文 http 只允许回环与私有网段（spec §11），并需二次确认。 */
function isPlainHttp(u: string): boolean {
  return u.trim().toLowerCase().startsWith('http://');
}

/**
 * 远程服务器（客户端模式，spec §11）：添加（地址、账号、密码、两步验证码；可扫码填地址；明文 http 二次确认）、
 * 重新登录、删除；服务器上的存储出现在文件根目录 /<服务器名>/ 下；有管理权限时可进入「管理服务器」模式。
 * 远程服务器列表始终是本机的，不经管理代理。
 */
@ComponentV2
export struct RemotesView {
  @Local items: Remote[] = [];
  @Local loading: boolean = false;
  @Local error: string = '';
  @Local formOpen: boolean = false;
  /** 重新登录的目标（null 为添加） */
  @Local target: Remote | null = null;
  @Local fName: string = '';
  @Local fUrl: string = 'https://';
  @Local fUser: string = '';
  @Local fPass: string = '';
  @Local fCode: string = '';
  @Local fErr: string = '';
  @Local busy: boolean = false;

  aboutToAppear(): void {
    this.load();
    app.backHandlers.set(PageId.REMOTES, () => {
      if (this.formOpen) {
        this.formOpen = false;
        return true;
      }
      return false;
    });
  }

  aboutToDisappear(): void {
    app.backHandlers.delete(PageId.REMOTES);
  }

  private async load(): Promise<void> {
    this.loading = this.items.length === 0;
    this.error = '';
    try {
      this.items = itemsOf<Remote>(await api.get<Object>('/remotes', true));
    } catch (e) {
      this.error = errText(e as Error);
    } finally {
      this.loading = false;
    }
  }

  private openForm(r: Remote | null): void {
    this.target = r;
    this.fName = r !== null ? r.name : '';
    this.fUrl = r !== null ? r.url : 'https://';
    this.fUser = r !== null ? (r.username ?? '') : '';
    this.fPass = '';
    this.fCode = '';
    this.fErr = '';
    this.formOpen = true;
  }

  private async scan(): Promise<void> {
    if (!canIUse('SystemCapability.Multimedia.Scan.ScanBarcode')) {
      app.showToast(t('remotes.scanUnsupported'), true);
      return;
    }
    try {
      const opts: scanBarcode.ScanOptions = { scanTypes: [scanCore.ScanType.QR_CODE], enableMultiMode: false, enableAlbum: true };
      const r = await scanBarcode.startScanForResult(app.context!, opts);
      const v = (r.originalValue ?? '').trim();
      if (/^https?:\/\//i.test(v)) {
        this.fUrl = v;
      } else {
        app.showToast(t('remotes.scanNotURL'), true);
      }
    } catch (e) {
      // 用户取消扫码不提示
    }
  }

  private async submit(): Promise<void> {
    this.fErr = '';
    const r = this.target;
    if (r === null) {
      if (this.fName.trim().length === 0 || !/^https?:\/\/\S+$/i.test(this.fUrl.trim())) {
        this.fErr = t('remotes.fillAll');
        return;
      }
    }
    if (this.fPass.length === 0 || this.fCode.trim().length === 0 || (r === null && this.fUser.trim().length === 0)) {
      this.fErr = t('remotes.fillAll');
      return;
    }
    let confirmPlain = false;
    if (r === null && isPlainHttp(this.fUrl)) {
      confirmPlain = await app.confirm(t('remotes.plainTitle'), t('remotes.plainMsg'), t('remotes.plainOk'), true);
      if (!confirmPlain) {
        return;
      }
    }
    this.busy = true;
    try {
      if (r === null) {
        const b = new AddRemoteBody();
        b.name = this.fName.trim();
        b.url = this.fUrl.trim();
        b.username = this.fUser.trim();
        b.password = this.fPass;
        b.code = this.fCode.trim();
        if (confirmPlain) {
          b.confirm_plain_http = true;
        }
        await api.post<Remote>('/remotes', b, true);
        app.showToast(t('remotes.added', b.name));
      } else {
        await api.post<Remote>('/remotes/' + r.id + '/login', new LoginRemoteBody(this.fPass, this.fCode.trim()), true);
        app.showToast(t('remotes.loggedIn'));
      }
      this.fPass = '';
      this.formOpen = false;
      await this.load();
      app.refreshStorages();
    } catch (e) {
      this.fErr = errText(e as Error);
      if (e instanceof ApiError && (e as ApiError).code === 'confirm_required') {
        this.fErr = t('remotes.plainMsg');
      }
    } finally {
      this.busy = false;
    }
  }

  private async remove(r: Remote): Promise<void> {
    const ok = await app.confirm(t('remotes.removeTitle'), t('remotes.removeMsg', r.name), t('common.delete'), true);
    if (!ok) {
      return;
    }
    try {
      await api.del('/remotes/' + r.id, true);
      if (app.managing !== null && app.managing.id === r.id) {
        app.manage(null);
      }
      await this.load();
    } catch (e) {
      app.fail(e as Error);
    }
  }

  private menu(r: Remote): void {
    app.showMenu(r.name, [
      new MenuItem(t('files.open'), Icons.folder, () => app.openFiles('/' + r.name)),
      new MenuItem(t('remotes.manage'), Icons.settings, () => app.manage(r), false, r.is_admin !== true || r.status !== 'ok'),
      new MenuItem(t('remotes.relogin'), Icons.key, () => this.openForm(r)),
      new MenuItem(t('remotes.copyURL'), Icons.copy, () => app.copy(r.url)),
      new MenuItem(t('common.delete'), Icons.trash, () => this.remove(r), true),
    ]);
  }

  @Builder
  row(r: Remote) {
    Row({ space: 12 }) {
      Icon({ d: Icons.server, iconSize: 24, color: theme.c.accent })
      Column({ space: 3 }) {
        Row({ space: 6 }) {
          Text(r.name).fontSize(Type.body).fontWeight(FontWeight.Medium).fontColor(theme.c.text).maxLines(1)
          Badge2({ text: t('status.' + (r.status ?? 'ok')), color: r.status === 'ok' ? theme.c.success : theme.c.warning })
          if (r.is_admin === true) {
            Badge2({ text: t('remotes.admin'), color: theme.c.text3 })
          }
        }
        Text((r.username ?? '') + '  ·  ' + r.url).fontSize(Type.caption).fontColor(theme.c.text3).maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
        if ((r.status_message ?? '').length > 0 && r.status !== 'ok') {
          Text(r.status_message).fontSize(Type.caption).fontColor(theme.c.warning).maxLines(2)
        } else if ((r.last_seen ?? '').length > 0) {
          Text(t('remotes.lastSeen', formatTime(r.last_seen))).fontSize(Type.caption).fontColor(theme.c.text3)
        }
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
      IconBtn({ icon: '', fillIcon: Icons.moreVFill, color: theme.c.text3, label: t('common.more'), onTap: () => this.menu(r) })
    }
    .width('100%')
    .padding({ left: 16, right: 4, top: 12, bottom: 12 })
    .backgroundColor(theme.c.surface)
    .onClick(() => app.openFiles('/' + r.name))
  }

  @Builder
  actions() {
    IconBtn({ icon: Icons.refresh, label: t('common.refresh'), onTap: () => this.load() })
    IconBtn({ icon: Icons.plus, label: t('remotes.add'), onTap: () => this.openForm(null) })
  }

  @Builder
  formBody() {
    Column({ space: 16 }) {
      Note({ text: this.target === null ? t('remotes.addHint') : t('remotes.reloginHint') })
      Column({ space: 16 }) {
        if (this.target === null) {
          Field2({ label: t('remotes.name'), value: this.fName, required: true, help: t('remotes.nameHelp'),
            onChange: (v: string) => {
              this.fName = v;
            } })
          Row({ space: 8 }) {
            Field2({ label: t('remotes.url'), value: this.fUrl, required: true, mono: true, placeholder: 'https://drive.example.com',
              onChange: (v: string) => {
                this.fUrl = v;
              } })
              .layoutWeight(1)
            IconBtn({ icon: Icons.qrcode, label: t('remotes.scan'), onTap: () => this.scan() })
              .margin({ top: 20 })
          }
          .alignItems(VerticalAlign.Top)
          .width('100%')
          if (isPlainHttp(this.fUrl)) {
            Note({ text: t('remotes.plainWarn'), tone: 'danger' })
          }
          Field2({ label: t('remotes.username'), value: this.fUser, required: true, onChange: (v: string) => {
            this.fUser = v;
          } })
        }
        Field2({ label: t('remotes.password'), value: this.fPass, password: true, required: true, onChange: (v: string) => {
          this.fPass = v;
        } })
        Field2({ label: t('remotes.code'), value: this.fCode, numeric: true, required: true, help: t('remotes.codeHelp'),
          onChange: (v: string) => {
            this.fCode = v;
          } })
      }
      .width('100%')
      .padding(16)
      .borderRadius(12)
      .backgroundColor(theme.c.surface)
      if (this.fErr.length > 0) {
        Note({ text: this.fErr, tone: 'danger' })
      }
    }
    .width('100%')
  }

  @Builder
  formFooter() {
    Row({ space: 10 }) {
      Blank()
      Btn({ label: t('common.cancel'), onTap: () => {
        this.formOpen = false;
      } })
      Btn({ label: this.target === null ? t('remotes.add') : t('remotes.relogin'), kind: BtnKind.PRIMARY, busy: this.busy,
        onTap: () => this.submit() })
    }
    .width('100%')
    .padding({ left: 16, right: 16, top: 10, bottom: 14 })
    .border({ width: { top: 0.5 }, color: theme.c.border })
  }

  build() {
    Stack() {
      Column() {
        PageHeader({
          title: t('nav.remotes'),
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
          EmptyState({ icon: Icons.warning, title: t('remotes.loadFailed'), message: this.error, danger: true,
            action: t('common.retry'), onAction: () => this.load() })
        } else if (this.items.length === 0) {
          EmptyState({ icon: Icons.server, title: t('remotes.empty'), message: t('remotes.emptyHint'), action: t('remotes.add'),
            onAction: () => this.openForm(null) })
        } else {
          List() {
            ForEach(this.items, (r: Remote) => {
              ListItem() {
                this.row(r)
              }
            }, (r: Remote) => r.id + ':' + (r.status ?? ''))
          }
          .divider({ strokeWidth: 0.5, color: theme.c.border, startMargin: 52 })
          .layoutWeight(1)
        }
      }
      .width('100%')
      .height('100%')
      if (this.formOpen) {
        SheetFrame({
          title: this.target === null ? t('remotes.addTitle') : t('remotes.reloginTitle', this.target.name),
          maxWidth: 480,
          onClose: () => {
            this.formOpen = false;
          },
          body: (): void => this.formBody(),
          footer: (): void => this.formFooter()
        })
      }
    }
    .width('100%')
    .height('100%')
  }
}
