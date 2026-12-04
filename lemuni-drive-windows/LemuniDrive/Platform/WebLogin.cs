using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Threading;
using Microsoft.Web.WebView2.Core;
using Microsoft.Web.WebView2.Wpf;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>内嵌官方登录页的结果</summary>
internal sealed class WebLoginOutcome
{
    /// <summary>success / cancelled / timeout / error</summary>
    public string Kind = "cancelled";
    public JArr Cookies = new();
    public string Result = "";
    public string Url = "";
    public string Error = "";

    /// <summary>POST …/login/poll 的 inputs（docs/drivers.md §3.2）</summary>
    public JObj PollInputs() => Json.O("webview_cookies", Cookies, "webview_result", Result, "webview_url", Url);
}

/// <summary>
/// 内嵌官方登录页（docs/drivers.md §3.2，Kind=webview）：WebView2，每次登录用临时 UserDataFolder（结束后删除），
/// 每次页面加载完成后与每 1 秒检查 success_cookies / success_js；成功后依次打开 after_urls，再用 CookieManager.GetCookiesAsync("")
/// 读出 cookie_domains 下的全部 Cookie（含 HttpOnly）。ExecuteScriptAsync 的结果是 JSON 编码的，要再 JSON 解码一次。
/// 只读：不注入其他脚本、不自动填写或点击；弹窗（第三方登录）在同一环境的子窗口里打开；地址栏显示当前域名与 HTTPS 状态。
/// 取到的凭据只交给调用方（经本机控制通道提交给守护进程），不写日志、不落盘。
/// </summary>
internal sealed class WebLoginWindow : Window
{
    private readonly JObj spec;
    private readonly string dataFolder;
    private readonly TextBlock host = K.Text("", 12, TK.Text2);
    private readonly IconView lockIcon = K.Icon("lock", 12, TK.Success);
    private readonly Border body = new();
    private readonly List<Window> popups = new();
    private WebView2? view;
    private CoreWebView2Environment? env;
    private DispatcherTimer? timer;
    private DateTime deadline;
    private bool finishing, done;
    public event Action<WebLoginOutcome>? Finished;

    private static bool? runtime;

    /// <summary>本机是否装了 WebView2 运行库（没有时存储表单隐藏需要内嵌浏览器的登录方式，AuthInfo.webview_modes）</summary>
    public static bool RuntimeAvailable
    {
        get
        {
            if (runtime is { } r) return r;
            try { runtime = !string.IsNullOrEmpty(CoreWebView2Environment.GetAvailableBrowserVersionString()); }
            catch { runtime = false; }
            return runtime.Value;
        }
    }

    public WebLoginWindow(JObj spec)
    {
        this.spec = spec;
        dataFolder = IOPath.Combine(IOPath.GetTempPath(), "lemunidrive-weblogin-" + Guid.NewGuid().ToString("N").Substring(0, 12));
        Title = L.T("win.weblogin.title");
        Width = 980;
        Height = 760;
        WindowStartupLocation = WindowStartupLocation.CenterOwner;
        if (Dialog.DefaultOwner is { IsLoaded: true } o) Owner = o;
        SetResourceReference(BackgroundProperty, TK.Bg);
        SetResourceReference(ForegroundProperty, TK.Text);
        SetResourceReference(FontFamilyProperty, TK.UiFont);
        FontSize = Theme.UiSize;
        if (AppIcon.Image is { } icon) Icon = icon;
        SourceInitialized += (_, _) => Theme.ApplyWindowFrame(this);
        var bar = K.Row(8, lockIcon, K.Grow(host), K.Info(L.T("win.weblogin.info")), K.Button(L.T("common.cancel"), () => Finish(new WebLoginOutcome { Kind = "cancelled" })));
        var barHost = K.Box(bar, TK.Chrome, 0, TK.Border, new Thickness(14, 8, 10, 8), new Thickness(0, 0, 0, 1));
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        g.Children.Add(barHost);
        Grid.SetRow(body, 1);
        g.Children.Add(body);
        Content = g;
        body.Child = K.Center(K.Row(10, K.Spin(18), K.Muted(L.T("win.weblogin.loading"))));
        Loaded += (_, _) => Ui.Run(Start);
        Closed += (_, _) =>
        {
            if (!done) Finished?.Invoke(new WebLoginOutcome { Kind = "cancelled" });
            done = true;
            Cleanup();
        };
    }

    private async Task Start()
    {
        var url = spec.Str("url");
        if (!url.StartsWith("https://", StringComparison.OrdinalIgnoreCase))
        {
            Finish(new WebLoginOutcome { Kind = "error", Error = L.T("win.weblogin.invalid") });
            return;
        }
        try
        {
            Directory.CreateDirectory(dataFolder);
            env = await CoreWebView2Environment.CreateAsync(null, dataFolder, new CoreWebView2EnvironmentOptions { Language = L.Lang });
        }
        catch (WebView2RuntimeNotFoundException)
        {
            body.Child = EmptyState.Make("warning", L.T("win.weblogin.no_runtime"), L.T("win.weblogin.no_runtime_detail"),
                K.Button(L.T("win.weblogin.get_runtime"), () => MainWindow.OpenUrl("https://go.microsoft.com/fwlink/p/?LinkId=2124703"), "open-external"));
            return;
        }
        view = new WebView2();
        body.Child = view;
        await view.EnsureCoreWebView2Async(env);
        var core = view.CoreWebView2;
        var ua = spec.Str("user_agent");
        if (ua.Length > 0) core.Settings.UserAgent = ua;
        core.Settings.AreDevToolsEnabled = false;
        core.Settings.IsStatusBarEnabled = true;
        core.Settings.AreDefaultContextMenusEnabled = true;
        // 第三方登录（微信、QQ、支付宝、微博）需要第三方 Cookie：关闭跟踪防护
        try { core.Profile.PreferredTrackingPreventionLevel = CoreWebView2TrackingPreventionLevel.None; }
        catch { }
        core.SourceChanged += (_, _) => UpdateAddress();
        core.NavigationCompleted += (_, _) =>
        {
            UpdateAddress();
            Ui.Run(Check);
        };
        core.NewWindowRequested += (_, e) => OpenPopup(e);
        deadline = DateTime.UtcNow.AddSeconds(Math.Max(60, spec.Int("timeout_sec", 600)));
        timer = Ui.Every(1000, () =>
        {
            if (DateTime.UtcNow > deadline) Finish(new WebLoginOutcome { Kind = "timeout" });
            else Ui.Run(Check);
        });
        core.Navigate(url);
    }

    private void UpdateAddress()
    {
        if (view?.CoreWebView2 == null) return;
        if (Uri.TryCreate(view.CoreWebView2.Source, UriKind.Absolute, out var u))
        {
            host.Text = u.Host;
            var https = u.Scheme == Uri.UriSchemeHttps;
            lockIcon.Text = Icons.Glyph(https ? "lock" : "warning");
            lockIcon.SetResourceReference(TextBlock.ForegroundProperty, https ? TK.Success : TK.Warning);
            K.Tip(lockIcon, https ? L.T("win.weblogin.secure") : L.T("win.weblogin.insecure"));
        }
    }

    /// <summary>弹窗：在同一个环境（同一份会话数据）的子窗口里打开</summary>
    private void OpenPopup(CoreWebView2NewWindowRequestedEventArgs e)
    {
        if (env == null) return;
        var deferral = e.GetDeferral();
        var w = new Window
        {
            Title = L.T("win.weblogin.title"), Width = Math.Max(480, e.WindowFeatures.HasSize ? e.WindowFeatures.Width : 720),
            Height = Math.Max(480, e.WindowFeatures.HasSize ? e.WindowFeatures.Height : 680), Owner = this, WindowStartupLocation = WindowStartupLocation.CenterOwner,
        };
        var child = new WebView2();
        w.Content = child;
        popups.Add(w);
        w.Closed += (_, _) =>
        {
            popups.Remove(w);
            child.Dispose();
        };
        w.Show();
        Ui.Run(async () =>
        {
            try
            {
                await child.EnsureCoreWebView2Async(env);
                child.CoreWebView2.WindowCloseRequested += (_, _) => w.Close();
                child.CoreWebView2.NavigationCompleted += (_, _) => Ui.Run(Check);
                e.NewWindow = child.CoreWebView2;
                e.Handled = true;
            }
            finally { deferral.Complete(); }
        });
    }

    private static bool DomainMatches(string cookieDomain, string want)
    {
        var d = cookieDomain.TrimStart('.').ToLowerInvariant();
        var w = want.TrimStart('.').ToLowerInvariant();
        return d == w || d.EndsWith("." + w, StringComparison.Ordinal);
    }

    private bool checking;

    /// <summary>判定是否已经登录成功（success_cookies 全部出现且非空，或 success_js 返回非空字符串）</summary>
    private async Task Check()
    {
        if (checking || finishing || view?.CoreWebView2 == null) return;
        checking = true;
        try
        {
            var core = view.CoreWebView2;
            var cookies = await core.CookieManager.GetCookiesAsync("");
            var rules = spec.ArrOrEmpty("success_cookies").Objs().ToList();
            var ok = rules.Count > 0 && rules.All(r => cookies.Any(c => c.Name == r.Str("name") && c.Value.Length > 0 && DomainMatches(c.Domain, r.Str("domain"))));
            var result = "";
            var js = spec.Str("success_js");
            if (js.Length > 0)
            {
                try
                {
                    // 返回值是 JSON 编码的：字符串要再 JSON 解码一次
                    var raw = await core.ExecuteScriptAsync(js);
                    if (Json.TryParse(raw, out var v) && v is string s && s.Length > 0)
                    {
                        result = s;
                        ok = true;
                    }
                }
                catch { }
            }
            if (ok) await Succeed(result);
        }
        catch (Exception e) { Log.Info("登录页检查出错：" + e.Message); }
        finally { checking = false; }
    }

    private async Task Succeed(string result)
    {
        if (finishing || view?.CoreWebView2 == null) return;
        finishing = true;
        var core = view.CoreWebView2;
        body.Child = K.Center(K.Row(10, K.Spin(18), K.Muted(L.T("win.weblogin.collecting"))));
        foreach (var u in spec.Strs("after_urls"))
        {
            if (!u.StartsWith("https://", StringComparison.OrdinalIgnoreCase)) continue;
            var tcs = new TaskCompletionSource<bool>();
            void Done(object? s, CoreWebView2NavigationCompletedEventArgs a) => tcs.TrySetResult(a.IsSuccess);
            core.NavigationCompleted += Done;
            core.Navigate(u);
            await Task.WhenAny(tcs.Task, Task.Delay(20000));
            core.NavigationCompleted -= Done;
            // 等重定向结束
            await Task.Delay(800);
        }
        var domains = spec.Strs("cookie_domains");
        var outc = new WebLoginOutcome { Kind = "success", Result = result, Url = core.Source };
        if (domains.Count > 0)
        {
            var all = await core.CookieManager.GetCookiesAsync("");
            foreach (var c in all.Where(c => domains.Any(d => DomainMatches(c.Domain, d))))
            {
                long exp = 0;
                if (!c.IsSession)
                {
                    try { exp = new DateTimeOffset(c.Expires.ToUniversalTime()).ToUnixTimeSeconds(); }
                    catch { }
                }
                outc.Cookies.Add(Json.O("name", c.Name, "value", c.Value, "domain", c.Domain, "path", c.Path, "expires", exp, "httpOnly", c.IsHttpOnly, "secure", c.IsSecure));
            }
        }
        Finish(outc);
    }

    private void Finish(WebLoginOutcome o)
    {
        if (done) return;
        done = true;
        timer?.Stop();
        Finished?.Invoke(o);
        Close();
    }

    /// <summary>关闭浏览器进程并删除临时会话数据（Cookie 不留在磁盘上）</summary>
    private void Cleanup()
    {
        timer?.Stop();
        foreach (var p in popups.ToList())
        {
            try { p.Close(); }
            catch { }
        }
        uint pid = 0;
        try { pid = view?.CoreWebView2?.BrowserProcessId ?? 0; }
        catch { }
        try { view?.Dispose(); }
        catch { }
        view = null;
        env = null;
        var folder = dataFolder;
        Task.Run(async () =>
        {
            if (pid != 0)
            {
                try { System.Diagnostics.Process.GetProcessById((int)pid).WaitForExit(10000); }
                catch { }
            }
            for (var i = 0; i < 20; i++)
            {
                try
                {
                    if (Directory.Exists(folder)) Directory.Delete(folder, true);
                    return;
                }
                catch { await Task.Delay(500); }
            }
        });
    }
}
