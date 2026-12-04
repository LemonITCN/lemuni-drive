import { i18n } from '@kit.LocalizationKit';
import { ZH, EN } from './Strings';

/**
 * 界面文案（中英文）。语言设置：'' 跟随系统、'zh'、'en'。
 * 用 t('files.title') 取当前语言的文字，{0}、{1} 依次替换为参数；改语言后 lang 变化，读过文案的界面自动重画。
 */
@ObservedV2
export class I18nState {
  @Trace lang: string = 'zh';
  /** 用户选择：'' 跟随系统 */
  pref: string = '';

  apply(pref: string): void {
    this.pref = pref;
    this.lang = pref.length > 0 ? pref : systemLang();
  }

  /** 系统语言变了（跟随系统时才切）。 */
  systemChanged(): void {
    if (this.pref.length === 0) {
      this.lang = systemLang();
    }
  }
}

function systemLang(): string {
  try {
    const l = i18n.System.getSystemLanguage();
    return l.startsWith('zh') ? 'zh' : 'en';
  } catch (e) {
    return 'zh';
  }
}

export const i18nState: I18nState = new I18nState();

export function isZh(): boolean {
  return i18nState.lang === 'zh';
}

export function t(key: string, ...args: (string | number)[]): string {
  const table: Record<string, string> = i18nState.lang === 'zh' ? ZH : EN;
  let s: string | undefined = table[key];
  if (s === undefined) {
    // 服务端新增的状态、任务类型等没有文案时，显示键的最后一段（例如 status.offline → offline）
    s = ZH[key] ?? key.substring(key.lastIndexOf('.') + 1);
  }
  for (let i = 0; i < args.length; i++) {
    s = s.split('{' + i + '}').join(String(args[i]));
  }
  return s;
}

export function has(key: string): boolean {
  return ZH[key] !== undefined;
}

/** 驱动、字段等服务端给的中英文名：按当前语言取，英文缺失时回退中文。 */
export function pick(zh: string | undefined, en: string | undefined): string {
  if (isZh()) {
    return zh ?? en ?? '';
  }
  return (en !== undefined && en.length > 0) ? en : (zh ?? '');
}
