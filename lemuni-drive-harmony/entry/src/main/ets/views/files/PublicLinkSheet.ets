import { app, MenuItem } from '../../model/AppModel';
import { PublicLinkState } from '../../model/PublicLinks';
import { saveLocalFile, shareLocalFile, shareText } from '../../model/FileActions';
import { fileIcon, formatMinuteTime } from '../../core/Format';
import { pick, t } from '../../core/I18n';
import {
  accessState, domainLabel, durationLabel, EXPIRY_CUSTOM, expiryPresets, findDomain, unsignedPrivate
} from '../../core/PublicLink';
import { LinkDomain } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Badge2, Btn, BtnKind, FieldLabel, InfoTip, Note, SegOption, Segmented } from '../../components/Controls';
import { SheetFrame } from '../../components/Sheet';

/**
 * 「生成访问链接」（文件）与「导出访问链接」（目录）对话框（docs/spec.md §8.5 第 4 条，仿 COSBrowser「创建临时链接」）：
 * 顶部文件名与权限标签；域名下拉（类别名 · 主机，说明进「i」）；带签名（限时）/ 不带签名（永久）；有效期档位与自定义；
 * 生成：下载时作为附件，结果是只读地址、过期时间、复制、分享到…、二维码；导出：格式（文本 / CSV）、包括子文件夹，
 * 导出后保存到文件或分享到…；查询时遇到的问题（warnings）在底部以小字列出。状态在 model/PublicLinks.ets。
 */
@ComponentV2
export struct PublicLinkSheet {
  @Param @Require st: PublicLinkState;
  @Event onClose: () => void = () => {};

  aboutToAppear(): void {
    this.st.load();
  }

  private accessText(): string {
    const a = accessState(this.st.info === null ? null : this.st.info.public);
    return t('plink.access.' + a);
  }

  private accessColor(): ResourceColor {
    const a = accessState(this.st.info === null ? null : this.st.info.public);
    if (a === 'public') {
      return theme.c.success;
    }
    if (a === 'private') {
      return theme.c.text2;
    }
    return theme.c.warning;
  }

  private domainNote(): string {
    const info = this.st.info;
    if (info === null) {
      return '';
    }
    const d = findDomain(info, this.st.domain);
    return d === undefined ? '' : pick(d.note, d.note_en);
  }

  private domainText(): string {
    const info = this.st.info;
    if (info === null) {
      return '';
    }
    const d = findDomain(info, this.st.domain);
    return d === undefined ? this.st.domain : domainLabel(d);
  }

  private chooseDomain(): void {
    const info = this.st.info;
    if (info === null) {
      return;
    }
    const items = (info.domains ?? []).map((d: LinkDomain) => new MenuItem(domainLabel(d),
      d.host === this.st.domain ? Icons.check : '', () => this.st.setDomain(d.host)));
    app.showMenu(t('plink.domain'), items);
  }

  private presetText(): string {
    if (this.st.preset === EXPIRY_CUSTOM) {
      return t('plink.custom');
    }
    return durationLabel(Number(this.st.preset));
  }

  private choosePreset(): void {
    const items = expiryPresets(this.st.maxSeconds).map((s: number) => new MenuItem(durationLabel(s),
      String(s) === this.st.preset ? Icons.check : '', () => this.st.setPreset(String(s))));
    items.push(new MenuItem(t('plink.custom'), this.st.preset === EXPIRY_CUSTOM ? Icons.check : '',
      () => this.st.setPreset(EXPIRY_CUSTOM)));
    app.showMenu(t('plink.expires'), items);
  }

  @Builder
  header() {
    Row({ space: 12 }) {
      Stack() {
        Icon({ d: fileIcon(this.st.entry), iconSize: 20, color: theme.c.accentInk })
      }
      .width(40)
      .height(40)
      .borderRadius(10)
      .backgroundColor(theme.c.accentSoft)
      Column({ space: 4 }) {
        Text(this.st.entry.name)
          .fontSize(Type.callout)
          .fontWeight(FontWeight.Medium)
          .fontColor(theme.c.text)
          .maxLines(2)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .wordBreak(WordBreak.BREAK_ALL)
        if (this.st.phase === 'ready') {
          Row({ space: 2 }) {
            Badge2({ text: this.accessText(), color: this.accessColor() })
            if (accessState(this.st.info === null ? null : this.st.info.public) === 'unknown') {
              InfoTip({ text: t('plink.access.unknownHint'), title: t('plink.access.unknown') })
            }
          }
        }
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
    }
    .width('100%')
  }

  @Builder
  options() {
    Column({ space: 16 }) {
      Column({ space: 6 }) {
        FieldLabel({ label: t('plink.domain') })
        Row({ space: 6 }) {
          SelectBox({ text: this.domainText(), label: t('plink.domain'), onTap: () => this.chooseDomain() })
          if (this.domainNote().length > 0) {
            InfoTip({ text: this.domainNote(), title: this.domainText() })
          }
        }
        .width('100%')
      }
      .alignItems(HorizontalAlign.Start)
      .width('100%')

      Column({ space: 6 }) {
        FieldLabel({ label: t('plink.type') })
        Segmented({
          options: [new SegOption('signed', t('plink.signed')), new SegOption('unsigned', t('plink.unsigned'))],
          selected: this.st.signed ? 'signed' : 'unsigned',
          disabled: this.st.signable ? [] : ['signed'],
          onSelect: (v: string) => this.st.setSigned(v === 'signed')
        })
        if (!this.st.signable) {
          Text(this.domainNote().length > 0 ? t('plink.notSignableWhy', this.domainNote()) : t('plink.notSignable'))
            .fontSize(Type.caption)
            .fontColor(theme.c.text3)
        }
      }
      .alignItems(HorizontalAlign.Start)
      .width('100%')

      if (this.st.signed) {
        Column({ space: 6 }) {
          FieldLabel({ label: t('plink.expires') })
          Row() {
            SelectBox({ text: this.presetText(), label: t('plink.expires'), onTap: () => this.choosePreset() })
          }
          .width('100%')
          if (this.st.preset === EXPIRY_CUSTOM) {
            Row({ space: 8 }) {
              TextInput({ text: this.st.amount, placeholder: '1' })
                .type(InputType.Number)
                .fontSize(Type.callout)
                .fontColor(theme.c.text)
                .backgroundColor(theme.c.soft)
                .borderRadius(10)
                .height(42)
                .width(110)
                .onChange((v: string) => {
                  if (v !== this.st.amount) {
                    this.st.setAmount(v);
                  }
                })
              Segmented({
                options: [new SegOption('m', t('plink.unit.m')), new SegOption('h', t('plink.unit.h')),
                  new SegOption('d', t('plink.unit.d'))],
                selected: this.st.unit,
                onSelect: (v: string) => this.st.setUnit(v)
              })
            }
          }
          if (this.st.expiryError.length > 0) {
            Text(this.st.expiryError).fontSize(Type.caption).fontColor(theme.c.danger)
          }
        }
        .alignItems(HorizontalAlign.Start)
        .width('100%')
      }

      if (this.st.exportMode) {
        Column({ space: 6 }) {
          FieldLabel({ label: t('plink.format') })
          Segmented({
            options: [new SegOption('txt', t('plink.formatTxt')), new SegOption('csv', 'CSV')],
            selected: this.st.format,
            onSelect: (v: string) => this.st.setFormat(v)
          })
        }
        .alignItems(HorizontalAlign.Start)
        .width('100%')
        CheckRow({ label: t('plink.recursive'), value: this.st.recursive, onChange: (v: boolean) => this.st.setRecursive(v) })
      } else {
        Row({ space: 2 }) {
          CheckRow({ label: t('plink.download'), value: this.st.download, active: this.st.signed,
            onChange: (v: boolean) => this.st.setDownload(v) })
          InfoTip({ text: t('plink.downloadHint'), title: t('plink.download') })
        }
      }
    }
    .card()
  }

  @Builder
  resultView() {
    if (this.st.result !== null) {
      Column({ space: 12 }) {
        if (unsignedPrivate(this.st.result.signed === true, this.st.result.public)) {
          Note({ text: t('plink.privateWarn'), tone: 'warning' })
        }
        Text(this.st.result.url ?? '')
          .fontSize(Type.footnote)
          .fontFamily(Type.mono)
          .fontColor(theme.c.text)
          .wordBreak(WordBreak.BREAK_ALL)
          .copyOption(CopyOptions.LocalDevice)
          .width('100%')
          .padding(10)
          .borderRadius(10)
          .backgroundColor(theme.c.soft)
        Text(this.st.result.signed === true && (this.st.result.expires ?? '').length > 0 ?
          t('plink.expiresAt', formatMinuteTime(this.st.result.expires)) : t('plink.permanent'))
          .fontSize(Type.caption)
          .fontColor(theme.c.text3)
        Row({ space: 10 }) {
          Btn({ label: t('common.copy'), icon: Icons.copy, small: true,
            onTap: () => app.copy(this.st.result === null ? '' : (this.st.result.url ?? '')) })
          Btn({ label: t('plink.shareTo'), icon: Icons.share, small: true,
            onTap: () => shareText(this.st.result === null ? '' : (this.st.result.url ?? ''), this.st.entry.name) })
        }
        Row() {
          QRCode(this.st.result.url ?? '')
            .width(168)
            .height(168)
            .backgroundColor(Color.White)
            .color(Color.Black)
            .padding(8)
            .borderRadius(8)
        }
        .width('100%')
        .justifyContent(FlexAlign.Center)
      }
      .card()
    }
  }

  @Builder
  exportedView() {
    if (this.st.exported !== null) {
      Column({ space: 12 }) {
        Text(t('plink.exportedN', this.st.exported.count))
          .fontSize(Type.callout)
          .fontWeight(FontWeight.Medium)
          .fontColor(theme.c.success)
        if (this.st.exported.truncated) {
          Note({ text: t('plink.truncated', this.st.exported.count), tone: 'warning' })
        }
        Text(this.st.exported.name).fontSize(Type.footnote).fontFamily(Type.mono).fontColor(theme.c.text2)
          .wordBreak(WordBreak.BREAK_ALL)
        Row({ space: 10 }) {
          Btn({ label: t('plink.saveFile'), icon: Icons.download, small: true, kind: BtnKind.PRIMARY,
            onTap: () => {
              const x = this.st.exported;
              if (x !== null) {
                saveLocalFile(x.path, x.name);
              }
            } })
          Btn({ label: t('plink.shareTo'), icon: Icons.share, small: true,
            onTap: () => {
              const x = this.st.exported;
              if (x !== null) {
                shareLocalFile(x.path, x.name);
              }
            } })
        }
      }
      .card()
    }
  }

  @Builder
  body() {
    Column({ space: 14 }) {
      this.header()
      if (this.st.phase === 'loading') {
        Row({ space: 10 }) {
          LoadingProgress().width(22).height(22).color(theme.c.text3)
          Text(t('plink.loading')).fontSize(Type.footnote).fontColor(theme.c.text2)
        }
        .width('100%')
        .justifyContent(FlexAlign.Center)
        .padding(24)
      } else if (this.st.phase === 'error') {
        Note({ text: this.st.error, tone: 'danger' })
        Btn({ label: t('common.retry'), small: true, onTap: () => this.st.load() })
      } else {
        this.options()
        if (this.st.exportMode) {
          this.exportedView()
        } else {
          this.resultView()
        }
        if (this.st.warnings.length > 0) {
          Column({ space: 4 }) {
            ForEach(this.st.warnings, (w: string) => {
              Text(w).fontSize(Type.caption).fontColor(theme.c.text3)
            }, (w: string, i: number) => i + ':' + w)
          }
          .alignItems(HorizontalAlign.Start)
          .width('100%')
          .padding({ left: 4, right: 4 })
        }
      }
    }
    .width('100%')
  }

  @Builder
  footer() {
    Row({ space: 10 }) {
      Blank()
      Btn({ label: t('common.close'), onTap: () => this.onClose() })
      Btn({
        label: this.st.exportMode ? t('plink.export') : t('plink.generate'),
        kind: BtnKind.PRIMARY,
        busy: this.st.busy,
        disabled: !this.st.canSubmit,
        onTap: () => {
          if (this.st.exportMode) {
            this.st.exportLinks();
          } else {
            this.st.generate();
          }
        }
      })
    }
    .footerBar()
  }

  build() {
    SheetFrame({
      title: this.st.exportMode ? t('plink.exportTitle') : t('plink.title'),
      onClose: () => this.onClose(),
      body: (): void => this.body(),
      footer: (): void => this.footer()
    })
  }
}

/** 下拉框外观（点开是操作菜单）。 */
@ComponentV2
struct SelectBox {
  @Param @Require text: string;
  @Param label: string = '';
  @Event onTap: () => void = () => {};

  build() {
    Row() {
      Text(this.text)
        .fontSize(Type.callout)
        .fontColor(theme.c.text)
        .layoutWeight(1)
        .maxLines(1)
        .textOverflow({ overflow: TextOverflow.Ellipsis })
      Icon({ d: Icons.chevronDown, iconSize: 16, color: theme.c.text3, weight: 2 })
    }
    .layoutWeight(1)
    .height(42)
    .padding({ left: 14, right: 12 })
    .borderRadius(10)
    .backgroundColor(theme.c.soft)
    .accessibilityText(this.label)
    .onClick(() => this.onTap())
  }
}

/** 复选框 + 文字。 */
@ComponentV2
struct CheckRow {
  @Param @Require label: string;
  @Param value: boolean = false;
  @Param active: boolean = true;
  @Event onChange: (v: boolean) => void = () => {};

  build() {
    Row({ space: 8 }) {
      Checkbox()
        .select(this.value)
        .selectedColor(theme.c.accent)
        .enabled(this.active)
        .width(18)
        .height(18)
        .onChange((v: boolean) => {
          if (v !== this.value) {
            this.onChange(v);
          }
        })
      Text(this.label).fontSize(Type.callout).fontColor(this.active ? theme.c.text : theme.c.text3)
    }
    .opacity(this.active ? 1 : 0.7)
    .onClick(() => {
      if (this.active) {
        this.onChange(!this.value);
      }
    })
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
