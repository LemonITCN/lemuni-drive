import { app } from '../model/AppModel';
import { theme, Type } from '../theme/Theme';
import { Icons } from '../theme/Icons';
import { IconBtn, emptyBuilder } from './Controls';

/**
 * 表单 / 详情面板：手机上铺满整个内容区（像一个子页面），宽屏上是居中的面板（遮罩点一下关闭）。
 * 内容可滚动；footer 固定在底部（放保存 / 取消等按钮）。
 */
@ComponentV2
export struct SheetFrame {
  @Param @Require title: string;
  @Param subtitle: string = '';
  @Param maxWidth: number = 560;
  @Param scroll: boolean = true;
  @Event onClose: () => void = () => {};
  @BuilderParam body: () => void = emptyBuilder;
  @BuilderParam footer: () => void = emptyBuilder;
  @BuilderParam actions: () => void = emptyBuilder;

  @Builder
  panel() {
    Column() {
      Row({ space: 4 }) {
        IconBtn({ icon: app.wide ? Icons.close : Icons.chevronLeft, label: 'close', onTap: () => this.onClose() })
        Column({ space: 1 }) {
          Text(this.title)
            .fontSize(Type.headline)
            .fontWeight(FontWeight.Bold)
            .fontColor(theme.c.text)
            .maxLines(1)
            .textOverflow({ overflow: TextOverflow.Ellipsis })
          if (this.subtitle.length > 0) {
            Text(this.subtitle)
              .fontSize(Type.caption)
              .fontColor(theme.c.text3)
              .maxLines(1)
              .textOverflow({ overflow: TextOverflow.Ellipsis })
          }
        }
        .alignItems(HorizontalAlign.Start)
        .layoutWeight(1)
        Row({ space: 2 }) {
          this.actions()
        }
      }
      .width('100%')
      .height(56)
      .padding({ left: 8, right: 8 })
      Divider().strokeWidth(0.5).color(theme.c.border)
      if (this.scroll) {
        Scroll() {
          Column() {
            this.body()
          }
          .width('100%')
          .padding({ left: 16, right: 16, top: 12, bottom: 20 })
        }
        .layoutWeight(1)
        .width('100%')
        .align(Alignment.Top)
        .scrollBar(BarState.Auto)
        .edgeEffect(EdgeEffect.Spring)
      } else {
        Column() {
          this.body()
        }
        .layoutWeight(1)
        .width('100%')
      }
      Column() {
        this.footer()
      }
      .width('100%')
    }
    .width('100%')
    .height('100%')
    .backgroundColor(theme.c.background)
  }

  build() {
    if (app.wide) {
      Stack() {
        Column()
          .width('100%')
          .height('100%')
          .backgroundColor(theme.c.scrim)
          .onClick(() => this.onClose())
        Column() {
          this.panel()
        }
        .width('92%')
        .height('88%')
        .constraintSize({ maxWidth: this.maxWidth, maxHeight: 820 })
        .borderRadius(16)
        .clip(true)
        .shadow({ radius: 28, color: theme.c.shadow, offsetY: 6 })
      }
      .width('100%')
      .height('100%')
      .transition(TransitionEffect.OPACITY.animation({ duration: 160 }))
    } else {
      Column() {
        this.panel()
      }
      .width('100%')
      .height('100%')
      .transition(TransitionEffect.translate({ x: 60 }).combine(TransitionEffect.OPACITY).animation({ duration: 200 }))
    }
  }
}

