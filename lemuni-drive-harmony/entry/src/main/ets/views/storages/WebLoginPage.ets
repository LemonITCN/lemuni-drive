import { webview } from '@kit.ArkWeb';
import { hilog } from '@kit.PerformanceAnalysisKit';
import { t } from '../../core/I18n';
import { WebViewSpec } from '../../core/Types';
import { collect, cookiesSatisfied, cookieURLs, deadline, hostOf, isHttps, parseCookieHeader, scriptResult, WebCookie,
  WebViewInputs, webURL } from '../../core/WebLogin';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { IconBtn } from '../../components/Controls';

const TAG = 'LemuniDrive';

/**
 * 内嵌官方登录页（docs/drivers.md §3.2，鸿蒙用 ArkWeb）。
 * - 会话隔离：Web 组件开 incognitoMode（无痕，不持久化），开始前与结束后都 clearAllCookiesSync(true)；
 * - 用户在官方页面里用任意方式登录，人机验证由用户自己完成；程序不注入脚本、不自动填写或点击，
 *   只执行步骤给的只读 success_js 判定是否成功；
 * - 每次页面加载完成后、以及每 1 秒检查一次：按 cookie_urls 读 Cookie（fetchCookieSync，含 HttpOnly 需真机确认）；
 * - 成功后依次打开 after_urls 拿补充 Cookie，再只收集 cookie_domains 内的 Cookie 交给内核；
 * - 顶部显示当前地址的域名与 HTTPS 状态，让用户确认是官方页面；
 * - 第三方登录（微信 / QQ / 支付宝……）的跳转与 window.open 在同一个视图里打开，并允许第三方 Cookie；
 * - 凭据只在内存里交给内核，不写日志、不落盘。
 */
@ComponentV2
export struct WebLoginPage {
  @Param @Require spec: WebViewSpec;
  @Param expiresAt: string = '';
  @Event onResult: (inputs: WebViewInputs) => void = () => {};
  @Event onCancel: () => void = () => {};
  @Local url: string = '';
  @Local progress: number = 0;
  @Local finishing: boolean = false;
  private controller: webview.WebviewController = new webview.WebviewController();
  private timer: number = -1;
  private checking: boolean = false;
  private done: boolean = false;
  private until: number = 0;
  private pageEndWaiter: (() => void) | null = null;

  aboutToAppear(): void {
    this.url = webURL(this.spec.url);
    this.until = deadline(this.spec, this.expiresAt, Date.now());
    try {
      webview.WebCookieManager.clearAllCookiesSync(true);
      webview.WebCookieManager.putAcceptCookieEnabled(true);
      webview.WebCookieManager.putAcceptThirdPartyCookieEnabled(true);
    } catch (e) {
      hilog.warn(0x4c44, TAG, 'cookie manager setup failed');
    }
    this.timer = setInterval(() => {
      if (Date.now() > this.until) {
        this.close();
        return;
      }
      this.check();
    }, 1000);
  }

  aboutToDisappear(): void {
    this.stopTimer();
    try {
      webview.WebCookieManager.clearAllCookiesSync(true);
    } catch (e) {
      hilog.warn(0x4c44, TAG, 'clear cookies failed');
    }
  }

  private stopTimer(): void {
    if (this.timer >= 0) {
      clearInterval(this.timer);
      this.timer = -1;
    }
  }

  private close(): void {
    this.stopTimer();
    this.done = true;
    this.onCancel();
  }

  /** 读取全部相关地址的 Cookie（无痕会话）。 */
  private readCookies(): WebCookie[] {
    const out: WebCookie[] = [];
    const urls = cookieURLs(this.spec);
    const cur = webURL(this.currentURL());
    if (cur.length > 0 && !urls.includes(cur)) {
      urls.push(cur);
    }
    urls.forEach((u: string) => {
      try {
        const s = webview.WebCookieManager.fetchCookieSync(u, true);
        parseCookieHeader(s, u).forEach((c: WebCookie) => out.push(c));
      } catch (e) {
        // 这个地址读不到 Cookie：跳过
      }
    });
    return out;
  }

  private currentURL(): string {
    try {
      return this.controller.getUrl();
    } catch (e) {
      return this.url;
    }
  }

  private runScript(js: string): Promise<string> {
    return new Promise<string>((resolve) => {
      try {
        this.controller.runJavaScriptExt(js).then((r: webview.JsMessageExt) => {
          try {
            resolve(r.getType() === webview.JsMessageType.STRING ? scriptResult(r.getString()) : '');
          } catch (e) {
            resolve('');
          }
        }).catch(() => resolve(''));
      } catch (e) {
        resolve('');
      }
    });
  }

  private waitPageEnd(ms: number): Promise<void> {
    return new Promise<void>((resolve) => {
      const tm = setTimeout(() => {
        this.pageEndWaiter = null;
        resolve();
      }, ms);
      this.pageEndWaiter = () => {
        clearTimeout(tm);
        this.pageEndWaiter = null;
        resolve();
      };
    });
  }

  /** 判定是否登录成功；成功则打开 after_urls 后收集凭据交给上层。 */
  private async check(): Promise<void> {
    if (this.checking || this.done) {
      return;
    }
    this.checking = true;
    try {
      let ok = cookiesSatisfied(this.spec.success_cookies, this.readCookies());
      let result = '';
      const js = (this.spec.success_js ?? '').trim();
      if (js.length > 0) {
        result = await this.runScript(js);
        ok = ok || result.length > 0;
      }
      if (!ok || this.done) {
        return;
      }
      this.done = true;
      this.finishing = true;
      this.stopTimer();
      const after = (this.spec.after_urls ?? []).map((u: string) => webURL(u)).filter((u: string) => u.length > 0);
      for (let i = 0; i < after.length; i++) {
        try {
          this.controller.loadUrl(after[i]);
          await this.waitPageEnd(15000);
        } catch (e) {
          hilog.warn(0x4c44, TAG, 'after_url load failed');
        }
      }
      const inputs = new WebViewInputs();
      inputs.webview_cookies = collect(this.readCookies(), this.spec.cookie_domains);
      inputs.webview_result = result;
      inputs.webview_url = this.currentURL();
      this.onResult(inputs);
    } finally {
      this.checking = false;
    }
  }

  build() {
    Column() {
      Row({ space: 6 }) {
        IconBtn({ icon: Icons.close, label: t('common.close'), onTap: () => this.close() })
        Icon({ d: isHttps(this.url) ? Icons.lock : Icons.unlock, iconSize: 15,
          color: isHttps(this.url) ? theme.c.success : theme.c.danger, weight: 2 })
        Column({ space: 1 }) {
          Text(hostOf(this.url))
            .fontSize(Type.subhead)
            .fontWeight(FontWeight.Medium)
            .fontColor(theme.c.text)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
          Text(this.finishing ? t('web.finishing') : (isHttps(this.url) ? t('web.secure') : t('web.insecure')))
            .fontSize(Type.caption)
            .fontColor(isHttps(this.url) || this.finishing ? theme.c.text3 : theme.c.danger)
            .maxLines(1)
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
        IconBtn({ icon: Icons.refresh, label: t('common.refresh'), onTap: () => {
          try {
            this.controller.refresh();
          } catch (e) {
            hilog.warn(0x4c44, TAG, 'refresh failed');
          }
        } })
      }
      .width('100%')
      .height(52)
      .padding({ left: 6, right: 6 })
      .backgroundColor(theme.c.surface)
      if (this.progress > 0 && this.progress < 100) {
        Progress({ value: this.progress, total: 100, type: ProgressType.Linear })
          .color(theme.c.accent)
          .style({ strokeWidth: 2 })
          .width('100%')
          .height(2)
      } else {
        Divider().strokeWidth(0.5).color(theme.c.border)
      }
      Stack() {
        Web({ src: this.url, controller: this.controller, incognitoMode: true })
          .javaScriptAccess(true)
          .domStorageAccess(true)
          .fileAccess(false)
          .geolocationAccess(false)
          .mixedMode(MixedMode.None)
          .multiWindowAccess(false)
          .allowWindowOpenMethod(true)
          .onControllerAttached(() => {
            const ua = (this.spec.user_agent ?? '').trim();
            if (ua.length > 0) {
              try {
                this.controller.setCustomUserAgent(ua);
              } catch (e) {
                hilog.warn(0x4c44, TAG, 'set user agent failed');
              }
            }
          })
          .onPageBegin((ev: OnPageBeginEvent) => {
            this.url = ev.url;
          })
          .onPageEnd((ev: OnPageEndEvent) => {
            this.url = ev.url;
            if (this.pageEndWaiter !== null) {
              this.pageEndWaiter();
            }
            this.check();
          })
          .onProgressChange((ev: OnProgressChangeEvent) => {
            this.progress = ev.newProgress;
          })
          .width('100%')
          .height('100%')
        if (this.finishing) {
          Column({ space: 12 }) {
            LoadingProgress().width(32).height(32).color(theme.c.text3)
            Text(t('web.finishing')).fontSize(Type.footnote).fontColor(theme.c.text2)
          }
          .width('100%')
          .height('100%')
          .justifyContent(FlexAlign.Center)
          .backgroundColor(theme.c.background)
        }
      }
      .layoutWeight(1)
      .width('100%')
    }
    .width('100%')
    .height('100%')
    .backgroundColor(theme.c.background)
  }
}
