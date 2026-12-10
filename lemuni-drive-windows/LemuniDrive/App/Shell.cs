using System.IO;
using System.IO.Pipes;
using System.Security.AccessControl;
using System.Security.Principal;
using System.Text;
using WinForms = System.Windows.Forms;

namespace LemuniDrive;

/// <summary>
/// 单实例（docs/desktop.md §3）：命名互斥量 Local\LemuniDrive-UI 判断是否已有实例；已有时经命名管道通知它激活窗口后退出。
/// 管道只允许当前用户访问。--after &lt;pid&gt;：重启程序时先等旧进程退出。
/// </summary>
internal sealed class SingleInstance : IDisposable
{
    private readonly Mutex mutex;
    private readonly string pipeName;
    private volatile bool disposed;
    public event Action<string[]>? Received;

    private static string UserTag => (WindowsIdentity.GetCurrent().User?.Value ?? Environment.UserName).Replace('\\', '_');

    private SingleInstance(Mutex m, string pipe)
    {
        mutex = m;
        pipeName = pipe;
        new Thread(Listen) { IsBackground = true, Name = "lemunidrive-single-instance" }.Start();
    }

    public static SingleInstance? Acquire(string[] args)
    {
        var after = Array.IndexOf(args, "--after");
        if (after >= 0 && after + 1 < args.Length && int.TryParse(args[after + 1], out var pid))
        {
            try { System.Diagnostics.Process.GetProcessById(pid).WaitForExit(15000); }
            catch { }
        }
        var m = new Mutex(true, @"Local\LemuniDrive-UI", out var created);
        var pipe = "LemuniDrive-UI-" + UserTag;
        if (!created)
        {
            try { created = m.WaitOne(after >= 0 ? 10000 : 0); }
            catch (AbandonedMutexException) { created = true; }
        }
        if (created) return new SingleInstance(m, pipe);
        try
        {
            using var c = new NamedPipeClientStream(".", pipe, PipeDirection.Out);
            c.Connect(3000);
            var data = Encoding.UTF8.GetBytes(Json.Stringify(new JArr(args.Cast<object?>())) + "\n");
            c.Write(data, 0, data.Length);
            c.Flush();
        }
        catch (Exception e) { Log.Error("交给已运行的实例失败：" + e.Message); }
        m.Dispose();
        return null;
    }

    private void Listen()
    {
        while (!disposed)
        {
            try
            {
                var sec = new PipeSecurity();
                var me = WindowsIdentity.GetCurrent().User;
                if (me != null) sec.AddAccessRule(new PipeAccessRule(me, PipeAccessRights.ReadWrite, AccessControlType.Allow));
                using var s = new NamedPipeServerStream(pipeName, PipeDirection.In, 1, PipeTransmissionMode.Byte, PipeOptions.None, 0, 0, sec);
                s.WaitForConnection();
                using var r = new StreamReader(s, Encoding.UTF8);
                var line = r.ReadLine();
                if (line != null && Json.TryParse(line, out var v) && v is JArr a) Received?.Invoke(a.Strs().ToArray());
            }
            catch (Exception e)
            {
                if (disposed) return;
                Log.Error("单实例管道出错：" + e.Message);
                Thread.Sleep(1000);
            }
        }
    }

    public void Dispose()
    {
        disposed = true;
        try { mutex.ReleaseMutex(); }
        catch { }
        mutex.Dispose();
        try
        {
            using var c = new NamedPipeClientStream(".", pipeName, PipeDirection.Out);
            c.Connect(200);
        }
        catch { }
    }
}

/// <summary>
/// 系统托盘（docs/desktop.md §7）：单色图标，需要处理时带红点；菜单是状态行、最近传输、挂载与占位目录、Web 端、打开 / 设置 / 退出。
/// 菜单内容由 Specs() 生成（自测把同一份内容离屏渲染）。
/// </summary>
internal sealed class TrayIcon : IDisposable
{
    private readonly WinForms.NotifyIcon icon;
    private bool hintShown;
    private bool attention;

    public TrayIcon()
    {
        icon = new WinForms.NotifyIcon { Text = "LemuniDrive", Icon = AppIcon.TrayIcon(), Visible = true };
        icon.MouseClick += (_, e) =>
        {
            if (e.Button == WinForms.MouseButtons.Left) Ui.Post(() => MainWindow.Instance?.ShowFromTray());
        };
        var menu = new WinForms.ContextMenuStrip();
        menu.Opening += (_, _) =>
        {
            Ui.Run(async () =>
            {
                await AppState.RefreshRunning();
                await AppState.RefreshMounts();
            });
            Build(menu);
        };
        icon.ContextMenuStrip = menu;
        AppState.Changed.Watch(this, () => Ui.Coalesce(this, Update));
        Update();
    }

    /// <summary>状态行：传输中 / 需要重新登录 / 后台服务停止 / 已是最新</summary>
    public static string StatusText()
    {
        if (!AppState.Connected) return L.T("tray.stopped");
        var n = AppState.ActiveCount;
        if (n > 0) return L.T("tray.transferring", "n", n, "speed", Fmt.Speed(AppState.TotalSpeed));
        var exp = AppState.AuthExpiredCount;
        if (exp > 0) return L.T("tray.needs_login", "n", exp);
        return L.T("tray.idle");
    }

    /// <summary>菜单内容（WinForms 菜单与自测的离屏渲染共用）</summary>
    public static List<MenuSpec?> Specs()
    {
        var list = new List<MenuSpec?>
        {
            new(StatusText(), () => MainWindow.Instance?.Navigate(AppState.AuthExpiredCount > 0 && AppState.ActiveCount == 0 ? "storages" : "transfers"), "sync"),
        };
        var recent = AppState.Running.Values.Take(5).ToList();
        if (recent.Count > 0)
        {
            list.Add(MenuSpec.Sep);
            list.Add(MenuSpec.Head(L.T("tray.recent")));
            foreach (var t in recent)
            {
                var total = t.Long("bytes_total");
                var pct = total > 0 ? (int)(100.0 * t.Long("bytes_done") / total) : 0;
                list.Add(new MenuSpec($"{TransfersPage.TaskTitle(t)}  {pct}%", () => MainWindow.Instance?.Navigate("transfers"), "transfers"));
            }
        }
        var places = AppState.Mounts.Where(m => m.Str("state") == "mounted").Select(m => (m.Str("name"), m.Str("mountpoint"), "drive"))
            .Concat(AppState.SyncRoots.Select(r => (r.Str("name"), r.Str("path"), "cloud"))).ToList();
        if (places.Count > 0)
        {
            list.Add(MenuSpec.Sep);
            list.Add(MenuSpec.Head(L.T("tray.locations")));
            foreach (var (name, path, ic) in places) list.Add(new MenuSpec(name, () => MainWindow.Reveal(path), ic));
        }
        if (AppState.Has("server"))
        {
            var on = AppState.Server.Bool("enabled");
            var url = AppState.Server.Str("public_url", AppState.Server.Str("url"));
            list.Add(MenuSpec.Sep);
            list.Add(new MenuSpec(L.T("tray.server"), () => MainWindow.Instance?.Navigate("settings"), "globe", Checked: on));
            if (on && url.Length > 0) list.Add(new MenuSpec(L.T("tray.copy_url"), () => Clipboard2.SetText(url), "copy"));
        }
        list.Add(MenuSpec.Sep);
        list.Add(new MenuSpec(L.T("tray.open"), () => MainWindow.Instance?.ShowFromTray(), "open"));
        list.Add(new MenuSpec(L.T("menu.settings"), () =>
        {
            MainWindow.Instance?.ShowFromTray();
            MainWindow.Instance?.Navigate("settings");
        }, "settings"));
        list.Add(MenuSpec.Sep);
        list.Add(new MenuSpec(L.T("menu.quit"), () => AppHost.Quit(false), "close"));
        list.Add(new MenuSpec(L.T("menu.quit_stop"), () => AppHost.Quit(true), "power"));
        return list;
    }

    private static void Build(WinForms.ContextMenuStrip menu)
    {
        menu.Items.Clear();
        foreach (var s in Specs())
        {
            if (s == null) continue;
            if (s.Separator)
            {
                if (menu.Items.Count > 0 && menu.Items[menu.Items.Count - 1] is not WinForms.ToolStripSeparator) menu.Items.Add(new WinForms.ToolStripSeparator());
                continue;
            }
            var run = s.Run;
            var item = new WinForms.ToolStripMenuItem(s.Text) { Enabled = s.Enabled && !s.Heading, Checked = s.Checked };
            if (s.Heading) item.Font = new System.Drawing.Font(item.Font, System.Drawing.FontStyle.Bold);
            if (run != null) item.Click += (_, _) => Ui.Post(run);
            menu.Items.Add(item);
        }
    }

    public void Update()
    {
        var t = "LemuniDrive · " + StatusText();
        icon.Text = t.Length > 63 ? t.Substring(0, 63) : t;
        var need = !AppState.Connected || AppState.AuthExpiredCount > 0 || LocalTransfers.Jobs.Any(j => j.State == "failed");
        if (need != attention)
        {
            attention = need;
            var old = icon.Icon;
            icon.Icon = AppIcon.TrayIcon(need);
            old?.Dispose();
        }
    }

    /// <summary>第一次关窗到托盘时提示一次</summary>
    public void ShowHint()
    {
        if (hintShown) return;
        hintShown = true;
        try { icon.ShowBalloonTip(4000, "LemuniDrive", L.T("close.quit_notice"), WinForms.ToolTipIcon.Info); }
        catch { }
    }

    public void Dispose()
    {
        icon.Visible = false;
        icon.Dispose();
    }
}
