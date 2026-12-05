// 由 scripts/brand/gen-brand.py 生成，改图标请改那里。
namespace LemuniDrive.Theme;

/// <summary>品牌标图形（1024 画布）：深色微渐变圆角底 + 黄绿渐变云朵，正中镂空鼠标箭头。</summary>
internal static class BrandMark
{
    public const double Size = 1024, Radius = 230;
    public const string BgTop = "#252A26", BgBottom = "#141714";
    public static readonly (double Offset, string Color)[] Stops = { (0, "#FFE94A"), (0.5, "#C9E64B"), (1, "#4FD65A") };
    public const double GradX1 = 260, GradY1 = 290, GradX2 = 800, GradY2 = 690;
    /// <summary>云朵与箭头，奇偶填充（F0）使箭头处镂空</summary>
    public const string Glyph = "F0 M692 674 L345 674 A112 112 0 0 1 348 450 A172 172 0 0 1 691.1 430 A122 122 0 0 1 692 674 Z M478 406 L478 538 Q478 550.32 488.56 545.04 L520.24 527.44 L548.4 578.48 Q552.8 586.4 561.6 582 L576.56 573.2 Q584.48 568.8 580.08 560 L551.92 510.72 L588 501.04 Q598.56 497.52 590.64 489.6 L493.84 398.96 Q478 386.64 478 406 Z";
}
