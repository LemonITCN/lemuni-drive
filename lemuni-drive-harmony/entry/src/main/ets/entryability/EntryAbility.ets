import { AbilityConstant, Configuration, ConfigurationConstant, UIAbility, Want } from '@kit.AbilityKit';
import { display, window, KeyboardAvoidMode } from '@kit.ArkUI';
import { hilog } from '@kit.PerformanceAnalysisKit';
import { app } from '../model/AppModel';
import { theme, Density } from '../theme/Theme';
import { i18nState } from '../core/I18n';

const TAG = 'LemuniDrive';

export default class EntryAbility extends UIAbility {
  onCreate(want: Want, launchParam: AbilityConstant.LaunchParam): void {
    try {
      Density.value = display.getDefaultDisplaySync().densityPixels;
    } catch (e) {
      Density.value = 2;
    }
    theme.systemDark = this.context.config.colorMode === ConfigurationConstant.ColorMode.COLOR_MODE_DARK;
    app.handleWant(want);
    app.init(this.context);
  }

  onWindowStageCreate(windowStage: window.WindowStage): void {
    windowStage.loadContent('pages/Index', (err) => {
      if (err.code) {
        hilog.error(0x4c44, TAG, 'loadContent failed %{public}d', err.code);
        return;
      }
      // 键盘弹出时页面缩高（不整体上推），表单底部的按钮留在键盘上方
      try {
        windowStage.getMainWindowSync().getUIContext().setKeyboardAvoidMode(KeyboardAvoidMode.RESIZE);
      } catch (e) {
        hilog.warn(0x4c44, TAG, 'keyboard avoid mode failed');
      }
    });
    windowStage.getMainWindow().then((win: window.Window) => {
      app.window = win;
      // 窗口尺寸换成 vp（折叠、展开、分屏、旋转时都会变，断点跟着切）
      const toVp = (px: number): number => px / Density.value;
      try {
        const rect = win.getWindowProperties().windowRect;
        app.setWindowSize(toVp(rect.width), toVp(rect.height));
      } catch (e) {
        hilog.warn(0x4c44, TAG, 'window size unavailable');
      }
      win.on('windowSizeChange', (size: window.Size) => {
        try {
          Density.value = display.getDefaultDisplaySync().densityPixels;
        } catch (e) {
          // 保持原值
        }
        app.setWindowSize(toVp(size.width), toVp(size.height));
      });
      app.applySystemBars();
    });
  }

  onConfigurationUpdate(config: Configuration): void {
    // 应用固定了浅色 / 深色时，这里收到的是应用的颜色模式；只有跟随系统时才代表系统
    if (theme.mode === 'system') {
      theme.systemDark = config.colorMode === ConfigurationConstant.ColorMode.COLOR_MODE_DARK;
    }
    if (theme.accent === 'system') {
      app.readSystemAccent();
    }
    app.applySystemBars();
    i18nState.systemChanged();
  }

  onNewWant(want: Want, launchParam: AbilityConstant.LaunchParam): void {
    app.handleWant(want);
  }

  onDestroy(): void {
    app.stop();
  }
}
