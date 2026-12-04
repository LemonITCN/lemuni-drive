using System.Diagnostics;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Input;
using System.Windows.Media;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 主窗口（docs/desktop.md §6.1，2026-12-04 新布局）：左侧边栏只有「位置」（全部文件、每个存储、每个远程服务器、添加存储）与
/// 「文件」（传输、回收站、定时任务），底部是当前身份与齿轮（打开设置窗口）；存储管理、挂载、远程服务器、账号等都在设置窗口里。
/// 右侧工具栏 + 内容，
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
        InputBindings.Add(new KeyBinding(new Cmd(() => SettingsWindow.Open()), Key.OemComma, ModifierKeys.Control));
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
        // 管理类页面都在设置窗口里（托盘菜单、文件页等处仍用旧编号调用）
        if (SettingsWindow.IsSettingsId(id))
        {
            SettingsWindow.Open(id);
            return;
        }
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
            _ => new FilesPage(),
        };
        pages[id] = p;
        return p;
    }

    public void ReloadCurrent()
    {
        Current?.Reload();
        SettingsWindow.Instance?.Current?.Reload();
    }

    /// <summary>切换「管理服务器」模式后：清掉各页缓存，回到文件页</summary>
    public void ResetPages()
    {
        pages.Clear();
        Current = null;
        Navigate("files", "/");
        SettingsWindow.Reset();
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

    /// <summary>展开了的远程服务器（侧栏里显示它的存储）与取到的子项</summary>
    private readonly HashSet<string> expanded = new(StringComparer.Ordinal);
    private readonly Dictionary<string, List<JObj>> remoteChildren = new(StringComparer.Ordinal);

    private static string? TintOf(string status) => status switch { "auth_expired" or "needs_login" => TK.Warning, "error" => TK.Danger, "disabled" => TK.Text3, _ => null };
    private static bool NeedsAttention(string status) => status is "auth_expired" or "needs_login" or "error";

    private void RenderSide()
    {
        side.Children.Clear();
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
            var path = e.Str("path");
            var name = e.Str("name");
            var key = "files:" + path;
            if (remote)
            {
                var open = expanded.Contains(path);
                Item(key, name, "server", () => Navigate("files", path), tint: TintOf(status), attention: NeedsAttention(status),
                    chevron: open ? "chevron-down" : "chevron-right", toggle: () => ToggleRemote(path));
                if (open && remoteChildren.TryGetValue(path, out var kids))
                    foreach (var c in kids)
                    {
                        var cp = c.Str("path");
                        Item("files:" + cp, c.Str("name"), "cloud", () => Navigate("files", cp), tint: TintOf(c.Str("status")), attention: NeedsAttention(c.Str("status")), indent: 22);
                    }
                continue;
            }
            Item(key, name, "cloud", () => Navigate("files", path), tint: TintOf(status), attention: NeedsAttention(status), menu: () => StorageMenu(name));
        }
        Item("add-storage", L.T("win.side.add_storage"), "add", () => StoragesPage.AddStorage(StoragesPage.Changed), muted: true);
        Group(L.T("side.files"));
        var n = AppState.ActiveCount;
        Item("transfers", L.T("nav.transfers"), "transfers", () => Navigate("transfers"), badge: n > 0 ? n.ToString() : "");
        Item("trash", L.T("nav.trash"), "trash", () => Navigate("trash"));
        if (AppState.Has("jobs")) Item("jobs", L.T("nav.jobs"), "jobs", () => Navigate("jobs"));

        var who = AppState.IsManaging
            ? AppState.Info.ObjOrEmpty("user").Str("display_name", AppState.Info.ObjOrEmpty("user").Str("username"))
            : L.T("side.local_owner");
        var dot = K.Dot(AppState.Connected ? Theme.Success : Theme.Text3, 7);
        var gear = K.IconButton("settings", L.T("nav.settings") + " (Ctrl+,)", () => SettingsWindow.Open(), 15, 28);
        sideFooter.Child = K.Row(8, K.Icon("user", 14, TK.Text2), K.Grow(K.Text(who, 12, TK.Text2)), dot, gear);
    }

    /// <summary>侧栏存储的右键菜单：重新登录 / 编辑 / 在设置中管理</summary>
    private static IEnumerable<MenuSpec?> StorageMenu(string name) => new MenuSpec?[]
    {
        new(L.T("storages.relogin"), () => StoragesPage.OpenByName(name, true), "key"),
        new(L.T("common.edit"), () => StoragesPage.OpenByName(name, false), "edit"),
        MenuSpec.Sep,
        new(L.T("win.side.manage_in_settings"), () => SettingsWindow.Open("storages"), "settings"),
    };

    private void ToggleRemote(string path)
    {
        if (!expanded.Remove(path))
        {
            expanded.Add(path);
            Ui.Run(async () =>
            {
                try { remoteChildren[path] = await AppState.Api.Items("/fs/list", Api.Q("path", path, "limit", "200")); }
                catch (Exception e) { Log.Error($"展开远程服务器 {path} 失败：{e.Message}"); remoteChildren[path] = new List<JObj>(); }
                RenderSide();
            });
        }
        RenderSide();
    }

    private void Group(string text)
    {
        var t = K.Text(text, 11, TK.Text3, FontWeights.SemiBold);
        t.Margin = new Thickness(18, side.Children.Count == 0 ? 2 : 14, 8, 4);
        side.Children.Add(t);
    }

    private void Item(string key, string text, string icon, Action go, string badge = "", string? tint = null, bool attention = false,
        Func<IEnumerable<MenuSpec?>>? menu = null, string? chevron = null, Action? toggle = null, double indent = 0, bool muted = false)
    {
        var selected = key == currentKey;
        var label = K.Text(text, 12.5, muted ? TK.Text2 : TK.Text, selected ? FontWeights.SemiBold : FontWeights.Normal);
        FrameworkElement? chev = null;
        if (chevron != null && toggle != null)
        {
            var c = K.IconButton(chevron, text, toggle, 10, 18);
            c.Margin = new Thickness(-6, 0, -4, 0);
            chev = c;
        }
        var row = K.Row(10, chev, K.Icon(icon, 15, tint ?? (selected ? TK.Accent : muted ? TK.Text3 : TK.Text2)), K.Grow(label),
            badge.Length > 0 ? K.Badge(badge, TK.AccentText, TK.Accent) : null,
            attention ? K.Icon("warning", 12, tint ?? TK.Warning) : null);
        var b = new Btn { Child = row, Padding = new Thickness(10 + indent, 6, 10, 6), Margin = new Thickness(8, 0, 8, 1), CornerRadius = new CornerRadius(5), NormalKey = null };
        b.Active = selected;
        b.UpdateLook();
        b.Click += go;
        if (menu != null)
        {
            b.ContextMenu = new ContextMenu();
            b.ContextMenuOpening += (_, _) =>
            {
                b.ContextMenu.Items.Clear();
                K.Fill(b.ContextMenu.Items, menu());
            };
        }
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
