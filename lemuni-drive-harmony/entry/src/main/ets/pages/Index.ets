import { app } from '../model/AppModel';
import { t } from '../core/I18n';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { EmptyState } from '../components/Controls';
import { ToastHost, DialogHost, MenuHost } from '../components/Overlays';
import { Shell } from '../views/Shell';
import { SelfTestPage } from '../views/SelfTest';
import { filesUi } from '../views/files/FileOps';
import { PlayerView } from '../views/files/PlayerView';

/** 应用根：内核启动中 / 启动失败 / 主界面、在线播放窗口（盖住侧栏，全屏时铺满窗口），以及全局的提示条、对话框、操作菜单。 */
@Entry
@ComponentV2
struct Index {
  build() {
    Stack({ alignContent: Alignment.Top }) {
      if (app.selftest) {
        SelfTestPage()
      } else if (app.phase === 'ready') {
        Shell()
      } else if (app.phase === 'failed') {
        Column() {
          EmptyState({
            icon: Icons.warning,
            title: t('boot.failed'),
            message: app.startError,
            action: t('common.retry'),
            danger: true,
            onAction: () => {
              app.start();
            }
          })
        }
        .width('100%')
        .height('100%')
        .justifyContent(FlexAlign.Center)
      } else {
        Column({ space: 14 }) {
          Image($r('app.media.app_icon')).width(64).height(64).borderRadius(15)
          LoadingProgress().width(28).height(28).color(theme.c.text3)
          Text(t('boot.starting')).fontSize(Type.footnote).fontColor(theme.c.text3)
        }
        .width('100%')
        .height('100%')
        .justifyContent(FlexAlign.Center)
      }
      if (app.phase === 'ready' && filesUi.play !== null) {
        PlayerView({ entry: filesUi.play, onClose: () => {
          filesUi.play = null;
        } })
      }
      MenuHost()
      DialogHost()
      ToastHost()
    }
    .width('100%')
    .height('100%')
    .backgroundColor(theme.c.background)
  }

  onBackPress(): boolean | void {
    return app.back();
  }
}
