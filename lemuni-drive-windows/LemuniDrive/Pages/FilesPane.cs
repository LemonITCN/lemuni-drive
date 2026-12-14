using System.Diagnostics;
using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 一个浏览窗格（docs/design.md §2–§8）：顶栏（后退 / 前进、面包屑、当前目录搜索、卡片 / 列表切换、卡片大小、更多、分屏），
/// 内容（卡片视图或列表视图；加载骨架、缓存先显后刷、失败与空状态），底部状态行（条目数、容量）。
/// 每个窗格有自己的位置、前进后退历史、选择与滚动位置；每个目录记住自己的视图、排序与卡片大小。
/// 操作对照 Web views/files/*：打开、预览、下载、上传（文件与文件夹）、新建文件夹、重命名、复制 / 移动（跨存储自动转任务）、
/// 删除进回收站、搜索、属性、分享；剪贴板与拖放见 docs/design.md §7。
/// </summary>
internal sealed class FilesPane : Border
{
    private static readonly Dictionary<string, (List<JObj> Items, bool Truncated)> DirCache = new(StringComparer.Ordinal);

    private string path = "/";
    private string query = "";
    private readonly List<string> back = new(), forward = new();
    private List<JObj> raw = new();
    private List<JObj> shown = new();
    private bool truncated, hasData, refreshing;
    private Exception? error;
    private bool slow, canceled;
    private JObj quota = new();
    private ViewState view;
    private int generation;
    private CancellationTokenSource? cts;
    private DispatcherTimerRef? slowTimer;

    private readonly CardGrid cards = new();
    private readonly DetailsList list = new();
    private readonly Grid content = new() { AllowDrop = true, Background = Brushes.Transparent };
    private readonly Border body = new();
    private readonly Border notice = new() { Visibility = Visibility.Collapsed };
    private readonly Flex crumbs = new() { Horizontal = true, Spacing = 2 };
    private readonly Spinner spin = K.Spin(13);
    private readonly Border progress = new() { Height = 2, Visibility = Visibility.Hidden };
    private readonly Border focusLine = new() { Height = 2, VerticalAlignment = VerticalAlignment.Top, Visibility = Visibility.Collapsed };
    private readonly Field search;
    private readonly Btn backBtn, fwdBtn, cardsBtn, listBtn, splitBtn;
    private readonly SizeSlider slider;
    private readonly TextBlock footerLeft = K.Text("", 11.5, TK.Text3);
    private readonly TextBlock footerRight = K.Text("", 11.5, TK.Text3);

    public event Action? PathChanged;
    public event Action? Focused;
    public Action<FilesPane>? ToggleSplit;
    public Action<string>? OpenInNewTab;

    public string Path => path;
    public ViewState View => view;
    public string Title => Browse.TabTitle(path, L.T("win.files.root"));
    private Api Api => AppState.Api;

    public FilesPane(string start)
    {
        view = Prefs.ViewFor(start);
        SetResourceReference(BackgroundProperty, TK.Surface);
        ClipToBounds = true;

        backBtn = K.IconButton("back", L.T("files.back") + " (Alt+←)", GoBack, 15, 28);
        fwdBtn = K.IconButton("forward", L.T("files.forward") + " (Alt+→)", GoForward, 15, 28);
        search = new Field("", L.T("files.search_placeholder"));
        search.Box.BorderThickness = new Thickness(0);
        search.Box.Background = Brushes.Transparent;
        search.Changed += _ => Ui.Coalesce(search, () => Search(search.Text.Trim()), System.Windows.Threading.DispatcherPriority.Background);
        search.Escaped += () =>
        {
            search.Text = "";
            FocusView();
        };
        var pill = K.Box(K.Row(6, K.Icon("search", 13, TK.Text3), K.Grow(search)), TK.Surface2, 999, null, new Thickness(12, 0, 6, 0));
        pill.Height = 30;
        pill.MinWidth = 120;
        pill.MaxWidth = 220;
        cardsBtn = K.IconButton("grid", L.T("win.files.view_cards") + " (Ctrl+1)", () => SetViewMode("cards"), 14, 28);
        listBtn = K.IconButton("list", L.T("win.files.view_list") + " (Ctrl+2)", () => SetViewMode("list"), 14, 28);
        var seg = K.Box(K.Row(2, cardsBtn, listBtn), TK.Surface2, 9, null, new Thickness(2));
        slider = new SizeSlider(view.Size);
        slider.Changed += v => SetCardSize(v);
        K.Tip(slider, L.T("win.files.card_size") + " (Ctrl + " + L.T("win.files.wheel") + ")");
        Btn? more = null;
        more = K.IconButton("more", L.T("win.files.more"), () => K.ShowMenuBelow(more!, MoreMenu()), 15, 28);
        var shareBtn = K.IconButton("link", L.T("shareopen.title") + " (Ctrl+Shift+O)", () => ShareOpenDialog.Open(), 15, 28);
        splitBtn = K.IconButton("split", L.T("win.files.split") + " (Ctrl+\\)", () => ToggleSplit?.Invoke(this), 15, 28);
        var bar = new Grid { Margin = new Thickness(10, 8, 10, 6) };
        bar.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        bar.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star), MinWidth = 60 });
        bar.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        bar.Children.Add(K.Row(0, backBtn, fwdBtn));
        var crumbHost = K.Row(6, K.Grow(crumbs), spin);
        crumbHost.Margin = new Thickness(6, 0, 8, 0);
        crumbs.ClipToBounds = true;
        Grid.SetColumn(crumbHost, 1);
        bar.Children.Add(crumbHost);
        var right = K.Row(6, pill, seg, slider, shareBtn, more, splitBtn);
        Grid.SetColumn(right, 2);
        bar.Children.Add(right);
        bar.SizeChanged += (_, _) =>
        {
            // 窄窗格（分屏）里搜索框先缩短
            pill.Width = bar.ActualWidth < 640 ? 130 : double.NaN;
            // 很窄时（分屏）收起卡片大小滑块，给面包屑留位置（仍可 Ctrl + 滚轮调）
            narrow = bar.ActualWidth < 600;
            slider.Visibility = view.View == "cards" && !narrow ? Visibility.Visible : Visibility.Collapsed;
        };

        progress.SetResourceReference(Border.BackgroundProperty, TK.Accent);
        progress.Opacity = 0.75;
        progress.HorizontalAlignment = HorizontalAlignment.Left;
        progress.Width = 0;
        focusLine.SetResourceReference(Border.BackgroundProperty, TK.Accent);

        // ---------- 视图 ----------
        cards.MakeCard = MakeCard;
        cards.MenuFor = Menu;
        cards.Activated += Open;
        cards.DeleteRequested += Delete;
        cards.SelectionChanged += UpdateFooter;
        cards.DragOut += items => FileDrag.Start(Api, Movable(items), this);
        cards.SizeRequested += d => SetCardSize(view.Size + d);
        list.MenuFor = Menu;
        list.Activated += Open;
        list.DeleteRequested += Delete;
        list.SelectionChanged += UpdateFooter;
        list.DragOut += items => FileDrag.Start(Api, Movable(items), this);
        list.SortRequested += key =>
        {
            if (view.Sort == key) view.Desc = !view.Desc;
            else
            {
                view.Sort = key;
                view.Desc = key is "modified" or "size" or "created";
            }
            SaveView();
            Render();
        };
        list.OpacityFor = r => r.Str("status") == "disabled" ? 0.5 : 1;
        list.TipFor = r => r.Str("status") is "auth_expired" or "needs_login" ? L.T("files.needs_login") : r.Str("status") == "error" ? L.T("files.status_error") : null;
        list.PreviewMouseWheel += (_, e) =>
        {
            if ((Keyboard.Modifiers & ModifierKeys.Control) == 0) return;
            e.Handled = true;
        };

        content.ClipToBounds = true;
        content.Children.Add(body);
        content.Children.Add(notice);
        notice.VerticalAlignment = VerticalAlignment.Top;
        content.DragOver += OnDragOver;
        content.DragLeave += (_, _) => cards.SetDropTarget(null);
        content.Drop += OnDrop;

        var footer = K.Box(K.Row(8, K.Grow(footerLeft), footerRight), null, 0, TK.Line, new Thickness(16, 5, 16, 6), new Thickness(0, 1, 0, 0));
        System.Windows.Documents.Typography.SetNumeralAlignment(footerLeft, FontNumeralAlignment.Tabular);
        System.Windows.Documents.Typography.SetNumeralAlignment(footerRight, FontNumeralAlignment.Tabular);
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.Children.Add(bar);
        Grid.SetRow(progress, 1);
        g.Children.Add(progress);
        Grid.SetRow(content, 2);
        g.Children.Add(content);
        Grid.SetRow(footer, 3);
        g.Children.Add(footer);
        g.Children.Add(focusLine);
        Child = g;

        PreviewMouseDown += (_, _) => Focused?.Invoke();
        GotKeyboardFocus += (_, _) => Focused?.Invoke();
        // 经本机写入（别的窗口、挂载、AI）时守护进程发 fs.changed：当前目录或其直接子项变了就静默刷新
        // 只在显示时订阅（关掉的标签不留在静态事件里）
        Loaded += (_, _) => AppState.Event += OnEvent;
        Unloaded += (_, _) => AppState.Event -= OnEvent;
        Prefs.AppearanceChanged.Watch(this, () =>
        {
            if (!hasData) return;
            Render();
        });
        Theme.Changed.Watch(this, () => { if (hasData) Render(); });
        path = start;
        UpdateChrome();
    }

    private void OnEvent(string type, JObj data)
    {
        if (type != "fs.changed" || !IsVisible) return;
        var p = data.Str("path");
        if (p == path || UPath.Parent(p) == path)
        {
            DirCache.Remove(CacheKey(path));
            Ui.Coalesce(this, () => Reload(quiet: true));
        }
    }

    // ---------- 焦点与分屏 ----------

    public void SetFocusLine(bool on) => focusLine.Visibility = on ? Visibility.Visible : Visibility.Collapsed;

    public void UpdateSplitButton(bool split, bool second)
    {
        K.Tip(splitBtn, split && second ? L.T("win.files.unsplit") + " (Ctrl+\\)" : L.T("win.files.split") + " (Ctrl+\\)");
        splitBtn.Active = split;
        splitBtn.UpdateLook();
    }

    public void FocusView()
    {
        if (view.View == "cards") cards.Focus();
        else list.List.Focus();
    }

    public void FocusSearch() => search.FocusInput();

    // ---------- 导航 ----------

    private bool started, narrow;

    /// <summary>还没读过（恢复的标签第一次显示）时读当前目录</summary>
    public void EnsureStarted()
    {
        if (!started) Navigate(path, false);
    }

    public void Navigate(string p, bool record = true)
    {
        started = true;
        if (record && p != path)
        {
            back.Add(path);
            if (back.Count > 100) back.RemoveAt(0);
            forward.Clear();
        }
        var changed = p != path;
        if (Browse.StorageOf(p) != Browse.StorageOf(path)) quota = new JObj();
        path = p;
        if (changed)
        {
            cards.Scroll.ScrollToTop();
            list.ScrollToTop();
        }
        query = "";
        if (search.Text.Length > 0) search.Text = "";
        view = Prefs.ViewFor(p);
        if (Browse.StorageOf(p) is { Length: > 0 } st) Prefs.SetLastDir(st, p);
        Reload();
        if (changed) PathChanged?.Invoke();
        UpdateChrome();
    }

    public void GoBack()
    {
        if (back.Count == 0) return;
        forward.Add(path);
        var p = back[back.Count - 1];
        back.RemoveAt(back.Count - 1);
        Navigate(p, false);
    }

    public void GoForward()
    {
        if (forward.Count == 0) return;
        back.Add(path);
        var p = forward[forward.Count - 1];
        forward.RemoveAt(forward.Count - 1);
        Navigate(p, false);
    }

    public void GoUp()
    {
        if (Browse.Depth(path) > 1) Navigate(UPath.Parent(path));
    }

    public void Search(string q)
    {
        if (q == query) return;
        query = q;
        Reload();
    }

    // ---------- 读取（docs/design.md §6） ----------

    private string CacheKey(string p) => Api.Prefix + "|" + p;

    /// <summary>
    /// 读当前目录：读过的先立即显示上次的内容，同时顶栏转圈 + 细进度条，后台刷新后替换；没读过的显示骨架与「正在读取」，
    /// 超过 10 秒提示「仍在读取，网盘响应较慢」并可取消；失败时内容区内显示原因与重试（已有内容时只在顶部提示）。
    /// </summary>
    public void Reload(bool quiet = false)
    {
        cts?.Cancel();
        var c = new CancellationTokenSource();
        cts = c;
        var gen = ++generation;
        var p = path;
        var q = query;
        error = null;
        slow = false;
        canceled = false;
        slowTimer?.Stop();
        if (!quiet)
        {
            if (q.Length == 0 && DirCache.TryGetValue(CacheKey(p), out var cached))
            {
                raw = cached.Items;
                truncated = cached.Truncated;
                hasData = true;
            }
            else
            {
                raw = new List<JObj>();
                hasData = false;
            }
        }
        refreshing = true;
        Render();
        if (!hasData) slowTimer = DispatcherTimerRef.After(10000, () =>
        {
            if (gen != generation || !refreshing) return;
            slow = true;
            Render();
        });
        Ui.Run(async () =>
        {
            try
            {
                var (items, more) = await Fetch(p, q, c.Token);
                if (gen != generation) return;
                raw = items;
                truncated = more;
                hasData = true;
                if (q.Length == 0) DirCache[CacheKey(p)] = (items, more);
                while (DirCache.Count > 300) DirCache.Remove(DirCache.Keys.First());
                if (q.Length == 0) LinkCaps.Note(p, items);
            }
            catch (Exception e) when (gen == generation)
            {
                if (c.IsCancellationRequested) canceled = true;
                else
                {
                    error = e;
                    Log.Error($"读取 {p} 失败：{e.Message}");
                }
            }
            catch { return; }
            refreshing = false;
            slowTimer?.Stop();
            Render();
            if (Browse.Depth(p) >= 1) _ = LoadQuota(p, gen);
            if (Browse.Depth(p) >= 2) _ = LearnRemoteDriver(p);
        });
    }

    private async Task<(List<JObj>, bool)> Fetch(string p, string q, CancellationToken ct)
    {
        var api = Api;
        if (q.Length > 0)
        {
            var pat = q.IndexOfAny(new[] { '*', '?' }) >= 0 ? q : "*" + q + "*";
            var r = await api.Get("/fs/find", Api.Q("path", p, "name", pat, "limit", "1000"), 120000, ct);
            return (r.ArrOrEmpty("items").Objs().ToList(), false);
        }
        var list = new List<JObj>();
        string? cursor = null;
        do
        {
            var r = await api.Get("/fs/list", Api.Q("path", p, "cursor", cursor, "limit", "1000"), 120000, ct);
            list.AddRange(r.ArrOrEmpty("items").Objs());
            cursor = r.Str("next_cursor");
            if (list.Count >= 5000 && cursor.Length > 0) return (list, true);
        } while (!string.IsNullOrEmpty(cursor));
        return (list, false);
    }

    /// <summary>
    /// 远程服务器下的存储（/服务器/存储/…）：菜单要按它在服务器那边的驱动决定访问链接与分享入口（docs/spec.md §8.5）。
    /// 直接进到深层目录时还没列过 /服务器，这里补列一次记下各存储的驱动。
    /// </summary>
    private async Task LearnRemoteDriver(string p)
    {
        var server = Browse.StorageRoot(p);
        var root = AppState.RootEntries.FirstOrDefault(e => e.Str("name") == Browse.StorageOf(p));
        if (LinkCaps.DriverOf(p) != null || root?.Str("kind") != "remote") return;
        try { LinkCaps.Note(server, await Api.Items("/fs/list", Api.Q("path", server, "limit", "1000"))); }
        catch (Exception e) { Log.Info($"读取远程服务器 {server} 的存储列表失败：{e.Message}"); }
    }

    private async Task LoadQuota(string p, int gen)
    {
        try
        {
            var r = await Api.Get("/quota", Api.Q("path", Browse.StorageRoot(p)), 20000);
            if (gen != generation) return;
            quota = r;
        }
        catch { quota = new JObj(); }
        UpdateFooter();
    }

    private void CancelLoad()
    {
        cts?.Cancel();
    }

    // ---------- 渲染 ----------

    /// <summary>这一层的条目是什么：root（存储列表）、buckets（账号型存储的桶）、search（搜索结果）、files</summary>
    private string Context
    {
        get
        {
            if (query.Length > 0) return "search";
            var d = Browse.Depth(path);
            if (d == 0) return "root";
            if (d == 1 && Browse.IsAccountDriver(StorageEntry?.Str("driver") ?? "")) return "buckets";
            return "files";
        }
    }

    /// <summary>当前所在存储的根目录条目（含驱动、状态）</summary>
    private JObj? StorageEntry
    {
        get
        {
            var name = Browse.StorageOf(path);
            return AppState.RootEntries.FirstOrDefault(e => e.Str("name") == name);
        }
    }

    private void Render()
    {
        UpdateChrome();
        shown = Browse.Sort(Browse.Filter(raw, Prefs.ShowHidden), view.Sort, view.Desc);
        progress.Visibility = refreshing && hasData ? Visibility.Visible : Visibility.Hidden;
        AnimateProgress(refreshing && hasData);
        spin.Visibility = refreshing && hasData ? Visibility.Visible : Visibility.Collapsed;
        notice.Child = null;
        notice.Visibility = Visibility.Collapsed;
        if (!hasData)
        {
            if (error != null)
            {
                // 登录过期：直接给「重新登录」
                var st = StorageEntry;
                var relogin = Errors.Code(error) == "auth_expired" && st != null && st.Str("kind") == "storage"
                    ? K.Primary(L.T("storages.relogin"), () => StoragesPage.OpenByName(st.Str("name"), true), "key") : null;
                SetBody(StateView("error", L.T("common.load_failed"), Errors.Text(error), relogin, K.Button(L.T("common.retry"), () => Reload(), "refresh")));
            }
            else if (canceled) SetBody(StateView("info", L.T("win.files.canceled"), null, K.Button(L.T("common.retry"), () => Reload(), "refresh")));
            else SetBody(LoadingView());
            UpdateFooter();
            return;
        }
        if (error != null)
        {
            // 已显示缓存内容时刷新失败：不清掉内容，只在顶部提示
            var bar = K.Row(8, K.Icon("warning", 13, TK.Warning), K.Grow(K.Text(L.T("win.files.refresh_failed", "msg", Errors.Text(error)), 12, TK.Text)),
                K.Button(L.T("common.retry"), () => Reload(), "refresh", BtnKind.Ghost, height: 24));
            notice.Child = K.Box(bar, TK.WarningSoft, 8, null, new Thickness(12, 5, 6, 5));
            notice.Margin = new Thickness(12, 4, 12, 0);
            notice.Visibility = Visibility.Visible;
        }
        if (shown.Count == 0)
        {
            cards.SetItems(shown, false);
            list.SetItems(shown);
            SetBody(EmptyView());
        }
        else if (view.View == "list")
        {
            list.SetColumns(Columns());
            list.SetSort(view.Sort, view.Desc);
            list.SetItems(shown);
            SetBody(list);
        }
        else
        {
            cards.SetSize(view.Size);
            cards.SetItems(shown);
            SetBody(cards);
        }
        UpdateFooter();
    }

    private void SetBody(UIElement e)
    {
        if (ReferenceEquals(body.Child, e)) return;
        body.Child = null;
        Region.Detach(e);
        body.Child = e;
    }

    private System.Windows.Media.Animation.DoubleAnimation? progressAnim;

    private void AnimateProgress(bool on)
    {
        if (!on)
        {
            progress.BeginAnimation(WidthProperty, null);
            progress.Width = 0;
            progressAnim = null;
            return;
        }
        if (progressAnim != null) return;
        // 细进度条：不知道总量，做一个慢慢接近满格的条
        progressAnim = new System.Windows.Media.Animation.DoubleAnimation(0, Math.Max(200, ActualWidth * 0.85), TimeSpan.FromSeconds(6)) { EasingFunction = new System.Windows.Media.Animation.CubicEase { EasingMode = System.Windows.Media.Animation.EasingMode.EaseOut } };
        progress.BeginAnimation(WidthProperty, progressAnim);
    }

    private FrameworkElement LoadingView()
    {
        var g = new Grid();
        g.Children.Add(new Skeleton(view.View == "cards", view.Size) { Margin = new Thickness(0, 34, 0, 0) });
        var dir = Browse.Depth(path) == 0 ? L.T("win.files.root") : UPath.Base(path);
        var note = K.Row(8, K.Spin(13), K.Text(slow ? L.T("win.files.slow") : L.T("win.files.loading", "dir", dir), 12.5, TK.Text2),
            slow ? K.Button(L.T("common.cancel"), CancelLoad, null, BtnKind.Ghost, height: 24) : null);
        note.Margin = new Thickness(16, 8, 16, 0);
        note.VerticalAlignment = VerticalAlignment.Top;
        note.HorizontalAlignment = HorizontalAlignment.Left;
        g.Children.Add(note);
        return g;
    }

    /// <summary>插图式状态（空目录、失败、已取消）：浅色圆底里一个大图标 + 标题 + 说明 + 按钮</summary>
    private static FrameworkElement StateView(string icon, string title, string? detail, params Btn?[] actions)
    {
        var circle = new Border { Width = 88, Height = 88, CornerRadius = new CornerRadius(44), HorizontalAlignment = HorizontalAlignment.Center };
        circle.SetResourceReference(Border.BackgroundProperty, icon == "error" ? TK.DangerSoft : TK.AccentSoft);
        var i = K.Icon(icon, 34, icon == "error" ? TK.Danger : TK.AccentInk);
        i.HorizontalAlignment = HorizontalAlignment.Center;
        circle.Child = i;
        var t = K.Text(title, 15, TK.Text, FontWeights.SemiBold);
        t.HorizontalAlignment = HorizontalAlignment.Center;
        var col = K.Col(10, circle, t);
        if (detail != null)
        {
            var d = K.Text(detail, 12.5, TK.Text2, wrap: true);
            d.TextAlignment = TextAlignment.Center;
            d.HorizontalAlignment = HorizontalAlignment.Center;
            col.Children.Add(d);
        }
        var btns = actions.Where(a => a != null).ToArray();
        if (btns.Length > 0)
        {
            var row = K.Row(8, btns);
            row.HorizontalAlignment = HorizontalAlignment.Center;
            row.Margin = new Thickness(0, 6, 0, 0);
            col.Children.Add(row);
        }
        col.MaxWidth = 420;
        col.HorizontalAlignment = HorizontalAlignment.Center;
        col.VerticalAlignment = VerticalAlignment.Center;
        col.Margin = new Thickness(24, 0, 24, 40);
        return col;
    }

    private FrameworkElement EmptyView()
    {
        if (query.Length > 0) return StateView("search", L.T("files.no_results"), null);
        if (Browse.Depth(path) == 0)
            return StateView("cloud", L.T("files.no_storages"), L.T("files.no_storages_detail"), K.Primary(L.T("storages.add"), () => StoragesPage.AddStorage(StoragesPage.Changed), "add"));
        return StateView("folder-open", L.T("files.empty_folder"), L.T("win.files.empty_hint"),
            K.Button(L.T("files.upload"), () => ChooseUpload(false), "upload"), K.Button(L.T("files.new_folder"), NewFolder, "new-folder"));
    }

    private void UpdateChrome()
    {
        backBtn.IsEnabled = back.Count > 0;
        fwdBtn.IsEnabled = forward.Count > 0;
        cardsBtn.Active = view.View == "cards";
        listBtn.Active = view.View == "list";
        cardsBtn.UpdateLook();
        listBtn.UpdateLook();
        cardsBtn.SetResourceReference(TextElement2.ForegroundProperty, view.View == "cards" ? TK.AccentInk : TK.Text2);
        listBtn.SetResourceReference(TextElement2.ForegroundProperty, view.View == "list" ? TK.AccentInk : TK.Text2);
        slider.Visibility = view.View == "cards" && !narrow ? Visibility.Visible : Visibility.Collapsed;
        slider.Value = view.Size;
        RenderCrumbs();
    }

    private void RenderCrumbs()
    {
        crumbs.Children.Clear();
        Btn Crumb(string text, string target, bool last)
        {
            var t = K.Text(text, 12.5, last ? TK.Text : TK.Text2, last ? FontWeights.SemiBold : FontWeights.Normal);
            var b = new Btn { Padding = new Thickness(8, 3, 8, 3), CornerRadius = new CornerRadius(8), NormalKey = last ? TK.Surface2 : null, Child = t };
            b.UpdateLook();
            b.Click += () =>
            {
                if (target != path || query.Length > 0) Navigate(target);
            };
            b.AllowDrop = true;
            b.DragOver += (_, e) => DragOverDir(e, target);
            b.Drop += (_, e) => DropInto(e, target);
            AutomationProperties2.SetName(b, text);
            return b;
        }
        var segs = UPath.Segments(path);
        if (segs.Count == 0)
        {
            crumbs.Children.Add(Crumb(L.T("win.files.root"), "/", true));
        }
        else
        {
            // 层级很深时：第一段、…、最后两段
            var acc = new List<string>();
            var paths = new List<string>();
            foreach (var s in segs)
            {
                acc.Add(s);
                paths.Add("/" + string.Join("/", acc));
            }
            var idx = Enumerable.Range(0, segs.Count).ToList();
            var collapsed = new List<int>();
            if (segs.Count > 4)
            {
                collapsed = idx.Skip(1).Take(segs.Count - 3).ToList();
                idx = new List<int> { 0 }.Concat(idx.Skip(segs.Count - 2)).ToList();
            }
            for (var k = 0; k < idx.Count; k++)
            {
                var i = idx[k];
                if (k > 0) crumbs.Children.Add(K.Icon("chevron-right", 9, TK.Text3));
                if (k == 1 && collapsed.Count > 0)
                {
                    Btn? dots = null;
                    dots = K.IconButton("more", string.Join(" / ", collapsed.Select(c => segs[c])), () => K.ShowMenuBelow(dots!, collapsed.Select(c => (MenuSpec?)new MenuSpec(segs[c], () => Navigate(paths[c]), "folder"))), 13, 24);
                    crumbs.Children.Add(dots);
                    crumbs.Children.Add(K.Icon("chevron-right", 9, TK.Text3));
                }
                crumbs.Children.Add(Crumb(segs[i], paths[i], i == segs.Count - 1 && query.Length == 0));
            }
        }
        if (query.Length > 0)
        {
            crumbs.Children.Add(K.Icon("chevron-right", 9, TK.Text3));
            crumbs.Children.Add(K.Margin(K.Text(L.T("files.search_title", "q", query), 12.5, TK.Text, FontWeights.SemiBold), 6, 0, 6, 0));
        }
    }

    private List<JObj> CurrentSelection => view.View == "list" ? list.Selected : cards.Selected;

    private void UpdateFooter()
    {
        var sel = hasData && shown.Count > 0 ? CurrentSelection.Count : 0;
        var n = shown.Count;
        footerLeft.Text = !hasData ? "" : (sel > 0 ? L.T("files.count_selected", "n", n, "s", sel) : L.T("files.count", "n", n)) + (truncated ? " · " + L.T("files.truncated") : "");
        footerRight.Text = quota.Long("total") > 0 ? L.T("files.quota", "used", Fmt.Bytes(quota.Long("used")), "total", Fmt.Bytes(quota.Long("total"))) : "";
    }

    // ---------- 视图设置 ----------

    public void SetViewMode(string v)
    {
        if (view.View == v) return;
        var sel = CurrentSelection.Select(CardGrid.KeyOf).ToList();
        view.View = v;
        SaveView();
        Render();
        if (v == "list") list.SelectKeys(sel);
        else cards.SelectKeys(sel);
        FocusView();
    }

    public void SetCardSize(double s)
    {
        s = Browse.ClampCard(s);
        if (Math.Abs(s - view.Size) < 0.5) return;
        view.Size = s;
        slider.Value = s;
        cards.SetSize(s);
        SaveView();
    }

    private void SaveView()
    {
        if (query.Length == 0) Prefs.SaveView(path, view);
        UpdateChrome();
    }

    private IEnumerable<MenuSpec?> MoreMenu() => new MenuSpec?[]
    {
        Browse.Depth(path) >= 1 ? new MenuSpec(L.T("files.new_folder"), NewFolder, "new-folder", "Ctrl+Shift+N") : null,
        Browse.Depth(path) >= 1 ? new MenuSpec(L.T("files.upload_files"), () => ChooseUpload(false), "upload") : null,
        Browse.Depth(path) >= 1 ? new MenuSpec(L.T("files.upload_folder"), () => ChooseUpload(true), "folder") : null,
        Browse.Depth(path) >= 1 ? new MenuSpec(L.T("win.files.paste"), Paste, "paste", "Ctrl+V") : null,
        new(L.T("shareopen.menu"), () => ShareOpenDialog.Open(), "link", "Ctrl+Shift+O"),
        MenuSpec.Sep,
        new(L.T("common.refresh"), () => Reload(), "refresh", "F5"),
        new(L.T("files.copy_path"), () => CopyPath(new List<JObj>()), "link", "Ctrl+Alt+C"),
        MenuSpec.Sep,
        new(L.T("win.files.show_hidden"), () => { Prefs.ShowHidden = !Prefs.ShowHidden; Prefs.AppearanceChanged.Notify(); }, Checked: Prefs.ShowHidden),
        new(L.T("win.files.show_ext"), () => { Prefs.ShowExtensions = !Prefs.ShowExtensions; Prefs.AppearanceChanged.Notify(); }, Checked: Prefs.ShowExtensions),
        new(L.T("win.appearance.title") + "…", () => SettingsWindow.Open("appearance"), "palette"),
    };

    // ---------- 卡片 ----------

    private string SubText(JObj e)
    {
        var kind = e.Str("kind");
        if (kind == "storage" || kind == "remote")
        {
            var st = e.Str("status");
            if (st is "auth_expired" or "needs_login") return L.T("files.needs_login");
            if (st == "error") return L.T("files.status_error");
            if (st == "disabled") return L.T("files.status_disabled");
            return kind == "remote" ? L.T("files.kind_remote") : DriverName(e.Str("driver"));
        }
        if (Context == "buckets")
        {
            var parts = new[] { Browse.Extra(e, "region"), Browse.Extra(e, "storage_class") }.Where(x => x.Length > 0).ToList();
            return parts.Count > 0 ? string.Join(" · ", parts) : L.T("win.files.bucket");
        }
        var date = Fmt.Time(e["mod_time"]) is { } t ? ShortDate(t) : "";
        if (e.Bool("is_dir")) return date.Length > 0 ? L.T("files.kind_folder") + " · " + date : L.T("files.kind_folder");
        var size = Fmt.Bytes(e.Long("size", -1));
        return date.Length > 0 ? size + " · " + date : size;
    }

    private static string ShortDate(DateTime t)
    {
        if (t.Date == DateTime.Today) return (L.IsZh ? "今天 " : "Today ") + t.ToString("HH:mm", System.Globalization.CultureInfo.InvariantCulture);
        if (t.Date == DateTime.Today.AddDays(-1)) return L.IsZh ? "昨天" : "Yesterday";
        return t.ToString("yyyy-MM-dd", System.Globalization.CultureInfo.InvariantCulture);
    }

    private static string DriverName(string id) => AppState.Drivers.FirstOrDefault(d => d.Str("id") == id) is { } d ? L.Bi(d, "name", "name_en") : id;

    private Card MakeCard(JObj e, CardLayout l)
    {
        var c = new Card(e, l);
        var s = c.Scale;
        var kind = e.Str("kind");
        var isDir = e.Bool("is_dir");
        c.NameText.Text = Browse.DisplayName(e.Str("name"), isDir || kind.Length > 0, Prefs.ShowExtensions);
        c.Sub.Text = SubText(e);
        K.Tip(c, e.Str("name"));
        FrameworkElement art;
        if (kind == "storage") art = CardArt.BrandSquare(e.Str("driver"), e.Str("name"), Math.Round(48 * s), Math.Round(17 * s));
        else if (kind == "remote") art = K.Icon("server", Math.Round(34 * s), TK.AccentInk);
        else if (Context == "buckets" && isDir) art = CardArt.Bucket(s);
        else if (isDir) art = CardArt.Folder(s);
        else art = CardArt.FileTag(e.Str("name"), s);
        art.HorizontalAlignment = HorizontalAlignment.Center;
        art.VerticalAlignment = VerticalAlignment.Center;
        c.Thumb.Children.Add(art);
        if (ThumbCache.Supported(e))
        {
            var api = Api;
            ThumbCache.Get(api, e, bmp =>
            {
                c.Thumb.Children.Clear();
                c.Thumb.Children.Add(new Image { Source = bmp, Stretch = Stretch.UniformToFill, HorizontalAlignment = HorizontalAlignment.Center, VerticalAlignment = VerticalAlignment.Center });
            });
        }
        if (e.Str("status") is "auth_expired" or "needs_login" or "error")
        {
            var badge = K.Badge(e.Str("status") == "error" ? L.T("files.status_error") : L.T("files.needs_login"), e.Str("status") == "error" ? TK.Danger : TK.Warning, e.Str("status") == "error" ? TK.DangerSoft : TK.WarningSoft);
            badge.HorizontalAlignment = HorizontalAlignment.Left;
            badge.VerticalAlignment = VerticalAlignment.Top;
            badge.Margin = new Thickness(8);
            c.Thumb.Children.Add(badge);
        }
        if (e.Str("status") == "disabled") c.Opacity = 0.55;
        if (kind.Length == 0)
        {
            var entry = e;
            if (!isDir || Context != "buckets") c.AddAction("download", L.T("files.download"), () => Download(new List<JObj> { entry }));
            c.AddAction("more", L.T("win.files.more"), () =>
            {
                cards.SelectKeys(new[] { CardGrid.KeyOf(entry) });
                var m = K.Menu(Menu(new List<JObj> { entry }));
                m.PlacementTarget = c.Actions;
                m.Placement = System.Windows.Controls.Primitives.PlacementMode.Bottom;
                m.IsOpen = true;
            });
        }
        return c;
    }

    // ---------- 列表列 ----------

    private List<ColumnSpec> Columns()
    {
        var name = new ColumnSpec
        {
            Id = "name", Header = L.T("files.col_name"), Width = 320, Sort = "name",
            Cell = r =>
            {
                var t = K.Text(Browse.DisplayName(r.Str("name"), r.Bool("is_dir") || r.Str("kind").Length > 0, Prefs.ShowExtensions), 12.5);
                return K.Row(8, SmallIcon(r), K.Grow(t), StatusBadge(r));
            },
        };
        var ctx = Context;
        if (ctx == "root")
            return new List<ColumnSpec>
            {
                name,
                ColumnSpec.Text("driver", L.T("files.col_kind"), r => r.Str("kind") == "remote" ? L.T("files.kind_remote") : DriverName(r.Str("driver")), 180, "kind"),
            };
        if (ctx == "buckets")
            return new List<ColumnSpec>
            {
                name,
                ColumnSpec.Text("region", L.T("win.files.col_region"), r => Browse.Extra(r, "region") is { Length: > 0 } s ? s : "—", 160, "region"),
                ColumnSpec.Text("created", L.T("win.files.col_created"), r => Fmt.Time(r.ObjOrEmpty("extra")["created"]) is { } t ? Fmt.Date(t) : "—", 170, "created"),
                ColumnSpec.Text("storage_class", L.T("win.files.col_storage_class"), r => Browse.Extra(r, "storage_class") is { Length: > 0 } s ? s : "—", 140, "storage_class", optional: true),
            };
        var cols = new List<ColumnSpec>
        {
            name,
            ColumnSpec.Text("modified", L.T("files.col_modified"), r => Fmt.Date(r["mod_time"]), 160, "modified"),
            ColumnSpec.Text("size", L.T("files.col_size"), r => r.Bool("is_dir") ? "—" : Fmt.Bytes(r.Long("size", -1)), 96, "size", right: true),
            ColumnSpec.Text("kind", L.T("files.col_kind"), KindText, 110, "kind"),
            ColumnSpec.Text("path", L.T("win.files.col_path"), r => r.Str("path"), 280, "path", optional: true, on: ctx == "search"),
            ColumnSpec.Text("md5", "MD5", r => r.ObjOrEmpty("hashes").Str("md5"), 250, null, optional: true, on: false, mono: true),
            ColumnSpec.Text("storage_class", L.T("win.files.col_storage_class"), r => Browse.Extra(r, "storage_class"), 120, "storage_class", optional: true, on: false),
        };
        return cols;
    }

    private FrameworkElement SmallIcon(JObj e)
    {
        var kind = e.Str("kind");
        if (kind == "storage") return CardArt.BrandSquare(e.Str("driver"), e.Str("name"), 18, 9);
        if (kind == "remote") return K.Icon("server", 15, TK.AccentInk);
        if (e.Bool("is_dir")) return K.Icon(Context == "buckets" ? "bucket" : "folder", 15, TK.Accent);
        var k = Browse.FileKind(e.Str("name"), false);
        var i = K.Icon(Icons.ForFile(e.Str("name"), false), 15);
        i.Foreground = Theme.BrushOf(Colors2.Parse(Browse.KindColor(k, Theme.Dark)));
        return i;
    }

    private static FrameworkElement? StatusBadge(JObj e) => e.Str("status") switch
    {
        "auth_expired" or "needs_login" => K.Badge(L.T("files.needs_login"), TK.Warning, TK.WarningSoft),
        "error" => K.Badge(L.T("files.status_error"), TK.Danger, TK.DangerSoft),
        "disabled" => K.Badge(L.T("files.status_disabled")),
        _ => e.Bool("pinned") ? K.Icon("pin", 11, TK.Text3) : null,
    };

    private static string KindText(JObj e) => e.Str("kind") switch
    {
        "storage" => L.T("files.kind_storage"),
        "remote" => L.T("files.kind_remote"),
        _ => e.Bool("is_dir") ? L.T("files.kind_folder") : Browse.TagText(e.Str("name")) is { Length: > 0 } ext ? ext : L.T("files.kind_file"),
    };

    // ---------- 键盘（窗口转来的快捷键） ----------

    /// <summary>主窗口把快捷键交给有焦点的窗格；处理了返回 true</summary>
    public bool HandleKey(Key key, ModifierKeys mods, bool inText)
    {
        var ctrl = (mods & ModifierKeys.Control) != 0;
        var shift = (mods & ModifierKeys.Shift) != 0;
        var alt = (mods & ModifierKeys.Alt) != 0;
        if (alt && key == Key.Left) { GoBack(); return true; }
        if (alt && key == Key.Right) { GoForward(); return true; }
        if (alt && key == Key.Up) { GoUp(); return true; }
        if (key == Key.F5 || (ctrl && key == Key.R)) { Reload(); return true; }
        if (ctrl && key == Key.F) { FocusSearch(); return true; }
        if (ctrl && !shift && key == Key.D1) { SetViewMode("cards"); return true; }
        if (ctrl && !shift && key == Key.D2) { SetViewMode("list"); return true; }
        if (inText) return false;
        if (key == Key.Back) { GoUp(); return true; }
        if (key == Key.F2) { Rename(); return true; }
        if (ctrl && shift && key == Key.N) { NewFolder(); return true; }
        if (ctrl && alt && key == Key.C) { CopyPath(CurrentSelection); return true; }
        if (ctrl && key == Key.C) { CopyToClipboard(false); return true; }
        if (ctrl && key == Key.X) { CopyToClipboard(true); return true; }
        if (ctrl && key == Key.V) { Paste(); return true; }
        if (ctrl && key == Key.A && view.View == "list") { list.SelectAll(); return true; }
        if (ctrl && key is Key.OemPlus or Key.Add) { SetCardSize(view.Size + 16); return true; }
        if (ctrl && key is Key.OemMinus or Key.Subtract) { SetCardSize(view.Size - 16); return true; }
        if (key == Key.Space && CurrentSelection.Count == 1) { Preview(CurrentSelection[0]); return true; }
        return false;
    }

    // ---------- 打开与菜单 ----------

    public void Open(JObj e)
    {
        if (e.Bool("is_dir") || e.Str("kind").Length > 0)
        {
            if (e.Str("status") is "auth_expired" or "needs_login")
            {
                // 需要重新登录的存储：直接弹出登录（远程服务器的存储在设置里处理）
                if (e.Str("kind") == "storage") StoragesPage.OpenByName(e.Str("name"), true);
                else SettingsWindow.Open("remotes");
                return;
            }
            if ((Keyboard.Modifiers & ModifierKeys.Control) != 0 && OpenInNewTab != null) OpenInNewTab(e.Str("path"));
            else Navigate(e.Str("path"));
            return;
        }
        Preview(e);
    }

    /// <summary>能复制 / 移动 / 删除的条目（根目录的存储、远程服务器不算）</summary>
    private static List<JObj> Movable(IEnumerable<JObj> items) => items.Where(x => x.Str("kind").Length == 0).ToList();

    /// <summary>自测：某个选择的右键菜单</summary>
    public IEnumerable<MenuSpec?> MenuForTest(List<JObj> sel) => Menu(sel);

    private IEnumerable<MenuSpec?> Menu(List<JObj> sel)
    {
        var inStorage = Browse.Depth(path) >= 1 && query.Length == 0;
        if (sel.Count == 0)
            return new MenuSpec?[]
            {
                inStorage ? new(L.T("files.new_folder"), NewFolder, "new-folder", "Ctrl+Shift+N") : null,
                inStorage ? new(L.T("files.upload_files"), () => ChooseUpload(false), "upload") : null,
                inStorage ? new(L.T("win.files.paste"), Paste, "paste", "Ctrl+V", Enabled: FileClipboard.CanPaste) : null,
                MenuSpec.Sep,
                new(L.T("win.files.view_cards"), () => SetViewMode("cards"), "grid", "Ctrl+1", Checked: view.View == "cards"),
                new(L.T("win.files.view_list"), () => SetViewMode("list"), "list", "Ctrl+2", Checked: view.View == "list"),
                new(L.T("common.refresh"), () => Reload(), "refresh", "F5"),
            };
        var roots = sel.Where(x => x.Str("kind").Length > 0).ToList();
        if (roots.Count > 0)
        {
            var r = roots[0];
            return new MenuSpec?[]
            {
                new(L.T("files.open"), () => Open(r), "open"),
                OpenInNewTab != null ? new MenuSpec(L.T("win.side.open_new_tab"), () => OpenInNewTab(r.Str("path")), "add") : null,
                r.Str("kind") == "storage" && r.Str("status") is "auth_expired" or "needs_login" ? new MenuSpec(L.T("storages.relogin"), () => StoragesPage.OpenByName(r.Str("name"), true), "key") : null,
                r.Str("kind") == "storage" ? new MenuSpec(L.T("common.edit"), () => StoragesPage.OpenByName(r.Str("name"), false), "edit") : null,
                r.Str("kind") == "storage" ? new MenuSpec(L.T("win.side.manage_in_settings"), () => SettingsWindow.Open("storages"), "settings") : null,
                new(L.T("files.copy_path"), () => CopyPath(roots), "link"),
            };
        }
        var files = sel;
        var single = files.Count == 1 ? files[0] : null;
        var share = files.All(f => LinkCaps.For(f.Str("path"), AppState.Drivers).Share);
        var pub = single != null && LinkCaps.For(single.Str("path"), AppState.Drivers).Public;
        return new MenuSpec?[]
        {
            single != null ? new MenuSpec(L.T("files.open"), () => Open(single), "open", "Enter") : null,
            single != null && single.Bool("is_dir") && OpenInNewTab != null ? new MenuSpec(L.T("win.side.open_new_tab"), () => OpenInNewTab(single.Str("path")), "add") : null,
            single != null && !single.Bool("is_dir") ? new MenuSpec(L.T("files.quicklook"), () => Preview(single), "preview", "Space") : null,
            single != null && PlayLogic.IsMedia(single.Str("name"), single.Bool("is_dir")) ? new MenuSpec(L.T("win.files.play_online"), () => Play(single), "play") : null,
            new(L.T("files.download"), () => Download(files), "download"),
            MenuSpec.Sep,
            new(L.T("win.files.cut"), () => CopyToClipboard(true), "cut", "Ctrl+X"),
            new(L.T("win.files.copy_clip"), () => CopyToClipboard(false), "copy", "Ctrl+C"),
            single != null && single.Bool("is_dir") && FileClipboard.CanPaste ? new MenuSpec(L.T("win.files.paste_into"), () => PasteInto(single.Str("path")), "paste") : null,
            single != null ? new MenuSpec(L.T("files.rename"), Rename, "rename", "F2") : null,
            new(L.T("files.copy_to"), () => Transfer(files, false), "copy"),
            new(L.T("files.move_to"), () => Transfer(files, true), "move"),
            new(L.T("files.copy_path"), () => CopyPath(files), "link", "Ctrl+Alt+C"),
            MenuSpec.Sep,
            // 访问链接与分享按驱动声明的能力出现（docs/spec.md §8.5 第 4 条）；访问链接只对单个文件或单个目录
            pub && !single!.Bool("is_dir") ? new MenuSpec(L.T("link.menu_create"), () => PublicLinkDialog.Open(single), "link") : null,
            pub && single!.Bool("is_dir") ? new MenuSpec(L.T("link.menu_export"), () => ExportLinksDialog.Open(single), "export") : null,
            share ? new MenuSpec(L.T("files.share"), () => ShareDialog.Open(files.Select(f => f.Str("path")).ToList()), "share") : null,
            single != null ? new MenuSpec(L.T("files.get_info"), () => InfoDialog.Open(single), "info") : null,
            MenuSpec.Sep,
            new(L.T("files.delete"), () => Delete(files), "delete", "Delete", Danger: true),
        };
    }

    /// <summary>执行一个操作，失败时弹出错误，之后静默刷新</summary>
    private void Run(Func<Task> f) => Ui.Run(async () =>
    {
        try { await f(); }
        catch (OperationCanceledException) { return; }
        catch (Exception e) { Dialogs.Error(L.T("common.failed"), Errors.Text(e)); }
        Reload(quiet: true);
    });

    public void NewFolder()
    {
        if (Browse.Depth(path) == 0 || query.Length > 0) return;
        var name = Dialogs.Prompt(L.T("files.new_folder"), "", L.T("files.untitled_folder"), L.T("common.create"));
        if (name == null || !UPath.ValidName(name)) return;
        Run(() => Api.Post("/fs/mkdir", Json.O("path", UPath.Join(path, name))));
    }

    public void Rename()
    {
        var sel = CurrentSelection;
        if (sel.Count != 1 || sel[0].Str("kind").Length > 0) return;
        var e = sel[0];
        var name = Dialogs.Prompt(L.T("files.rename"), "", e.Str("name"), L.T("common.save"));
        if (name == null || name == e.Str("name") || !UPath.ValidName(name)) return;
        Run(() => Api.Post("/fs/rename", Json.O("path", e.Str("path"), "new_name", name)));
    }

    private bool deleteAsking;

    /// <summary>
    /// 删除（右键菜单、Delete 键、多选共用；docs/spec.md §8.3「删除确认」）：先调 /fs/delete-info 取回收站方式，再弹确认框
    /// 选「移到回收站」或「彻底删除」。取说明失败时按未知处理（两个按钮都给，不显示 i）。Shift+Delete 默认焦点在「彻底删除」。
    /// </summary>
    private void Delete(List<JObj> items)
    {
        var list2 = Movable(items);
        if (list2.Count == 0 || deleteAsking) return;
        var preferPurge = (Keyboard.Modifiers & ModifierKeys.Shift) != 0;
        deleteAsking = true;
        Ui.Run(async () =>
        {
            DeleteDialog.Choice choice;
            try
            {
                JObj? info = null;
                try { info = await Api.Post("/fs/delete-info", Json.O("paths", new JArr(list2.Select(e => (object?)e.Str("path")))), null, 15000); }
                catch (Exception e) { Log.Info("取删除说明失败，按未知处理：" + Errors.Text(e)); }
                choice = DeleteDialog.Ask(list2, info, preferPurge);
            }
            finally { deleteAsking = false; }
            if (choice == DeleteDialog.Choice.Cancel) return;
            var permanent = choice == DeleteDialog.Choice.Purge;
            Run(async () =>
            {
                foreach (var e in list2) await Api.Post("/fs/delete", Json.O("path", e.Str("path"), "permanent", permanent), null, 120000);
            });
        });
    }

    private void CopyPath(List<JObj> items)
    {
        if (items.Count == 0) items = new List<JObj> { Json.O("path", path) };
        Clipboard2.SetText(string.Join("\n", items.Select(x => x.Str("path"))));
        Toast.Success(L.T("files.path_copied"));
    }

    private void Transfer(List<JObj> items, bool move)
    {
        var list2 = Movable(items);
        if (list2.Count == 0) return;
        var dir = RemotePicker.Pick(move ? L.T("files.move_to") : L.T("files.copy_to"), path, move ? L.T("files.move") : L.T("files.copy"));
        if (dir == null) return;
        Ui.Run(() => CopyItems(list2, dir, move));
    }

    /// <summary>
    /// 存储 → 存储的复制 / 移动（docs/design.md §7）：/fs/copy、/fs/move，跨存储或大文件由守护进程转为传输任务；
    /// 同名时询问「替换 / 保留两者 / 跳过」，可对其余项同样处理；同一目录里复制自动「保留两者」。
    /// </summary>
    private async Task CopyItems(List<JObj> items, string dir, bool move)
    {
        string? remembered = null;
        var started = 0;
        var tasks = 0;
        for (var i = 0; i < items.Count; i++)
        {
            var e = items[i];
            var src = e.Str("path");
            if (Browse.IsInside(dir, src))
            {
                Toast.Error(L.T("win.files.into_self"));
                continue;
            }
            if (UPath.Parent(src) == dir && move) continue;
            var conflict = UPath.Parent(src) == dir ? "rename" : remembered ?? "error";
            var body2 = Json.O("src", src, "dst", UPath.Join(dir, e.Str("name")), "conflict", conflict);
            while (true)
            {
                try
                {
                    var r = await Api.Post(move ? "/fs/move" : "/fs/copy", body2, null, 120000);
                    if (r.Has("task") && r["task"] != null) tasks++;
                    started++;
                    break;
                }
                catch (ApiError err) when ((err.Code == "exists" || err.Status == 409) && body2.Str("conflict") == "error")
                {
                    var (choice, all) = ConflictDialog.Ask(e.Str("name"), items.Count - i - 1);
                    if (choice == null) return;
                    if (all) remembered = choice;
                    if (choice == "skip") break;
                    body2["conflict"] = choice;
                }
                catch (Exception ex)
                {
                    Dialogs.Error(L.T("common.failed"), Errors.Text(ex));
                    return;
                }
            }
        }
        if (started > 0) Toast.Info(move ? L.T("win.files.move_started", "n", started) : L.T("win.files.paste_started", "n", started));
        if (tasks > 0) MainWindow.Instance?.ShowDock();
        DirCache.Remove(CacheKey(dir));
        Reload(quiet: true);
        MainWindow.Instance?.RefreshPanesAt(dir);
    }

    // ---------- 剪贴板（docs/design.md §7） ----------

    public void CopyToClipboard(bool cut)
    {
        var items = Movable(CurrentSelection);
        if (items.Count == 0) return;
        if (!FileClipboard.Set(Api, items, cut))
        {
            Toast.Error(L.T("win.files.clipboard_busy"));
            return;
        }
        Toast.Info(cut ? L.T("win.files.cut_done", "n", items.Count) : L.T("win.files.copied", "n", items.Count));
    }

    public void Paste()
    {
        // 根目录不能放文件，但粘贴的文字可能是分享链接
        if (Browse.Depth(path) == 0 && FileClipboard.Internal() == null && (FileClipboard.LocalFiles()?.Length ?? 0) == 0)
        {
            PasteShareText();
            return;
        }
        PasteInto(path);
    }

    /// <summary>剪贴板里是文字且是分享链接时打开「打开分享链接」（先本地解析，不联网，docs/spec.md §8.4「界面」）；没有文字返回 false</summary>
    private static bool PasteShareText()
    {
        var text = Clipboard2.GetText();
        if (string.IsNullOrWhiteSpace(text)) return false;
        Ui.Run(async () =>
        {
            if (await ShareLinkPaste.Detect(text!)) ShareOpenDialog.Open(text);
            else Toast.Info(L.T("win.files.nothing_to_paste"));
        });
        return true;
    }

    private void PasteInto(string dir)
    {
        if (Browse.Depth(dir) == 0 || query.Length > 0 && dir == path) return;
        if (FileClipboard.Internal() is { } p)
        {
            if (p.ApiPrefix != Api.Prefix)
            {
                Toast.Error(L.T("win.files.cross_server"));
                return;
            }
            Ui.Run(async () =>
            {
                await CopyItems(p.Items, dir, p.Cut);
                if (p.Cut) FileClipboard.ConsumeCut();
            });
            return;
        }
        var files = FileClipboard.LocalFiles();
        if (files == null || files.Length == 0)
        {
            if (!PasteShareText()) Toast.Info(L.T("win.files.nothing_to_paste"));
            return;
        }
        Ui.Run(() => StartUpload(files, dir));
    }

    // ---------- 拖放 ----------

    /// <summary>拖到某个目录（文件夹卡片、面包屑）：本程序拖来的条目为复制（按住 Alt 为移动），资源管理器拖来的文件为上传</summary>
    private static DragDropEffects EffectFor(DragEventArgs e, string dir)
    {
        if (Browse.Depth(dir) == 0) return DragDropEffects.None;
        if (FileDrag.Current is { } p)
        {
            if (p.ApiPrefix != AppState.Api.Prefix) return DragDropEffects.None;
            if (p.Items.Any(i => Browse.IsInside(dir, i.Str("path")) || UPath.Parent(i.Str("path")) == dir)) return DragDropEffects.None;
            return (e.KeyStates & DragDropKeyStates.AltKey) != 0 ? DragDropEffects.Move : DragDropEffects.Copy;
        }
        return e.Data.GetDataPresent(DataFormats.FileDrop) ? DragDropEffects.Copy : DragDropEffects.None;
    }

    private void DragOverDir(DragEventArgs e, string dir)
    {
        e.Effects = EffectFor(e, dir);
        e.Handled = true;
    }

    private void DropInto(DragEventArgs e, string dir)
    {
        e.Handled = true;
        cards.SetDropTarget(null);
        var effect = EffectFor(e, dir);
        if (effect == DragDropEffects.None) return;
        Focused?.Invoke();
        if (FileDrag.Current is { } p)
        {
            var items = p.Items.ToList();
            Ui.Post(() => Ui.Run(() => CopyItems(items, dir, effect == DragDropEffects.Move)));
            return;
        }
        if (e.Data.GetData(DataFormats.FileDrop) is string[] files && files.Length > 0) Ui.Run(() => StartUpload(files, dir));
    }

    /// <summary>放到哪个目录：鼠标下是文件夹卡片 / 行时放进它，否则放进当前目录</summary>
    private string DropDir(DragEventArgs e)
    {
        JObj? hit = view.View == "cards" ? cards.ItemAt(e.GetPosition(cards)) : list.ItemAt(e.GetPosition(list));
        if (hit != null && hit.Bool("is_dir") && hit.Str("kind").Length == 0 && !(FileDrag.Current?.Items.Any(i => i.Str("path") == hit.Str("path")) ?? false))
        {
            cards.SetDropTarget(hit);
            return hit.Str("path");
        }
        cards.SetDropTarget(null);
        return path;
    }

    private void OnDragOver(object sender, DragEventArgs e) => DragOverDir(e, query.Length > 0 ? "/" : DropDir(e));

    private void OnDrop(object sender, DragEventArgs e) => DropInto(e, query.Length > 0 ? "/" : DropDir(e));

    // ---------- 上传与下载 ----------

    /// <summary>下载到本机：本机模式用 download 传输任务（界面关掉也会继续）；管理服务器时任务会在服务器上运行，改为界面里流式下载</summary>
    private void Download(List<JObj> items)
    {
        var list2 = Movable(items);
        if (list2.Count == 0) return;
        var dir = LocalDialogs.PickFolder(L.T("files.download_here"), Environment.GetFolderPath(Environment.SpecialFolder.UserProfile) + "\\Downloads");
        if (dir == null) return;
        Ui.Run(async () =>
        {
            foreach (var e in list2)
            {
                var dst = IOPath.Combine(dir, e.Str("name"));
                if (AppState.IsManaging)
                {
                    if (!e.Bool("is_dir")) LocalTransfers.Download(e, dst, Api);
                }
                else
                {
                    try { await Api.Post("/tasks", Json.O("kind", "download", "src", e.Str("path"), "dst", dst, "conflict", "rename")); }
                    catch (Exception ex)
                    {
                        Dialogs.Error(L.T("common.failed"), Errors.Text(ex));
                        return;
                    }
                }
            }
            Toast.Info(L.T("files.download_started", "n", list2.Count));
            MainWindow.Instance?.ShowDock();
        });
    }

    private void ChooseUpload(bool folders)
    {
        if (Browse.Depth(path) == 0)
        {
            Toast.Info(L.T("files.pick_storage_first"));
            return;
        }
        var picked = folders ? LocalDialogs.PickFolder(L.T("files.upload_folder"), null) is { } d ? new[] { d } : null : LocalDialogs.PickFiles(L.T("files.upload_files"));
        if (picked == null || picked.Length == 0) return;
        Ui.Run(() => StartUpload(picked, path));
    }

    /// <summary>
    /// 资源管理器 → 存储（粘贴、拖入、选择文件）：本机模式交给守护进程的 upload 任务（文件夹递归，大文件断点续传），
    /// 管理服务器时在界面里上传。同名时询问「替换 / 保留两者 / 跳过」，可对其余项同样处理（只看目标目录已读到的条目）。
    /// </summary>
    private async Task StartUpload(string[] locals, string dir)
    {
        if (Browse.Depth(dir) == 0)
        {
            Toast.Info(L.T("files.pick_storage_first"));
            return;
        }
        var names = dir == path ? raw.Select(x => x.Str("name")).ToHashSet(StringComparer.OrdinalIgnoreCase) : new HashSet<string>(StringComparer.OrdinalIgnoreCase);
        if (dir != path)
        {
            try { names = (await Api.Items("/fs/list", Api.Q("path", dir, "limit", "1000"))).Select(x => x.Str("name")).ToHashSet(StringComparer.OrdinalIgnoreCase); }
            catch { }
        }
        string? remembered = null;
        var plan = new List<(string Local, string Conflict)>();
        for (var i = 0; i < locals.Length; i++)
        {
            var l = locals[i];
            var n = IOPath.GetFileName(l.TrimEnd('\\'));
            var conflict = "error";
            if (names.Contains(n))
            {
                if (remembered != null) conflict = remembered;
                else
                {
                    var rest = locals.Skip(i + 1).Count(x => names.Contains(IOPath.GetFileName(x.TrimEnd('\\'))));
                    var (choice, all) = ConflictDialog.Ask(n, rest);
                    if (choice == null) return;
                    if (all) remembered = choice;
                    conflict = choice;
                }
                if (conflict == "skip") continue;
            }
            plan.Add((l, conflict));
        }
        if (plan.Count == 0) return;
        if (AppState.IsManaging)
        {
            foreach (var g in plan.GroupBy(x => x.Conflict)) LocalTransfers.Upload(g.Select(x => x.Local), dir, g.Key, Api, () => Reload(quiet: true));
        }
        else
        {
            foreach (var (l, conflict) in plan)
            {
                try { await Api.Post("/tasks", Json.O("kind", "upload", "src", l, "dst", UPath.Join(dir, IOPath.GetFileName(l.TrimEnd('\\'))), "conflict", conflict)); }
                catch (Exception e)
                {
                    Dialogs.Error(L.T("common.failed"), Errors.Text(e));
                    return;
                }
            }
        }
        Toast.Info(L.T("files.upload_started", "n", plan.Count));
        MainWindow.Instance?.ShowDock();
    }

    // ---------- 预览 ----------

    private static readonly HashSet<string> TextExt = new(StringComparer.OrdinalIgnoreCase)
    {
        ".txt", ".md", ".log", ".csv", ".json", ".yaml", ".yml", ".toml", ".xml", ".ini", ".conf", ".go", ".cs", ".js", ".ts", ".py", ".rs", ".swift",
        ".java", ".c", ".cpp", ".h", ".sh", ".ps1", ".html", ".css", ".sql", ".env", ".gitignore",
    };

    private static readonly HashSet<string> ImageExt = new(StringComparer.OrdinalIgnoreCase) { ".png", ".jpg", ".jpeg", ".gif", ".bmp", ".tif", ".tiff", ".ico" };

    /// <summary>预览：音视频在播放窗口里在线播放；图片与文本用内置查看器；其他类型下载到临时目录后用系统默认程序打开</summary>
    public void Preview(JObj e)
    {
        if (e.Bool("is_dir") || e.Str("kind").Length > 0) return;
        if (PlayLogic.IsMedia(e.Str("name"), false))
        {
            Play(e);
            return;
        }
        var ext = IOPath.GetExtension(e.Str("name"));
        var api = Api;
        if (TextExt.Contains(ext) || ImageExt.Contains(ext))
        {
            PreviewDialog.Open(e, api, ImageExt.Contains(ext));
            return;
        }
        if (e.Long("size") > 200L * 1024 * 1024 && !Dialogs.Confirm(L.T("files.preview_big"), Fmt.Bytes(e.Long("size")), L.T("common.continue"))) return;
        Ui.Run(async () =>
        {
            var dir = IOPath.Combine(IOPath.GetTempPath(), "LemuniDrive", "preview", Guid.NewGuid().ToString("N").Substring(0, 8));
            Directory.CreateDirectory(dir);
            var file = IOPath.Combine(dir, e.Str("name"));
            Toast.Info(L.T("files.preparing_preview"));
            try
            {
                await api.Download(e.Str("path"), file);
                Process.Start(new ProcessStartInfo(file) { UseShellExecute = true });
            }
            catch (Exception ex) { Toast.Error(ex); }
        });
    }

    /// <summary>在线播放（docs/spec.md §15.6）：管理远程服务器时播放地址拼在服务器对外地址后面；播放窗口里的「下载」走同一个下载流程</summary>
    private void Play(JObj e)
    {
        if (e.Bool("is_dir") || e.Str("kind").Length > 0) return;
        var entry = e;
        PlayerWindow.Play(entry, Api, AppState.Managing?.Str("url"), () => Download(new List<JObj> { entry }));
    }

    // ---------- 自测 ----------

    /// <summary>自测：直接显示给定的条目（账号型存储的桶列表等无法在 CI 上真实连接的场景）</summary>
    public void ShowForTest(string p, List<JObj> items, string viewMode)
    {
        cts?.Cancel();
        generation++;
        path = p;
        quota = new JObj();
        view = new ViewState { View = viewMode, Size = Prefs.DefaultCardSize, Sort = view.Sort, Desc = view.Desc };
        raw = items;
        hasData = true;
        refreshing = false;
        error = null;
        Render();
        PathChanged?.Invoke();
    }

    /// <summary>自测：加载中的样子（slow 为超过 10 秒的提示）</summary>
    public void ShowLoadingForTest(string p, string viewMode, bool isSlow, Exception? err = null)
    {
        cts?.Cancel();
        generation++;
        path = p;
        quota = new JObj();
        view = new ViewState { View = viewMode, Size = Prefs.DefaultCardSize };
        raw = new List<JObj>();
        hasData = false;
        refreshing = err == null;
        slow = isSlow;
        error = err;
        Render();
        PathChanged?.Invoke();
    }

    /// <summary>自测：选中前几项</summary>
    public void SelectFirstForTest(int n)
    {
        var keys = shown.Take(n).Select(CardGrid.KeyOf).ToList();
        if (view.View == "list") list.SelectKeys(keys);
        else cards.SelectKeys(keys);
    }
}

/// <summary>DispatcherTimer 的小封装（可停止的延时回调）</summary>
internal sealed class DispatcherTimerRef
{
    private readonly System.Windows.Threading.DispatcherTimer timer;
    private DispatcherTimerRef(System.Windows.Threading.DispatcherTimer t) { timer = t; }
    public static DispatcherTimerRef After(int ms, Action a) => new(Ui.After(ms, a));
    public void Stop() => timer.Stop();
}

/// <summary>同名冲突（docs/design.md §7）：替换 / 保留两者 / 跳过，可勾选「对其余项同样处理」</summary>
internal static class ConflictDialog
{
    /// <summary>返回 (overwrite / rename / skip，取消为 null；是否对其余项同样处理)</summary>
    public static (string? Choice, bool All) Ask(string name, int remaining)
    {
        if (Dialog.Suppress && !SelfTestHook) return (null, false);
        var d = new Dialog(L.T("files.exists_title", "name", name), 480);
        string? result = null;
        var all = K.Check(L.T("win.conflict.apply_all", "n", remaining), false);
        var body = K.Col(12, K.Text(L.T("files.exists_detail"), 12.5, TK.Text2, wrap: true), remaining > 0 ? all : null);
        d.SetBody(body);
        d.AddButton(L.T("win.conflict.skip"), () => { result = "skip"; d.Accept(); });
        d.AddButton(L.T("files.replace"), () => { result = "overwrite"; d.Accept(); });
        d.AddButton(L.T("files.keep_both"), () => { result = "rename"; d.Accept(); }, BtnKind.Primary);
        d.ShowModal();
        return (result, all.IsChecked == true);
    }

    /// <summary>自测时也构建对话框（交给离屏渲染）</summary>
    public static bool SelfTestHook;
}
