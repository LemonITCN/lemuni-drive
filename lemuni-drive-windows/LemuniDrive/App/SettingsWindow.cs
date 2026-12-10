using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 设置窗口（docs/desktop.md §6.1，2026-12-04 用户拍板：管理功能收进设置窗口）：左侧分类列表，右侧标题、工具按钮与内容。
/// 分类依次为通用、存储、挂载、远程服务器、Web 端、账号与授权（管理员）、MCP 令牌与 AI 接入、审计（管理员）、高级、关于与更新。
/// 「管理服务器」模式下顶部显示服务器名与「返回本机」，各页数据经代理取得（AppState.Api）。
/// 非模态、单例；Ctrl+, 或侧栏底部的齿轮打开。
/// </summary>
internal sealed class SettingsWindow : Window
{
    public static SettingsWindow? Instance;
    public readonly Grid Root = new();
    private readonly StackPanel list = new();
    private readonly Border banner = new();
    private readonly TextBlock title = K.Title("", 15);
    private readonly Flex tools = new() { Horizontal = true, Spacing = 2 };
    private readonly Border pageHost = new();
    private readonly Dictionary<string, Page> pages = new(StringComparer.Ordinal);
    public string Selected { get; private set; } = "general";
    public Page? Current { get; private set; }

    /// <summary>分类：编号、文案、图标、是否显示</summary>
    public static IEnumerable<(string Id, string Label, string Icon)> Categories()
    {
        var admin = AppState.IsAdmin;
        yield return ("general", L.T("win.settings.cat.general"), "settings");
        yield return ("appearance", L.T("win.appearance.title"), "palette");
        yield return ("storages", L.T("nav.storages"), "storages");
        if (admin && AppState.Has("mounts")) yield return ("mounts", L.T("nav.mounts"), "mounts");
        if (AppState.IsLocalOwner || (!AppState.IsManaging && admin)) yield return ("remotes", L.T("nav.remotes"), "remotes");
        if (admin) yield return ("server", L.T("win.settings.cat.server"), "globe");
        if (admin) yield return ("users", L.T("nav.users"), "users");
        yield return ("tokens", L.T("nav.tokens"), "tokens");
        if (admin) yield return ("audit", L.T("nav.audit"), "audit");
        if (admin) yield return ("advanced", L.T("win.settings.cat.advanced"), "shield");
        yield return ("about", L.T("nav.about"), "about");
    }

    /// <summary>旧的页面编号（主窗口 Navigate、托盘菜单）到设置分类</summary>
    public static string CategoryOf(string id) => id switch
    {
        "settings" => "general",
        "core" => "advanced",
        _ => id,
    };

    public static bool IsSettingsId(string id) => id is "settings" or "general" or "appearance" or "storages" or "mounts" or "remotes" or "server" or "users" or "tokens" or "audit" or "advanced" or "core" or "about";

    /// <summary>打开（或激活）设置窗口并切到某一类</summary>
    public static void Open(string category = "general")
    {
        var w = Instance;
        if (w == null)
        {
            w = new SettingsWindow();
            if (MainWindow.Instance is { IsVisible: true } m)
            {
                w.Owner = m;
                w.WindowStartupLocation = WindowStartupLocation.CenterOwner;
            }
            else w.WindowStartupLocation = WindowStartupLocation.CenterScreen;
        }
        w.Select(CategoryOf(category));
        if (Dialog.Suppress) return;
        w.Show();
        if (w.WindowState == WindowState.Minimized) w.WindowState = WindowState.Normal;
        w.Activate();
    }

    /// <summary>某一类的数据变了（例如侧栏里改了存储）：设置窗口开着且正显示这一类时刷新</summary>
    public static void ReloadPage(string category)
    {
        if (Instance is { } w && w.pages.TryGetValue(category, out var p) && ReferenceEquals(w.Current, p)) p.Reload();
    }

    /// <summary>切换「管理服务器」模式后：清掉各页缓存，回到通用</summary>
    public static void Reset()
    {
        if (Instance is not { } w) return;
        w.pages.Clear();
        w.Current = null;
        w.Select(Categories().Any(c => c.Id == w.Selected) ? w.Selected : "general");
    }

    public SettingsWindow()
    {
        Instance = this;
        Title = L.T("nav.settings") + " - LemuniDrive";
        Width = 1000;
        Height = 680;
        MinWidth = 780;
        MinHeight = 480;
        ShowInTaskbar = true;
        UseLayoutRounding = true;
        SetResourceReference(BackgroundProperty, TK.Bg);
        SetResourceReference(ForegroundProperty, TK.Text);
        SetResourceReference(FontFamilyProperty, TK.UiFont);
        FontSize = Theme.UiSize;
        TextOptions.SetTextFormattingMode(this, TextFormattingMode.Display);
        if (AppIcon.Image is { } icon) Icon = icon;
        SourceInitialized += (_, _) => Theme.ApplyWindowFrame(this);
        Theme.Changed.Watch(this, () => Theme.ApplyWindowFrame(this));

        Root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(210) });
        Root.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        Root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });

        var scroll = K.Scroll(list);
        scroll.Padding = new Thickness(0, 10, 0, 10);
        Root.Children.Add(K.Bg(new Border { Child = scroll }, TK.Chrome));
        var line = K.VLine();
        Grid.SetColumn(line, 1);
        Root.Children.Add(line);

        var right = new Grid();
        right.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        right.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        right.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        right.Children.Add(banner);
        var bar = K.Row(8, K.Grow(title), tools);
        bar.Height = 48;
        bar.Margin = new Thickness(16, 0, 12, 0);
        var barHost = K.Box(bar, TK.Bg, 0, TK.Border, null, new Thickness(0, 0, 0, 1));
        Grid.SetRow(barHost, 1);
        right.Children.Add(barHost);
        Grid.SetRow(pageHost, 2);
        right.Children.Add(pageHost);
        Grid.SetColumn(right, 2);
        Root.Children.Add(right);
        Content = Root;

        AppState.Changed.Watch(this, () => Ui.Coalesce(this, RenderChrome));
        InputBindings.Add(new KeyBinding(new Cmd(() => Current?.Reload()), Key.F5, ModifierKeys.None));
        InputBindings.Add(new KeyBinding(new Cmd(() => Current?.Reload()), Key.R, ModifierKeys.Control));
        InputBindings.Add(new KeyBinding(new Cmd(Close), Key.Escape, ModifierKeys.None));
        Closed += (_, _) =>
        {
            if (ReferenceEquals(Instance, this)) Instance = null;
        };
        RenderChrome();
    }

    public void Select(string category)
    {
        if (!Categories().Any(c => c.Id == category)) category = "general";
        Selected = category;
        if (!pages.TryGetValue(category, out var page))
        {
            page = category switch
            {
                "appearance" => new AppearancePage(),
                "storages" => new StoragesPage(),
                "mounts" => new MountsPage(),
                "remotes" => new RemotesPage(),
                "server" => new SettingsPage("server"),
                "users" => new UsersPage(),
                "tokens" => new TokensPage(),
                "audit" => new AuditPage(),
                "advanced" => new SettingsPage("core"),
                "about" => new AboutPage(),
                _ => new SettingsPage("general"),
            };
            pages[category] = page;
        }
        if (!ReferenceEquals(Current, page))
        {
            Current = page;
            pageHost.Child = null;
            Region.Detach(page);
            pageHost.Child = page;
        }
        page.Reload();
        RefreshToolbar();
        RenderList();
    }

    public void RefreshToolbar()
    {
        var p = Current;
        title.Text = p?.Title ?? "";
        tools.Children.Clear();
        if (p == null) return;
        foreach (var t in p.Toolbar())
            if (t != null)
            {
                Region.Detach(t);
                tools.Children.Add(t);
            }
    }

    private void RenderChrome()
    {
        // 权限或模式变了：当前分类不再可见时回到通用
        if (!Categories().Any(c => c.Id == Selected))
        {
            Select("general");
            return;
        }
        RenderList();
        if (AppState.Managing is { } m)
        {
            var row = K.Row(10, K.Icon("server", 15, TK.Accent), K.Grow(K.Text(L.T("banner.managing", "name", m.Str("name")), 12.5, TK.Text, wrap: true)),
                K.Button(L.T("banner.back_local"), () => MainWindow.Instance?.BackToLocal()));
            banner.Child = K.Box(row, TK.AccentSoft, 0, TK.Border, new Thickness(16, 8, 12, 8), new Thickness(0, 0, 0, 1));
        }
        else banner.Child = null;
    }

    private void RenderList()
    {
        list.Children.Clear();
        if (AppState.Managing is { } m)
        {
            var head = K.Row(6, K.Icon("server", 13, TK.Text2), K.Semi(m.Str("name"), 12.5));
            list.Children.Add(K.Margin(head, 18, 2, 12, 10));
        }
        foreach (var (id, label, icon) in Categories())
        {
            var selected = id == Selected;
            var row = K.Row(10, K.Icon(icon, 15, selected ? TK.Accent : TK.Text2), K.Grow(K.Text(label, 12.5, TK.Text, selected ? FontWeights.SemiBold : FontWeights.Normal)));
            var b = new Btn { Child = row, Padding = new Thickness(10, 7, 10, 7), Margin = new Thickness(8, 0, 8, 1), CornerRadius = new CornerRadius(5), NormalKey = null };
            b.Active = selected;
            b.UpdateLook();
            var cid = id;
            b.Click += () => Select(cid);
            AutomationProperties2.SetName(b, label);
            list.Children.Add(b);
        }
    }
}
