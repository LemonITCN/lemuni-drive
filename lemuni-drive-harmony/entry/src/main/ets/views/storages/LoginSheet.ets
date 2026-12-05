import { app } from '../../model/AppModel';
import { api, ApiError, errText } from '../../core/Api';
import { FormValues, initialValues } from '../../core/DriverForm';
import { pollDelayMs } from '../../core/Format';
import { t } from '../../core/I18n';
import { AuthStep, LoginStart } from '../../core/Types';
import { specValid, WebViewInputs, WebViewPoll } from '../../core/WebLogin';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Btn, BtnKind, Note } from '../../components/Controls';
import { SheetFrame } from '../../components/Sheet';
import { FieldsForm } from './FieldsForm';
import { WebLoginPage } from './WebLoginPage';

class StartNewBody {
  driver: string;
  config: Record<string, Object>;

  constructor(driver: string, config: Record<string, Object>) {
    this.driver = driver;
    this.config = config;
  }
}

class EmptyBody {
}

/** 编辑已有存储时带上表单里尚未保存的改动（例如换了登录方式），不必先保存再登录。 */
class EditStartBody {
  config: Record<string, Object>;

  constructor(config: Record<string, Object>) {
    this.config = config;
  }
}

class InputPoll {
  session: string;
  inputs: Record<string, string>;

  constructor(session: string, inputs: Record<string, string>) {
    this.session = session;
    this.inputs = inputs;
  }
}

class StepWrap {
  step?: AuthStep;
  kind?: string;
}

/**
 * 交互授权（vfs.Authenticator，docs/drivers.md §3）：按步骤显示二维码、链接 + 设备码、要填写的字段，
 * 或打开内嵌官方登录页（webview，§3.2）。二维码与链接按 poll_after 轮询；官方登录页判定成功后提交一次。
 * storageId 为 0 时是添加中的新存储（/storages/login/start|poll），成功后把会话交给调用方保存。
 */
@ComponentV2
export struct LoginSheet {
  @Param storageId: number = 0;
  @Param driverId: string = '';
  @Param config: Record<string, Object> = {};
  @Param title: string = '';
  /** 编辑已有存储时把 config（表单里尚未保存的登录相关改动）随 login/start 一起提交 */
  @Param sendConfig: boolean = false;
  @Event onClose: () => void = () => {};
  /** 登录成功：会话 ID 与账号显示名（AuthStep.account，驱动给不出时为空） */
  @Event onDone: (session: string, account: string) => void = () => {};
  @Local session: string = '';
  @Local step: AuthStep | null = null;
  @Local err: string = '';
  @Local busy: boolean = false;
  @Local inputs: FormValues = {};
  @Local now: number = Date.now();
  @Local webOpen: boolean = false;
  /** 官方登录页取到的凭据：提交失败（网络、限流）时保留，可以重新提交 */
  @Local pending: WebViewInputs | null = null;
  private gen: number = 0;
  private timer: number = -1;
  private clock: number = -1;

  aboutToAppear(): void {
    this.start();
  }

  aboutToDisappear(): void {
    this.stop();
  }

  private stop(): void {
    this.gen++;
    if (this.timer >= 0) {
      clearTimeout(this.timer);
      this.timer = -1;
    }
    if (this.clock >= 0) {
      clearInterval(this.clock);
      this.clock = -1;
    }
  }

  private base(): string {
    return this.storageId > 0 ? '/storages/' + this.storageId + '/login' : '/storages/login';
  }

  private async start(): Promise<void> {
    this.stop();
    const gen = this.gen;
    this.err = '';
    this.step = null;
    this.session = '';
    this.pending = null;
    this.webOpen = false;
    try {
      let body: Object = new StartNewBody(this.driverId, this.config);
      if (this.storageId > 0) {
        body = this.sendConfig ? new EditStartBody(this.config) : new EmptyBody();
      }
      const r = await api.post<LoginStart>(this.base() + '/start', body);
      if (gen !== this.gen) {
        return;
      }
      this.session = r.session;
      this.apply(r.step, gen);
      this.clock = setInterval(() => {
        this.now = Date.now();
      }, 1000);
    } catch (e) {
      this.err = errText(e as Error);
    }
  }

  private apply(s: AuthStep, gen: number): void {
    this.step = s;
    if (s.kind === 'input') {
      this.inputs = initialValues(s.fields ?? []);
    }
    if (s.kind === 'done') {
      this.stop();
      const session = this.session;
      const account = (s.account ?? '').trim();
      setTimeout(() => this.onDone(session, account), 500);
      return;
    }
    if (s.kind === 'webview') {
      if (!specValid(s.webview)) {
        this.err = t('login.badWebview');
        return;
      }
      this.webOpen = true;
      return;
    }
    if (s.kind === 'qrcode' || s.kind === 'url') {
      this.schedule(gen, pollDelayMs(s.poll_after));
    }
  }

  private schedule(gen: number, ms: number): void {
    if (this.timer >= 0) {
      clearTimeout(this.timer);
    }
    this.timer = setTimeout(() => {
      this.timer = -1;
      this.poll(gen, null);
    }, ms);
  }

  private async poll(gen: number, body: Object | null): Promise<void> {
    if (gen !== this.gen || this.session.length === 0) {
      return;
    }
    try {
      const payload: Object = body ?? new InputPoll(this.session, {});
      const r = await api.post<StepWrap>(this.base() + '/poll', payload);
      if (gen !== this.gen) {
        return;
      }
      const s: AuthStep = r.step !== undefined ? r.step : r as Object as AuthStep;
      this.apply(s, gen);
    } catch (e) {
      if (gen !== this.gen) {
        return;
      }
      const code = e instanceof ApiError ? (e as ApiError).code : '';
      if ((code === 'unavailable' || code === 'rate_limited') && body === null) {
        this.schedule(gen, 3000);
      } else {
        this.err = errText(e as Error);
      }
    }
  }

  private async submitInputs(): Promise<void> {
    this.busy = true;
    this.err = '';
    const data: Record<string, string> = {};
    Object.keys(this.inputs).forEach((k: string) => {
      data[k] = this.inputs[k];
    });
    await this.poll(this.gen, new InputPoll(this.session, data));
    this.busy = false;
  }

  /** 官方登录页判定成功：提交 Cookie / 页面结果（只经内核校验保存，不落盘）。 */
  private async submitWeb(inputs: WebViewInputs): Promise<void> {
    this.webOpen = false;
    this.pending = inputs;
    this.busy = true;
    this.err = '';
    const gen = this.gen;
    try {
      const r = await api.post<StepWrap>(this.base() + '/poll', new WebViewPoll(this.session, inputs));
      if (gen !== this.gen) {
        return;
      }
      const s: AuthStep = r.step !== undefined ? r.step : r as Object as AuthStep;
      if (s.kind !== 'webview') {
        this.pending = null;
      }
      if (s.kind === 'webview') {
        // 内核还停在登录页步骤：说明凭据不全，重新打开让用户继续
        this.step = s;
        this.err = s.message ?? t('login.incomplete');
      } else {
        this.apply(s, gen);
      }
    } catch (e) {
      // 网络或限流：会话保留，可以重新提交同一份凭据
      this.err = errText(e as Error);
    } finally {
      this.busy = false;
    }
  }

  private remaining(): number {
    const s = this.step;
    if (s === null || s.expires_at === undefined || s.expires_at.length === 0) {
      return -1;
    }
    const e = new Date(s.expires_at).getTime();
    return Number.isNaN(e) ? -1 : Math.max(0, Math.floor((e - this.now) / 1000));
  }

  private setInput(k: string, v: string): void {
    const n: FormValues = {};
    Object.keys(this.inputs).forEach((key: string) => {
      n[key] = this.inputs[key];
    });
    n[k] = v;
    this.inputs = n;
  }

  @Builder
  body() {
    Column({ space: 16 }) {
      if (this.err.length > 0) {
        Note({ text: this.err, tone: 'danger' })
      }
      if (this.step === null) {
        if (this.err.length === 0) {
          Column() {
            LoadingProgress().width(32).height(32).color(theme.c.text3)
          }
          .width('100%')
          .height(200)
          .justifyContent(FlexAlign.Center)
        }
      } else if (this.step.kind === 'qrcode') {
        Column({ space: 12 }) {
          if ((this.step.qr_image ?? '').startsWith('data:image/')) {
            Image(this.step.qr_image).width(220).height(220).backgroundColor(Color.White).padding(10).borderRadius(10)
          } else {
            QRCode(this.step.qr_content ?? '').width(220).height(220).backgroundColor(Color.White).color(Color.Black)
              .padding(10).borderRadius(10)
          }
          Row({ space: 6 }) {
            if (this.step.status === 'scanned') {
              Icon({ d: Icons.success, iconSize: 18, color: theme.c.success })
            }
            Text(this.step.status === 'scanned' ? t('login.scanned') : t('login.scanHint'))
              .fontSize(Type.callout)
              .fontWeight(FontWeight.Medium)
              .fontColor(this.step.status === 'scanned' ? theme.c.success : theme.c.text)
          }
          Text(t('login.scanSameDevice')).fontSize(Type.caption).fontColor(theme.c.text3).textAlign(TextAlign.Center)
          if ((this.step.message ?? '').length > 0) {
            Text(this.step.message).fontSize(Type.footnote).fontColor(theme.c.text2).textAlign(TextAlign.Center)
          }
          if (this.remaining() >= 0) {
            Text(t('login.expiresIn', this.remaining())).fontSize(Type.caption).fontColor(theme.c.text3)
          }
        }
        .width('100%')
        .alignItems(HorizontalAlign.Center)
      } else if (this.step.kind === 'url') {
        Column({ space: 12 }) {
          Text(this.step.message ?? t('login.openURLHint')).fontSize(Type.subhead).fontColor(theme.c.text2)
          if ((this.step.user_code ?? '').length > 0) {
            Text(this.step.user_code)
              .fontSize(26)
              .fontFamily(Type.mono)
              .letterSpacing(4)
              .fontColor(theme.c.text)
              .padding({ left: 16, right: 16, top: 8, bottom: 8 })
              .borderRadius(10)
              .backgroundColor(theme.c.soft)
              .onClick(() => app.copy(this.step?.user_code ?? ''))
          }
          if ((this.step.url ?? '').startsWith('https://')) {
            Row({ space: 10 }) {
              Btn({ label: t('login.openAuthPage'), kind: BtnKind.PRIMARY, icon: Icons.globe,
                onTap: () => app.openUrl(this.step?.url ?? '') })
              Btn({ label: t('login.copyURL'), icon: Icons.copy, onTap: () => app.copy(this.step?.url ?? '') })
            }
            Text(this.step.url).fontSize(Type.caption).fontFamily(Type.mono).fontColor(theme.c.text3).wordBreak(WordBreak.BREAK_ALL)
          }
          Row({ space: 8 }) {
            LoadingProgress().width(16).height(16).color(theme.c.text3)
            Text(t('login.waiting')).fontSize(Type.caption).fontColor(theme.c.text3)
          }
        }
        .width('100%')
        .alignItems(HorizontalAlign.Center)
      } else if (this.step.kind === 'input') {
        Column({ space: 16 }) {
          if ((this.step.message ?? '').length > 0) {
            Text(this.step.message).fontSize(Type.subhead).fontColor(theme.c.text2)
          }
          if ((this.step.url ?? '').startsWith('https://')) {
            // 授权码登录：先在系统浏览器里授权，再把页面给出的授权码粘贴到下面
            Row({ space: 10 }) {
              Btn({ label: t('login.openAuthPage'), kind: BtnKind.PRIMARY, icon: Icons.globe,
                onTap: () => app.openUrl(this.step?.url ?? '') })
              Btn({ label: t('login.copyURL'), icon: Icons.copy, small: true, onTap: () => app.copy(this.step?.url ?? '') })
            }
          }
          FieldsForm({
            fields: this.step.fields ?? [],
            values: this.inputs,
            hideFromAuth: false,
            onChange: (k: string, v: string) => this.setInput(k, v)
          })
          Btn({ label: t('common.continue'), kind: BtnKind.PRIMARY, block: true, busy: this.busy, onTap: () => this.submitInputs() })
        }
        .width('100%')
        .padding(16)
        .borderRadius(12)
        .backgroundColor(theme.c.surface)
      } else if (this.step.kind === 'webview') {
        Column({ space: 14 }) {
          Icon({ d: Icons.globe, iconSize: 40, color: theme.c.accent, weight: 1.4 })
          Text(t('login.webviewIntro')).fontSize(Type.subhead).fontColor(theme.c.text2).textAlign(TextAlign.Center)
          if (this.busy) {
            LoadingProgress().width(24).height(24).color(theme.c.text3)
          } else if (this.pending !== null) {
            Btn({ label: t('login.resubmit'), kind: BtnKind.PRIMARY, onTap: () => {
              if (this.pending !== null) {
                this.submitWeb(this.pending);
              }
            } })
            Btn({ label: t('login.openAgain'), onTap: () => {
              this.webOpen = true;
            } })
          } else {
            Btn({ label: t('login.openPage'), kind: BtnKind.PRIMARY, icon: Icons.globe, onTap: () => {
              this.webOpen = true;
            } })
          }
        }
        .width('100%')
        .alignItems(HorizontalAlign.Center)
        .padding({ top: 24 })
      } else if (this.step.kind === 'done') {
        Column({ space: 10 }) {
          Icon({ d: Icons.success, iconSize: 44, color: theme.c.success })
          Text(t('storages.loginOk')).fontSize(Type.callout).fontColor(theme.c.success)
        }
        .width('100%')
        .padding({ top: 40 })
      } else {
        Column({ space: 10 }) {
          Icon({ d: Icons.warning, iconSize: 40, color: theme.c.warning })
          Text(this.step.kind === 'expired' ? t('login.expired') : (this.step.message ?? t('login.failed')))
            .fontSize(Type.callout)
            .fontColor(theme.c.text2)
            .textAlign(TextAlign.Center)
        }
        .width('100%')
        .padding({ top: 40 })
      }
    }
    .width('100%')
  }

  @Builder
  footer() {
    Row({ space: 10 }) {
      Blank()
      Btn({ label: t('common.cancel'), onTap: () => this.onClose() })
      if (this.err.length > 0 || this.step === null || this.step.kind === 'expired' || this.step.kind === 'failed' ||
        this.step.kind === 'qrcode') {
        Btn({ label: this.step !== null && this.step.kind === 'qrcode' ? t('login.refreshQR') : t('login.restart'), icon: Icons.refresh,
          onTap: () => this.start() })
      }
    }
    .width('100%')
    .padding({ left: 16, right: 16, top: 10, bottom: 14 })
    .border({ width: { top: 0.5 }, color: theme.c.border })
    .backgroundColor(theme.c.background)
  }

  build() {
    Stack() {
      SheetFrame({
        title: this.title.length > 0 ? this.title : t('storages.login'),
        maxWidth: 460,
        onClose: () => this.onClose(),
        body: (): void => this.body(),
        footer: (): void => this.footer()
      })
      if (this.webOpen && this.step !== null && this.step.webview !== undefined) {
        WebLoginPage({
          spec: this.step.webview,
          expiresAt: this.step.expires_at ?? '',
          onResult: (inputs: WebViewInputs) => this.submitWeb(inputs),
          onCancel: () => {
            this.webOpen = false;
          }
        })
      }
    }
    .width('100%')
    .height('100%')
  }
}
