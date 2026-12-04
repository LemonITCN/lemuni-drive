using System.Diagnostics;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Input;
using System.Windows.Media;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 主窗口（docs/desktop.md §6.1）：左侧边栏（位置、文件、存储、管理四组，底部是当前身份），右侧工具栏 + 内容，
/// 顶部横条（后台服务停止、需要重启、管理服务器模式）。窗口最小 900 × 560，记住大小与位置。
/// </summary>
internal sealed class MainWindow : Window
{
    public static MainWindow? Instance;
    public readonly Grid Root = new();
    private readonly StackPanel side = new();
    private readonly Border sideFooter = new();
    private readonly Border banner = new();
    private readonly TextBlock title = K.Title("", 15);
    private readonly Flex tools = new() { Horizontal = true, Spacing = 2 };
    private readonly Field search = new("", "");
    private readonly Border pageHost = new();
    private readonly Dictionary<string, Page> pages = new(StringComparer.Ordinal);
    private readonly ColumnDefinition sideCol;
    public Page? Current { get; private set; }
    private string currentKey = "files:/";
    private bool quitting;

    public MainWindow()
    {
        Instance = this;
        Title = "LemuniDrive";
        MinWidth = 900;
        MinHeight = 560;
        Width = 1180;
        Height = 760;
        UseLayoutRounding = true;
        SetResourceReference(BackgroundProperty, TK.Bg);
        SetResourceReference(ForegroundProperty, TK.Text);
        SetResourceReference(FontFamilyProperty, TK.UiFont);
        FontSize = Theme.UiSize;
        TextOptions.SetTextFormattingMode(this, TextFormattingMode.Display);
        if (AppIcon.Image is { } icon) Icon = icon;
        LoadBounds();
        SourceInitialized += (_, _) => Theme.ApplyWindowFrame(this);
        Theme.Changed.Watch(this, () => Theme.ApplyWindowFrame(this));

        sideCol = new ColumnDefinition { Width = new GridLength(Math.Max(180, Math.Min(360, Prefs.SidebarWidth))), MinWidth = 180, MaxWidth = 360 };
        Root.ColumnDefinitions.Add(sideCol);
        Root.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        Root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });

        // ---------- 侧栏 ----------
        var sideGrid = new Grid();
        sideGrid.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        sideGrid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        var sideScroll = K.Scroll(side);
        sideScroll.Padding = new Thickness(0, 8, 0, 8);
        sideGrid.Children.Add(sideScroll);
        Grid.SetRow(sideFooter, 1);
        sideFooter.BorderThickness = new Thickness(0, 1, 0, 0);
        sideFooter.SetResourceReference(Border.BorderBrushProperty, TK.Border);
        sideFooter.Padding = new Thickness(14, 8, 10, 10);
        sideGrid.Children.Add(sideFooter);
        var sideHost = K.Bg(new Border { Child = sideGrid }, TK.Chrome);
        Root.Children.Add(sideHost);

        var splitter = new GridSplitter { Width = 4, HorizontalAlignment = HorizontalAlignment.Stretch, ResizeBehavior = GridResizeBehavior.PreviousAndNext, Cursor = Cursors.SizeWE };
        splitter.DragCompleted += (_, _) => Prefs.SidebarWidth = sideCol.ActualWidth;
        var line = K.VLine();
        line.HorizontalAlignment = HorizontalAlignment.Left;
        var splitHost = new Grid { Width = 4 };
        splitHost.Children.Add(line);
        splitHost.Children.Add(splitter);
        Grid.SetColumn(splitHost, 1);
        Root.Children.Add(splitHost);

        // ---------- 右侧 ----------
        var right = new Grid();
        right.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        right.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        right.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        right.Children.Add(banner);
        search.Width = 220;
        search.Changed += q => Ui.Coalesce(search, () => Current?.Search(search.Text.Trim()), System.Windows.Threading.DispatcherPriority.Background);
        search.Escaped += () => search.Text = "";
        var bar = K.Row(8, K.Grow(title), tools, search);
        bar.Height = 48;
        bar.Margin = new Thickness(16, 0, 12, 0);
        var barHost = K.Box(bar, TK.Bg, 0, TK.Border, null, new Thickness(0, 0, 0, 1));
        Grid.SetRow(barHost, 1);
        right.Children.Add(barHost);
        Grid.SetRow(pageHost, 2);
        right.Children.Add(pageHost);
        var toasts = new StackPanel { VerticalAlignment = VerticalAlignment.Bottom, HorizontalAlignment = HorizontalAlignment.Right, Margin = new Thickness(0, 0, 16, 16), MaxWidth = 440 };
        Grid.SetRowSpan(toasts, 3);
        right.Children.Add(toasts);
        Toast.Host = toasts;
        Grid.SetColumn(right, 2);
        Root.Children.Add(right);
        Content = Root;
        Dialog.DefaultOwner = this;

        AppState.Changed.Watch(this, () => Ui.Coalesce(this, RefreshChrome));
        LocalTransfers.Changed.Watch(this, () => Ui.Coalesce(this, RefreshChrome));
        InputBindings.Add(new KeyBinding(new Cmd(() => Current?.Reload()), Key.F5, ModifierKeys.None));
        InputBindings.Add(new KeyBinding(new Cmd(() => Current?.Reload()), Key.R, ModifierKeys.Control));
        InputBindings.Add(new KeyBinding(new Cmd(() => { if (search.IsVisible) search.FocusInput(); }), Key.F, ModifierKeys.Control));
        InputBindings.Add(new KeyBinding(new Cmd(() => Navigate("settings")), Key.OemComma, ModifierKeys.Control));
        Closing += (_, e) => HandleClosing(e);
        RefreshChrome();
        Navigate("files", "/");
    }

    // ---------- 窗口位置 ----------

    private void LoadBounds()
    {
        var b = Prefs.WindowBounds;
        if (b == null) return;
        var w = b.Num("w", Width);
        var h = b.Num("h", Height);
        var x = b.Num("x", double.NaN);
        var y = b.Num("y", double.NaN);
        if (w >= MinWidth && h >= MinHeight)
        {
            Width = w;
            Height = h;
        }
        // 只有还在某个屏幕范围内时才恢复位置（拔掉外接屏后不跑到屏幕外）
        if (!double.IsNaN(x) && !double.IsNaN(y) && x > SystemParameters.VirtualScreenLeft - 50 && y > SystemParameters.VirtualScreenTop - 20
            && x < SystemParameters.VirtualScreenLeft + SystemParameters.VirtualScreenWidth - 100 && y < SystemParameters.VirtualScreenTop + SystemParameters.VirtualScreenHeight - 100)
        {
            WindowStartupLocation = WindowStartupLocation.Manual;
            Left = x;
            Top = y;
        }
        else WindowStartupLocation = WindowStartupLocation.CenterScreen;
        if (b.Bool("max")) WindowState = WindowState.Maximized;
    }

    private void SaveBounds()
    {
        var r = WindowState == WindowState.Normal ? new Rect(Left, Top, Width, Height) : RestoreBounds;
        Prefs.WindowBounds = Json.O("x", r.X, "y", r.Y, "w", r.Width, "h", r.Height, "max", WindowState == WindowState.Maximized);
    }

    // ---------- 关窗与退出（docs/desktop.md §8） ----------

    private void HandleClosing(System.ComponentModel.CancelEventArgs e)
    {
        SaveBounds();
        if (quitting) return;
        if (Prefs.CloseAction == "tray" && AppHost.Tray != null)
        {
            e.Cancel = true;
            Hide();
            AppHost.Tray.ShowHint();
            return;
        }
        e.Cancel = true;
        Ui.Post(() => AppHost.Quit(stopDaemon: false));
    }

    public void ShowFromTray()
    {
        Show();
        if (WindowState == WindowState.Minimized) WindowState = WindowState.Normal;
        Activate();
        Topmost = true;
        Topmost = false;
        Focus();
    }

    public void CloseForQuit()
    {
        quitting = true;
        SaveBounds();
        Close();
    }

    // ---------- 导航 ----------

    public void Navigate(string id, string? path = null)
    {
        if (id == "files" && path == null) path = "/";
        var page = PageFor(id);
        currentKey = id == "files" ? "files:" + TopOf(path!) : id;
        if (!ReferenceEquals(Current, page))
        {
            Current = page;
            pageHost.Child = null;
            Region.Detach(page);
            pageHost.Child = page;
        }
        if (page is FilesPage fp && path != null) fp.Navigate(path);
        else page.Reload();
        RefreshToolbar();
        RenderSide();
    }

    private static string TopOf(string path)
    {
        var segs = UPath.Segments(path);
        return segs.Count == 0 ? "/" : "/" + segs[0];
    }

    /// <summary>文件页进入了别的目录：侧栏选中跟着走</summary>
    public void FilesPathChanged(string path)
    {
        var k = "files:" + TopOf(path);
        if (k == currentKey) return;
        currentKey = k;
        RenderSide();
    }

    public Page PageFor(string id)
    {
        if (pages.TryGetValue(id, out var p)) return p;
        p = id switch
        {
            "files" => new FilesPage(),
            "transfers" => new TransfersPage(),
            "trash" => new TrashPage(),
            "jobs" => new JobsPage(),
            "storages" => new StoragesPage(),
            "mounts" => new MountsPage(),
            "remotes" => new RemotesPage(),
            "users" => new UsersPage(),
            "tokens" => new TokensPage(),
            "audit" => new AuditPage(),
            "settings" => new SettingsPage(),
            "about" => new AboutPage(),
            _ => new FilesPage(),
        };
        pages[id] = p;
        return p;
    }

    public void ReloadCurrent() => Current?.Reload();

    /// <summary>切换「管理服务器」模式后：清掉各页缓存，回到文件页</summary>
    public void ResetPages()
    {
        pages.Clear();
        Current = null;
        Navigate("files", "/");
    }

    public void RefreshToolbar()
    {
        var p = Current;
        title.Text = p?.Title ?? "";
        tools.Children.Clear();
        if (p != null)
            foreach (var t in p.Toolbar())
                if (t != null)
                {
                    Region.Detach(t);
                    tools.Children.Add(t);
                }
        search.Visibility = p?.Searchable == true ? Visibility.Visible : Visibility.Collapsed;
        search.Placeholder = p?.SearchPlaceholder ?? "";
        if (p?.Searchable != true) search.Text = "";
    }

    private void RefreshChrome()
    {
        RenderSide();
        RenderBanner();
    }

    // ---------- 侧栏 ----------

    private void RenderSide()
    {
        side.Children.Clear();
        var admin = AppState.IsAdmin;
        if (AppState.Managing is { } m)
        {
            var back = K.Link(L.T("banner.back_local"), () => BackToLocal());
            side.Children.Add(K.Margin(K.Col(4, K.Row(6, K.Icon("server", 14, TK.Text2), K.Semi(m.Str("name"), 13)), back), 16, 4, 12, 10));
        }
        Group(L.T("side.locations"));
        Item("files:/", L.T("side.all_files"), "files", () => Navigate("files", "/"));
        foreach (var e in AppState.RootEntries)
        {
            var remote = e.Str("kind") == "remote";
            var status = e.Str("status");
            var key = "files:" + e.Str("path");
            var tint = status switch { "auth_expired" or "needs_login" => TK.Warning, "error" => TK.Danger, "disabled" => TK.Text3, _ => (string?)null };
            var path = e.Str("path");
            Item(key, e.Str("name"), remote ? "server" : "cloud", () => Navigate("files", path), tint: tint, attention: status is "auth_expired" or "needs_login" or "error");
        }
        Group(L.T("side.files"));
        var n = AppState.ActiveCount;
        Item("transfers", L.T("nav.transfers"), "transfers", () => Navigate("transfers"), badge: n > 0 ? n.ToString() : "");
        Item("trash", L.T("nav.trash"), "trash", () => Navigate("trash"));
        if (AppState.Has("jobs")) Item("jobs", L.T("nav.jobs"), "jobs", () => Navigate("jobs"));
        Group(L.T("side.storage"));
        Item("storages", L.T("nav.storages"), "storages", () => Navigate("storages"));
        if (admin && AppState.Has("mounts")) Item("mounts", L.T("nav.mounts"), "mounts", () => Navigate("mounts"));
        if (AppState.IsLocalOwner || (!AppState.IsManaging && admin)) Item("remotes", L.T("nav.remotes"), "remotes", () => Navigate("remotes"));
        Group(L.T("side.admin"));
        if (admin) Item("users", L.T("nav.users"), "users", () => Navigate("users"));
        Item("tokens", L.T("nav.tokens"), "tokens", () => Navigate("tokens"));
        if (admin)
        {
            Item("audit", L.T("nav.audit"), "audit", () => Navigate("audit"));
            Item("settings", L.T("nav.settings"), "settings", () => Navigate("settings"));
        }
        Item("about", L.T("nav.about"), "about", () => Navigate("about"));

        var who = AppState.IsManaging
            ? AppState.Info.ObjOrEmpty("user").Str("display_name", AppState.Info.ObjOrEmpty("user").Str("username"))
            : L.T("side.local_owner");
        var dot = K.Dot(AppState.Connected ? Theme.Success : Theme.Text3, 7);
        sideFooter.Child = K.Row(8, K.Icon("user", 14, TK.Text2), K.Grow(K.Text(who, 12, TK.Text2)), dot);
    }

    private void Group(string text)
    {
        var t = K.Text(text, 11, TK.Text3, FontWeights.SemiBold);
        t.Margin = new Thickness(18, side.Children.Count == 0 ? 2 : 14, 8, 4);
        side.Children.Add(t);
    }

    private void Item(string key, string text, string icon, Action go, string badge = "", string? tint = null, bool attention = false)
    {
        var selected = key == currentKey;
        var label = K.Text(text, 12.5, selected ? TK.Text : TK.Text, selected ? FontWeights.SemiBold : FontWeights.Normal);
        var row = K.Row(10, K.Icon(icon, 15, tint ?? (selected ? TK.Accent : TK.Text2)), K.Grow(label),
            badge.Length > 0 ? K.Badge(badge, TK.AccentText, TK.Accent) : null,
            attention ? K.Icon("warning", 12, tint ?? TK.Warning) : null);
        var b = new Btn { Child = row, Padding = new Thickness(10, 6, 10, 6), Margin = new Thickness(8, 0, 8, 1), CornerRadius = new CornerRadius(5), NormalKey = null };
        b.Active = selected;
        b.UpdateLook();
        b.Click += go;
        AutomationProperties2.SetName(b, text);
        side.Children.Add(b);
    }

    // ---------- 横条 ----------

    private void RenderBanner()
    {
        Border? Bar(string icon, string colorKey, string bgKey, string text, Btn? action)
        {
            var row = K.Row(10, K.Icon(icon, 15, colorKey), K.Grow(K.Text(text, 12.5, TK.Text, wrap: true)), action);
            return K.Box(row, bgKey, 0, TK.Border, new Thickness(16, 8, 12, 8), new Thickness(0, 0, 0, 1));
        }
        if (!AppState.Connected) banner.Child = Bar("warning", TK.Danger, TK.DangerSoft, L.T("banner.stopped"), K.Button(L.T("banner.start"), () => Ui.Run(AppHost.StartDaemonFromBanner)));
        else if (AppState.NeedsRestart) banner.Child = Bar("info", TK.Accent, TK.AccentSoft, L.T("banner.restart"), K.Button(L.T("banner.restart_now"), () => Ui.Run(AppHost.RestartDaemon)));
        else if (AppState.Managing is { } m) banner.Child = Bar("server", TK.Accent, TK.AccentSoft, L.T("banner.managing", "name", m.Str("name")), K.Button(L.T("banner.back_local"), BackToLocal));
        else banner.Child = null;
    }

    public void ManageRemote(JObj remote)
    {
        AppState.Manage(remote);
        Ui.Run(async () =>
        {
            await AppState.RefreshSummary();
            ResetPages();
        });
    }

    public void BackToLocal()
    {
        AppState.Manage(null);
        Ui.Run(async () =>
        {
            await AppState.RefreshSummary();
            ResetPages();
        });
    }

    /// <summary>在资源管理器中打开本机路径（文件则选中它）</summary>
    public static void Reveal(string path)
    {
        try
        {
            if (System.IO.File.Exists(path)) Process.Start("explorer.exe", "/select," + DaemonControl.QuoteArg(path));
            else if (System.IO.Directory.Exists(path)) Process.Start("explorer.exe", DaemonControl.QuoteArg(path));
        }
        catch (Exception e) { Toast.Error(e); }
    }

    public static void OpenUrl(string url)
    {
        try { Process.Start(new ProcessStartInfo(url) { UseShellExecute = true }); }
        catch (Exception e) { Toast.Error(e); }
    }
}

/// <summary>快捷键命令</summary>
internal sealed class Cmd : ICommand
{
    private readonly Action a;
    public Cmd(Action a) { this.a = a; }
#pragma warning disable CS0067
    public event EventHandler? CanExecuteChanged;
#pragma warning restore CS0067
    public bool CanExecute(object? parameter) => true;
    public void Execute(object? parameter) => a();
}
