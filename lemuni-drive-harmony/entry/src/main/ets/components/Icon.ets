import { theme, Density } from '../theme/Theme';

/**
 * 描边图标（theme/Icons.ets 的 24x24 路径，与 Web 同一套）。Shape 的视口按 px 换算：路径坐标是 px，
 * 视口取 24/密度 才能铺满整个图标；线宽同样按视口缩放，所以也要除以密度。
 */
@ComponentV2
export struct Icon {
  @Param @Require d: string;
  @Param iconSize: number = 20;
  @Param color: ResourceColor | undefined = undefined;
  /** 实心部分（*Fill 路径），与描边一起画 */
  @Param fillD: string = '';
  @Param weight: number = 1.7;

  private unit(px: number): number {
    return px / Density.value;
  }

  build() {
    // Shape 里不能放 if（会让视口换算失效）：实心部分单独一个 Shape 叠在下面
    Stack() {
      if (this.fillD.length > 0) {
        Shape() {
          Path().commands(this.fillD).width(this.iconSize).height(this.iconSize)
        }
        .viewPort({ x: 0, y: 0, width: this.unit(24), height: this.unit(24) })
        .width(this.iconSize)
        .height(this.iconSize)
        .fill(this.color ?? theme.c.text2)
        .stroke(Color.Transparent)
      }
      if (this.d.length > 0) {
        Shape() {
          Path().commands(this.d).width(this.iconSize).height(this.iconSize)
        }
        .viewPort({ x: 0, y: 0, width: this.unit(24), height: this.unit(24) })
        .width(this.iconSize)
        .height(this.iconSize)
        .fill(Color.Transparent)
        .stroke(this.color ?? theme.c.text2)
        .strokeWidth(this.unit(this.weight))
        .strokeLineCap(LineCapStyle.Round)
        .strokeLineJoin(LineJoinStyle.Round)
      }
    }
    .width(this.iconSize)
    .height(this.iconSize)
  }
}
