import { app, PageId } from '../model/AppModel';
import { api, errText } from '../core/Api';
import { t } from '../core/I18n';
import { RecoveryCodes, ServerStatus, SetupResult } from '../core/Types';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Btn, BtnKind, EmptyState, Field2, IconBtn, Note, PageHeader, SwitchRow } from '../components/Controls';
import { SheetFrame } from '../components/Sheet';

class ServerPatch {
  enabled?: boolean;
  listen?: string;
  public_url?: string;
  trusted_proxies?: string[];
  allow_plain_http?: boolean;
  private_only?: boolean;
}

class SetupBody {
  username: string;
  password: string;

  constructor(username: string, password: string) {
    this.username = username;
    this.password = password;
  }
}

class ConfirmBody {
  user_id: number;
  code: string;

  constructor(id: number, code: string) {
    this.user_id = id;
    this.code = code;
  }
}

/**
 * Web 端（spec §10）：开关（只有本机能开关）、监听地址、对外地址、可信反向代理、明文 HTTP（局域网）与只允许私有网段。
 * 第一次打开前先在本机初始化管理员账号并绑定两步验证（/setup 经本机直接返回密钥，再 /setup/confirm 得到恢复码）。
 * 手机上 Web 端只在 App 运行时可用（系统会在后台冻结应用）。
 */
@ComponentV2
export struct ServerView {
  @Local st: ServerStatus | null = null;
  @Local loading: boolean = false;
  @Local error: string = '';
  @Local toggling: boolean = false;
  @Local listen: string = '';
  @Local publicURL: string = '';
  @Local trusted: string = '';
  @Local plain: boolean = false;
  @Local privateOnly: boolean = true;
  @Local saving: boolean = false;
  @Local setupOpen: boolean = false;
  @Local sUser: string = 'admin';
  @Local sPass: string = '';
  @Local sPass2: string = '';
  @Local sCode: string = '';
  @Local sErr: string = '';
  @Local sBusy: boolean = false;
  @Local setup: SetupResult | null = null;
  @Local recovery: string[] = [];
  private enableAfterSetup: boolean = false;

  aboutToAppear(): void {
    this.load();
    app.backHandlers.set(PageId.SERVER, () => {
      if (this.setupOpen) {
        this.closeSetup();
        return true;
      }
      return false;
    });
  }

  aboutToDisappear(): void {
    app.backHandlers.delete(PageId.SERVER);
  }

  private apply(s: ServerStatus): void {
    this.st = s;
    this.listen = s.listen ?? '';
    this.publicURL = s.public_url ?? '';
    this.trusted = (s.trusted_proxies ?? []).join('\n');
    this.plain = s.allow_plain_http === true;
    this.privateOnly = s.private_only !== false;
  }

  private async load(): Promise<void> {
    this.loading = this.st === null;
    this.error = '';
    try {
      this.apply(await api.get<ServerStatus>('/server'));
    } catch (e) {
      this.error = errText(e as Error);
    } finally {
      this.loading = false;
    }
  }

  private pinned(k: string): boolean {
    return this.st !== null && (this.st.pinned ?? []).includes(k);
  }

  private canToggle(): boolean {
    return this.st !== null && this.st.can_toggle === true && app.managing === null;
  }

  private async toggle(on: boolean): Promise<void> {
    if (on && this.st !== null && this.st.needs_setup === true && app.managing === null) {
      this.enableAfterSetup = true;
      this.openSetup();
      return;
    }
    this.toggling = true;
    try {
      const b = new ServerPatch();
      b.enabled = on;
      this.apply(await api.patch<ServerStatus>('/server', b));
      if (on && this.st !== null && (this.st.error ?? '').length === 0) {
        app.showToast(t('server.on'));
      }
    } catch (e) {
      app.fail(e as Error);
      await this.load();
    } finally {
      this.toggling = false;
    }
  }

  private async save(): Promise<void> {
    const pu = this.publicURL.trim();
    if (pu.length > 0 && !/^https:\/\//i.test(pu)) {
      app.showToast(t('server.publicURLHttps'), true);
      return;
    }
    this.saving = true;
    try {
      const b = new ServerPatch();
      if (!this.pinned('listen')) {
        b.listen = this.listen.trim();
      }
      if (!this.pinned('public_url')) {
        b.public_url = pu;
      }
      if (!this.pinned('trusted_proxies')) {
        b.trusted_proxies = this.trusted.split(/[\n,]/).map((x: string) => x.trim()).filter((x: string) => x.length > 0);
      }
      if (!this.pinned('allow_plain_http')) {
        b.allow_plain_http = this.plain;
      }
      if (!this.pinned('private_only')) {
        b.private_only = this.privateOnly;
      }
      this.apply(await api.patch<ServerStatus>('/server', b));
      app.showToast(t('common.saved'));
    } catch (e) {
      app.fail(e as Error);
    } finally {
      this.saving = false;
    }
  }

  // ---------------- 初始化管理员 ----------------

  private openSetup(): void {
    this.sUser = 'admin';
    this.sPass = '';
    this.sPass2 = '';
    this.sCode = '';
    this.sErr = '';
    this.setup = null;
    this.recovery = [];
    this.setupOpen = true;
  }

  private async closeSetup(): Promise<void> {
    if (this.setup !== null && this.recovery.length === 0) {
      // 管理员已建好但还没绑定两步验证：提醒之后要在网页登录时完成绑定
      const ok = await app.confirm(t('setup.leaveTitle'), t('setup.leaveMsg'), t('setup.leave'), true);
      if (!ok) {
        return;
      }
    }
    this.setupOpen = false;
    // 两步验证密钥与恢复码只在内存里停留到关闭面板
    this.setup = null;
    this.recovery = [];
    this.sPass = '';
    this.sPass2 = '';
  }

  private async createAdmin(): Promise<void> {
    this.sErr = '';
    if (this.sUser.trim().length === 0) {
      this.sErr = t('setup.errUser');
      return;
    }
    if (this.sPass.length < 10) {
      this.sErr = t('setup.errShort');
      return;
    }
    if (this.sPass !== this.sPass2) {
      this.sErr = t('setup.errMismatch');
      return;
    }
    this.sBusy = true;
    try {
      this.setup = await api.post<SetupResult>('/setup', new SetupBody(this.sUser.trim(), this.sPass));
      this.sPass = '';
      this.sPass2 = '';
    } catch (e) {
      this.sErr = errText(e as Error);
    } finally {
      this.sBusy = false;
    }
  }

  private async confirmTotp(): Promise<void> {
    if (this.setup === null) {
      return;
    }
    this.sErr = '';
    this.sBusy = true;
    try {
      const r = await api.post<RecoveryCodes>('/setup/confirm', new ConfirmBody(this.setup.user_id ?? 0, this.sCode.trim()));
      this.recovery = r.recovery_codes ?? [];
      await this.load();
      if (this.enableAfterSetup) {
        this.enableAfterSetup = false;
        await this.toggle(true);
      }
    } catch (e) {
      this.sErr = errText(e as Error);
    } finally {
      this.sBusy = false;
    }
  }

  @Builder
  setupBody() {
    Column({ space: 14 }) {
      if (this.recovery.length > 0) {
        Note({ text: t('setup.recoveryHint'), tone: 'warning' })
        Column({ space: 6 }) {
          ForEach(this.recovery, (c: string) => {
            Text(c).fontSize(Type.subhead).fontFamily(Type.mono).fontColor(theme.c.text)
          }, (c: string) => c)
          Btn({ label: t('common.copy'), icon: Icons.copy, small: true, onTap: () => app.copy(this.recovery.join('\n')) })
            .margin({ top: 8 })
        }
        .srvCard()
      } else if (this.setup !== null) {
        Text(t('setup.scan')).fontSize(Type.subhead).fontColor(theme.c.text2)
        Column({ space: 12 }) {
          QRCode(this.setup.otpauth_uri ?? '').width(200).height(200).backgroundColor(Color.White).color(Color.Black)
            .padding(10).borderRadius(10)
          Text(t('setup.secret')).fontSize(Type.caption).fontColor(theme.c.text3)
          Row({ space: 6 }) {
            Text(this.setup.secret ?? '').fontSize(Type.footnote).fontFamily(Type.mono).fontColor(theme.c.text)
              .wordBreak(WordBreak.BREAK_ALL).layoutWeight(1)
            IconBtn({ icon: Icons.copy, label: t('common.copy'), onTap: () => app.copy(this.setup?.secret ?? '') })
          }
          .width('100%')
          Field2({ label: t('setup.code'), value: this.sCode, numeric: true, required: true, onChange: (v: string) => {
            this.sCode = v;
          } })
        }
        .srvCard()
        .alignItems(HorizontalAlign.Center)
      } else {
        Note({ text: t('setup.intro') })
        Column({ space: 16 }) {
          Field2({ label: t('setup.username'), value: this.sUser, required: true, onChange: (v: string) => {
            this.sUser = v;
          } })
          Field2({ label: t('setup.password'), value: this.sPass, password: true, required: true, help: t('setup.passwordHelp'),
            onChange: (v: string) => {
              this.sPass = v;
            } })
          Field2({ label: t('setup.password2'), value: this.sPass2, password: true, required: true, onChange: (v: string) => {
            this.sPass2 = v;
          } })
        }
        .srvCard()
      }
      if (this.sErr.length > 0) {
        Note({ text: this.sErr, tone: 'danger' })
      }
    }
    .width('100%')
  }

  @Builder
  setupFooter() {
    Row({ space: 10 }) {
      Blank()
      if (this.recovery.length > 0) {
        Btn({ label: t('common.done'), kind: BtnKind.PRIMARY, onTap: () => this.closeSetup() })
      } else if (this.setup !== null) {
        Btn({ label: t('setup.confirm'), kind: BtnKind.PRIMARY, busy: this.sBusy, disabled: this.sCode.trim().length < 6,
          onTap: () => this.confirmTotp() })
      } else {
        Btn({ label: t('common.cancel'), onTap: () => this.closeSetup() })
        Btn({ label: t('setup.create'), kind: BtnKind.PRIMARY, busy: this.sBusy, onTap: () => this.createAdmin() })
      }
    }
    .width('100%')
    .padding({ left: 16, right: 16, top: 10, bottom: 14 })
    .border({ width: { top: 0.5 }, color: theme.c.border })
  }

  @Builder
  content() {
    if (this.st !== null) {
      Column({ space: 14 }) {
        Column({ space: 10 }) {
          SwitchRow({
            label: t('server.enabled'),
            help: this.st.running === true ? t('server.listening', this.st.listen ?? '') : t('server.notRunning'),
            value: this.st.enabled === true,
            disabled: !this.canToggle() || this.toggling,
            onChange: (v: boolean) => this.toggle(v)
          })
          if (!this.canToggle()) {
            Note({ text: t('server.toggleLocalOnly') })
          }
          if ((this.st.error ?? '').length > 0) {
            Note({ text: this.st.error ?? '', tone: 'danger' })
          }
          if (this.st.needs_setup === true && app.managing === null) {
            Note({ text: t('server.needsSetup'), tone: 'warning' })
            Btn({ label: t('setup.title'), icon: Icons.user, small: true, onTap: () => {
              this.enableAfterSetup = false;
              this.openSetup();
            } })
          }
          Note({ text: t('server.mobileNote') })
        }
        .srvCard()
        Text(t('server.network')).fontSize(Type.footnote).fontColor(theme.c.text2).fontWeight(FontWeight.Medium)
        Column({ space: 16 }) {
          Field2({ label: t('server.listen'), value: this.listen, mono: true, placeholder: '127.0.0.1:7800', help: t('server.listenHelp'),
            onChange: (v: string) => {
              this.listen = v;
            } })
          Field2({ label: t('server.publicURL'), value: this.publicURL, mono: true, placeholder: 'https://drive.example.com',
            help: t('server.publicURLHelp'), onChange: (v: string) => {
              this.publicURL = v;
            } })
          Field2({ label: t('server.trusted'), value: this.trusted, mono: true, multiline: true, placeholder: '127.0.0.1\n10.0.0.0/8',
            help: t('server.trustedHelp'), onChange: (v: string) => {
              this.trusted = v;
            } })
          SwitchRow({ label: t('server.plain'), help: t('server.plainHelp'), value: this.plain, disabled: this.pinned('allow_plain_http'),
            onChange: (v: boolean) => {
              this.plain = v;
            } })
          if (this.plain) {
            Note({ text: t('server.plainWarn'), tone: 'danger' })
            SwitchRow({ label: t('server.privateOnly'), help: t('server.privateOnlyHelp'), value: this.privateOnly,
              disabled: this.pinned('private_only'), onChange: (v: boolean) => {
                this.privateOnly = v;
              } })
          }
          Row() {
            Blank()
            Btn({ label: t('common.save'), kind: BtnKind.PRIMARY, small: true, busy: this.saving, onTap: () => this.save() })
          }
          .width('100%')
        }
        .srvCard()
      }
      .width('100%')
      .padding({ left: 16, right: 16, bottom: 24 })
      .constraintSize({ maxWidth: 760 })
    }
  }

  build() {
    Stack() {
      Column() {
        PageHeader({
          title: t('nav.server'),
          subtitle: app.managing !== null ? app.managing.name : '',
          showBack: !app.wide && app.fromMore,
          onBack: () => app.go(PageId.SETTINGS_HOME)
        })
        if (this.loading) {
          Column() {
            LoadingProgress().width(32).height(32).color(theme.c.text3)
          }
          .layoutWeight(1)
          .justifyContent(FlexAlign.Center)
        } else if (this.error.length > 0) {
          EmptyState({ icon: Icons.warning, title: t('server.loadFailed'), message: this.error, danger: true,
            action: t('common.retry'), onAction: () => this.load() })
        } else {
          Scroll() {
            Column() {
              this.content()
            }
            .width('100%')
            .alignItems(HorizontalAlign.Center)
          }
          .layoutWeight(1)
          .align(Alignment.Top)
          .scrollBar(BarState.Off)
        }
      }
      .width('100%')
      .height('100%')
      if (this.setupOpen) {
        SheetFrame({
          title: t('setup.title'),
          maxWidth: 460,
          onClose: () => this.closeSetup(),
          body: (): void => this.setupBody(),
          footer: (): void => this.setupFooter()
        })
      }
    }
    .width('100%')
    .height('100%')
  }
}

@Extend(Column)
function srvCard() {
  .width('100%')
  .padding(16)
  .borderRadius(12)
  .backgroundColor(theme.c.surface)
  .alignItems(HorizontalAlign.Start)
}
