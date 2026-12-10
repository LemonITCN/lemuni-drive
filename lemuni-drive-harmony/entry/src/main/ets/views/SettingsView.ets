import { fileIo } from '@kit.CoreFileKit';
import { app, PageId } from '../model/AppModel';
import { prefs } from '../model/Prefs';
import { api, errText } from '../core/Api';
import { i18nState, t } from '../core/I18n';
import { Settings } from '../core/Types';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from '../components/Icon';
import { Btn, BtnKind, EmptyState, Field2, Note, PageHeader, SegOption, Segmented, SwitchRow } from '../components/Controls';
import { thumbs, THUMB_DIR } from '../model/Thumbs';

class SettingsPatch {
  timezone?: string;
  trash_retention_days?: number;
  task_concurrency?: number;
  allow_user_storages?: boolean;
}

/**
 * 设置：内核设置（时区、回收站保留天数、传输并发、是否允许普通账号添加自己的存储）与本机界面设置（语言、外观、缓存）。
 * 外观跟随系统深浅色。
 */
@ComponentV2
export struct SettingsView {
  @Local st: Settings | null = null;
  @Local loading: boolean = false;
  @Local error: string = '';
  @Local tz: string = '';
  @Local trashDays: string = '30';
  @Local concurrency: string = '4';
  @Local allowUser: boolean = true;
  @Local saving: boolean = false;
  @Local lang: string = '';
  @Local cacheSize: number = -1;

  aboutToAppear(): void {
    this.lang = prefs.language;
    this.load();
    this.measureCache();
  }

  private async load(): Promise<void> {
    this.loading = this.st === null;
    this.error = '';
    try {
      const s = await api.get<Settings>('/settings');
      this.st = s;
      this.tz = s.timezone ?? '';
      this.trashDays = String(s.trash_retention_days ?? 30);
      this.concurrency = String(s.task_concurrency ?? 4);
      this.allowUser = s.allow_user_storages !== false;
    } catch (e) {
      this.error = errText(e as Error);
    } finally {
      this.loading = false;
    }
  }

  private async save(): Promise<void> {
    const days = Number(this.trashDays);
    const conc = Number(this.concurrency);
    if (!Number.isInteger(days) || days < 0 || !Number.isInteger(conc) || conc < 1 || conc > 32) {
      app.showToast(t('settings.badNumber'), true);
      return;
    }
    this.saving = true;
    try {
      const b = new SettingsPatch();
      b.timezone = this.tz.trim();
      b.trash_retention_days = days;
      b.task_concurrency = conc;
      b.allow_user_storages = this.allowUser;
      this.st = await api.patch<Settings>('/settings', b);
      app.showToast(t('common.saved'));
    } catch (e) {
      app.fail(e as Error);
    } finally {
      this.saving = false;
    }
  }

  private setLang(v: string): void {
    this.lang = v;
    prefs.setLanguage(v);
    i18nState.apply(v);
  }

  private dirSize(path: string): number {
    let total = 0;
    try {
      if (!fileIo.accessSync(path)) {
        return 0;
      }
      const st = fileIo.statSync(path);
      if (!st.isDirectory()) {
        return st.size;
      }
      fileIo.listFileSync(path).forEach((n: string) => {
        total += this.dirSize(path + '/' + n);
      });
    } catch (e) {
      return total;
    }
    return total;
  }

  private measureCache(): void {
    const c = app.context;
    if (c === null) {
      return;
    }
    this.cacheSize = this.dirSize(c.cacheDir + '/preview') + this.dirSize(c.cacheDir + '/share') +
      this.dirSize(c.cacheDir + '/' + THUMB_DIR);
  }

  private clearCache(): void {
    const c = app.context;
    if (c === null) {
      return;
    }
    thumbs.clear();
    ['preview', 'share', THUMB_DIR].forEach((d: string) => {
      try {
        if (fileIo.accessSync(c.cacheDir + '/' + d)) {
          fileIo.rmdirSync(c.cacheDir + '/' + d);
        }
      } catch (e) {
        app.fail(e as Error);
      }
    });
    this.measureCache();
    app.showToast(t('settings.cacheCleared'));
  }

  private sizeText(n: number): string {
    if (n < 0) {
      return '—';
    }
    if (n < 1024 * 1024) {
      return (n / 1024).toFixed(0) + ' KB';
    }
    return (n / 1024 / 1024).toFixed(1) + ' MB';
  }

  build() {
    Column() {
      PageHeader({
        title: t('nav.general'),
        subtitle: app.managing !== null ? app.managing.name : '',
        showBack: !app.wide && app.fromMore,
        onBack: () => app.go(PageId.SETTINGS_HOME)
      })
      Scroll() {
        Column({ space: 14 }) {
          Text(t('settings.app')).fontSize(Type.footnote).fontColor(theme.c.text2).fontWeight(FontWeight.Medium)
          Column({ space: 14 }) {
            Row() {
              Text(t('settings.language')).fontSize(Type.callout).fontColor(theme.c.text).layoutWeight(1)
              Segmented({
                options: [new SegOption('', t('settings.followSystem')), new SegOption('zh', '中文'), new SegOption('en', 'English')],
                selected: this.lang,
                onSelect: (v: string) => this.setLang(v)
              })
            }
            .width('100%')
            Row({ space: 6 }) {
              Text(t('settings.appearance')).fontSize(Type.callout).fontColor(theme.c.text).layoutWeight(1)
              Text(t('settings.appearanceHint')).fontSize(Type.footnote).fontColor(theme.c.text3)
              Icon({ d: Icons.chevronRight, iconSize: 14, color: theme.c.text3, weight: 2 })
            }
            .width('100%')
            .height(32)
            .onClick(() => app.openSettings(PageId.APPEARANCE))
            Row() {
              Column({ space: 2 }) {
                Text(t('settings.cache')).fontSize(Type.callout).fontColor(theme.c.text)
                Text(t('settings.cacheHelp', this.sizeText(this.cacheSize))).fontSize(Type.caption).fontColor(theme.c.text3)
              }
              .alignItems(HorizontalAlign.Start)
              .layoutWeight(1)
              Btn({ label: t('settings.clearCache'), small: true, onTap: () => this.clearCache() })
            }
            .width('100%')
          }
          .setCard()
          Text(t('settings.core')).fontSize(Type.footnote).fontColor(theme.c.text2).fontWeight(FontWeight.Medium)
          if (this.loading) {
            LoadingProgress().width(28).height(28).color(theme.c.text3)
          } else if (this.error.length > 0) {
            EmptyState({ icon: Icons.warning, title: t('settings.loadFailed'), message: this.error, danger: true,
              action: t('common.retry'), onAction: () => this.load() })
          } else {
            Column({ space: 16 }) {
              Field2({ label: t('settings.timezone'), value: this.tz, placeholder: 'Asia/Shanghai', help: t('settings.timezoneHelp'), tip: true,
                onChange: (v: string) => {
                  this.tz = v;
                } })
              Field2({ label: t('settings.trashDays'), value: this.trashDays, numeric: true, help: t('settings.trashDaysHelp'), tip: true,
                onChange: (v: string) => {
                  this.trashDays = v;
                } })
              Field2({ label: t('settings.concurrency'), value: this.concurrency, numeric: true, help: t('settings.concurrencyHelp'), tip: true,
                onChange: (v: string) => {
                  this.concurrency = v;
                } })
              SwitchRow({ label: t('settings.allowUser'), help: t('settings.allowUserHelp'), tip: true, value: this.allowUser,
                onChange: (v: boolean) => {
                  this.allowUser = v;
                } })
              Row() {
                Blank()
                Btn({ label: t('common.save'), kind: BtnKind.PRIMARY, small: true, busy: this.saving, onTap: () => this.save() })
              }
              .width('100%')
            }
            .setCard()
            Note({ text: t('settings.mobileNote') })
          }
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
function setCard() {
  .width('100%')
  .padding(16)
  .borderRadius(12)
  .backgroundColor(theme.c.surface)
  .alignItems(HorizontalAlign.Start)
}
