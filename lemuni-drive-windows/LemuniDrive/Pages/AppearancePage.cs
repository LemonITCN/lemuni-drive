using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 设置 → 外观（docs/design.md §5）：强调色（柠檬绿默认、海蓝、靛紫、珊瑚橙、石墨，系统提供时加「跟随系统」）、
/// 外观（跟随系统 / 浅色 / 深色）、密度（舒适 / 紧凑）、默认视图与默认卡片大小、是否显示隐藏文件与扩展名；下方实时预览。
/// 改动立即生效（界面偏好，不进守护进程）。
/// </summary>
internal sealed class AppearancePage : Page
{
    public override string Id => "appearance";
    public override string Title => L.T("win.appearance.title");
    private readonly Border body = new();

    protected override void Build()
    {
        Content.Child = K.Scroll(body);
        Prefs.AppearanceChanged.Watch(this, Render);
        Theme.Changed.Watch(this, Render);
    }

    protected override Task Load()
    {
        Render();
        return Task.CompletedTask;
    }

    private static void Apply()
    {
        Theme.ApplyPrefs();
        Prefs.AppearanceChanged.Notify();
    }

    private void Render()
    {
        var accents = Browse.AccentIds.Select(id => (id, L.T("win.appearance.accent." + id))).ToList();
        if (Theme.HasSystemAccent) accents.Add(("system", L.T("win.appearance.accent.system")));
        var swatches = K.Row(14, accents.Select(a => (UIElement?)Swatch(a.Item1, a.Item2)));
        swatches.HorizontalAlignment = HorizontalAlignment.Left;

        var theme = new Segmented(new[] { ("system", L.T("win.appearance.theme.system")), ("light", L.T("win.appearance.theme.light")), ("dark", L.T("win.appearance.theme.dark")) }, Prefs.Appearance);
        theme.Changed += v =>
        {
            Prefs.Appearance = v;
            Apply();
        };
        var density = new Segmented(new[] { ("comfortable", L.T("win.appearance.density.comfortable")), ("compact", L.T("win.appearance.density.compact")) }, Prefs.Density);
        density.Changed += v =>
        {
            Prefs.Density = v;
            Apply();
        };
        var view = new Segmented(new[] { ("cards", L.T("win.appearance.view.cards")), ("list", L.T("win.appearance.view.list")) }, Prefs.DefaultView);
        view.Changed += v =>
        {
            Prefs.DefaultView = v;
            Prefs.AppearanceChanged.Notify();
        };
        var sizeLabel = K.Text(L.T("win.appearance.px", "n", (int)Prefs.DefaultCardSize), 12, TK.Text2);
        System.Windows.Documents.Typography.SetNumeralAlignment(sizeLabel, FontNumeralAlignment.Tabular);
        var size = new SizeSlider(Prefs.DefaultCardSize) { Width = 220 };
        size.Changed += v =>
        {
            Prefs.DefaultCardSize = v;
            sizeLabel.Text = L.T("win.appearance.px", "n", (int)v);
            preview.Child = Preview();
        };
        var hidden = new ToggleSwitch(Prefs.ShowHidden);
        hidden.Changed += on =>
        {
            Prefs.ShowHidden = on;
            Prefs.AppearanceChanged.Notify();
        };
        var ext = new ToggleSwitch(Prefs.ShowExtensions);
        ext.Changed += on =>
        {
            Prefs.ShowExtensions = on;
            Prefs.AppearanceChanged.Notify();
        };
        preview.Child = Preview();
        const double lw = 160;
        var content = K.Col(0,
            K.Section(L.T("win.appearance.accent"), swatches),
            K.Section(L.T("win.appearance.look"),
                K.FormRow(L.T("win.appearance.theme"), K.Left(theme), labelWidth: lw),
                K.FormRow(L.T("win.appearance.density"), K.Row(6, density, K.Info(L.T("win.appearance.density_info"))), labelWidth: lw)),
            K.Section(L.T("win.appearance.files"),
                K.FormRow(L.T("win.appearance.default_view"), K.Row(6, view, K.Info(L.T("win.appearance.default_view_info"))), labelWidth: lw),
                K.FormRow(L.T("win.appearance.default_size"), K.Row(10, size, sizeLabel), labelWidth: lw),
                K.FormRow(L.T("win.files.show_hidden"), K.Row(6, hidden, K.Info(L.T("win.appearance.hidden_info"))), labelWidth: lw),
                K.FormRow(L.T("win.files.show_ext"), K.Left(ext), labelWidth: lw)),
            K.Section(L.T("win.appearance.preview"), preview));
        content.MaxWidth = 760;
        content.HorizontalAlignment = HorizontalAlignment.Left;
        body.Child = K.Pad(content, 24, 12, 24, 24);
    }

    private readonly Border preview = new();

    /// <summary>强调色色块：圆形，选中时外圈描边并打勾；下方名称</summary>
    private FrameworkElement Swatch(string id, string label)
    {
        Color c;
        if (id == "system") c = Theme.FixedAccent ?? Theme.SystemAccent() ?? Theme.Accent;
        else c = Colors2.Parse(Browse.AccentPalette(id, Theme.Dark).Accent);
        var on = Prefs.Accent == id;
        var dot = new Border { Width = 30, Height = 30, CornerRadius = new CornerRadius(15), Background = Theme.BrushOf(c), HorizontalAlignment = HorizontalAlignment.Center };
        if (id == "system")
        {
            // 跟随系统：左半系统色、右半柠檬绿，示意「取系统的」
            dot.Background = new LinearGradientBrush(new GradientStopCollection { new(c, 0), new(c, 0.5), new(Theme.Surface2, 0.5), new(Theme.Surface2, 1) }, new Point(0, 0), new Point(1, 1));
            dot.BorderThickness = new Thickness(1);
            dot.BorderBrush = Theme.BrushOf(Theme.Line);
        }
        if (on)
        {
            var check = new IconView("check", 13) { Foreground = Theme.BrushOf(Colors2.Luma(c) > 0.62 ? Colors.Black : Colors.White), HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Center };
            dot.Child = check;
        }
        var ring = new Border { Width = 38, Height = 38, CornerRadius = new CornerRadius(19), BorderThickness = new Thickness(2), Child = dot, HorizontalAlignment = HorizontalAlignment.Center, Padding = new Thickness(2) };
        ring.BorderBrush = on ? Theme.BrushOf(c) : Brushes.Transparent;
        var t = K.Text(label, 11.5, on ? TK.Text : TK.Text2, on ? FontWeights.SemiBold : FontWeights.Normal);
        t.HorizontalAlignment = HorizontalAlignment.Center;
        var b = new Btn { Child = K.Col(6, ring, t), Padding = new Thickness(6, 4, 6, 4), CornerRadius = new CornerRadius(10), NormalKey = null, MinWidth = 64 };
        b.Click += () =>
        {
            Prefs.Accent = id;
            Apply();
        };
        AutomationProperties2.SetName(b, label);
        return b;
    }

    /// <summary>预览：三张卡片 + 两行列表，跟着强调色、密度、卡片大小与扩展名设置变化</summary>
    private static FrameworkElement Preview()
    {
        var samples = new[]
        {
            Json.O("name", L.IsZh ? "项目资料" : "Projects", "path", "/p/a", "is_dir", true),
            Json.O("name", L.IsZh ? "季度报告.pdf" : "Quarterly Report.pdf", "path", "/p/b", "size", 2_480_000),
            Json.O("name", L.IsZh ? "预算.xlsx" : "Budget.xlsx", "path", "/p/c", "size", 86_000),
        };
        var l = Browse.Layout(Prefs.DefaultCardSize * 3 + 2 * 12 + 28, Prefs.DefaultCardSize, 3, Theme.Compact ? 46 : 54);
        var row = new StackPanel { Orientation = Orientation.Horizontal };
        for (var i = 0; i < samples.Length; i++)
        {
            var e = samples[i];
            var c = new Card(e, l) { Width = l.CardWidth, Height = l.CardHeight, Margin = new Thickness(0, 0, 12, 0), Selected = i == 1 };
            c.NameText.Text = Browse.DisplayName(e.Str("name"), e.Bool("is_dir"), Prefs.ShowExtensions);
            c.Sub.Text = e.Bool("is_dir") ? L.T("files.kind_folder") : Fmt.Bytes(e.Long("size"));
            var art = e.Bool("is_dir") ? CardArt.Folder(c.Scale) : CardArt.FileTag(e.Str("name"), c.Scale);
            c.Thumb.Children.Add(art);
            row.Children.Add(c);
        }
        var rows = new StackPanel { Margin = new Thickness(0, 14, 0, 0), MaxWidth = 520, HorizontalAlignment = HorizontalAlignment.Left };
        for (var i = 0; i < samples.Length; i++)
        {
            var e = samples[i];
            var icon = e.Bool("is_dir") ? K.Icon("folder", 15, TK.Accent) : K.Icon(Icons.ForFile(e.Str("name"), false), 15);
            if (!e.Bool("is_dir")) icon.Foreground = Theme.BrushOf(Colors2.Parse(Browse.KindColor(Browse.FileKind(e.Str("name"), false), Theme.Dark)));
            var r = K.Row(8, icon, K.Grow(K.Text(Browse.DisplayName(e.Str("name"), e.Bool("is_dir"), Prefs.ShowExtensions), 12.5)), K.Text(e.Bool("is_dir") ? "—" : Fmt.Bytes(e.Long("size")), 12, TK.Text2));
            var bg = i == 1 ? TK.AccentSoft : i % 2 == 1 ? TK.Zebra : null;
            var rb = K.Box(r, bg, 8, null, new Thickness(10, 0, 12, 0));
            rb.Height = Theme.RowHeight;
            rows.Children.Add(rb);
        }
        return K.Col(0, row, rows);
    }
}
