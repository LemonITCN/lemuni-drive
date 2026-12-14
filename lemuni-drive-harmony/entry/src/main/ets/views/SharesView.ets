import { app, MenuItem, PageId } from '../model/AppModel';
import { sharesModel } from '../model/PublicLinks';
import { formatMinuteTime } from '../core/Format';
import { t } from '../core/I18n';
import { shareCopyText, shareForever, shareTitle } from '../core/PublicLink';
import { Share, ShareListError } from '../core/Types';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from '../components/Icon';
import { EmptyState, IconBtn, Note, PageHeader } from '../components/Controls';

/**
 * 我的分享（docs/spec.md §8.5 第 4 条）：所有声明了原生分享的存储里的分享（GET /shares）——名称、所属存储、创建时间、
 * 过期时间（永久显示「永久有效」）、提取码；复制链接（「链接：… 提取码：…」）、取消分享（确认框）。
 * 某个存储列出失败时在列表顶部提示，不影响其他存储。入口：宽屏侧栏「活动」分组；手机在「设置」首页。
 */
@ComponentV2
export struct SharesView {
  @Local refreshing: boolean = false;

  aboutToAppear(): void {
    sharesModel.load();
  }

  private errorText(e: ShareListError): string {
    return t('shares.storageFailed', e.storage ?? '', e.message ?? (e.code ?? ''));
  }

  @Builder
  actions() {
    IconBtn({ icon: Icons.refresh, label: t('common.refresh'), onTap: () => sharesModel.load() })
  }

  @Builder
  errorsBar() {
    if (sharesModel.errors.length > 0) {
      Column({ space: 6 }) {
        ForEach(sharesModel.errors, (e: ShareListError) => {
          Note({ text: this.errorText(e), tone: 'warning' })
        }, (e: ShareListError, i: number) => i + ':' + (e.storage ?? '') + ':' + (e.code ?? ''))
      }
      .width('100%')
      .padding({ left: 16, right: 16, bottom: 8 })
    }
  }

  build() {
    Column() {
      PageHeader({
        title: t('nav.shares'),
        subtitle: sharesModel.loaded || sharesModel.seeded ? t('shares.count', sharesModel.items.length) : '',
        showBack: !app.wide && app.fromMore,
        onBack: () => app.go(PageId.SETTINGS_HOME),
        actions: (): void => this.actions()
      })
      this.errorsBar()
      if (sharesModel.loading && sharesModel.items.length === 0) {
        Column() {
          LoadingProgress().width(32).height(32).color(theme.c.text3)
        }
        .layoutWeight(1)
        .justifyContent(FlexAlign.Center)
      } else if (sharesModel.error.length > 0 && sharesModel.items.length === 0) {
        EmptyState({ icon: Icons.warning, title: t('shares.loadFailed'), message: sharesModel.error, danger: true,
          action: t('common.retry'), onAction: () => sharesModel.load() })
      } else if (sharesModel.items.length === 0) {
        EmptyState({ icon: Icons.share, title: t('shares.empty') })
      } else {
        Refresh({ refreshing: this.refreshing }) {
          List() {
            ForEach(sharesModel.items, (s: Share) => {
              ListItem() {
                ShareRow({ share: s })
              }
            }, (s: Share) => (s.storage ?? '') + '\u0000' + (s.id ?? ''))
          }
          .divider({ strokeWidth: 0.5, color: theme.c.border, startMargin: 56 })
          .width('100%')
          .height('100%')
        }
        .onRefreshing(async () => {
          this.refreshing = true;
          await sharesModel.load();
          this.refreshing = false;
        })
        .layoutWeight(1)
      }
    }
    .width('100%')
    .height('100%')
  }
}

/** 一条分享：名称、存储 · 创建时间、过期时间、提取码；复制、更多（复制链接、取消分享）。 */
@ComponentV2
struct ShareRow {
  @Param @Require share: Share;

  private expiresText(): string {
    return shareForever(this.share.expires) ? t('shares.forever') : t('shares.expires', formatMinuteTime(this.share.expires));
  }

  private meta(): string {
    const parts: string[] = [this.share.storage ?? ''];
    if ((this.share.created ?? '').length > 0 && formatMinuteTime(this.share.created) !== '—') {
      parts.push(t('shares.created', formatMinuteTime(this.share.created)));
    }
    return parts.filter((s: string) => s.length > 0).join('  ·  ');
  }

  private menu(): void {
    const s = this.share;
    const items: MenuItem[] = [
      new MenuItem(t('shares.copy'), Icons.copy, () => app.copy(shareCopyText(s))),
    ];
    items.push(new MenuItem(t('shares.cancel'), Icons.trash, () => sharesModel.cancel(s), true));
    app.showMenu(shareTitle(s), items);
  }

  build() {
    Row({ space: 12 }) {
      Stack() {
        Icon({ d: Icons.share, iconSize: 18, color: theme.c.accentInk })
      }
      .width(36)
      .height(36)
      .borderRadius(10)
      .backgroundColor(theme.c.accentSoft)
      Column({ space: 3 }) {
        Text(shareTitle(this.share))
          .fontSize(Type.body)
          .fontColor(theme.c.text)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
        Text(this.meta())
          .fontSize(Type.caption)
          .fontColor(theme.c.text3)
          .maxLines(1)
          .textOverflow({ overflow: TextOverflow.Ellipsis })
        Row({ space: 10 }) {
          Text(this.expiresText()).fontSize(Type.caption).fontColor(theme.c.text2)
          if ((this.share.password ?? '').length > 0) {
            Text(t('shares.code', this.share.password ?? '')).fontSize(Type.caption).fontColor(theme.c.text2)
              .fontFamily(Type.mono)
          }
        }
      }
      .alignItems(HorizontalAlign.Start)
      .layoutWeight(1)
      IconBtn({ icon: Icons.copy, label: t('shares.copy'), onTap: () => app.copy(shareCopyText(this.share)) })
      IconBtn({ icon: '', fillIcon: Icons.moreVFill, color: theme.c.text3, label: t('common.more'), onTap: () => this.menu() })
    }
    .width('100%')
    .padding({ left: 16, right: 4, top: 10, bottom: 10 })
    .backgroundColor(theme.c.surface)
    .gesture(LongPressGesture().onAction(() => this.menu()))
  }
}
