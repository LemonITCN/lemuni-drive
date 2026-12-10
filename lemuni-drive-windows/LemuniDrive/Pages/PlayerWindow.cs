using System.IO;
using System.Runtime.InteropServices;
using System.Text;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Interop;
using System.Windows.Media;
using Microsoft.Web.WebView2.Core;
using Microsoft.Web.WebView2.Wpf;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 在线播放窗口（docs/spec.md §15.6）：POST /fs/play 取原文件与网盘转码流的地址，用 WebView2 里的 video 元素边下边播，不先下载整份文件。
/// 为什么用 WebView2：WPF 的 MediaElement 不能播 HLS（m3u8），Windows.Media.Playback.MediaPlayer 能播但画面要经 D3D 共享表面或
/// XAML Islands 才能放进 WPF；WebView2 本来就是依赖（内嵌登录页），Chromium 媒体栈带 H.264 / AAC。HLS：运行库原生能播时直接播
/// （Chromium 142 起），否则加载嵌入程序集的 hls.js 精简版（经 MediaSource 播放）。页面与 hls.js 都挂在播放地址的同一个源下
/// （WebResourceRequested 直接返回，不经过网络），媒体请求是同源的，
/// 不涉及跨域与本机网络访问限制。全屏与画中画（置顶小窗）由窗口切换。
/// </summary>
internal sealed class PlayerWindow : Window
{
    private static Task<CoreWebView2Environment>? envTask;

    private readonly JObj entry;
    private readonly Api api;
    private readonly string? serverBase;
    private readonly Action download;
    private readonly Border body = new() { Background = Brushes.Black };
    private WebView2? view;
    private PlayInfo? info;
    private string mode = "normal";
    private Rect normalBounds;
    private WindowState normalState;
    private double aspect = 16.0 / 9;

    /// <summary>打开播放窗口。serverBase：管理远程服务器时为服务器对外地址（播放地址用 path 拼在它后面），本机为 null</summary>
    public static void Play(JObj entry, Api api, string? serverBase, Action download)
    {
        var w = new PlayerWindow(entry, api, serverBase, download);
        w.Show();
        w.Activate();
    }

    private PlayerWindow(JObj entry, Api api, string? serverBase, Action download)
    {
        this.entry = entry;
        this.api = api;
        this.serverBase = string.IsNullOrEmpty(serverBase) ? null : serverBase;
        this.download = download;
        var audio = PlayLogic.IsAudio(entry.Str("name"));
        Title = entry.Str("name");
        Width = audio ? 560 : 960;
        Height = audio ? 320 : 600;
        MinWidth = 360;
        MinHeight = 220;
        WindowStartupLocation = WindowStartupLocation.CenterScreen;
        Background = Brushes.Black;
        SetResourceReference(ForegroundProperty, TK.Text);
        SetResourceReference(FontFamilyProperty, TK.UiFont);
        FontSize = Theme.UiSize;
        if (AppIcon.Image is { } icon) Icon = icon;
        SourceInitialized += (_, _) => Theme.ApplyWindowFrame(this);
        body.Child = Spinner();
        Content = body;
        Loaded += (_, _) => Ui.Run(Start);
        PreviewKeyDown += (_, e) =>
        {
            if (e.Key == Key.Escape && mode != "normal")
            {
                SetMode("normal");
                e.Handled = true;
            }
        };
        Closed += (_, _) =>
        {
            try { view?.Dispose(); }
            catch { }
            view = null;
        };
    }

    private static FrameworkElement Spinner()
    {
        var s = K.Spin(22);
        s.HorizontalAlignment = HorizontalAlignment.Center;
        s.VerticalAlignment = VerticalAlignment.Center;
        return s;
    }

    /// <summary>窗口里显示一条说明（没有运行库、取播放地址失败、没有可用地址），带「下载」</summary>
    private void ShowState(string icon, string title, string? detail, Btn? action = null)
    {
        var panel = new Border { Padding = new Thickness(24) };
        panel.SetResourceReference(Border.BackgroundProperty, TK.Bg);
        var dl = K.Button(L.T("files.download"), download, "download", action == null ? BtnKind.Primary : BtnKind.Secondary);
        panel.Child = EmptyState.Make(icon, title, detail, null);
        var col = (Panel)panel.Child;
        col.Children.Add(K.Center(K.Row(8, action, dl)));
        body.Child = panel;
    }

    private static Task<CoreWebView2Environment> Env()
    {
        if (envTask is { IsFaulted: true } or { IsCanceled: true }) envTask = null;
        return envTask ??= CoreWebView2Environment.CreateAsync(null, IOPath.Combine(IOPath.GetTempPath(), "LemuniDrive", "player-webview"),
            new CoreWebView2EnvironmentOptions { AdditionalBrowserArguments = "--autoplay-policy=no-user-gesture-required", Language = L.Lang });
    }

    private async Task Start()
    {
        if (!WebLoginWindow.RuntimeAvailable)
        {
            ShowState("warning", L.T("win.weblogin.no_runtime"), L.T("win.player.no_runtime_detail"),
                K.Button(L.T("win.weblogin.get_runtime"), () => MainWindow.OpenUrl("https://go.microsoft.com/fwlink/p/?LinkId=2124703"), "open-external"));
            return;
        }
        JObj r;
        try { r = await api.Post("/fs/play", Json.O("path", entry.Str("path")), null, 60000); }
        catch (Exception e)
        {
            ShowState("error", L.T("win.player.failed"), Errors.Text(e));
            return;
        }
        info = PlayLogic.Parse(r, entry.Str("name"), serverBase);
        if (info.Sources.Count == 0 || !Uri.TryCreate(info.Sources[0].Url, UriKind.Absolute, out var first))
        {
            ShowState("video", info.Transcoding ? L.T("win.player.transcoding") : L.T("win.player.unsupported"), null);
            return;
        }
        CoreWebView2Environment env;
        try { env = await Env(); }
        catch (Exception e)
        {
            ShowState("error", L.T("win.player.failed"), Errors.Text(e));
            return;
        }
        if (!IsLoaded) return;
        // 页面放在播放地址的同一个源下：媒体与错误说明的请求都是同源的
        var pageDir = first.GetLeftPart(UriPartial.Authority) + "/play/lemuni-player-" + Guid.NewGuid().ToString("N") + "/";
        var pageUrl = pageDir + "index.html";
        var hlsUrl = pageDir + "hls.light.min.js";
        var html = PlayerPage.Build(Json.Stringify(Config(info)));
        view = new WebView2 { DefaultBackgroundColor = System.Drawing.Color.Black };
        body.Child = view;
        await view.EnsureCoreWebView2Async(env);
        if (view == null) return;
        var core = view.CoreWebView2;
        core.Settings.AreDevToolsEnabled = false;
        core.Settings.AreDefaultContextMenusEnabled = false;
        core.Settings.IsStatusBarEnabled = false;
        core.Settings.IsZoomControlEnabled = false;
        core.Settings.AreBrowserAcceleratorKeysEnabled = false;
        core.Settings.IsPinchZoomEnabled = false;
        core.AddWebResourceRequestedFilter(pageDir + "*", CoreWebView2WebResourceContext.All);
        core.WebResourceRequested += (_, e) =>
        {
            var uri = e.Request.Uri;
            if (string.Equals(uri, pageUrl, StringComparison.Ordinal))
                e.Response = env.CreateWebResourceResponse(new MemoryStream(Encoding.UTF8.GetBytes(html)), 200, "OK",
                    "Content-Type: text/html; charset=utf-8\r\nCache-Control: no-store");
            else if (string.Equals(uri, hlsUrl, StringComparison.Ordinal) && HlsScript() is { } js)
                e.Response = env.CreateWebResourceResponse(new MemoryStream(js), 200, "OK", "Content-Type: application/javascript; charset=utf-8");
            else
                e.Response = env.CreateWebResourceResponse(null, 404, "Not Found", "");
        };
        // 页面里只有播放器：不打开新窗口，不离开本页
        core.NewWindowRequested += (_, e) => e.Handled = true;
        core.NavigationStarting += (_, e) =>
        {
            if (!string.Equals(e.Uri, pageUrl, StringComparison.Ordinal)) e.Cancel = true;
        };
        core.WebMessageReceived += (_, e) => OnMessage(e);
        core.Navigate(pageUrl);
    }

    private static byte[]? hlsScript;

    /// <summary>嵌入程序集的 hls.js 精简版（只在 WebView2 不能原生播 HLS 时由页面请求）</summary>
    private static byte[]? HlsScript()
    {
        if (hlsScript != null) return hlsScript;
        try
        {
            using var st = typeof(PlayerWindow).Assembly.GetManifestResourceStream("LemuniDrive.hls.light.min.js");
            if (st == null) return null;
            using var ms = new MemoryStream();
            st.CopyTo(ms);
            return hlsScript = ms.ToArray();
        }
        catch (Exception e)
        {
            Log.Info("读取内置 hls.js 失败：" + e.Message);
            return null;
        }
    }

    private static JObj Config(PlayInfo info)
    {
        var a = Theme.Accent;
        return Json.O(
            "name", info.Name,
            "audio", info.IsAudio,
            "def", info.DefaultStream,
            "accent", $"#{a.R:X2}{a.G:X2}{a.B:X2}",
            "sources", new JArr(info.Sources.Select(s => (object?)Json.O("id", s.Id, "label", s.Label, "url", s.Url))),
            "s", Json.O(
                "original", L.T("win.player.original"),
                "play", L.T("win.player.play"),
                "pause", L.T("win.player.pause"),
                "mute", L.T("win.player.mute"),
                "unmute", L.T("win.player.unmute"),
                "speed", L.T("win.player.speed"),
                "quality", L.T("win.player.quality"),
                "full", L.T("win.player.fullscreen"),
                "exitFull", L.T("win.player.exit_fullscreen"),
                "pip", L.T("win.player.pip"),
                "exitPip", L.T("win.player.exit_pip"),
                "failed", L.T("win.player.failed"),
                "decode", L.T("win.player.decode_failed"),
                "network", L.T("win.player.network_failed"),
                "use", L.T("win.player.use_source"),
                "download", L.T("files.download")));
    }

    private void OnMessage(CoreWebView2WebMessageReceivedEventArgs e)
    {
        if (!Json.TryParse(e.WebMessageAsJson, out var j) || j is not JObj m || info == null) return;
        switch (m.Str("t"))
        {
            case "ready":
                var id = PlayLogic.Choose(info, m.Bool("hls"));
                var msg = id != null ? "" : info.Transcoding ? L.T("win.player.transcoding") : L.T("win.player.unsupported");
                Send(Json.O("t", "start", "id", id, "msg", msg));
                break;
            case "meta":
                var w = m.Num("w");
                var h = m.Num("h");
                if (w > 0 && h > 0) aspect = Math.Max(0.4, Math.Min(3.5, w / h));
                break;
            case "mode":
                SetMode(m.Str("v"));
                break;
            case "drag":
                DragWindow();
                break;
            case "download":
                download();
                break;
        }
    }

    private void Send(JObj m)
    {
        try { view?.CoreWebView2?.PostWebMessageAsJson(Json.Stringify(m)); }
        catch (Exception e) { Log.Info("播放窗口发送消息失败：" + e.Message); }
    }

    /// <summary>窗口模式：normal 普通窗口；full 全屏（无边框最大化，盖住任务栏）；pip 画中画（置顶的无边框小窗，在当前屏幕右下角）</summary>
    private void SetMode(string m)
    {
        if (m is not ("normal" or "full" or "pip") || m == mode) return;
        if (m == "pip" && info?.IsAudio == true) return;
        if (mode == "normal")
        {
            normalState = WindowState == WindowState.Maximized ? WindowState.Maximized : WindowState.Normal;
            normalBounds = WindowState == WindowState.Normal ? new Rect(Left, Top, Width, Height) : RestoreBounds;
        }
        switch (m)
        {
            case "full":
                Topmost = false;
                WindowState = WindowState.Normal;
                WindowStyle = WindowStyle.None;
                ResizeMode = ResizeMode.NoResize;
                WindowState = WindowState.Maximized;
                break;
            case "pip":
                WindowState = WindowState.Normal;
                WindowStyle = WindowStyle.None;
                ResizeMode = ResizeMode.NoResize;
                Topmost = true;
                var area = WorkArea();
                var width = Math.Min(400, area.Width / 2);
                var height = Math.Max(MinHeight, Math.Min(area.Height / 2, width / aspect));
                width = Math.Max(MinWidth, Math.Min(width, height * aspect));
                Width = width;
                Height = height;
                Left = area.Right - width - 20;
                Top = area.Bottom - height - 20;
                break;
            default:
                Topmost = false;
                WindowState = WindowState.Normal;
                WindowStyle = WindowStyle.SingleBorderWindow;
                ResizeMode = ResizeMode.CanResize;
                if (!normalBounds.IsEmpty && normalBounds.Width > 0)
                {
                    Left = normalBounds.Left;
                    Top = normalBounds.Top;
                    Width = normalBounds.Width;
                    Height = normalBounds.Height;
                }
                if (normalState == WindowState.Maximized) WindowState = WindowState.Maximized;
                break;
        }
        mode = m;
        Send(Json.O("t", "mode", "v", m));
        Activate();
    }

    /// <summary>窗口所在屏幕的工作区（设备无关单位）</summary>
    private Rect WorkArea()
    {
        try
        {
            var hwnd = new WindowInteropHelper(this).Handle;
            var wa = System.Windows.Forms.Screen.FromHandle(hwnd).WorkingArea;
            var src = PresentationSource.FromVisual(this);
            var m = src?.CompositionTarget?.TransformFromDevice ?? Matrix.Identity;
            var tl = m.Transform(new Point(wa.Left, wa.Top));
            var br = m.Transform(new Point(wa.Right, wa.Bottom));
            return new Rect(tl, br);
        }
        catch { return SystemParameters.WorkArea; }
    }

    /// <summary>画中画小窗没有标题栏：在视频上按下左键时按住标题栏的方式拖动窗口（按钮已经松开时不拖）</summary>
    private void DragWindow()
    {
        if (mode != "pip" || (GetAsyncKeyState(0x01) & 0x8000) == 0) return;
        var hwnd = new WindowInteropHelper(this).Handle;
        ReleaseCapture();
        SendMessage(hwnd, 0x00A1 /* WM_NCLBUTTONDOWN */, (IntPtr)2 /* HTCAPTION */, IntPtr.Zero);
    }

    [DllImport("user32.dll")]
    private static extern bool ReleaseCapture();

    [DllImport("user32.dll")]
    private static extern IntPtr SendMessage(IntPtr hWnd, int msg, IntPtr wParam, IntPtr lParam);

    [DllImport("user32.dll")]
    private static extern short GetAsyncKeyState(int vKey);
}
