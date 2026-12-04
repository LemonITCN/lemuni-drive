using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Interop;
using System.Windows.Media;
using Microsoft.Win32;

namespace LemuniDrive;

/// <summary>
/// 配色：浅色 / 深色两套，跟随系统（docs/desktop.md §1）；强调色取系统强调色（自测时固定）。
/// 普通控件用 SetResourceReference 绑定资源键（换主题时只换资源里的画刷，界面不重建）；自绘部分读这里的颜色并订阅 Changed。
/// 资源键沿用 Lemi 的 lm.* 前缀（控件模板 Styles.cs 与 Lemi 同源）。
/// </summary>
internal static class Theme
{
    /// <summary>资源键（控件模板与代码共用）</summary>
    public static class K
    {
        public const string Bg = "lm.bg", BgAlt = "lm.bgAlt", Chrome = "lm.chrome", Elevated = "lm.elevated", Input = "lm.input",
            Text = "lm.text", Text2 = "lm.text2", Text3 = "lm.text3", Border = "lm.border", BorderStrong = "lm.borderStrong",
            Hover = "lm.hover", Pressed = "lm.pressed", Selection = "lm.selection", SelectionText = "lm.selectionText",
            Accent = "lm.accent", AccentText = "lm.accentText", AccentSoft = "lm.accentSoft", Focus = "lm.focus",
            Danger = "lm.danger", DangerSoft = "lm.dangerSoft", Warning = "lm.warning", WarningSoft = "lm.warningSoft", Success = "lm.success", SuccessSoft = "lm.successSoft", Info = "lm.info",
            CodeBg = "lm.codeBg", Scrim = "lm.scrim", ScrollThumb = "lm.scrollThumb", ScrollThumbHover = "lm.scrollThumbHover",
            UiFont = "lm.uiFont", MonoFont = "lm.monoFont", IconFont = "lm.iconFont", ZoomTransform = "lm.zoom";
    }

    public static readonly Observable Changed = new();
    public static bool Dark;
    /// <summary>自测时固定强调色（输出与运行机器的系统设置无关）</summary>
    public static Color? FixedAccent;

    public static Color Accent, AccentText, AccentSoft, Danger, DangerSoft, Warning, WarningSoft, Success, SuccessSoft, Info, Text, Text2, Text3,
        Border, BorderStrong, Bg, BgAlt, Chrome, Elevated, Input, Hover, Pressed, CodeBg;

    public static readonly FontFamily UiFont = new("Segoe UI Variable Text, Segoe UI, Microsoft YaHei UI, Microsoft YaHei, SimSun");
    public static readonly FontFamily MonoFont = new("Cascadia Mono, Consolas, Microsoft YaHei UI, Microsoft YaHei, SimSun");
    /// <summary>系统图标字体：Windows 11 的 Segoe Fluent Icons，Windows 10 的 Segoe MDL2 Assets（码位相同）</summary>
    public static readonly FontFamily IconFont = new("Segoe Fluent Icons, Segoe MDL2 Assets");
    public const double UiSize = 12;
    public static double Zoom = 1;

    public static bool SystemIsDark()
    {
        try
        {
            using var k = Registry.CurrentUser.OpenSubKey(@"Software\Microsoft\Windows\CurrentVersion\Themes\Personalize");
            if (k?.GetValue("AppsUseLightTheme") is int v) return v == 0;
        }
        catch { }
        return false;
    }

    /// <summary>系统强调色（HKCU\Software\Microsoft\Windows\DWM\AccentColor，ABGR）；读不到时用默认蓝</summary>
    public static Color SystemAccent()
    {
        try
        {
            using var k = Registry.CurrentUser.OpenSubKey(@"Software\Microsoft\Windows\DWM");
            if (k?.GetValue("AccentColor") is int v)
            {
                var u = unchecked((uint)v);
                return Color.FromRgb((byte)(u & 0xff), (byte)(u >> 8 & 0xff), (byte)(u >> 16 & 0xff));
            }
        }
        catch { }
        return Color.FromRgb(0x00, 0x67, 0xc0);
    }

    public static void Apply(bool dark)
    {
        Dark = dark;
        var accent = FixedAccent ?? SystemAccent();
        // 系统强调色在深色底上常常太暗、在浅色底上太亮：按明度调到可读范围
        var luma = Colors2.Luma(accent);
        if (dark && luma < 0.45) accent = Colors2.Mix(accent, Colors.White, 0.35);
        if (!dark && luma > 0.6) accent = Colors2.Mix(accent, Colors.Black, 0.3);
        Accent = accent;
        Danger = Colors2.Parse(dark ? "#ff6b6b" : "#c42b1c");
        Warning = Colors2.Parse(dark ? "#fce100" : "#9d5d00");
        Success = Colors2.Parse(dark ? "#6ccb5f" : "#0f7b0f");
        Info = Colors2.Parse(dark ? "#60cdff" : "#005fb8");
        Text = Colors2.Parse(dark ? "#ffffff" : "#1b1b1b");
        Text2 = Colors2.Parse(dark ? "#c5c5c5" : "#5d5d5d");
        Text3 = Colors2.Parse(dark ? "#8a8a8a" : "#8b8b8b");
        Bg = Colors2.Parse(dark ? "#202020" : "#ffffff");
        BgAlt = Colors2.Parse(dark ? "#272727" : "#f9f9f9");
        Chrome = Colors2.Parse(dark ? "#1c1c1c" : "#f3f3f3");
        Elevated = Colors2.Parse(dark ? "#2c2c2c" : "#ffffff");
        Input = Colors2.Parse(dark ? "#2d2d2d" : "#ffffff");
        Border = Colors2.Parse(dark ? "#3a3a3a" : "#e5e5e5");
        BorderStrong = Colors2.Parse(dark ? "#4d4d4d" : "#cfcfcf");
        Hover = Colors2.WithAlpha(Text, dark ? 0.07 : 0.05);
        Pressed = Colors2.WithAlpha(Text, dark ? 0.11 : 0.09);
        AccentText = Colors2.Luma(Accent) > 0.6 ? Color.FromRgb(0x10, 0x10, 0x10) : Colors.White;
        AccentSoft = Colors2.WithAlpha(Accent, dark ? 0.24 : 0.14);
        DangerSoft = Colors2.WithAlpha(Danger, dark ? 0.16 : 0.1);
        WarningSoft = Colors2.WithAlpha(Warning, dark ? 0.16 : 0.12);
        SuccessSoft = Colors2.WithAlpha(Success, dark ? 0.14 : 0.12);
        CodeBg = Colors2.WithAlpha(Text2, dark ? 0.16 : 0.08);
        UpdateResources();
        Changed.Notify();
    }

    // ---------- 画刷缓存 ----------

    private static readonly Dictionary<Color, SolidColorBrush> BrushCache = new();

    public static SolidColorBrush BrushOf(Color c)
    {
        if (BrushCache.TryGetValue(c, out var b)) return b;
        b = new SolidColorBrush(c);
        b.Freeze();
        if (BrushCache.Count > 4000) BrushCache.Clear();
        BrushCache[c] = b;
        return b;
    }

    public static Pen PenOf(Color c, double w)
    {
        var p = new Pen(BrushOf(c), w);
        p.Freeze();
        return p;
    }

    /// <summary>把颜色写进应用资源（DynamicResource / SetResourceReference 自动更新）</summary>
    public static void UpdateResources()
    {
        var app = Application.Current;
        if (app == null) return;
        var r = app.Resources;
        void S(string k, Color c) => r[k] = BrushOf(c);
        S(K.Bg, Bg);
        S(K.BgAlt, BgAlt);
        S(K.Chrome, Chrome);
        S(K.Elevated, Elevated);
        S(K.Input, Input);
        S(K.Text, Text);
        S(K.Text2, Text2);
        S(K.Text3, Text3);
        S(K.Border, Border);
        S(K.BorderStrong, BorderStrong);
        S(K.Hover, Hover);
        S(K.Pressed, Pressed);
        S(K.Selection, Colors2.WithAlpha(Accent, Dark ? 0.32 : 0.22));
        S(K.SelectionText, Text);
        S(K.Accent, Accent);
        S(K.AccentText, AccentText);
        S(K.AccentSoft, AccentSoft);
        S(K.Focus, Colors2.WithAlpha(Accent, 0.8));
        S(K.Danger, Danger);
        S(K.DangerSoft, DangerSoft);
        S(K.Warning, Warning);
        S(K.WarningSoft, WarningSoft);
        S(K.SuccessSoft, SuccessSoft);
        S(K.Success, Success);
        S(K.Info, Info);
        S(K.CodeBg, CodeBg);
        S(K.Scrim, Colors2.WithAlpha(Colors.Black, Dark ? 0.5 : 0.28));
        S(K.ScrollThumb, Colors2.WithAlpha(Text, Dark ? 0.22 : 0.24));
        S(K.ScrollThumbHover, Colors2.WithAlpha(Text, Dark ? 0.36 : 0.4));
        r[K.UiFont] = UiFont;
        r[K.MonoFont] = MonoFont;
        r[K.IconFont] = IconFont;
        var z = new ScaleTransform(Zoom, Zoom);
        z.Freeze();
        r[K.ZoomTransform] = z;
    }

    // ---------- 窗口外框：深色标题栏、Windows 11 圆角 ----------

    public static void ApplyWindowFrame(Window w)
    {
        try
        {
            var hwnd = new WindowInteropHelper(w).Handle;
            if (hwnd == IntPtr.Zero) return;
            var dark = Dark ? 1 : 0;
            // DWMWA_USE_IMMERSIVE_DARK_MODE：Windows 10 20H1 起是 20，更早的版本是 19
            if (DwmSetWindowAttribute(hwnd, 20, ref dark, sizeof(int)) != 0) DwmSetWindowAttribute(hwnd, 19, ref dark, sizeof(int));
            var round = 2; // DWMWA_WINDOW_CORNER_PREFERENCE = DWMWCP_ROUND（Windows 11）
            DwmSetWindowAttribute(hwnd, 33, ref round, sizeof(int));
            var b = Border;
            var colorRef = b.R | (b.G << 8) | (b.B << 16);
            DwmSetWindowAttribute(hwnd, 34, ref colorRef, sizeof(int));
        }
        catch { }
    }

    [DllImport("dwmapi.dll", PreserveSig = true)]
    private static extern int DwmSetWindowAttribute(IntPtr hwnd, int attr, ref int value, int size);
}

/// <summary>颜色字符串解析与混合</summary>
internal static class Colors2
{
    public static Color Parse(string? s, Color? def = null)
    {
        if (string.IsNullOrEmpty(s)) return def ?? Colors.Transparent;
        var h = s!.Trim();
        if (h.StartsWith("#", StringComparison.Ordinal)) h = h.Substring(1);
        try
        {
            if (h.Length == 3) h = new string(new[] { h[0], h[0], h[1], h[1], h[2], h[2] });
            if (h.Length == 6)
            {
                var v = Convert.ToUInt32(h, 16);
                return Color.FromRgb((byte)(v >> 16), (byte)(v >> 8 & 0xff), (byte)(v & 0xff));
            }
            if (h.Length == 8)
            {
                var v = Convert.ToUInt32(h, 16);
                return Color.FromArgb((byte)(v & 0xff), (byte)(v >> 24), (byte)(v >> 16 & 0xff), (byte)(v >> 8 & 0xff));
            }
        }
        catch { }
        return def ?? Colors.Transparent;
    }

    public static Color WithAlpha(Color c, double a) => Color.FromArgb((byte)Math.Round(255 * Math.Max(0, Math.Min(1, a)) * c.A / 255.0), c.R, c.G, c.B);

    public static Color Mix(Color a, Color b, double t) => Color.FromArgb(
        (byte)Math.Round(a.A + (b.A - a.A) * t), (byte)Math.Round(a.R + (b.R - a.R) * t), (byte)Math.Round(a.G + (b.G - a.G) * t), (byte)Math.Round(a.B + (b.B - a.B) * t));

    /// <summary>相对亮度（0 黑 – 1 白）</summary>
    public static double Luma(Color c) => (0.2126 * c.R + 0.7152 * c.G + 0.0722 * c.B) / 255.0;
}
