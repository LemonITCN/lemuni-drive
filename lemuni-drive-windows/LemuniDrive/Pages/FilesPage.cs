using System.Diagnostics;
using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 文件浏览（docs/desktop.md §6.2，对照 Web views/files/*）：面包屑、列表 / 图标视图、排序、多选、拖拽上传（文件与文件夹）、
/// 下载到本机、新建文件夹、重命名、复制 / 移动（跨存储自动转任务）、删除进回收站、搜索（/fs/find）、属性（哈希、直链）、分享、预览；
/// 根目录显示存储与远程服务器及其状态（需要重新登录的醒目标记）。
/// </summary>
internal sealed class FilesPage : Page
{
    public override string Id => "files";
    public override string Title => path == "/" ? L.T("side.all_files") : UPath.Base(path);
    public override bool Searchable => true;
    public override string SearchPlaceholder => L.T("files.search_placeholder");

    private string path = "/";
    private string query = "";
    private readonly List<string> back = new(), forward = new();
    private List<JObj> entries = new();
    private JObj quota = new();
    private bool truncated;
    private Table table = null!;
    private readonly WrapPanel grid = new() { Margin = new Thickness(12) };
    private ScrollViewer gridScroll = null!;
    private readonly Flex crumbs = new() { Horizontal = true, Spacing = 2 };
    private readonly TextBlock footerLeft = K.Text("", 11.5, TK.Text2);
    private readonly TextBlock footerRight = K.Text("", 11.5, TK.Text2);
    private readonly Border listHost = new();
    private int generation;

    public string Path => path;

    protected override void Build()
    {
        table = new Table(new[]
        {
            new Column
            {
                Header = L.T("files.col_name"), Width = 0, SortKey = r => r.Str("name").ToLowerInvariant(),
                Cell = r => K.Row(8, EntryIcon(r, 16), K.Grow(K.Text(r.Str("name"), 12.5)), StatusBadge(r)),
            },
            Column.Text(L.T("files.col_modified"), r => r.Bool("is_dir") && r.Str("kind").Length > 0 ? "" : Fmt.Date(r["mod_time"]), 170, r => Fmt.Time(r["mod_time"]) ?? DateTime.MinValue, TK.Text2),
            Column.Text(L.T("files.col_size"), r => r.Bool("is_dir") ? "—" : Fmt.Bytes(r.Long("size", -1)), 100, r => r.Long("size"), TK.Text2, right: true),
            Column.Text(L.T("files.col_kind"), KindText, 120, r => KindText(r), TK.Text2),
        });
        table.SortBy(0);
        table.Activated += Open;
        table.DeleteRequested += Delete;
        table.SelectionChanged += UpdateFooter;
        table.MenuFor = Menu;
        table.List.PreviewKeyDown += OnKey;
        table.OpacityFor = r => r.Str("status") == "disabled" ? 0.5 : 1;
        table.TipFor = r => r.Str("status") is "auth_expired" or "needs_login" ? L.T("files.needs_login") : r.Str("status") == "error" ? L.T("files.status_error") : null;
        gridScroll = K.Scroll(grid);
        gridScroll.PreviewKeyDown += OnKey;
        var crumbBar = K.Box(K.Row(8, K.Grow(crumbs), footerRight), TK.Bg, 0, null, new Thickness(12, 6, 16, 6));
        var footer = K.Box(K.Row(8, footerLeft, K.Spacer()), TK.BgAlt, 0, TK.Border, new Thickness(16, 4, 16, 5), new Thickness(0, 1, 0, 0));
        var g = new Grid { AllowDrop = true, Background = Brushes.Transparent };
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.Children.Add(crumbBar);
        Grid.SetRow(listHost, 1);
        g.Children.Add(listHost);
        Grid.SetRow(footer, 2);
        g.Children.Add(footer);
        g.DragOver += (_, e) =>
        {
            e.Effects = e.Data.GetDataPresent(DataFormats.FileDrop) && path != "/" ? DragDropEffects.Copy : DragDropEffects.None;
            e.Handled = true;
        };
        g.Drop += (_, e) =>
        {
            if (e.Data.GetData(DataFormats.FileDrop) is string[] files && files.Length > 0) Ui.Run(() => StartUpload(files));
        };
        Content.Child = g;
        ApplyViewMode();
        // 经本机写入（别的窗口、挂载、AI）时守护进程发 fs.changed：当前目录或其直接子项变了就静默刷新
        AppState.Event += (type, data) =>
        {
            if (type != "fs.changed" || !IsVisible) return;
            var p = data.Str("path");
            if (p == path || UPath.Parent(p) == path) Ui.Coalesce(this, RefreshQuietly);
        };
    }

    public override IEnumerable<UIElement?> Toolbar() => new UIElement?[]
    {
        K.IconButton("back", L.T("files.back"), GoBack),
        K.IconButton("forward", L.T("files.forward"), GoForward),
        K.IconButton("up", L.T("files.up"), GoUp),
        K.IconButton("refresh", L.T("common.refresh"), Reload),
        K.Gap(6),
        K.IconButton(Prefs.FileView == "icons" ? "list" : "grid", Prefs.FileView == "icons" ? L.T("files.as_list") : L.T("files.as_icons"), ToggleView),
        K.IconButton("new-folder", L.T("files.new_folder") + " (Ctrl+Shift+N)", NewFolder),
        UploadButton(),
    };

    private Btn UploadButton()
    {
        Btn? b = null;
        b = K.ToolButton(L.T("files.upload"), "upload", () => K.ShowMenuBelow(b!, new MenuSpec?[]
        {
            new(L.T("files.upload_files"), () => ChooseUpload(false), "file"),
            new(L.T("files.upload_folder"), () => ChooseUpload(true), "folder"),
        }));
        return b;
    }

    // ---------- 导航 ----------

    public void Navigate(string p, bool record = true)
    {
        EnsureBuilt();
        if (record && p != path)
        {
            back.Add(path);
            forward.Clear();
        }
        path = p;
        query = "";
        MainWindow.Instance?.FilesPathChanged(p);
        MainWindow.Instance?.RefreshToolbar();
        Reload();
    }

    private void GoBack()
    {
        if (back.Count == 0) return;
        forward.Add(path);
        var p = back[back.Count - 1];
        back.RemoveAt(back.Count - 1);
        Navigate(p, false);
    }

    private void GoForward()
    {
        if (forward.Count == 0) return;
        back.Add(path);
        var p = forward[forward.Count - 1];
        forward.RemoveAt(forward.Count - 1);
        Navigate(p, false);
    }

    private void GoUp()
    {
        if (path != "/") Navigate(UPath.Parent(path));
    }

    public override void Search(string q)
    {
        query = q;
        Reload();
    }

    protected override async Task Load()
    {
        var gen = ++generation;
        var p = path;
        var q = query;
        RenderCrumbs();
        List<JObj> list;
        bool more = false;
        if (q.Length == 0)
        {
            list = new List<JObj>();
            string? cursor = null;
            do
            {
                var r = await Api.Get("/fs/list", Api.Q("path", p, "cursor", cursor, "limit", "1000"), 60000);
                if (gen != generation) return;
                list.AddRange(r.ArrOrEmpty("items").Objs());
                cursor = r.Str("next_cursor");
                if (list.Count >= 5000 && cursor.Length > 0)
                {
                    more = true;
                    break;
                }
            } while (!string.IsNullOrEmpty(cursor));
        }
        else
        {
            var pat = q.IndexOfAny(new[] { '*', '?' }) >= 0 ? q : "*" + q + "*";
            var r = await Api.Get("/fs/find", Api.Q("path", p, "name", pat, "limit", "1000"), 120000);
            if (gen != generation) return;
            list = r.ArrOrEmpty("items").Objs().ToList();
        }
        entries = list;
        truncated = more;
        quota = new JObj();
        if (p != "/")
        {
            try { quota = await Api.Get("/quota", Api.Q("path", p)); }
            catch { }
            if (gen != generation) return;
        }
        Show();
    }

    protected override void OnLoadError(Exception e)
    {
        entries = new List<JObj>();
        table.SetEmpty(EmptyState.Error(e, Reload));
        table.SetRows(entries);
        grid.Children.Clear();
        ApplyViewMode();
        UpdateFooter();
    }

    /// <summary>后台静默刷新（上传完成、收到 fs.changed）</summary>
    public void RefreshQuietly()
    {
        if (query.Length == 0) Ui.Run(async () =>
        {
            try
            {
                var r = await Api.Get("/fs/list", Api.Q("path", path, "limit", "1000"), 60000);
                entries = r.ArrOrEmpty("items").Objs().ToList();
                Show();
            }
            catch { }
        });
    }

    private void Show()
    {
        if (path == "/" && entries.Count == 0 && query.Length == 0)
            table.SetEmpty(EmptyState.Make("cloud", L.T("files.no_storages"), L.T("files.no_storages_detail"),
                K.Primary(L.T("storages.add"), () => StoragesPage.AddStorage(StoragesPage.Changed), "add")));
        else if (query.Length > 0) table.SetEmpty(EmptyState.Make("search", L.T("files.no_results")));
        else table.SetEmpty(EmptyState.Make("folder-open", L.T("files.empty_folder"), L.T("win.files.drop_hint")));
        table.SetRows(entries);
        RenderGrid();
        ApplyViewMode();
        UpdateFooter();
    }

    private void RenderCrumbs()
    {
        crumbs.Children.Clear();
        Btn Crumb(string text, string target, bool last)
        {
            var b = new Btn { Padding = new Thickness(6, 3, 6, 3), CornerRadius = new CornerRadius(4), NormalKey = null, Child = K.Text(text, 12.5, last ? TK.Text : TK.Text2, last ? FontWeights.SemiBold : FontWeights.Normal) };
            b.Click += () => Navigate(target);
            return b;
        }
        crumbs.Children.Add(Crumb(L.T("side.all_files"), "/", path == "/"));
        var acc = "";
        var segs = UPath.Segments(path);
        for (var i = 0; i < segs.Count; i++)
        {
            acc += "/" + segs[i];
            crumbs.Children.Add(K.Icon("chevron-right", 9, TK.Text3));
            crumbs.Children.Add(Crumb(segs[i], acc, i == segs.Count - 1));
        }
        if (query.Length > 0)
        {
            crumbs.Children.Add(K.Icon("chevron-right", 9, TK.Text3));
            crumbs.Children.Add(K.Text(L.T("files.search_title", "q", query), 12.5, TK.Text2));
        }
    }

    private void UpdateFooter()
    {
        var sel = table.Selected.Count;
        footerLeft.Text = (sel > 0 ? L.T("files.count_selected", "n", entries.Count, "s", sel) : L.T("files.count", "n", entries.Count)) + (truncated ? " · " + L.T("files.truncated") : "");
        footerRight.Text = quota.Long("total") > 0 ? L.T("files.quota", "used", Fmt.Bytes(quota.Long("used")), "total", Fmt.Bytes(quota.Long("total"))) : "";
    }

    // ---------- 视图 ----------

    private void ToggleView()
    {
        Prefs.FileView = Prefs.FileView == "icons" ? "list" : "icons";
        ApplyViewMode();
        MainWindow.Instance?.RefreshToolbar();
    }

    private void ApplyViewMode()
    {
        var icons = Prefs.FileView == "icons" && entries.Count > 0;
        listHost.Child = null;
        Region.Detach(table);
        Region.Detach(gridScroll);
        listHost.Child = icons ? gridScroll : table;
    }

    private void RenderGrid()
    {
        grid.Children.Clear();
        foreach (var e in entries.OrderBy(x => x.Bool("is_dir") ? 0 : 1).ThenBy(x => x.Str("name"), StringComparer.CurrentCultureIgnoreCase))
        {
            var name = K.Text(e.Str("name"), 12, TK.Text, wrap: true);
            name.TextAlignment = TextAlignment.Center;
            name.MaxHeight = 34;
            name.TextTrimming = TextTrimming.CharacterEllipsis;
            var tile = new Btn { Width = 112, Height = 104, Margin = new Thickness(4), CornerRadius = new CornerRadius(6), NormalKey = null, Padding = new Thickness(6) };
            tile.Child = K.Col(6, K.Center(EntryIcon(e, 40)), name);
            var entry = e;
            tile.DoubleClick += () => Open(entry);
            tile.Click += () =>
            {
                if ((Keyboard.Modifiers & ModifierKeys.Control) == 0) foreach (var t in grid.Children.OfType<Btn>()) t.Active = false;
                tile.Active = !tile.Active || (Keyboard.Modifiers & ModifierKeys.Control) == 0;
                tile.Tag = tile.Active;
            };
            tile.ContextMenu = new ContextMenu();
            tile.ContextMenuOpening += (_, _) =>
            {
                tile.ContextMenu.Items.Clear();
                K.Fill(tile.ContextMenu.Items, Menu(new List<JObj> { entry }));
            };
            K.Tip(tile, e.Str("name"));
            AutomationProperties2.SetName(tile, e.Str("name"));
            grid.Children.Add(tile);
        }
    }

    // ---------- 单元格 ----------

    private static FrameworkElement EntryIcon(JObj e, double size)
    {
        if (e.Str("kind") == "remote") return K.Icon("server", size, TK.Accent);
        if (e.Str("kind") == "storage") return K.Icon("cloud", size, TK.Accent);
        if (e.Bool("is_dir")) return K.Icon("folder", size, TK.Warning);
        return K.Icon(Icons.ForFile(e.Str("name"), false), size, TK.Text2);
    }

    private static FrameworkElement? StatusBadge(JObj e)
    {
        return e.Str("status") switch
        {
            "auth_expired" or "needs_login" => K.Badge(L.T("files.needs_login"), TK.Warning, TK.WarningSoft),
            "error" => K.Badge(L.T("files.status_error"), TK.Danger, TK.DangerSoft),
            "disabled" => K.Badge(L.T("files.status_disabled")),
            _ => e.Bool("pinned") ? K.Icon("pin", 11, TK.Text3) : null,
        };
    }

    private static string KindText(JObj e) => e.Str("kind") switch
    {
        "storage" => L.T("files.kind_storage"),
        "remote" => L.T("files.kind_remote"),
        _ => e.Bool("is_dir") ? L.T("files.kind_folder") : IOPath.GetExtension(e.Str("name")).TrimStart('.').ToUpperInvariant() is { Length: > 0 } ext ? ext : L.T("files.kind_file"),
    };

    private List<JObj> Selection
    {
        get
        {
            if (Prefs.FileView == "icons")
            {
                var names = grid.Children.OfType<Btn>().Where(b => b.Active).Select(b => System.Windows.Automation.AutomationProperties.GetName(b)).ToHashSet();
                return entries.Where(e => names.Contains(e.Str("name"))).ToList();
            }
            return table.Selected;
        }
    }

    // ---------- 操作 ----------

    private void OnKey(object sender, KeyEventArgs e)
    {
        var ctrl = (Keyboard.Modifiers & ModifierKeys.Control) != 0;
        var shift = (Keyboard.Modifiers & ModifierKeys.Shift) != 0;
        var alt = (Keyboard.Modifiers & ModifierKeys.Alt) != 0;
        var key = e.Key == Key.System ? e.SystemKey : e.Key;
        if (key == Key.F2) Rename();
        else if (key == Key.Back || (alt && key == Key.Up)) GoUp();
        else if (alt && key == Key.Left) GoBack();
        else if (alt && key == Key.Right) GoForward();
        else if (ctrl && shift && key == Key.N) NewFolder();
        else if (ctrl && alt && key == Key.C) CopyPath(Selection);
        else if (key == Key.Space && Selection.Count == 1) Preview(Selection[0]);
        else return;
        e.Handled = true;
    }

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
            Navigate(e.Str("path"));
            return;
        }
        Preview(e);
    }

    private IEnumerable<MenuSpec?> Menu(List<JObj> sel)
    {
        if (sel.Count == 0)
            return new MenuSpec?[]
            {
                path == "/" ? null : new(L.T("files.new_folder"), NewFolder, "new-folder", "Ctrl+Shift+N"),
                path == "/" ? null : new(L.T("files.upload_files"), () => ChooseUpload(false), "upload"),
                new(L.T("common.refresh"), Reload, "refresh", "F5"),
            };
        var roots = sel.Where(x => x.Str("kind").Length > 0).ToList();
        if (roots.Count > 0)
        {
            var r = roots[0];
            return new MenuSpec?[]
            {
                new(L.T("files.open"), () => Open(r), "open"),
                r.Str("kind") == "storage" && r.Str("status") is "auth_expired" or "needs_login" ? new MenuSpec(L.T("storages.relogin"), () => StoragesPage.OpenByName(r.Str("name"), true), "key") : null,
                r.Str("kind") == "storage" ? new MenuSpec(L.T("common.edit"), () => StoragesPage.OpenByName(r.Str("name"), false), "edit") : null,
                r.Str("kind") == "storage" ? new MenuSpec(L.T("win.side.manage_in_settings"), () => SettingsWindow.Open("storages"), "settings") : null,
                new(L.T("files.copy_path"), () => CopyPath(roots), "copy"),
            };
        }
        var files = sel;
        var single = files.Count == 1 ? files[0] : null;
        return new MenuSpec?[]
        {
            single != null ? new MenuSpec(L.T("files.open"), () => Open(single), "open", "Enter") : null,
            single != null && !single.Bool("is_dir") ? new MenuSpec(L.T("files.quicklook"), () => Preview(single), "preview", "Space") : null,
            new(L.T("files.download"), () => Download(files), "download"),
            MenuSpec.Sep,
            single != null ? new MenuSpec(L.T("files.rename"), Rename, "rename", "F2") : null,
            new(L.T("files.copy_to"), () => Transfer(files, false), "copy"),
            new(L.T("files.move_to"), () => Transfer(files, true), "move"),
            new(L.T("files.copy_path"), () => CopyPath(files), "link", "Ctrl+Alt+C"),
            MenuSpec.Sep,
            new(L.T("files.share"), () => ShareDialog.Open(files.Select(f => f.Str("path")).ToList()), "share"),
            single != null ? new MenuSpec(L.T("files.get_info"), () => InfoDialog.Open(single), "info") : null,
            MenuSpec.Sep,
            new(L.T("files.delete"), () => Delete(files), "delete", "Delete", Danger: true),
        };
    }

    private void NewFolder()
    {
        if (path == "/") return;
        var name = Dialogs.Prompt(L.T("files.new_folder"), "", L.T("files.untitled_folder"), L.T("common.create"));
        if (name == null || !UPath.ValidName(name)) return;
        Run(() => Api.Post("/fs/mkdir", Json.O("path", UPath.Join(path, name))));
    }

    private void Rename()
    {
        var sel = Selection;
        if (sel.Count != 1 || sel[0].Str("kind").Length > 0) return;
        var e = sel[0];
        var name = Dialogs.Prompt(L.T("files.rename"), "", e.Str("name"), L.T("common.save"));
        if (name == null || name == e.Str("name") || !UPath.ValidName(name)) return;
        Run(() => Api.Post("/fs/rename", Json.O("path", e.Str("path"), "new_name", name)));
    }

    private void Delete(List<JObj> items)
    {
        var list = items.Where(x => x.Str("kind").Length == 0).ToList();
        if (list.Count == 0) return;
        var title = list.Count == 1 ? L.T("files.delete_one", "name", list[0].Str("name")) : L.T("files.delete_many", "n", list.Count);
        if (!Dialogs.Confirm(title, L.T("files.delete_detail"), L.T("files.delete"), danger: true)) return;
        Run(async () =>
        {
            foreach (var e in list) await Api.Post("/fs/delete", Json.O("path", e.Str("path")), null, 120000);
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
        var list = items.Where(x => x.Str("kind").Length == 0).ToList();
        if (list.Count == 0) return;
        var dir = RemotePicker.Pick(move ? L.T("files.move_to") : L.T("files.copy_to"), path, move ? L.T("files.move") : L.T("files.copy"));
        if (dir == null) return;
        Ui.Run(async () =>
        {
            var tasks = 0;
            foreach (var e in list)
            {
                var body = Json.O("src", e.Str("path"), "dst", UPath.Join(dir, e.Str("name")), "conflict", "error");
                try
                {
                    var r = await Api.Post(move ? "/fs/move" : "/fs/copy", body, null, 120000);
                    if (r.Has("task") && r["task"] != null) tasks++;
                }
                catch (ApiError err) when (err.Code == "exists" || err.Status == 409)
                {
                    var i = Dialogs.Choose(L.T("files.exists_title", "name", e.Str("name")), L.T("files.exists_detail"), L.T("files.keep_both"), L.T("files.replace"));
                    if (i < 0) continue;
                    body["conflict"] = i == 0 ? "rename" : "overwrite";
                    try
                    {
                        var r = await Api.Post(move ? "/fs/move" : "/fs/copy", body, null, 120000);
                        if (r.Has("task") && r["task"] != null) tasks++;
                    }
                    catch (Exception ex) { Dialogs.Error(L.T("common.failed"), Errors.Text(ex)); }
                }
                catch (Exception ex)
                {
                    Dialogs.Error(L.T("common.failed"), Errors.Text(ex));
                    break;
                }
            }
            if (tasks > 0) Toast.Info(L.T("files.became_task", "n", tasks));
            await ReloadAsync();
        });
    }

    /// <summary>下载到本机：本机模式用 download 传输任务（界面关掉也会继续）；管理服务器时任务会在服务器上运行，改为界面里流式下载</summary>
    private void Download(List<JObj> items)
    {
        var list = items.Where(x => x.Str("kind").Length == 0).ToList();
        if (list.Count == 0) return;
        var dir = LocalDialogs.PickFolder(L.T("files.download_here"), Environment.GetFolderPath(Environment.SpecialFolder.UserProfile) + "\\Downloads");
        if (dir == null) return;
        Ui.Run(async () =>
        {
            foreach (var e in list)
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
            Toast.Info(L.T("files.download_started", "n", list.Count));
        });
    }

    private void ChooseUpload(bool folders)
    {
        if (path == "/")
        {
            Toast.Info(L.T("files.pick_storage_first"));
            return;
        }
        var picked = folders ? LocalDialogs.PickFolder(L.T("files.upload_folder"), null) is { } d ? new[] { d } : null : LocalDialogs.PickFiles(L.T("files.upload_files"));
        if (picked == null || picked.Length == 0) return;
        Ui.Run(() => StartUpload(picked));
    }

    /// <summary>上传前检查重名（只看当前目录已有的条目）：替换 / 保留两者 / 取消。本机模式交给守护进程的 upload 任务。</summary>
    private async Task StartUpload(string[] locals)
    {
        if (path == "/")
        {
            Toast.Info(L.T("files.pick_storage_first"));
            return;
        }
        var dir = path;
        var conflict = "error";
        var names = entries.Select(x => x.Str("name")).ToHashSet(StringComparer.OrdinalIgnoreCase);
        var dup = locals.Where(l => names.Contains(IOPath.GetFileName(l.TrimEnd('\\')))).ToList();
        if (dup.Count > 0)
        {
            var i = Dialogs.Choose(L.T("files.exists_title", "name", IOPath.GetFileName(dup[0].TrimEnd('\\'))),
                dup.Count > 1 ? L.T("files.exists_many", "n", dup.Count) : L.T("files.exists_detail"), L.T("files.keep_both"), L.T("files.replace"));
            if (i < 0) return;
            conflict = i == 0 ? "rename" : "overwrite";
        }
        if (AppState.IsManaging) LocalTransfers.Upload(locals, dir, conflict, Api, RefreshQuietly);
        else
        {
            foreach (var l in locals)
            {
                try { await Api.Post("/tasks", Json.O("kind", "upload", "src", l, "dst", UPath.Join(dir, IOPath.GetFileName(l.TrimEnd('\\'))), "conflict", conflict)); }
                catch (Exception e)
                {
                    Dialogs.Error(L.T("common.failed"), Errors.Text(e));
                    return;
                }
            }
        }
        Toast.Info(L.T("files.upload_started", "n", locals.Length));
    }

    // ---------- 预览 ----------

    private static readonly HashSet<string> TextExt = new(StringComparer.OrdinalIgnoreCase)
    {
        ".txt", ".md", ".log", ".csv", ".json", ".yaml", ".yml", ".toml", ".xml", ".ini", ".conf", ".go", ".cs", ".js", ".ts", ".py", ".rs", ".swift",
        ".java", ".c", ".cpp", ".h", ".sh", ".ps1", ".html", ".css", ".sql", ".env", ".gitignore",
    };

    private static readonly HashSet<string> ImageExt = new(StringComparer.OrdinalIgnoreCase) { ".png", ".jpg", ".jpeg", ".gif", ".bmp", ".tif", ".tiff", ".ico" };

    /// <summary>预览：图片与文本用内置查看器，其他类型下载到临时目录后用系统默认程序打开</summary>
    public void Preview(JObj e)
    {
        if (e.Bool("is_dir")) return;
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
}
