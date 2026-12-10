using System.Diagnostics;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Threading;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 关于页里的「更新」一节：客户端整包升级（docs/desktop.md §10）。检查、下载与验签都在后台服务里做
/// （/api/v1/client/update*：官网与 GitHub 两边都查、Ed25519 验签、核对 SHA-256），这里只显示状态、进度与按钮。
/// 「重启并安装」后后台服务启动替换程序，界面立即退出；安装版静默运行新安装包，免安装版替换程序目录，装好后重新打开。
/// </summary>
internal sealed class UpdateSection
{
    public readonly Border View = new();
    private JObj info = new();
    private bool busy;
    private readonly DispatcherTimer poll = new() { Interval = TimeSpan.FromMilliseconds(600) };

    public UpdateSection()
    {
        poll.Tick += (_, _) => Ui.Run(Refresh);
        AppState.Event += OnEvent;
        View.Unloaded += (_, _) => { poll.Stop(); AppState.Event -= OnEvent; };
        View.Loaded += (_, _) => { AppState.Event -= OnEvent; AppState.Event += OnEvent; };
    }

    private void OnEvent(string type, JObj _)
    {
        if (type is "client.update" or "update.available") Ui.Run(Refresh);
    }

    public async Task Refresh()
    {
        try { Show(await Api.Local.Get("/client/update")); }
        catch { if (info.Count == 0) Show(new JObj()); }
    }

    private void Show(JObj u)
    {
        info = u;
        AppState.NoteUpdate(u);
        var dl = u.ObjOrEmpty("download");
        var state = dl.Str("state", "idle");
        var available = u.Bool("available");
        var canInstall = u.Bool("can_install");

        string line;
        if (u.Str("error").Length > 0 && !available) line = L.T("update.failed_check", "e", u.Str("error"));
        else if (available) line = L.T("about.update_available", "v", u.Str("latest"));
        else if (Fmt.Time(u["checked_at"]) is { } t) line = L.T("about.up_to_date", "t", Fmt.Date(t));
        else line = L.T("about.not_checked");

        var check = K.Button(L.T("about.check"), Check, "refresh", enabled: !busy && state != "downloading");
        Btn? action = null;
        if (available && canInstall)
        {
            if (state == "ready") action = K.Primary(L.T("update.install"), Install, "download");
            else if (state != "downloading") action = K.Primary(L.T("update.download"), Download, "download");
        }
        else if (available)
        {
            var url = u.Str("url").Length > 0 ? u.Str("url") : "https://github.com/LemonITCN/lemuni-drive/releases/latest";
            action = K.Button(L.T("about.download"), () => MainWindow.OpenUrl(url), "download", BtnKind.Primary);
        }
        var rows = new List<UIElement?>();
        // 程序已经换成新版本、后台服务还是旧的：先重启后台服务完成更新（更新只有「关于」这一个入口）
        if (AppState.NeedsRestart)
            rows.Add(K.Row(10, K.Grow(K.Text(L.T("banner.restart"), 12.5, TK.Text, FontWeights.SemiBold)),
                K.Primary(L.T("banner.restart_now"), () => Ui.Run(async () => { await AppHost.RestartDaemon(); await Refresh(); }), "refresh")));
        rows.Add(K.Row(10, K.Grow(K.Text(line, 12.5, TK.Text, available ? FontWeights.SemiBold : null)), check, action));
        if (state == "downloading")
        {
            var total = dl.Long("total");
            var done = dl.Long("done");
            var bar = new ProgressBar { Minimum = 0, Maximum = Math.Max(1, total), Value = done, Height = 4, Width = 300, IsIndeterminate = total <= 0 };
            var text = total > 0 ? Fmt.Bytes(done) + " / " + Fmt.Bytes(total) : Fmt.Bytes(done);
            rows.Add(K.Row(8, K.Muted(L.T("update.downloading", "v", dl.Str("version")), 12), bar, K.Text(text, 11.5, TK.Text2, mono: true),
                K.Button(L.T("common.cancel"), () => Ui.Run(async () => { try { Show(await Api.Local.Delete("/client/update/download")); } catch (Exception e) { Toast.Error(e); } }), height: 22)));
            poll.Start();
        }
        else poll.Stop();
        if (state == "ready" && available && canInstall) rows.Add(K.Muted(L.T("update.ready", "v", dl.Str("version")), 12));
        if (state == "failed" && dl.Str("error").Length > 0) rows.Add(K.Error(L.T("update.download_failed", "e", dl.Str("error"))));
        if (available && !canInstall && u.Str("reason").Length > 0) rows.Add(K.Muted(u.Str("reason"), 12, wrap: true));
        if (u.Obj("last_result") is { } last && !last.Bool("ok"))
            rows.Add(K.Text(L.T("update.last_failed", "v", last.Str("to"), "e", last.Str("message")), 12, TK.Warning, wrap: true));
        if (available && u.Str("notes").Length > 0)
        {
            rows.Add(K.Semi(L.T("update.notes"), 12));
            rows.Add(K.Selectable(u.Str("notes"), 12, TK.Text2, wrap: true));
        }
        rows.Add(K.Row(4, K.Muted(L.T("update.hint"), wrap: true), K.Info(L.T("update.info"))));
        View.Child = K.Col(8, rows.ToArray());
    }

    private void Check() => Ui.Run(async () =>
    {
        busy = true;
        Show(info);
        try { Show(await Api.Local.Post("/client/update", null, null, 60000)); }
        catch (Exception e) { Dialogs.Error(L.T("common.failed"), Errors.Text(e)); }
        finally { busy = false; }
        await Refresh();
    });

    private void Download() => Ui.Run(async () =>
    {
        try { Show(await Api.Local.Post("/client/update/download", null, null, 60000)); }
        catch (Exception e) { Dialogs.Error(L.T("common.failed"), Errors.Text(e)); }
    });

    /// <summary>重启并安装：确认（列出进行中的传输与未上传完的缓存）→ 后台服务启动替换程序 → 界面立即退出</summary>
    private void Install() => Ui.Run(async () =>
    {
        await AppState.RefreshSummary();
        var lines = new List<string> { L.T("update.install_message", "v", info.ObjOrEmpty("download").Str("version")) };
        if (AppState.Running.Count > 0) lines.Add(L.T("quit.pending_tasks", "n", AppState.Running.Count));
        var pending = AppState.Mounts.Sum(m => m.Int("pending_uploads"));
        if (pending > 0) lines.Add(L.T("quit.pending_uploads", "n", pending));
        if (!Dialogs.Confirm(L.T("update.install_title"), string.Join("\n", lines), L.T("update.install"))) return;
        try
        {
            var r = await Api.Local.Post("/client/update/apply", Json.O("pid", Process.GetCurrentProcess().Id), null, 60000);
            if (r.Str("action") == "quit")
            {
                AppState.StopEvents();
                AppHost.Shutdown();
            }
            else if (r.Str("action") == "manual") Dialogs.Error(r.Str("message"), r.Str("command"));
        }
        catch (Exception e)
        {
            Dialogs.Error(L.T("common.failed"), Errors.Text(e));
            await Refresh();
        }
    });
}
