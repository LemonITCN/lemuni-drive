import { app, PageId } from '../model/AppModel';
import { browser } from '../model/Browser';
import { prefs } from '../model/Prefs';
import { CARD_MAX, CARD_MIN, displayName } from '../core/Browse';
import { t } from '../core/I18n';
import { Entry } from '../core/Types';
import { ACCENT_SYSTEM, ACCENTS, AccentSet, contrast, listRowHeight, theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from '../components/Icon';
import { PageHeader, SegOption, Segmented, SwitchRow } from '../components/Controls';
import { FileTagArt, FolderArt } from './files/Art';

/** 预览用的示例条目（固定内容）。 */
function sample(name: string, isDir: boolean): Entry {
  const e: Entry = { path: '/sample/' + name, name: name, is_dir: isDir };
  return e;
}

/**
 * 设置 → 外观（design §5）：强调色（柠檬绿、海蓝、靛紫、珊瑚橙、石墨，加跟随系统）、外观（跟随系统 / 浅色 / 深色）、
 * 密度（舒适 / 紧凑）、默认视图与默认卡片大小、是否显示隐藏文件与扩展名。改动立即生效并带预览。
 */
@ComponentV2
export struct AppearanceView {
  @Local appearance: string = 'system';
  @Local accent: string = 'lemon';
  @Local density: string = 'comfortable';
  @Local defaultView: string = 'grid';
  @Local cardSize: number = 140;
  @Local showHidden: boolean = false;
  @Local showExt: boolean = true;

  aboutToAppear(): void {
    this.appearance = prefs.appearance;
    this.accent = prefs.accent;
    this.density = prefs.density;
    this.defaultView = prefs.defaultView;
    this.cardSize = prefs.defaultCardSize;
    this.showHidden = prefs.showHidden;
    this.showExt = prefs.showExt;
  }

  private setAccent(k: string): void {
    this.accent = k;
    prefs.setAccent(k);
    app.applyAppearance();
  }

  private swatch(set: AccentSet): string {
    return theme.dark ? set.dark[0] : set.light[0];
  }

  /** 色块颜色（随深浅色变化）。 */
  private colorOf(key: string): string {
    for (let i = 0; i < ACCENTS.length; i++) {
      if (ACCENTS[i].key === key) {
        return this.swatch(ACCENTS[i]);
      }
    }
    return theme.systemAccent.length > 0 ? theme.systemAccent : this.swatch(ACCENTS[0]);
  }

  /** 文案键（在 builder 里取文字，切换语言时跟着变）。 */
  @Builder
  label(key: string) {
    Text(t(key)).fontSize(Type.callout).fontColor(theme.c.text).layoutWeight(1)
  }

  @Builder
  accentChip(key: string) {
    Column({ space: 6 }) {
      Stack() {
        Circle().width(30).height(30).fill(this.colorOf(key))
        if (this.accent === key) {
          Icon({ d: Icons.check, iconSize: 16, color: contrast(this.colorOf(key), '#FFFFFF') >= 2.5 ? '#FFFFFF' : '#0F1311', weight: 2.4 })
        }
      }
      .width(40)
      .height(40)
      .borderRadius(20)
      .border({ width: 2, color: this.accent === key ? this.colorOf(key) : Color.Transparent })
      Text(t('look.accent.' + key)).fontSize(11).fontColor(this.accent === key ? theme.c.text : theme.c.text3).maxLines(1)
    }
    .width(64)
    .onClick(() => this.setAccent(key))
  }

  @Builder
  preview() {
    Column({ space: 12 }) {
      Row({ space: 12 }) {
        this.previewCard(sample(t('look.sampleFolder'), true))
        this.previewCard(sample(t('look.sampleReport') + '.pdf', false))
        this.previewCard(sample(t('look.sampleBudget') + '.xlsx', false))
      }
      Column() {
        ForEach([sample(t('look.sampleFolder'), true), sample(t('look.sampleReport') + '.pdf', false), sample('.env', false)], (e: Entry, i: number) => {
          if (this.showHidden || !e.name.startsWith('.')) {
            Row({ space: 10 }) {
              Icon({ d: e.is_dir ? Icons.folder : Icons.file, iconSize: 16, color: e.is_dir ? theme.c.folder : theme.c.text2 })
              Text(displayName(e.name, e.is_dir, this.showExt)).fontSize(Type.footnote).fontColor(theme.c.text).layoutWeight(1)
              Text(e.is_dir ? '—' : '2.4 MB').fontSize(Type.caption).fontColor(theme.c.text3)
            }
            .width('100%')
            .height(listRowHeight())
            .padding({ left: 12, right: 12 })
            .backgroundColor(i === 0 ? theme.c.accentSoft : (i % 2 === 1 ? theme.c.zebra : Color.Transparent))
          }
        }, (e: Entry) => e.name)
      }
      .width('100%')
      .borderRadius(10)
      .border({ width: 1, color: theme.c.border })
      .clip(true)
    }
    .width('100%')
    .padding(16)
    .borderRadius(12)
    .backgroundColor(theme.c.win)
    .border({ width: 1, color: theme.c.border })
  }

  @Builder
  previewCard(e: Entry) {
    Column({ space: 6 }) {
      Stack() {
        if (e.is_dir) {
          FolderArt({ artWidth: Math.min(this.cardSize, 120) * 0.42 })
        } else {
          FileTagArt({ entry: e, artWidth: Math.min(this.cardSize, 120) * 0.28 })
        }
      }
      .width('100%')
      .aspectRatio(4 / 3)
      .borderRadius(8)
      .backgroundColor(theme.c.soft)
      Text(displayName(e.name, e.is_dir, this.showExt))
        .fontSize(Type.caption)
        .fontColor(theme.c.text)
        .maxLines(1)
        .textOverflow({ overflow: TextOverflow.Ellipsis })
        .width('100%')
    }
    .width(Math.min(this.cardSize, 120))
    .padding(theme.compact ? 6 : 8)
    .borderRadius(12)
    .backgroundColor(theme.c.surface)
    .border({ width: 1, color: theme.c.border })
  }

  build() {
    Column() {
      PageHeader({
        title: t('nav.appearance'),
        showBack: !app.wide && app.fromMore,
        onBack: () => app.go(PageId.SETTINGS_HOME)
      })
      Scroll() {
        Column({ space: 14 }) {
          this.preview()
          Column({ space: 16 }) {
            Text(t('look.accent')).fontSize(Type.callout).fontColor(theme.c.text)
            Flex({ wrap: FlexWrap.Wrap }) {
              ForEach(ACCENTS, (a: AccentSet) => {
                this.accentChip(a.key)
              }, (a: AccentSet) => a.key)
              this.accentChip(ACCENT_SYSTEM)
            }
            .width('100%')
            Row() {
              this.label('look.appearance')
              Segmented({
                options: [new SegOption('system', t('settings.followSystem')), new SegOption('light', t('look.light')),
                  new SegOption('dark', t('look.dark'))],
                selected: this.appearance,
                onSelect: (v: string) => {
                  this.appearance = v;
                  prefs.setAppearance(v);
                  app.applyAppearance();
                }
              })
            }
            .width('100%')
            Row() {
              this.label('look.density')
              Segmented({
                options: [new SegOption('comfortable', t('look.comfortable')), new SegOption('compact', t('look.compact'))],
                selected: this.density,
                onSelect: (v: string) => {
                  this.density = v;
                  prefs.setDensity(v);
                  app.applyAppearance();
                }
              })
            }
            .width('100%')
          }
          .lookCard()
          Column({ space: 16 }) {
            Row() {
              this.label('look.defaultView')
              Segmented({
                options: [new SegOption('grid', t('files.viewCards')), new SegOption('list', t('files.viewList'))],
                selected: this.defaultView,
                onSelect: (v: string) => {
                  this.defaultView = v;
                  prefs.setDefaultView(v);
                }
              })
            }
            .width('100%')
            Column({ space: 4 }) {
              Row() {
                this.label('look.defaultCardSize')
                Text(String(Math.round(this.cardSize))).fontSize(Type.footnote).fontColor(theme.c.text3).fontFeature('"tnum" on')
              }
              .width('100%')
              Slider({ value: this.cardSize, min: CARD_MIN, max: CARD_MAX, step: 1, style: SliderStyle.OutSet })
                .width('100%')
                .selectedColor(theme.c.accent)
                .trackColor(theme.c.border)
                .onChange((v: number, mode: SliderChangeMode) => {
                  this.cardSize = Math.round(v);
                  if (mode === SliderChangeMode.End || mode === SliderChangeMode.Click) {
                    prefs.setDefaultCardSize(v);
                  }
                })
              Text(t('look.defaultHelp')).fontSize(Type.caption).fontColor(theme.c.text3)
            }
            .width('100%')
            .alignItems(HorizontalAlign.Start)
            SwitchRow({ label: t('look.showHidden'), value: this.showHidden, onChange: (v: boolean) => {
              this.showHidden = v;
              prefs.setShowHidden(v);
              browser.showHidden = v;
            } })
            SwitchRow({ label: t('look.showExt'), value: this.showExt, onChange: (v: boolean) => {
              this.showExt = v;
              prefs.setShowExt(v);
              browser.showExt = v;
            } })
          }
          .lookCard()
        }
        .width('100%')
        .padding({ left: 16, right: 16, bottom: 24 })
        .constraintSize({ maxWidth: 760 })
        .alignItems(HorizontalAlign.Start)
      }
      .layoutWeight(1)
      .align(Alignment.Top)
      .scrollBar(BarState.Off)
    }
    .width('100%')
    .height('100%')
  }
}

@Extend(Column)
function lookCard() {
  .width('100%')
  .padding(16)
  .borderRadius(12)
  .backgroundColor(theme.c.surface)
  .border({ width: 1, color: theme.c.border })
  .alignItems(HorizontalAlign.Start)
}
