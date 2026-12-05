import { app, MenuItem } from '../../model/AppModel';
import { browser, Pane } from '../../model/Browser';
import { pickFilesAndUpload, shareFiles } from '../../model/FileActions';
import { CARD_MAX, CARD_MIN, depthOf, parsePathList, tabTitle } from '../../core/Browse';
import { openShare, openShareIfLink } from '../../model/ShareOpen';
import { Crumb, crumbs, formatSize } from '../../core/Format';
import { t } from '../../core/I18n';
import { Entry } from '../../core/Types';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Btn, BtnKind, EmptyState, IconBtn } from '../../components/Controls';
import { EmptyArt, TopProgress } from './Art';
import { CardGrid, SkeletonGrid } from './CardGrid';
import { ListTable, SkeletonRows } from './ListTable';
import { StorageOverview } from './StorageCards';
import { addMenu, removeEntries, sortMenu, startPick } from './FileOps';

/**
 * 一个浏览窗格（§2–§6）：顶栏（后退前进、面包屑、当前目录搜索、卡片 / 列表切换、卡片大小、分屏）、
 * 内容（存储总览 / 骨架 / 失败 / 空目录 / 卡片 / 列表）、剪贴板条、多选操作条。
 * 手机与窄窗格用紧凑顶栏（标题 + 图标按钮，面包屑在下一行）。
 */
@ComponentV2
export struct PaneView {
  @Param @Require pane: Pane;
  @Param paneIndex: number = 0;
  /** 这个标签分屏了（显示焦点线） */
  @Param split: boolean = false;
  @Param focused: boolean = true;
  /** 手机布局（没有标签与分屏） */
  @Param phone: boolean = false;
  /** 第一次布局前的宽度估计（之后按实际尺寸） */
  @Param initialWidth: number = 0;
  @Local paneWidth: number = 360;
  /** 卡片大小滑块条（顶栏放不下滑块时） */
  @Local sizeBar: boolean = false;
  @Local pulling: boolean = false;
  @Local searchText: string = '';

  aboutToAppear(): void {
    browser.ensureLoaded(this.pane);
    this.searchText = this.pane.query;
    if (this.initialWidth > 0) {
      this.paneWidth = this.initialWidth;
    } else if (this.phone) {
      this.paneWidth = app.windowWidth;
    }
  }

  private wideBar(): boolean {
    return !this.phone && this.paneWidth >= 640;
  }

  private items(): Entry[] {
    return this.pane.shown();
  }

  private title(): string {
    if (this.pane.atRoot) {
      return t('files.storages');
    }
    const parts = this.pane.path.split('/').filter((x: string) => x.length > 0);
    return parts[parts.length - 1];
  }

  private subtitle(): string {
    if (this.pane.selecting) {
      return '';
    }
    const qt = this.pane.quota;
    if (qt !== null && (qt.total ?? 0) > 0) {
      return t('files.quota', formatSize(qt.used), formatSize(qt.total));
    }
    if (this.pane.bucketList) {
      return t('storage.buckets', this.pane.entries.length);
    }
    return '';
  }

  private focusMe(): void {
    browser.focusPane(this.paneIndex);
  }

  private moreMenu(): void {
    const p = this.pane;
    const items: MenuItem[] = [];
    if (!p.atRoot) {
      items.push(new MenuItem(t('files.sortBy'), Icons.sort, () => sortMenu(p)));
      if (p.view === 'grid') {
        items.push(new MenuItem(t('files.cardSize'), Icons.zoomIn, () => {
          this.sizeBar = !this.sizeBar;
        }));
      }
      items.push(new MenuItem(t('files.selectAll'), Icons.listCheck, () => p.selectAll()));
      items.push(new MenuItem(t('clip.paste'), Icons.paste, () => browser.paste(p)));
      items.push(new MenuItem(t('clip.copyDirPath'), Icons.link, () => app.copy(p.path, t('clip.pathCopied'))));
    }
    items.push(new MenuItem(t('shareOpen.title'), Icons.link, () => openShare('')));
    items.push(new MenuItem(t('common.refresh'), Icons.refresh, () => {
      if (p.atRoot) {
        app.refreshStorages();
      } else {
        p.load(true);
      }
    }));
    if (app.wide && !this.phone) {
      items.push(new MenuItem(t('tabs.new'), Icons.tabs, () => browser.newTab()));
      items.push(new MenuItem(this.split ? t('split.close') : t('split.open'), Icons.columns, () => browser.toggleSplit()));
    }
    app.showMenu(tabTitle(p.path, t('files.storages')), items);
  }

  // ---------------- 顶栏 ----------------

  @Builder
  viewToggle() {
    Row({ space: 2 }) {
      ViewSeg({ icon: Icons.grid, on: this.pane.view === 'grid', label: t('files.viewCards'), onTap: () => this.pane.setView('grid') })
      ViewSeg({ icon: Icons.list, on: this.pane.view === 'list', label: t('files.viewList'), onTap: () => this.pane.setView('list') })
    }
    .padding(2)
    .borderRadius(10)
    .backgroundColor(theme.c.soft)
  }

  @Builder
  sizeSlider(inline: boolean) {
    Row({ space: 6 }) {
      Icon({ d: Icons.grid, iconSize: 12, color: theme.c.text3 })
      Slider({ value: this.pane.cardSize, min: CARD_MIN, max: CARD_MAX, step: 1, style: SliderStyle.InSet })
        .width(inline ? 96 : Math.max(80, this.paneWidth - 170))
        .trackThickness(4)
        .selectedColor(theme.c.accent)
        .trackColor(theme.c.border)
        .blockColor(theme.c.surface)
        .onChange((v: number, mode: SliderChangeMode) => {
          this.pane.setCardSize(v, mode === SliderChangeMode.End || mode === SliderChangeMode.Click);
        })
        .accessibilityText(t('files.cardSize'))
      Icon({ d: Icons.grid, iconSize: 17, color: theme.c.text3 })
    }
  }

  @Builder
  crumbRow(compact: boolean) {
    Row({ space: 2 }) {
      ForEach(crumbs(this.pane.path), (c: Crumb, i: number) => {
        if (i > 0) {
          Icon({ d: Icons.chevronRight, iconSize: 12, color: theme.c.text3, weight: 2 })
        }
        Text(i === 0 ? t('files.storages') : c.name)
          .fontSize(Type.footnote)
          .fontWeight(c.path === this.pane.path ? FontWeight.Bold : FontWeight.Normal)
          .fontColor(c.path === this.pane.path ? theme.c.text : theme.c.text2)
          .padding({ left: 8, right: 8, top: 4, bottom: 4 })
          .borderRadius(8)
          .backgroundColor(c.path === this.pane.path ? theme.c.soft : Color.Transparent)
          .maxLines(1)
          .onClick(() => {
            if (c.path !== this.pane.path) {
              this.pane.open(c.path);
            }
          })
      }, (c: Crumb) => c.path)
    }
    .padding({ left: compact ? 12 : 0, right: 8 })
  }

  @Builder
  breadcrumb(compact: boolean) {
    if (compact) {
      Scroll() {
        this.crumbRow(true)
      }
      .scrollable(ScrollDirection.Horizontal)
      .scrollBar(BarState.Off)
      .height(32)
      .width('100%')
      .align(Alignment.Start)
    } else {
      Scroll() {
        this.crumbRow(false)
      }
      .scrollable(ScrollDirection.Horizontal)
      .scrollBar(BarState.Off)
      .height(32)
      .layoutWeight(1)
      .align(Alignment.Start)
    }
  }

  @Builder
  searchBox(w: Length) {
    Search({ value: this.searchText, placeholder: this.pane.atRoot ? t('files.searchAll') : t('files.searchHere') })
      .width(w)
      .height(34)
      .borderRadius(999)
      .fontColor(theme.c.text)
      .placeholderColor(theme.c.text3)
      .placeholderFont({ size: Type.footnote })
      .textFont({ size: Type.footnote })
      .backgroundColor(theme.c.soft)
      .onFocus(() => {
        browser.textFocus = true;
      })
      .onBlur(() => {
        browser.textFocus = false;
      })
      .onChange((v: string) => {
        this.searchText = v;
        if (v.trim().length === 0 && this.pane.query.length > 0) {
          this.pane.closeSearch();
          this.pane.searching = !this.wideBar();
        }
      })
      .onSubmit((v: string) => {
        this.pane.searching = true;
        this.pane.search(v);
      })
  }

  @Builder
  wideToolbar() {
    Row({ space: 4 }) {
      IconBtn({ icon: Icons.chevronLeft, label: t('common.back'), disabled: !this.pane.canBack(), onTap: () => this.pane.goBack() })
      IconBtn({ icon: Icons.chevronRight, label: t('files.forward'), disabled: !this.pane.canForward(), onTap: () => this.pane.goForward() })
      this.breadcrumb(false)
      if (this.pane.refreshing || this.pane.searchBusy) {
        LoadingProgress().width(18).height(18).color(theme.c.text3)
      }
      if (this.paneWidth >= 760) {
        this.searchBox(this.paneWidth >= 980 ? 220 : 170)
      } else {
        IconBtn({ icon: Icons.search, active: this.pane.searching, label: t('common.search'), onTap: () => {
          if (this.pane.searching) {
            this.pane.closeSearch();
            this.searchText = '';
          } else {
            this.pane.openSearch();
          }
        } })
      }
      if (!this.pane.atRoot) {
        this.viewToggle()
        if (this.pane.view === 'grid' && this.paneWidth >= 900) {
          this.sizeSlider(true)
        } else if (this.pane.view === 'grid') {
          IconBtn({ icon: Icons.zoomIn, active: this.sizeBar, label: t('files.cardSize'), onTap: () => {
            this.sizeBar = !this.sizeBar;
          } })
        }
      }
      if (app.wide) {
        IconBtn({ icon: Icons.columns, active: this.split, label: this.split ? t('split.close') : t('split.open'),
          onTap: () => browser.toggleSplit() })
      }
      IconBtn({ icon: Icons.link, label: t('shareOpen.title'), onTap: () => openShare('') })
      if (!this.pane.atRoot && !this.pane.bucketList) {
        IconBtn({ icon: Icons.plus, label: t('files.add'), onTap: () => addMenu(this.pane) })
      }
      IconBtn({ icon: '', fillIcon: Icons.moreFill, label: t('common.more'), onTap: () => this.moreMenu() })
    }
    .width('100%')
    .height(52)
    .padding({ left: 8, right: 8 })
  }

  @Builder
  compactToolbar() {
    Row({ space: 2 }) {
      if (!this.pane.atRoot) {
        IconBtn({ icon: Icons.chevronLeft, label: t('common.back'), onTap: () => this.pane.up() })
      }
      Column({ space: 1 }) {
        Text(this.pane.selecting ? t('files.selectedN', this.pane.selected.length) : this.title())
          .fontSize(this.phone ? Type.title : Type.headline)
          .fontWeight(FontWeight.Bold)
          .fontColor(theme.c.text)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
        if (this.subtitle().length > 0) {
          Text(this.subtitle())
            .fontSize(Type.caption)
            .fontColor(theme.c.text3)
            .fontFeature('"tnum" on')
            .maxLines(1)
        }
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
      .padding({ left: this.pane.atRoot ? 8 : 0 })
      if (this.pane.refreshing || this.pane.searchBusy) {
        LoadingProgress().width(18).height(18).color(theme.c.text3)
      }
      IconBtn({ icon: Icons.search, active: this.pane.searching, label: t('common.search'), onTap: () => {
        if (this.pane.searching) {
          this.pane.closeSearch();
          this.searchText = '';
        } else {
          this.pane.openSearch();
        }
      } })
      if (!this.pane.atRoot) {
        IconBtn({ icon: this.pane.view === 'grid' ? Icons.list : Icons.grid,
          label: this.pane.view === 'grid' ? t('files.viewList') : t('files.viewCards'),
          onTap: () => this.pane.setView(this.pane.view === 'grid' ? 'list' : 'grid') })
      }
      if (app.wide && !this.phone) {
        IconBtn({ icon: Icons.columns, active: this.split, label: this.split ? t('split.close') : t('split.open'),
          onTap: () => browser.toggleSplit() })
      }
      if (!this.pane.atRoot && !this.pane.bucketList) {
        IconBtn({ icon: Icons.plus, label: t('files.add'), onTap: () => addMenu(this.pane) })
      }
      IconBtn({ icon: '', fillIcon: Icons.moreVFill, label: t('common.more'), onTap: () => this.moreMenu() })
    }
    .width('100%')
    .height(56)
    .padding({ left: 8, right: 4 })
  }

  // ---------------- 内容 ----------------

  @Builder
  loadingView() {
    Column() {
      Row({ space: 8 }) {
        LoadingProgress().width(16).height(16).color(theme.c.text3)
        Text(t('files.reading', tabTitle(this.pane.path, t('files.storages'))))
          .fontSize(Type.footnote)
          .fontColor(theme.c.text2)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .flexShrink(1)
        if (this.pane.slow) {
          Blank()
          Text(t('files.slow')).fontSize(Type.caption).fontColor(theme.c.warning).maxLines(1).flexShrink(1)
          Btn({ label: t('common.cancel'), small: true, onTap: () => this.pane.cancel() })
        }
      }
      .width('100%')
      .padding({ left: 16, right: 16, top: 8, bottom: 4 })
      if (this.pane.view === 'grid') {
        SkeletonGrid({ paneWidth: this.paneWidth, cardSize: this.pane.cardSize })
      } else {
        SkeletonRows({ narrow: this.paneWidth < 520 })
      }
    }
    .width('100%')
    .layoutWeight(1)
  }

  @Builder
  emptyView() {
    Column({ space: 12 }) {
      EmptyArt()
      Text(t('files.empty')).fontSize(Type.callout).fontWeight(FontWeight.Medium).fontColor(theme.c.text)
      Text(this.phone ? t('files.emptyHintPhone') : t('files.emptyHint'))
        .fontSize(Type.footnote)
        .fontColor(theme.c.text3)
        .textAlign(TextAlign.Center)
      Row({ space: 8 }) {
        Btn({ label: t('files.uploadFiles'), icon: Icons.upload, small: true, kind: BtnKind.PRIMARY,
          onTap: () => pickFilesAndUpload(this.pane.path) })
        if (browser.clip !== null) {
          Btn({ label: t('clip.paste'), icon: Icons.paste, small: true, onTap: () => browser.paste(this.pane) })
        }
      }
      .margin({ top: 4 })
    }
    .width('100%')
    .layoutWeight(1)
    .padding(32)
    .justifyContent(FlexAlign.Center)
  }

  @Builder
  body() {
    if (this.pane.view === 'grid') {
      CardGrid({ pane: this.pane, paneWidth: this.paneWidth, bucket: this.pane.bucketList })
    } else {
      ListTable({ pane: this.pane, paneWidth: this.paneWidth, bucket: this.pane.bucketList })
    }
  }

  @Builder
  content() {
    if (this.pane.atRoot && !(this.pane.searching && this.pane.query.trim().length > 0)) {
      if (app.storages.length === 0 && app.remotes.length === 0) {
        EmptyState({
          icon: Icons.drive, title: t('files.noStorages'), message: t('files.noStoragesHint'), action: t('storages.add'),
          onAction: () => app.requestStorage('add')
        })
          .layoutWeight(1)
      } else {
        Column() {
          StorageOverview({ paneWidth: this.paneWidth })
        }
        .width('100%')
        .layoutWeight(1)
      }
    } else if (this.pane.searching && this.pane.query.trim().length > 0) {
      if (this.items().length === 0 && this.pane.searchBusy) {
        this.loadingView()
      } else if (this.items().length === 0) {
        EmptyState({ icon: Icons.search, title: t('files.noResults') }).layoutWeight(1)
      } else {
        Column() {
          this.body()
        }
        .width('100%')
        .layoutWeight(1)
      }
    } else if (this.pane.loading) {
      this.loadingView()
    } else if (this.pane.cancelled) {
      EmptyState({
        icon: Icons.clock, title: t('files.cancelled'), action: t('common.retry'), onAction: () => this.pane.load(false)
      })
        .layoutWeight(1)
    } else if (this.pane.error.length > 0 && this.pane.entries.length === 0) {
      EmptyState({
        icon: Icons.warning, title: t('files.loadFailed'), message: this.pane.error, action: t('common.retry'), danger: true,
        onAction: () => this.pane.load(false)
      })
        .layoutWeight(1)
    } else if (this.items().length === 0) {
      this.emptyView()
    } else {
      Refresh({ refreshing: this.pulling }) {
        this.body()
      }
      .onRefreshing(async () => {
        this.pulling = true;
        await this.pane.load(true);
        this.pulling = false;
      })
      .layoutWeight(1)
    }
  }

  @Builder
  errorBanner() {
    Row({ space: 8 }) {
      Icon({ d: Icons.warning, iconSize: 15, color: theme.c.warning })
      Text(t('files.refreshFailed', this.pane.error))
        .fontSize(Type.caption)
        .fontColor(theme.c.text2)
        .maxLines(2)
        .layoutWeight(1)
      Text(t('common.retry'))
        .fontSize(Type.caption)
        .fontWeight(FontWeight.Medium)
        .fontColor(theme.c.accentInk)
        .onClick(() => this.pane.load(false))
    }
    .width('100%')
    .padding({ left: 16, right: 16, top: 8, bottom: 8 })
    .backgroundColor(theme.c.warnSoft)
  }

  @Builder
  clipBar() {
    Row({ space: 8 }) {
      Icon({ d: browser.clip?.mode === 'move' ? Icons.move : Icons.copy, iconSize: 16, color: theme.c.accentInk })
      Text(browser.clip?.mode === 'move' ? t('clip.readyCut', browser.clip?.paths.length ?? 0) :
        t('clip.readyCopy', browser.clip?.paths.length ?? 0))
        .fontSize(Type.footnote)
        .fontColor(theme.c.text)
        .maxLines(1)
        .layoutWeight(1)
      Btn({ label: t('clip.pasteHere'), small: true, kind: BtnKind.PRIMARY, onTap: () => browser.paste(this.pane) })
      IconBtn({ icon: Icons.close, label: t('common.cancel'), onTap: () => {
        browser.clip = null;
      } })
    }
    .width('100%')
    .padding({ left: 16, right: 6, top: 6, bottom: 6 })
    .backgroundColor(theme.c.accentSoft)
  }

  /** 读系统剪贴板（别的应用、别的设备复制的统一路径）：系统「粘贴」控件授权后读取。 */
  @Builder
  sysPasteBar() {
    Row({ space: 8 }) {
      Icon({ d: Icons.paste, iconSize: 16, color: theme.c.accentInk })
      Text(t('clip.fromSystem'))
        .fontSize(Type.footnote)
        .fontColor(theme.c.text)
        .maxLines(2)
        .layoutWeight(1)
      PasteButton({ icon: PasteIconStyle.LINES, text: PasteDescription.PASTE, buttonType: ButtonType.Capsule })
        .fontSize(Type.footnote)
        .fontColor(theme.c.onAccent)
        .backgroundColor(theme.c.accent)
        .padding({ left: 12, right: 12, top: 6, bottom: 6 })
        .onClick(async (_e: ClickEvent, r: PasteButtonOnClickResult) => {
          if (r !== PasteButtonOnClickResult.SUCCESS) {
            return;
          }
          const text = await browser.readPasteboardText();
          const paths = parsePathList(text);
          // 粘贴的是网盘分享链接：打开分享链接对话框（先经 /shares/parse 识别，不联网）
          if (paths.length === 0 && await openShareIfLink(text)) {
            browser.sysPastePane = 0;
            return;
          }
          browser.paste(this.pane, paths);
        })
      IconBtn({ icon: Icons.close, label: t('common.cancel'), onTap: () => {
        browser.sysPastePane = 0;
      } })
    }
    .width('100%')
    .padding({ left: 16, right: 6, top: 6, bottom: 6 })
    .backgroundColor(theme.c.accentSoft)
  }

  @Builder
  selectionBar() {
    Row({ space: 2 }) {
      Text(t('files.selectedN', this.pane.selected.length))
        .fontSize(Type.footnote)
        .fontColor(theme.c.text2)
        .maxLines(1)
        .layoutWeight(1)
      IconBtn({ icon: Icons.listCheck, label: t('files.selectAll'), onTap: () => this.pane.selectAll() })
      IconBtn({ icon: Icons.copy, label: t('clip.copy'), disabled: this.pane.selected.length === 0,
        onTap: () => browser.copyEntries(this.pane.selectedEntries(), false) })
      IconBtn({ icon: Icons.move, label: t('clip.cut'), disabled: this.pane.selected.length === 0,
        onTap: () => browser.copyEntries(this.pane.selectedEntries(), true) })
      IconBtn({ icon: Icons.duplicate, label: t('files.copyTo'), disabled: this.pane.selected.length === 0,
        onTap: () => startPick(this.pane, 'copy', this.pane.selectedEntries()) })
      IconBtn({ icon: Icons.share, label: t('files.shareToApp'), disabled: this.pane.selected.length === 0,
        onTap: () => shareFiles(this.pane.selectedEntries()) })
      IconBtn({ icon: Icons.trash, color: theme.c.danger, label: t('common.delete'), disabled: this.pane.selected.length === 0,
        onTap: () => removeEntries(this.pane, this.pane.selectedEntries()) })
      IconBtn({ icon: Icons.close, label: t('common.cancel'), onTap: () => this.pane.clearSelection() })
    }
    .width('100%')
    .height(52)
    .padding({ left: 16, right: 6 })
    .backgroundColor(theme.c.surface)
    .border({ width: { top: 1 }, color: theme.c.border })
  }

  build() {
    Column() {
      if (this.split) {
        Row()
          .width('100%')
          .height(2)
          .backgroundColor(this.focused ? theme.c.accent : Color.Transparent)
      }
      if (this.wideBar()) {
        this.wideToolbar()
      } else {
        this.compactToolbar()
        if (!this.pane.atRoot && depthOf(this.pane.path) >= 2) {
          this.breadcrumb(true)
        }
      }
      if (this.pane.searching && !this.wideBar() || this.pane.searching && this.paneWidth < 760) {
        Row() {
          this.searchBox('100%')
        }
        .width('100%')
        .padding({ left: 12, right: 12, bottom: 8 })
      }
      if (this.sizeBar && this.pane.view === 'grid' && !this.pane.atRoot) {
        Row({ space: 8 }) {
          Text(t('files.cardSize')).fontSize(Type.caption).fontColor(theme.c.text2)
          this.sizeSlider(false)
          Text(String(Math.round(this.pane.cardSize))).fontSize(Type.caption).fontColor(theme.c.text3).fontFeature('"tnum" on')
        }
        .width('100%')
        .padding({ left: 16, right: 16, bottom: 6 })
      }
      TopProgress({ active: this.pane.refreshing || this.pane.loadingMore })
      if (this.pane.error.length > 0 && this.pane.entries.length > 0 && !this.pane.loading) {
        this.errorBanner()
      }
      this.content()
      if (browser.clip !== null && !this.pane.atRoot && !this.pane.selecting && !this.pane.bucketList) {
        this.clipBar()
      } else if (browser.sysPastePane === this.pane.id && !this.pane.atRoot) {
        this.sysPasteBar()
      }
      if (this.pane.selecting) {
        this.selectionBar()
      }
    }
    .width('100%')
    .height('100%')
    .backgroundColor(theme.c.surface)
    .onAreaChange((_o: Area, n: Area) => {
      this.paneWidth = Number(n.width);
    })
    .onTouch((ev: TouchEvent) => {
      if (ev.type === TouchType.Down) {
        this.focusMe();
      }
    })
    .allowDrop(this.split ? null : [])
    .onDrop((ev: DragEvent) => {
      // 分屏时从另一个窗格拖进来：复制；按住 Alt 移动；跨存储由内核转为传输任务
      let move = false;
      try {
        move = ev.getModifierKeyState !== undefined && ev.getModifierKeyState(['Alt']);
      } catch (e) {
        move = false;
      }
      this.focusMe();
      browser.dropInto(this.pane, move);
    })
  }
}

/** 卡片 / 列表切换的一段。 */
@ComponentV2
struct ViewSeg {
  @Param @Require icon: string;
  @Param on: boolean = false;
  @Param label: string = '';
  @Event onTap: () => void = () => {};

  build() {
    Stack() {
      Icon({ d: this.icon, iconSize: 16, color: this.on ? theme.c.text : theme.c.text3 })
    }
    .width(32)
    .height(28)
    .borderRadius(8)
    .backgroundColor(this.on ? theme.c.surface : Color.Transparent)
    .shadow(this.on ? { radius: 2, color: theme.c.shadow, offsetY: 1 } : { radius: 0, color: Color.Transparent })
    .accessibilityText(this.label)
    .onClick(() => this.onTap())
  }
}
