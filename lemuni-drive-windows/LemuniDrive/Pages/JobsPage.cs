using System.Globalization;
using System.Windows;
using System.Windows.Controls;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>定时任务（Web views/JobsView.vue）：copy / sync / backup / upload 四类，cron 或间隔，过滤条件，运行记录</summary>
internal sealed class JobsPage : Page
{
    public override string Id => "jobs";
    public override string Title => L.T("nav.jobs");

    private Table table = null!;

    protected override void Build()
    {
        table = new Table(new[]
        {
            new Column
            {
                Header = L.T("jobs.col_name"), SortKey = r => r.Str("name"),
                Cell = r => K.Row(8, ToggleFor(r), K.Grow(K.Text(r.Str("name"), 12.5))),
            },
            Column.Text(L.T("jobs.col_kind"), r => L.T("jobs.kind." + r.Str("kind")), 80, null, TK.Text2),
            Column.Text(L.T("jobs.col_route"), r => r.Str("src") + "  →  " + r.Str("dst"), 0, null, TK.Text2),
            Column.Text(L.T("jobs.col_schedule"), Schedule, 130, null, TK.Text2),
            new Column
            {
                Header = L.T("jobs.col_last"), Width = 150, SortKey = r => Fmt.Time(r["last_run"]) ?? DateTime.MinValue,
                Cell = r => K.Row(6, r.Str("last_state").Length > 0 ? K.Dot(r.Str("last_state") is "done" or "ok" or "success" ? Theme.Success : r.Str("last_state") == "running" ? Theme.Accent : Theme.Danger) : null,
                    K.Text(Fmt.Date(r["last_run"]), 12, TK.Text2)),
            },
            Column.Text(L.T("jobs.col_next"), r => r.Bool("enabled") ? Fmt.Date(r["next_run"]) : "—", 140, r => Fmt.Time(r["next_run"]) ?? DateTime.MaxValue, TK.Text2),
        });
        table.Activated += j => JobEditor.Open(j, Reload);
        table.DeleteRequested += sel => Delete(sel.FirstOrDefault());
        table.MenuFor = sel => sel.Count == 0 ? new MenuSpec?[] { new(L.T("jobs.add"), () => JobEditor.Open(null, Reload), "add") } : new MenuSpec?[]
        {
            new(L.T("jobs.run"), () => Run(() => Api.Post($"/jobs/{sel[0].Long("id")}/run")), "play"),
            new(L.T("common.edit"), () => JobEditor.Open(sel[0], Reload), "edit"),
            new(L.T("jobs.runs"), () => JobRuns.Open(sel[0]), "history"),
            MenuSpec.Sep,
            new(L.T("common.delete"), () => Delete(sel[0]), "delete", Danger: true),
        };
        table.SetEmpty(EmptyState.Make("jobs", L.T("jobs.empty"), L.T("jobs.empty_detail"), K.Primary(L.T("jobs.add"), () => JobEditor.Open(null, Reload), "add")));
        Content.Child = table;
    }

    private FrameworkElement ToggleFor(JObj j)
    {
        var t = new ToggleSwitch(j.Bool("enabled"));
        K.Tip(t, L.T("jobs.enabled"));
        t.Changed += on => Run(() => Api.Patch($"/jobs/{j.Long("id")}", Json.O("enabled", on)));
        return t;
    }

    public static string Schedule(JObj j)
    {
        if (j.Str("cron").Length > 0) return "cron " + j.Str("cron");
        var s = j.Long("interval");
        if (s <= 0) return "—";
        if (s % 3600 == 0) return L.T("jobs.every_hours", "n", s / 3600);
        return L.T("jobs.every_minutes", "n", Math.Max(1, s / 60));
    }

    public override IEnumerable<UIElement?> Toolbar() => new UIElement?[]
    {
        K.ToolButton(L.T("jobs.add"), "add", () => JobEditor.Open(null, Reload)),
        K.IconButton("refresh", L.T("common.refresh"), Reload),
    };

    protected override async Task Load() => table.SetRows(await Api.Items("/jobs"));

    private void Delete(JObj? j)
    {
        if (j == null) return;
        if (!Dialogs.Confirm(L.T("jobs.delete_title", "name", j.Str("name")), "", L.T("common.delete"), danger: true)) return;
        Run(() => Api.Delete($"/jobs/{j.Long("id")}"));
    }
}

/// <summary>新建 / 编辑定时任务</summary>
internal static class JobEditor
{
    public static void Open(JObj? job, Action saved)
    {
        var d = new Dialog(job == null ? L.T("jobs.add") : L.T("jobs.edit"), 600);
        var name = new Field(job?.Str("name") ?? "");
        var kind = K.Combo(new[] { ("copy", L.T("jobs.kind.copy")), ("sync", L.T("jobs.kind.sync")), ("backup", L.T("jobs.kind.backup")), ("upload", L.T("jobs.kind.upload")) }, job?.Str("kind") ?? "copy");
        var src = new Field(job?.Str("src") ?? "", "", mono: true);
        var dst = new Field(job?.Str("dst") ?? "", "", mono: true);
        var mode = new Segmented(new[] { ("interval", L.T("jobs.mode_interval")), ("cron", L.T("jobs.mode_cron")) }, job != null && job.Str("cron").Length > 0 ? "cron" : "interval");
        var secs = job?.Long("interval") ?? 86400;
        var unit = secs > 0 && secs % 86400 == 0 ? 86400 : secs > 0 && secs % 3600 == 0 ? 3600 : 60;
        var interval = new Field(secs > 0 ? (secs / unit).ToString(CultureInfo.InvariantCulture) : "1") { Width = 70 };
        var intervalUnit = K.Combo(new[] { ("60", L.T("jobs.unit_minutes")), ("3600", L.T("jobs.unit_hours")), ("86400", L.T("jobs.unit_days")) }, unit.ToString(CultureInfo.InvariantCulture), null, 90);
        var cron = new Field(job?.Str("cron") ?? "0 2 * * *", "0 2 * * *", mono: true);
        var include = new Field(string.Join(", ", job?.Strs("include") ?? new List<string>()), "*.jpg, *.png");
        var exclude = new Field(string.Join(", ", job?.Strs("exclude") ?? new List<string>()), "*.tmp");
        var conflict = K.Combo(new[] { ("skip", L.T("conflict.skip")), ("overwrite", L.T("conflict.overwrite")), ("rename", L.T("conflict.rename")), ("error", L.T("conflict.error")) }, job?.Str("conflict", "skip") ?? "skip");
        var mirror = K.Check(L.T("jobs.mirror"), job?.Bool("mirror") ?? false);
        var keepCount = new Field((job?.Long("keep_count") ?? 7).ToString(CultureInfo.InvariantCulture)) { Width = 60 };
        var keepDays = new Field((job?.Long("keep_days") ?? 0).ToString(CultureInfo.InvariantCulture)) { Width = 60 };
        var deleteSource = K.Check(L.T("jobs.delete_source"), job?.Bool("delete_source") ?? false);
        var enabled = K.Check(L.T("jobs.enabled"), job?.Bool("enabled") ?? true);

        Btn PickBtn(Field f) => K.Button(L.T("common.choose"), () =>
        {
            if (f == src && K.ComboValue(kind) == "upload")
            {
                if (LocalDialogs.PickFolder(L.T("picker.choose_folder"), f.Text) is { } local) f.Text = local;
                return;
            }
            if (RemotePicker.Pick(L.T("picker.choose_folder"), f.Text.StartsWith("/", StringComparison.Ordinal) ? f.Text : "/", L.T("common.choose")) is { } p) f.Text = p;
        });
        var srcRow = K.FormRow(L.T("jobs.src"), K.Row(6, K.Grow(src), PickBtn(src)));
        var mirrorRow = K.FormRow("", mirror);
        var keepRow = K.FormRow(L.T("jobs.keep"), K.Row(6, K.Muted(L.T("jobs.keep_count")), keepCount, K.Muted(L.T("jobs.keep_days")), keepDays));
        var delRow = K.FormRow("", deleteSource);
        var intervalRow = K.FormRow("", K.Row(6, interval, intervalUnit));
        var cronRow = K.FormRow("", K.Row(6, K.Grow(cron), K.Info(L.T("jobs.cron_info"))));
        void Update()
        {
            var k = K.ComboValue(kind);
            mirrorRow.Visibility = k == "sync" ? Visibility.Visible : Visibility.Collapsed;
            keepRow.Visibility = k == "backup" ? Visibility.Visible : Visibility.Collapsed;
            delRow.Visibility = k == "upload" ? Visibility.Visible : Visibility.Collapsed;
            src.Placeholder = k == "upload" ? L.T("jobs.src_local_ph") : "/";
            intervalRow.Visibility = mode.Value == "interval" ? Visibility.Visible : Visibility.Collapsed;
            cronRow.Visibility = mode.Value == "cron" ? Visibility.Visible : Visibility.Collapsed;
        }
        kind.SelectionChanged += (_, _) => Update();
        mode.Changed += _ => Update();
        d.SetBody(K.Col(0,
            K.FormRow(L.T("jobs.col_name"), name),
            K.FormRow(L.T("jobs.col_kind"), K.Row(6, kind, K.Info(L.T("jobs.kind_info")))),
            srcRow,
            K.FormRow(L.T("jobs.dst"), K.Row(6, K.Grow(dst), PickBtn(dst))),
            K.FormRow(L.T("jobs.col_schedule"), K.Left(mode)), intervalRow, cronRow,
            K.FormRow(L.T("jobs.include"), include), K.FormRow(L.T("jobs.exclude"), exclude),
            K.FormRow(L.T("jobs.conflict"), K.Left(conflict)), mirrorRow, keepRow, delRow, K.FormRow("", enabled)), scroll: true);
        Update();
        List<string> Split(string s) => s.Split(',').Select(x => x.Trim()).Where(x => x.Length > 0).ToList();
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.AddButton(L.T("common.save"), () => Ui.Run(async () =>
        {
            d.ClearError();
            if (name.Text.Trim().Length == 0 || src.Text.Trim().Length == 0 || dst.Text.Trim().Length == 0)
            {
                d.ShowError(L.T("jobs.required"));
                return;
            }
            var b = Json.O("name", name.Text.Trim(), "kind", K.ComboValue(kind), "src", src.Text.Trim(), "dst", dst.Text.Trim(),
                "include", Json.A(Split(include.Text)), "exclude", Json.A(Split(exclude.Text)), "conflict", K.ComboValue(conflict), "enabled", enabled.IsChecked == true);
            if (mode.Value == "cron")
            {
                b["cron"] = cron.Text.Trim();
            }
            else
            {
                if (!int.TryParse(interval.Text.Trim(), out var n) || n <= 0)
                {
                    d.ShowError(L.T("jobs.bad_interval"));
                    return;
                }
                b["interval"] = (long)n * int.Parse(K.ComboValue(intervalUnit), CultureInfo.InvariantCulture);
                b["cron"] = "";
            }
            switch (K.ComboValue(kind))
            {
                case "sync": b["mirror"] = mirror.IsChecked == true; break;
                case "backup":
                    b["keep_count"] = int.TryParse(keepCount.Text, out var kc) ? kc : 0;
                    b["keep_days"] = int.TryParse(keepDays.Text, out var kd) ? kd : 0;
                    break;
                case "upload": b["delete_source"] = deleteSource.IsChecked == true; break;
            }
            try
            {
                if (job != null) await AppState.Api.Patch($"/jobs/{job.Long("id")}", b);
                else await AppState.Api.Post("/jobs", b);
                d.Accept();
                saved();
            }
            catch (Exception e) { d.ShowError(e); }
        }), BtnKind.Primary);
        d.ShowModal();
    }
}

/// <summary>定时任务的运行记录</summary>
internal static class JobRuns
{
    public static void Open(JObj job)
    {
        var d = new Dialog(L.T("jobs.runs_title", "name", job.Str("name")), 720, 480, resizable: true);
        var table = new Table(new[]
        {
            Column.Text(L.T("jobs.run_started"), r => Fmt.Date(r["started"]), 160),
            new Column { Header = L.T("transfers.col_state"), Width = 100, Cell = r => K.Left(K.Badge(L.T("task.state." + r.Str("state")))) },
            Column.Text(L.T("jobs.run_files"), r => r.Long("files").ToString(CultureInfo.InvariantCulture), 80, null, TK.Text2),
            Column.Text(L.T("files.col_size"), r => Fmt.Bytes(r.Long("bytes")), 90, null, TK.Text2),
            Column.Text(L.T("jobs.run_error"), r => r.Str("error"), 0, null, TK.Danger),
        });
        table.SetEmpty(EmptyState.Make("history", L.T("jobs.runs")));
        d.SetBody(table);
        d.AddButton(L.T("common.close"), d.Accept, BtnKind.Primary);
        d.Loaded += (_, _) => Ui.Run(async () =>
        {
            try { table.SetRows(await AppState.Api.Items($"/jobs/{job.Long("id")}/runs", Api.Q("limit", "50"))); }
            catch (Exception e) { table.SetEmpty(EmptyState.Make("error", L.T("common.load_failed"), Errors.Text(e))); }
        });
        d.ShowModal();
    }
}
