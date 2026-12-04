import { app } from '../../model/AppModel';
import { api, errText, q } from '../../core/Api';
import { formatFullTime, formatSize } from '../../core/Format';
import { t } from '../../core/I18n';
import { Entry, HashResult, Link } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Btn, IconBtn, SectionTitle, SegOption, Segmented } from '../../components/Controls';
import { SheetFrame } from '../../components/Sheet';

class LinkBody {
  path: string;
  expires_seconds: number;
  download: boolean = true;

  constructor(path: string, expires: number) {
    this.path = path;
    this.expires_seconds = expires;
  }
}

class KV {
  k: string;
  v: string;

  constructor(k: string, v: string) {
    this.k = k;
    this.v = v;
  }
}

/** 属性：基本信息、服务端哈希、直链 / 预签名地址（带有效期，spec §12.3）。 */
@ComponentV2
export struct PropertiesSheet {
  @Param @Require entry: Entry;
  @Event onClose: () => void = () => {};
  @Local info: Entry | null = null;
  @Local algo: string = 'md5';
  @Local hash: string = '';
  @Local hashBusy: boolean = false;
  @Local expires: string = '3600';
  @Local link: string = '';
  @Local linkExpires: string = '';
  @Local linkBusy: boolean = false;

  aboutToAppear(): void {
    this.info = this.entry;
    api.get<Entry>('/fs/stat?' + q().add('path', this.entry.path).toString()).then((e: Entry) => {
      this.info = e;
    }).catch(() => {
    });
  }

  private rows(): KV[] {
    const e = this.info ?? this.entry;
    const out: KV[] = [
      new KV(t('props.name'), e.name),
      new KV(t('props.path'), e.path),
      new KV(t('props.type'), e.is_dir ? t('props.folder') : (e.mime ?? '—')),
    ];
    if (!e.is_dir) {
      out.push(new KV(t('props.size'), formatSize(e.size) + ((e.size ?? 0) >= 1024 ? '  (' + (e.size ?? 0) + ' B)' : '')));
    }
    out.push(new KV(t('props.modified'), formatFullTime(e.mod_time)));
    if (e.hashes !== undefined) {
      Object.keys(e.hashes).forEach((k: string) => {
        out.push(new KV(k.toUpperCase(), e.hashes![k]));
      });
    }
    return out;
  }

  private async computeHash(): Promise<void> {
    this.hashBusy = true;
    this.hash = '';
    try {
      const r = await api.get<HashResult>('/fs/hash?' + q().add('path', this.entry.path).add('algo', this.algo).toString());
      this.hash = r.hash ?? '';
    } catch (e) {
      app.fail(e as Error);
    } finally {
      this.hashBusy = false;
    }
  }

  private async makeLink(): Promise<void> {
    this.linkBusy = true;
    this.link = '';
    try {
      const r = await api.post<Link>('/fs/link', new LinkBody(this.entry.path, Number(this.expires)));
      this.link = r.url ?? '';
      this.linkExpires = r.expires ?? '';
    } catch (e) {
      app.fail(e as Error);
    } finally {
      this.linkBusy = false;
    }
  }

  @Builder
  body() {
    Column({ space: 4 }) {
      Column({ space: 10 }) {
          ForEach(this.rows(), (r: KV) => {
            Column({ space: 2 }) {
              Text(r.k).fontSize(Type.caption).fontColor(theme.c.text3)
              Text(r.v).fontSize(Type.subhead).fontColor(theme.c.text).copyOption(CopyOptions.LocalDevice).wordBreak(WordBreak.BREAK_ALL)
            }
            .alignItems(HorizontalAlign.Start)
            .width('100%')
          }, (r: KV) => r.k)
        }
        .card()
      if (!this.entry.is_dir) {
        SectionTitle({ text: t('props.hash') })
        Column({ space: 14 }) {
            Row({ space: 10 }) {
              Segmented({
                options: [new SegOption('md5', 'MD5'), new SegOption('sha1', 'SHA-1'), new SegOption('sha256', 'SHA-256')],
                selected: this.algo,
                onSelect: (v: string) => {
                  this.algo = v;
                  this.hash = '';
                }
              })
              Blank()
              Btn({ label: t('props.compute'), small: true, busy: this.hashBusy, onTap: () => this.computeHash() })
            }
            .width('100%')
            if (this.hash.length > 0) {
              Row({ space: 6 }) {
                Text(this.hash).fontSize(Type.footnote).fontFamily(Type.mono).fontColor(theme.c.text)
                  .wordBreak(WordBreak.BREAK_ALL).layoutWeight(1)
                IconBtn({ icon: Icons.copy, label: t('common.copy'), onTap: () => app.copy(this.hash) })
              }
              .width('100%')
            }
            Text(t('props.hashHint')).fontSize(Type.caption).fontColor(theme.c.text3)
          }
        .card()
        SectionTitle({ text: t('props.link') })
        Column({ space: 14 }) {
            Row({ space: 10 }) {
              Segmented({
                options: [new SegOption('900', t('props.min15')), new SegOption('3600', t('props.hour1')),
                  new SegOption('86400', t('props.day1')), new SegOption('604800', t('props.day7'))],
                selected: this.expires,
                onSelect: (v: string) => {
                  this.expires = v;
                  this.link = '';
                }
              })
              Blank()
              Btn({ label: t('props.makeLink'), small: true, busy: this.linkBusy, onTap: () => this.makeLink() })
            }
            .width('100%')
            if (this.link.length > 0) {
              Row({ space: 6 }) {
                Text(this.link).fontSize(Type.footnote).fontFamily(Type.mono).fontColor(theme.c.text)
                  .wordBreak(WordBreak.BREAK_ALL).maxLines(4).textOverflow({ overflow: TextOverflow.Ellipsis }).layoutWeight(1)
                IconBtn({ icon: Icons.copy, label: t('common.copy'), onTap: () => app.copy(this.link) })
              }
              .width('100%')
              Text(t('props.linkExpires', formatFullTime(this.linkExpires))).fontSize(Type.caption).fontColor(theme.c.text3)
            }
            Text(t('props.linkHint')).fontSize(Type.caption).fontColor(theme.c.text3)
          }
        .card()
      }
    }
    .width('100%')
  }

  build() {
    SheetFrame({
      title: t('files.properties'),
      subtitle: this.entry.name,
      onClose: () => this.onClose(),
      body: (): void => this.body()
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
