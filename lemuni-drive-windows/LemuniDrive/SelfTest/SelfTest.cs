using System.Diagnostics;
using System.IO;
using System.Text;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Documents;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// --selftest &lt;输出目录&gt; [--only 名称片段]（docs/desktop.md §11）：
/// 用临时数据目录拉起真实的内核守护进程（daemon --detach --data &lt;临时目录&gt;），经本机控制通道建示例数据（local 驱动指向自测写出的
/// 固定示例文件树），依次打开每个页面与对话框，离屏渲染成 PNG：中文 / 英文各一套（&lt;页&gt;.&lt;语言&gt;.png），另出深色一套
/// （&lt;页&gt;.&lt;语言&gt;.dark.png），写 report.json（每页是否成功、缺失与未登记的文案键、缺失的图标）。
/// 窗口从不显示：页面挂在不可见的 HwndSource 上，用 RenderTargetBitmap 取图；对话框不弹出，改由钩子离屏渲染。不读写用户的数据目录、
/// 不截取屏幕。环境变量 LEMUNI_SELFTEST_SYNCROOT=1 时另外实测一次 Windows 同步根的注册（会改变系统状态，只在 CI 上打开）。
/// 结束时停止临时守护进程并删除临时目录。退出码：0 全部通过；1 有失败。
/// </summary>
internal static class SelfTest
{
    private static readonly Size MainSize = new(1280, 800);
    private static readonly Size SettingsSize = new(1040, 700);
    private static readonly JArr DriverNotes = new();
    private static string dir = "";
    private static string? only;
    private static int shots;
    private static string lang = "zh-CN";
    private static bool dark;
    private static readonly JArr Pages = new();
    private static readonly JArr Integration = new();
    private static readonly List<string> Problems = new();
    private static OffscreenHost? mainHost, dialogHost, settingsHost;
    private static string? expectDialog;
    private static bool dialogShot;

    public static int Run(string outputDir, string[] args)
    {
        var total = Stopwatch.StartNew();
        dir = IOPath.GetFullPath(outputDir);
        Directory.CreateDirectory(dir);
        only = AppHost.Arg(args, "--only");
        Log.FilePath = IOPath.Combine(dir, "ui.log");
        try { File.Delete(Log.FilePath); }
        catch { }
        var data = IOPath.Combine(IOPath.GetTempPath(), "lmdst-" + Guid.NewGuid().ToString("N").Substring(0, 8));
        Directory.CreateDirectory(data);
        Paths.Use(data);
        Prefs.Load(IOPath.Combine(data, "ui.json"));
        Log.Info($"自测开始：LemuniDrive {AppInfo.Version}（{AppInfo.OsVersion}），输出 {dir}，临时数据目录 {data}");
        // 看门狗：任何一步卡住（例如意外弹出的模态框）都不让 CI 一直等下去；超时照样写出 report.json
        new Thread(() =>
        {
            Thread.Sleep(TimeSpan.FromMinutes(25));
            Problems.Add("自测超时（25 分钟），最后的日志见 ui.log");
            try { WriteReport(false, total.Elapsed, L.MissingKeys()); }
            catch { }
            Environment.Exit(3);
        }) { IsBackground = true, Name = "selftest-watchdog" }.Start();
        var fatal = "";
        try { fatal = RunAll(data); }
        catch (Exception e) { fatal = "自测出错：" + e; }
        finally
        {
            CopyCoreLog(data);
            try
            {
                if (PipeHttp.Exists())
                {
                    Api.Local.Post("/daemon/stop").Wait(10000);
                    DaemonControl.WaitGone(10000).Wait(12000);
                }
            }
            catch { }
            mainHost?.Dispose();
            dialogHost?.Dispose();
            settingsHost?.Dispose();
            for (var i = 0; i < 10; i++)
            {
                try
                {
                    Directory.Delete(data, true);
                    break;
                }
                catch { Thread.Sleep(500); }
            }
        }
        if (fatal.Length > 0) Problems.Add(fatal);
        var missing = L.MissingKeys();
        if (missing.Values.Any(v => v.Count > 0)) Problems.Add("两种语言的文案键不一致");
        lock (L.Unknown)
            if (L.Unknown.Count > 0) Problems.Add("用到但没有登记的文案键：" + string.Join(", ", L.Unknown.OrderBy(k => k, StringComparer.Ordinal)));
        lock (Icons.Missing)
            if (Icons.Missing.Count > 0) Problems.Add("没有登记的图标：" + string.Join(", ", Icons.Missing.OrderBy(k => k, StringComparer.Ordinal)));
        var failed = Pages.Objs().Count(p => p.Str("status") == "failed");
        var ok = failed == 0 && Problems.Count == 0 && shots > 0;
        WriteReport(ok, total.Elapsed, missing);
        Console.WriteLine($"selftest: {shots} 张图，{Pages.Count} 页，失败 {failed}，问题 {Problems.Count}，输出 {dir}");
        foreach (var p in Problems) Console.WriteLine("问题：" + p);
        return ok ? 0 : 1;
    }

    // ================= 流程 =================

    private static string RunAll(string data)
    {
        Ui.Init();
        var app = new Application { ShutdownMode = ShutdownMode.OnExplicitShutdown };
        AppHost.App = app;
        app.DispatcherUnhandledException += (_, e) =>
        {
            Log.Error("界面线程未处理的异常：" + e.Exception);
            e.Handled = true;
        };
        Dialog.Suppress = true;
        Dialog.Suppressed = OnDialog;
        Theme.FixedAccent = Color.FromRgb(0x00, 0x67, 0xc0);
        Theme.Apply(false);
        Styles.Install(app);
        if (Styles.LoadError != null) Problems.Add("控件模板解析失败：" + Styles.LoadError);
        L.Set("zh-CN");
        if (Paths.CorePath == null) return "找不到内核：请设置 LEMUNI_CORE，或在组装好的程序目录里运行";
        var boot = Ui.Wait(Boot.Connect(), 90000);
        if (!boot.Ready) return $"后台服务没有就绪：{boot.Kind} {boot.Message} {boot.Detail}";
        AppState.Connected = true;
        Ui.Wait(Seed(data), 120000);
        if (Environment.GetEnvironmentVariable("LEMUNI_SELFTEST_SYNCROOT") == "1") SyncRootIntegration(data);

        mainHost = new OffscreenHost();
        dialogHost = new OffscreenHost();
        settingsHost = new OffscreenHost();
        foreach (var l in new[] { "zh-CN", "en" })
        {
            lang = l;
            L.Set(l);
            foreach (var d in new[] { false, true })
            {
                dark = d;
                Theme.Apply(d);
                AppState.Drivers.Clear();
                Ui.Wait(AppState.RefreshSummary(), 60000);
                RunPages();
            }
        }
        CheckDrivers();
        return "";
    }

    private static void RunPages()
    {
        // 每轮新建主窗口（语言切换后界面文字全部重建）；窗口本身从不显示，只取它的内容离屏渲染
        MainWindow.Instance = null;
        Prefs.Session = null;
        AddSampleRoots();
        var w = new MainWindow();
        var root = w.Root;
        w.Content = null;
        mainHost!.Set(root, MainSize);
        WaitIdle(mainHost.Frame, MainSize);

        var pane = () => w.CurrentPane!;
        Page("files-root", () =>
        {
            w.Navigate("files", "/");
            ShotMain("files-root");
        });
        Page("files-cards", () =>
        {
            w.Navigate("files", "/Workspace");
            pane().SelectFirstForTest(0);
            ShotMain("files-cards");
        });
        Page("files-cards-small", () =>
        {
            w.Navigate("files", "/Workspace/Documents");
            pane().SetCardSize(96);
            ShotMain("files-cards-small");
        });
        Page("files-cards-large", () =>
        {
            w.Navigate("files", "/Workspace/Photos");
            pane().SetCardSize(240);
            pane().SelectFirstForTest(1);
            ShotMain("files-cards-large");
        });
        Page("files-list", () =>
        {
            w.Navigate("files", "/Workspace");
            pane().SetViewMode("list");
            pane().SelectFirstForTest(2);
            ShotMain("files-list");
            pane().SetViewMode("cards");
        });
        Page("files-list-compact", () =>
        {
            Prefs.Density = "compact";
            Theme.Apply(dark);
            Prefs.AppearanceChanged.Notify();
            w.Navigate("files", "/Workspace/Documents");
            pane().SetViewMode("list");
            try { ShotMain("files-list-compact"); }
            finally
            {
                pane().SetViewMode("cards");
                Prefs.Density = "comfortable";
                Theme.Apply(dark);
                Prefs.AppearanceChanged.Notify();
            }
        });
        Page("files-search", () =>
        {
            w.Navigate("files", "/Workspace");
            pane().Search("report");
            ShotMain("files-search");
        });
        Page("files-empty", () =>
        {
            w.Navigate("files", "/Workspace/Empty");
            ShotMain("files-empty");
        });
        Page("files-split", () =>
        {
            w.Navigate("files", "/Workspace");
            var left = pane();
            left.SetViewMode("cards");
            w.ActiveTab!.ToggleSplit(left);
            Ui.Pump(200);
            var right = w.ActiveTab!.Panes[1];
            right.Navigate("/Archive/Documents");
            right.SetViewMode("list");
            right.SelectFirstForTest(1);
            w.ActiveTab!.SetFocus(1);
            ShotMain("files-split");
            right.SetViewMode("cards");
            w.ActiveTab!.ToggleSplit(right);
        });
        Page("files-tabs", () =>
        {
            w.Navigate("files", "/Workspace/Photos");
            w.NewTab("/Archive");
            w.NewTab("/Workspace/Code");
            ShotMain("files-tabs");
            w.SelectTab(0);
        });
        Page("files-loading-cards", () =>
        {
            pane().ShowLoadingForTest("/Workspace/Videos", "cards", false);
            ShotMain("files-loading-cards", idle: false);
        });
        Page("files-loading-list", () =>
        {
            pane().ShowLoadingForTest("/Workspace/Videos", "list", false);
            ShotMain("files-loading-list", idle: false);
        });
        Page("files-loading-slow", () =>
        {
            pane().ShowLoadingForTest("/BaiduNetdisk/Movies", "cards", true);
            ShotMain("files-loading-slow", idle: false);
        });
        Page("files-error", () =>
        {
            pane().ShowLoadingForTest("/BuildArtifacts", "cards", false, new ApiError(401, "auth_expired", L.IsZh ? "登录已过期，请重新登录这个存储" : "Sign-in expired; sign in to this storage again"));
            ShotMain("files-error", idle: false);
        });
        Page("files-buckets-cards", () =>
        {
            pane().ShowForTest("/TencentCloud", SampleBuckets(), "cards");
            ShotMain("files-buckets-cards", idle: false);
        });
        Page("files-buckets-list", () =>
        {
            pane().ShowForTest("/TencentCloud", SampleBuckets(), "list");
            ShotMain("files-buckets-list", idle: false);
        });
        Page("files-accent-blue", () =>
        {
            Prefs.Accent = "blue";
            Theme.Apply(dark);
            w.Navigate("files", "/Workspace");
            try { ShotMain("files-accent-blue"); }
            finally
            {
                Prefs.Accent = "green";
                Theme.Apply(dark);
            }
        });
        Page("dialog-conflict", () =>
        {
            ConflictDialog.SelfTestHook = true;
            try { ExpectDialog("dialog-conflict", () => ConflictDialog.Ask("Q4 Report.md", 3)); }
            finally { ConflictDialog.SelfTestHook = false; }
        });
        DeletePages();
        w.Navigate("files", "/Workspace");
        Page("dialog-file-info", () => ExpectDialog("dialog-file-info", () => InfoDialog.Open(Json.O("name", "Q4 Report.md", "path", "/Workspace/Documents/Q4 Report.md", "size", 64, "is_dir", false))));
        Page("dialog-share", () => ExpectDialog("dialog-share", () => ShareDialog.Open(new List<string> { "/Workspace/Documents/Q4 Report.md" })));
        Page("dialog-picker", () => ExpectDialog("dialog-picker", () => RemotePicker.Pick(L.T("files.copy_to"), "/Workspace", L.T("files.copy"))));
        SharePages();
        LinkPages(w);
        foreach (var id in new[] { "transfers", "trash", "jobs" })
        {
            var pid = id;
            Page(pid, () =>
            {
                w.Navigate(pid);
                ShotMain(pid);
                w.Navigate("files", "/Workspace");
            });
        }
        MySharesPages(w);
        // 设置窗口（docs/desktop.md §6.1）：每个分类一张
        SettingsWindow.Instance = null;
        var sw = new SettingsWindow();
        var sroot = sw.Root;
        sw.Content = null;
        settingsHost!.Set(sroot, SettingsSize);
        foreach (var (cat, _, _) in SettingsWindow.Categories().ToList())
        {
            var c = cat;
            Page("settings-" + c, () =>
            {
                sw.Select(c);
                WaitIdle(settingsHost.Frame, SettingsSize);
                Shot(FileName("settings-" + c), settingsHost, SettingsSize);
            });
        }
        settingsHost.Clear();
        SettingsWindow.Instance = null;
        Page("dialog-storage-add", () => ExpectDialog("dialog-storage-add", () => StoragesPage.AddStorage(() => { })));
        Page("dialog-storage-form", () =>
        {
            var d = AppState.Drivers.FirstOrDefault(x => x.Str("id") == "s3") ?? AppState.Drivers.FirstOrDefault(x => x.Str("id") == "webdav") ?? AppState.Drivers.First();
            ExpectDialog("dialog-storage-form", () => StorageEditor.Open(d, null, () => { }));
        });
        Page("dialog-storage-netdisk", () =>
        {
            var d = AppState.Drivers.FirstOrDefault(x => x.Str("id") == "baidu") ?? AppState.Drivers.First();
            ExpectDialog("dialog-storage-netdisk", () => StorageEditor.Open(d, null, () => { }));
        });
        Page("dialog-storage-netdisk-edit", () =>
        {
            // 已登录的网盘存储：登录方式右边显示「已登录」（驱动声明了 account_field 时带账号名）
            var d = AppState.Drivers.FirstOrDefault(x => x.Str("id") == "baidu") ?? AppState.Drivers.First();
            var acc = d.Str("account_field");
            var cfg = Json.O("login_mode", "web_qrcode", "root_path", "/", "cookie", Json.O("set", true));
            if (acc.Length > 0) cfg[acc] = "selftest_user";
            var st = Json.O("id", 0, "name", "BaiduNetdisk", "driver", d.Str("id"), "status", "ok", "config", cfg);
            ExpectDialog("dialog-storage-netdisk-edit", () => StorageEditor.Open(d, st, () => { }));
        });
        foreach (var drvId in new[] { "aliyundrive", "onedrive", "dropbox", "pan123", "cloud115", "quark", "tianyi" })
        {
            var id = drvId;
            if (AppState.Drivers.All(x => x.Str("id") != id)) continue;
            Page("dialog-storage-" + id, () => ExpectDialog("dialog-storage-" + id, () => StorageEditor.Open(AppState.Drivers.First(x => x.Str("id") == id), null, () => { })));
        }
        Page("dialog-login-cookie", () =>
        {
            LoginDialog.FixedStep = Json.O("kind", "input", "message", L.IsZh ? "在已登录百度网盘的浏览器里复制整段 Cookie 粘贴到下面。" : "Paste the whole Cookie header from a browser signed in to Baidu Netdisk.",
                "fields", Json.A(Json.O("key", "cookie", "label", "Cookie", "label_en", "Cookie", "type", "textarea", "secret", true, "placeholder", "BDUSS=...; STOKEN=...",
                    "help", "至少包含 BDUSS；分享功能还需要 STOKEN。", "help_en", "At least BDUSS; STOKEN is needed for sharing.")));
            try { ExpectDialog("dialog-login-cookie", () => LoginDialog.Open(null, "baidu", new JObj(), (_, _) => { })); }
            finally { LoginDialog.FixedStep = null; }
        });
        Page("dialog-login-code", () =>
        {
            LoginDialog.FixedStep = Json.O("kind", "input", "url", "https://www.dropbox.com/oauth2/authorize?client_id=selftest&response_type=code",
                "message", L.IsZh ? "在授权页同意后，把页面显示的授权码粘贴到下面。" : "Approve on the authorization page, then paste the code shown there.",
                "fields", Json.A(Json.O("key", "code", "label", "授权码", "label_en", "Authorization code", "type", "text", "required", true)));
            try { ExpectDialog("dialog-login-code", () => LoginDialog.Open(null, "dropbox", new JObj(), (_, _) => { })); }
            finally { LoginDialog.FixedStep = null; }
        });
        Page("dialog-login-done", () =>
        {
            LoginDialog.FixedStep = Json.O("kind", "done", "account", "selftest_user");
            try { ExpectDialog("dialog-login-done", () => LoginDialog.Open(null, "baidu", new JObj(), (_, _) => { })); }
            finally { LoginDialog.FixedStep = null; }
        });
        Page("dialog-login-qr", () =>
        {
            LoginDialog.FixedStep = Json.O("kind", "qrcode", "qr_content", "https://openapi.baidu.com/device?code=SELFTEST-QR-0123456789&display=mobile", "expires_at", Fmt.Rfc3339(DateTime.Now.AddMinutes(2)));
            try { ExpectDialog("dialog-login-qr", () => LoginDialog.Open(null, "baidu", new JObj(), (_, _) => { })); }
            finally { LoginDialog.FixedStep = null; }
        });
        Page("dialog-login-webview", () =>
        {
            LoginDialog.FixedStep = Json.O("kind", "webview", "webview", Json.O("url", "https://pan.baidu.com/", "success_cookies", Json.A(Json.O("domain", "baidu.com", "name", "BDUSS"))));
            try { ExpectDialog("dialog-login-webview", () => LoginDialog.Open(null, "baidu", new JObj(), (_, _) => { })); }
            finally { LoginDialog.FixedStep = null; }
        });
        Page("dialog-job", () => ExpectDialog("dialog-job", () => JobEditor.Open(null, () => { })));
        Page("dialog-remote", () => ExpectDialog("dialog-remote", () => RemoteDialog.Open(null, () => { })));
        Page("dialog-token", () => ExpectDialog("dialog-token", () => TokenEditor.Open(null, () => { })));
        Page("dialog-token-created", () => ExpectDialog("dialog-token-created", () => TokenEditor.Created("lmd_selftest_example_not_a_real_token")));
        Page("dialog-setup", () => ShotRaw("dialog-setup", K.Pad(SetupWizard.SampleTotpStep(), 20), 520, 0));
        Page("tray-menu", () => ShotRaw("tray-menu", TrayPreview(), 320, 0));
        Page("boot-blocked", () => ShotRaw("boot-blocked", BootWindow.Blocked(BootResult.Blocked("upgrade_daemon", L.T("boot.upgrade_daemon", "version", "0.1.0"), "protocol 0 < 1")), 560, 0));
        mainHost.Clear();
    }

    /// <summary>
    /// 逐个驱动核对表单规则（docs/drivers.md §3.3）：表单里显示的字段没有说明（不画「i」）的、声明了 account_field 却不是 from_auth 字段的，
    /// 记进 report.json 的 drivers（只提示，不算失败；说明文字由内核驱动负责补齐）。
    /// </summary>
    private static void CheckDrivers()
    {
        foreach (var d in AppState.Drivers)
        {
            var fields = d.ArrOrEmpty("fields").Objs().ToList();
            var noHelp = fields.Where(f => DriverForm.Editable(f) && DriverFormView.Help(f) == null).Select(f => f.Str("key")).ToList();
            var acc = d.Str("account_field");
            var badAcc = acc.Length > 0 && !fields.Any(f => f.Str("key") == acc && f.Bool("from_auth") && !f.Bool("secret"));
            var hasAuth = d.ObjOrEmpty("auth").Strs("modes").Count > 0;
            DriverNotes.Add(Json.O("id", d.Str("id"), "auth_modes", Json.A(d.ObjOrEmpty("auth").Strs("modes")), "account_field", acc,
                "fields_without_help", Json.A(noHelp), "bad_account_field", badAcc,
                "hidden_from_auth", Json.A(fields.Where(f => !DriverForm.Editable(f)).Select(f => f.Str("key"))),
                "login_kinds", Json.A(hasAuth ? d.ObjOrEmpty("auth").Strs("modes").Select(m => m + "=" + DriverForm.LoginKind(d, m)) : Enumerable.Empty<string>())));
        }
    }

    /// <summary>托盘菜单的离屏预览（与托盘里的 WinForms 菜单同一份内容）</summary>
    private static FrameworkElement TrayPreview()
    {
        var panel = new StackPanel { Margin = new Thickness(0, 4, 0, 4) };
        foreach (var s in TrayIcon.Specs())
            if (s != null)
            {
                var item = K.MenuItemOf(s);
                if (item is UIElement e) panel.Children.Add(e);
            }
        return K.Box(panel, TK.Elevated, 8, TK.Border, new Thickness(0));
    }

    // ================= 示例数据 =================

    private static void Write(string root, string rel, byte[] content)
    {
        var p = IOPath.Combine(root, rel.Replace('/', '\\'));
        Directory.CreateDirectory(IOPath.GetDirectoryName(p)!);
        File.WriteAllBytes(p, content);
    }

    private static byte[] T(string s) => new UTF8Encoding(false).GetBytes(s);

    /// <summary>固定内容的示例图片（渐变色块）</summary>
    private static byte[] Png(double hue)
    {
        var dv = new DrawingVisual();
        using (var dc = dv.RenderOpen())
        {
            var a = FromHsv(hue, 0.55, 0.95);
            var b = FromHsv(hue + 0.1, 0.7, 0.6);
            dc.DrawRectangle(new LinearGradientBrush(a, b, 35), null, new Rect(0, 0, 160, 120));
        }
        var bmp = new RenderTargetBitmap(160, 120, 96, 96, PixelFormats.Pbgra32);
        bmp.Render(dv);
        var enc = new PngBitmapEncoder();
        enc.Frames.Add(BitmapFrame.Create(bmp));
        using var ms = new MemoryStream();
        enc.Save(ms);
        return ms.ToArray();
    }

    private static Color FromHsv(double h, double s, double v)
    {
        h = (h % 1 + 1) % 1 * 6;
        var i = (int)Math.Floor(h);
        var f = h - i;
        double p = v * (1 - s), q = v * (1 - s * f), t = v * (1 - s * (1 - f));
        var (r, g, b) = i switch { 0 => (v, t, p), 1 => (q, v, p), 2 => (p, v, t), 3 => (p, q, v), 4 => (t, p, v), _ => (v, p, q) };
        return Color.FromRgb((byte)(r * 255), (byte)(g * 255), (byte)(b * 255));
    }

    private static async Task Seed(string data)
    {
        var api = Api.Local;
        var ws = IOPath.Combine(data, "sample", "workspace");
        var ar = IOPath.Combine(data, "sample", "archive");
        Write(ws, "README.md", T("# LemuniDrive\n\nSelf-test sample workspace.\n"));
        Write(ws, "Documents/Q4 Report.md", T("# Q4 Report\n\n| Item | Value |\n|---|---|\n| Revenue | 1,280,000 |\n"));
        Write(ws, "Documents/Meeting Notes.txt", T("2026-12-01 weekly sync\n- storage migration\n- MCP tokens\n"));
        Write(ws, "Documents/Budget 2027.csv", T("month,amount\n2027-01,12000\n2027-02,13500\n"));
        Write(ws, "Documents/old-notes.txt", T("old notes\n"));
        Write(ws, "Photos/Harbor.png", Png(0.55));
        Write(ws, "Photos/Sunset.png", Png(0.05));
        Write(ws, "Photos/Forest.png", Png(0.3));
        Write(ws, "Photos/draft.png", Png(0.8));
        Write(ws, "Code/main.go", T("package main\n\nfunc main() {}\n"));
        Write(ws, "Code/build.ps1", T("Write-Host build\n"));
        Write(ws, "Installer.zip", Enumerable.Repeat((byte)0x5A, 2_400_000).ToArray());
        Write(ws, "Documents/Design Spec.pdf", Enumerable.Repeat((byte)0x25, 640_000).ToArray());
        Write(ws, "Documents/Roadmap.docx", Enumerable.Repeat((byte)0x31, 92_000).ToArray());
        Write(ws, "Documents/Sales 2026.xlsx", Enumerable.Repeat((byte)0x32, 48_000).ToArray());
        Write(ws, "Demo Video.mp4", Enumerable.Repeat((byte)0x00, 1_800_000).ToArray());
        Write(ws, "Theme Song.mp3", Enumerable.Repeat((byte)0x01, 420_000).ToArray());
        Write(ws, ".hidden-notes.txt", T("hidden\n"));
        Directory.CreateDirectory(IOPath.Combine(ws, "Empty"));
        Directory.CreateDirectory(IOPath.Combine(ws, "Videos"));
        Write(ws, "Presentation.pptx", Enumerable.Repeat((byte)0x11, 860_000).ToArray());
        Write(ar, "2025/summary.pdf", Enumerable.Repeat((byte)0x25, 120_000).ToArray());
        await api.Patch("/settings", Json.O("local_allowed_roots", Json.A(IOPath.Combine(data, "sample"))));
        await api.Post("/storages", Json.O("name", "Workspace", "driver", "local", "config", Json.O("root", ws)));
        await api.Post("/storages", Json.O("name", "Archive", "driver", "local", "config", Json.O("root", ar)));
        await api.Post("/fs/delete", Json.O("path", "/Workspace/Documents/old-notes.txt"));
        await api.Post("/fs/delete", Json.O("path", "/Workspace/Photos/draft.png"));
        var t = await api.Post("/tasks", Json.O("kind", "copy", "src", "/Workspace/Documents", "dst", "/Archive/Documents", "conflict", "overwrite"));
        try { await api.Get("/tasks/" + Api.Encode(t.Str("id")) + "/wait", Api.Q("timeout", "10"), 20000); }
        catch { }
        try { await api.Post("/tasks", Json.O("kind", "copy", "src", "/Workspace/Missing", "dst", "/Archive/Missing")); }
        catch { }
        await api.Post("/jobs", Json.O("name", "Nightly backup", "kind", "backup", "src", "/Workspace/Documents", "dst", "/Archive/Backups", "interval", 86400, "keep_count", 7, "enabled", true));
        await api.Post("/jobs", Json.O("name", "Photo sync", "kind", "sync", "src", "/Workspace/Photos", "dst", "/Archive/Photos", "cron", "0 2 * * *", "mirror", true, "enabled", true));
        // 示例账号的密码每次随机生成（只存在于临时数据目录里）
        string Pw() => "St-" + Guid.NewGuid().ToString("N");
        await api.Post("/admin/users", Json.O("username", "alice", "display_name", "Alice", "password", Pw()));
        var bob = await api.Post("/admin/users", Json.O("username", "bob", "display_name", "Bob", "password", Pw()));
        try { await api.Put($"/admin/users/{bob.Long("id")}/grants", Json.O("items", Json.A(Json.O("path", "/Workspace", "perm", "write"), Json.O("path", "/Archive/2025", "perm", "read")))); }
        catch { }
        await api.Post("/me/tokens", Json.O("name", "Claude Code", "scope", Json.O("storages", Json.A(Json.O("path", "/", "perm", "write")), "host_paths", new JArr(), "manage", false, "purge", false)));
        await api.Post("/me/tokens", Json.O("name", "Cursor", "scope", Json.O("storages", Json.A(Json.O("path", "/Workspace", "perm", "read")), "host_paths", new JArr(), "manage", true, "purge", false)));
        // 一个界面里的上传（管理服务器模式用；只画进度，不真正传输）
        LocalTransfers.Jobs.Add(new LocalJob { Kind = "upload", Name = "Holiday Video.mp4", Remote = "/Workspace/Videos", LocalPath = @"C:\Users\me\Videos\Holiday Video.mp4", Total = 734_003_200, Done = 281_018_368, Files = 1, Speed = 12_400_000 });
    }

    /// <summary>Windows 同步根实测（LEMUNI_SELFTEST_SYNCROOT=1）：守护进程注册 + 连接 → 资源管理器外壳注册 → 列表 → 移除，结果写进 report.json 的 integration</summary>
    private static void SyncRootIntegration(string data)
    {
        var sw = Stopwatch.StartNew();
        void Add(string name, string status, string detail) => Integration.Add(Json.O("name", name, "status", status, "detail", detail, "ms", sw.ElapsedMilliseconds));
        JObj? root = null;
        try
        {
            var list = Ui.Wait(Api.Local.Get("/fp/syncroots"), 30000);
            if (!list.Bool("supported"))
            {
                Add("syncroot.supported", "skipped", list.Str("reason"));
                return;
            }
            root = Ui.Wait(Api.Local.Post("/fp/syncroots", Json.O("name", "LemuniDrive SelfTest", "source", "/Workspace", "path", IOPath.Combine(data, "syncroot")), null, 60000), 70000);
            Add("syncroot.daemon", root.Bool("connected") ? "ok" : "failed", Json.Stringify(root));
            try
            {
                Ui.Wait(SyncRootShell.Register(root), 30000);
                var registered = SyncRootShell.Registered().Contains(SyncRootShell.IdFor(root.Str("id")), StringComparer.OrdinalIgnoreCase);
                Add("syncroot.shell", registered ? "ok" : "failed", registered ? "" : "GetCurrentSyncRoots 里没有找到");
            }
            catch (Exception e) { Add("syncroot.shell", "failed", e.GetType().Name + "：" + e.Message); }
            // 目录列举触发占位填充：根目录下应出现 Documents、Photos 等
            try
            {
                var names = Directory.GetFileSystemEntries(root.Str("path")).Select(IOPath.GetFileName).ToList();
                Add("syncroot.populate", names.Contains("Documents") ? "ok" : "failed", string.Join(", ", names));
                var f = IOPath.Combine(root.Str("path"), "README.md");
                var text = File.Exists(f) ? File.ReadAllText(f) : "";
                Add("syncroot.hydrate", text.Contains("LemuniDrive") ? "ok" : "failed", text.Length > 80 ? text.Substring(0, 80) : text);
            }
            catch (Exception e) { Add("syncroot.populate", "failed", e.Message); }
        }
        catch (Exception e) { Add("syncroot.daemon", "failed", Errors.Text(e)); }
        finally
        {
            if (root != null)
            {
                SyncRootShell.Unregister(root.Str("id"));
                try { Ui.Wait(Api.Local.Delete($"/fp/syncroots/{root.Str("id")}"), 30000); }
                catch (Exception e) { Add("syncroot.remove", "failed", e.Message); }
            }
        }
    }

    // ================= 页面与取图 =================

    private static string FileName(string name) => $"{name}.{lang}{(dark ? ".dark" : "")}";

    /// <summary>跑一页并记录结果：期间界面日志没有新错误为 ok，否则 failed</summary>
    private static void Page(string name, Action act)
    {
        if (only != null && name.IndexOf(only, StringComparison.OrdinalIgnoreCase) < 0) return;
        var file = FileName(name);
        var errors0 = Log.ErrorCount;
        var sw = Stopwatch.StartNew();
        var status = "ok";
        var detail = new List<string>();
        try { act(); }
        catch (Exception e)
        {
            status = "failed";
            detail.Add(e.GetType().Name + "：" + e.Message);
            Log.Error($"自测页面 {file} 出错：{e}");
        }
        var errors = Log.ErrorsSince(errors0).Where(x => !x.StartsWith("自测页面 ", StringComparison.Ordinal)).ToList();
        if (status == "ok" && errors.Count > 0)
        {
            status = "failed";
            detail.AddRange(errors.Take(6));
        }
        var entry = Json.O("name", name, "lang", lang, "theme", dark ? "dark" : "light", "status", status, "ms", sw.ElapsedMilliseconds);
        if (File.Exists(IOPath.Combine(dir, file + ".png"))) entry["file"] = file + ".png";
        else if (status == "ok")
        {
            entry["status"] = "failed";
            detail.Add("没有生成图片");
        }
        if (detail.Count > 0) entry["error"] = string.Join("\n", detail);
        Pages.Add(entry);
        Log.Info($"自测页面 {file}：{entry.Str("status")}（{sw.ElapsedMilliseconds} ms）");
    }

    private static void ShotMain(string name, bool idle = true)
    {
        var frame = mainHost!.Frame;
        if (idle) WaitIdle(frame, MainSize);
        else
        {
            Settle(frame, MainSize);
            Ui.Pump(300);
            Settle(frame, MainSize);
        }
        Shot(FileName(name), mainHost, MainSize);
    }

    /// <summary>
    /// 侧栏与账号型存储的示例（CI 上连不了真实网盘）：一个腾讯云账号型存储（3 个存储桶）、一个需要重新登录的 S3 存储。
    /// 只加进界面的汇总数据，不建真实存储；点开时由自测直接给条目（ShowForTest）。
    /// </summary>
    private static void AddSampleRoots()
    {
        AppState.RootEntries.RemoveAll(e => e.Str("name") is "TencentCloud" or "BuildArtifacts");
        AppState.RootEntries.Add(Json.O("name", "TencentCloud", "path", "/TencentCloud", "is_dir", true, "kind", "storage", "driver", "cos_account", "status", "ok"));
        AppState.RootEntries.Add(Json.O("name", "BuildArtifacts", "path", "/BuildArtifacts", "is_dir", true, "kind", "storage", "driver", "s3", "status", "auth_expired"));
        AppState.Caps["TencentCloud"] = Json.O("buckets", 3);
    }

    private static List<JObj> SampleBuckets() => new()
    {
        Json.O("name", "release-cdn", "path", "/TencentCloud/release-cdn", "is_dir", true, "extra", Json.O("region", "ap-shanghai", "storage_class", "STANDARD", "created", "2025-03-18T08:12:00Z")),
        Json.O("name", "backup-archive", "path", "/TencentCloud/backup-archive", "is_dir", true, "extra", Json.O("region", "ap-guangzhou", "storage_class", "ARCHIVE", "created", "2024-11-02T02:40:00Z")),
        Json.O("name", "media-assets", "path", "/TencentCloud/media-assets", "is_dir", true, "extra", Json.O("region", "ap-beijing", "storage_class", "STANDARD_IA", "created", "2026-06-21T10:05:00Z")),
    };

    /// <summary>单个元素：宽度固定；height 为 0 时按内容高度（最高 1200）</summary>
    private static void ShotRaw(string name, FrameworkElement view, double width, double height)
    {
        var host = dialogHost!;
        var size = new Size(width, height > 0 ? height : 400);
        host.Set(view, size);
        WaitIdle(host.Frame, size);
        if (height <= 0) size = host.Fit(width, 1200);
        Shot(FileName(name), host, size);
        host.Clear();
    }

    /// <summary>
    /// 打开分享链接（docs/spec.md §8.4）各状态：加载、目录树、已选（两个链接）、跨网盘提示、需要提取码、已失效、不支持、需要人工验证、
    /// 没有同网盘登录存储。CI 上连不了真实网盘，接口换成固定数据（FakeShares）。
    /// </summary>
    private static void SharePages()
    {
        var saved = ShareOpenDialog.Source;
        var zh = L.IsZh;
        var baidu = "https://pan.baidu.com/s/1Lm3XyZ8QwErTy7uIoP9aS";
        var baiduText = (zh ? "链接：" : "Link: ") + baidu + (zh ? " 提取码：8k2m 复制这段内容后打开百度网盘手机 App，操作更方便哦" : " code: 8k2m");
        var aliText = "https://www.alipan.com/s/7QwErTy9UiOp";
        void Run(string name, FakeShares fake, string text, Action<ShareOpenDialog>? after = null, bool noIdle = false)
        {
            ShareOpenDialog.Source = fake;
            ShareOpenDialog.AfterOpen = after;
            dialogNoIdle = noIdle;
            try { Page(name, () => ExpectDialog(name, () => ShareOpenDialog.Open(text))); }
            finally
            {
                ShareOpenDialog.Source = saved;
                ShareOpenDialog.AfterOpen = null;
                dialogNoIdle = false;
            }
        }
        Prefs.SetShareDir("BaiduPan", zh ? "/来自分享" : "/From shares");
        Run("dialog-share-loading", new FakeShares(FakeShares.BaiduLink(baidu, true)) { Hang = true }, baiduText, noIdle: true);
        Run("dialog-share-tree", new FakeShares(FakeShares.BaiduLink(baidu, true)), baiduText, d => d.ExpandForTest(zh ? "视频教程" : "Video Lessons"));
        Run("dialog-share-selected", new FakeShares(FakeShares.BaiduLink(baidu, true), Json.O("provider", "aliyundrive", "provider_name", zh ? "阿里云盘" : "Aliyun Drive", "supported", true, "url", aliText, "id", "7QwErTy9UiOp", "has_password", false)),
            baiduText + "\n" + aliText, d =>
            {
                var v = zh ? "/视频教程" : "/Video Lessons";
                d.ExpandForTest(zh ? "视频教程" : "Video Lessons");
                d.CheckForTest(v, true);
                d.CheckForTest(v + (zh ? "/03 实战.mp4" : "/03 Practice.mp4"), false);
                d.CheckForTest(zh ? "/项目说明.pdf" : "/Project Brief.pdf", true);
                d.CheckForTest(zh ? "/设计稿" : "/Designs", true);
            });
        Run("dialog-share-cross", new FakeShares(FakeShares.BaiduLink(baidu, true)), baiduText, d =>
        {
            d.CheckForTest(zh ? "/素材包.zip" : "/Assets.zip", true);
            d.CheckForTest(zh ? "/项目说明.pdf" : "/Project Brief.pdf", true);
            d.SetTarget("/Workspace/Inbox");
        });
        Run("dialog-share-password", new FakeShares(FakeShares.BaiduLink(baidu, false)) { Error = new ApiError(400, "share_password_required", zh ? "这个分享需要提取码" : "This share needs an access code") }, baidu);
        Run("dialog-share-expired", new FakeShares(FakeShares.BaiduLink(baidu, true)) { Error = new ApiError(410, "share_unavailable", zh ? "分享已于 2026-11-30 过期" : "The share expired on 2026-11-30") }, baiduText);
        Run("dialog-share-unsupported", new FakeShares(Json.O("provider", "xunlei", "provider_name", zh ? "迅雷云盘" : "Thunder Cloud", "supported", false, "url", "https://pan.xunlei.com/s/VNa1b2C3d4E5f6G7", "id", "VNa1b2C3d4E5f6G7", "has_password", false)),
            "https://pan.xunlei.com/s/VNa1b2C3d4E5f6G7");
        Run("dialog-share-verify", new FakeShares(FakeShares.BaiduLink(baidu, true)) { Error = new ApiError(403, "verification_required", zh ? "网盘要求完成验证" : "Verification required") }, baiduText);
        Run("dialog-share-anonymous", new FakeShares(Json.O("provider", "quark", "provider_name", zh ? "夸克网盘" : "Quark", "supported", true, "url", "https://pan.quark.cn/s/3f8e2a1b9c0d", "id", "3f8e2a1b9c0d", "has_password", false)) { Anonymous = true },
            "https://pan.quark.cn/s/3f8e2a1b9c0d");
    }

    /// <summary>
    /// 访问链接（docs/spec.md §8.5 第 4 条）：生成对话框的私有读默认（带签名、1 小时）、生成结果（地址、过期时间、二维码）、私有读选不带签名的警告、
    /// 公共读默认（不带签名）、权限未知 + S3 上限 7 天 + 手填域名不能签名、自定义有效期超限；导出对话框与截断提示。接口用固定数据（FakePublicLinks）。
    /// 另核对菜单入口规则：按驱动声明的 links 出现，远程服务器的存储按它的驱动查，旧内核只给「分享…」。
    /// </summary>
    private static void LinkPages(MainWindow w)
    {
        var saved = PublicLinkDialog.Source;
        var zh = L.IsZh;
        var file = Json.O("name", zh ? "发布说明.pdf" : "Release Notes.pdf", "path", zh ? "/TencentCloud/release-cdn/文档/发布说明.pdf" : "/TencentCloud/release-cdn/docs/Release Notes.pdf", "is_dir", false, "size", 482_133);
        var dir = Json.O("name", zh ? "安装包" : "installers", "path", "/TencentCloud/release-cdn/" + (zh ? "安装包" : "installers"), "is_dir", true);
        var s3file = Json.O("name", "build-1207.zip", "path", "/BuildArtifacts/nightly/build-1207.zip", "is_dir", false, "size", 73_400_320);
        void Create(string name, FakePublicLinks fake, JObj entry, Action<PublicLinkDialog>? after = null)
        {
            PublicLinkDialog.Source = fake;
            PublicLinkDialog.AfterLoad = after;
            try { Page(name, () => ExpectDialog(name, () => PublicLinkDialog.Open(entry))); }
            finally
            {
                PublicLinkDialog.Source = saved;
                PublicLinkDialog.AfterLoad = null;
            }
        }
        void Export(string name, FakePublicLinks fake, JObj entry, Action<ExportLinksDialog>? after = null)
        {
            PublicLinkDialog.Source = fake;
            ExportLinksDialog.AfterLoad = after;
            try { Page(name, () => ExpectDialog(name, () => ExportLinksDialog.Open(entry))); }
            finally
            {
                PublicLinkDialog.Source = saved;
                ExportLinksDialog.AfterLoad = null;
            }
        }
        Prefs.LinkExpiry = "";
        Create("dialog-link-create", FakePublicLinks.Cos(false), file);
        Create("dialog-link-result", FakePublicLinks.Cos(false), file, d =>
        {
            d.Form!.SetExpiryForTest("custom", "40", "m");
            d.Generate();
        });
        Create("dialog-link-private-unsigned", FakePublicLinks.Cos(false), file, d =>
        {
            d.Form!.SetSignedForTest(false);
            d.Generate();
        });
        Create("dialog-link-public", FakePublicLinks.Cos(true), file, d =>
        {
            d.Form!.SetDomainForTest("cdn.example.com");
            d.Generate();
        });
        Create("dialog-link-s3-manual", FakePublicLinks.S3(), s3file, d => d.Form!.SetDomainForTest("dl.example.com"));
        Create("dialog-link-s3-too-long", FakePublicLinks.S3(), s3file, d =>
        {
            d.Form!.SetExpiryForTest("custom", "10", "d");
            d.Generate();
        });
        Prefs.LinkExpiry = "";
        Export("dialog-link-export", FakePublicLinks.Cos(false), dir, d => d.SetFormatForTest("csv"));
        Export("dialog-link-export-truncated", FakePublicLinks.Cos(true), dir, d => d.ShowDoneForTest(100000, true, IOPath.Combine(IOPath.GetTempPath(), LinkLogic.ExportFileName(dir.Str("path"), "txt"))));

        // 菜单入口规则（与 FilesPane.Menu 同一套判断）
        Page("link-menu-rules", () =>
        {
            var drivers = AppState.Drivers;
            LinkCaps.Note("/", AppState.RootEntries);
            LinkCaps.Note("/HomeServer", new List<JObj> { Json.O("name", "Pan", "path", "/HomeServer/Pan", "kind", "storage", "driver", "baidu") });
            var problems = new List<string>();
            void Expect(string path, bool share, bool pub)
            {
                var got = LinkCaps.For(path, drivers);
                if (got.Share != share || got.Public != pub) problems.Add($"{path}：分享 {got.Share} 访问链接 {got.Public}，应为 {share} / {pub}");
            }
            if (LinkCaps.Declared(drivers))
            {
                Expect("/TencentCloud/release-cdn/a.pdf", false, true);
                Expect("/BuildArtifacts/x.zip", false, true);
                Expect("/Workspace/README.md", false, false);
                Expect("/HomeServer/Pan/a.mp4", true, false);
            }
            else problems.Add("驱动表里没有 links 字段（内核太旧？）");
            if (problems.Count > 0) throw new InvalidOperationException(string.Join("；", problems));
            // 三份右键菜单并排：对象存储的文件（生成访问链接）、对象存储的目录（导出访问链接）、远程服务器上的网盘文件（分享…）
            var pane = w.CurrentPane!;
            FrameworkElement Menu(JObj e)
            {
                var panel = new StackPanel { Margin = new Thickness(0, 4, 0, 4), Width = 250 };
                foreach (var spec in pane.MenuForTest(new List<JObj> { e }))
                    if (spec != null && K.MenuItemOf(spec) is UIElement item) panel.Children.Add(item);
                return K.Top(K.Box(panel, TK.Elevated, 8, TK.Border, new Thickness(0), new Thickness(1)));
            }
            var pan = Json.O("name", "a.mp4", "path", "/HomeServer/Pan/a.mp4", "is_dir", false);
            ShotRaw("link-menu-rules", K.Pad(K.Row(16, Menu(file), Menu(dir), Menu(pan)), 16), 830, 0);
        });
    }

    /// <summary>我的分享（docs/spec.md §8.5 第 4 条）：列表 + 某个存储列出失败的提示；侧栏「活动」里的入口（有声明 share 的存储时）</summary>
    private static void MySharesPages(MainWindow w)
    {
        var saved = MySharesPage.Source;
        var sample = Json.O("name", "BaiduNetdisk", "path", "/BaiduNetdisk", "is_dir", true, "kind", "storage", "driver", "baidu", "status", "ok");
        AppState.RootEntries.Add(sample);
        AppState.Changed.Notify();
        try
        {
            MySharesPage.Source = new FakeMyShares(true);
            Page("shares", () =>
            {
                w.Navigate("shares");
                ShotMain("shares");
                w.Navigate("files", "/Workspace");
            });
        }
        finally
        {
            MySharesPage.Source = saved;
            AppState.RootEntries.Remove(sample);
            AppState.Changed.Notify();
        }
    }

    /// <summary>
    /// 删除确认框（docs/spec.md §8.3）：自带回收站、模拟回收站（i 的说明展开）、多个存储方式不同（点名存储）、回收站已关闭。
    /// /fs/delete-info 的返回用固定数据（CI 上没有真实网盘）。
    /// </summary>
    private static void DeletePages()
    {
        var zh = L.IsZh;
        JObj It(string p, string mode) => Json.O("path", p, "mode", mode, "days", mode == "off" ? 0 : 30, "can_purge", true);
        JObj Info(string mode, params JObj[] items) => Json.O("mode", mode, "days", mode == "off" ? 0 : 30, "can_purge", true, "items", new JArr(items));
        JObj F(string path) => Json.O("name", UPath.Base(path), "path", path, "is_dir", false);
        var report = zh ? "/BaiduPan/文档/第四季度报告.md" : "/BaiduPan/Documents/Q4 Report.md";
        var bucket = zh ? "/Archive/备份/2026-11.tar" : "/Archive/Backups/2026-11.tar";
        void Run(string name, List<JObj> items, JObj info, bool expand = false, bool purge = false)
        {
            DeleteDialog.ExpandNoteForTest = expand;
            try { Page(name, () => ExpectDialog(name, () => DeleteDialog.Ask(items, info, purge))); }
            finally { DeleteDialog.ExpandNoteForTest = false; }
        }
        Run("dialog-delete-native", new() { F(report) }, Info("native", It(report, "native")));
        Run("dialog-delete-emulated", new() { F(bucket) }, Info("emulated", It(bucket, "emulated")), expand: true);
        Run("dialog-delete-mixed", new() { F(report), F(bucket), F("/R2/site.zip") },
            Info("mixed", It(report, "native"), It(bucket, "emulated"), It("/R2/site.zip", "emulated")), expand: true);
        Run("dialog-delete-off", new() { F(bucket), F("/R2/site.zip") }, Info("off", It(bucket, "off"), It("/R2/site.zip", "off")), purge: true);
    }

    private static bool dialogNoIdle;

    private static void ExpectDialog(string name, Action open)
    {
        expectDialog = name;
        dialogShot = false;
        try { open(); }
        finally { expectDialog = null; }
        if (!dialogShot) throw new InvalidOperationException("没有弹出对话框");
    }

    /// <summary>Dialog.ShowModal 的自测钩子：把对话框内容取下来离屏渲染（窗口本身从不显示）</summary>
    private static void OnDialog(Dialog d)
    {
        var name = expectDialog;
        if (name == null || dialogShot || d.Content is not FrameworkElement content) return;
        d.Content = null;
        var host = dialogHost!;
        var height = double.IsNaN(d.Height) ? 0 : d.Height;
        var size = new Size(d.Width, height > 0 ? height : 400);
        host.Set(content, size);
        // 窗口本身从不显示，它的 Loaded 不会来；对话框在 Loaded 里取数据，这里补发一次
        Ui.DoEvents();
        d.RaiseEvent(new RoutedEventArgs(FrameworkElement.LoadedEvent, d));
        if (dialogNoIdle)
        {
            Settle(host.Frame, size);
            Ui.Pump(300);
            Settle(host.Frame, size);
        }
        else WaitIdle(host.Frame, size);
        if (height <= 0) size = host.Fit(d.Width, 1000);
        Shot(FileName(name), host, size);
        host.Clear();
        dialogShot = true;
    }

    /// <summary>等页面安静下来：没有可见的加载指示（连续几次检查），最多等 timeoutMs</summary>
    private static void WaitIdle(FrameworkElement root, Size size, int timeoutMs = 20000)
    {
        var end = DateTime.UtcNow.AddMilliseconds(timeoutMs);
        var quiet = 0;
        while (DateTime.UtcNow < end)
        {
            Settle(root, size);
            if (HasSpinner(root) || ThumbCache.Pending > 0) quiet = 0;
            else if (++quiet >= 3) break;
            Thread.Sleep(60);
        }
        Ui.Pump(200);
        Settle(root, size);
    }

    private static bool HasSpinner(DependencyObject d)
    {
        if (d is Spinner { IsVisible: true }) return true;
        var n = VisualTreeHelper.GetChildrenCount(d);
        for (var i = 0; i < n; i++)
            if (HasSpinner(VisualTreeHelper.GetChild(d, i))) return true;
        return false;
    }

    private static void Settle(FrameworkElement root, Size size)
    {
        for (var i = 0; i < 3; i++)
        {
            Ui.DoEvents();
            root.Measure(size);
            root.Arrange(new Rect(size));
            root.UpdateLayout();
        }
    }

    private static void Shot(string file, OffscreenHost host, Size size)
    {
        var frame = host.Frame;
        host.Resize(size);
        Settle(frame, size);
        var rtb = new RenderTargetBitmap((int)Math.Ceiling(size.Width), (int)Math.Ceiling(size.Height), 96, 96, PixelFormats.Pbgra32);
        var bg = new DrawingVisual();
        using (var dc = bg.RenderOpen()) dc.DrawRectangle(Theme.BrushOf(Theme.Bg), null, new Rect(size));
        rtb.Render(bg);
        rtb.Render(frame);
        var enc = new PngBitmapEncoder();
        enc.Frames.Add(BitmapFrame.Create(rtb));
        using (var fs = File.Create(IOPath.Combine(dir, file + ".png"))) enc.Save(fs);
        shots++;
    }

    // ================= 报告 =================

    private static void WriteReport(bool ok, TimeSpan elapsed, Dictionary<string, List<string>> missing)
    {
        var counts = new JObj();
        foreach (var g in Pages.Objs().GroupBy(p => p.Str("status"))) counts[g.Key] = g.Count();
        var mk = new JObj();
        foreach (var kv in missing) mk[kv.Key] = Json.A(kv.Value);
        JArr unknown, icons;
        lock (L.Unknown) unknown = Json.A(L.Unknown.OrderBy(k => k, StringComparer.Ordinal));
        lock (Icons.Missing) icons = Json.A(Icons.Missing.OrderBy(k => k, StringComparer.Ordinal));
        var report = Json.O(
            "ok", ok,
            "ui", "windows",
            "version", AppInfo.Version,
            "core_version", AppState.Hello?.Version ?? "",
            "os", AppInfo.OsVersion,
            "seconds", Math.Round(elapsed.TotalSeconds, 1),
            "images", shots,
            "counts", counts,
            "missing_keys", mk,
            "unknown_keys", unknown,
            "missing_icons", icons,
            "problems", Json.A(Problems),
            "integration", Integration,
            "drivers", DriverNotes,
            "ui_errors", Log.ErrorCount,
            "pages", Pages);
        try { File.WriteAllText(IOPath.Combine(dir, "report.json"), Json.Pretty(report), new UTF8Encoding(false)); }
        catch (Exception e) { Console.WriteLine("写 report.json 失败：" + e.Message); }
    }

    private static void CopyCoreLog(string data)
    {
        try
        {
            var logs = IOPath.Combine(data, "logs");
            if (!Directory.Exists(logs)) return;
            foreach (var f in Directory.GetFiles(logs, "*.log")) File.Copy(f, IOPath.Combine(dir, "core-" + IOPath.GetFileName(f)), true);
        }
        catch { }
    }
}

/// <summary>
/// 离屏宿主：一个从不显示的 HwndSource（WS_POPUP 不带 WS_VISIBLE，不进任务栏、不抢焦点），让挂上去的元素有 PresentationSource，
/// Loaded 事件与 IsVisible 和真窗口里一样；取图用 RenderTargetBitmap，与屏幕无关。
/// </summary>
internal sealed class OffscreenHost : IDisposable
{
    private readonly HwndSource source;
    public readonly Border Frame = new();

    public OffscreenHost()
    {
        var p = new HwndSourceParameters("LemuniDriveSelfTest")
        {
            WindowStyle = unchecked((int)0x80000000),
            ExtendedWindowStyle = 0x08000000 | 0x00000080,
            PositionX = -32000,
            PositionY = -32000,
            Width = 1,
            Height = 1,
        };
        source = new HwndSource(p) { SizeToContent = SizeToContent.WidthAndHeight };
        Frame.SetResourceReference(Border.BackgroundProperty, TK.Bg);
        Frame.SetResourceReference(TextElement.ForegroundProperty, TK.Text);
        Frame.SetResourceReference(TextElement.FontFamilyProperty, TK.UiFont);
        TextElement.SetFontSize(Frame, Theme.UiSize);
        TextOptions.SetTextFormattingMode(Frame, TextFormattingMode.Display);
        Frame.UseLayoutRounding = true;
        Frame.SnapsToDevicePixels = true;
        source.RootVisual = Frame;
    }

    public void Set(FrameworkElement content, Size size)
    {
        // 应用资源变化只通知 Window 里的元素，这个 HwndSource 的根收不到深浅色切换：每次挂内容时按当前外观直接设
        Frame.Background = Theme.BrushOf(Theme.Bg);
        TextElement.SetForeground(Frame, Theme.BrushOf(Theme.Text));
        if (!ReferenceEquals(Frame.Child, content))
        {
            Frame.Child = null;
            Region.Detach(content);
            Frame.Child = content;
        }
        Resize(size);
    }

    public void Resize(Size size)
    {
        Frame.Width = size.Width;
        Frame.Height = size.Height;
    }

    /// <summary>宽度固定、高度按内容（不超过 maxHeight）</summary>
    public Size Fit(double width, double maxHeight)
    {
        Frame.Height = double.NaN;
        Frame.Width = width;
        Frame.Measure(new Size(width, double.PositiveInfinity));
        var h = Math.Min(maxHeight, Math.Max(80, Math.Ceiling(Frame.DesiredSize.Height)));
        var size = new Size(width, h);
        Resize(size);
        return size;
    }

    public void Clear() => Frame.Child = null;

    public void Dispose()
    {
        try
        {
            Frame.Child = null;
            source.RootVisual = null;
            source.Dispose();
        }
        catch { }
    }
}

/// <summary>自测用的分享接口：固定的链接与分享内容（中英文各一套名字），可设定返回错误或一直不返回（加载中）</summary>
internal sealed class FakeShares : IShareSource
{
    private readonly JArr links;
    public ApiError? Error;
    public bool Hang;
    public bool Anonymous;

    public FakeShares(params JObj[] links) { this.links = new JArr(links); }

    public static JObj BaiduLink(string url, bool hasPassword) => Json.O("provider", "baidu", "provider_name", L.IsZh ? "百度网盘" : "Baidu Netdisk", "supported", true, "url", url, "id", "1Lm3XyZ8QwErTy7uIoP9aS", "has_password", hasPassword, "sub_path", "");

    public Task<JObj> Parse(string text) => Task.FromResult(Json.O("links", links));

    public Task<JObj> Inspect(JObj body)
    {
        if (Hang) return new TaskCompletionSource<JObj>().Task;
        if (Error != null) return Task.FromException<JObj>(Error);
        var zh = L.IsZh;
        var link = links.Objs().ElementAtOrDefault(body.Int("index")) ?? links.Objs().First();
        var path = body.Str("path", "/");
        var cursor = body.Str("cursor");
        static JObj F(string p, long size, string mod) => Json.O("path", p, "name", UPath.Base(p), "is_dir", false, "size", size, "mod_time", mod, "id", "f" + p.GetHashCode().ToString("x"));
        static JObj D(string p, string mod) => Json.O("path", p, "name", UPath.Base(p), "is_dir", true, "size", -1, "mod_time", mod, "id", "d" + p.GetHashCode().ToString("x"));
        string N(string z, string e) => zh ? z : e;
        var video = "/" + N("视频教程", "Video Lessons");
        var entries = new JArr();
        var next = "";
        if (path == "/")
        {
            entries.Add(D("/" + N("设计稿", "Designs"), "2026-11-20T08:12:00Z"));
            entries.Add(D(video, "2026-11-22T13:40:00Z"));
            entries.Add(D("/" + N("文档", "Documents"), "2026-11-25T02:05:00Z"));
            entries.Add(F("/" + N("项目说明.pdf", "Project Brief.pdf"), 2_481_000, "2026-11-26T09:30:00Z"));
            entries.Add(F("/" + N("素材包.zip", "Assets.zip"), 1_268_000_000, "2026-11-27T11:02:00Z"));
            entries.Add(F("/" + N("封面.png", "Cover.png"), 3_150_000, "2026-11-27T11:05:00Z"));
            entries.Add(F("/README.md", 4_200, "2026-11-28T01:00:00Z"));
        }
        else if (path == video && cursor.Length == 0)
        {
            entries.Add(F(video + N("/01 入门.mp4", "/01 Basics.mp4"), 440_000_000, "2026-11-21T10:00:00Z"));
            entries.Add(F(video + N("/02 进阶.mp4", "/02 Advanced.mp4"), 536_000_000, "2026-11-21T10:20:00Z"));
            entries.Add(F(video + N("/03 实战.mp4", "/03 Practice.mp4"), 818_000_000, "2026-11-21T10:40:00Z"));
            entries.Add(D(video + N("/字幕", "/Subtitles"), "2026-11-21T11:00:00Z"));
            next = "p2";
        }
        else if (path == video)
        {
            entries.Add(F(video + N("/04 总结.mp4", "/04 Summary.mp4"), 210_000_000, "2026-11-21T11:20:00Z"));
        }
        else entries.Add(F(path + "/" + N("说明.txt", "notes.txt"), 1_024, "2026-11-20T08:00:00Z"));
        var canSave = Anonymous ? new JArr() : Json.A("BaiduPan");
        return Task.FromResult(Json.O(
            "provider", link.Str("provider"), "provider_name", link.Str("provider_name"), "link", link.Str("url"),
            "info", Json.O("title", N("2026 年度项目资料", "2026 Project Files"), "owner", "lemon***", "created", "2026-11-28T09:30:00Z",
                "expires", Anonymous ? null : "2026-12-28T09:30:00Z", "file_count", 128, "total_size", 3_612_000_000L),
            "path", path, "entries", entries, "next_cursor", next, "truncated", next.Length > 0,
            "stats", Json.O("files", entries.Objs().Count(e => !e.Bool("is_dir")), "dirs", entries.Objs().Count(e => e.Bool("is_dir")), "size", entries.Objs().Sum(e => Math.Max(0, e.Long("size")))),
            "opened_via", Anonymous ? "anonymous" : "BaiduPan", "can_save_to", canSave));
    }

    public Task<JObj> Save(JObj body) => Task.FromResult(Json.O("task", Json.O("id", "selftest-share", "state", "queued", "spec", Json.O("kind", "share_save", "dst", body.Str("target")))));
}

/// <summary>自测用的访问链接接口：腾讯云 COS（多个域名、CDN 不能签名、不限有效期）或 S3（最长 7 天、手填域名不能签名、权限未知）</summary>
internal sealed class FakePublicLinks : IPublicLinkSource
{
    private readonly JObj info;

    private FakePublicLinks(JObj info) { this.info = info; }

    private static JObj D(string host, string kind, bool signable, bool def = false, string note = "", string noteEn = "") =>
        Json.O("host", host, "scheme", "https", "kind", kind, "signable", signable, "default", def, "note", note, "note_en", noteEn);

    public static FakePublicLinks Cos(bool isPublic) => new(Json.O(
        "public", isPublic, "public_source", "bucket_acl",
        "domains", Json.A(
            D("release-cdn-1250000000.cos.ap-shanghai.myqcloud.com", "default", true, true),
            D("release-cdn-1250000000.cos.accelerate.myqcloud.com", "accelerate", true, false, "全球加速按流量另外计费。", "Global acceleration is billed separately by traffic."),
            D("assets.example.com", "custom_origin", true),
            D("cdn.example.com", "cdn", false, false, "CDN 鉴权密钥拿不到，只能生成不带签名的地址；经 CDN 访问时以桶权限为准。", "The CDN auth key is not available, so only unsigned links; access through the CDN follows the bucket permission.")),
        "max_expires_seconds", 0,
        "warnings", Json.A("未开启静态网站，未列出静态网站域名"),
        "warnings_en", Json.A("Static website hosting is off; no website domain listed")));

    public static FakePublicLinks S3() => new(Json.O(
        "public", null,
        "domains", Json.A(
            D("build-artifacts.s3.us-west-2.amazonaws.com", "default", true, true),
            D("dl.example.com", "manual", false, false, "在存储设置「访问域名」里手填。S3 签名绑定主机，手填域名只能生成不带签名的地址。", "Entered in the storage's Access domains setting. S3 signatures are bound to the host, so a manual domain gives unsigned links only.")),
        "max_expires_seconds", 604800,
        "warnings", Json.A("密钥没有读取桶策略的权限（s3:GetBucketPolicy），无法判断是否公共读"),
        "warnings_en", Json.A("The key cannot read the bucket policy (s3:GetBucketPolicy); public access is unknown")));

    public Task<JObj> Info(string path) => Task.FromResult(info);

    public Task<JObj> Create(JObj body)
    {
        var host = body.Str("domain");
        if (host.Length == 0) host = info.ArrOrEmpty("domains").Objs().First().Str("host");
        var key = string.Join("/", UPath.Segments(body.Str("path")).Skip(2).Select(Api.Encode));
        var url = "https://" + host + "/" + key;
        var r = Json.O("domain", host, "signed", body.Bool("signed"), "public", info["public"]);
        if (body.Bool("signed"))
        {
            var exp = DateTime.UtcNow.AddSeconds(body.Long("expires_seconds"));
            var start = 1765700000L;
            url += $"?q-sign-algorithm=sha1&q-ak=AKIDselftestEXAMPLE&q-sign-time={start};{start + body.Long("expires_seconds")}&q-key-time={start};{start + body.Long("expires_seconds")}&q-header-list=&q-url-param-list=&q-signature=3f6c2a9d8e1b4c7a5f0e9d2c1b8a7f6e5d4c3b2a";
            r["expires"] = Fmt.Rfc3339(exp);
        }
        r["url"] = url;
        return Task.FromResult(r);
    }
}

/// <summary>自测用的「我的分享」：几条固定分享（含永久有效、多项、没有提取码），可带一条列出失败</summary>
internal sealed class FakeMyShares : IMySharesSource
{
    private readonly bool withError;

    public FakeMyShares(bool withError) { this.withError = withError; }

    public Task<JObj> List()
    {
        var zh = L.IsZh;
        string N(string z, string e) => zh ? z : e;
        var items = Json.A(
            Json.O("id", "s1", "storage", "BaiduNetdisk", "url", "https://pan.baidu.com/s/1Lm3XyZ8QwErTy7uIoP9aS", "password", "8k2m",
                "paths", Json.A("/BaiduNetdisk/" + N("项目资料/2026 年度报告.pdf", "Projects/Annual Report 2026.pdf")), "created", "2026-12-12T08:30:00Z", "expires", "2026-12-19T08:30:00Z"),
            Json.O("id", "s2", "storage", "BaiduNetdisk", "url", "https://pan.baidu.com/s/1Qw8eRt5YuI2oPaS3dF4gH", "password", "x7p4",
                "paths", Json.A("/BaiduNetdisk/" + N("照片/海边", "Photos/Seaside"), "/BaiduNetdisk/" + N("照片/山谷", "Photos/Valley"), "/BaiduNetdisk/" + N("照片/城市", "Photos/City")),
                "created", "2026-12-10T14:05:00Z", "expires", "0001-01-01T00:00:00Z"),
            Json.O("id", "s3", "storage", "AliyunDrive", "url", "https://www.alipan.com/s/7QwErTy9UiOp", "password", "",
                "paths", Json.A("/AliyunDrive/" + N("视频教程", "Video Lessons")), "created", "2026-12-01T03:00:00Z", "expires", "2026-12-31T03:00:00Z"),
            Json.O("id", "s4", "storage", "OneDrive", "url", "https://1drv.ms/f/s!AmExampleSelfTestShare", "password", "",
                "paths", Json.A("/OneDrive/Design/brand-kit.zip"), "created", "2026-11-28T09:12:00Z"));
        var errors = withError
            ? Json.A(Json.O("storage", "Quark", "code", "auth_expired", "message", N("登录已过期，请重新登录这个存储", "Sign-in expired; sign in to this storage again")))
            : new JArr();
        return Task.FromResult(Json.O("items", items, "errors", errors));
    }

    public Task Cancel(string storage, string id) => Task.CompletedTask;
}
