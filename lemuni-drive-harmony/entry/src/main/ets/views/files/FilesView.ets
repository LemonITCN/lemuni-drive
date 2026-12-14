import { app, PageId } from '../../model/AppModel';
import { browser, Pane, TabState } from '../../model/Browser';
import { uploadAll } from '../../model/FileActions';
import { tabTitle } from '../../core/Browse';
import { t } from '../../core/I18n';
import { theme, Type } from '../../theme/Theme';
import { Icons } from '../../theme/Icons';
import { Icon } from '../../components/Icon';
import { Btn, BtnKind, IconBtn } from '../../components/Controls';
import { PreviewView } from './PreviewView';
import { DirPicker } from './DirPicker';
import { PropertiesSheet } from './PropertiesSheet';
import { ShareLinkSheet } from './ShareLinkSheet';
import { PublicLinkSheet } from './PublicLinkSheet';
import { PaneView } from './PaneView';
import { filesUi, finishPick } from './FileOps';
import { transfers } from '../../model/Transfers';

/** 标签宽度（拖动排序按它换算位置）。 */
const TAB_WIDTH: number = 176;

/**
 * 文件浏览（§2–§7）：宽屏（折叠屏展开、平板）是标签栏 + 一个或两个窗格（左右分屏）；手机只有一个窗格，没有标签与分屏。
 * 标签、位置、历史都在 model/Browser.ets，切到别的页再回来不会重置；退出后重开恢复。
 * 快捷键（外接键盘）：Ctrl+1 / 2 视图，Ctrl+= / − 卡片大小，Ctrl+T / W 标签，Ctrl+Shift+[ / ] 切换标签，
 * Ctrl+\ 分屏，Ctrl+C / X / V 复制剪切粘贴，Ctrl+Alt+C 复制路径，Ctrl+A 全选。
 */
@ComponentV2
export struct FilesView {
  aboutToAppear(): void {
    browser.init();
    app.backHandlers.set(PageId.FILES, () => this.handleBack());
  }

  aboutToDisappear(): void {
    app.backHandlers.delete(PageId.FILES);
  }

  private handleBack(): boolean {
    if (filesUi.back()) {
      return true;
    }
    return browser.pane.up();
  }

  /** 键盘操作是否该交给文件（输入框有焦点、对话框打开时不处理）。 */
  private keysFree(): boolean {
    return !browser.textFocus && app.dialog === null && app.menu === null && app.section === PageId.FILES;
  }

  private run(fn: (p: Pane) => void): void {
    if (this.keysFree()) {
      fn(browser.pane);
    }
  }

  /** 窗格宽度估计：窗口宽减侧栏，按窗格数平分。 */
  private paneWidthGuess(): number {
    const side = app.bp === 'lg' ? 248 : 216;
    return Math.max(280, (app.windowWidth - side - 1) / Math.max(1, browser.tab.panes.length));
  }

  // ---------------- 标签栏 ----------------

  @Builder
  tabBar() {
    Row({ space: 4 }) {
      Scroll() {
        Row({ space: 4 }) {
          ForEach(browser.tabs, (tb: TabState, i: number) => {
            TabChip({ tab: tb, index: i, active: i === browser.active, closable: browser.tabs.length > 1 })
          }, (tb: TabState) => 't' + tb.id)
        }
        .padding({ left: 8 })
      }
      .scrollable(ScrollDirection.Horizontal)
      .scrollBar(BarState.Off)
      .layoutWeight(1)
      .align(Alignment.Start)
      IconBtn({ icon: Icons.plus, label: t('tabs.new'), onTap: () => browser.newTab() })
    }
    .width('100%')
    .height(44)
    .padding({ right: 8, top: 6 })
    .backgroundColor(theme.c.win)
  }

  @Builder
  incomingBar() {
    if (app.incoming.length > 0) {
      Row({ space: 8 }) {
        Icon({ d: Icons.upload, iconSize: 16, color: theme.c.accentInk })
        Text(browser.pane.atRoot ? t('incoming.pickDir', app.incoming.length) :
          t('incoming.ready', app.incoming.length, tabTitle(browser.pane.path, t('files.storages'))))
          .fontSize(Type.footnote)
          .fontColor(theme.c.text)
          .maxLines(2)
          .layoutWeight(1)
        Btn({ label: t('incoming.upload'), small: true, kind: BtnKind.PRIMARY, disabled: browser.pane.atRoot || browser.pane.bucketList,
          onTap: () => {
            const uris = app.incoming;
            app.incoming = [];
            uploadAll(uris, browser.pane.path);
          } })
        IconBtn({ icon: Icons.close, label: t('common.cancel'), onTap: () => {
          app.incoming = [];
        } })
      }
      .width('100%')
      .padding({ left: 16, right: 6, top: 6, bottom: 6 })
      .backgroundColor(theme.c.accentSoft)
    }
  }

  @Builder
  panes() {
    Row() {
      ForEach(browser.tab.panes, (p: Pane, i: number) => {
        if (i > 0) {
          Divider().vertical(true).strokeWidth(1).color(theme.c.border)
        }
        Column() {
          PaneView({
            pane: p,
            paneIndex: i,
            split: browser.tab.panes.length > 1,
            focused: browser.tab.focus === i,
            phone: false,
            initialWidth: this.paneWidthGuess()
          })
        }
        .layoutWeight(1)
        .height('100%')
      }, (p: Pane) => 'p' + p.id)
    }
    .width('100%')
    .layoutWeight(1)
  }

  /** 快捷键：每个绑在一个不可见的小节点上（全局生效）。 */
  @Builder
  shortcuts() {
    Row() {
      Key({ k: '1', mods: [ModifierKey.CTRL], onKey: () => this.run((p: Pane) => p.setView('grid')) })
      Key({ k: '2', mods: [ModifierKey.CTRL], onKey: () => this.run((p: Pane) => p.setView('list')) })
      Key({ k: '=', mods: [ModifierKey.CTRL], onKey: () => this.run((p: Pane) => p.stepCardSize(1)) })
      Key({ k: '-', mods: [ModifierKey.CTRL], onKey: () => this.run((p: Pane) => p.stepCardSize(-1)) })
      Key({ k: 'c', mods: [ModifierKey.CTRL], onKey: () => this.run((p: Pane) => browser.copyEntries(p.selectedEntries(), false)) })
      Key({ k: 'x', mods: [ModifierKey.CTRL], onKey: () => this.run((p: Pane) => browser.copyEntries(p.selectedEntries(), true)) })
      Key({ k: 'v', mods: [ModifierKey.CTRL], onKey: () => this.run((p: Pane) => browser.paste(p)) })
      Key({ k: 'c', mods: [ModifierKey.CTRL, ModifierKey.ALT], onKey: () => this.run((p: Pane) => browser.copyPaths(p.selectedEntries())) })
      Key({ k: 'a', mods: [ModifierKey.CTRL], onKey: () => this.run((p: Pane) => p.selectAll()) })
      if (app.wide) {
        Key({ k: 't', mods: [ModifierKey.CTRL], onKey: () => this.run(() => browser.newTab()) })
        Key({ k: 'w', mods: [ModifierKey.CTRL], onKey: () => this.run(() => browser.closeTab(browser.active)) })
        Key({ k: '[', mods: [ModifierKey.CTRL, ModifierKey.SHIFT], onKey: () => this.run(() => browser.cycleTab(-1)) })
        Key({ k: ']', mods: [ModifierKey.CTRL, ModifierKey.SHIFT], onKey: () => this.run(() => browser.cycleTab(1)) })
        Key({ k: '\\', mods: [ModifierKey.CTRL], onKey: () => this.run(() => browser.toggleSplit()) })
      }
    }
    .width(1)
    .height(1)
    .position({ x: 0, y: 0 })
    .hitTestBehavior(HitTestMode.None)
  }

  build() {
    Stack() {
      Column() {
        if (app.wide) {
          this.tabBar()
        }
        this.incomingBar()
        if (app.wide) {
          this.panes()
        } else {
          Column() {
            PaneView({ pane: browser.pane, paneIndex: browser.tab.focus, phone: true })
          }
          .width('100%')
          .layoutWeight(1)
        }
      }
      .width('100%')
      .height('100%')
      this.shortcuts()
      if (app.wide && transfers.activeCount > 0) {
        Row({ space: 8 }) {
          LoadingProgress().width(16).height(16).color(theme.c.accent)
          Text(t('transfers.activeN', transfers.activeCount)).fontSize(Type.footnote).fontColor(theme.c.text)
          Icon({ d: Icons.chevronRight, iconSize: 13, color: theme.c.text3, weight: 2 })
        }
        .padding({ left: 12, right: 10, top: 8, bottom: 8 })
        .borderRadius(999)
        .backgroundColor(theme.c.surface)
        .border({ width: 1, color: theme.c.border })
        .shadow({ radius: 24, color: theme.c.shadowStrong, offsetY: 8 })
        .position({ right: 20, bottom: 20 })
        .onClick(() => app.go(PageId.TRANSFERS))
      }

      if (filesUi.preview !== null) {
        PreviewView({ entry: filesUi.preview, onClose: () => {
          filesUi.preview = null;
        } })
      }
      if (filesUi.pickMode.length > 0) {
        DirPicker({
          title: filesUi.pickMode === 'copy' ? t('files.copyTo') : t('files.moveTo'),
          start: filesUi.pickStart,
          onPick: (dir: string) => finishPick(dir),
          onClose: () => {
            filesUi.pickMode = '';
          }
        })
      }
      if (filesUi.props !== null) {
        PropertiesSheet({ entry: filesUi.props, onClose: () => {
          filesUi.props = null;
        } })
      }
      if (filesUi.shareItems.length > 0) {
        ShareLinkSheet({ entries: filesUi.shareItems, onClose: () => {
          filesUi.shareItems = [];
        } })
      }
      if (filesUi.publicLink !== null) {
        PublicLinkSheet({ st: filesUi.publicLink, onClose: () => {
          filesUi.publicLink = null;
        } })
      }
    }
    .width('100%')
    .height('100%')
    .backgroundColor(theme.c.win)
  }
}

/** 一个快捷键。 */
@ComponentV2
struct Key {
  @Param @Require k: string;
  @Param mods: ModifierKey[] = [];
  @Event onKey: () => void = () => {};

  build() {
    Row()
      .width(1)
      .height(1)
      .opacity(0)
      .keyboardShortcut(this.k, this.mods, () => this.onKey())
  }
}

/** 一个标签：标题「存储名 · 当前目录名」、关闭；按住左右拖动排序。 */
@ComponentV2
struct TabChip {
  @Param @Require tab: TabState;
  @Param index: number = 0;
  @Param active: boolean = false;
  @Param closable: boolean = true;
  @Local dragX: number = 0;
  @Local hovered: boolean = false;

  private title(): string {
    return tabTitle(this.tab.pane.path, t('files.storages'));
  }

  build() {
    Row({ space: 6 }) {
      Icon({ d: this.tab.panes.length > 1 ? Icons.columns : Icons.folder, iconSize: 14,
        color: this.active ? theme.c.accent : theme.c.text3 })
      Text(this.title())
        .fontSize(Type.footnote)
        .fontWeight(this.active ? FontWeight.Medium : FontWeight.Normal)
        .fontColor(this.active ? theme.c.text : theme.c.text2)
        .maxLines(1)
        .textOverflow({ overflow: TextOverflow.Ellipsis })
        .layoutWeight(1)
      if (this.closable && (this.active || this.hovered)) {
        Stack() {
          Icon({ d: Icons.close, iconSize: 12, color: theme.c.text3, weight: 2 })
        }
        .width(20)
        .height(20)
        .borderRadius(6)
        .accessibilityText(t('tabs.close'))
        .stateStyles({ pressed: { .backgroundColor(theme.c.pressed) } })
        .onClick(() => browser.closeTab(this.index))
      }
    }
    .width(TAB_WIDTH)
    .height(38)
    .padding({ left: 12, right: 8 })
    .borderRadius({ topLeft: 10, topRight: 10 })
    .backgroundColor(this.active ? theme.c.surface : (this.hovered ? theme.c.soft : Color.Transparent))
    .translate({ x: this.dragX })
    .zIndex(this.dragX !== 0 ? 2 : 0)
    .onHover((h: boolean) => {
      this.hovered = h;
    })
    .onClick(() => browser.selectTab(this.index))
    .gesture(
      PanGesture({ direction: PanDirection.Horizontal, distance: 8 })
        .onActionUpdate((ev: GestureEvent) => {
          this.dragX = ev.offsetX;
        })
        .onActionEnd(() => {
          const to = Math.max(0, Math.min(browser.tabs.length - 1, this.index + Math.round(this.dragX / (TAB_WIDTH + 4))));
          this.dragX = 0;
          browser.moveTab(this.index, to);
        })
        .onActionCancel(() => {
          this.dragX = 0;
        })
    )
  }
}
