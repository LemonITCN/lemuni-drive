import { app } from '../../model/AppModel';
import { browser } from '../../model/Browser';
import { finishShareSave, openShare, shareHost, ShareOpenState } from '../../model/ShareOpen';
import { CONFLICTS, Check, ShareLinkRef, TreeRow } from '../../core/ShareTree';
import { formatFullTime, formatSize, fileIcon } from '../../core/Format';
import { isZh, t } from '../../core/I18n';
import { Entry } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Btn, BtnKind, Note, SegOption, Segmented } from '../../components/Controls';
import { SheetFrame } from '../../components/Sheet';
import { BrandSquare } from './Art';
import { DirPicker } from './DirPicker';

/** 第一批支持的网盘（不支持时的说明里列出）。 */
const SUPPORTED_ZH: string = '百度网盘、阿里云盘、夸克、UC 网盘、115、123 云盘、天翼云盘';
const SUPPORTED_EN: string = 'Baidu Netdisk, Aliyun Drive, Quark, UC Drive, 115, 123 Pan, Tianyi Cloud';

/** 已选数量与大小（目录没读完时大小写「至少」）。 */
export function selectionText(st: ShareOpenState): string {
  const s = st.sel;
  if (s.items === 0) {
    return t('shareOpen.noneSelected');
  }
  let size = '';
  if (s.exact) {
    size = formatSize(s.bytes);
  } else if (s.bytes > 0) {
    size = t('shareOpen.atLeast', formatSize(s.bytes));
  } else {
    size = t('shareOpen.sizeUnknown');
  }
  if (s.exact && s.files > 0) {
    return t('shareOpen.selectedFiles', s.files, size);
  }
  return t('shareOpen.selectedItems', s.items, size);
}

function asEntry(r: TreeRow): Entry {
  const e: Entry = { path: r.path, name: r.item?.name ?? '', is_dir: r.item?.is_dir ?? true };
  return e;
}

/** 三态勾选框（选中 / 部分选中 / 未选）。 */
@ComponentV2
struct TriCheck {
  @Param state: number = 0;
  @Param disabled: boolean = false;
  @Param boxSize: number = 20;

  build() {
    Stack() {
      if (this.state === Check.ON) {
        Icon({ d: Icons.check, iconSize: this.boxSize * 0.72, color: theme.c.onAccent, weight: 2.6 })
      } else if (this.state === Check.PARTIAL) {
        Icon({ d: Icons.minus, iconSize: this.boxSize * 0.72, color: theme.c.onAccent, weight: 2.6 })
      }
    }
    .width(this.boxSize)
    .height(this.boxSize)
    .borderRadius(5)
    .backgroundColor(this.state === Check.OFF ? Color.Transparent : theme.c.accent)
    .border({ width: this.state === Check.OFF ? 1.5 : 0, color: theme.c.text3 })
    .opacity(this.disabled ? 0.5 : 1)
  }
}

/**
 * 打开分享链接（docs/spec.md §8.4「界面」）：链接与提取码输入（自动识别文本里的提取码）、网盘与分享信息、
 * 带勾选框的目录树（逐级展开按需加载、全选、已选数量与大小、加载更多）、目标位置、跨网盘中转提示与中转存储、
 * 同名处理；「转存」后关闭并进传输浮层（手机进传输页）。错误都在对话框内显示，不弹二级对话框。
 * 手机上是全屏页面；剪贴板只经系统「粘贴」控件读取。
 */
@ComponentV2
export struct ShareOpenSheet {
  @Param @Require st: ShareOpenState;
  @Event onClose: () => void = () => {};

  aboutToAppear(): void {
    if (this.st.autoStart && this.st.phase === 'input' && this.st.text.trim().length > 0) {
      this.st.open();
    }
  }

  private wideLayout(): boolean {
    return app.windowWidth >= 600;
  }

  // ---------------- 输入 ----------------

  @Builder
  inputSection() {
    Column({ space: 10 }) {
      TextArea({ text: this.st.text, placeholder: t('shareOpen.linkPh') })
        .fontSize(Type.callout)
        .fontColor(theme.c.text)
        .placeholderColor(theme.c.text3)
        .backgroundColor(theme.c.soft)
        .borderRadius(10)
        .constraintSize({ minHeight: 64, maxHeight: 120 })
        .onFocus(() => {
          browser.textFocus = true;
        })
        .onBlur(() => {
          browser.textFocus = false;
        })
        .onChange((v: string) => this.st.setText(v))
      Row({ space: 8 }) {
        PasteButton({ icon: PasteIconStyle.LINES, text: PasteDescription.PASTE, buttonType: ButtonType.Normal })
          .fontSize(Type.footnote)
          .fontColor(theme.c.text)
          .iconColor(theme.c.text2)
          .backgroundColor(theme.c.soft)
          .borderRadius(8)
          .height(40)
          .padding({ left: 12, right: 12 })
          .onClick(async (_e: ClickEvent, r: PasteButtonOnClickResult) => {
            if (r !== PasteButtonOnClickResult.SUCCESS) {
              return;
            }
            const text = await browser.readPasteboardText();
            if (text.trim().length === 0) {
              app.showToast(t('shareOpen.clipEmpty'));
              return;
            }
            this.st.autoPassword = true;
            this.st.setText(text);
            this.st.index = -1;
            this.st.open();
          })
        TextInput({ text: this.st.password, placeholder: t('shareOpen.passwordPh') })
          .fontSize(Type.callout)
          .fontColor(theme.c.text)
          .placeholderColor(theme.c.text3)
          .backgroundColor(theme.c.soft)
          .borderRadius(8)
          .height(40)
          .layoutWeight(1)
          .maxLength(16)
          .border({
            width: this.passwordError() ? 1 : 0,
            color: this.passwordError() ? theme.c.danger : Color.Transparent
          })
          .defaultFocus(this.st.error === 'password' || this.st.error === 'password_wrong')
          .onFocus(() => {
            browser.textFocus = true;
          })
          .onBlur(() => {
            browser.textFocus = false;
          })
          .onChange((v: string) => this.st.setPassword(v))
          .onSubmit(() => this.st.open())
        Btn({
          label: this.st.phase === 'ready' ? t('shareOpen.reopen') : t('shareOpen.open'),
          kind: this.st.phase === 'ready' ? BtnKind.SECONDARY : BtnKind.PRIMARY,
          busy: this.st.busy,
          disabled: this.st.text.trim().length === 0,
          onTap: () => {
            this.st.index = -1;
            this.st.open();
          }
        })
      }
      .width('100%')
      if (this.st.links.length > 1) {
        Scroll() {
          Row({ space: 6 }) {
            ForEach(this.st.links, (l: ShareLinkRef, i: number) => {
              Text(t('shareOpen.linkN', i + 1, l.provider_name ?? l.provider))
                .fontSize(Type.caption)
                .fontColor(i === this.st.index ? theme.c.accentInk : (l.supported ? theme.c.text2 : theme.c.text3))
                .padding({ left: 10, right: 10, top: 5, bottom: 5 })
                .borderRadius(999)
                .backgroundColor(i === this.st.index ? theme.c.accentSoft : theme.c.soft)
                .onClick(() => this.st.pick(i))
            }, (l: ShareLinkRef, i: number) => i + ':' + l.url)
          }
        }
        .scrollable(ScrollDirection.Horizontal)
        .scrollBar(BarState.Off)
        .width('100%')
        .align(Alignment.Start)
      }
    }
    .width('100%')
    .padding({ left: 16, right: 16, top: 14, bottom: 12 })
  }

  private passwordError(): boolean {
    return this.st.phase === 'error' && (this.st.error === 'password' || this.st.error === 'password_wrong');
  }

  // ---------------- 状态 ----------------

  @Builder
  loadingSection() {
    Column({ space: 12 }) {
      Row({ space: 8 }) {
        LoadingProgress().width(18).height(18).color(theme.c.text3)
        Text(t('shareOpen.opening')).fontSize(Type.footnote).fontColor(theme.c.text2)
      }
      ForEach([0, 1, 2, 3, 4, 5], (i: number) => {
        Row({ space: 10 }) {
          Row().width(20).height(20).borderRadius(5).backgroundColor(theme.c.soft)
          Row().width(20).height(20).borderRadius(5).backgroundColor(theme.c.soft)
          Row().height(12).borderRadius(6).backgroundColor(theme.c.soft).width(`${70 - i * 7}%`)
        }
        .width('100%')
        .padding({ left: i % 3 === 2 ? 28 : 0 })
      }, (i: number) => 'sk' + i)
    }
    .width('100%')
    .alignItems(HorizontalAlign.Start)
    .padding({ left: 16, right: 16, top: 8, bottom: 16 })
  }

  private errorTitle(): string {
    const e = this.st.error;
    if (e === 'password') {
      return t('shareOpen.errPassword');
    }
    if (e === 'password_wrong') {
      return t('shareOpen.errPasswordWrong');
    }
    if (e === 'unavailable') {
      return t('shareOpen.errUnavailable');
    }
    if (e === 'verify') {
      return t('shareOpen.errVerify');
    }
    if (e === 'unsupported') {
      return t('shareOpen.errUnsupported', this.st.providerName);
    }
    if (e === 'nostorage') {
      return t('shareOpen.errNoStorage', this.st.providerName);
    }
    if (e === 'nolink') {
      return t('shareOpen.errNoLink');
    }
    return t('shareOpen.errOther');
  }

  private errorMessage(): string {
    const e = this.st.error;
    if (e === 'password') {
      return t('shareOpen.errPasswordHint');
    }
    if (e === 'password_wrong') {
      return t('shareOpen.errPasswordWrongHint');
    }
    if (e === 'unavailable') {
      return t('shareOpen.errUnavailableHint');
    }
    if (e === 'verify') {
      return t('shareOpen.errVerifyHint');
    }
    if (e === 'unsupported') {
      return t('shareOpen.errUnsupportedHint', isZh() ? SUPPORTED_ZH : SUPPORTED_EN);
    }
    if (e === 'nostorage') {
      return t('shareOpen.errNoStorageHint', this.st.providerName);
    }
    if (e === 'nolink') {
      return t('shareOpen.errNoLinkHint');
    }
    return this.st.errorMessage;
  }

  private errorIcon(): string {
    const e = this.st.error;
    if (e === 'password' || e === 'password_wrong') {
      return Icons.lock;
    }
    if (e === 'verify') {
      return Icons.shield;
    }
    if (e === 'unavailable') {
      return Icons.clock;
    }
    if (e === 'nostorage') {
      return Icons.drive;
    }
    if (e === 'unsupported' || e === 'nolink') {
      return Icons.link;
    }
    return Icons.warning;
  }

  private errorTone(): ResourceColor {
    const e = this.st.error;
    if (e === 'password' || e === 'nostorage' || e === 'nolink' || e === 'unsupported') {
      return theme.c.accentInk;
    }
    if (e === 'verify') {
      return theme.c.warning;
    }
    return theme.c.danger;
  }

  private errorSoft(): ResourceColor {
    const e = this.st.error;
    if (e === 'password' || e === 'nostorage' || e === 'nolink' || e === 'unsupported') {
      return theme.c.accentSoft;
    }
    if (e === 'verify') {
      return theme.c.warnSoft;
    }
    return theme.c.dangerSoft;
  }

  @Builder
  errorSection() {
    Column({ space: 12 }) {
      if (this.st.error === 'unsupported' || this.st.error === 'nostorage') {
        BrandSquare({ name: this.st.providerName, driver: this.st.provider, squareSize: 48 })
      } else {
        Stack() {
          Icon({ d: this.errorIcon(), iconSize: 24, color: this.errorTone(), weight: 1.8 })
        }
        .width(48)
        .height(48)
        .borderRadius(14)
        .backgroundColor(this.errorSoft())
      }
      Text(this.errorTitle())
        .fontSize(Type.headline)
        .fontWeight(FontWeight.Bold)
        .fontColor(theme.c.text)
        .textAlign(TextAlign.Center)
      if (this.errorMessage().length > 0) {
        Text(this.errorMessage())
          .fontSize(Type.footnote)
          .fontColor(theme.c.text2)
          .textAlign(TextAlign.Center)
          .lineHeight(19)
          .constraintSize({ maxWidth: 440 })
      }
      if (this.st.link.length > 0 && (this.st.error === 'unsupported' || this.st.error === 'verify' ||
        this.st.error === 'unavailable')) {
        Text(this.st.link)
          .fontSize(Type.caption)
          .fontColor(theme.c.text3)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .constraintSize({ maxWidth: 440 })
      }
      Row({ space: 8 }) {
        if (this.st.error === 'verify') {
          Btn({ label: t('shareOpen.openInBrowser'), icon: Icons.externalLink, small: true, kind: BtnKind.PRIMARY,
            onTap: () => app.openUrl(this.st.link) })
          Btn({ label: t('common.retry'), small: true, onTap: () => this.st.open() })
        } else if (this.st.error === 'nostorage') {
          Btn({ label: t('storages.add'), icon: Icons.plus, small: true, kind: BtnKind.PRIMARY,
            onTap: () => app.requestStorage('add') })
          Btn({ label: t('common.retry'), small: true, onTap: () => this.st.open() })
        } else if (this.st.error === 'password' || this.st.error === 'password_wrong') {
          Btn({ label: t('shareOpen.open'), small: true, kind: BtnKind.PRIMARY,
            disabled: this.st.password.trim().length === 0, onTap: () => this.st.open() })
        } else if (this.st.error === 'other') {
          Btn({ label: t('common.retry'), small: true, onTap: () => this.st.open() })
        }
      }
      .margin({ top: 4 })
    }
    .width('100%')
    .padding({ left: 24, right: 24, top: 28, bottom: 28 })
    .alignItems(HorizontalAlign.Center)
  }

  @Builder
  idleSection() {
    Column({ space: 10 }) {
      Stack() {
        Icon({ d: Icons.link, iconSize: 24, color: theme.c.accentInk, weight: 1.8 })
      }
      .width(48)
      .height(48)
      .borderRadius(14)
      .backgroundColor(theme.c.accentSoft)
      Text(t('shareOpen.idleTitle')).fontSize(Type.callout).fontWeight(FontWeight.Medium).fontColor(theme.c.text)
      Text(t('shareOpen.idleHint', isZh() ? SUPPORTED_ZH : SUPPORTED_EN))
        .fontSize(Type.footnote)
        .fontColor(theme.c.text3)
        .textAlign(TextAlign.Center)
        .lineHeight(19)
        .constraintSize({ maxWidth: 440 })
    }
    .width('100%')
    .padding({ left: 24, right: 24, top: 28, bottom: 28 })
    .alignItems(HorizontalAlign.Center)
  }

  // ---------------- 分享信息 ----------------

  private infoLine(): string {
    const parts: string[] = [];
    const inf = this.st.info;
    if (inf !== null && (inf.owner ?? '').length > 0) {
      parts.push(t('shareOpen.owner', inf.owner ?? ''));
    }
    if (inf !== null && (inf.file_count ?? -1) >= 0) {
      parts.push(t('shareOpen.fileCount', inf.file_count ?? 0));
    }
    if (inf !== null && (inf.total_size ?? -1) >= 0) {
      parts.push(formatSize(inf.total_size ?? 0));
    }
    return parts.join(' · ');
  }

  private expiresText(): string {
    const inf = this.st.info;
    const ex = inf !== null ? (inf.expires ?? '') : '';
    if (ex === null || ex.length === 0) {
      return t('shareOpen.forever');
    }
    return t('shareOpen.expires', formatFullTime(ex));
  }

  private viaText(): string {
    const v = this.st.openedVia;
    if (v.length === 0 || v === 'anonymous') {
      return t('shareOpen.viaAnonymous');
    }
    return t('shareOpen.via', v);
  }

  @Builder
  infoSection() {
    Row({ space: 12 }) {
      BrandSquare({ name: this.st.providerName, driver: this.st.provider, squareSize: 40 })
      Column({ space: 3 }) {
        Text((this.st.info?.title ?? '').length > 0 ? (this.st.info?.title ?? '') : this.st.providerName)
          .fontSize(Type.callout)
          .fontWeight(FontWeight.Bold)
          .fontColor(theme.c.text)
          .maxLines(2)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
        Text(this.st.providerName + (this.infoLine().length > 0 ? ' · ' + this.infoLine() : ''))
          .fontSize(Type.caption)
          .fontColor(theme.c.text2)
          .fontFeature('"tnum" on')
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
        Text(this.expiresText() + ' · ' + this.viaText())
          .fontSize(Type.caption)
          .fontColor(theme.c.text3)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
    }
    .width('100%')
    .padding(12)
    .borderRadius(12)
    .backgroundColor(theme.c.surface)
    .border({ width: 1, color: theme.c.border })
  }

  // ---------------- 目录树 ----------------

  @Builder
  treeHeader() {
    Row({ space: 10 }) {
      Row({ space: 10 }) {
        TriCheck({ state: this.st.tree.allSelected ? Check.ON : (this.st.sel.items > 0 ? Check.PARTIAL : Check.OFF) })
        Text(t('shareOpen.selectAll')).fontSize(Type.footnote).fontWeight(FontWeight.Medium).fontColor(theme.c.text)
      }
      .height(36)
      .onClick(() => this.st.toggleAll())
      Blank()
      Text(selectionText(this.st))
        .fontSize(Type.caption)
        .fontColor(this.st.sel.items > 0 ? theme.c.accentInk : theme.c.text3)
        .fontFeature('"tnum" on')
        .maxLines(1)
        .textOverflow({ overflow: TextOverflow.Ellipsis })
        .flexShrink(1)
    }
    .width('100%')
    .padding({ left: 16, right: 16 })
    .backgroundColor(theme.c.soft)
    .border({ width: { top: 1, bottom: 1 }, color: theme.c.border })
  }

  @Builder
  itemRow(r: TreeRow) {
    Row({ space: 8 }) {
      Row().width(r.depth * 20).height(1)
      Stack() {
        if (r.item !== null && r.item.is_dir) {
          Icon({ d: r.expanded ? Icons.chevronDown : Icons.chevronRight, iconSize: 15, color: theme.c.text3, weight: 2 })
        }
      }
      .width(24)
      .height(36)
      .onClick(() => {
        if (r.item !== null && r.item.is_dir) {
          this.st.toggleExpand(r.path);
        }
      })
      Stack() {
        TriCheck({ state: r.check, disabled: !r.toggleable })
      }
      .width(32)
      .height(36)
      .onClick(() => this.st.toggle(r.path))
      Icon({ d: fileIcon(asEntry(r)), iconSize: 20, color: r.item !== null && r.item.is_dir ? theme.c.folder : theme.c.text2,
        weight: 1.6 })
      Text(r.item?.name ?? '')
        .fontSize(Type.subhead)
        .fontColor(theme.c.text)
        .maxLines(1)
        .textOverflow({ overflow: TextOverflow.Ellipsis })
        .layoutWeight(1)
      if (this.wideLayout() && (r.item?.mod_time ?? '').length > 0) {
        Text(formatFullTime(r.item?.mod_time ?? ''))
          .fontSize(Type.caption)
          .fontColor(theme.c.text3)
          .fontFeature('"tnum" on')
          .maxLines(1)
      }
      if (r.item !== null && !r.item.is_dir) {
        Text(formatSize(r.item.size ?? 0))
          .fontSize(Type.caption)
          .fontColor(theme.c.text3)
          .fontFeature('"tnum" on')
          .textAlign(TextAlign.End)
          .constraintSize({ minWidth: 64 })
          .maxLines(1)
      }
    }
    .width('100%')
    .height(this.wideLayout() ? 40 : 46)
    .padding({ left: 8, right: 16 })
    .backgroundColor(r.check === Check.ON ? theme.c.selected : Color.Transparent)
    .onClick(() => {
      if (r.item !== null && r.item.is_dir) {
        this.st.toggleExpand(r.path);
      } else {
        this.st.toggle(r.path);
      }
    })
  }

  @Builder
  extraRow(r: TreeRow) {
    Row({ space: 8 }) {
      Row().width(r.depth * 20 + 64).height(1)
      if (r.kind === 'loading') {
        LoadingProgress().width(16).height(16).color(theme.c.text3)
        Text(t('shareOpen.reading')).fontSize(Type.caption).fontColor(theme.c.text3)
      } else if (r.kind === 'error') {
        Icon({ d: Icons.warning, iconSize: 14, color: theme.c.danger })
        Text(r.error).fontSize(Type.caption).fontColor(theme.c.danger).maxLines(2).layoutWeight(1)
        Text(t('common.retry'))
          .fontSize(Type.caption)
          .fontWeight(FontWeight.Medium)
          .fontColor(theme.c.accentInk)
          .onClick(() => this.st.loadDir(r.path, false))
      } else if (r.kind === 'more') {
        Text(t('shareOpen.loadMore'))
          .fontSize(Type.footnote)
          .fontWeight(FontWeight.Medium)
          .fontColor(theme.c.accentInk)
          .onClick(() => this.st.loadDir(r.path, true))
      } else {
        Text(t('shareOpen.emptyDir')).fontSize(Type.caption).fontColor(theme.c.text3)
      }
    }
    .width('100%')
    .height(36)
    .padding({ left: 8, right: 16 })
  }

  // ---------------- 目标、中转、同名 ----------------

  private conflictOptions(): SegOption[] {
    return CONFLICTS.map((c: string) => new SegOption(c, t('shareOpen.conflict.' + c)));
  }

  private relayOptions(): SegOption[] {
    return this.st.canSaveTo.map((s: string) => new SegOption(s, s));
  }

  @Builder
  optionLabel(text: string) {
    Text(text)
      .fontSize(Type.footnote)
      .fontWeight(FontWeight.Medium)
      .fontColor(theme.c.text2)
      .width('100%')
  }

  @Builder
  optionsSection() {
    Column({ space: 10 }) {
      this.optionLabel(t('shareOpen.target'))
      Row({ space: 10 }) {
        Icon({ d: Icons.folder, iconSize: 20, color: theme.c.folder, weight: 1.6 })
        Text(this.st.target.length > 0 ? this.st.target : t('shareOpen.pickTarget'))
          .fontSize(Type.subhead)
          .fontColor(this.st.target.length > 0 ? theme.c.text : theme.c.text3)
          .maxLines(2)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .layoutWeight(1)
        Btn({ label: t('shareOpen.change'), small: true, onTap: () => {
          this.st.picking = true;
        } })
      }
      .width('100%')
      .padding({ left: 12, right: 8, top: 8, bottom: 8 })
      .borderRadius(10)
      .backgroundColor(theme.c.soft)
      if (this.st.canSaveTo.length === 0) {
        Column({ space: 8 }) {
          Note({ text: t('shareOpen.noSaveStorage', this.st.providerName), tone: 'warning' })
          Row() {
            Btn({ label: t('storages.add'), icon: Icons.plus, small: true, onTap: () => app.requestStorage('add') })
          }
          .width('100%')
        }
      } else if (this.st.crossDrive) {
        Note({
          text: this.st.sel.items === 0 ? t('shareOpen.relayHintNoSize', this.st.providerName) :
          t('shareOpen.relayHint', this.st.providerName, this.trafficText()),
          tone: 'warning'
        })
        this.optionLabel(t('shareOpen.relay'))
        if (this.st.canSaveTo.length === 1) {
          Text(this.st.canSaveTo[0]).fontSize(Type.subhead).fontColor(theme.c.text).width('100%')
        } else {
          Scroll() {
            Segmented({ options: this.relayOptions(), selected: this.st.relay, onSelect: (v: string) => {
              this.st.relay = v;
            } })
          }
          .scrollable(ScrollDirection.Horizontal)
          .scrollBar(BarState.Off)
          .width('100%')
          .align(Alignment.Start)
        }
      }
      this.optionLabel(t('shareOpen.conflict'))
      Scroll() {
        Segmented({ options: this.conflictOptions(), selected: this.st.conflict, onSelect: (v: string) => {
          this.st.conflict = v;
        } })
      }
      .scrollable(ScrollDirection.Horizontal)
      .scrollBar(BarState.Off)
      .width('100%')
      .align(Alignment.Start)
    }
    .width('100%')
    .padding({ left: 16, right: 16, top: 16, bottom: 20 })
  }

  private trafficText(): string {
    const s = this.st.sel;
    if (s.exact || s.bytes > 0) {
      return (s.exact ? '' : t('shareOpen.atLeastShort')) + formatSize(s.bytes);
    }
    return t('shareOpen.sizeUnknown');
  }

  // ---------------- 组装 ----------------

  @Builder
  body() {
    List() {
      ListItem() {
        this.inputSection()
      }
      if (this.st.phase === 'loading') {
        ListItem() {
          this.loadingSection()
        }
      } else if (this.st.phase === 'error') {
        ListItem() {
          this.errorSection()
        }
      } else if (this.st.phase === 'input') {
        ListItem() {
          this.idleSection()
        }
      } else {
        ListItem() {
          Column({ space: 8 }) {
            this.infoSection()
            if (this.st.truncated) {
              Note({ text: t('shareOpen.truncated') })
            }
          }
          .padding({ left: 16, right: 16, bottom: 12 })
        }
        ListItemGroup({ header: this.treeHeader() }) {
          ForEach(this.st.rows, (r: TreeRow) => {
            ListItem() {
              if (r.kind === 'item') {
                this.itemRow(r)
              } else {
                this.extraRow(r)
              }
            }
          }, (r: TreeRow) => r.key)
        }
        .divider({ strokeWidth: 0.5, color: theme.c.border, startMargin: 16 })
        ListItem() {
          this.optionsSection()
        }
      }
    }
    .width('100%')
    .height('100%')
    .sticky(StickyStyle.Header)
    .scrollBar(BarState.Auto)
    .edgeEffect(EdgeEffect.Spring)
  }

  @Builder
  footer() {
    Column({ space: 8 }) {
      if (this.st.saveError.length > 0) {
        Note({ text: this.st.saveError, tone: 'danger' })
      }
      Row({ space: 10 }) {
        if (this.st.phase === 'ready') {
          Text(selectionText(this.st))
            .fontSize(Type.footnote)
            .fontColor(theme.c.text2)
            .fontFeature('"tnum" on')
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
            .layoutWeight(1)
        } else {
          Blank()
        }
        if (this.wideLayout()) {
          Btn({ label: t('common.cancel'), onTap: () => this.onClose() })
        }
        Btn({
          label: t('shareOpen.save'), icon: Icons.download, kind: BtnKind.PRIMARY, busy: this.st.saving,
          disabled: !this.st.canSave,
          onTap: async () => {
            if (await this.st.save()) {
              finishShareSave();
            }
          }
        })
      }
      .width('100%')
    }
    .width('100%')
    .padding({ left: 16, right: 16, top: 10, bottom: 14 })
    .border({ width: { top: 0.5 }, color: theme.c.border })
    .backgroundColor(theme.c.background)
  }

  build() {
    SheetFrame({
      title: t('shareOpen.title'),
      subtitle: this.st.phase === 'ready' ? this.st.link : t('shareOpen.subtitle'),
      maxWidth: 760,
      scroll: false,
      onClose: () => this.onClose(),
      body: (): void => this.body(),
      footer: (): void => this.footer()
    })
  }
}

/**
 * 放在 Shell 最上层：当前有分享链接对话框时显示它（和选目标目录的面板）；返回键先关选择面板，再关对话框。
 * 也注册 app.shareOpener（系统分享进来的文字、快捷键 Ctrl+Shift+O 都经它打开）。
 */
@ComponentV2
export struct ShareOpenHost {
  aboutToAppear(): void {
    app.shareOpener = (text: string) => openShare(text);
    const pending = app.pendingShare;
    if (pending !== null) {
      app.pendingShare = null;
      openShare(pending);
    }
    app.overlayBack = () => {
      const cur = shareHost.cur;
      if (cur === null) {
        return false;
      }
      if (cur.picking) {
        cur.picking = false;
      } else {
        shareHost.cur = null;
      }
      return true;
    };
  }

  aboutToDisappear(): void {
    app.shareOpener = null;
    app.overlayBack = null;
  }

  build() {
    Stack() {
      if (shareHost.cur !== null) {
        ShareOpenSheet({ st: shareHost.cur, onClose: () => {
          shareHost.cur = null;
        } })
        if (shareHost.cur.picking) {
          DirPicker({
            title: t('shareOpen.pickTarget'),
            start: shareHost.cur.target.length > 0 ? shareHost.cur.target : '/',
            onPick: (dir: string) => {
              if (shareHost.cur !== null) {
                shareHost.cur.setTarget(dir);
                shareHost.cur.picking = false;
              }
            },
            onClose: () => {
              if (shareHost.cur !== null) {
                shareHost.cur.picking = false;
              }
            }
          })
        }
      }
    }
    .width('100%')
    .height('100%')
    .hitTestBehavior(shareHost.cur === null ? HitTestMode.Transparent : HitTestMode.Default)
  }
}
