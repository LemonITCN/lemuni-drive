import { browser, Pane } from '../../model/Browser';
import { saveToDevice } from '../../model/FileActions';
import { displayName, extraText, gridColumnCount } from '../../core/Browse';
import { formatSize, formatTime } from '../../core/Format';
import { t } from '../../core/I18n';
import { Entry } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { SelectMark } from '../../components/Controls';
import { EntryArt, SkeletonBlock } from './Art';
import { entryMenu, openEntry } from './FileOps';

/** 卡片间距与内容区左右留白。 */
const GAP: number = 12;
const SIDE: number = 16;

/** 卡片的次要信息：存储桶是「地域 · 存储类别」，目录是修改时间，文件是「大小 · 修改时间」。 */
export function cardSub(e: Entry, bucket: boolean): string {
  if (bucket) {
    const parts = [extraText(e, 'region'), extraText(e, 'storage_class')].filter((x: string) => x.length > 0);
    return parts.length > 0 ? parts.join(' · ') : formatTime(e.mod_time);
  }
  if (e.is_dir) {
    return formatTime(e.mod_time);
  }
  return formatSize(e.size) + ' · ' + formatTime(e.mod_time);
}

/** 卡片列宽：宽窗格按用户设的卡片宽度排（连续可调）；手机等窄窗格按列数铺满。 */
export class GridLayout {
  template: string = '1fr';
  gridWidth: number = 0;
  cardWidth: number = 140;
}

export function gridLayout(paneWidth: number, cardSize: number): GridLayout {
  const avail = Math.max(0, paneWidth - SIDE * 2);
  const n = gridColumnCount(avail, cardSize, GAP);
  const out = new GridLayout();
  const cols: string[] = [];
  for (let i = 0; i < n; i++) {
    cols.push('1fr');
  }
  out.template = cols.join(' ');
  if (paneWidth < 600) {
    out.gridWidth = avail;
    out.cardWidth = (avail - GAP * (n - 1)) / n;
  } else {
    out.gridWidth = Math.min(avail, n * cardSize + (n - 1) * GAP);
    out.cardWidth = (out.gridWidth - GAP * (n - 1)) / n;
  }
  return out;
}

/** 卡片视图（§3）：网格自适应列数，卡片大小 96–240 连续可调（滑块、Ctrl + = / −、双指捏合）。 */
@ComponentV2
export struct CardGrid {
  @Param @Require pane: Pane;
  @Param paneWidth: number = 360;
  @Param bucket: boolean = false;
  private scroller: Scroller = new Scroller();
  private pinchBase: number = 0;

  aboutToAppear(): void {
    const idx = this.pane.scrollIndex.get(this.pane.path) ?? 0;
    if (idx > 0) {
      setTimeout(() => {
        this.scroller.scrollToIndex(idx);
      }, 0);
    }
  }

  build() {
    Grid(this.scroller) {
      ForEach(this.pane.shown(), (e: Entry) => {
        GridItem() {
          EntryCard({ pane: this.pane, entry: e, bucket: this.bucket, cardWidth: gridLayout(this.paneWidth, this.pane.cardSize).cardWidth })
        }
      }, (e: Entry) => 'g:' + e.path + ':' + (e.mod_time ?? '') + ':' + (e.size ?? 0) + ':' + (e.status ?? ''))
    }
    .columnsTemplate(gridLayout(this.paneWidth, this.pane.cardSize).template)
    .columnsGap(GAP)
    .rowsGap(GAP)
    .padding({
      left: SIDE, top: 12, bottom: 24,
      right: Math.max(SIDE, this.paneWidth - SIDE - gridLayout(this.paneWidth, this.pane.cardSize).gridWidth)
    })
    .width('100%')
    .height('100%')
    .edgeEffect(EdgeEffect.Spring, { alwaysEnabled: true })
    .onScrollIndex((first: number) => {
      this.pane.scrollIndex.set(this.pane.path, first);
    })
    .onReachEnd(() => this.pane.loadMore())
    .parallelGesture(
      PinchGesture({ fingers: 2 })
        .onActionStart(() => {
          this.pinchBase = this.pane.cardSize;
        })
        .onActionUpdate((ev: GestureEvent) => {
          if (this.pinchBase > 0) {
            this.pane.setCardSize(this.pinchBase * ev.scale, false);
          }
        })
        .onActionEnd(() => {
          this.pinchBase = 0;
          this.pane.setCardSize(this.pane.cardSize, true);
        })
    )
  }
}

/** 一张卡片：缩略图区（4:3）+ 名称 + 次要信息；鼠标悬停在右上角出现下载 / 更多。 */
@ComponentV2
export struct EntryCard {
  @Param @Require pane: Pane;
  @Param @Require entry: Entry;
  @Param bucket: boolean = false;
  @Param cardWidth: number = 140;
  @Local hovered: boolean = false;

  private selected(): boolean {
    return this.pane.isSelected(this.entry.path);
  }

  /** 分屏时可以拖到另一个窗格（存储桶与存储不能拖） */
  private dragEnabled(): boolean {
    return browser.tab.panes.length > 1 && !this.bucket && this.entry.kind === undefined;
  }

  build() {
    Column({ space: 8 }) {
      Stack({ alignContent: Alignment.TopEnd }) {
        EntryArt({ entry: this.entry, bucket: this.bucket, areaWidth: this.cardWidth })
        if (this.pane.selecting) {
          Stack() {
            SelectMark({ on: this.selected(), markSize: 20 })
          }
          .position({ x: 6, y: 6 })
        } else if (this.hovered && !this.bucket) {
          Row({ space: 4 }) {
            if (!this.entry.is_dir) {
              QuickBtn({ icon: Icons.download, label: t('files.saveToDevice'), onTap: () => saveToDevice(this.entry) })
            }
            QuickBtn({ icon: '', fill: Icons.moreFill, label: t('common.more'), onTap: () => entryMenu(this.pane, this.entry) })
          }
          .margin({ top: 6, right: 6 })
        }
      }
      .width('100%')
      .aspectRatio(4 / 3)
      .borderRadius(10)
      .backgroundColor(theme.c.soft)
      .clip(true)
      Row({ space: 2 }) {
        Column({ space: 2 }) {
          Text(displayName(this.entry.name, this.entry.is_dir, browser.showExt))
            .fontSize(this.cardWidth < 120 ? Type.caption : Type.footnote)
            .fontWeight(FontWeight.Medium)
            .fontColor(this.selected() ? theme.c.accentInk : theme.c.text)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
          Text(cardSub(this.entry, this.bucket))
            .fontSize(11)
            .fontColor(theme.c.text3)
            .fontFeature('"tnum" on')
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
        if (!this.pane.selecting && this.cardWidth >= 110) {
          Stack() {
            Icon({ d: '', fillD: Icons.moreVFill, iconSize: 16, color: theme.c.text3 })
          }
          .width(26)
          .height(30)
          .borderRadius(8)
          .accessibilityText(t('common.more'))
          .stateStyles({ pressed: { .backgroundColor(theme.c.pressed) } })
          .onClick(() => entryMenu(this.pane, this.entry))
        }
      }
      .width('100%')
      .padding({ left: 2 })
    }
    .width('100%')
    .padding(8)
    .borderRadius(12)
    .backgroundColor(this.selected() ? theme.c.accentSoft : theme.c.surface)
    .border({ width: 1, color: this.selected() ? theme.c.accent : theme.c.border })
    .shadow(this.hovered ? { radius: 24, color: theme.c.shadowStrong, offsetY: 8 } :
      { radius: 2, color: theme.c.shadow, offsetY: 1 })
    .animation({ duration: 120 })
    .onHover((h: boolean) => {
      this.hovered = h;
    })
    .onClick(() => openEntry(this.pane, this.entry))
    .draggable(this.dragEnabled())
    .onDragStart(() => {
      browser.dragFrom = this.pane.id;
      browser.dragPaths = this.pane.selecting && this.selected() ? this.pane.selected.slice() : [this.entry.path];
    })
    .gesture(LongPressGesture().onAction(() => {
      if (this.pane.selecting || this.pane.atRoot) {
        entryMenu(this.pane, this.entry);
      } else {
        this.pane.startSelect(this.entry.path);
      }
    }))
    .onMouse((ev: MouseEvent) => {
      if (ev.button === MouseButton.Right && ev.action === MouseAction.Release) {
        entryMenu(this.pane, this.entry);
      }
    })
  }
}

@ComponentV2
struct QuickBtn {
  @Param @Require icon: string;
  @Param fill: string = '';
  @Param label: string = '';
  @Event onTap: () => void = () => {};

  build() {
    Stack() {
      Icon({ d: this.icon, fillD: this.fill, iconSize: 15, color: theme.c.text })
    }
    .width(28)
    .height(28)
    .borderRadius(8)
    .backgroundColor(theme.c.surface)
    .shadow({ radius: 6, color: theme.c.shadow, offsetY: 1 })
    .accessibilityText(this.label)
    .onClick(() => this.onTap())
  }
}

/** 骨架卡片（没缓存过的目录读取中，§6）。 */
@ComponentV2
export struct SkeletonGrid {
  @Param paneWidth: number = 360;
  @Param cardSize: number = 140;

  private slots(): number[] {
    const l = gridLayout(this.paneWidth, this.cardSize);
    const cols = l.template.split(' ').length;
    const out: number[] = [];
    for (let i = 0; i < cols * 3; i++) {
      out.push(i);
    }
    return out;
  }

  build() {
    Grid() {
      ForEach(this.slots(), (i: number) => {
        GridItem() {
          Column({ space: 8 }) {
            SkeletonBlock({ blockWidth: '100%', blockHeight: gridLayout(this.paneWidth, this.cardSize).cardWidth * 0.75 - 16, radius: 10 })
            SkeletonBlock({ blockWidth: '72%', blockHeight: 11 })
            SkeletonBlock({ blockWidth: '44%', blockHeight: 9 })
          }
          .alignItems(HorizontalAlign.Start)
          .width('100%')
          .padding(8)
          .borderRadius(12)
          .backgroundColor(theme.c.surface)
          .border({ width: 1, color: theme.c.border })
        }
      }, (i: number) => 'sk' + i)
    }
    .columnsTemplate(gridLayout(this.paneWidth, this.cardSize).template)
    .columnsGap(GAP)
    .rowsGap(GAP)
    .padding({
      left: SIDE, top: 12,
      right: Math.max(SIDE, this.paneWidth - SIDE - gridLayout(this.paneWidth, this.cardSize).gridWidth)
    })
    .width('100%')
    .layoutWeight(1)
    .enableScrollInteraction(false)
  }
}
