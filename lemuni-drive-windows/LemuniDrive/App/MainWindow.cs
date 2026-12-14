using System.Diagnostics;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Input;
using System.Windows.Media;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 主窗口（docs/design.md §2、§4，docs/desktop.md §6.1）：
/// 左侧边栏（宽 248）——「存储」分组每个存储一张小卡片（品牌色方块、名称、容量条或「N 个存储桶」、需要重新登录的徽标），
/// 末尾「添加存储」虚线按钮；「活动」分组：传输（进行中数量）、回收站、定时任务；底部身份与齿轮（设置）。没有「全部文件」。
/// 主区：标签栏 + 一个或两个浏览窗格（分屏）+ 右下角传输浮层；点「活动」里的页面时主区换成那一页（标签栏保留，点标签回到浏览）。
/// 顶部横条（后台服务停止、需要重启、管理服务器模式）。窗口最小 900 × 560，记住大小、位置、侧栏宽度与全部标签。
/// </summary>
internal sealed class MainWindow : Window
{
    public static MainWindow? Instance;
    public readonly Grid Root = new();
    private readonly StackPanel side = new();
    private readonly Border sideFooter = new();
    private readonly Border banner = new();
    private readonly TabStrip strip = new();
    private readonly Border contentHost = new();
    private readonly TransferDock dock = new();
    private readonly Dictionary<string, Page> pages = new(StringComparer.Ordinal);
    private readonly ColumnDefinition sideCol;
    private readonly List<BrowserTab> tabs = new();
    private int active;
    /// <summary>主区当前显示的页面（传输、回收站、定时任务）；null 为浏览标签</summary>
    private string? pageId;
    private readonly PageFrame frame = new();
    public string? PageId => pageId;
    public Page? Current => pageId != null && pages.TryGetValue(pageId, out var p) ? p : null;
    private bool quitting;

    public MainWindow()
    {
        Instance = this;
        Title = "LemuniDrive";
        MinWidth = 900;
        MinHeight = 560;
        Width = 1240;
        Height = 780;
        UseLayoutRounding = true;
        SetResourceReference(BackgroundProperty, TK.Win);
        SetResourceReference(ForegroundProperty, TK.Text);
        SetResourceReference(FontFamilyProperty, TK.UiFont);
        FontSize = Theme.UiSize;
        TextOptions.SetTextFormattingMode(this, TextFormattingMode.Display);
        if (AppIcon.Image is { } icon) Icon = icon;
        LoadBounds();
        SourceInitialized += (_, _) => Theme.ApplyWindowFrame(this);
        Theme.Changed.Watch(this, () =>
        {
            Theme.ApplyWindowFrame(this);
            RenderSide();
            RenderTabs();
        });

        sideCol = new ColumnDefinition { Width = new GridLength(Math.Max(200, Math.Min(360, Prefs.SidebarWidth))), MinWidth = 200, MaxWidth = 360 };
        Root.ColumnDefinitions.Add(sideCol);
        Root.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        Root.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        Root.SetResourceReference(Panel.BackgroundProperty, TK.Win);

        // ---------- 侧栏 ----------
        var sideGrid = new Grid();
        sideGrid.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        sideGrid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        var sideScroll = K.Scroll(side);
        sideScroll.Padding = new Thickness(12, 14, 12, 10);
        sideGrid.Children.Add(sideScroll);
        Grid.SetRow(sideFooter, 1);
        sideFooter.BorderThickness = new Thickness(0, 1, 0, 0);
        sideFooter.SetResourceReference(Border.BorderBrushProperty, TK.Line);
        sideFooter.Padding = new Thickness(10, 8, 8, 10);
        sideFooter.Margin = new Thickness(12, 0, 12, 0);
        sideGrid.Children.Add(sideFooter);
        var sideHost = K.Bg(new Border { Child = sideGrid }, TK.Side);
        Root.Children.Add(sideHost);

        var splitter = new GridSplitter { Width = 4, HorizontalAlignment = HorizontalAlignment.Stretch, ResizeBehavior = GridResizeBehavior.PreviousAndNext, Cursor = Cursors.SizeWE };
        splitter.DragCompleted += (_, _) => Prefs.SidebarWidth = sideCol.ActualWidth;
        var line = K.VLine(TK.Line);
        line.HorizontalAlignment = HorizontalAlignment.Left;
        var splitHost = new Grid { Width = 4 };
        splitHost.Children.Add(line);
        splitHost.Children.Add(splitter);
        Grid.SetColumn(splitHost, 1);
        Root.Children.Add(splitHost);

        // ---------- 主区 ----------
        var right = new Grid();
        right.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        right.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        right.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        right.Children.Add(banner);
        var stripHost = new Border { Child = strip, Padding = new Thickness(10, 8, 10, 0), BorderThickness = new Thickness(0, 0, 0, 1) };
        stripHost.SetResourceReference(Border.BorderBrushProperty, TK.Line);
        Grid.SetRow(stripHost, 1);
        right.Children.Add(stripHost);
        Grid.SetRow(contentHost, 2);
        contentHost.SetResourceReference(Border.BackgroundProperty, TK.Surface);
        right.Children.Add(contentHost);
        dock.HorizontalAlignment = HorizontalAlignment.Right;
        dock.VerticalAlignment = VerticalAlignment.Bottom;
        dock.Margin = new Thickness(0, 0, 16, 40);
        Grid.SetRow(dock, 2);
        right.Children.Add(dock);
        var toasts = new StackPanel { VerticalAlignment = VerticalAlignment.Bottom, HorizontalAlignment = HorizontalAlignment.Center, Margin = new Thickness(0, 0, 0, 44), MaxWidth = 520 };
        Grid.SetRowSpan(toasts, 3);
        right.Children.Add(toasts);
        Toast.Host = toasts;
        Grid.SetColumn(right, 2);
        Root.Children.Add(right);
        Content = Root;
        Dialog.DefaultOwner = this;

        strip.NewTab = () => NewTab(Current == null ? CurrentPane?.Path : null);
        strip.Select = i => SelectTab(i);
        strip.Close = CloseTab;
        strip.Move = MoveTab;
        strip.MenuFor = TabMenu;

        AppState.Changed.Watch(this, () => Ui.Coalesce(this, RefreshChrome));
        LocalTransfers.Changed.Watch(this, () => Ui.Coalesce(this, RefreshChrome));
        PreviewKeyDown += OnKey;
        Closing += (_, e) => HandleClosing(e);
        RestoreSession();
        RefreshChrome();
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
        SaveSession();
        Prefs.Save();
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
        SaveSession();
        FileClipboard.Clear();
        Close();
    }

    // ---------- 标签页（docs/design.md §4） ----------

    public BrowserTab? ActiveTab => active >= 0 && active < tabs.Count ? tabs[active] : null;
    public FilesPane? CurrentPane => ActiveTab?.Current;
    public IReadOnlyList<BrowserTab> Tabs => tabs;

    private BrowserTab MakeTab(IEnumerable<string> paths, int focus = 0)
    {
        var t = new BrowserTab(this);
        foreach (var p in paths) t.AddPane(p);
        t.SetFocus(Math.Max(0, Math.Min(focus, t.Panes.Count - 1)));
        return t;
    }

    /// <summary>默认打开的位置：第一个存储上次打开的目录；没有存储时为根目录（显示「添加存储」）</summary>
    private static string DefaultPath()
    {
        var first = AppState.RootEntries.FirstOrDefault(e => e.Str("kind") == "storage") ?? AppState.RootEntries.FirstOrDefault();
        if (first == null) return "/";
        var name = first.Str("name");
        return Prefs.LastDir(name) is { Length: > 0 } last ? last : "/" + name;
    }

    /// <summary>新标签：打开 path（不给时为当前位置的副本）</summary>
    public void NewTab(string? path = null)
    {
        var p = path ?? CurrentPane?.Path ?? DefaultPath();
        var t = MakeTab(new[] { p });
        tabs.Insert(Math.Min(tabs.Count, active + 1), t);
        SelectTab(tabs.IndexOf(t));
        t.Current.Navigate(p, false);
        SaveSession();
    }

    public void SelectTab(int i)
    {
        if (i < 0 || i >= tabs.Count) return;
        active = i;
        pageId = null;
        foreach (var p in tabs[i].Panes) p.EnsureStarted();
        ShowContent();
        RenderTabs();
        RenderSide();
        Ui.Post(() => CurrentPane?.FocusView(), System.Windows.Threading.DispatcherPriority.Input);
        SaveSession();
    }

    private void CloseTab(int i)
    {
        if (i < 0 || i >= tabs.Count) return;
        if (tabs.Count == 1)
        {
            // 最后一个标签不关：回到默认位置
            tabs[0].Current.Navigate(DefaultPath());
            return;
        }
        tabs.RemoveAt(i);
        if (active >= tabs.Count) active = tabs.Count - 1;
        else if (i < active) active--;
        SelectTab(active);
    }

    private void MoveTab(int from, int to)
    {
        if (from == to || from < 0 || from >= tabs.Count) return;
        to = Math.Max(0, Math.Min(tabs.Count - 1, to));
        var t = tabs[from];
        var cur = ActiveTab;
        tabs.RemoveAt(from);
        tabs.Insert(to, t);
        active = cur != null ? tabs.IndexOf(cur) : 0;
        RenderTabs();
        SaveSession();
    }

    private IEnumerable<MenuSpec?> TabMenu(int i) => new MenuSpec?[]
    {
        new(L.T("win.tabs.new"), () => NewTab(tabs[i].Current.Path), "add", "Ctrl+T"),
        new(L.T("win.tabs.duplicate"), () => NewTab(tabs[i].Current.Path), "copy"),
        MenuSpec.Sep,
        new(L.T("win.tabs.close"), () => CloseTab(i), "close", "Ctrl+W", Enabled: tabs.Count > 1),
        new(L.T("win.tabs.close_others"), () =>
        {
            var keep = tabs[i];
            tabs.Clear();
            tabs.Add(keep);
            SelectTab(0);
        }, null, Enabled: tabs.Count > 1),
    };

    internal void TabChanged(BrowserTab t)
    {
        RenderTabs();
        if (ReferenceEquals(t, ActiveTab)) RenderSide();
        SaveSession();
    }

    private void RenderTabs()
    {
        strip.Render(tabs.Select(t => (t.Title, t.Icon)).ToList(), pageId == null ? active : -1);
    }

    private void ShowContent()
    {
        UIElement? c = pageId != null ? frame : ActiveTab?.Host;
        if (pageId != null && Current is { } p) frame.Show(p);
        if (!ReferenceEquals(contentHost.Child, c))
        {
            contentHost.Child = null;
            Region.Detach(c);
            contentHost.Child = c;
        }
        dock.Refresh();
    }

    // ---------- 会话（关闭重开后恢复全部标签） ----------

    private void SaveSession()
    {
        if (tabs.Count == 0) return;
        var arr = new JArr();
        foreach (var t in tabs) arr.Add(Json.O("panes", Json.A(t.Panes.Select(p => p.Path)), "focus", t.FocusIndex));
        Prefs.Session = Json.O("tabs", arr, "active", active);
    }

    private void RestoreSession()
    {
        var s = Prefs.Session;
        var saved = s?.ArrOrEmpty("tabs").Objs().ToList() ?? new List<JObj>();
        foreach (var o in saved)
        {
            var paths = o.Strs("panes").Where(p => p.StartsWith("/", StringComparison.Ordinal)).Take(2).ToList();
            if (paths.Count == 0) continue;
            tabs.Add(MakeTab(paths, o.Int("focus")));
        }
        if (tabs.Count == 0) tabs.Add(MakeTab(new[] { DefaultPath() }));
        active = Math.Max(0, Math.Min(tabs.Count - 1, s?.Int("active") ?? 0));
        // 只读当前标签的目录；别的标签第一次切过去时再读
        SelectTab(active);
    }

    // ---------- 导航 ----------

    /// <summary>
    /// 打开某一页：files 为当前标签的当前窗格进入 path；transfers / trash / jobs 为主区换成那一页；
    /// 管理类页面（托盘菜单、文件页等处仍用旧编号调用）都在设置窗口里。
    /// </summary>
    public void Navigate(string id, string? path = null)
    {
        if (SettingsWindow.IsSettingsId(id))
        {
            SettingsWindow.Open(id);
            return;
        }
        if (id == "files")
        {
            if (pageId != null) SelectTab(active);
            CurrentPane?.Navigate(path ?? DefaultPath());
            return;
        }
        var page = PageFor(id);
        pageId = id;
        ShowContent();
        page.Reload();
        RenderTabs();
        RenderSide();
    }

    /// <summary>点侧栏的存储：当前标签切到它上次打开的目录（已经在这个存储里时回到它的根目录）；Ctrl 点击在新标签打开</summary>
    private void OpenStorage(string name)
    {
        var last = Prefs.LastDir(name);
        var target = last.Length > 0 && Browse.StorageOf(last) == name ? last : "/" + name;
        if ((Keyboard.Modifiers & ModifierKeys.Control) != 0)
        {
            NewTab(target);
            return;
        }
        if (pageId != null) SelectTab(active);
        var pane = CurrentPane;
        if (pane == null) return;
        if (Browse.StorageOf(pane.Path) == name && pane.Path == target) target = "/" + name;
        pane.Navigate(target);
    }

    public Page PageFor(string id)
    {
        if (pages.TryGetValue(id, out var p)) return p;
        p = id switch
        {
            "trash" => new TrashPage(),
            "jobs" => new JobsPage(),
            "shares" => new MySharesPage(),
            _ => new TransfersPage(),
        };
        pages[id] = p;
        return p;
    }

    public void ReloadCurrent()
    {
        if (Current != null) Current.Reload();
        foreach (var t in tabs)
            foreach (var p in t.Panes)
                p.Reload(quiet: true);
        SettingsWindow.Instance?.Current?.Reload();
    }

    /// <summary>某个目录的内容变了（粘贴、拖放完成）：显示它的窗格静默刷新</summary>
    public void RefreshPanesAt(string dir)
    {
        foreach (var t in tabs)
            foreach (var p in t.Panes)
                if (p.Path == dir) p.Reload(quiet: true);
    }

    /// <summary>切换「管理服务器」模式后：清掉页面缓存，标签回到默认位置</summary>
    public void ResetPages()
    {
        pages.Clear();
        pageId = null;
        tabs.Clear();
        tabs.Add(MakeTab(new[] { DefaultPath() }));
        active = 0;
        tabs[0].Current.Navigate(tabs[0].Current.Path, false);
        SelectTab(0);
        SettingsWindow.Reset();
    }

    public void RefreshToolbar() => frame.RefreshToolbar();

    private void RefreshChrome()
    {
        RenderSide();
        RenderBanner();
        dock.Refresh();
    }

    /// <summary>开始了传输：展开右下角的传输浮层</summary>
    public void ShowDock() => dock.Expand();

    // ---------- 键盘 ----------

    private void OnKey(object sender, KeyEventArgs e)
    {
        var key = e.Key == Key.System ? e.SystemKey : e.Key;
        var mods = Keyboard.Modifiers;
        var ctrl = (mods & ModifierKeys.Control) != 0;
        var shift = (mods & ModifierKeys.Shift) != 0;
        var inText = Keyboard.FocusedElement is TextBox or PasswordBox;
        if (ctrl && key == Key.OemComma) { SettingsWindow.Open(); e.Handled = true; return; }
        if (ctrl && key == Key.T) { NewTab(); e.Handled = true; return; }
        if (ctrl && key == Key.W) { if (pageId != null) SelectTab(active); else CloseTab(active); e.Handled = true; return; }
        if (ctrl && key == Key.Tab) { SelectTab((active + (shift ? tabs.Count - 1 : 1)) % tabs.Count); e.Handled = true; return; }
        if (ctrl && shift && key == Key.OemOpenBrackets) { SelectTab((active + tabs.Count - 1) % tabs.Count); e.Handled = true; return; }
        if (ctrl && shift && key == Key.OemCloseBrackets) { SelectTab((active + 1) % tabs.Count); e.Handled = true; return; }
        if (ctrl && shift && key == Key.O) { ShareOpenDialog.Open(); e.Handled = true; return; }
        if (ctrl && key is Key.OemPipe or Key.OemBackslash) { if (pageId == null && ActiveTab is { } t) t.ToggleSplit(t.Current); e.Handled = true; return; }
        if (pageId != null)
        {
            if (key == Key.F5 || (ctrl && key == Key.R)) { Current?.Reload(); e.Handled = true; }
            else if (ctrl && key == Key.F) { frame.FocusSearch(); e.Handled = true; }
            return;
        }
        if (CurrentPane is { } pane && pane.HandleKey(key, mods, inText)) e.Handled = true;
    }

    // ---------- 侧栏（docs/design.md §2） ----------

    /// <summary>展开了的远程服务器（侧栏里显示它的存储）与取到的子项</summary>
    private readonly HashSet<string> expanded = new(StringComparer.Ordinal);
    private readonly Dictionary<string, List<JObj>> remoteChildren = new(StringComparer.Ordinal);

    private void RenderSide()
    {
        side.Children.Clear();
        if (AppState.Managing is { } m)
        {
            var back = K.Link(L.T("banner.back_local"), () => BackToLocal());
            side.Children.Add(K.Margin(K.Col(4, K.Row(6, K.Icon("server", 14, TK.Text2), K.Semi(m.Str("name"), 13)), back), 6, 0, 6, 12));
        }
        Group(L.T("win.side.storages"));
        var curStorage = pageId == null && CurrentPane != null ? Browse.StorageOf(CurrentPane.Path) : "";
        foreach (var e in AppState.RootEntries)
        {
            var name = e.Str("name");
            if (e.Str("kind") == "remote")
            {
                var path = e.Str("path");
                var open = expanded.Contains(path);
                side.Children.Add(StorageCard(e, name == curStorage, () => OpenStorage(name), () => ToggleRemote(path), open));
                if (open && remoteChildren.TryGetValue(path, out var kids))
                    foreach (var c in kids)
                    {
                        var cp = c.Str("path");
                        side.Children.Add(NavRow(c.Str("name"), "cloud", CurrentPane?.Path.StartsWith(cp, StringComparison.Ordinal) == true && pageId == null, () =>
                        {
                            if (pageId != null) SelectTab(active);
                            CurrentPane?.Navigate(cp);
                        }, indent: 22, attention: c.Str("status") is "auth_expired" or "needs_login" or "error"));
                    }
                continue;
            }
            side.Children.Add(StorageCard(e, name == curStorage, () => OpenStorage(name)));
        }
        side.Children.Add(AddStorageButton());
        Group(L.T("win.side.activity"));
        var n = AppState.ActiveCount;
        side.Children.Add(NavRow(L.T("nav.transfers"), "transfers", pageId == "transfers", () => Navigate("transfers"), n > 0 ? n.ToString() : ""));
        side.Children.Add(NavRow(L.T("nav.trash"), "trash", pageId == "trash", () => Navigate("trash")));
        if (AppState.Has("jobs")) side.Children.Add(NavRow(L.T("nav.jobs"), "jobs", pageId == "jobs", () => Navigate("jobs")));
        // 我的分享（docs/spec.md §8.5 第 4 条）：只有存在驱动声明了 share 的存储时才显示
        if (LinkCaps.AnyShareStorage(AppState.RootEntries, AppState.Drivers) || pageId == "shares")
            side.Children.Add(NavRow(L.T("myshares.title"), "share", pageId == "shares", () => Navigate("shares")));

        var who = AppState.IsManaging
            ? AppState.Info.ObjOrEmpty("user").Str("display_name", AppState.Info.ObjOrEmpty("user").Str("username"))
            : L.T("side.local_owner");
        var dot = K.Dot(AppState.Connected ? Theme.Success : Theme.Text3, 7);
        var gear = K.IconButton("settings", L.T("nav.settings") + " (Ctrl+,)", () => SettingsWindow.Open(), 15, 28);
        sideFooter.Child = K.Row(8, K.Icon("user", 15, TK.Text2), K.Grow(K.Text(who, 12.5, TK.Text2)), dot, gear);
    }

    private void Group(string text)
    {
        var t = K.Text(text, 11, TK.Text3, FontWeights.SemiBold);
        t.Margin = new Thickness(6, side.Children.Count == 0 ? 0 : 16, 6, 8);
        side.Children.Add(t);
    }

    /// <summary>侧栏的存储卡片：品牌色方块 + 名称 + 容量条 / 存储桶数 / 状态徽标；选中时白底描边带阴影</summary>
    private Btn StorageCard(JObj e, bool selected, Action open, Action? toggle = null, bool expandedNow = false)
    {
        var name = e.Str("name");
        var status = e.Str("status");
        var remote = e.Str("kind") == "remote";
        var driver = e.Str("driver");
        FrameworkElement logo = remote ? RemoteLogo() : CardArt.BrandSquare(driver, name, 32, 13);
        var title = K.Text(name, 13, TK.Text, FontWeights.SemiBold);
        FrameworkElement? sub;
        if (status is "auth_expired" or "needs_login") sub = K.Left(K.Badge(L.T("files.needs_login"), TK.Warning, TK.WarningSoft, 11));
        else if (status == "error") sub = K.Left(K.Badge(L.T("files.status_error"), TK.Danger, TK.DangerSoft, 11));
        else if (status == "disabled") sub = K.Text(L.T("files.status_disabled"), 11.5, TK.Text3);
        else if (remote) sub = K.Text(remoteChildren.TryGetValue(e.Str("path"), out var kids) ? L.T("win.side.storages_n", "n", kids.Count) : L.T("files.kind_remote"), 11.5, TK.Text3);
        else if (AppState.Caps.TryGetValue(name, out var cap))
        {
            if (cap.Has("buckets")) sub = K.Text(L.T("win.side.buckets", "n", cap.Long("buckets")), 11.5, TK.Text3);
            else if (cap.Long("total") > 0) sub = CapacityBar(cap.Long("used"), cap.Long("total"));
            else sub = K.Text(DriverName(driver), 11.5, TK.Text3);
        }
        else sub = K.Text(Browse.IsAccountDriver(driver) ? L.T("win.files.bucket") : DriverName(driver), 11.5, TK.Text3);
        var text = K.Col(Theme.Compact ? 2 : 4, title, sub);
        FrameworkElement? chev = null;
        if (toggle != null)
        {
            var c = K.IconButton(expandedNow ? "chevron-down" : "chevron-right", name, toggle, 10, 22);
            chev = c;
        }
        var row = K.Row(10, logo, K.Grow(text), chev);
        var b = new Btn
        {
            Child = row, Padding = Theme.Compact ? new Thickness(8, 6, 8, 6) : new Thickness(10), Margin = new Thickness(0, 0, 0, Theme.Compact ? 4 : 6),
            CornerRadius = new CornerRadius(12), NormalKey = null, HoverKey = TK.Surface2, ActiveKey = TK.Surface, BorderThickness = new Thickness(1),
            BorderBrush = Brushes.Transparent,
        };
        if (selected)
        {
            b.BorderKey = TK.Line;
            b.Effect = new System.Windows.Media.Effects.DropShadowEffect { BlurRadius = 18, ShadowDepth = 3, Direction = 270, Opacity = Theme.Dark ? 0.35 : 0.07, Color = Colors.Black };
        }
        b.Active = selected;
        b.UpdateLook();
        b.Click += open;
        if (!remote)
        {
            b.ContextMenu = new ContextMenu();
            b.ContextMenuOpening += (_, _) =>
            {
                b.ContextMenu.Items.Clear();
                K.Fill(b.ContextMenu.Items, StorageMenu(name));
            };
        }
        b.AllowDrop = true;
        b.DragOver += (_, ev) =>
        {
            ev.Effects = FileDrag.Current != null || ev.Data.GetDataPresent(DataFormats.FileDrop) ? DragDropEffects.Copy : DragDropEffects.None;
            ev.Handled = true;
        };
        b.Drop += (_, ev) =>
        {
            // 拖到侧栏的存储上：打开它，再由窗格处理（避免误放到存储根目录）
            ev.Handled = true;
            OpenStorage(name);
        };
        K.Tip(b, name);
        AutomationProperties2.SetName(b, name);
        return b;
    }

    private static FrameworkElement RemoteLogo()
    {
        var b = new Border { Width = 32, Height = 32, CornerRadius = new CornerRadius(9), VerticalAlignment = VerticalAlignment.Center };
        b.SetResourceReference(Border.BackgroundProperty, TK.AccentSoft);
        var i = K.Icon("server", 16, TK.AccentInk);
        i.HorizontalAlignment = HorizontalAlignment.Center;
        b.Child = i;
        return b;
    }

    private static FrameworkElement CapacityBar(long used, long total)
    {
        var frac = Math.Max(0, Math.Min(1, (double)used / total));
        var track = new Grid { Height = 4, VerticalAlignment = VerticalAlignment.Center, MinWidth = 36 };
        var bg = new Border { CornerRadius = new CornerRadius(2) };
        bg.SetResourceReference(Border.BackgroundProperty, TK.Line);
        var fill = new Border { CornerRadius = new CornerRadius(2), HorizontalAlignment = HorizontalAlignment.Left };
        fill.SetResourceReference(Border.BackgroundProperty, frac > 0.9 ? TK.Warning : TK.Accent);
        track.Children.Add(bg);
        track.Children.Add(fill);
        track.SizeChanged += (_, _) => fill.Width = Math.Max(frac > 0 ? 3 : 0, track.ActualWidth * frac);
        var label = K.Text(Fmt.Bytes(used) + " / " + Fmt.Bytes(total), 11, TK.Text3);
        System.Windows.Documents.Typography.SetNumeralAlignment(label, FontNumeralAlignment.Tabular);
        var row = K.Row(8, K.Grow(track), label);
        K.Tip(row, L.T("files.quota", "used", Fmt.Bytes(used), "total", Fmt.Bytes(total)));
        return row;
    }

    private static string DriverName(string id) => AppState.Drivers.FirstOrDefault(d => d.Str("id") == id) is { } d ? L.Bi(d, "name", "name_en") : id;

    private Btn AddStorageButton()
    {
        // 虚线圆角边框：用描边虚线的矩形垫在内容下面（画刷拉伸会把虚线拉变形）
        var dash = new System.Windows.Shapes.Rectangle { RadiusX = 12, RadiusY = 12, StrokeThickness = 1, StrokeDashArray = new DoubleCollection { 4, 3 }, SnapsToDevicePixels = true, IsHitTestVisible = false };
        dash.Stroke = Theme.BrushOf(Colors2.Mix(Theme.Line, Theme.Text3, 0.35));
        var row = K.Row(10, K.Icon("add", 14, TK.Text2), K.Text(L.T("win.side.add_storage"), 12.5, TK.Text2));
        row.Margin = new Thickness(12, 9, 12, 9);
        var g = new Grid();
        g.Children.Add(dash);
        g.Children.Add(row);
        var b = new Btn { Child = g, CornerRadius = new CornerRadius(12), NormalKey = null, HoverKey = TK.Surface2, Margin = new Thickness(0, 2, 0, 0) };
        b.Click += () => StoragesPage.AddStorage(StoragesPage.Changed);
        AutomationProperties2.SetName(b, L.T("win.side.add_storage"));
        return b;
    }

    private Btn NavRow(string text, string icon, bool selected, Action go, string badge = "", double indent = 0, bool attention = false)
    {
        var label = K.Text(text, 13, selected ? TK.AccentInk : TK.Text2, selected ? FontWeights.SemiBold : FontWeights.Normal);
        var row = K.Row(10, K.Icon(icon, 15, selected ? TK.AccentInk : TK.Text2), K.Grow(label),
            badge.Length > 0 ? Pill(badge) : null, attention ? K.Icon("warning", 12, TK.Warning) : null);
        var b = new Btn { Child = row, Padding = new Thickness(10 + indent, Theme.Compact ? 5 : 7, 10, Theme.Compact ? 5 : 7), Margin = new Thickness(0, 0, 0, 2), CornerRadius = new CornerRadius(8), NormalKey = null, HoverKey = TK.Surface2 };
        b.Active = selected;
        b.UpdateLook();
        b.Click += go;
        AutomationProperties2.SetName(b, text);
        return b;
    }

    private static Border Pill(string text)
    {
        var t = K.Text(text, 11, TK.AccentText, FontWeights.SemiBold);
        var b = new Border { CornerRadius = new CornerRadius(999), Padding = new Thickness(7, 0, 7, 1), Child = t, VerticalAlignment = VerticalAlignment.Center };
        b.SetResourceReference(Border.BackgroundProperty, TK.Accent);
        return b;
    }

    /// <summary>侧栏存储的右键菜单：在新标签中打开 / 重新登录 / 编辑 / 在设置中管理</summary>
    private IEnumerable<MenuSpec?> StorageMenu(string name) => new MenuSpec?[]
    {
        new(L.T("win.side.open_new_tab"), () => NewTab(Prefs.LastDir(name) is { Length: > 0 } l ? l : "/" + name), "add"),
        MenuSpec.Sep,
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
                try
                {
                    remoteChildren[path] = await AppState.Api.Items("/fs/list", Api.Q("path", path, "limit", "200"));
                    LinkCaps.Note(path, remoteChildren[path]);
                }
                catch (Exception e) { Log.Error($"展开远程服务器 {path} 失败：{e.Message}"); remoteChildren[path] = new List<JObj>(); }
                RenderSide();
            });
        }
        RenderSide();
    }

    // ---------- 横条 ----------

    private void RenderBanner()
    {
        Border? Bar(string icon, string colorKey, string bgKey, string text, Btn? action)
        {
            var row = K.Row(10, K.Icon(icon, 15, colorKey), K.Grow(K.Text(text, 12.5, TK.Text, wrap: true)), action);
            return K.Box(row, bgKey, 0, TK.Line, new Thickness(16, 8, 12, 8), new Thickness(0, 0, 0, 1));
        }
        if (!AppState.Connected) banner.Child = Bar("warning", TK.Danger, TK.DangerSoft, L.T("banner.stopped"), K.Button(L.T("banner.start"), () => Ui.Run(AppHost.StartDaemonFromBanner)));
        else if (AppState.NeedsRestart) banner.Child = Bar("info", TK.Accent, TK.AccentSoft, L.T("banner.restart"), K.Button(L.T("banner.update_view"), () => SettingsWindow.Open("about")));
        else if (AppState.Managing is { } m) banner.Child = Bar("server", TK.Accent, TK.AccentSoft, L.T("banner.managing", "name", m.Str("name")), K.Button(L.T("banner.back_local"), BackToLocal));
        else if (AppState.UpdateVersion is { } v) banner.Child = Bar("download", TK.Accent, TK.AccentSoft, L.T("banner.update", "v", v), K.Button(L.T("banner.update_view"), () =>
        {
            AppState.DismissUpdate();
            SettingsWindow.Open("about");
        }));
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

/// <summary>
/// 一个浏览标签：一个或两个窗格（左右分屏，中间可拖动），有焦点的窗格顶部一条强调色线；标题 = 有焦点窗格的「存储名 · 当前目录名」。
/// </summary>
internal sealed class BrowserTab
{
    private readonly MainWindow owner;
    public readonly List<FilesPane> Panes = new();
    public int FocusIndex { get; private set; }
    public readonly Grid Host = new();

    public BrowserTab(MainWindow owner)
    {
        this.owner = owner;
    }

    public FilesPane Current => Panes[Math.Max(0, Math.Min(FocusIndex, Panes.Count - 1))];
    public string Title => Current.Title;
    public string Icon => Browse.Depth(Current.Path) == 0 ? "cloud" : "folder";

    public FilesPane AddPane(string path)
    {
        var p = new FilesPane(path);
        p.PathChanged += () => owner.TabChanged(this);
        p.Focused += () =>
        {
            var i = Panes.IndexOf(p);
            if (i >= 0 && i != FocusIndex)
            {
                SetFocus(i);
                owner.TabChanged(this);
            }
        };
        p.ToggleSplit = ToggleSplit;
        p.OpenInNewTab = dir => owner.NewTab(dir);
        Panes.Add(p);
        Layout();
        return p;
    }

    public void SetFocus(int i)
    {
        FocusIndex = i;
        for (var k = 0; k < Panes.Count; k++) Panes[k].SetFocusLine(Panes.Count > 1 && k == i);
    }

    /// <summary>Ctrl+\ / 分屏按钮：没分屏时在右边开一个同位置的窗格；已分屏时关掉发起的那个窗格（第一个窗格发起时关右边）</summary>
    public void ToggleSplit(FilesPane from)
    {
        if (Panes.Count == 1)
        {
            var p = AddPane(from.Path);
            p.Navigate(from.Path, false);
            SetFocus(1);
        }
        else
        {
            var i = Panes.IndexOf(from);
            Panes.RemoveAt(i <= 0 ? 1 : i);
            SetFocus(0);
            Layout();
        }
        owner.TabChanged(this);
    }

    private void Layout()
    {
        Host.Children.Clear();
        Host.ColumnDefinitions.Clear();
        for (var i = 0; i < Panes.Count; i++)
        {
            if (i > 0)
            {
                Host.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
                var split = new GridSplitter { Width = 5, ResizeBehavior = GridResizeBehavior.PreviousAndNext, HorizontalAlignment = HorizontalAlignment.Stretch, Cursor = Cursors.SizeWE };
                var line = K.VLine(TK.Line);
                line.HorizontalAlignment = HorizontalAlignment.Center;
                var g = new Grid { Width = 5 };
                g.Children.Add(line);
                g.Children.Add(split);
                Grid.SetColumn(g, Host.ColumnDefinitions.Count - 1);
                Host.Children.Add(g);
            }
            Host.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star), MinWidth = 320 });
            Region.Detach(Panes[i]);
            Grid.SetColumn(Panes[i], Host.ColumnDefinitions.Count - 1);
            Host.Children.Add(Panes[i]);
            Panes[i].UpdateSplitButton(Panes.Count > 1, i > 0);
        }
    }
}

/// <summary>
/// 标签栏：标签按可用宽度平分（90–220），当前标签白底描边、与下方内容相连；中键或「×」关闭，拖动排序，右键菜单；末尾「+」新标签。
/// </summary>
internal sealed class TabStrip : Panel
{
    public Action? NewTab;
    public Action<int>? Select, Close;
    public Action<int, int>? Move;
    public Func<int, IEnumerable<MenuSpec?>>? MenuFor;
    private readonly List<Border> items = new();
    private readonly Btn plus;
    private int dragFrom = -1;
    private Point dragAt;
    private bool dragging;

    public TabStrip()
    {
        Height = 36;
        plus = K.IconButton("add", L.T("win.tabs.new") + " (Ctrl+T)", () => NewTab?.Invoke(), 14, 28);
        plus.Margin = new Thickness(2, 0, 0, 4);
        Children.Add(plus);
        Background = Brushes.Transparent;
    }

    public void Render(List<(string Title, string Icon)> tabs, int active)
    {
        foreach (var b in items) Children.Remove(b);
        items.Clear();
        for (var i = 0; i < tabs.Count; i++)
        {
            var idx = i;
            var on = i == active;
            var title = K.Text(tabs[i].Title, 12.5, on ? TK.Text : TK.Text2, on ? FontWeights.SemiBold : FontWeights.Normal);
            var close = K.IconButton("close", L.T("win.tabs.close") + " (Ctrl+W)", () => Close?.Invoke(idx), 9, 18);
            close.Visibility = tabs.Count > 1 ? Visibility.Visible : Visibility.Collapsed;
            var row = K.Row(8, K.Icon(tabs[i].Icon, 13, on ? TK.Accent : TK.Text3), K.Grow(title), close);
            var tab = new Border
            {
                Child = row, Padding = new Thickness(12, 0, 6, 0), CornerRadius = new CornerRadius(10, 10, 0, 0), BorderThickness = new Thickness(1, 1, 1, 0),
                Margin = new Thickness(0, 0, 4, -1), Cursor = Cursors.Hand, Height = 37, SnapsToDevicePixels = true,
            };
            if (on)
            {
                tab.SetResourceReference(Border.BackgroundProperty, TK.Surface);
                tab.SetResourceReference(Border.BorderBrushProperty, TK.Line);
            }
            else
            {
                tab.Background = Brushes.Transparent;
                tab.BorderBrush = Brushes.Transparent;
                tab.MouseEnter += (_, _) => tab.SetResourceReference(Border.BackgroundProperty, TK.Hover);
                tab.MouseLeave += (_, _) => tab.Background = Brushes.Transparent;
            }
            tab.MouseLeftButtonDown += (_, e) =>
            {
                dragFrom = idx;
                dragAt = e.GetPosition(this);
                dragging = false;
                tab.CaptureMouse();
                e.Handled = true;
            };
            tab.MouseMove += (_, e) =>
            {
                if (dragFrom != idx || e.LeftButton != MouseButtonState.Pressed) return;
                if (Math.Abs(e.GetPosition(this).X - dragAt.X) > 8) dragging = true;
            };
            tab.MouseLeftButtonUp += (_, e) =>
            {
                tab.ReleaseMouseCapture();
                var from = dragFrom;
                dragFrom = -1;
                if (from != idx) return;
                if (dragging)
                {
                    var w = items.Count > 0 ? items[0].ActualWidth + 4 : 120;
                    var to = (int)Math.Floor(e.GetPosition(this).X / w);
                    Move?.Invoke(from, to);
                }
                else Select?.Invoke(idx);
                dragging = false;
            };
            tab.MouseDown += (_, e) =>
            {
                if (e.ChangedButton == MouseButton.Middle && tabs.Count > 1)
                {
                    Close?.Invoke(idx);
                    e.Handled = true;
                }
            };
            tab.ContextMenu = new ContextMenu();
            tab.ContextMenuOpening += (_, _) =>
            {
                tab.ContextMenu.Items.Clear();
                if (MenuFor != null) K.Fill(tab.ContextMenu.Items, MenuFor(idx));
            };
            K.Tip(tab, tabs[i].Title);
            AutomationProperties2.SetName(tab, tabs[i].Title);
            items.Add(tab);
            Children.Add(tab);
        }
        InvalidateMeasure();
    }

    private double TabWidth(double avail) => items.Count == 0 ? 0 : Math.Max(90, Math.Min(220, (avail - 40) / items.Count - 4));

    protected override Size MeasureOverride(Size available)
    {
        var w = double.IsInfinity(available.Width) ? 1000 : available.Width;
        var tw = TabWidth(w);
        foreach (var b in items) b.Measure(new Size(tw, 37));
        plus.Measure(new Size(40, 36));
        return new Size(Math.Min(w, items.Count * (tw + 4) + 40), 36);
    }

    protected override Size ArrangeOverride(Size final)
    {
        var tw = TabWidth(final.Width);
        double x = 0;
        foreach (var b in items)
        {
            b.Arrange(new Rect(x, 0, tw, 37));
            x += tw + 4;
        }
        plus.Arrange(new Rect(Math.Min(x, final.Width - 30), 2, 30, 30));
        return final;
    }
}

/// <summary>主区里显示的页面（传输、回收站、定时任务）：页头（标题、工具按钮、搜索）+ 内容</summary>
internal sealed class PageFrame : Grid
{
    private readonly TextBlock title = K.Title("", 15);
    private readonly Flex tools = new() { Horizontal = true, Spacing = 2 };
    private readonly Field search = new("", "");
    private readonly Border host = new();
    private Page? page;

    public PageFrame()
    {
        RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        search.Width = 220;
        search.Changed += q => Ui.Coalesce(search, () => page?.Search(search.Text.Trim()), System.Windows.Threading.DispatcherPriority.Background);
        search.Escaped += () => search.Text = "";
        var bar = K.Row(8, K.Grow(title), tools, search);
        bar.Height = 48;
        bar.Margin = new Thickness(18, 0, 12, 0);
        var barHost = K.Box(bar, null, 0, TK.Line, null, new Thickness(0, 0, 0, 1));
        Children.Add(barHost);
        Grid.SetRow(host, 1);
        Children.Add(host);
    }

    public void Show(Page p)
    {
        page = p;
        if (!ReferenceEquals(host.Child, p))
        {
            host.Child = null;
            Region.Detach(p);
            host.Child = p;
        }
        RefreshToolbar();
    }

    public void FocusSearch()
    {
        if (search.IsVisible) search.FocusInput();
    }

    public void RefreshToolbar()
    {
        var p = page;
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
}

/// <summary>
/// 右下角的传输浮层（docs/design.md §2、§7）：有进行中的传输时出现，列出最多 3 项（名称 → 目标、百分比或速度、进度条），
/// 标题点击打开传输页；可收起成一个小胶囊。
/// </summary>
internal sealed class TransferDock : Border
{
    private bool collapsed;

    public TransferDock()
    {
        Width = 340;
        CornerRadius = new CornerRadius(14);
        BorderThickness = new Thickness(1);
        Padding = new Thickness(14, 12, 14, 12);
        SetResourceReference(BackgroundProperty, TK.Surface);
        SetResourceReference(BorderBrushProperty, TK.Line);
        Effect = new System.Windows.Media.Effects.DropShadowEffect { BlurRadius = 24, ShadowDepth = 6, Direction = 270, Opacity = 0.12, Color = Colors.Black };
        Visibility = Visibility.Collapsed;
        Theme.Changed.Watch(this, () => ((System.Windows.Media.Effects.DropShadowEffect)Effect).Opacity = Theme.Dark ? 0.4 : 0.12);
    }

    public void Expand()
    {
        collapsed = false;
        Refresh();
    }

    public void Refresh()
    {
        var jobs = AppState.Running.Values.Select(t => (Title: TransfersPage.TaskTitle(t), Done: t.Long("bytes_done"), Total: t.Long("bytes_total"), Speed: t.Num("speed")))
            .Concat(LocalTransfers.Jobs.Where(j => j.State == "running").Select(j => (Title: j.Name, j.Done, j.Total, j.Speed))).ToList();
        // 传输页本身已经列出全部传输：不再叠一个浮层
        if (jobs.Count == 0 || MainWindow.Instance?.PageId == "transfers")
        {
            Visibility = Visibility.Collapsed;
            return;
        }
        Visibility = Visibility.Visible;
        var head = new Btn { NormalKey = null, HoverKey = null, PressedKey = null, Child = K.Row(8, K.Icon("transfers", 14, TK.Accent), K.Text(L.T("win.dock.title"), 13, TK.Text, FontWeights.SemiBold), K.Grow(K.Text(L.T("win.dock.active", "n", jobs.Count), 12, TK.Text3))) };
        head.Click += () => MainWindow.Instance?.Navigate("transfers");
        var toggle = K.IconButton(collapsed ? "chevron-up" : "chevron-down", collapsed ? L.T("win.dock.expand") : L.T("win.dock.collapse"), () =>
        {
            collapsed = !collapsed;
            Refresh();
        }, 11, 22);
        var col = K.Col(10, K.Row(4, K.Grow(head), toggle));
        Width = collapsed ? 240 : 340;
        if (!collapsed)
        {
            foreach (var j in jobs.Take(3))
            {
                var pct = j.Total > 0 ? Math.Max(0, Math.Min(1, (double)j.Done / j.Total)) : 0;
                var right = j.Speed > 0 ? Fmt.Speed(j.Speed) : j.Total > 0 ? $"{(int)(pct * 100)}%" : "";
                var label = K.Text(right, 12, TK.Text2);
                System.Windows.Documents.Typography.SetNumeralAlignment(label, FontNumeralAlignment.Tabular);
                var bar = new ProgressBar { Minimum = 0, Maximum = 1, Value = pct, Height = 4, IsIndeterminate = j.Total <= 0 };
                col.Children.Add(K.Col(5, K.Row(8, K.Grow(K.Text(j.Title, 12.5, TK.Text)), label), bar));
            }
            if (jobs.Count > 3) col.Children.Add(K.Text(L.T("win.dock.more", "n", jobs.Count - 3), 11.5, TK.Text3));
        }
        Child = col;
    }
}

/// <summary>快捷键命令</summary>
internal sealed class Cmd : System.Windows.Input.ICommand
{
    private readonly Action a;
    public Cmd(Action a) { this.a = a; }
#pragma warning disable CS0067
    public event EventHandler? CanExecuteChanged;
#pragma warning restore CS0067
    public bool CanExecute(object? parameter) => true;
    public void Execute(object? parameter) => a();
}
