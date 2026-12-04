using System.Windows;
using System.Windows.Controls;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>启动结果：进入主界面，或整窗说明（不进入主界面）</summary>
internal sealed class BootResult
{
    public bool Ready;
    /// <summary>unresponsive / stopped / failed / nocore / upgrade_client / upgrade_daemon</summary>
    public string Kind = "";
    public string Message = "";
    public string Detail = "";

    public static BootResult Ok => new() { Ready = true };
    public static BootResult Blocked(string kind, string message, string detail = "") => new() { Kind = kind, Message = message, Detail = detail };
}

/// <summary>
/// 启动与握手（docs/desktop.md §3、§4.3）：连得上就握手；连不上就用安装包里的内核 daemon --detach 拉起，拉起后重新连接并握手
/// （界面自己只重试一次）；握手结果决定进入主界面、横条提示还是整窗说明。
/// </summary>
internal static class Boot
{
    public static async Task<BootResult> Connect(bool allowStart = true)
    {
        try
        {
            var h = await Hello.Perform(Paths.CorePath);
            return await Accept(h, allowStart);
        }
        catch (NotRunningException)
        {
            if (DaemonControl.LockHeld(Paths.DataDir)) return BootResult.Blocked("unresponsive", L.T("boot.unresponsive"));
            if (!allowStart) return BootResult.Blocked("stopped", L.T("boot.stopped"));
            return await StartAndConnect();
        }
        catch (Exception e) when (e is ChannelException or TimeoutException)
        {
            if (DaemonControl.LockHeld(Paths.DataDir)) return BootResult.Blocked("unresponsive", L.T("boot.unresponsive"), Errors.Text(e));
            return BootResult.Blocked("failed", L.T("boot.failed"), Errors.Text(e));
        }
        catch (Exception e)
        {
            return BootResult.Blocked("failed", L.T("boot.failed"), Errors.Text(e));
        }
    }

    public static async Task<BootResult> StartAndConnect()
    {
        var core = Paths.CorePath;
        if (core == null) return BootResult.Blocked("nocore", L.T("boot.nocore"), AppInfo.BaseDir);
        try { await DaemonControl.Start(core, Paths.DataDir); }
        catch (DaemonStartException e) { return BootResult.Blocked("failed", e.Message, e.Stderr); }
        catch (Exception e) { return BootResult.Blocked("failed", L.T("boot.start_failed"), e.Message); }
        return await Connect(false);
    }

    private static async Task<BootResult> Accept(Hello h, bool allowRestart)
    {
        AppState.Hello = h;
        switch (h.Action)
        {
            case "upgrade_client":
                return BootResult.Blocked("upgrade_client", L.T("boot.upgrade_client"), h.Message);
            case "upgrade_daemon":
                return BootResult.Blocked("upgrade_daemon", L.T("boot.upgrade_daemon", "version", h.Version), h.Message);
            case "restart_daemon":
                if (!h.Compatible)
                {
                    // 本安装包的旧内核且协议不兼容：直接重启，不进主界面
                    if (!allowRestart) return BootResult.Blocked("failed", L.T("boot.restart_failed"), h.Message);
                    return await RestartDaemon();
                }
                AppState.NeedsRestart = true;
                break;
            default:
                AppState.NeedsRestart = false;
                break;
        }
        try { AppState.Info = await Api.Local.Get("/info"); }
        catch { AppState.Info = new JObj(); }
        // 第一次调用 /fp/* 时守护进程开始占位同步（docs/desktop.md §12）
        try { await Api.Local.Get("/fp/roots"); }
        catch { }
        return BootResult.Ok;
    }

    /// <summary>重新启动后台服务：/daemon/stop → 等管道消失 → 拉起 → 握手</summary>
    public static async Task<BootResult> RestartDaemon()
    {
        AppState.StopEvents();
        try { await Api.Local.Post("/daemon/stop"); }
        catch { }
        await DaemonControl.WaitGone();
        return await StartAndConnect();
    }

    /// <summary>强制重新启动：结束卡死的内核后重新拉起</summary>
    public static async Task<BootResult> ForceRestart()
    {
        var core = Paths.CorePath;
        if (core != null) await DaemonControl.KillCores(core);
        await DaemonControl.WaitGone(5000);
        return await StartAndConnect();
    }
}

/// <summary>
/// 启动窗口：拉起后台服务期间显示「正在启动」，握手失败时整窗说明原因与处理办法（docs/desktop.md §3、§4.3），不进入主界面。
/// </summary>
internal sealed class BootWindow : Window
{
    public readonly Border Root = new();

    public BootWindow()
    {
        Title = "LemuniDrive";
        Width = 560;
        SizeToContent = SizeToContent.Height;
        ResizeMode = ResizeMode.NoResize;
        WindowStartupLocation = WindowStartupLocation.CenterScreen;
        UseLayoutRounding = true;
        SetResourceReference(BackgroundProperty, TK.Bg);
        SetResourceReference(ForegroundProperty, TK.Text);
        SetResourceReference(FontFamilyProperty, TK.UiFont);
        FontSize = Theme.UiSize;
        if (AppIcon.Image is { } icon) Icon = icon;
        SourceInitialized += (_, _) => Theme.ApplyWindowFrame(this);
        Content = Root;
        ShowStarting();
        Closed += (_, _) =>
        {
            if (MainWindow.Instance == null) AppHost.Quit(false);
        };
    }

    public void ShowStarting()
    {
        Root.Child = K.Pad(K.Row(12, K.Spin(18), K.Text(L.IsZh ? "正在连接后台服务…" : "Connecting to the background service…", 13, TK.Text2)), 28);
    }

    public void ShowBlocked(BootResult r) => Root.Child = Blocked(r);

    /// <summary>整窗说明（自测也直接取这个元素截图）</summary>
    public static FrameworkElement Blocked(BootResult r)
    {
        var title = K.Title(L.T("boot.title." + r.Kind), 16);
        var msg = K.Text(r.Message, 12.5, TK.Text, wrap: true);
        FrameworkElement? detail = null;
        if (r.Detail.Length > 0)
        {
            var t = K.Selectable(r.Detail, 11.5, TK.Text2, mono: true);
            t.MaxHeight = 180;
            detail = K.Box(K.Scroll(t), TK.CodeBg, 6, null, new Thickness(10, 8, 10, 8));
        }
        var buttons = K.Row(8);
        buttons.HorizontalAlignment = HorizontalAlignment.Right;
        void Add(Btn b) => buttons.Children.Add(b);
        Add(K.Button(L.T("boot.view_log"), () => MainWindow.Reveal(System.IO.File.Exists(Paths.ConsoleLog) ? Paths.ConsoleLog : Paths.LogsDir), "doc", BtnKind.Ghost));
        switch (r.Kind)
        {
            case "unresponsive":
                Add(K.Button(L.T("boot.force_restart"), () => AppHost.Retry(Boot.ForceRestart), "refresh", BtnKind.Primary));
                break;
            case "upgrade_daemon":
                Add(K.Button(L.T("boot.use_bundled"), () => AppHost.Retry(Boot.RestartDaemon), "refresh"));
                Add(K.Button(L.T("common.retry"), () => AppHost.Retry(() => Boot.Connect()), null, BtnKind.Primary));
                break;
            case "nocore":
            case "upgrade_client":
                Add(K.Button(L.T("menu.quit"), () => AppHost.Quit(false), null, BtnKind.Primary));
                break;
            default:
                Add(K.Button(L.T("common.retry"), () => AppHost.Retry(() => Boot.Connect()), "refresh", BtnKind.Primary));
                break;
        }
        var head = K.Row(14, K.Top(new System.Windows.Controls.Image { Source = AppIcon.Image, Width = 40, Height = 40 }), K.Grow(K.Col(8, title, msg)));
        var col = K.Col(14, head, detail, buttons);
        return K.Pad(col, 24, 22, 24, 20);
    }
}
