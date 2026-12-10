import { app, MenuItem } from '../../model/AppModel';
import { browser, Pane } from '../../model/Browser';
import { prefs } from '../../model/Prefs';
import { displayName, extraText, fileKind, kindColor } from '../../core/Browse';
import { fileIcon, formatFullTime, formatSize, formatTime } from '../../core/Format';
import { t } from '../../core/I18n';
import { Entry } from '../../core/Types';
import { listRowHeight, theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Badge2, SelectMark } from '../../components/Controls';
import { thumbs } from '../../model/Thumbs';
import { SkeletonBlock } from './Art';
import { entryMenu, openEntry } from './FileOps';

/** 可选列（右键 / 长按表头选择），名称列总在。 */
export const OPTIONAL_COLUMNS: string[] = ['time', 'size', 'kind', 'storage_class', 'hash'];
const DEFAULT_VISIBLE: string[] = ['time', 'size', 'kind'];
const DEFAULT_WIDTHS: Record<string, number> = {
  'name': 260, 'time': 150, 'size': 96, 'kind': 112, 'storage_class': 116, 'hash': 230, 'path': 260,
  'region': 140, 'created': 160
};
const MIN_WIDTH: number = 64;
const NAME_MIN: number = 160;
const SIDE: number = 12;

class SavedColumns {
  visible: string[] = [];
  widths: Record<string, number> = {};
}

/** 列表视图的列（显示哪些、各列宽度），全局一份，存在偏好里。 */
@ObservedV2
export class ListColumns {
  @Trace visible: string[] = DEFAULT_VISIBLE.slice();
  @Trace widths: Record<string, number> = {};
  private loaded: boolean = false;

  load(): void {
    if (this.loaded) {
      return;
    }
    this.loaded = true;
    try {
      if (prefs.columns.length > 0) {
        const v = JSON.parse(prefs.columns) as SavedColumns;
        if (Array.isArray(v.visible)) {
          this.visible = v.visible.filter((k: string) => OPTIONAL_COLUMNS.includes(k));
        }
        if (v.widths !== undefined && v.widths !== null) {
          const w: Record<string, number> = {};
          Object.keys(v.widths).forEach((k: string) => {
            if (typeof v.widths[k] === 'number') {
              w[k] = v.widths[k];
            }
          });
          this.widths = w;
        }
      }
    } catch (e) {
      // 用默认列
    }
  }

  private save(): void {
    const s = new SavedColumns();
    s.visible = this.visible;
    s.widths = this.widths;
    prefs.setColumns(JSON.stringify(s));
  }

  width(key: string): number {
    return this.widths[key] ?? DEFAULT_WIDTHS[key] ?? 120;
  }

  setWidth(key: string, w: number, save: boolean): void {
    const m: Record<string, number> = {};
    Object.keys(this.widths).forEach((k: string) => {
      m[k] = this.widths[k];
    });
    m[key] = Math.round(Math.max(key === 'name' ? NAME_MIN : MIN_WIDTH, Math.min(640, w)));
    this.widths = m;
    if (save) {
      this.save();
    }
  }

  toggle(key: string): void {
    if (this.visible.includes(key)) {
      this.visible = this.visible.filter((k: string) => k !== key);
    } else {
      this.visible = OPTIONAL_COLUMNS.filter((k: string) => k === key || this.visible.includes(k));
    }
    this.save();
  }

  /** 这个窗格要画的列（不含名称列）：存储桶列表是地域、创建时间；搜索结果多一列路径。 */
  columnsFor(p: Pane): string[] {
    if (p.bucketList) {
      return ['region', 'storage_class', 'created'];
    }
    const out = this.visible.slice();
    if (p.searching && p.query.trim().length > 0) {
      out.unshift('path');
    }
    return out;
  }
}

export const listColumns: ListColumns = new ListColumns();

function colLabel(key: string, bucket: boolean): string {
  if (key === 'name') {
    return bucket ? t('col.bucket') : t('col.name');
  }
  return t('col.' + key);
}

/** 排序键：列与排序键一致，路径与哈希不排序。 */
function sortKeyOf(key: string): string {
  if (key === 'name' || key === 'time' || key === 'size' || key === 'kind' || key === 'region' ||
    key === 'storage_class' || key === 'created') {
    return key;
  }
  return '';
}

function firstHash(e: Entry): string {
  const h = e.hashes;
  if (h === undefined || h === null) {
    return '';
  }
  const keys = Object.keys(h);
  for (let i = 0; i < keys.length; i++) {
    if (keys[i] === 'md5' || keys[i] === 'sha1' || keys[i] === 'sha256') {
      return keys[i] + ':' + h[keys[i]];
    }
  }
  return keys.length > 0 ? keys[0] + ':' + h[keys[0]] : '';
}

/** 一格的文字。 */
export function cellText(e: Entry, key: string): string {
  if (key === 'time') {
    return e.is_dir && (e.mod_time === undefined || e.mod_time.startsWith('0001')) ? '—' : formatFullTime(e.mod_time);
  }
  if (key === 'size') {
    return e.is_dir ? '—' : formatSize(e.size);
  }
  if (key === 'kind') {
    return t('kind.' + fileKind(e));
  }
  if (key === 'hash') {
    return firstHash(e);
  }
  if (key === 'path') {
    return e.path;
  }
  if (key === 'created') {
    const c = extraText(e, 'created');
    return c.length > 0 ? formatFullTime(c) : '—';
  }
  const v = extraText(e, key);
  return v.length > 0 ? v : '—';
}

/** 名称列前的小图标：文件夹用强调色，文件按种类着色；图片、视频有内核缩略图时显示缩略图。 */
@ComponentV2
export struct MiniIcon {
  @Param @Require entry: Entry;
  @Param bucket: boolean = false;
  @Param iconSize: number = 18;
  @Local coreThumb: string = '';

  aboutToAppear(): void {
    this.loadThumb();
  }

  @Monitor('entry')
  onEntryChange(): void {
    this.loadThumb();
  }

  private loadThumb(): void {
    const e = this.entry;
    this.coreThumb = '';
    if (this.bucket || !thumbs.wants(e)) {
      return;
    }
    const known = thumbs.peek(e, 'small');
    if (known !== undefined) {
      this.coreThumb = known;
      return;
    }
    const path = e.path;
    thumbs.get(e, 'small').then((u: string) => {
      if (this.entry.path === path) {
        this.coreThumb = u;
      }
    });
  }

  build() {
    if (this.bucket) {
      Icon({ d: Icons.database, iconSize: this.iconSize, color: theme.c.accent, weight: 1.7 })
    } else if (this.entry.is_dir) {
      Icon({ d: '', fillD: Icons.folder, iconSize: this.iconSize, color: theme.c.folder })
    } else if (this.coreThumb.length > 0) {
      Image(this.coreThumb)
        .width(this.iconSize)
        .height(this.iconSize)
        .borderRadius(4)
        .objectFit(ImageFit.Cover)
        .draggable(false)
        .onError(() => {
          this.coreThumb = '';
        })
    } else {
      Icon({ d: fileIcon(this.entry), iconSize: this.iconSize, color: kindColor(fileKind(this.entry), theme.dark), weight: 1.7 })
    }
  }
}

/**
 * 列表（详细）视图（§3）：表头列名称、修改日期、大小、种类，可选路径（搜索结果）、存储类别、哈希；
 * 点表头排序，拖动列右边缘调宽，右键或长按表头选择显示哪些列；行高随密度，斑马纹淡。
 * 窗格很窄（手机竖屏）时换成两行的紧凑行，排序在「更多」菜单里。
 */
@ComponentV2
export struct ListTable {
  @Param @Require pane: Pane;
  @Param paneWidth: number = 360;
  @Param bucket: boolean = false;
  /** 拖动调宽时的起始宽度 */
  private dragBase: number = 0;
  private scroller: ListScroller = new ListScroller();

  aboutToAppear(): void {
    listColumns.load();
  }

  private narrow(): boolean {
    return this.paneWidth < 520;
  }

  private cols(): string[] {
    return listColumns.columnsFor(this.pane);
  }

  private fixedWidth(): number {
    let w = 0;
    this.cols().forEach((k: string) => {
      w += listColumns.width(k);
    });
    return w;
  }

  private nameWidth(): number {
    const rest = this.paneWidth - SIDE * 2 - this.fixedWidth() - (this.pane.selecting ? 32 : 0) - 36;
    return Math.max(listColumns.width('name'), rest);
  }

  private tableWidth(): number {
    return Math.max(this.paneWidth, SIDE * 2 + this.nameWidth() + this.fixedWidth() + (this.pane.selecting ? 32 : 0) + 36);
  }

  private headerMenu(): void {
    if (this.pane.bucketList) {
      return;
    }
    const items: MenuItem[] = OPTIONAL_COLUMNS.map((k: string) => new MenuItem(t('col.' + k),
      listColumns.visible.includes(k) ? Icons.check : '', () => listColumns.toggle(k)));
    app.showMenu(t('col.choose'), items);
  }

  private colWidth(key: string): number {
    return key === 'name' ? this.nameWidth() : listColumns.width(key);
  }

  @Builder
  headerCell(key: string) {
    Stack({ alignContent: Alignment.End }) {
      Row({ space: 4 }) {
        Text(colLabel(key, this.bucket))
          .fontSize(Type.caption)
          .fontWeight(this.pane.sortKey === sortKeyOf(key) ? FontWeight.Medium : FontWeight.Normal)
          .fontColor(this.pane.sortKey === sortKeyOf(key) ? theme.c.text : theme.c.text2)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .flexShrink(1)
        if (sortKeyOf(key).length > 0 && this.pane.sortKey === sortKeyOf(key)) {
          Icon({ d: this.pane.sortDesc ? Icons.chevronDown : Icons.chevronUp, iconSize: 12, color: theme.c.text2, weight: 2 })
        }
      }
      .width('100%')
      .height('100%')
      .padding({ left: 8, right: 12 })
      .onClick(() => {
        const k = sortKeyOf(key);
        if (k.length > 0) {
          this.pane.setSort(k);
        }
      })
      // 列右边缘：拖动调宽
      Stack() {
        Row().width(1).height(14).backgroundColor(theme.c.border)
      }
      .width(10)
      .height('100%')
      .gesture(
        PanGesture({ direction: PanDirection.Horizontal, distance: 1 })
          .onActionStart(() => {
            this.dragBase = key === 'name' ? this.nameWidth() : listColumns.width(key);
          })
          .onActionUpdate((ev: GestureEvent) => {
            listColumns.setWidth(key, this.dragBase + ev.offsetX, false);
          })
          .onActionEnd(() => {
            listColumns.setWidth(key, listColumns.width(key), true);
          })
      )
    }
    .width(this.colWidth(key))
    .height('100%')
  }

  @Builder
  header() {
    Row() {
      if (this.pane.selecting) {
        Row().width(32)
      }
      Row().width(36)
      this.headerCell('name')
      ForEach(this.cols(), (k: string) => {
        this.headerCell(k)
      }, (k: string) => 'h' + k)
    }
    .width(this.tableWidth())
    .height(30)
    .padding({ left: SIDE, right: SIDE })
    .border({ width: { bottom: 1 }, color: theme.c.border })
    .backgroundColor(theme.c.surface)
    .gesture(LongPressGesture().onAction(() => this.headerMenu()))
    .onMouse((ev: MouseEvent) => {
      if (ev.button === MouseButton.Right && ev.action === MouseAction.Release) {
        this.headerMenu();
      }
    })
  }

  @Builder
  row(e: Entry, i: number) {
    Row() {
      if (this.pane.selecting) {
        Stack() {
          SelectMark({ on: this.pane.isSelected(e.path), markSize: 18 })
        }
        .width(32)
      }
      Stack() {
        MiniIcon({ entry: e, bucket: this.bucket })
      }
      .width(36)
      Row({ space: 6 }) {
        Text(displayName(e.name, e.is_dir, browser.showExt))
          .fontSize(Type.footnote)
          .fontColor(this.pane.isSelected(e.path) ? theme.c.accentInk : theme.c.text)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .flexShrink(1)
        if ((e.status ?? 'ok') !== 'ok' && (e.status ?? '').length > 0) {
          Badge2({ text: t('status.' + (e.status ?? '')), color: e.status === 'auth_expired' ? theme.c.warning : theme.c.danger })
        }
      }
      .width(this.nameWidth())
      .padding({ left: 8, right: 12 })
      ForEach(this.cols(), (k: string) => {
        Text(cellText(e, k))
          .fontSize(Type.caption)
          .fontColor(theme.c.text2)
          .fontFeature('"tnum" on')
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .textAlign(k === 'size' ? TextAlign.End : TextAlign.Start)
          .width(listColumns.width(k))
          .padding({ left: 8, right: 12 })
      }, (k: string) => 'c' + k)
    }
    .width(this.tableWidth())
    .height(listRowHeight())
    .padding({ left: SIDE, right: SIDE })
    .backgroundColor(this.pane.isSelected(e.path) ? theme.c.accentSoft : (i % 2 === 1 ? theme.c.zebra : Color.Transparent))
    .onClick(() => openEntry(this.pane, e))
    .draggable(browser.tab.panes.length > 1 && !this.bucket && e.kind === undefined)
    .onDragStart(() => {
      browser.dragFrom = this.pane.id;
      browser.dragPaths = this.pane.selecting && this.pane.isSelected(e.path) ? this.pane.selected.slice() : [e.path];
    })
    .gesture(LongPressGesture().onAction(() => {
      if (this.pane.selecting || this.pane.atRoot) {
        entryMenu(this.pane, e);
      } else {
        this.pane.startSelect(e.path);
      }
    }))
    .onMouse((ev: MouseEvent) => {
      if (ev.button === MouseButton.Right && ev.action === MouseAction.Release) {
        entryMenu(this.pane, e);
      }
    })
  }

  @Builder
  compactRow(e: Entry) {
    Row({ space: 12 }) {
      if (this.pane.selecting) {
        SelectMark({ on: this.pane.isSelected(e.path), markSize: 20 })
      }
      Stack() {
        MiniIcon({ entry: e, bucket: this.bucket, iconSize: 22 })
      }
      .width(36)
      .height(36)
      .borderRadius(9)
      .backgroundColor(theme.c.soft)
      Column({ space: 2 }) {
        Row({ space: 6 }) {
          Text(displayName(e.name, e.is_dir, browser.showExt))
            .fontSize(Type.callout)
            .fontColor(this.pane.isSelected(e.path) ? theme.c.accentInk : theme.c.text)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
            .flexShrink(1)
          if ((e.status ?? 'ok') !== 'ok' && (e.status ?? '').length > 0) {
            Badge2({ text: t('status.' + (e.status ?? '')), color: e.status === 'auth_expired' ? theme.c.warning : theme.c.danger })
          }
        }
        Text(this.compactSub(e))
          .fontSize(Type.caption)
          .fontColor(theme.c.text3)
          .fontFeature('"tnum" on')
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
      if (!this.pane.selecting) {
        Stack() {
          Icon({ d: '', fillD: Icons.moreVFill, iconSize: 18, color: theme.c.text3 })
        }
        .width(36)
        .height(36)
        .borderRadius(8)
        .accessibilityText(t('common.more'))
        .stateStyles({ pressed: { .backgroundColor(theme.c.pressed) } })
        .onClick(() => entryMenu(this.pane, e))
      }
    }
    .width('100%')
    .height(theme.compact ? 52 : 60)
    .padding({ left: 16, right: 6 })
    .backgroundColor(this.pane.isSelected(e.path) ? theme.c.accentSoft : Color.Transparent)
    .onClick(() => openEntry(this.pane, e))
    .gesture(LongPressGesture().onAction(() => {
      if (this.pane.selecting) {
        entryMenu(this.pane, e);
      } else {
        this.pane.startSelect(e.path);
      }
    }))
  }

  private compactSub(e: Entry): string {
    if (this.pane.searching && this.pane.query.trim().length > 0) {
      return e.path;
    }
    if (this.bucket) {
      const parts = [extraText(e, 'region'), extraText(e, 'storage_class')].filter((x: string) => x.length > 0);
      return parts.join(' · ');
    }
    return e.is_dir ? formatTime(e.mod_time) : formatSize(e.size) + ' · ' + formatTime(e.mod_time);
  }

  build() {
    if (this.narrow()) {
      List({ scroller: this.scroller, initialIndex: this.pane.scrollIndex.get(this.pane.path) ?? 0 }) {
        ForEach(this.pane.shown(), (e: Entry) => {
          ListItem() {
            this.compactRow(e)
          }
        }, (e: Entry) => 'c:' + e.path + ':' + (e.mod_time ?? '') + ':' + (e.size ?? 0) + ':' + (e.status ?? ''))
      }
      .divider({ strokeWidth: 0.5, color: theme.c.border, startMargin: 64 })
      .width('100%')
      .height('100%')
      .edgeEffect(EdgeEffect.Spring, { alwaysEnabled: true })
      .onScrollIndex((first: number) => {
        this.pane.scrollIndex.set(this.pane.path, first);
      })
      .onReachEnd(() => this.pane.loadMore())
    } else {
      Scroll() {
        Column() {
          this.header()
          List({ scroller: this.scroller, initialIndex: this.pane.scrollIndex.get(this.pane.path) ?? 0 }) {
            ForEach(this.pane.shown(), (e: Entry, i: number) => {
              ListItem() {
                this.row(e, i)
              }
            }, (e: Entry, i: number) => 'l:' + i + ':' + e.path + ':' + (e.mod_time ?? '') + ':' + (e.size ?? 0) + ':' + (e.status ?? ''))
          }
          .width(this.tableWidth())
          .layoutWeight(1)
          .edgeEffect(EdgeEffect.Spring, { alwaysEnabled: true })
          .onScrollIndex((first: number) => {
            this.pane.scrollIndex.set(this.pane.path, first);
          })
          .onReachEnd(() => this.pane.loadMore())
        }
        .width(this.tableWidth())
        .height('100%')
        .alignItems(HorizontalAlign.Start)
      }
      .scrollable(ScrollDirection.Horizontal)
      .scrollBar(BarState.Auto)
      .edgeEffect(EdgeEffect.None)
      .width('100%')
      .height('100%')
      .align(Alignment.TopStart)
    }
  }
}

/** 骨架行（没缓存过的目录读取中）。 */
@ComponentV2
export struct SkeletonRows {
  @Param narrow: boolean = false;

  private rows(): number[] {
    return [0, 1, 2, 3, 4, 5, 6, 7, 8, 9];
  }

  build() {
    Column() {
      ForEach(this.rows(), (i: number) => {
        Row({ space: 12 }) {
          SkeletonBlock({ blockWidth: this.narrow ? 36 : 18, blockHeight: this.narrow ? 36 : 18, radius: this.narrow ? 9 : 4 })
          Column({ space: 6 }) {
            SkeletonBlock({ blockWidth: `${40 + (i * 17) % 35}%`, blockHeight: 11 })
            if (this.narrow) {
              SkeletonBlock({ blockWidth: '28%', blockHeight: 9 })
            }
          }
          .layoutWeight(1)
          .alignItems(HorizontalAlign.Start)
          if (!this.narrow) {
            SkeletonBlock({ blockWidth: 110, blockHeight: 10 })
            SkeletonBlock({ blockWidth: 60, blockHeight: 10 })
          }
        }
        .width('100%')
        .height(this.narrow ? 60 : listRowHeight())
        .padding({ left: 16, right: 16 })
        .backgroundColor(i % 2 === 1 && !this.narrow ? theme.c.zebra : Color.Transparent)
      }, (i: number) => 'sr' + i)
    }
    .width('100%')
    .layoutWeight(1)
    .padding({ top: this.narrow ? 4 : 30 })
  }
}
