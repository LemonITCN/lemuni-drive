using System.Diagnostics;
using System.IO;
using System.Windows;
using Microsoft.Win32;

namespace LemuniDrive;

/// <summary>
/// 程序生命周期（docs/desktop.md §3、§8）：单实例 → 启动窗口（连接 / 拉起后台服务、握手；失败时整窗说明）→ 主窗口 →
/// 事件流 → 跟随系统深浅色 → 关窗按设置最小化到托盘或退出界面 → 「退出并停止后台服务」单独一项。
/// 界面退出时不停止守护进程。
/// </summary>
internal static class AppHost
{
    public static Application App = null!;
    public static TrayIcon? Tray;
    private static SingleInstance? single;
    private static BootWindow? boot;
    /// <summary>登录时自动打开（--background）：只放托盘图标，不显示主窗口</summary>
    private static bool startHidden;

    public static int Run(string[] args)
    {
        var data = Arg(args, "--data");
        if (data != null) Environment.SetEnvironmentVariable("LEMUNI_DATA_DIR", IOPath.GetFullPath(data));
        Paths.Use(data != null ? IOPath.GetFullPath(data) : Paths.DataDir);
        Prefs.Load(Paths.UiPrefs);
        L.Set(L.Resolve(Prefs.Lang));
        try
        {
            Directory.CreateDirectory(Paths.LogsDir);
            Log.FilePath = IOPath.Combine(Paths.LogsDir, "ui-windows.log");
        }
        catch { }

        // 资源管理器右键菜单「始终保留在此设备上 / 释放空间」：交给后台服务处理后立即退出，不打开窗口
        var pin = Arg(args, "--pin");
        var free = Arg(args, "--free");
        if (pin != null || free != null) return ShellVerbs.Run(pin ?? free!, pin != null);
        // 卸载程序调用：注销资源管理器里本程序的全部同步根与右键菜单
        if (Array.IndexOf(args, "--unregister-shell") >= 0) return SyncRootShell.UnregisterAll();

        startHidden = Array.IndexOf(args, "--background") >= 0;
        single = SingleInstance.Acquire(args);
        if (single == null) return 0;
        Log.Info($"LemuniDrive {AppInfo.Version} 启动（{AppInfo.OsVersion}），数据目录 {Paths.DataDir}");
        Ui.Init();
        App = new Application { ShutdownMode = ShutdownMode.OnExplicitShutdown };
        App.DispatcherUnhandledException += (_, e) =>
        {
            Log.Error("界面线程未处理的异常：" + e.Exception);
            Toast.Error(e.Exception.Message);
            e.Handled = true;
        };
        AppDomain.CurrentDomain.UnhandledException += (_, e) => Log.Error("未处理的异常：" + e.ExceptionObject);
        Theme.ApplyPrefs();
        Styles.Install(App);
        Ui.ErrorSink = e => Toast.Error(e);
        single.Received += _ => Ui.Post(() =>
        {
            if (MainWindow.Instance is { } w) w.ShowFromTray();
            else boot?.Activate();
        });
        SystemEvents.UserPreferenceChanged += (_, e) =>
        {
            if (e.Category is UserPreferenceCategory.General or UserPreferenceCategory.Color or UserPreferenceCategory.VisualStyle)
                Ui.Post(() =>
                {
                    // 外观固定为浅色 / 深色时不跟系统；强调色跟随系统时系统换色也要重新应用
                    var dark = Theme.WantDark();
                    if (dark != Theme.Dark || (e.Category == UserPreferenceCategory.Color && Prefs.Accent == "system")) Theme.Apply(dark);
                });
        };
        boot = new BootWindow();
        if (!startHidden) boot.Show();
        Retry(() => Boot.Connect());
        App.Run();
        Tray?.Dispose();
        AppState.StopEvents();
        single.Dispose();
        return 0;
    }

    public static string? Arg(string[] args, string name)
    {
        var i = Array.IndexOf(args, name);
        return i >= 0 && i + 1 < args.Length ? args[i + 1] : null;
    }

    /// <summary>启动窗口上的「重试 / 强制重新启动 / 改用自带的后台服务」</summary>
    public static void Retry(Func<Task<BootResult>> step) => Ui.Run(async () =>
    {
        boot?.ShowStarting();
        var r = await step();
        if (!r.Ready)
        {
            Log.Error($"启动失败：{r.Kind} {r.Message} {r.Detail}");
            if (boot != null)
            {
                boot.ShowBlocked(r);
                if (!boot.IsVisible) boot.Show();
            }
            else
            {
                boot = new BootWindow();
                boot.ShowBlocked(r);
                boot.Show();
            }
            return;
        }
        await EnterMain();
    });

    private static async Task EnterMain()
    {
        AppState.Connected = true;
        AppState.StartEvents();
        await AppState.RefreshSummary();
        await AppState.RefreshUpdate();
        if (MainWindow.Instance == null)
        {
            var w = new MainWindow();
            App.MainWindow = w;
            if (!startHidden) w.Show();
            Tray = new TrayIcon();
        }
        else MainWindow.Instance.ReloadCurrent();
        var b = boot;
        boot = null;
        b?.Close();
        // 资源管理器导航窗格里的同步根与守护进程的记录对账（不阻塞启动）
        Ui.Run(SyncRootShell.Reconcile);
    }

    /// <summary>横条上的「启动后台服务」</summary>
    public static async Task StartDaemonFromBanner()
    {
        var r = await Boot.StartAndConnect();
        if (!r.Ready)
        {
            Dialogs.Error(L.T("boot.title." + r.Kind), r.Message + (r.Detail.Length > 0 ? "\n\n" + r.Detail : ""));
            return;
        }
        AppState.Connected = true;
        AppState.StartEvents();
        await AppState.RefreshSummary();
        MainWindow.Instance?.ReloadCurrent();
    }

    /// <summary>重新启动后台服务（版本更新后的横条、关于页）</summary>
    public static async Task RestartDaemon()
    {
        var r = await Boot.RestartDaemon();
        if (!r.Ready)
        {
            Dialogs.Error(L.T("boot.title." + r.Kind), r.Message + (r.Detail.Length > 0 ? "\n\n" + r.Detail : ""));
            return;
        }
        AppState.StartEvents();
        await AppState.RefreshSummary();
        MainWindow.Instance?.ReloadCurrent();
        AppState.Changed.Notify();
    }

    /// <summary>
    /// 退出界面（stopDaemon 为真时同时停止后台服务；停止前列出进行中的传输、未上传的缓存与 Web 端并确认，docs/desktop.md §8）。
    /// 第一次只退出界面时说明一次「后台服务仍在运行」。
    /// </summary>
    public static void Quit(bool stopDaemon) => Ui.Run(async () =>
    {
        if (stopDaemon && AppState.Connected)
        {
            var lines = new List<string>();
            if (AppState.Running.Count > 0) lines.Add(L.T("quit.pending_tasks", "n", AppState.Running.Count));
            var pending = AppState.Mounts.Sum(m => m.Int("pending_uploads"));
            if (pending > 0) lines.Add(L.T("quit.pending_uploads", "n", pending));
            if (AppState.Server.Bool("running") || AppState.Server.Bool("enabled")) lines.Add(L.T("quit.server_on"));
            var msg = L.T("quit.stop_message") + (lines.Count > 0 ? "\n\n" + string.Join("\n", lines) : "");
            if (!Dialogs.Confirm(L.T("quit.stop_title"), msg, L.T("menu.quit_stop"), danger: true)) return;
            AppState.StopEvents();
            try { await Api.Local.Post("/daemon/stop"); }
            catch (Exception e) { Log.Error("停止后台服务失败：" + e.Message); }
        }
        else if (!Prefs.QuitNoticeShown && MainWindow.Instance != null)
        {
            Prefs.QuitNoticeShown = true;
            Dialogs.Confirm(L.T("close.quit_notice_title"), L.T("close.quit_notice"), L.T("common.ok"), cancel: L.T("common.cancel"));
        }
        Shutdown();
    });

    public static void Shutdown()
    {
        try { MainWindow.Instance?.CloseForQuit(); }
        catch { }
        Tray?.Dispose();
        Tray = null;
        AppState.StopEvents();
        App?.Shutdown();
    }

    /// <summary>重新启动整个界面程序（切换语言后）</summary>
    public static void RestartUi()
    {
        try
        {
            var exe = Process.GetCurrentProcess().MainModule!.FileName!;
            Process.Start(new ProcessStartInfo(exe, "--after " + Process.GetCurrentProcess().Id) { UseShellExecute = false });
        }
        catch (Exception e)
        {
            Toast.Error(e);
            return;
        }
        Shutdown();
    }
}
