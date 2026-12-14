import { app, PageId } from '../model/AppModel';
import { t } from '../core/I18n';
import { StorageInfo } from '../core/Types';
import { hasShareStorages } from '../core/PublicLink';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { ListRow, PageHeader } from '../components/Controls';

export class SettingsItem {
  page: string;
  label: string;
  icon: string;

  constructor(page: string, label: string, icon: string) {
    this.page = page;
    this.label = label;
    this.icon = icon;
  }
}

/**
 * 设置的分类（顺序与桌面端设置窗口一致：通用、存储、远程服务器、Web 端、MCP 令牌、关于；手机上没有挂载、账号、审计）。
 * 管理服务器模式下没有「远程服务器」与「Web 端」（那是本机的）。
 */
export function settingsItems(): SettingsItem[] {
  const out: SettingsItem[] = [
    new SettingsItem(PageId.SETTINGS, t('nav.general'), Icons.settings),
    new SettingsItem(PageId.APPEARANCE, t('nav.appearance'), Icons.palette),
    new SettingsItem(PageId.STORAGES, t('nav.storages'), Icons.drive),
  ];
  if (app.managing === null) {
    out.push(new SettingsItem(PageId.REMOTES, t('nav.remotes'), Icons.server));
    out.push(new SettingsItem(PageId.SERVER, t('nav.server'), Icons.globe));
  }
  out.push(new SettingsItem(PageId.TOKENS, t('nav.tokens'), Icons.key));
  out.push(new SettingsItem(PageId.ABOUT, t('nav.about'), Icons.info));
  return out;
}

class SettingsGroup {
  key: string;
  items: SettingsItem[];

  constructor(key: string, items: SettingsItem[]) {
    this.key = key;
    this.items = items;
  }
}

/** 手机上的设置首页：按分组列出设置分类，点进去是对应页（返回回到这里）。 */
@ComponentV2
export struct MoreView {
  private groups(): SettingsGroup[] {
    const all = settingsItems();
    const pick = (pages: string[]): SettingsItem[] => all.filter((it: SettingsItem) => pages.includes(it.page));
    // 我的分享（spec §8.5）：手机上放在设置首页最上面，只有存在声明了原生分享的存储时才有
    const activity: SettingsItem[] = hasShareStorages(app.drivers, app.storages) ?
      [new SettingsItem(PageId.SHARES, t('nav.shares'), Icons.share)] : [];
    return [
      new SettingsGroup('activity', activity),
      new SettingsGroup('storage', pick([PageId.STORAGES, PageId.REMOTES])),
      new SettingsGroup('service', pick([PageId.SERVER, PageId.TOKENS])),
      new SettingsGroup('app', pick([PageId.SETTINGS, PageId.ABOUT])),
    ].filter((g: SettingsGroup) => g.items.length > 0);
  }

  private subtitle(page: string): string {
    if (page === PageId.STORAGES) {
      const n = app.storages.filter((s: StorageInfo) => (s.remote_id ?? 0) === 0).length;
      const bad = app.storages.filter((s: StorageInfo) => s.status === 'auth_expired').length;
      return bad > 0 ? t('settings.storagesRelogin', bad) : (n > 0 ? t('settings.storagesCount', n) : '');
    }
    if (page === PageId.REMOTES && app.remotes.length > 0) {
      return t('settings.remotesCount', app.remotes.length);
    }
    return '';
  }

  build() {
    Column() {
      PageHeader({ title: t('nav.settings'), subtitle: app.managing !== null ? app.managing.name : '' })
      Scroll() {
        Column({ space: 18 }) {
          ForEach(this.groups(), (g: SettingsGroup) => {
            Column() {
              ForEach(g.items, (it: SettingsItem, i: number) => {
                if (i > 0) {
                  Divider().strokeWidth(0.5).color(theme.c.border).margin({ left: 50 })
                }
                ListRow({
                  icon: it.icon, iconColor: theme.c.accent, title: it.label, trailing: this.subtitle(it.page), chevron: true,
                  onTap: () => {
                    if (it.page === PageId.SHARES) {
                      app.go(PageId.SHARES, true);
                    } else {
                      app.openSettings(it.page);
                    }
                  }
                })
              }, (it: SettingsItem) => it.page)
            }
            .width('100%')
            .borderRadius(12)
            .clip(true)
          }, (g: SettingsGroup) => g.key + g.items.length)
        }
        .width('100%')
        .padding({ left: 16, right: 16, top: 4, bottom: 24 })
      }
      .layoutWeight(1)
      .align(Alignment.Top)
      .scrollBar(BarState.Off)
    }
    .width('100%')
    .height('100%')
  }
}
