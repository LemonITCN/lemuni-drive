import { theme, Type, Metrics } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from './Icon';

/** 按钮样式。 */
export class BtnKind {
  static readonly PRIMARY: string = 'primary';
  static readonly SECONDARY: string = 'secondary';
  static readonly DANGER: string = 'danger';
  static readonly PLAIN: string = 'plain';
}

@ComponentV2
export struct Btn {
  @Param @Require label: string;
  @Param kind: string = BtnKind.SECONDARY;
  @Param icon: string = '';
  @Param busy: boolean = false;
  @Param disabled: boolean = false;
  @Param small: boolean = false;
  @Param block: boolean = false;
  @Event onTap: () => void = () => {};

  private bg(): ResourceColor {
    const c = theme.c;
    if (this.kind === BtnKind.PRIMARY) {
      return c.accent;
    }
    if (this.kind === BtnKind.DANGER) {
      return c.danger;
    }
    if (this.kind === BtnKind.PLAIN) {
      return Color.Transparent;
    }
    return c.soft;
  }

  private fg(): ResourceColor {
    const c = theme.c;
    if (this.kind === BtnKind.PRIMARY || this.kind === BtnKind.DANGER) {
      return c.onAccent;
    }
    if (this.kind === BtnKind.PLAIN) {
      return c.accent;
    }
    return c.text;
  }

  build() {
    Row({ space: 6 }) {
      if (this.busy) {
        LoadingProgress().width(16).height(16).color(this.fg())
      } else if (this.icon.length > 0) {
        Icon({ d: this.icon, iconSize: this.small ? 15 : 17, color: this.fg(), weight: 1.9 })
      }
      Text(this.label)
        .fontSize(this.small ? Type.footnote : Type.callout)
        .fontWeight(FontWeight.Medium)
        .fontColor(this.fg())
        .maxLines(1)
    }
    .justifyContent(FlexAlign.Center)
    .height(this.small ? 32 : 40)
    .padding({ left: this.small ? 12 : 16, right: this.small ? 12 : 16 })
    .borderRadius(8)
    .backgroundColor(this.bg())
    .width(this.block ? '100%' : undefined)
    .opacity(this.disabled ? 0.45 : 1)
    .enabled(!this.disabled && !this.busy)
    .stateStyles({
      pressed: { .opacity(0.75) }
    })
    .onClick(() => this.onTap())
  }
}

/** 只有图标的按钮（工具栏）。 */
@ComponentV2
export struct IconBtn {
  @Param @Require icon: string;
  @Param fillIcon: string = '';
  @Param color: ResourceColor | undefined = undefined;
  @Param disabled: boolean = false;
  @Param active: boolean = false;
  @Param label: string = '';
  @Event onTap: () => void = () => {};

  build() {
    Stack() {
      Icon({ d: this.icon, fillD: this.fillIcon, iconSize: 19, color: this.color ?? (this.active ? theme.c.accentInk : theme.c.text2) })
    }
    .width(36)
    .height(36)
    .borderRadius(8)
    .backgroundColor(this.active ? theme.c.accentSoft : Color.Transparent)
    .opacity(this.disabled ? 0.35 : 1)
    .enabled(!this.disabled)
    .accessibilityText(this.label)
    .stateStyles({
      pressed: { .backgroundColor(theme.c.pressed) }
    })
    .onClick(() => this.onTap())
  }
}

/** 页面标题栏：返回、标题（可带副标题）、右侧操作。 */
@ComponentV2
export struct PageHeader {
  @Param @Require title: string;
  @Param subtitle: string = '';
  @Param showBack: boolean = false;
  @Event onBack: () => void = () => {};
  @BuilderParam actions: () => void = emptyBuilder;

  build() {
    Row({ space: 4 }) {
      if (this.showBack) {
        IconBtn({ icon: Icons.chevronLeft, label: 'back', onTap: () => this.onBack() })
      }
      Column({ space: 1 }) {
        Text(this.title)
          .fontSize(Type.title)
          .fontWeight(FontWeight.Bold)
          .fontColor(theme.c.text)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
        if (this.subtitle.length > 0) {
          Text(this.subtitle)
            .fontSize(Type.caption)
            .fontColor(theme.c.text3)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
        }
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
      .padding({ left: this.showBack ? 0 : 4 })
      Row({ space: 2 }) {
        this.actions()
      }
    }
    .width('100%')
    .height(56)
    .padding({ left: 12, right: 8 })
  }
}

@Builder
export function emptyBuilder() {
}

/** 分组小标题。 */
@ComponentV2
export struct SectionTitle {
  @Param @Require text: string;

  build() {
    Text(this.text)
      .fontSize(Type.footnote)
      .fontWeight(FontWeight.Medium)
      .fontColor(theme.c.text2)
      .padding({ left: 4, top: 18, bottom: 8 })
      .width('100%')
  }
}

/** 列表行：图标、标题、副标题、右侧文字或箭头。 */
@ComponentV2
export struct ListRow {
  @Param icon: string = '';
  @Param iconColor: ResourceColor | undefined = undefined;
  @Param @Require title: string;
  @Param subtitle: string = '';
  @Param trailing: string = '';
  @Param chevron: boolean = false;
  @Param danger: boolean = false;
  @Param badge: string = '';
  @Param badgeColor: ResourceColor | undefined = undefined;
  @Event onTap: (() => void) | undefined = undefined;
  @Event onMore: (() => void) | undefined = undefined;

  build() {
    Row({ space: 12 }) {
      if (this.icon.length > 0) {
        Icon({ d: this.icon, iconSize: 22, color: this.iconColor ?? (this.danger ? theme.c.danger : theme.c.text2) })
      }
      Column({ space: 2 }) {
        Row({ space: 6 }) {
          Text(this.title)
            .fontSize(Type.body)
            .fontColor(this.danger ? theme.c.danger : theme.c.text)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
            .flexShrink(1)
          if (this.badge.length > 0) {
            Badge2({ text: this.badge, color: this.badgeColor ?? theme.c.text3 })
          }
        }
        if (this.subtitle.length > 0) {
          Text(this.subtitle)
            .fontSize(Type.footnote)
            .fontColor(theme.c.text3)
            .maxLines(2)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
        }
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
      if (this.trailing.length > 0) {
        Text(this.trailing)
          .fontSize(Type.footnote)
          .fontColor(theme.c.text3)
          .maxLines(1)
      }
      if (this.onMore !== undefined) {
        IconBtn({ icon: '', fillIcon: Icons.moreVFill, color: theme.c.text2, label: 'more', onTap: () => {
          if (this.onMore !== undefined) {
            this.onMore();
          }
        } })
      }
      if (this.chevron) {
        Icon({ d: Icons.chevronRight, iconSize: 16, color: theme.c.text3, weight: 2 })
      }
    }
    .width('100%')
    .constraintSize({ minHeight: Metrics.rowHeight })
    .padding({ left: 16, right: this.onMore !== undefined ? 4 : 14, top: 8, bottom: 8 })
    .backgroundColor(theme.c.surface)
    .stateStyles({
      pressed: { .backgroundColor(theme.c.pressed) },
      normal: { .backgroundColor(theme.c.surface) }
    })
    .onClick(() => {
      if (this.onTap !== undefined) {
        this.onTap();
      }
    })
  }
}

/** 小徽标（状态）。 */
@ComponentV2
export struct Badge2 {
  @Param @Require text: string;
  @Param color: ResourceColor = '#888888';

  build() {
    Text(this.text)
      .fontSize(Type.caption)
      .fontColor(this.color)
      .padding({ left: 6, right: 6, top: 1, bottom: 1 })
      .borderRadius(6)
      .border({ width: 1, color: this.color })
      .maxLines(1)
  }
}

/** 空状态 / 错误状态（带重试）。 */
@ComponentV2
export struct EmptyState {
  @Param icon: string = Icons.inbox;
  @Param @Require title: string;
  @Param message: string = '';
  @Param action: string = '';
  @Param danger: boolean = false;
  @Event onAction: () => void = () => {};

  build() {
    Column({ space: 10 }) {
      Icon({ d: this.icon, iconSize: 40, color: this.danger ? theme.c.danger : theme.c.text3, weight: 1.4 })
      Text(this.title)
        .fontSize(Type.callout)
        .fontWeight(FontWeight.Medium)
        .fontColor(theme.c.text2)
        .textAlign(TextAlign.Center)
      if (this.message.length > 0) {
        Text(this.message)
          .fontSize(Type.footnote)
          .fontColor(theme.c.text3)
          .textAlign(TextAlign.Center)
          .maxLines(6)
      }
      if (this.action.length > 0) {
        Btn({ label: this.action, small: true, onTap: () => this.onAction() }).margin({ top: 6 })
      }
    }
    .width('100%')
    .padding(32)
    .justifyContent(FlexAlign.Center)
  }
}

/**
 * 字段说明的「i」：点一下弹出气泡显示说明，再点或点空白处关闭。没有说明时调用方不要放这个控件。
 */
@ComponentV2
export struct InfoTip {
  @Param @Require text: string;
  @Param title: string = '';
  @Local open: boolean = false;

  @Builder
  bubble() {
    Column({ space: 6 }) {
      if (this.title.length > 0) {
        Text(this.title).fontSize(Type.footnote).fontWeight(FontWeight.Medium).fontColor(theme.c.text)
      }
      Text(this.text).fontSize(Type.footnote).fontColor(theme.c.text2).lineHeight(19)
    }
    .alignItems(HorizontalAlign.Start)
    .padding({ left: 14, right: 14, top: 12, bottom: 12 })
    .constraintSize({ maxWidth: 320 })
  }

  build() {
    Stack() {
      Icon({ d: Icons.info, iconSize: 15, color: this.open ? theme.c.accent : theme.c.text3, weight: 1.8 })
    }
    .width(26)
    .height(26)
    .borderRadius(13)
    .accessibilityText(this.title.length > 0 ? this.title : 'info')
    .onClick(() => {
      this.open = !this.open;
    })
    .bindPopup(this.open, {
      builder: this.bubble,
      placement: Placement.Bottom,
      popupColor: theme.c.surface,
      backgroundBlurStyle: BlurStyle.NONE,
      enableArrow: true,
      autoCancel: true,
      radius: 12,
      shadow: { radius: 16, color: theme.c.shadow, offsetY: 4 },
      onStateChange: (e) => {
        if (!e.isVisible) {
          this.open = false;
        }
      }
    })
  }
}

/** 表单字段标签：名称、必填星号、有说明时的「i」。 */
@ComponentV2
export struct FieldLabel {
  @Param @Require label: string;
  @Param required: boolean = false;
  @Param help: string = '';

  build() {
    Row({ space: 2 }) {
      Text(this.label).fontSize(Type.footnote).fontColor(theme.c.text2).fontWeight(FontWeight.Medium).flexShrink(1)
      if (this.required) {
        Text('*').fontSize(Type.footnote).fontColor(theme.c.danger)
      }
      if (this.help.length > 0) {
        InfoTip({ text: this.help, title: this.label }).margin({ left: 2 })
      }
    }
    .height(26)
  }
}

/** 带标签的输入框（表单）。 */
@ComponentV2
export struct Field2 {
  @Param @Require label: string;
  @Param value: string = '';
  @Param placeholder: string = '';
  @Param password: boolean = false;
  @Param multiline: boolean = false;
  @Param mono: boolean = false;
  @Param help: string = '';
  @Param error: string = '';
  @Param required: boolean = false;
  @Param numeric: boolean = false;
  /** 说明放进标签旁的「i」气泡（不在输入框下面铺小字） */
  @Param tip: boolean = false;
  @Event onChange: (v: string) => void = () => {};

  build() {
    Column({ space: 6 }) {
      FieldLabel({ label: this.label, required: this.required, help: this.tip ? this.help : '' })
      if (this.multiline) {
        TextArea({ text: this.value, placeholder: this.placeholder })
          .fontSize(Type.callout)
          .fontColor(theme.c.text)
          .placeholderColor(theme.c.text3)
          .fontFamily(this.mono ? Type.mono : undefined)
          .backgroundColor(theme.c.soft)
          .borderRadius(10)
          .constraintSize({ minHeight: 88 })
          .onChange((v: string) => this.onChange(v))
      } else {
        TextInput({ text: this.value, placeholder: this.placeholder })
          .type(this.password ? InputType.Password : (this.numeric ? InputType.Number : InputType.Normal))
          .fontSize(Type.callout)
          .fontColor(theme.c.text)
          .placeholderColor(theme.c.text3)
          .fontFamily(this.mono ? Type.mono : undefined)
          .backgroundColor(theme.c.soft)
          .borderRadius(10)
          .height(42)
          .onChange((v: string) => this.onChange(v))
      }
      if (this.error.length > 0) {
        Text(this.error).fontSize(Type.caption).fontColor(theme.c.danger)
      } else if (!this.tip && this.help.length > 0) {
        Text(this.help).fontSize(Type.caption).fontColor(theme.c.text3).maxLines(6)
      }
    }
    .alignItems(HorizontalAlign.Start)
    .width('100%')
  }
}

/** 开关行。 */
@ComponentV2
export struct SwitchRow {
  @Param @Require label: string;
  @Param help: string = '';
  @Param value: boolean = false;
  @Param disabled: boolean = false;
  /** 说明放进标签旁的「i」气泡 */
  @Param tip: boolean = false;
  @Event onChange: (v: boolean) => void = () => {};

  build() {
    Row({ space: 12 }) {
      Column({ space: 2 }) {
        Row({ space: 4 }) {
          Text(this.label).fontSize(Type.callout).fontColor(theme.c.text).flexShrink(1)
          if (this.tip && this.help.length > 0) {
            InfoTip({ text: this.help, title: this.label })
          }
        }
        if (!this.tip && this.help.length > 0) {
          Text(this.help).fontSize(Type.caption).fontColor(theme.c.text3).maxLines(4)
        }
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
      Toggle({ type: ToggleType.Switch, isOn: this.value })
        .selectedColor(theme.c.accent)
        .enabled(!this.disabled)
        .onChange((v: boolean) => {
          if (v !== this.value) {
            this.onChange(v);
          }
        })
    }
    .width('100%')
    .constraintSize({ minHeight: 44 })
  }
}

export class SegOption {
  value: string;
  label: string;

  constructor(value: string, label: string) {
    this.value = value;
    this.label = label;
  }
}

/** 分段选择。 */
@ComponentV2
export struct Segmented {
  @Param @Require options: SegOption[];
  @Param selected: string = '';
  /** 置灰、不能选的项 */
  @Param disabled: string[] = [];
  @Event onSelect: (v: string) => void = () => {};

  build() {
    Row({ space: 2 }) {
      ForEach(this.options, (o: SegOption) => {
        Text(o.label)
          .fontSize(Type.footnote)
          .fontWeight(o.value === this.selected ? FontWeight.Medium : FontWeight.Normal)
          .fontColor(this.disabled.includes(o.value) ? theme.c.text3 :
            (o.value === this.selected ? theme.c.text : theme.c.text2))
          .opacity(this.disabled.includes(o.value) ? 0.6 : 1)
          .padding({ left: 12, right: 12 })
          .height(30)
          .borderRadius(7)
          .backgroundColor(o.value === this.selected ? theme.c.surface : Color.Transparent)
          .shadow(o.value === this.selected ? { radius: 2, color: theme.c.shadow, offsetY: 1 } : { radius: 0, color: Color.Transparent })
          .onClick(() => {
            if (!this.disabled.includes(o.value)) {
              this.onSelect(o.value);
            }
          })
      }, (o: SegOption) => o.value + (this.disabled.includes(o.value) ? ':x' : ''))
    }
    .padding(2)
    .borderRadius(9)
    .backgroundColor(theme.c.soft)
  }
}

/** 进度条。 */
@ComponentV2
export struct Bar {
  @Param value: number = 0;
  @Param color: ResourceColor | undefined = undefined;
  @Param indeterminate: boolean = false;

  build() {
    Progress({ value: this.value, total: 100, type: ProgressType.Linear })
      .color(this.color ?? theme.c.accent)
      .backgroundColor(theme.c.soft)
      .style({ strokeWidth: 4, enableSmoothEffect: true })
      .width('100%')
  }
}

/** 一段提示（信息 / 警告 / 错误）。 */
@ComponentV2
export struct Note {
  @Param @Require text: string;
  @Param tone: string = 'info';

  private color(): ResourceColor {
    if (this.tone === 'danger') {
      return theme.c.danger;
    }
    if (this.tone === 'warning') {
      return theme.c.warning;
    }
    if (this.tone === 'success') {
      return theme.c.success;
    }
    return theme.c.text2;
  }

  build() {
    Row({ space: 8 }) {
      Icon({ d: this.tone === 'info' ? Icons.info : Icons.warning, fillD: this.tone === 'info' ? Icons.infoFill : '', iconSize: 16, color: this.color() })
      Text(this.text).fontSize(Type.footnote).fontColor(this.color()).layoutWeight(1)
    }
    .alignItems(VerticalAlign.Top)
    .width('100%')
    .padding(10)
    .borderRadius(10)
    .backgroundColor(this.tone === 'danger' ? theme.c.dangerSoft : theme.c.soft)
  }
}

/** 多选标记：圆圈，选中时实心强调色加对勾。 */
@ComponentV2
export struct SelectMark {
  @Param on: boolean = false;
  @Param markSize: number = 20;

  build() {
    Stack() {
      if (this.on) {
        Icon({ d: Icons.check, iconSize: this.markSize * 0.7, color: theme.c.onAccent, weight: 2.6 })
      }
    }
    .width(this.markSize)
    .height(this.markSize)
    .borderRadius(this.markSize / 2)
    .backgroundColor(this.on ? theme.c.accent : Color.Transparent)
    .border({ width: this.on ? 0 : 1.5, color: theme.c.text3 })
  }
}
