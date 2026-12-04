// 颜色与字号：与 Web 界面（lemuni-drive-web/src/styles/tokens.css）同一套取值，界面只从这里取颜色。
// 深浅色跟随系统（EntryAbility 在系统配置变化时更新 theme.dark）。

export class Colors {
  dark: boolean = false;
  accent: string = '#2F6FDE';
  accentSoft: string = '#1F2F6FDE';
  onAccent: string = '#FFFFFF';
  /** 页面底色 */
  background: string = '#F4F4F2';
  /** 卡片、列表、侧栏 */
  surface: string = '#FFFFFF';
  /** 卡片内的次级底色（输入框、代码块） */
  soft: string = '#F2F1EE';
  pressed: string = '#14373530';
  selected: string = '#1A2F6FDE';
  text: string = '#2B2B2A';
  text2: string = '#64635F';
  text3: string = '#9A9994';
  border: string = '#1A37352F';
  borderStrong: string = '#2E37352F';
  scrim: string = '#61101010';
  danger: string = '#D44C47';
  dangerSoft: string = '#1AD44C47';
  success: string = '#2F8A5B';
  warning: string = '#C27C0E';
  shadow: string = '#1F0F0F0F';
  folder: string = '#4B83E0';
}

function lightColors(): Colors {
  return new Colors();
}

function darkColors(): Colors {
  const c = new Colors();
  c.dark = true;
  c.accent = '#4C8BF0';
  c.accentSoft = '#2E4C8BF0';
  c.onAccent = '#FFFFFF';
  c.background = '#111111';
  c.surface = '#1E1E1E';
  c.soft = '#272727';
  c.pressed = '#17FFFFFF';
  c.selected = '#2E4C8BF0';
  c.text = '#E6E6E3';
  c.text2 = '#A3A29E';
  c.text3 = '#73726E';
  c.border = '#17FFFFFF';
  c.borderStrong = '#29FFFFFF';
  c.scrim = '#8C000000';
  c.danger = '#E66A64';
  c.dangerSoft = '#24E66A64';
  c.success = '#4FB37F';
  c.warning = '#E0A53A';
  c.shadow = '#66000000';
  c.folder = '#6A9FF3';
  return c;
}

const LIGHT: Colors = lightColors();
const DARK: Colors = darkColors();

/** 当前外观。读 theme.c 的界面在深浅色变化时自动重画。 */
@ObservedV2
export class ThemeState {
  @Trace dark: boolean = false;

  get c(): Colors {
    return this.dark ? DARK : LIGHT;
  }
}

export const theme: ThemeState = new ThemeState();

/** 字号（fp）。 */
export class Type {
  static readonly title: number = 22;
  static readonly headline: number = 17;
  static readonly body: number = 16;
  static readonly callout: number = 15;
  static readonly subhead: number = 14;
  static readonly footnote: number = 13;
  static readonly caption: number = 12;
  static readonly mono: string = 'monospace';
}

/** 屏幕密度（1vp 等于几 px）：矢量图标的路径坐标按 px 算，要用它换算。 */
export class Density {
  static value: number = 1;
}

/** 版式尺寸（vp）。 */
export class Metrics {
  static readonly gutter: number = 16;
  static readonly radius: number = 12;
  static readonly rowHeight: number = 56;
  static readonly sidebarWidth: number = 248;
  static readonly tabBarHeight: number = 56;
}
