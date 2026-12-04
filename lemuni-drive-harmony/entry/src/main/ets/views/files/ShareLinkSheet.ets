import { app } from '../../model/AppModel';
import { api } from '../../core/Api';
import { formatFullTime } from '../../core/Format';
import { t } from '../../core/I18n';
import { Entry, Share } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Btn, BtnKind, Field2, IconBtn, Note, SegOption, Segmented } from '../../components/Controls';
import { SheetFrame } from '../../components/Sheet';

class ShareBody {
  paths: string[];
  expires_seconds: number;
  password?: string;

  constructor(paths: string[], expires: number, password: string) {
    this.paths = paths;
    this.expires_seconds = expires;
    if (password.length > 0) {
      this.password = password;
    }
  }
}

/** 原生分享链接（网盘自己的分享，驱动实现 Sharer 时可用；不支持的存储会给出说明）。 */
@ComponentV2
export struct ShareLinkSheet {
  @Param @Require entries: Entry[];
  @Event onClose: () => void = () => {};
  @Local expires: string = '604800';
  @Local password: string = '';
  @Local busy: boolean = false;
  @Local share: Share | null = null;

  private async create(): Promise<void> {
    this.busy = true;
    try {
      this.share = await api.post<Share>('/shares', new ShareBody(this.entries.map((e: Entry) => e.path), Number(this.expires),
        this.password.trim()));
    } catch (e) {
      app.fail(e as Error);
    } finally {
      this.busy = false;
    }
  }

  private shareText(): string {
    if (this.share === null) {
      return '';
    }
    const pw = this.share.password ?? '';
    return (this.share.url ?? '') + (pw.length > 0 ? '  ' + t('share.password') + ': ' + pw : '');
  }

  @Builder
  body() {
    Column({ space: 14 }) {
      Note({ text: t('share.hint') })
      if (this.share === null) {
        Column({ space: 14 }) {
            Text(t('share.expires')).fontSize(Type.footnote).fontColor(theme.c.text2)
            Segmented({
              options: [new SegOption('86400', t('props.day1')), new SegOption('604800', t('props.day7')),
                new SegOption('2592000', t('share.day30')), new SegOption('0', t('share.forever'))],
              selected: this.expires,
              onSelect: (v: string) => {
                this.expires = v;
              }
            })
            Field2({ label: t('share.passwordOptional'), value: this.password, placeholder: t('share.passwordPh'),
              onChange: (v: string) => {
                this.password = v;
              } })
          }
        .card()
      } else {
        Column({ space: 14 }) {
            Text(t('share.created')).fontSize(Type.callout).fontWeight(FontWeight.Medium).fontColor(theme.c.success)
            Row({ space: 6 }) {
              Text(this.shareText()).fontSize(Type.footnote).fontFamily(Type.mono).fontColor(theme.c.text)
                .wordBreak(WordBreak.BREAK_ALL).layoutWeight(1).copyOption(CopyOptions.LocalDevice)
              IconBtn({ icon: Icons.copy, label: t('common.copy'), onTap: () => app.copy(this.shareText()) })
            }
            .width('100%')
            if ((this.share.expires ?? '').length > 0) {
              Text(t('props.linkExpires', formatFullTime(this.share.expires))).fontSize(Type.caption).fontColor(theme.c.text3)
            }
          }
        .card()
      }
    }
    .width('100%')
  }

  @Builder
  footer() {
    Row({ space: 10 }) {
      Blank()
      if (this.share === null) {
        Btn({ label: t('common.cancel'), onTap: () => this.onClose() })
        Btn({ label: t('share.create'), kind: BtnKind.PRIMARY, busy: this.busy, onTap: () => this.create() })
      } else {
        Btn({ label: t('common.done'), kind: BtnKind.PRIMARY, onTap: () => this.onClose() })
      }
    }
    .footerBar()
  }

  build() {
    SheetFrame({
      title: t('files.shareLink'),
      subtitle: this.entries.length === 1 ? this.entries[0].name : t('files.nItems', this.entries.length),
      onClose: () => this.onClose(),
      body: (): void => this.body(),
      footer: (): void => this.footer()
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
