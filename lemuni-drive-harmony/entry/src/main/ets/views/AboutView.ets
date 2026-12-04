import { bundleManager } from '@kit.AbilityKit';
import { app, PageId } from '../model/AppModel';
import { api } from '../core/Api';
import { t } from '../core/I18n';
import { Info } from '../core/Types';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { Icon } from '../components/Icon';
import { IconBtn, PageHeader } from '../components/Controls';

const REPO: string = 'https://github.com/LemonITCN/lemuni-drive';

class KV {
  k: string;
  v: string;
  copy: boolean;

  constructor(k: string, v: string, copy: boolean = false) {
    this.k = k;
    this.v = v;
    this.copy = copy;
  }
}

/** 关于：应用版本与内核版本、系统、数据目录、开源许可。手机端的升级由应用市场提供（内核不自升级）。 */
@ComponentV2
export struct AboutView {
  @Local info: Info | null = null;
  @Local appVersion: string = '';

  aboutToAppear(): void {
    try {
      this.appVersion = bundleManager.getBundleInfoForSelfSync(bundleManager.BundleFlag.GET_BUNDLE_INFO_DEFAULT).versionName;
    } catch (e) {
      this.appVersion = '';
    }
    api.get<Info>('/info', true).then((i: Info) => {
      this.info = i;
    }).catch(() => {
    });
  }

  private rows(): KV[] {
    const i = this.info;
    const out: KV[] = [
      new KV(t('about.appVersion'), this.appVersion),
      new KV(t('about.coreVersion'), app.coreVersion() + ((i?.commit ?? '').length > 0 ? ' (' + (i?.commit ?? '').substring(0, 12) + ')' : '')),
      new KV(t('about.platform'), (i?.os ?? '') + ' / ' + (i?.arch ?? '')),
      new KV(t('about.dataDir'), app.dataDir, true),
      new KV(t('about.license'), 'MIT'),
    ];
    return out;
  }

  private openRepo(): void {
    const c = app.context;
    if (c === null) {
      return;
    }
    c.openLink(REPO, { appLinkingOnly: false }).catch(() => app.copy(REPO, t('about.linkCopied')));
  }

  build() {
    Column() {
      PageHeader({
        title: t('nav.about'),
        showBack: !app.wide && app.fromMore,
        onBack: () => app.go(PageId.SETTINGS_HOME)
      })
      Scroll() {
        Column({ space: 16 }) {
          Column({ space: 10 }) {
            Image($r('app.media.app_icon')).width(72).height(72).borderRadius(17)
            Text('LemuniDrive').fontSize(Type.title).fontWeight(FontWeight.Bold).fontColor(theme.c.text)
            Text(t('about.tagline')).fontSize(Type.footnote).fontColor(theme.c.text2).textAlign(TextAlign.Center)
          }
          .width('100%')
          .padding({ top: 12, bottom: 8 })
          Column() {
            ForEach(this.rows(), (r: KV, i: number) => {
              Row({ space: 10 }) {
                Text(r.k).fontSize(Type.subhead).fontColor(theme.c.text2)
                Text(r.v).fontSize(Type.subhead).fontColor(theme.c.text).layoutWeight(1).textAlign(TextAlign.End)
                  .maxLines(2).textOverflow({ overflow: TextOverflow.Ellipsis }).wordBreak(WordBreak.BREAK_ALL)
                if (r.copy) {
                  IconBtn({ icon: Icons.copy, label: t('common.copy'), onTap: () => app.copy(r.v) })
                }
              }
              .width('100%')
              .constraintSize({ minHeight: 48 })
              .padding({ left: 16, right: r.copy ? 4 : 16 })
              .border({ width: { top: i === 0 ? 0 : 0.5 }, color: theme.c.border })
            }, (r: KV) => r.k)
          }
          .width('100%')
          .borderRadius(12)
          .backgroundColor(theme.c.surface)
          Row({ space: 12 }) {
            Icon({ d: Icons.code, iconSize: 20, color: theme.c.accent })
            Column({ space: 2 }) {
              Text(t('about.source')).fontSize(Type.callout).fontColor(theme.c.text)
              Text(REPO).fontSize(Type.caption).fontColor(theme.c.text3)
            }
            .alignItems(HorizontalAlign.Start)
            .layoutWeight(1)
            Icon({ d: Icons.externalLink, iconSize: 16, color: theme.c.text3 })
          }
          .width('100%')
          .padding(16)
          .borderRadius(12)
          .backgroundColor(theme.c.surface)
          .onClick(() => this.openRepo())
          Text(t('about.updates')).fontSize(Type.caption).fontColor(theme.c.text3).width('100%')
          Text(t('about.notices')).fontSize(Type.caption).fontColor(theme.c.text3).width('100%')
        }
        .width('100%')
        .padding({ left: 16, right: 16, bottom: 24 })
        .constraintSize({ maxWidth: 640 })
      }
      .layoutWeight(1)
      .align(Alignment.Top)
      .scrollBar(BarState.Off)
    }
    .width('100%')
    .height('100%')
  }
}
