import { app, PageId } from '../model/AppModel';
import { t } from '../core/I18n';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { ListRow, PageHeader } from '../components/Controls';

class MoreItem {
  page: string;
  label: string;
  icon: string;

  constructor(page: string, label: string, icon: string) {
    this.page = page;
    this.label = label;
    this.icon = icon;
  }
}

class MoreGroup {
  title: string;
  items: MoreItem[];

  constructor(title: string, items: MoreItem[]) {
    this.title = title;
    this.items = items;
  }
}

/** 手机上「更多」：底部标签栏放不下的页。 */
@ComponentV2
export struct MoreView {
  private groups(): MoreGroup[] {
    const storage: MoreItem[] = [new MoreItem(PageId.TRASH, t('nav.trash'), Icons.trash)];
    if (app.managing === null) {
      storage.push(new MoreItem(PageId.REMOTES, t('nav.remotes'), Icons.server));
    }
    return [
      new MoreGroup(t('nav.groupFiles'), storage),
      new MoreGroup(t('nav.groupManage'), [
        new MoreItem(PageId.TOKENS, t('nav.tokens'), Icons.key),
        new MoreItem(PageId.SERVER, t('nav.server'), Icons.globe),
        new MoreItem(PageId.SETTINGS, t('nav.settings'), Icons.settings),
      ]),
      new MoreGroup('', [new MoreItem(PageId.ABOUT, t('nav.about'), Icons.info)]),
    ];
  }

  build() {
    Column() {
      PageHeader({ title: t('nav.more') })
      Scroll() {
        Column({ space: 6 }) {
          ForEach(this.groups(), (g: MoreGroup) => {
            if (g.title.length > 0) {
              Text(g.title).fontSize(Type.footnote).fontColor(theme.c.text3).padding({ left: 8, top: 12, bottom: 4 }).width('100%')
            }
            Column() {
              ForEach(g.items, (it: MoreItem, i: number) => {
                if (i > 0) {
                  Divider().strokeWidth(0.5).color(theme.c.border).margin({ left: 50 })
                }
                ListRow({ icon: it.icon, iconColor: theme.c.accent, title: it.label, chevron: true, onTap: () => app.go(it.page, true) })
              }, (it: MoreItem) => it.page)
            }
            .width('100%')
            .borderRadius(12)
            .clip(true)
          }, (g: MoreGroup) => g.title + g.items.length)
        }
        .width('100%')
        .padding({ left: 16, right: 16, bottom: 24 })
      }
      .layoutWeight(1)
      .align(Alignment.Top)
      .scrollBar(BarState.Off)
    }
    .width('100%')
    .height('100%')
  }
}
