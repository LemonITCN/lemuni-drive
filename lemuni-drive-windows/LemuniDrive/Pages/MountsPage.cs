using System.IO;
using System.Windows;
using System.Windows.Controls;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 挂载（Web views/MountsView.vue）：方式（/mounts/backends）、挂载点（Windows 盘符）、缓存模式、只读、释放缓存、失败重试；
/// 另有「系统级占位」一栏（docs/desktop.md §9.3：Windows 同步根，出现在资源管理器导航窗格）在这里新建与移除。
/// </summary>
internal sealed class MountsPage : Page
{
    public override string Id => "mounts";
    public override string Title => L.T("nav.mounts");

    private Table mounts = null!;
    private Table roots = null!;
    private readonly Border rootsInfo = new();
    private FrameworkElement rootsSection = null!;

    protected override void Build()
    {
        mounts = new Table(new[]
        {
            new Column { Header = L.T("mounts.col_name"), SortKey = r => r.Str("name"), Cell = r => K.Row(8, K.Icon("drive", 15, TK.Accent), K.Grow(K.Text(r.Str("name"), 12.5))) },
            Column.Text(L.T("mounts.col_source"), r => r.Str("source"), 0, null, TK.Text2, mono: true),
            Column.Text(L.T("mounts.col_mountpoint"), r => r.Str("mountpoint"), 120, null, TK.Text, mono: true),
            Column.Text(L.T("mounts.col_backend"), r => r.Str("backend").Length > 0 ? L.T("mounts.backend." + r.Str("backend")) : "—", 80, null, TK.Text2),
            Column.Text(L.T("mounts.col_cache"), CacheText, 150, null, TK.Text2),
            new Column { Header = L.T("transfers.col_state"), Width = 130, Cell = StateCell },
        });
        mounts.Activated += m => Open(m);
        mounts.DeleteRequested += sel => Remove(sel.FirstOrDefault());
        mounts.MenuFor = sel => sel.Count == 0 ? new MenuSpec?[] { new(L.T("mounts.add"), Add, "add") } : MountMenu(sel[0]);
        mounts.SetEmpty(EmptyState.Make("drive", L.T("mounts.empty"), L.T("win.mounts.empty_detail"), K.Primary(L.T("mounts.add"), Add, "add")));

        roots = new Table(new[]
        {
            new Column { Header = L.T("fp.col_name"), SortKey = r => r.Str("name"), Cell = r => K.Row(8, K.Icon("cloud", 15, TK.Accent), K.Grow(K.Text(r.Str("name"), 12.5))) },
            Column.Text(L.T("mounts.col_source"), r => r.Str("source"), 0, null, TK.Text2, mono: true),
            Column.Text(L.T("fp.col_path"), r => r.Str("path"), 0, null, TK.Text, mono: true),
            new Column { Header = L.T("transfers.col_state"), Width = 170, Cell = RootState },
        });
        roots.RowHeight = 30;
        roots.Activated += r => MainWindow.Reveal(r.Str("path"));
        roots.DeleteRequested += sel => RemoveRoot(sel.FirstOrDefault());
        roots.MenuFor = sel => sel.Count == 0 ? new MenuSpec?[] { new(L.T("fp.add"), AddRoot, "add") } : new MenuSpec?[]
        {
            new(L.T("mounts.open"), () => MainWindow.Reveal(sel[0].Str("path")), "folder-open"),
            !sel[0].Bool("connected") ? new MenuSpec(L.T("win.fp.reconnect"), () => Run(() => Api.Local.Post($"/fp/syncroots/{sel[0].Str("id")}/reconnect")), "refresh") : null,
            new(L.T("win.fp.keep"), () => Run(() => Api.Local.Post("/fp/syncroots/pin", Json.O("path", sel[0].Str("path"), "pinned", true), null, 60000)), "pin"),
            new(L.T("win.fp.free"), () => Run(() => Api.Local.Post("/fp/syncroots/free", Json.O("path", sel[0].Str("path")), null, 600000)), "unpin"),
            MenuSpec.Sep,
            new(L.T("fp.remove"), () => RemoveRoot(sel[0]), "delete", Danger: true),
        };
        roots.SetEmpty(K.Center(K.Muted(L.T("win.fp.empty"))));
        roots.Height = 190;

        rootsSection = K.Col(6,
            K.Row(8, K.Semi(L.T("fp.title"), 13), K.Info(L.T("win.fp.info")), K.Spacer(), K.ToolButton(L.T("fp.add"), "add", AddRoot)),
            rootsInfo, roots);
        rootsSection.Margin = new Thickness(16, 8, 16, 12);
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.Children.Add(Hint(L.T("win.mounts.hint"), L.T("mounts.backend_info")));
        Grid.SetRow(mounts, 1);
        g.Children.Add(mounts);
        var bottom = K.Box(rootsSection, null, 0, TK.Border, null, new Thickness(0, 1, 0, 0));
        Grid.SetRow(bottom, 2);
        g.Children.Add(bottom);
        Content.Child = g;
        AppState.Event += (type, _) =>
        {
            if (type is "mount.status" or "fp.syncroot") Ui.Coalesce(this, Reload);
        };
    }

    public override IEnumerable<UIElement?> Toolbar() => new UIElement?[]
    {
        K.ToolButton(L.T("mounts.add"), "add", Add),
        K.IconButton("refresh", L.T("common.refresh"), Reload),
    };

    protected override async Task Load()
    {
        var list = AppState.IsManaging ? await Api.Items("/mounts") : await Api.Local.Items("/mounts");
        mounts.SetRows(list);
        // 系统级占位只在本机：管理服务器时隐藏
        rootsSection.Visibility = AppState.IsManaging ? Visibility.Collapsed : Visibility.Visible;
        if (AppState.IsManaging) return;
        try
        {
            var r = await Api.Local.Get("/fp/syncroots");
            AppState.SyncRoots = r.ArrOrEmpty("items").Objs().ToList();
            roots.SetRows(AppState.SyncRoots);
            rootsInfo.Child = r.Bool("supported") ? null : K.Box(K.Row(8, K.Icon("warning", 14, TK.Warning), K.Grow(K.Text(r.Str("reason"), 12, TK.Text, wrap: true))), TK.WarningSoft, 6, null, new Thickness(10, 6, 10, 6));
        }
        catch (Exception e)
        {
            roots.SetRows(new List<JObj>());
            rootsInfo.Child = K.Error(Errors.Text(e));
        }
    }

    private static string CacheText(JObj m)
    {
        var mode = L.T("mounts.cache." + (m.Str("cache_mode").Length > 0 ? m.Str("cache_mode") : "off"));
        if (m.Long("cache_used") > 0) mode += " · " + Fmt.Bytes(m.Long("cache_used"));
        return mode;
    }

    private static UIElement StateCell(JObj m)
    {
        var s = m.Str("state");
        var color = s switch { "mounted" => Theme.Success, "mounting" or "unmounting" => Theme.Accent, "error" => Theme.Danger, _ => Theme.Text3 };
        var text = L.T("mounts.state." + (s.Length > 0 ? s : "unmounted"));
        if (m.Int("pending_uploads") > 0) text += " · " + L.T("mounts.pending", "n", m.Int("pending_uploads"));
        var row = K.Row(6, K.Dot(color), K.Text(text, 12, TK.Text2));
        if (m.Str("error").Length > 0) K.Tip(row, m.Str("error"));
        return row;
    }

    private static UIElement RootState(JObj r)
    {
        var ok = r.Bool("connected");
        var text = ok ? L.T("win.fp.connected") : L.T("win.fp.disconnected");
        var err = r.Str("error").Length > 0 ? r.Str("error") : r.Str("last_error");
        if (SyncRootShell.ShellErrors.TryGetValue(r.Str("id"), out var shellErr)) err = (err.Length > 0 ? err + "\n" : "") + L.T("win.fp.shell_failed") + shellErr;
        if (r.Int("pending") > 0) text += " · " + L.T("mounts.pending", "n", r.Int("pending"));
        var row = K.Row(6, K.Dot(ok ? Theme.Success : Theme.Danger), K.Text(text, 12, TK.Text2), err.Length > 0 ? K.Icon("warning", 12, TK.Warning) : null);
        if (err.Length > 0) K.Tip(row, err);
        return row;
    }

    private IEnumerable<MenuSpec?> MountMenu(JObj m) => new MenuSpec?[]
    {
        m.Str("state") == "mounted" ? new MenuSpec(L.T("mounts.open"), () => Open(m), "folder-open") : null,
        m.Obj("webdav") is { } w ? new MenuSpec(L.T("mounts.copy_webdav"), () => Clipboard2.SetText(w.Str("url")), "link") : null,
        new(L.T("mounts.free"), () => Run(() => Api.Post($"/mounts/{m.Long("id")}/free", new JObj())), "unpin"),
        m.Int("failed_uploads") > 0 ? new MenuSpec(L.T("mounts.retry"), () => Run(() => Api.Post($"/mounts/{m.Long("id")}/retry")), "retry") : null,
        MenuSpec.Sep,
        new(L.T("mounts.remove"), () => Remove(m), "delete", Danger: true),
    };

    private static void Open(JObj m)
    {
        var mp = m.Str("mountpoint");
        if (mp.Length == 2 && mp[1] == ':') mp += "\\";
        if (!AppState.IsManaging && mp.Length > 0) MainWindow.Reveal(mp);
    }

    private void Remove(JObj? m)
    {
        if (m == null) return;
        var detail = L.T("mounts.remove_detail") + (m.Int("pending_uploads") > 0 ? "\n" + L.T("mounts.remove_pending", "n", m.Int("pending_uploads")) : "");
        if (!Dialogs.Confirm(L.T("mounts.remove_title", "name", m.Str("name")), detail, L.T("mounts.remove"), danger: true)) return;
        Run(() => Api.Delete($"/mounts/{m.Long("id")}"));
    }

    /// <summary>新建挂载：源（统一路径）、名字、方式、盘符（默认自动）、缓存模式、只读</summary>
    private void Add()
    {
        var d = new Dialog(L.T("mounts.add"), 560);
        var source = new Field("", "/", mono: true);
        var name = new Field("", L.T("win.mounts.name_ph"));
        var letters = new List<(string, string)> { ("", L.T("win.mounts.auto_letter")) };
        var used = new HashSet<char>(DriveInfo.GetDrives().Select(x => char.ToUpperInvariant(x.Name[0])));
        for (var c = 'Z'; c >= 'D'; c--)
            if (!used.Contains(c)) letters.Add((c + ":", c + ":"));
        var mountpoint = K.Combo(letters, "", null, 160);
        var backend = K.Combo(new[] { ("", "…") }, "", null, 200);
        var cache = K.Combo(new[] { ("full", L.T("mounts.cache.full")), ("writes", L.T("mounts.cache.writes")), ("off", L.T("mounts.cache.off")) }, "full", null, 160);
        var readOnly = K.Check(L.T("storages.read_only"), false);
        var pick = K.Button(L.T("common.choose"), () =>
        {
            if (RemotePicker.Pick(L.T("picker.choose_folder"), source.Text.Length > 0 ? source.Text : "/", L.T("common.choose")) is { } p)
            {
                source.Text = p;
                if (name.Text.Trim().Length == 0) name.Text = UPath.Base(p);
            }
        });
        d.SetBody(K.Col(0,
            K.FormRow(L.T("mounts.col_source"), K.Row(6, K.Grow(source), pick)),
            K.FormRow(L.T("mounts.col_name"), name),
            K.FormRow(L.T("mounts.col_backend"), K.Row(6, backend, K.Info(L.T("mounts.backend_info")))),
            K.FormRow(L.T("mounts.col_mountpoint"), K.Left(mountpoint)),
            K.FormRow(L.T("mounts.col_cache_mode"), K.Row(6, cache, K.Info(L.T("mounts.cache_info")))),
            K.FormRow("", readOnly)));
        d.Loaded += (_, _) => Ui.Run(async () =>
        {
            try
            {
                var list = await Api.Items("/mounts/backends");
                backend.Items.Clear();
                foreach (var b in list)
                {
                    var item = new ComboBoxItem
                    {
                        Content = L.T("mounts.backend." + b.Str("kind")) + (b.Bool("available") ? "" : " — " + L.T("mounts.unavailable")),
                        Tag = b.Str("kind"), IsEnabled = b.Bool("available"), ToolTip = b.Str("reason").Length > 0 ? b.Str("reason") : null,
                    };
                    backend.Items.Add(item);
                    if (b.Bool("default") && b.Bool("available") || backend.SelectedItem == null && b.Bool("available")) backend.SelectedItem = item;
                }
            }
            catch (Exception e) { d.ShowError(e); }
        });
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.AddButton(L.T("mounts.mount"), () => Ui.Run(async () =>
        {
            d.ClearError();
            if (!source.Text.StartsWith("/", StringComparison.Ordinal))
            {
                d.ShowError(L.T("picker.invalid"));
                return;
            }
            var b = Json.O("source", source.Text.Trim(), "name", name.Text.Trim().Length > 0 ? name.Text.Trim() : UPath.Base(source.Text.Trim()), "mountpoint", K.ComboValue(mountpoint),
                "backend", K.ComboValue(backend), "cache_mode", K.ComboValue(cache), "read_only", readOnly.IsChecked == true);
            try
            {
                await Api.Post("/mounts", b, null, 60000);
                d.Accept();
                Reload();
            }
            catch (Exception e) { d.ShowError(e); }
        }), BtnKind.Primary);
        d.ShowModal();
    }

    /// <summary>新建系统级占位（同步根）：源目录、名字（资源管理器里显示，也是默认目录名 %USERPROFILE%\LemuniDrive\名字）</summary>
    private void AddRoot()
    {
        var d = new Dialog(L.T("fp.add"), 560);
        var source = new Field("", "/", mono: true);
        var name = new Field("", L.T("win.mounts.name_ph"));
        var pathField = new Field("", "", mono: true);
        void Suggest()
        {
            var n = name.Text.Trim().Length > 0 ? name.Text.Trim() : "LemuniDrive";
            pathField.Placeholder = IOPath.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), "LemuniDrive", n);
        }
        name.Changed += _ => Suggest();
        Suggest();
        var pick = K.Button(L.T("common.choose"), () =>
        {
            if (RemotePicker.Pick(L.T("picker.choose_folder"), source.Text.Length > 0 ? source.Text : "/", L.T("common.choose")) is { } p)
            {
                source.Text = p;
                if (name.Text.Trim().Length == 0) name.Text = UPath.Base(p);
            }
        });
        var pickLocal = K.Button(L.T("common.choose"), () =>
        {
            if (LocalDialogs.PickFolder(L.T("picker.choose_folder"), null) is { } p) pathField.Text = IOPath.Combine(p, name.Text.Trim().Length > 0 ? name.Text.Trim() : "LemuniDrive");
        });
        d.SetBody(K.Col(0,
            K.Margin(K.Text(L.T("win.fp.add_hint"), 12, TK.Text2, wrap: true), 0, 0, 0, 12),
            K.FormRow(L.T("mounts.col_source"), K.Row(6, K.Grow(source), pick)),
            K.FormRow(L.T("fp.col_name"), name),
            K.FormRow(L.T("fp.col_path"), K.Row(6, K.Grow(pathField), pickLocal), L.T("win.fp.path_info"))));
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.AddButton(L.T("common.create"), () => Ui.Run(async () =>
        {
            d.ClearError();
            try
            {
                var r = await Api.Local.Post("/fp/syncroots", Json.O("name", name.Text.Trim(), "source", source.Text.Trim(), "path", pathField.Text.Trim()), null, 60000);
                try { await SyncRootShell.Register(r); }
                catch (Exception e)
                {
                    SyncRootShell.ShellErrors[r.Str("id")] = e.Message;
                    Log.Error("注册资源管理器同步根失败：" + e.Message);
                }
                d.Accept();
                await SyncRootShell.Reconcile();
                Reload();
            }
            catch (Exception e) { d.ShowError(e); }
        }), BtnKind.Primary);
        d.ShowModal();
    }

    private void RemoveRoot(JObj? r)
    {
        if (r == null) return;
        if (!Dialogs.Confirm(L.T("fp.remove_title", "name", r.Str("name")), L.T("win.fp.remove_detail"), L.T("fp.remove"), danger: true)) return;
        Run(async () =>
        {
            SyncRootShell.Unregister(r.Str("id"));
            await Api.Local.Delete($"/fp/syncroots/{r.Str("id")}");
            await SyncRootShell.Reconcile();
        });
    }
}
