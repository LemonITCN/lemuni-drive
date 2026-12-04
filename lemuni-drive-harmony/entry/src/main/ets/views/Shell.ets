import { app, PageId } from '../model/AppModel';
import { transfers } from '../model/Transfers';
import { t } from '../core/I18n';
import { theme, Type, Metrics } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from '../components/Icon';
import { FilesView } from './files/FilesView';
import { TransfersView } from './TransfersView';
import { TrashView } from './TrashView';
import { StoragesView } from './storages/StoragesView';
import { RemotesView } from './RemotesView';
import { TokensView } from './TokensView';
import { ServerView } from './ServerView';
import { SettingsView } from './SettingsView';
import { AboutView } from './AboutView';
import { MoreView } from './MoreView';

class NavItem {
  section: string;
  label: string;
  icon: string;

  constructor(section: string, label: string, icon: string) {
    this.section = section;
    this.label = label;
    this.icon = icon;
  }
}

class NavGroup {
  title: string;
  items: NavItem[];

  constructor(title: string, items: NavItem[]) {
    this.title = title;
    this.items = items;
  }
}

/** 侧栏分组（与桌面端、Web 的导航一一对应；手机端没有挂载、账号、审计、定时任务）。 */
export function navGroups(): NavGroup[] {
  const storage: NavItem[] = [new NavItem(PageId.STORAGES, t('nav.storages'), Icons.drive)];
  if (app.managing === null) {
    storage.push(new NavItem(PageId.REMOTES, t('nav.remotes'), Icons.server));
  }
  return [
    new NavGroup(t('nav.groupFiles'), [
      new NavItem(PageId.FILES, t('nav.files'), Icons.folder),
      new NavItem(PageId.TRANSFERS, t('nav.transfers'), Icons.transfer),
      new NavItem(PageId.TRASH, t('nav.trash'), Icons.trash),
    ]),
    new NavGroup(t('nav.groupStorage'), storage),
    new NavGroup(t('nav.groupManage'), [
      new NavItem(PageId.TOKENS, t('nav.tokens'), Icons.key),
      new NavItem(PageId.SERVER, t('nav.server'), Icons.globe),
      new NavItem(PageId.SETTINGS, t('nav.settings'), Icons.settings),
    ]),
  ];
}

/**
 * 主界面。手机（窄窗口）：内容 + 底部标签栏（文件、传输、存储、更多）；
 * 折叠屏展开 / 平板（宽度 ≥ 600vp）：左侧栏 + 右侧内容，窗口尺寸变化（折叠、分屏、旋转）时自动切换。
 */
@ComponentV2
export struct Shell {
  aboutToAppear(): void {
    transfers.listen();
    transfers.loadTasks();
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
  sidebar() {
    Column() {
      Row({ space: 10 }) {
        Image($r('app.media.app_icon')).width(28).height(28).borderRadius(7)
        Text('LemuniDrive').fontSize(Type.headline).fontWeight(FontWeight.Bold).fontColor(theme.c.text)
      }
      .width('100%')
      .padding({ left: 10, top: 14, bottom: 12 })
      this.managingBanner()
      Scroll() {
        Column() {
          ForEach(navGroups(), (g: NavGroup) => {
            Text(g.title)
              .fontSize(Type.caption)
              .fontColor(theme.c.text3)
              .padding({ left: 12, top: 14, bottom: 4 })
              .width('100%')
            ForEach(g.items, (it: NavItem) => {
              SideItem({ item: it, selected: app.section === it.section })
            }, (it: NavItem) => it.section)
          }, (g: NavGroup) => g.title)
        }
      }
      .layoutWeight(1)
      .scrollBar(BarState.Off)
      .align(Alignment.Top)
      Divider().strokeWidth(0.5).color(theme.c.border)
      SideItem({ item: new NavItem(PageId.ABOUT, t('nav.about'), Icons.info), selected: app.section === PageId.ABOUT })
      Text(app.managing === null ? t('shell.localOwner') : t('shell.remoteOwner', app.managing.username ?? ''))
        .fontSize(Type.caption)
        .fontColor(theme.c.text3)
        .padding({ left: 12, top: 6, bottom: 4 })
        .width('100%')
    }
    .width(app.bp === 'lg' ? Metrics.sidebarWidth : 216)
    .height('100%')
    .padding({ left: 8, right: 8, bottom: 8 })
    .backgroundColor(theme.c.surface)
  }

  @Builder
  tabBar() {
    Row() {
      TabItem({ section: PageId.FILES, label: t('nav.files'), icon: Icons.folder })
      TabItem({ section: PageId.TRANSFERS, label: t('nav.transfers'), icon: Icons.transfer })
      TabItem({ section: PageId.STORAGES, label: t('nav.storages'), icon: Icons.drive })
      TabItem({ section: PageId.MORE, label: t('nav.more'), icon: Icons.menu })
    }
    .width('100%')
    .height(Metrics.tabBarHeight)
    .backgroundColor(theme.c.surface)
    .border({ width: { top: 0.5 }, color: theme.c.border })
  }

  build() {
    if (app.wide) {
      Row() {
        this.sidebar()
        Divider().vertical(true).strokeWidth(0.5).color(theme.c.border)
        Column() {
          this.content()
        }
        .layoutWeight(1)
        .height('100%')
      }
      .width('100%')
      .height('100%')
      .backgroundColor(theme.c.background)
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
      .backgroundColor(theme.c.background)
    }
  }
}

@ComponentV2
struct SideItem {
  @Param @Require item: NavItem;
  @Param selected: boolean = false;

  build() {
    Row({ space: 12 }) {
      Icon({ d: this.item.icon, iconSize: 19, color: this.selected ? theme.c.accent : theme.c.text2 })
      Text(this.item.label)
        .fontSize(Type.callout)
        .fontWeight(this.selected ? FontWeight.Medium : FontWeight.Normal)
        .fontColor(this.selected ? theme.c.accent : theme.c.text)
        .maxLines(1)
        .layoutWeight(1)
      if (this.item.section === PageId.TRANSFERS && transfers.activeCount > 0) {
        Text(String(transfers.activeCount))
          .fontSize(Type.caption)
          .fontColor(theme.c.onAccent)
          .padding({ left: 6, right: 6 })
          .height(18)
          .borderRadius(9)
          .backgroundColor(theme.c.accent)
      }
    }
    .width('100%')
    .height(40)
    .padding({ left: 12, right: 10 })
    .borderRadius(9)
    .backgroundColor(this.selected ? theme.c.selected : Color.Transparent)
    .onClick(() => app.go(this.item.section))
  }
}

@ComponentV2
struct TabItem {
  @Param @Require section: string;
  @Param @Require label: string;
  @Param @Require icon: string;

  private isSelected(): boolean {
    if (this.section === PageId.MORE) {
      return app.section === PageId.MORE || app.fromMore;
    }
    return app.section === this.section && !app.fromMore;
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
