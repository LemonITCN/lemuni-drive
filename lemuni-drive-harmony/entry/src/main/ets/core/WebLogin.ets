import { url } from '@kit.ArkTS';
import { CookieRule, WebViewSpec } from './Types';

/**
 * 内嵌官方登录页（AuthStep kind=webview，docs/drivers.md §3.2）的纯逻辑：解析步骤、判定成功、读出并筛选 Cookie、
 * 生成 /login/poll 的 inputs。浏览器部分（ArkWeb）在 views/storages/WebLoginPage.ets。
 *
 * ArkWeb 只能按地址读 Cookie（WebCookieManager.fetchCookieSync(url, incognito)，得到 "a=1; b=2"，
 * 没有 domain、path 等属性），所以同安卓：按 cookie_urls 逐个读，每条的 domain 填该地址的主机名；
 * cookie_urls 为空时按 cookie_domains 与 success_cookies 的域名拼出 https://<域名>/ 来读。
 *
 * 凭据（Cookie 值）只在内存里交给内核，不写日志、不落盘。
 */

export class WebCookie {
  name: string;
  value: string;
  domain: string;
  path: string = '/';
  secure: boolean = true;

  constructor(name: string, value: string, domain: string, secure: boolean) {
    this.name = name;
    this.value = value;
    this.domain = domain;
    this.secure = secure;
  }
}

/** POST …/login/poll 的 inputs（webview_cookies 直接放数组，接口层转成 JSON 文本）。 */
export class WebViewInputs {
  webview_cookies: WebCookie[] = [];
  webview_result: string = '';
  webview_url: string = '';
}

export class WebViewPoll {
  session: string;
  inputs: WebViewInputs;

  constructor(session: string, inputs: WebViewInputs) {
    this.session = session;
    this.inputs = inputs;
  }
}

/** 只接受 http / https 地址。 */
export function webURL(s: string | undefined): string {
  if (s === undefined) {
    return '';
  }
  const v = s.trim();
  if (!/^https?:\/\/[^\s\/]+/i.test(v)) {
    return '';
  }
  return v;
}

export function hostOf(s: string): string {
  try {
    return url.URL.parseURL(s).hostname;
  } catch (e) {
    const m = /^[a-z]+:\/\/([^\/:?#]+)/i.exec(s);
    return m !== null ? m[1] : '';
  }
}

export function isHttps(s: string): boolean {
  return s.toLowerCase().startsWith('https://');
}

function normDomain(s: string): string {
  let d = s.trim().toLowerCase();
  while (d.startsWith('.')) {
    d = d.substring(1);
  }
  return d;
}

/** Cookie 的 domain 是否属于 want 或其子域名（同内核 vfs.CookieDomainMatch）。 */
export function domainMatches(cookieDomain: string, want: string): boolean {
  const d = normDomain(cookieDomain);
  const w = normDomain(want);
  if (d.length === 0 || w.length === 0) {
    return false;
  }
  return d === w || d.endsWith('.' + w);
}

/** 步骤是否可用：有地址，且至少有一种成功判定方式。 */
export function specValid(w: WebViewSpec | undefined): boolean {
  if (w === undefined) {
    return false;
  }
  const hasRule = (w.success_cookies !== undefined && w.success_cookies.length > 0) ||
    (w.success_js !== undefined && w.success_js.trim().length > 0);
  return webURL(w.url).length > 0 && hasRule;
}

/** 登录页最晚什么时候关闭（毫秒时间戳）：timeout_sec 与 expires_at 取较早者；都没有时 15 分钟。 */
export function deadline(w: WebViewSpec, expiresAt: string | undefined, start: number): number {
  const sec = w.timeout_sec !== undefined && w.timeout_sec > 0 ? w.timeout_sec : 15 * 60;
  let d = start + sec * 1000;
  if (expiresAt !== undefined && expiresAt.length > 0) {
    const e = new Date(expiresAt).getTime();
    if (!Number.isNaN(e) && e < d) {
      d = e;
    }
  }
  return d;
}

/** 要读 Cookie 的地址：cookie_urls；为空时按 cookie_domains 与 success_cookies 的域名拼出。 */
export function cookieURLs(w: WebViewSpec): string[] {
  const out: string[] = [];
  const add = (u: string): void => {
    const v = webURL(u);
    if (v.length > 0 && !out.includes(v)) {
      out.push(v);
    }
  };
  (w.cookie_urls ?? []).forEach((u: string) => add(u));
  if (out.length === 0) {
    (w.cookie_domains ?? []).forEach((d: string) => add('https://' + normDomain(d) + '/'));
  }
  (w.success_cookies ?? []).forEach((r: CookieRule) => {
    const d = normDomain(r.domain);
    // 已经有同域名（或子域名）的地址就不再加
    let covered = false;
    for (let i = 0; i < out.length; i++) {
      if (domainMatches(hostOf(out[i]), d)) {
        covered = true;
        break;
      }
    }
    if (!covered && d.length > 0) {
      add('https://' + d + '/');
    }
  });
  return out;
}

/** 解析 "a=1; b=2" 为 Cookie（domain 填读取地址的主机名）。名字或值含非法字符的丢弃。 */
export function parseCookieHeader(header: string, fromURL: string): WebCookie[] {
  const host = hostOf(fromURL);
  const secure = isHttps(fromURL);
  const out: WebCookie[] = [];
  if (host.length === 0) {
    return out;
  }
  header.split(';').forEach((part: string) => {
    const s = part.trim();
    const i = s.indexOf('=');
    if (i <= 0) {
      return;
    }
    const name = s.substring(0, i).trim();
    const value = s.substring(i + 1).trim();
    if (name.length === 0 || /[\s;,=]/.test(name) || /[\s;,]/.test(value)) {
      return;
    }
    out.push(new WebCookie(name, value, host, secure));
  });
  return out;
}

/** success_cookies 是否全部出现且值非空。没有 Cookie 判定条件时为 false。 */
export function cookiesSatisfied(rules: CookieRule[] | undefined, cookies: WebCookie[]): boolean {
  if (rules === undefined || rules.length === 0) {
    return false;
  }
  return rules.every((r: CookieRule) => cookies.some((c: WebCookie) =>
  c.name === r.name && c.value.length > 0 && domainMatches(c.domain, r.domain)));
}

/** 只保留 cookie_domains 内的 Cookie；同名同域的只留最后一条。cookie_domains 为空时不提交 Cookie。 */
export function collect(cookies: WebCookie[], domains: string[] | undefined): WebCookie[] {
  if (domains === undefined || domains.length === 0) {
    return [];
  }
  const out: WebCookie[] = [];
  const index: Map<string, number> = new Map();
  cookies.forEach((c: WebCookie) => {
    if (c.name.length === 0 || !domains.some((d: string) => domainMatches(c.domain, d))) {
      return;
    }
    const key = c.name + '\u0000' + c.domain.toLowerCase();
    const at = index.get(key);
    if (at !== undefined) {
      out[at] = c;
    } else {
      index.set(key, out.length);
      out.push(c);
    }
  });
  return out;
}

/** success_js 的返回值：只认非空字符串。 */
export function scriptResult(v: string | undefined | null): string {
  if (v === undefined || v === null) {
    return '';
  }
  const s = v.trim();
  if (s === 'null' || s === 'undefined') {
    return '';
  }
  return s;
}
