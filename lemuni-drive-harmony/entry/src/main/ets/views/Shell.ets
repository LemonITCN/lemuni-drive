import { app, MenuItem, PageId } from '../model/AppModel';
import { browser } from '../model/Browser';
import { transfers } from '../model/Transfers';
import { t } from '../core/I18n';
import { StorageInfo } from '../core/Types';
import { theme, Type, Metrics } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from '../components/Icon';
import { IconBtn } from '../components/Controls';
import { FilesView } from './files/FilesView';
import { TransfersView } from './TransfersView';
import { TrashView } from './TrashView';
import { SharesView } from './SharesView';
import { hasShareStorages } from '../core/PublicLink';
import { StoragesView } from './storages/StoragesView';
import { StorageRequestHost } from './storages/StorageRequests';
import { ShareOpenHost } from './files/ShareOpenSheet';
import { AddStorageButton, PlaceItem, placeItems, SideStorageCard } from './files/StorageCards';
import { AppearanceView } from './AppearanceView';
import { RemotesView } from './RemotesView';
import { TokensView } from './TokensView';
import { ServerView } from './ServerView';
import { SettingsView } from './SettingsView';
import { AboutView } from './AboutView';
import { MoreView, settingsItems, SettingsItem } from './MoreView';

/**
 * 主界面（docs/desktop.md §6.1）：只用来「用」存储；「管」存储的功能都在设置里。
 * - 手机（宽度 < 600vp，含折叠屏折叠）：内容 + 底部标签栏（文件、传输、回收站、设置），设置首页列出各分类。
 * - 折叠屏展开 / 平板（≥ 600vp）：左侧栏（位置：全部文件、每个存储与远程服务器、添加存储；活动：传输、回收站、
 *   我的分享（有声明了原生分享的存储时）；
 *   底部：当前身份与齿轮）+ 右侧内容。点齿轮进入设置，侧栏换成设置分类列表，左上角返回主界面。
 * 窗口尺寸变化（折叠、分屏、旋转）时自动切换。
 */
@ComponentV2
export struct Shell {
  aboutToAppear(): void {
    transfers.listen();
    transfers.loadTasks();
    app.loadDrivers().catch(() => {});
  }

  @Builder
  content() {
    Stack() {
      if (app.section === PageId.FILES) {
        FilesView()
      } else if (app.section === PageId.TRANSFERS) {
        TransfersView()
      } else if (app.section === PageId.TRASH) {
        TrashView()
      } else if (app.section === PageId.SHARES) {
        SharesView()
      } else if (app.section === PageId.STORAGES) {
        StoragesView()
      } else if (app.section === PageId.REMOTES) {
        RemotesView()
      } else if (app.section === PageId.TOKENS) {
        TokensView()
      } else if (app.section === PageId.SERVER) {
        ServerView()
      } else if (app.section === PageId.SETTINGS) {
        SettingsView()
      } else if (app.section === PageId.APPEARANCE) {
        AppearanceView()
      } else if (app.section === PageId.ABOUT) {
        AboutView()
      } else {
        MoreView()
      }
    }
    .width('100%')
    .height('100%')
  }

  @Builder
  managingBanner() {
    if (app.managing !== null) {
      Row({ space: 8 }) {
        Icon({ d: Icons.server, iconSize: 16, color: theme.c.onAccent })
        Text(t('manage.banner', app.managing.name))
          .fontSize(Type.footnote)
          .fontColor(theme.c.onAccent)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .layoutWeight(1)
        Text(t('manage.back'))
          .fontSize(Type.footnote)
          .fontWeight(FontWeight.Medium)
          .fontColor(theme.c.onAccent)
          .onClick(() => app.manage(null))
      }
      .width('100%')
      .padding({ left: 12, right: 12, top: 8, bottom: 8 })
      .borderRadius(app.wide ? 10 : 0)
      .backgroundColor(theme.c.accent)
    }
  }

  @Builder
  groupTitle(text: string) {
    Text(text)
      .fontSize(Type.caption)
      .fontWeight(FontWeight.Medium)
      .fontColor(theme.c.text3)
      .padding({ left: 8, top: 16, bottom: 6 })
      .width('100%')
  }

  /** 文件页有焦点的窗格所在的存储或远程服务器（侧栏高亮）；在根目录时为空。 */
  private currentTop(): string {
    if (app.section !== PageId.FILES) {
      return '';
    }
    return browser.pane.top;
  }

  /**
   * 主侧栏（§2）：「存储」分组——每个存储一张小卡片（品牌色方块、名称、容量条或「N 个存储桶」、状态徽标）与「添加存储」；
   * 「活动」分组：传输（进行中数量）、回收站；底部身份与齿轮。没有「全部文件」。
   */
  @Builder
  mainSidebar() {
    Column() {
      Row({ space: 10 }) {
        Image($r('app.media.app_icon')).width(28).height(28).borderRadius(8)
        Text('LemuniDrive').fontSize(Type.headline).fontWeight(FontWeight.Bold).fontColor(theme.c.text)
      }
      .width('100%')
      .padding({ left: 8, top: 14, bottom: 8 })
      this.managingBanner()
      Scroll() {
        Column({ space: 2 }) {
          this.groupTitle(t('nav.groupStorages'))
          ForEach(placeItems(), (it: PlaceItem) => {
            SideStorageCard({
              item: it,
              selected: this.currentTop() === it.name,
              onOpen: (newTab: boolean) => {
                app.go(PageId.FILES);
                browser.init();
                browser.openStorage(it.name, newTab);
              }
            })
          }, (it: PlaceItem) => (it.remote ? 'r:' : 's:') + it.name + ':' + it.status + ':' + it.driver)
          AddStorageButton().margin({ top: 6 })
          this.groupTitle(t('nav.groupActivity'))
          SideItem({
            icon: Icons.transfer, label: t('nav.transfers'), badge: transfers.activeCount,
            selected: app.section === PageId.TRANSFERS, onTap: () => app.go(PageId.TRANSFERS)
          })
          SideItem({
            icon: Icons.trash, label: t('nav.trash'),
            selected: app.section === PageId.TRASH, onTap: () => app.go(PageId.TRASH)
          })
          if (hasShareStorages(app.drivers, app.storages)) {
            SideItem({
              icon: Icons.share, label: t('nav.shares'),
              selected: app.section === PageId.SHARES, onTap: () => app.go(PageId.SHARES)
            })
          }
        }
      }
      .layoutWeight(1)
      .scrollBar(BarState.Off)
      .align(Alignment.Top)
      Divider().strokeWidth(1).color(theme.c.border)
      Row({ space: 4 }) {
        Stack() {
          Icon({ d: app.managing === null ? Icons.user : Icons.server, iconSize: 15, color: theme.c.accentInk })
        }
        .width(28)
        .height(28)
        .borderRadius(14)
        .backgroundColor(theme.c.accentSoft)
        Text(app.managing === null ? t('shell.localOwner') : t('shell.remoteOwner', app.managing.username ?? ''))
          .fontSize(Type.footnote)
          .fontColor(theme.c.text2)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
          .layoutWeight(1)
          .margin({ left: 6 })
        IconBtn({ icon: Icons.settings, label: t('nav.settings'), onTap: () => app.openSettings(PageId.SETTINGS) })
      }
      .width('100%')
      .padding({ left: 6, top: 8 })
    }
    .width(app.bp === 'lg' ? Metrics.sidebarWidth : 216)
    .height('100%')
    .padding({ left: 10, right: 10, bottom: 10 })
    .backgroundColor(theme.c.side)
  }

  @Builder
  settingsSidebar() {
    Column() {
      Row({ space: 2 }) {
        IconBtn({ icon: Icons.chevronLeft, label: t('common.back'), onTap: () => app.closeSettings() })
        Text(t('nav.settings')).fontSize(Type.headline).fontWeight(FontWeight.Bold).fontColor(theme.c.text)
      }
      .width('100%')
      .padding({ top: 8, bottom: 8 })
      this.managingBanner()
      Scroll() {
        Column() {
          ForEach(settingsItems(), (it: SettingsItem) => {
            SideItem({ icon: it.icon, label: it.label, selected: app.section === it.page, onTap: () => app.go(it.page) })
          }, (it: SettingsItem) => it.page)
        }
        .padding({ top: 6 })
      }
      .layoutWeight(1)
      .scrollBar(BarState.Off)
      .align(Alignment.Top)
    }
    .width(app.bp === 'lg' ? Metrics.sidebarWidth : 216)
    .height('100%')
    .padding({ left: 8, right: 8, bottom: 8 })
    .backgroundColor(theme.c.side)
  }

  @Builder
  tabBar() {
    Row() {
      TabItem({ section: PageId.FILES, label: t('nav.files'), icon: Icons.folder })
      TabItem({ section: PageId.TRANSFERS, label: t('nav.transfers'), icon: Icons.transfer })
      TabItem({ section: PageId.TRASH, label: t('nav.trash'), icon: Icons.trash })
      TabItem({ section: PageId.SETTINGS_HOME, label: t('nav.settings'), icon: Icons.settings })
    }
    .width('100%')
    .height(Metrics.tabBarHeight)
    .backgroundColor(theme.c.surface)
    .border({ width: { top: 1 }, color: theme.c.border })
  }

  build() {
    Stack() {
      if (app.wide) {
        Row() {
          if (app.inSettings) {
            this.settingsSidebar()
          } else {
            this.mainSidebar()
          }
          Divider().vertical(true).strokeWidth(1).color(theme.c.border)
          Column() {
            this.content()
          }
          .layoutWeight(1)
          .height('100%')
        }
        .width('100%')
        .height('100%')
      } else {
        Column() {
          this.managingBanner()
          Column() {
            this.content()
          }
          .layoutWeight(1)
          .width('100%')
          this.tabBar()
        }
        .width('100%')
        .height('100%')
      }
      ShareOpenHost()
      if (app.storageReq !== null) {
        StorageRequestHost()
      }
      // 打开分享链接：Ctrl+Shift+O（外接键盘）
      Row()
        .width(1)
        .height(1)
        .opacity(0)
        .position({ x: 0, y: 0 })
        .hitTestBehavior(HitTestMode.None)
        .keyboardShortcut('o', [ModifierKey.CTRL, ModifierKey.SHIFT], () => app.requestShare(''))
    }
    .width('100%')
    .height('100%')
    .backgroundColor(app.wide ? theme.c.win : theme.c.background)
  }
}

/** 侧栏一项：图标、名称、状态标记（需要重新登录 / 出错）、徽标；长按或右键弹出操作菜单。 */
@ComponentV2
struct SideItem {
  @Param @Require icon: string;
  @Param @Require label: string;
  @Param selected: boolean = false;
  @Param status: string = 'ok';
  @Param badge: number = 0;
  @Param muted: boolean = false;
  @Event onTap: () => void = () => {};
  @Event onMore: (() => void) | undefined = undefined;

  private statusColor(): ResourceColor {
    return this.status === 'auth_expired' ? theme.c.warning : theme.c.danger;
  }

  private showStatus(): boolean {
    return this.status !== 'ok' && this.status !== 'disabled' && this.status.length > 0;
  }

  build() {
    Row({ space: 12 }) {
      Icon({ d: this.icon, iconSize: 19,
        color: this.selected ? theme.c.accent : (this.muted ? theme.c.text3 : theme.c.text2) })
      Text(this.label)
        .fontSize(Type.callout)
        .fontWeight(this.selected ? FontWeight.Medium : FontWeight.Normal)
        .fontColor(this.selected ? theme.c.accentInk : (this.muted ? theme.c.text2 : theme.c.text))
        .maxLines(1)
        .textOverflow({ overflow: TextOverflow.Ellipsis })
        .layoutWeight(1)
      if (this.showStatus()) {
        Icon({ d: Icons.warning, iconSize: 15, color: this.statusColor() })
          .accessibilityText(t('status.' + this.status))
      }
      if (this.badge > 0) {
        Text(String(this.badge))
          .fontSize(Type.caption)
          .fontColor(theme.c.onAccent)
          .padding({ left: 6, right: 6 })
          .height(18)
          .borderRadius(9)
          .backgroundColor(theme.c.accent)
      }
    }
    .width('100%')
    .height(theme.compact ? 34 : 40)
    .padding({ left: 10, right: 10 })
    .borderRadius(8)
    .backgroundColor(this.selected ? theme.c.selected : Color.Transparent)
    .onClick(() => this.onTap())
    .gesture(LongPressGesture().onAction(() => {
      if (this.onMore !== undefined) {
        this.onMore();
      }
    }))
    .onMouse((e: MouseEvent) => {
      if (e.button === MouseButton.Right && e.action === MouseAction.Release && this.onMore !== undefined) {
        this.onMore();
      }
    })
  }
}

@ComponentV2
struct TabItem {
  @Param @Require section: string;
  @Param @Require label: string;
  @Param @Require icon: string;

  private isSelected(): boolean {
    if (this.section === PageId.SETTINGS_HOME) {
      // 手机上「我的分享」从设置首页进入
      return app.inSettings || app.section === PageId.SHARES;
    }
    return app.section === this.section;
  }

  build() {
    Column({ space: 3 }) {
      Stack({ alignContent: Alignment.TopEnd }) {
        Icon({ d: this.icon, iconSize: 22, color: this.isSelected() ? theme.c.accent : theme.c.text3, weight: this.isSelected() ? 2 : 1.7 })
        if (this.section === PageId.TRANSFERS && transfers.activeCount > 0) {
          Text(String(transfers.activeCount))
            .fontSize(10)
            .fontColor(theme.c.onAccent)
            .padding({ left: 4, right: 4 })
            .height(15)
            .borderRadius(8)
            .backgroundColor(theme.c.danger)
            .offset({ x: 10, y: -5 })
        }
        if (this.section === PageId.SETTINGS_HOME && app.storages.some((s: StorageInfo) => s.status === 'auth_expired')) {
          Circle().width(8).height(8).fill(theme.c.warning).offset({ x: 4, y: -2 })
        }
      }
      Text(this.label)
        .fontSize(11)
        .fontColor(this.isSelected() ? theme.c.accent : theme.c.text3)
    }
    .layoutWeight(1)
    .height('100%')
    .justifyContent(FlexAlign.Center)
    .onClick(() => app.go(this.section))
  }
}
