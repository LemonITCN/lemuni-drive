import { app } from '../../model/AppModel';
import { api, errText } from '../../core/Api';
import { authPrefill, buildConfig, BuildResult, currentMode, endpointChanged, FormValues, initialValues, loginAction,
  needsInteractiveAuth, savedAccount } from '../../core/DriverForm';
import { validStorageName } from '../../core/Format';
import { pick, t } from '../../core/I18n';
import { DriverInfo, Field, StorageInfo } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Btn, BtnKind, EmptyState, Field2, FieldLabel, Note, SwitchRow } from '../../components/Controls';
import { SheetFrame } from '../../components/Sheet';
import { FieldsForm } from './FieldsForm';
import { LoginSheet } from './LoginSheet';

class StorageBody {
  name?: string;
  driver?: string;
  config?: Record<string, Object | null>;
  read_only?: boolean;
  hidden_from_ai?: boolean;
  disabled?: boolean;
  auth_session?: string;
}

class DriverGroup {
  key: string;
  items: DriverInfo[];

  constructor(key: string, items: DriverInfo[]) {
    this.key = key;
    this.items = items;
  }
}

const GROUPS: string[] = ['netdisk', 'object', 'protocol', 'local'];

/**
 * 添加 / 编辑存储：先选驱动（按网盘、对象存储、文件协议、本机分组，可搜索），再填驱动表单。
 * 登录方式下拉右边是登录按钮（文字随方式变化：扫码登录 / 打开官方登录页 / 粘贴 Cookie / 粘贴令牌 / 设备码授权 / 授权），
 * 按钮右边是状态（未登录 / 已登录：<账号> / 需要重新登录），见 docs/desktop.md §6.1.1。
 * 添加时先登录，拿到会话再保存（auth_session）；编辑时直接对这个存储重新登录（结果由内核写回配置）。
 */
@ComponentV2
export struct StorageEditor {
  @Param editing: StorageInfo | null = null;
  @Event onClose: () => void = () => {};
  @Event onSaved: () => void = () => {};
  @Local step: string = 'driver';
  @Local driver: DriverInfo | null = null;
  @Local query: string = '';
  @Local name: string = '';
  @Local nameErr: string = '';
  @Local readOnly: boolean = false;
  @Local hiddenAI: boolean = false;
  @Local disabled: boolean = false;
  @Local values: FormValues = {};
  @Local errors: Record<string, string> = {};
  @Local err: string = '';
  @Local busy: boolean = false;
  @Local authSession: string = '';
  @Local loginOpen: boolean = false;
  @Local driversError: string = '';
  /** 本次在表单里登录成功（添加时得到 authSession；编辑时已写回存储） */
  @Local loginDone: boolean = false;
  /** 本次登录得到的账号显示名 */
  @Local account: string = '';

  aboutToAppear(): void {
    app.loadDrivers().then(() => {
      if (this.editing !== null) {
        const d = app.driver(this.editing.driver);
        if (d === undefined) {
          this.driversError = t('storages.unknownDriver', this.editing.driver);
          return;
        }
        this.driver = d;
        this.name = this.editing.name;
        this.readOnly = this.editing.read_only === true;
        this.hiddenAI = this.editing.hidden_from_ai === true;
        this.disabled = this.editing.disabled === true;
        this.values = initialValues(d.fields ?? [], this.editing.config);
        this.step = 'form';
      }
    }).catch((e: Error) => {
      this.driversError = errText(e);
    });
  }

  private groups(): DriverGroup[] {
    const q = this.query.trim().toLowerCase();
    const list = app.drivers.filter((d: DriverInfo) => d.hidden !== true && d.group !== 'lemuni' &&
      (q.length === 0 || (d.name + (d.name_en ?? '') + d.id).toLowerCase().includes(q)));
    const out: DriverGroup[] = [];
    GROUPS.forEach((g: string) => {
      const items = list.filter((d: DriverInfo) => d.group === g);
      if (items.length > 0) {
        out.push(new DriverGroup(g, items));
      }
    });
    const other = list.filter((d: DriverInfo) => !GROUPS.includes(d.group ?? ''));
    if (other.length > 0) {
      out.push(new DriverGroup('other', other));
    }
    return out;
  }

  private choose(d: DriverInfo): void {
    this.driver = d;
    this.values = initialValues(d.fields ?? []);
    this.errors = {};
    this.authSession = '';
    this.loginDone = false;
    this.account = '';
    if (this.name.length === 0) {
      let n = d.id;
      let i = 2;
      while (app.storages.some((s: StorageInfo) => s.name.toLowerCase() === n.toLowerCase())) {
        n = d.id + '-' + i;
        i++;
      }
      this.name = n;
    }
    this.step = 'form';
  }

  private fields(): Field[] {
    return this.driver !== null ? (this.driver.fields ?? []) : [];
  }

  private needAuth(): boolean {
    return this.driver !== null && needsInteractiveAuth(this.driver.auth, this.fields(), this.values) &&
      loginAction(this.driver.auth, this.mode()) !== 'none';
  }

  private mode(): string {
    return this.driver !== null ? currentMode(this.driver.auth, this.fields(), this.values) : '';
  }

  /** 编辑时改了登录方式：login/start 带上表单里的配置直接登录，不必先保存 */
  private modeChanged(): boolean {
    const d = this.driver;
    const s = this.editing;
    if (d === null || s === null || d.auth === undefined || d.auth === null || (d.auth.mode_field ?? '').length === 0) {
      return false;
    }
    const before = currentMode(d.auth, this.fields(), initialValues(this.fields(), s.config));
    return before !== this.mode();
  }

  /** none 未登录（含编辑时换了登录方式）/ ok 已登录 / expired 需要重新登录 */
  private loginState(): string {
    if (this.loginDone) {
      return 'ok';
    }
    const s = this.editing;
    if (s === null) {
      return 'none';
    }
    if (this.modeChanged()) {
      return 'none';
    }
    return s.status === 'auth_expired' ? 'expired' : 'ok';
  }

  private accountName(): string {
    if (this.account.length > 0) {
      return this.account;
    }
    if (this.editing !== null && !this.loginDone && !this.modeChanged()) {
      return savedAccount(this.driver, this.editing.config);
    }
    return '';
  }

  private statusText(): string {
    const st = this.loginState();
    if (st === 'ok') {
      const a = this.accountName();
      return a.length > 0 ? t('storages.loggedInAs', a) : t('storages.loggedIn');
    }
    if (st === 'expired') {
      return t('storages.needRelogin');
    }
    return t('storages.notLoggedIn');
  }

  private statusColor(): ResourceColor {
    const st = this.loginState();
    if (st === 'ok') {
      return theme.c.success;
    }
    if (st === 'expired') {
      return theme.c.warning;
    }
    return theme.c.text3;
  }

  private action(): string {
    return this.driver !== null ? loginAction(this.driver.auth, this.mode()) : 'authorize';
  }

  private actionIcon(): string {
    const a = this.action();
    if (a === 'webview') {
      return Icons.globe;
    }
    if (a === 'qrcode') {
      return Icons.qrcode;
    }
    if (a === 'cookie' || a === 'token') {
      return Icons.paste;
    }
    if (a === 'device') {
      return Icons.phone;
    }
    return Icons.key;
  }

  private setValue(k: string, v: string): void {
    const n: FormValues = {};
    Object.keys(this.values).forEach((key: string) => {
      n[key] = this.values[key];
    });
    n[k] = v;
    this.values = n;
    // 改了登录方式或账号相关字段，之前的登录会话作废
    const d = this.driver;
    if (d !== null && d.auth !== undefined && d.auth !== null && d.auth.mode_field === k) {
      this.authSession = '';
      this.loginDone = false;
      this.account = '';
    }
  }

  private async save(): Promise<void> {
    const d = this.driver;
    if (d === null) {
      return;
    }
    this.err = '';
    this.nameErr = validStorageName(this.name.trim()) ? '' : t('storages.nameRule');
    const r: BuildResult = buildConfig(this.fields(), this.values, this.editing !== null ? 'edit' : 'create',
      this.editing?.config, this.authSession.length > 0);
    this.errors = r.errors;
    if (this.nameErr.length > 0 || r.errorCount > 0) {
      return;
    }
    if (this.editing === null && this.needAuth() && this.authSession.length === 0) {
      this.err = t('storages.needLogin');
      return;
    }
    this.busy = true;
    try {
      const b = new StorageBody();
      if (this.editing !== null) {
        const s = this.editing;
        if (this.name.trim() !== s.name) {
          b.name = this.name.trim();
        }
        if (r.configCount > 0) {
          b.config = r.config;
        }
        if (this.readOnly !== (s.read_only === true)) {
          b.read_only = this.readOnly;
        }
        if (this.hiddenAI !== (s.hidden_from_ai === true)) {
          b.hidden_from_ai = this.hiddenAI;
        }
        if (this.disabled !== (s.disabled === true)) {
          b.disabled = this.disabled;
        }
        await api.patch<StorageInfo>('/storages/' + s.id, b);
        app.showToast(t('common.saved'));
      } else {
        b.name = this.name.trim();
        b.driver = d.id;
        b.config = r.config;
        b.read_only = this.readOnly;
        b.hidden_from_ai = this.hiddenAI;
        if (this.authSession.length > 0) {
          b.auth_session = this.authSession;
        }
        await api.post<StorageInfo>('/storages', b);
        app.showToast(t('storages.added', b.name ?? ''));
      }
      this.onSaved();
    } catch (e) {
      this.err = errText(e as Error);
    } finally {
      this.busy = false;
    }
  }

  @Builder
  driverList() {
    Column({ space: 12 }) {
      Search({ value: this.query, placeholder: t('storages.searchDriver') })
        .height(40)
        .backgroundColor(theme.c.surface)
        .fontColor(theme.c.text)
        .onChange((v: string) => {
          this.query = v;
        })
      if (this.driversError.length > 0) {
        EmptyState({ icon: Icons.warning, title: this.driversError, danger: true })
      }
      ForEach(this.groups(), (g: DriverGroup) => {
        Text(t('driverGroup.' + g.key)).fontSize(Type.footnote).fontColor(theme.c.text2).fontWeight(FontWeight.Medium)
          .padding({ left: 4, top: 6 })
        GridRow({ columns: app.bp === 'sm' ? 2 : 3, gutter: { x: 10, y: 10 } }) {
          ForEach(g.items, (d: DriverInfo) => {
            GridCol({ span: 1 }) {
              Row({ space: 10 }) {
                Icon({ d: g.key === 'netdisk' ? Icons.cloud : (g.key === 'object' ? Icons.database :
                  (g.key === 'local' ? Icons.hardDrive : Icons.plug)), iconSize: 20, color: theme.c.accent })
                Text(pick(d.name, d.name_en)).fontSize(Type.subhead).fontColor(theme.c.text).maxLines(2).layoutWeight(1)
              }
              .width('100%')
              .height(56)
              .padding({ left: 12, right: 10 })
              .borderRadius(10)
              .backgroundColor(theme.c.surface)
              .onClick(() => this.choose(d))
            }
          }, (d: DriverInfo) => d.id)
        }
      }, (g: DriverGroup) => g.key)
    }
    .width('100%')
    .alignItems(HorizontalAlign.Start)
  }

  @Builder
  form() {
    Column({ space: 16 }) {
      if (this.driver !== null && this.editing === null) {
        Row({ space: 8 }) {
          Text(pick(this.driver.name, this.driver.name_en)).fontSize(Type.callout).fontColor(theme.c.text2).layoutWeight(1)
          Text(t('storages.changeDriver')).fontSize(Type.footnote).fontColor(theme.c.accent).onClick(() => {
            this.step = 'driver';
          })
        }
        .width('100%')
      }
      Column({ space: 16 }) {
        Field2({
          label: t('storages.name'), value: this.name, required: true, help: t('storages.nameHelp'), tip: true, error: this.nameErr,
          onChange: (v: string) => {
            this.name = v;
          }
        })
        if (this.needAuth() && this.driver !== null && (this.driver.auth?.mode_field ?? '').length === 0) {
          // 只有一种登录方式（没有登录方式下拉）：登录按钮与状态单独一行
          Column({ space: 6 }) {
            FieldLabel({ label: t('storages.signIn') })
            Row({ space: 10 }) {
              this.loginButton()
            }
            .width('100%')
            this.loginBelow()
          }
          .alignItems(HorizontalAlign.Start)
          .width('100%')
        }
        FieldsForm({
          fields: this.fields(),
          values: this.values,
          errors: this.errors,
          original: this.editing?.config,
          auth: this.driver?.auth ?? null,
          modeSlot: (): void => this.loginButton(),
          modeBelow: (): void => this.loginBelow(),
          onChange: (k: string, v: string) => this.setValue(k, v)
        })
      }
      .card()
      Column({ space: 4 }) {
        SwitchRow({ label: t('storages.readOnly'), help: t('storages.readOnlyHelp'), tip: true, value: this.readOnly,
          onChange: (v: boolean) => {
            this.readOnly = v;
          } })
        SwitchRow({ label: t('storages.hiddenAI'), help: t('storages.hiddenAIHelp'), tip: true, value: this.hiddenAI,
          onChange: (v: boolean) => {
            this.hiddenAI = v;
          } })
        if (this.editing !== null) {
          SwitchRow({ label: t('storages.disabled'), value: this.disabled, onChange: (v: boolean) => {
            this.disabled = v;
          } })
        }
      }
      .card()
      if (this.editing !== null && this.driver !== null &&
        endpointChanged(this.fields(), this.values, this.editing.config)) {
        Note({ text: t('storages.reenter'), tone: 'warning' })
      }
      if (this.err.length > 0) {
        Note({ text: this.err, tone: 'danger' })
      }
    }
    .width('100%')
  }

  /** 登录按钮（宽屏时右边紧跟状态）。放在登录方式下拉的右边。 */
  @Builder
  loginButton() {
    if (this.needAuth()) {
      Btn({
        label: t('login.action.' + this.action()),
        icon: this.actionIcon(),
        kind: this.loginState() === 'ok' ? BtnKind.SECONDARY : BtnKind.PRIMARY,
        onTap: () => {
          this.loginOpen = true;
        }
      })
      if (app.wide) {
        this.statusView()
      }
    }
  }

  /** 窄屏时状态放在下一行。 */
  @Builder
  loginBelow() {
    if (this.needAuth() && !app.wide) {
      this.statusView()
    }
  }

  @Builder
  statusView() {
    Row({ space: 5 }) {
      Icon({ d: this.loginState() === 'ok' ? Icons.success : (this.loginState() === 'expired' ? Icons.warning : Icons.info),
        iconSize: 15, color: this.statusColor() })
      Text(this.statusText())
        .fontSize(Type.footnote)
        .fontColor(this.loginState() === 'ok' ? theme.c.text2 : this.statusColor())
        .maxLines(1)
        .textOverflow({ overflow: TextOverflow.Ellipsis })
        .flexShrink(1)
    }
    .flexShrink(1)
    .constraintSize({ maxWidth: app.wide ? 200 : undefined })
  }

  @Builder
  body() {
    if (this.step === 'driver') {
      this.driverList()
    } else {
      this.form()
    }
  }

  @Builder
  footer() {
    if (this.step === 'form') {
      Row({ space: 10 }) {
        Blank()
        Btn({ label: t('common.cancel'), onTap: () => this.onClose() })
        Btn({ label: this.editing !== null ? t('common.save') : t('storages.add'), kind: BtnKind.PRIMARY, busy: this.busy,
          onTap: () => this.save() })
      }
      .footerBar()
    }
  }

  build() {
    Stack() {
      SheetFrame({
        title: this.editing !== null ? t('storages.editTitle', this.editing.name) : t('storages.addTitle'),
        onClose: () => this.onClose(),
        body: (): void => this.body(),
        footer: (): void => this.footer()
      })
      if (this.loginOpen && this.driver !== null) {
        LoginSheet({
          storageId: this.editing !== null ? this.editing.id : 0,
          driverId: this.driver.id,
          config: authPrefill(this.fields(), this.values),
          sendConfig: this.editing !== null && this.modeChanged(),
          title: this.editing !== null ? t('storages.reloginTitle', this.editing.name) :
            t('storages.loginTitle', pick(this.driver.name, this.driver.name_en)),
          onClose: () => {
            this.loginOpen = false;
          },
          onDone: (session: string, account: string) => {
            if (this.editing === null) {
              this.authSession = session;
            } else {
              app.showToast(t('storages.loginOk'));
              app.refreshStorages();
            }
            this.loginDone = true;
            this.account = account;
            this.loginOpen = false;
            this.err = '';
          }
        })
      }
    }
    .width('100%')
    .height('100%')
  }
}

@Extend(Column)
function card() {
  .width('100%')
  .padding(16)
  .borderRadius(12)
  .backgroundColor(theme.c.surface)
  .alignItems(HorizontalAlign.Start)
}

@Extend(Row)
function footerBar() {
  .width('100%')
  .padding({ left: 16, right: 16, top: 10, bottom: 14 })
  .border({ width: { top: 0.5 }, color: theme.c.border })
  .backgroundColor(theme.c.background)
}
