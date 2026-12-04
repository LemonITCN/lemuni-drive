// 设计令牌（docs/design.md §1，七端同一套取值），界面只从这里取颜色。
// 外观（跟随系统 / 浅色 / 深色）、强调色（五种 + 跟随系统）、密度（舒适 / 紧凑）由用户在「设置 → 外观」里选（§5）。

export class Colors {
  dark: boolean = false;
  /** 窗口外 / 页面底色（bg） */
  background: string = '#EEF1EE';
  /** 主窗口底色（win） */
  win: string = '#F8FAF8';
  /** 侧栏（side） */
  side: string = '#F1F4F1';
  /** 内容区、卡片（surface） */
  surface: string = '#FFFFFF';
  /** 次级底色：悬停、搜索框、缩略图底（surface-2） */
  soft: string = '#F4F7F4';
  /** 分隔线、卡片描边（line） */
  border: string = '#E1E7E1';
  borderStrong: string = '#CDD6CE';
  text: string = '#17201A';
  text2: string = '#5C685F';
  text3: string = '#8B968E';
  accent: string = '#2F9E57';
  accentSoft: string = '#E3F3E8';
  accentInk: string = '#1F7A40';
  onAccent: string = '#FFFFFF';
  /** 选中底色（= accent-soft） */
  selected: string = '#E3F3E8';
  pressed: string = '#1417201A';
  scrim: string = '#61101010';
  warning: string = '#C27A12';
  warnSoft: string = '#FBF0DD';
  danger: string = '#C8463C';
  dangerSoft: string = '#1AC8463C';
  success: string = '#2F9E57';
  shadow: string = '#1A0F1311';
  shadowStrong: string = '#260F1311';
  /** 文件夹图形（随强调色） */
  folder: string = '#2F9E57';
  /** 列表斑马纹 */
  zebra: string = '#06000000';
}

/** 一套强调色：浅色与深色下各三个值（accent / accent-soft / accent-ink）。 */
export class AccentSet {
  key: string;
  light: string[];
  dark: string[];

  constructor(key: string, light: string[], dark: string[]) {
    this.key = key;
    this.light = light;
    this.dark = dark;
  }
}

/** 用户可选的强调色（§5）：柠檬绿（默认）、海蓝、靛紫、珊瑚橙、石墨；每套在深浅色下都按可读性挑过。 */
export const ACCENTS: AccentSet[] = [
  new AccentSet('lemon', ['#2F9E57', '#E3F3E8', '#1F7A40'], ['#4CC277', '#1D3325', '#7FDCA0']),
  new AccentSet('ocean', ['#2A6FD6', '#E3EDFB', '#1B4FA3'], ['#5B9AF5', '#1A2A45', '#9DC2FA']),
  new AccentSet('indigo', ['#6A4FD8', '#ECE8FB', '#4C35AE'], ['#9A87F2', '#29244A', '#C6BBF8']),
  new AccentSet('coral', ['#D9603A', '#FBEAE3', '#A8452A'], ['#F08A63', '#40261C', '#F6B8A0']),
  new AccentSet('graphite', ['#4A5551', '#E8ECE9', '#2E3633'], ['#AAB5AF', '#2A302D', '#D6DED9']),
];

/** 跟随系统强调色的键。 */
export const ACCENT_SYSTEM: string = 'system';

function hex2(n: number): string {
  const v = Math.max(0, Math.min(255, Math.round(n)));
  return (v < 16 ? '0' : '') + v.toString(16).toUpperCase();
}

function parseRgb(c: string): number[] {
  const s = c.replace('#', '');
  const h = s.length === 8 ? s.substring(2) : s;
  return [parseInt(h.substring(0, 2), 16), parseInt(h.substring(2, 4), 16), parseInt(h.substring(4, 6), 16)];
}

/** 两色按比例混合（t 为 b 的占比）。 */
export function mix(a: string, b: string, t: number): string {
  const x = parseRgb(a);
  const y = parseRgb(b);
  return '#' + hex2(x[0] + (y[0] - x[0]) * t) + hex2(x[1] + (y[1] - x[1]) * t) + hex2(x[2] + (y[2] - x[2]) * t);
}

/** 相对亮度（WCAG）。 */
export function luminance(c: string): number {
  const v = parseRgb(c).map((n: number) => {
    const s = n / 255;
    return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
  });
  return 0.2126 * v[0] + 0.7152 * v[1] + 0.0722 * v[2];
}

/** 对比度（1–21）。 */
export function contrast(a: string, b: string): number {
  const x = luminance(a);
  const y = luminance(b);
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
}

/** 由系统强调色推出一套 accent / soft / ink（浅色下 ink 加深，深色下 ink 提亮）。 */
export function deriveAccent(base: string, dark: boolean): string[] {
  if (dark) {
    const a = luminance(base) < 0.18 ? mix(base, '#FFFFFF', 0.3) : base;
    return [a, mix('#1C221E', a, 0.2), mix(a, '#FFFFFF', 0.4)];
  }
  const a = luminance(base) > 0.35 ? mix(base, '#000000', 0.25) : base;
  return [a, mix('#FFFFFF', a, 0.13), mix(a, '#000000', 0.3)];
}

/** 按外观与强调色生成一套颜色。 */
export function buildColors(dark: boolean, accent: string, systemAccent: string): Colors {
  const c = new Colors();
  if (dark) {
    c.dark = true;
    c.background = '#0F1311';
    c.win = '#161B18';
    c.side = '#131815';
    c.surface = '#1C221E';
    c.soft = '#212823';
    c.border = '#2A322D';
    c.borderStrong = '#38423C';
    c.text = '#E8EEE9';
    c.text2 = '#A3ADA6';
    c.text3 = '#6F7A72';
    c.onAccent = '#0F1311';
    c.pressed = '#17FFFFFF';
    c.scrim = '#99000000';
    c.warning = '#E0A54A';
    c.warnSoft = '#3A2E18';
    c.danger = '#E36B60';
    c.dangerSoft = '#2AE36B60';
    c.success = '#4CC277';
    c.shadow = '#59000000';
    c.shadowStrong = '#80000000';
    c.zebra = '#08FFFFFF';
  }
  let set: string[] = dark ? ACCENTS[0].dark : ACCENTS[0].light;
  if (accent === ACCENT_SYSTEM && systemAccent.length > 0) {
    set = deriveAccent(systemAccent, dark);
  } else {
    for (let i = 0; i < ACCENTS.length; i++) {
      if (ACCENTS[i].key === accent) {
        set = dark ? ACCENTS[i].dark : ACCENTS[i].light;
      }
    }
  }
  c.accent = set[0];
  c.accentSoft = set[1];
  c.accentInk = set[2];
  c.selected = set[1];
  c.folder = set[0];
  // 浅色下强调色上写白字，深色下强调色较亮，写深色字
  c.onAccent = contrast(set[0], '#FFFFFF') >= 3 ? '#FFFFFF' : '#0F1311';
  return c;
}

/** 当前外观。读 theme.c 的界面在外观、强调色、密度变化时自动重画。 */
@ObservedV2
export class ThemeState {
  /** 系统是否深色（EntryAbility 在配置变化时更新） */
  @Trace systemDark: boolean = false;
  /** system / light / dark */
  @Trace mode: string = 'system';
  @Trace accent: string = 'lemon';
  /** 系统强调色（读不到时为空，「跟随系统」退回柠檬绿） */
  @Trace systemAccent: string = '';
  /** 紧凑密度 */
  @Trace compact: boolean = false;
  private cacheKey: string = '';
  private cached: Colors = new Colors();

  get dark(): boolean {
    if (this.mode === 'dark') {
      return true;
    }
    if (this.mode === 'light') {
      return false;
    }
    return this.systemDark;
  }

  get c(): Colors {
    const key = (this.dark ? 'd' : 'l') + ':' + this.accent + ':' + this.systemAccent;
    if (key !== this.cacheKey) {
      this.cached = buildColors(this.dark, this.accent, this.systemAccent);
      this.cacheKey = key;
    }
    return this.cached;
  }
}

export const theme: ThemeState = new ThemeState();

/** 字号（fp）：正文 13–14，标题 15–22（§1）。 */
export class Type {
  static readonly title: number = 22;
  static readonly headline: number = 17;
  static readonly body: number = 15;
  static readonly callout: number = 14;
  static readonly subhead: number = 14;
  static readonly footnote: number = 13;
  static readonly caption: number = 12;
  static readonly mono: string = 'monospace';
}

/** 屏幕密度（1vp 等于几 px）：矢量图标的路径坐标按 px 算，要用它换算。 */
export class Density {
  static value: number = 1;
}

/** 版式尺寸（vp）：圆角窗口 16、卡片 12、按钮 8、胶囊 999；间距取 4 的倍数。 */
export class Metrics {
  static readonly gutter: number = 16;
  static readonly radius: number = 12;
  static readonly radiusWindow: number = 16;
  static readonly radiusSmall: number = 8;
  static readonly rowHeight: number = 56;
  static readonly sidebarWidth: number = 248;
  static readonly tabBarHeight: number = 56;
  static readonly cardMin: number = 96;
  static readonly cardMax: number = 240;
}

/** 列表行高随密度（§5）。 */
export function listRowHeight(): number {
  return theme.compact ? 34 : 44;
}
