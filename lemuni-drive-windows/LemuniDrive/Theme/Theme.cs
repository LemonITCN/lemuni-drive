using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Interop;
using System.Windows.Media;
using Microsoft.Win32;

namespace LemuniDrive;

/// <summary>
/// 配色（docs/design.md §1、§5）：设计令牌浅色 / 深色两套；强调色五种（柠檬绿默认、海蓝、靛紫、珊瑚橙、石墨）或跟随系统强调色；
/// 外观跟随系统或固定浅色 / 深色；密度舒适 / 紧凑。全部由界面偏好（Prefs）决定，ApplyPrefs 统一生效。
/// 普通控件用 SetResourceReference 绑定资源键（换主题时只换资源里的画刷，界面不重建）；自绘部分读这里的颜色并订阅 Changed。
/// 资源键沿用 Lemi 的 lm.* 前缀（控件模板 Styles.cs 与 Lemi 同源），新令牌另加键。
/// </summary>
internal static class Theme
{
    /// <summary>资源键（控件模板与代码共用）</summary>
    public static class K
    {
        public const string Bg = "lm.bg", BgAlt = "lm.bgAlt", Chrome = "lm.chrome", Elevated = "lm.elevated", Input = "lm.input",
            Text = "lm.text", Text2 = "lm.text2", Text3 = "lm.text3", Border = "lm.border", BorderStrong = "lm.borderStrong",
            Hover = "lm.hover", Pressed = "lm.pressed", Selection = "lm.selection", SelectionText = "lm.selectionText",
            Accent = "lm.accent", AccentText = "lm.accentText", AccentSoft = "lm.accentSoft", AccentInk = "lm.accentInk", Focus = "lm.focus",
            Danger = "lm.danger", DangerSoft = "lm.dangerSoft", Warning = "lm.warning", WarningSoft = "lm.warningSoft", Success = "lm.success", SuccessSoft = "lm.successSoft", Info = "lm.info",
            CodeBg = "lm.codeBg", Scrim = "lm.scrim", ScrollThumb = "lm.scrollThumb", ScrollThumbHover = "lm.scrollThumbHover",
            // 设计令牌（docs/design.md §1）
            Outer = "lm.outer", Win = "lm.win", Side = "lm.side", Surface = "lm.surface", Surface2 = "lm.surface2", Line = "lm.line", Zebra = "lm.zebra",
            UiFont = "lm.uiFont", MonoFont = "lm.monoFont", IconFont = "lm.iconFont", ZoomTransform = "lm.zoom";
    }

    public static readonly Observable Changed = new();
    public static bool Dark;
    /// <summary>紧凑密度（列表行高、侧栏卡片、卡片内边距）</summary>
    public static bool Compact;
    /// <summary>自测时固定「跟随系统强调色」读到的颜色（输出与运行机器的系统设置无关）</summary>
    public static Color? FixedAccent;

    public static Color Accent, AccentText, AccentSoft, AccentInk, Danger, DangerSoft, Warning, WarningSoft, Success, SuccessSoft, Info, Text, Text2, Text3,
        Border, BorderStrong, Bg, BgAlt, Chrome, Elevated, Input, Hover, Pressed, CodeBg, Outer, Win, Side, Surface, Surface2, Line;

    public static readonly FontFamily UiFont = new("Segoe UI Variable Text, Segoe UI, Microsoft YaHei UI, Microsoft YaHei, SimSun");
    public static readonly FontFamily MonoFont = new("Cascadia Mono, Consolas, Microsoft YaHei UI, Microsoft YaHei, SimSun");
    /// <summary>系统图标字体：Windows 11 的 Segoe Fluent Icons，Windows 10 的 Segoe MDL2 Assets（码位相同）</summary>
    public static readonly FontFamily IconFont = new("Segoe Fluent Icons, Segoe MDL2 Assets");
    public const double UiSize = 12;
    public static double Zoom = 1;

    /// <summary>列表行高（随密度）</summary>
    public static double RowHeight => Compact ? 26 : 32;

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

    /// <summary>系统强调色（HKCU\Software\Microsoft\Windows\DWM\AccentColor，ABGR）；读不到时为 null</summary>
    public static Color? SystemAccent()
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
        return null;
    }

    /// <summary>系统是否提供强调色（外观页「跟随系统」选项）</summary>
    public static bool HasSystemAccent => FixedAccent != null || SystemAccent() != null;

    /// <summary>按偏好里的外观（跟随系统 / 浅色 / 深色）算出是否深色</summary>
    public static bool WantDark() => Prefs.Appearance switch
    {
        "light" => false,
        "dark" => true,
        _ => SystemIsDark(),
    };

    /// <summary>按偏好重新应用外观、强调色与密度</summary>
    public static void ApplyPrefs() => Apply(WantDark());

    public static void Apply(bool dark)
    {
        Dark = dark;
        Compact = Prefs.Density == "compact";
        Color P(string light, string darkHex) => Colors2.Parse(dark ? darkHex : light);
        // 设计令牌（docs/design.md §1）
        Outer = P("#EEF1EE", "#0F1311");
        Win = P("#F8FAF8", "#161B18");
        Side = P("#F1F4F1", "#131815");
        Surface = P("#FFFFFF", "#1C221E");
        Surface2 = P("#F4F7F4", "#212823");
        Line = P("#E1E7E1", "#2A322D");
        Text = P("#17201A", "#E8EEE9");
        Text2 = P("#5C685F", "#A3ADA6");
        Text3 = P("#8B968E", "#6F7A72");
        Warning = P("#C27A12", "#E0A54A");
        WarningSoft = P("#FBF0DD", "#3A2E18");
        Danger = P("#C8463C", "#E36B60");
        Success = P("#2F9E57", "#4CC277");
        Info = P("#2F6FE4", "#5E97F6");
        // 强调色：五种预设，或跟随系统（系统色按明度调到深浅底上都可读，soft / ink 由它混出来）
        var id = Prefs.Accent;
        if (id == "system" && (FixedAccent ?? SystemAccent()) is { } sys)
        {
            var a = sys;
            var luma = Colors2.Luma(a);
            if (dark && luma < 0.45) a = Colors2.Mix(a, Colors.White, 0.35);
            if (!dark && luma > 0.55) a = Colors2.Mix(a, Colors.Black, 0.3);
            Accent = a;
            AccentSoft = Colors2.Mix(Surface, a, dark ? 0.2 : 0.12);
            AccentInk = dark ? Colors2.Mix(a, Colors.White, 0.4) : Colors2.Mix(a, Colors.Black, 0.3);
        }
        else
        {
            var (acc, soft, ink) = Browse.AccentPalette(id, dark);
            Accent = Colors2.Parse(acc);
            AccentSoft = Colors2.Parse(soft);
            AccentInk = Colors2.Parse(ink);
        }
        // 旧资源键映射到令牌
        Bg = Surface;
        BgAlt = Surface2;
        Chrome = Side;
        Elevated = dark ? Colors2.Parse("#222924") : Surface;
        Input = dark ? Colors2.Parse("#171C19") : Surface;
        Border = Line;
        BorderStrong = Colors2.Mix(Line, Text, dark ? 0.14 : 0.1);
        Hover = Colors2.WithAlpha(Text, dark ? 0.06 : 0.045);
        Pressed = Colors2.WithAlpha(Text, dark ? 0.1 : 0.08);
        AccentText = Colors2.Luma(Accent) > 0.62 ? Color.FromRgb(0x10, 0x16, 0x12) : Colors.White;
        DangerSoft = Colors2.WithAlpha(Danger, dark ? 0.18 : 0.1);
        SuccessSoft = Colors2.WithAlpha(Success, dark ? 0.16 : 0.12);
        CodeBg = Surface2;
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
        S(K.Selection, AccentSoft);
        S(K.AccentInk, AccentInk);
        S(K.Outer, Outer);
        S(K.Win, Win);
        S(K.Side, Side);
        S(K.Surface, Surface);
        S(K.Surface2, Surface2);
        S(K.Line, Line);
        S(K.Zebra, Colors2.WithAlpha(Text, Dark ? 0.025 : 0.022));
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
