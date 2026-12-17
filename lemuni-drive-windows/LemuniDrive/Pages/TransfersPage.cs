using System.Windows;
using System.Windows.Controls;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>传输（Web views/TransfersView.vue）：进行中 / 已完成 / 失败分组，速度、剩余时间，取消、重试、打开所在位置</summary>
internal sealed class TransfersPage : Page
{
    public override string Id => "transfers";
    public override string Title => L.T("nav.transfers");

    private string tab = "active";
    private List<JObj> tasks = new();
    private Table table = null!;
    private Segmented seg = null!;

    protected override void Build()
    {
        table = new Table(new[]
        {
            new Column
            {
                Header = L.T("transfers.col_task"), SortKey = r => TaskTitle(r),
                Cell = r => K.Row(8, K.Icon(KindIcon(r), 15, TK.Text2), K.Grow(K.Col(1, K.Text(TaskTitle(r), 12.5), K.Text(Sub(r), 11, TK.Text3)))),
            },
            new Column
            {
                Header = L.T("transfers.col_dest"), Width = 210, SortKey = r => Destination(r),
                Cell = r =>
                {
                    var t = K.Text(Destination(r), 12, TK.Text2);
                    if (Destination(r).Length > 0) K.Tip(t, Destination(r));
                    return t;
                },
            },
            new Column { Header = L.T("transfers.col_progress"), Width = 190, Cell = ProgressCell, SortKey = r => Pct(r) },
            Column.Text(L.T("transfers.col_speed"), r => r.Str("state") == "running" ? Fmt.Speed(r.Num("speed")) : "", 110, r => r.Num("speed"), TK.Text2),
            new Column { Header = L.T("transfers.col_state"), Width = 110, Cell = StateCell, SortKey = r => r.Str("state") },
            Column.Text(L.T("transfers.col_time"), r => Fmt.Date(r["finished"] ?? r["created"]), 150, r => Fmt.Time(r["finished"] ?? r["created"]) ?? DateTime.MinValue, TK.Text2),
        });
        table.RowHeight = 42;
        table.MenuFor = Menu;
        seg = new Segmented(new[] { ("active", L.T("transfers.active")), ("done", L.T("transfers.done")), ("failed", L.T("transfers.failed")) }, tab);
        seg.Changed += v =>
        {
            tab = v;
            Show();
        };
        var head = K.Margin(K.Row(8, seg, K.Spacer()), 16, 10, 16, 8);
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        g.Children.Add(head);
        Grid.SetRow(table, 1);
        g.Children.Add(table);
        Content.Child = g;
        AppState.Event += (type, data) =>
        {
            if (!type.StartsWith("task.", StringComparison.Ordinal)) return;
            if (type == "task.progress")
            {
                var t = tasks.FirstOrDefault(x => x.Str("id") == data.Str("id"));
                if (t != null) foreach (var kv in data) t[kv.Key] = kv.Value;
                else
                {
                    Ui.Coalesce(this, Reload);
                    return;
                }
                Ui.Coalesce(this, Show);
            }
            else Ui.Coalesce(this, Reload);
        };
        LocalTransfers.Changed.Watch(this, () => Ui.Coalesce(this, Show));
    }

    public override IEnumerable<UIElement?> Toolbar() => new UIElement?[]
    {
        LocalTransfers.Jobs.Count > 0 ? K.ToolButton(L.T("transfers.clear_local"), "delete", LocalTransfers.ClearFinished) : null,
        K.IconButton("refresh", L.T("common.refresh"), Reload),
    };

    protected override async Task Load()
    {
        tasks = await Api.Local.Items("/tasks", Api.Q("limit", "300"));
        Show();
    }

    private void Show()
    {
        var all = LocalTransfers.Jobs.Select(j => j.ToTask()).Concat(tasks).ToList();
        var rows = tab switch
        {
            "active" => all.Where(t => t.Str("state") is "running" or "queued").ToList(),
            "done" => all.Where(t => t.Str("state") is "done").ToList(),
            _ => all.Where(t => t.Str("state") is "failed" or "canceled").ToList(),
        };
        table.SetEmpty(EmptyState.Make("transfers", L.T("transfers.empty_" + tab)));
        table.SetRows(rows);
    }

    public static string TaskTitle(JObj t)
    {
        var spec = t.ObjOrEmpty("spec");
        var name = UPath.Base(spec.Str("src").Replace('\\', '/'));
        var dst = spec.Str("dst");
        return spec.Str("kind") switch
        {
            "copy" => L.T("task.copy", "name", name, "dst", dst),
            "move" => L.T("task.move", "name", name, "dst", dst),
            "upload" => L.T("task.upload", "name", name),
            "download" => L.T("task.download", "name", name),
            "delete" => L.T("task.delete", "name", name),
            "sync" => L.T("task.sync", "name", name, "dst", dst),
            "fetch_url" => L.T("task.fetch", "name", UPath.Base(dst)),
            "share_save" => L.T("task.share_save", "dst", dst.Length > 0 ? dst : spec.Str("target")),
            _ => spec.Str("kind") + " " + name,
        };
    }

    /// <summary>目标所在的存储与目录（下载是本机目录；删除没有目标）。</summary>
    public static string Destination(JObj t)
    {
        var spec = t.ObjOrEmpty("spec");
        var dst = spec.Str("dst");
        switch (spec.Str("kind"))
        {
            case "delete": return "";
            case "download":
                var i = dst.TrimEnd('\\', '/').LastIndexOfAny(new[] { '\\', '/' });
                return i > 0 ? dst.Substring(0, i) : dst;
            case "upload" when t.Bool("local"): break; // 界面里的上传记的就是目录
            case "sync": break;
            case "share_save":
                if (dst.Length == 0) dst = spec.Str("target");
                break;
            default:
                dst = UPath.Parent(dst);
                break;
        }
        return string.Join(" / ", UPath.Segments(dst));
    }

    private static string KindIcon(JObj t) => t.ObjOrEmpty("spec").Str("kind") switch
    {
        "upload" => "upload",
        "download" or "fetch_url" => "download",
        "delete" => "delete",
        "move" => "move",
        "sync" => "sync",
        "share_save" => "link",
        _ => "copy",
    };

    private static string Sub(JObj t)
    {
        var parts = new List<string>();
        if (t.Long("files_total") > 1) parts.Add(L.T("transfers.files", "d", t.Long("files_done"), "n", t.Long("files_total")));
        var total = t.Long("bytes_total");
        if (total > 0) parts.Add(Fmt.Bytes(t.Long("bytes_done")) + " / " + Fmt.Bytes(total));
        if (t.Str("error").Length > 0) parts.Add(t.Str("error"));
        return string.Join(" · ", parts);
    }

    private static double Pct(JObj t)
    {
        var total = t.Long("bytes_total");
        if (t.Str("state") == "done") return 100;
        return total > 0 ? 100.0 * t.Long("bytes_done") / total : 0;
    }

    private static UIElement ProgressCell(JObj t)
    {
        var bar = new ProgressBar { Minimum = 0, Maximum = 100, Value = Pct(t), Height = 4, IsIndeterminate = t.Str("state") == "running" && t.Long("bytes_total") <= 0 };
        if (t.Str("state") is "failed") bar.SetResourceReference(Control.ForegroundProperty, TK.Danger);
        var eta = "";
        var speed = t.Num("speed");
        var left = t.Long("bytes_total") - t.Long("bytes_done");
        if (t.Str("state") == "running" && speed > 0 && left > 0) eta = L.T("transfers.eta", "t", Fmt.Duration(left / speed));
        return K.Col(3, bar, K.Text(eta.Length > 0 ? $"{Pct(t):0}% · {eta}" : $"{Pct(t):0}%", 11, TK.Text3));
    }

    private static UIElement StateCell(JObj t)
    {
        var s = t.Str("state");
        var (fg, bg) = s switch
        {
            "running" => (TK.Accent, TK.AccentSoft),
            "done" => (TK.Success, TK.SuccessSoft),
            "failed" => (TK.Danger, TK.DangerSoft),
            _ => (TK.Text2, TK.Hover),
        };
        var b = K.Badge(L.T("task.state." + s), fg, bg);
        b.HorizontalAlignment = HorizontalAlignment.Left;
        if (t.Str("error").Length > 0) K.Tip(b, t.Str("error"));
        return b;
    }

    private IEnumerable<MenuSpec?> Menu(List<JObj> sel)
    {
        if (sel.Count == 0) return Array.Empty<MenuSpec?>();
        var t = sel[0];
        var spec = t.ObjOrEmpty("spec");
        var local = t.Bool("local");
        var running = sel.Where(x => x.Str("state") is "running" or "queued").ToList();
        var failed = sel.Where(x => x.Str("state") is "failed" or "canceled" && !x.Bool("local")).ToList();
        var localPath = spec.Str("kind") == "download" ? spec.Str("dst") : spec.Str("kind") == "upload" ? spec.Str("src") : "";
        var remote = spec.Str("kind") == "upload" ? spec.Str("dst") : spec.Str("kind") is "download" or "delete" ? spec.Str("src") : spec.Str("dst");
        return new MenuSpec?[]
        {
            running.Count > 0 ? new MenuSpec(L.T("transfers.cancel"), () => Run(async () =>
            {
                foreach (var x in running)
                {
                    if (x.Bool("local")) LocalTransfers.Cancel(x.Str("id"));
                    else await Api.Local.Post("/tasks/" + Api.Encode(x.Str("id")) + "/cancel");
                }
            }), "cancel") : null,
            failed.Count > 0 ? new MenuSpec(L.T("transfers.retry"), () => Run(async () =>
            {
                foreach (var x in failed) await Api.Local.Post("/tasks/" + Api.Encode(x.Str("id")) + "/retry");
            }), "retry") : null,
            MenuSpec.Sep,
            localPath.Length > 0 ? new MenuSpec(L.T("transfers.reveal"), () => MainWindow.Reveal(localPath), "folder-open") : null,
            !local && remote.StartsWith("/", StringComparison.Ordinal) ? new MenuSpec(L.T("files.show_in_folder"), () => MainWindow.Instance?.Navigate("files", UPath.Parent(remote)), "folder") : null,
            t.Str("error").Length > 0 ? new MenuSpec(L.T("audit.copy_detail"), () => Clipboard2.SetText(t.Str("error")), "copy") : null,
        };
    }
}

/// <summary>回收站（Web views/TrashView.vue）：按存储筛选，还原（冲突策略）、永久删除、到期时间</summary>
internal sealed class TrashPage : Page
{
    public override string Id => "trash";
    public override string Title => L.T("nav.trash");

    private string storage = "";
    private Table table = null!;
    private readonly Border filterHost = new();

    protected override void Build()
    {
        table = new Table(new[]
        {
            new Column
            {
                Header = L.T("files.col_name"), SortKey = r => UPath.Base(r.Str("path")).ToLowerInvariant(),
                Cell = r => K.Row(8, K.Icon(Icons.ForFile(r.Str("path"), r.Bool("is_dir")), 15, r.Bool("is_dir") ? TK.Warning : TK.Text2), K.Grow(K.Text(UPath.Base(r.Str("path")), 12.5))),
            },
            Column.Text(L.T("trash.col_origin"), r => UPath.Parent(r.Str("path")), 0, null, TK.Text2),
            Column.Text(L.T("files.col_size"), r => r.Bool("is_dir") ? "—" : Fmt.Bytes(r.Long("size", -1)), 90, r => r.Long("size"), TK.Text2, right: true),
            Column.Text(L.T("trash.col_deleted"), r => Fmt.Date(r["deleted_at"]), 140, r => Fmt.Time(r["deleted_at"]) ?? DateTime.MinValue, TK.Text2),
            Column.Text(L.T("trash.col_by"), r => r.Str("deleted_by"), 100, null, TK.Text2),
            Column.Text(L.T("trash.col_expires"), r => Fmt.Date(r["expires_at"]), 140, r => Fmt.Time(r["expires_at"]) ?? DateTime.MinValue, TK.Text2),
        });
        table.SortBy(3);
        table.SortBy(3);
        table.MenuFor = sel => sel.Count == 0 ? Array.Empty<MenuSpec?>() : new MenuSpec?[]
        {
            new(L.T("trash.restore"), () => Restore(sel), "retry"),
            MenuSpec.Sep,
            new(L.T("trash.purge"), () => Purge(sel), "delete", Danger: true),
        };
        table.DeleteRequested += Purge;
        table.SetEmpty(EmptyState.Make("trash", L.T("trash.empty")));
        var head = K.Margin(K.Row(8, K.Muted(L.T("trash.storage")), filterHost, K.Info(L.T("trash.info")), K.Spacer()), 16, 10, 16, 8);
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        g.Children.Add(head);
        Grid.SetRow(table, 1);
        g.Children.Add(table);
        Content.Child = g;
    }

    public override IEnumerable<UIElement?> Toolbar() => new UIElement?[]
    {
        K.ToolButton(L.T("trash.restore"), "retry", () => Restore(table.Selected)),
        K.ToolButton(L.T("trash.purge"), "delete", () => Purge(table.Selected)),
        K.IconButton("refresh", L.T("common.refresh"), Reload),
    };

    protected override async Task Load()
    {
        var storages = new List<JObj>();
        try { storages = await Api.Items("/storages"); }
        catch { }
        var opts = new List<(string, string)> { ("", L.T("trash.all_storages")) };
        opts.AddRange(storages.Select(s => (s.Str("name"), s.Str("name"))));
        filterHost.Child = K.Combo(opts, storage, v =>
        {
            storage = v;
            Reload();
        }, 160);
        var items = await Api.Items("/trash", Api.Q("storage", storage.Length == 0 ? null : storage, "limit", "1000"));
        table.SetRows(items);
    }

    private void Restore(List<JObj> sel)
    {
        if (sel.Count == 0) return;
        Run(async () =>
        {
            foreach (var t in sel)
            {
                try { await Api.Post("/trash/" + Api.Encode(t.Str("id")) + "/restore", Json.O("conflict", "error"), null, 120000); }
                catch (ApiError e) when (e.Status == 409 || e.Code == "exists")
                {
                    var i = Dialogs.Choose(L.T("files.exists_title", "name", UPath.Base(t.Str("path"))), L.T("trash.exists_detail"), L.T("trash.restore_as"), L.T("trash.restore_overwrite"));
                    if (i < 0) continue;
                    await Api.Post("/trash/" + Api.Encode(t.Str("id")) + "/restore", Json.O("conflict", i == 0 ? "rename" : "overwrite"), null, 120000);
                }
            }
        });
    }

    private void Purge(List<JObj> sel)
    {
        if (sel.Count == 0) return;
        if (!Dialogs.Confirm(L.T("trash.purge_title", "n", sel.Count), L.T("trash.purge_detail"), L.T("trash.purge"), danger: true)) return;
        Run(async () =>
        {
            foreach (var t in sel) await Api.Delete("/trash/" + Api.Encode(t.Str("id")));
        });
    }
}
