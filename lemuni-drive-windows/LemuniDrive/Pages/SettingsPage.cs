using System.Globalization;
using System.Windows;
using System.Windows.Controls;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 设置（Web views/SettingsView.vue + 客户端自己的页）：通用（语言、关窗行为、登录时打开、后台服务开机自启、命令行工具、数据目录）、
/// 内核（全部内核设置）、对外服务（开关、监听 / 反向代理；第一次打开走初始化向导：管理员 + 两步验证绑定二维码 + 恢复码）。
/// </summary>
internal sealed class SettingsPage : Page
{
    public override string Id => fixedTab == null ? "settings" : "settings-" + fixedTab;
    public override string Title => fixedTab switch
    {
        "general" => L.T("win.settings.cat.general"),
        "server" => L.T("win.settings.cat.server"),
        "core" => L.T("win.settings.cat.advanced"),
        _ => L.T("nav.settings"),
    };

    public string Tab = "general";
    /// <summary>设置窗口里每个分类只显示一个标签（不画分段控件）</summary>
    private readonly string? fixedTab;

    public SettingsPage(string? fixedTab = null)
    {
        this.fixedTab = fixedTab;
        if (fixedTab != null) Tab = fixedTab;
    }
    private JObj settings = new();
    private JObj server = new();
    private Segmented tabs = null!;
    private readonly Border body = new();

    protected override void Build()
    {
        tabs = new Segmented(new[] { ("general", L.T("settings.tab.general")), ("core", L.T("settings.tab.core")), ("server", L.T("settings.tab.server")) }, Tab);
        tabs.Changed += v =>
        {
            Tab = v;
            Render();
        };
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        if (fixedTab == null) g.Children.Add(K.Margin(K.Left(tabs), 16, 12, 16, 4));
        var sv = K.Scroll(body);
        Grid.SetRow(sv, 1);
        g.Children.Add(sv);
        Content.Child = g;
    }

    public void ShowTab(string t)
    {
        EnsureBuilt();
        Tab = t;
        tabs.Value = t;
        Render();
    }

    protected override async Task Load()
    {
        var s = Api.Get("/settings");
        var v = Api.Get("/server");
        settings = await s;
        try { server = await v; }
        catch { server = new JObj(); }
        AppState.Server = AppState.IsManaging ? AppState.Server : server;
        Render();
    }

    private void Render()
    {
        FrameworkElement content = Tab switch
        {
            "core" => CoreTab(),
            "server" => ServerTab(),
            _ => GeneralTab(),
        };
        content.MaxWidth = 760;
        content.HorizontalAlignment = HorizontalAlignment.Left;
        body.Child = K.Pad(content, 24, 12, 24, 24);
    }

    private static FrameworkElement Section(string title, params UIElement?[] rows) => K.Section(title, rows);

    // ---------- 通用（客户端自己的设置） ----------

    private FrameworkElement GeneralTab()
    {
        var lang = K.Combo(new[] { ("system", L.T("settings.lang_system")), ("zh-CN", "简体中文"), ("en", "English") }, Prefs.Lang, v =>
        {
            Prefs.Lang = v;
            if (L.Resolve(v) != L.Lang && Dialogs.Confirm(L.T("settings.language"), L.T("settings.lang_restart"), L.T("win.settings.restart_now"))) AppHost.RestartUi();
        }, 160);
        var close = K.Combo(new[] { ("tray", L.T("win.settings.close_tray")), ("quit", L.T("settings.close_quit")) }, Prefs.CloseAction, v => Prefs.CloseAction = v, 200);
        var login = K.Check(L.T("win.settings.open_at_login"), SystemIntegration.OpenAtLogin, on =>
        {
            try { SystemIntegration.OpenAtLogin = on; }
            catch (Exception e) { Toast.Error(e); }
        });
        var service = K.Check(L.T("settings.daemon_autostart"), false);
        service.IsEnabled = false;
        Ui.Run(async () =>
        {
            service.IsChecked = await SystemIntegration.DaemonAutostartInstalled();
            service.IsEnabled = Paths.CorePath != null && !AppState.IsManaging;
            service.Checked += (_, _) => ToggleService(true, service);
            service.Unchecked += (_, _) => ToggleService(false, service);
        });
        var cliState = K.Faint(SystemIntegration.CliInstalled ? L.T("settings.cli_installed", "path", SystemIntegration.CliDir) : L.T("settings.cli_none"));
        var cli = K.Button(SystemIntegration.CliInstalled ? L.T("settings.cli_reinstall") : L.T("settings.cli_install"), () =>
        {
            try
            {
                var p = SystemIntegration.InstallCli();
                cliState.Text = L.T("settings.cli_installed", "path", p);
                Toast.Success(L.T("win.settings.cli_done"));
            }
            catch (Exception e) { Dialogs.Error(L.T("settings.cli_failed"), Errors.Text(e)); }
        }, "code");
        return K.Col(0,
            Section(L.T("settings.sec_appearance"),
                K.FormRow(L.T("settings.language"), K.Left(lang), labelWidth: 160)),
            Section(L.T("settings.sec_window"),
                K.FormRow(L.T("settings.close_action"), K.Row(6, close, K.Info(L.T("settings.close_info"))), labelWidth: 160),
                K.FormRow("", login, labelWidth: 160)),
            Section(L.T("settings.sec_daemon"),
                K.FormRow("", K.Row(4, service, K.Info(L.T("settings.daemon_autostart_info"))), labelWidth: 160),
                K.FormRow(L.T("settings.cli"), K.Col(4, K.Row(6, K.Left(cli), K.Info(L.T("settings.cli_info"))), cliState), labelWidth: 160),
                K.FormRow(L.T("settings.data_dir"), K.Row(8, K.Grow(K.Selectable(Paths.DataDir, 11.5, TK.Text2, mono: true, wrap: false)), K.Button(L.T("about.reveal"), () => MainWindow.Reveal(Paths.DataDir), "folder-open")), labelWidth: 160)));
    }

    private static void ToggleService(bool on, CheckBox box) => Ui.Run(async () =>
    {
        box.IsEnabled = false;
        var (ok, output) = await SystemIntegration.SetDaemonAutostart(on);
        box.IsEnabled = true;
        if (!ok)
        {
            Dialogs.Error(L.T("settings.daemon_autostart_failed"), output);
            box.IsChecked = !on;
        }
    });

    // ---------- 内核设置 ----------

    private FrameworkElement CoreTab()
    {
        var s = settings;
        var trash = new Field(s.Int("trash_retention_days").ToString(CultureInfo.InvariantCulture)) { Width = 80 };
        var tz = new Field(s.Str("timezone"), TimeZoneInfo.Local.Id) { Width = 220 };
        var conc = new Field(Math.Max(1, s.Int("task_concurrency")).ToString(CultureInfo.InvariantCulture)) { Width = 80 };
        var cache = new Field((s.Long("cache_max_size") / (1L << 30)).ToString(CultureInfo.InvariantCulture)) { Width = 80 };
        var log = K.Combo(new[] { ("debug", "debug"), ("info", "info"), ("warn", "warn"), ("error", "error") }, s.Str("log_level", "info"), null, 120);
        var updateCheck = K.Check(L.T("settings.update_check"), s.Bool("update_check"));
        var autoUpdate = K.Check(L.T("settings.auto_update"), s.Bool("auto_update"));
        var userStorages = K.Check(L.T("settings.allow_user_storages"), s.Bool("allow_user_storages"));
        var roots = new Field(string.Join("\n", s.Strs("local_allowed_roots")), "D:\\Data", mono: true, multiline: true) { Height = 80 };
        var ai = K.Text(TokensPage.ScopeText(s.ObjOrEmpty("ai_default_scope")), 12, TK.Text2, wrap: true);
        var aiEdit = K.Button(L.T("common.edit"), () => GrantsDialog.Open(L.T("settings.ai_scope"),
            () => Task.FromResult(settings.ObjOrEmpty("ai_default_scope").ArrOrEmpty("storages").Objs().ToList()),
            async items =>
            {
                var sc = settings.ObjOrEmpty("ai_default_scope").Clone();
                sc["storages"] = items;
                settings = await Api.Patch("/settings", Json.O("ai_default_scope", sc));
                Render();
            }), "edit");
        var save = K.Primary(L.T("common.save"), () =>
        {
            var b = Json.O(
                "trash_retention_days", int.TryParse(trash.Text, out var td) ? td : 30,
                "timezone", tz.Text.Trim(),
                "task_concurrency", int.TryParse(conc.Text, out var c) ? c : 4,
                "log_level", K.ComboValue(log),
                "update_check", updateCheck.IsChecked == true, "auto_update", autoUpdate.IsChecked == true,
                "allow_user_storages", userStorages.IsChecked == true,
                "local_allowed_roots", Json.A(roots.Text.Split('\n').Select(x => x.Trim()).Where(x => x.Length > 0)));
            if (long.TryParse(cache.Text, out var g) && g > 0) b["cache_max_size"] = g << 30;
            Run(async () =>
            {
                settings = await Api.Patch("/settings", b);
                Toast.Success(L.T("win.settings.saved"));
            });
        }, "save");
        return K.Col(0,
            Section(L.T("settings.sec_files"),
                K.FormRow(L.T("settings.trash_days"), K.Row(6, trash, K.Muted(L.T("settings.days")), K.Info(L.T("settings.trash_info"))), labelWidth: 180),
                K.FormRow(L.T("settings.concurrency"), K.Left(conc), labelWidth: 180),
                K.FormRow(L.T("settings.cache_max"), K.Row(6, cache, K.Muted("GiB")), labelWidth: 180),
                K.FormRow(L.T("settings.timezone"), K.Row(6, tz, K.Info(L.T("settings.timezone_info"))), labelWidth: 180)),
            Section(L.T("settings.sec_security"),
                K.FormRow(L.T("settings.local_roots"), K.Row(6, K.Grow(roots), K.Info(L.T("settings.local_roots_info")) is { } lri ? K.Top(lri) : null), labelWidth: 180, top: true),
                K.FormRow("", userStorages, labelWidth: 180),
                K.FormRow(L.T("settings.ai_scope"), K.Row(8, K.Grow(ai), aiEdit, K.Info(L.T("settings.ai_scope_info"))), labelWidth: 180)),
            Section(L.T("settings.sec_update"),
                K.FormRow("", updateCheck, labelWidth: 180),
                K.FormRow("", K.Row(4, autoUpdate, K.Info(L.T("settings.auto_update_info"))), labelWidth: 180),
                K.FormRow(L.T("settings.log_level"), K.Left(log), labelWidth: 180)),
            K.Row(8, K.Spacer(), save));
    }

    // ---------- 对外服务 ----------

    private FrameworkElement ServerTab()
    {
        var sv = server;
        var on = sv.Bool("enabled");
        var url = sv.Str("public_url").Length > 0 ? sv.Str("public_url") : "http://" + sv.Str("listen");
        var status = on ? (sv.Bool("running") ? L.T("server.running", "url", url) : sv.Str("error")) : L.T("server.stopped");
        var toggle = new ToggleSwitch(on) { IsEnabled = sv.Bool("can_toggle") || !AppState.IsManaging };
        toggle.Changed += v =>
        {
            if (v && sv.Bool("needs_setup"))
            {
                toggle.IsOn = false;
                SetupWizard.Open(() => Reload());
                return;
            }
            Run(async () =>
            {
                server = await Api.Local.Patch("/server", Json.O("enabled", v));
                AppState.Server = server;
                AppState.Changed.Notify();
            });
        };
        var pinned = sv.Strs("pinned");
        var listen = new Field(sv.Str("listen"), "127.0.0.1:7800", mono: true) { IsEnabled = !pinned.Contains("listen") };
        var publicUrl = new Field(sv.Str("public_url"), "https://drive.example.com", mono: true) { IsEnabled = !pinned.Contains("public_url") };
        var proxies = new Field(string.Join(", ", sv.Strs("trusted_proxies")), "10.0.0.5, 172.16.0.0/12", mono: true) { IsEnabled = !pinned.Contains("trusted_proxies") };
        var plain = K.Check(L.T("server.allow_plain"), sv.Bool("allow_plain_http"));
        plain.IsEnabled = !pinned.Contains("allow_plain_http");
        var privateOnly = K.Check(L.T("server.private_only"), sv.Bool("private_only"));
        privateOnly.IsEnabled = !pinned.Contains("private_only");
        var save = K.Primary(L.T("common.save"), () =>
        {
            var b = Json.O("listen", listen.Text.Trim(), "public_url", publicUrl.Text.Trim(),
                "trusted_proxies", Json.A(proxies.Text.Split(',').Select(x => x.Trim()).Where(x => x.Length > 0)),
                "allow_plain_http", plain.IsChecked == true, "private_only", privateOnly.IsChecked == true);
            Run(async () =>
            {
                server = await Api.Patch("/server", b);
                Toast.Success(L.T("win.settings.saved"));
            });
        }, "save");
        var statusRow = K.Row(10, toggle, K.Grow(K.Text(status, 12.5, on && sv.Bool("running") ? TK.Text : TK.Text2, wrap: true)),
            on && sv.Bool("running") ? K.Button(L.T("tray.copy_url"), () => Clipboard2.SetText(url), "copy", BtnKind.Ghost) : null,
            sv.Bool("needs_setup") ? K.Button(L.T("setup.start"), () => SetupWizard.Open(() => Reload()), "shield", BtnKind.Primary) : null);
        return K.Col(0,
            Section(L.T("server.title"),
                K.Row(6, K.Muted(L.T("server.info"), wrap: true)),
                statusRow,
                sv.Bool("needs_setup") ? K.Text(L.T("server.needs_setup"), 12, TK.Warning, wrap: true) : null,
                sv.Bool("allow_plain_http") ? K.Box(K.Row(8, K.Icon("warning", 14, TK.Warning), K.Grow(K.Text(L.T("server.plain_warning"), 12, TK.Text, wrap: true))), TK.WarningSoft, 6, null, new Thickness(10, 6, 10, 6)) : null),
            Section(L.T("server.sec_listen"),
                K.FormRow(L.T("server.listen"), K.Row(6, K.Grow(listen), K.Info(L.T("server.listen_info")))),
                K.FormRow(L.T("server.public_url"), K.Row(6, K.Grow(publicUrl), K.Info(L.T("server.public_url_info")))),
                K.FormRow(L.T("server.trusted_proxies"), K.Row(6, K.Grow(proxies), K.Info(L.T("server.proxies_info")))),
                K.FormRow("", K.Col(6, K.Row(4, plain, K.Info(L.T("server.plain_info"))), privateOnly)),
                pinned.Count > 0 ? K.Faint(L.T("server.pinned", "keys", string.Join(", ", pinned)), wrap: true) : null,
                K.Row(8, K.Spacer(), save)));
    }
}

/// <summary>对外服务初始化向导：创建管理员 → 绑定两步验证（二维码 + 手动密钥）→ 保存恢复码 → 打开对外服务</summary>
internal static class SetupWizard
{
    public static void Open(Action done)
    {
        var d = new Dialog(L.T("setup.title"), 520);
        var stepLabel = K.Text("", 11.5, TK.Text3, FontWeights.SemiBold);
        var host = new Border();
        var username = new Field("admin");
        var password = new PasswordField();
        var code = new Field("", "123456", mono: true);
        long userId = 0;
        var secret = "";
        var uri = "";
        List<string> codes = new();
        var step = 0;
        Btn next = null!;
        void Render()
        {
            stepLabel.Text = string.Join("  ›  ", new[] { L.T("setup.step_account"), L.T("setup.step_totp"), L.T("setup.step_codes") }.Select((s, i) => i == step ? "● " + s : s));
            switch (step)
            {
                case 0:
                    host.Child = K.Col(0, K.Margin(K.Text(L.T("setup.account_hint"), 12.5, TK.Text2, wrap: true), 0, 0, 0, 12),
                        K.FormRow(L.T("users.col_username"), username), K.FormRow(L.T("remotes.password"), password, L.T("users.password_rule")));
                    K.SetText(next, L.T("common.continue"));
                    break;
                case 1:
                    FrameworkElement qr;
                    try { qr = LoginDialog.QrView(QrCode.EncodeText(uri), 200); }
                    catch (Exception e) { qr = K.Error(e.Message); }
                    host.Child = K.Col(12, K.Text(L.T("setup.totp_hint"), 12.5, TK.Text2, wrap: true), K.Center(qr),
                        K.Col(4, K.Faint(L.T("setup.secret")), K.Selectable(secret, 12, TK.Text, mono: true)),
                        K.FormRow(L.T("remotes.code"), code));
                    K.SetText(next, L.T("setup.verify"));
                    break;
                default:
                    var text = string.Join("\n", codes);
                    host.Child = K.Col(10, K.Text(L.T("setup.codes_hint"), 12.5, TK.Text2, wrap: true),
                        K.Box(K.Selectable(text, 13, TK.Text, mono: true), TK.CodeBg, 6, null, new Thickness(12, 10, 12, 10)),
                        K.Left(K.Button(L.T("common.copy"), () => Clipboard2.SetText(text), "copy")));
                    K.SetText(next, L.T("setup.finish"));
                    break;
            }
        }
        d.SetBody(K.Col(12, stepLabel, host));
        d.AddButton(L.T("common.cancel"), d.Cancel);
        next = d.AddButton(L.T("common.continue"), () => Ui.Run(async () =>
        {
            d.ClearError();
            try
            {
                switch (step)
                {
                    case 0:
                        var r = await Api.Local.Post("/setup", Json.O("username", username.Text.Trim(), "password", password.Password));
                        userId = r.Long("user_id");
                        secret = r.Str("secret");
                        uri = r.Str("otpauth_uri");
                        step = 1;
                        break;
                    case 1:
                        var c = await Api.Local.Post("/setup/confirm", Json.O("user_id", userId, "code", code.Text.Trim()));
                        codes = c.Strs("recovery_codes");
                        step = 2;
                        break;
                    default:
                        AppState.Server = await Api.Local.Patch("/server", Json.O("enabled", true));
                        AppState.Changed.Notify();
                        d.Accept();
                        done();
                        return;
                }
                Render();
            }
            catch (Exception e) { d.ShowError(e); }
        }), BtnKind.Primary);
        Render();
        d.ShowModal();
    }

    /// <summary>自测：直接渲染第二步（假的密钥与 otpauth 地址）</summary>
    public static FrameworkElement SampleTotpStep()
    {
        var uri = "otpauth://totp/LemuniDrive:admin?secret=JBSWY3DPEHPK3PXP&issuer=LemuniDrive";
        return K.Col(12, K.Text(L.T("setup.totp_hint"), 12.5, TK.Text2, wrap: true), K.Center(LoginDialog.QrView(QrCode.EncodeText(uri), 200)),
            K.Col(4, K.Faint(L.T("setup.secret")), K.Selectable("JBSWY3DPEHPK3PXP", 12, TK.Text, mono: true)), K.FormRow(L.T("remotes.code"), new Field("", "123456", mono: true)));
    }
}

/// <summary>关于与更新（Web views/AboutView.vue）：界面版本与后台服务版本、数据目录、日志、检查更新、重新启动后台服务</summary>
internal sealed class AboutPage : Page
{
    public override string Id => "about";
    public override string Title => L.T("nav.about");

    private readonly Border body = new();
    private JObj update = new();

    protected override void Build() => Content.Child = K.Scroll(body);

    protected override async Task Load()
    {
        try { update = await Api.Local.Get("/update"); }
        catch { update = new JObj(); }
        Render();
    }

    private void Render()
    {
        var h = AppState.Hello?.Raw ?? new JObj();
        var bundled = h.Bool("bundled_core");
        var img = new Image { Source = AppIcon.Image, Width = 64, Height = 64 };
        var head = K.Row(16, img, K.Col(4, K.Title("LemuniDrive", 20), K.Muted(L.T("about.tagline")), K.Faint("MIT License · LemonIT.CN")));
        string Row2(string a, string b) => b.Length > 0 ? a + " " + b : a;
        var updateText = update.Str("latest").Length > 0 && update.Bool("available")
            ? L.T("about.update_available", "v", update.Str("latest"))
            : Fmt.Time(update["checked_at"]) is { } t ? L.T("about.up_to_date", "t", Fmt.Date(t)) : L.T("about.not_checked");
        var checkBtn = K.Button(L.T("about.check"), () => Run(async () => { update = await Api.Local.Post("/update", null, null, 60000); }, false), "refresh");
        var content = K.Col(0,
            K.Margin(head, 0, 0, 0, 24),
            K.Section(L.T("about.daemon"),
                K.FormRow(L.T("about.client_version"), K.Selectable(AppInfo.Version + " · " + AppInfo.Arch, 12, TK.Text, mono: true), labelWidth: 150),
                K.FormRow(L.T("about.daemon_version"), K.Selectable(Row2(h.Str("version"), h.Str("commit").Length > 0 ? "(" + h.Str("commit") + ")" : "") + " · " + L.T("about.protocol", "n", h.Int("protocol")), 12, TK.Text, mono: true), labelWidth: 150),
                K.FormRow(L.T("about.daemon_kind"), K.Text(bundled ? L.T("about.bundled") : L.T("about.external"), 12, TK.Text2), labelWidth: 150),
                Fmt.Time(h["started_at"]) is { } st ? K.FormRow("", K.Faint(L.T("about.started", "t", Fmt.Date(st))), labelWidth: 150) : null,
                K.FormRow(L.T("settings.data_dir"), K.Row(8, K.Grow(K.Selectable(Paths.DataDir, 11.5, TK.Text2, mono: true, wrap: false)), K.Button(L.T("about.reveal"), () => MainWindow.Reveal(Paths.DataDir), "folder-open")), labelWidth: 150),
                K.FormRow(L.T("about.logs"), K.Row(8, K.Left(K.Button(L.T("about.open_logs"), () => MainWindow.Reveal(Paths.LogsDir), "doc")),
                    K.Button(L.T("about.restart_daemon"), () => Ui.Run(AppHost.RestartDaemon), "refresh"), K.Info(L.T("about.restart_info"))), labelWidth: 150),
                K.FormRow(L.T("win.about.os"), K.Text(AppInfo.OsVersion, 12, TK.Text2), labelWidth: 150)),
            K.Section(L.T("about.update"),
                K.Row(10, K.Grow(K.Text(updateText, 12.5, TK.Text)), checkBtn,
                    update.Bool("available") ? K.Button(L.T("about.download"), () => MainWindow.OpenUrl("https://github.com/LemonITCN/lemuni-drive/releases/latest"), "download", BtnKind.Primary) : null),
                K.Row(4, K.Muted(L.T("about.update_hint"), wrap: true), K.Info(L.T("about.update_info")))));
        content.MaxWidth = 760;
        content.HorizontalAlignment = HorizontalAlignment.Left;
        body.Child = K.Pad(content, 24, 20, 24, 24);
    }
}
