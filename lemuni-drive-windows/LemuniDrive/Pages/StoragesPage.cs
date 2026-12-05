using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Shapes;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>
/// 存储（Web views/StoragesView.vue）：驱动表单按 /drivers 的字段声明通用渲染（不为某个驱动写死字段），密钥字段只写不读，
/// 测试连接，扫码 / 设备码 / 粘贴 / 内嵌官方登录页登录，状态与重新登录。
/// </summary>
internal sealed class StoragesPage : Page
{
    public override string Id => "storages";
    public override string Title => L.T("nav.storages");

    private Table table = null!;

    public static JObj? Driver(string id) => AppState.Drivers.FirstOrDefault(d => d.Str("id") == id);
    public static string DriverName(string id) => Driver(id) is { } d ? L.Bi(d, "name", "name_en") : id;

    protected override void Build()
    {
        table = new Table(new[]
        {
            new Column
            {
                Header = L.T("storages.col_name"), SortKey = r => r.Str("name"),
                Cell = r => K.Row(8, K.Icon(r.Long("remote_id") > 0 ? "server" : "cloud", 15, TK.Accent), K.Grow(K.Text(r.Str("name"), 12.5))),
            },
            Column.Text(L.T("storages.col_driver"), r => DriverName(r.Str("driver")), 130, null, TK.Text2),
            new Column { Header = L.T("storages.col_status"), Width = 170, Cell = StatusView, SortKey = r => r.Str("status") },
            Column.Text(L.T("storages.col_flags"), Flags, 180, null, TK.Text2),
            Column.Text(L.T("storages.col_perm"), r => L.T("perm." + (r.Str("my_perm").Length > 0 ? r.Str("my_perm") : "none")), 90, null, TK.Text2),
        });
        table.OpacityFor = r => r.Bool("disabled") ? 0.55 : 1;
        table.Activated += s => Edit(s);
        table.DeleteRequested += sel => Remove(sel.FirstOrDefault());
        table.MenuFor = sel => sel.Count == 0 ? new MenuSpec?[] { new(L.T("storages.add"), Add, "add") } : MenuFor(sel[0]);
        Content.Child = table;
    }

    private IEnumerable<MenuSpec?> MenuFor(JObj s)
    {
        var d = Driver(s.Str("driver"));
        var hasAuth = d?.ObjOrEmpty("auth").Strs("modes").Count > 0;
        var fromRemote = s.Long("remote_id") > 0;
        return new MenuSpec?[]
        {
            new(L.T("storages.browse"), () => MainWindow.Instance?.Navigate("files", "/" + s.Str("name")), "folder-open"),
            fromRemote ? null : new MenuSpec(L.T("common.edit"), () => Edit(s), "edit"),
            new(L.T("storages.test"), () => Test(s), "check"),
            hasAuth && !fromRemote ? new MenuSpec(L.T("storages.relogin"), () => Login(s), "qr") : null,
            MenuSpec.Sep,
            fromRemote ? null : new MenuSpec(L.T("common.delete"), () => Remove(s), "delete", Danger: true),
        };
    }

    private static string Flags(JObj s)
    {
        var f = new List<string>();
        if (s.Bool("read_only")) f.Add(L.T("storages.read_only"));
        if (s.Bool("hidden_from_ai")) f.Add(L.T("storages.hidden_ai"));
        if (s.Bool("disabled")) f.Add(L.T("storages.disabled"));
        if (s.Long("remote_id") > 0) f.Add(L.T("storages.from_remote"));
        return string.Join(" · ", f);
    }

    public static UIElement StatusView(JObj s)
    {
        var st = s.Str("status");
        var (text, color) = st switch
        {
            "ok" or "" => (L.T("storages.status_ok"), Theme.Success),
            "auth_expired" or "needs_login" => (L.T("files.needs_login"), Theme.Warning),
            "disabled" => (L.T("files.status_disabled"), Theme.Text3),
            _ => (s.Str("status_message").Length > 0 ? s.Str("status_message") : L.T("files.status_error"), Theme.Danger),
        };
        var row = K.Row(6, K.Dot(color), K.Text(text, 12, TK.Text2));
        if (s.Str("status_message").Length > 0) K.Tip(row, s.Str("status_message"));
        return row;
    }

    public override IEnumerable<UIElement?> Toolbar() => new UIElement?[]
    {
        K.ToolButton(L.T("storages.add"), "add", Add),
        K.IconButton("refresh", L.T("common.refresh"), Reload),
    };

    protected override async Task Load()
    {
        if (AppState.Drivers.Count == 0) await AppState.LoadDrivers();
        var items = await Api.Items("/storages");
        table.SetEmpty(EmptyState.Make("cloud", L.T("files.no_storages"), L.T("files.no_storages_detail"), K.Primary(L.T("storages.add"), Add, "add")));
        table.SetRows(items);
    }

    private void Saved()
    {
        Reload();
        Ui.Run(AppState.RefreshRoot);
    }

    /// <summary>存储有变化：刷新侧栏与设置窗口里的存储列表</summary>
    public static void Changed()
    {
        Ui.Run(AppState.RefreshRoot);
        SettingsWindow.ReloadPage("storages");
    }

    public void Add() => AddStorage(Saved);

    /// <summary>主窗口侧栏的存储右键菜单：按名字找到本机存储后编辑或重新登录</summary>
    public static void OpenByName(string name, bool relogin) => Ui.Run(async () =>
    {
        try
        {
            if (AppState.Drivers.Count == 0) await AppState.LoadDrivers();
            var items = await AppState.Api.Items("/storages");
            var s = items.FirstOrDefault(x => x.Str("name") == name && x.Long("remote_id") == 0);
            if (s == null) return;
            if (relogin) LoginDialog.Open(s.Long("id"), null, null, (_, _) => Changed());
            else if (Driver(s.Str("driver")) is { } d) StorageEditor.Open(d, s, Changed);
        }
        catch (Exception e) { Dialogs.Error(L.T("common.failed"), Errors.Text(e)); }
    });

    /// <summary>添加存储：先选驱动（按网盘 / 对象存储 / 文件协议 / 本机分组），再填表单</summary>
    public static void AddStorage(Action saved)
    {
        var d = new Dialog(L.T("storages.add"), 620);
        var col = K.Col(14);
        foreach (var group in new[] { "netdisk", "object", "protocol", "local", "lemuni" })
        {
            var drivers = AppState.Drivers.Where(x => x.Str("group") == group && !x.Bool("hidden") && (!x.Bool("admin_only") || AppState.IsAdmin)).ToList();
            if (drivers.Count == 0) continue;
            var wrap = new WrapPanel();
            foreach (var drv in drivers)
            {
                var dv = drv;
                var b = new Btn
                {
                    Width = 180, Margin = new Thickness(0, 0, 8, 8), Padding = new Thickness(10, 8, 10, 8), CornerRadius = new CornerRadius(6),
                    NormalKey = TK.Elevated, BorderKey = TK.Border, BorderThickness = new Thickness(1),
                    Child = K.Row(8, K.Icon(group == "local" ? "drive" : group == "protocol" ? "globe" : "cloud", 16, TK.Accent), K.Grow(K.Text(L.Bi(dv, "name", "name_en"), 12.5))),
                };
                b.UpdateLook();
                b.Click += () =>
                {
                    d.Accept();
                    Ui.Post(() => StorageEditor.Open(dv, null, saved));
                };
                wrap.Children.Add(b);
            }
            col.Children.Add(K.Col(6, K.Text(L.T("drivers.group." + (group == "lemuni" ? "protocol" : group)), 11.5, TK.Text3, FontWeights.SemiBold), wrap));
        }
        d.SetBody(col, scroll: true);
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.ShowModal();
    }

    private void Edit(JObj s)
    {
        if (s.Long("remote_id") > 0) return;
        if (Driver(s.Str("driver")) is { } d) StorageEditor.Open(d, s, Saved);
    }

    private void Test(JObj s) => Ui.Run(async () =>
    {
        try
        {
            var r = await Api.Post($"/storages/{s.Long("id")}/test", null, null, 60000);
            Toast.Success(L.T("storages.test_ok") + (r.Str("message").Length > 0 ? "：" + r.Str("message") : ""));
        }
        catch (Exception e) { Dialogs.Error(L.T("storages.test_failed"), Errors.Text(e)); }
        Reload();
    });

    private void Login(JObj s)
    {
        LoginDialog.Open(s.Long("id"), null, null, (_, _) => Saved());
    }

    private void Remove(JObj? s)
    {
        if (s == null || s.Long("remote_id") > 0) return;
        if (!Dialogs.Confirm(L.T("storages.delete_title", "name", s.Str("name")), L.T("storages.delete_detail"), L.T("common.delete"), danger: true)) return;
        Run(async () =>
        {
            await Api.Delete($"/storages/{s.Long("id")}");
            await AppState.RefreshRoot();
        });
    }
}

/// <summary>
/// 驱动表单（字段按 /drivers 声明通用渲染）：显示条件、密钥字段只写不读、高级选项折叠、「i」说明（没有说明的字段不画「i」）。
/// from_auth 字段一律不画成输入框（docs/drivers.md §3.3）；accessory 放在 accessoryKey 字段（登录方式下拉）同一行的右边。
/// </summary>
internal sealed class DriverFormView : Flex
{
    private readonly List<JObj> fields;
    public readonly Dictionary<string, object?> Values;
    private readonly Dictionary<string, FrameworkElement> rows = new(StringComparer.Ordinal);
    private readonly bool edit;
    private readonly JObj? original;
    private bool showAdvanced;
    private readonly Btn? advancedToggle;
    public event Action? Changed;

    private readonly string? accessoryKey;
    private readonly UIElement? accessory;

    /// <summary>登录方式下拉里不显示的选项（本端不支持的 webview 方式）</summary>
    private readonly ICollection<string> hiddenOptions;

    public DriverFormView(List<JObj> fields, JObj? config, bool edit, bool hideFromAuth = true, string? accessoryKey = null, UIElement? accessory = null, ICollection<string>? hiddenOptions = null)
    {
        this.hiddenOptions = hiddenOptions ?? Array.Empty<string>();
        this.accessoryKey = accessoryKey;
        this.accessory = accessory;
        Horizontal = false;
        Spacing = 0;
        this.fields = fields;
        this.edit = edit;
        original = config;
        Values = DriverForm.InitialValues(fields, config);
        foreach (var f in fields)
        {
            if (hideFromAuth && !DriverForm.Editable(f)) continue;
            var row = K.FormRow(L.Bi(f) + (f.Bool("required") ? " *" : ""), Control(f), Help(f), 140, f.Str("type") == "textarea");
            rows[f.Str("key")] = row;
        }
        if (fields.Any(f => f.Bool("advanced") && rows.ContainsKey(f.Str("key"))))
        {
            advancedToggle = K.Link(L.T("storages.advanced"), () =>
            {
                showAdvanced = !showAdvanced;
                Render();
            });
        }
        Render();
    }

    /// <summary>字段说明：英文界面用 help_en（没有时退回 help）；都为空时返回 null（不画「i」）</summary>
    public static string? Help(JObj f)
    {
        var h = (L.IsZh ? f.Str("help") : f.Str("help_en")).Trim();
        if (h.Length == 0) h = (L.IsZh ? f.Str("help_en") : f.Str("help")).Trim();
        return h.Length > 0 ? h : null;
    }

    private FrameworkElement Control(JObj f)
    {
        var k = f.Str("key");
        var v = Values.TryGetValue(k, out var x) ? x : null;
        switch (f.Str("type"))
        {
            case "bool":
            {
                var c = K.Check("", Json.AsBool(v));
                c.Checked += (_, _) => Set(k, true);
                c.Unchecked += (_, _) => Set(k, false);
                return c;
            }
            case "select":
            {
                var opts = f.ArrOrEmpty("options").Objs().Select(o => (Json.AsString(o["value"]), L.Bi(o)))
                    .Where(o => k != accessoryKey || !hiddenOptions.Contains(o.Item1) || o.Item1 == Json.AsString(v)).ToList();
                var c = K.Combo(opts, Json.AsString(v), val => Set(k, val), 200);
                c.HorizontalAlignment = HorizontalAlignment.Left;
                if (k == accessoryKey && accessory != null)
                {
                    // 登录方式下拉右边同一行：登录按钮与状态（docs/desktop.md §6.1.1）
                    var row = K.Row(10, c, accessory);
                    row.HorizontalAlignment = HorizontalAlignment.Left;
                    return row;
                }
                return c;
            }
            default:
            {
                var secretSet = edit && DriverForm.IsSecretSet(original?[k]);
                var ph = secretSet ? L.T("storages.secret_set") : f.Str("placeholder");
                if (f.Bool("secret") || f.Str("type") == "password")
                {
                    var p = new PasswordField(ph);
                    p.Box.PasswordChanged += (_, _) => Set(k, p.Password, false);
                    return p;
                }
                var t = new Field(Json.AsString(v), ph, mono: f.Str("type") is "path" or "textarea", multiline: f.Str("type") == "textarea");
                if (f.Str("type") == "textarea") t.Height = 90;
                t.Changed += s => Set(k, s, false);
                return t;
            }
        }
    }

    private void Set(string k, object? v, bool render = true)
    {
        Values[k] = v;
        if (render) Render();
        Changed?.Invoke();
    }

    private void Render()
    {
        Children.Clear();
        var vis = DriverForm.VisibleFields(fields, Values).Select(f => f.Str("key")).ToHashSet();
        foreach (var f in fields.Where(f => !f.Bool("advanced")))
            if (vis.Contains(f.Str("key")) && rows.TryGetValue(f.Str("key"), out var r)) Children.Add(r);
        if (advancedToggle != null)
        {
            Children.Add(K.Margin(K.Left(advancedToggle), 140, 2, 0, 10));
            if (showAdvanced)
                foreach (var f in fields.Where(f => f.Bool("advanced")))
                    if (vis.Contains(f.Str("key")) && rows.TryGetValue(f.Str("key"), out var r)) Children.Add(r);
        }
    }
}

/// <summary>
/// 新建 / 编辑存储（docs/desktop.md §6.1.1）：登录方式下拉右边同一行是登录按钮（文字随方式变化）与登录状态
/// （未登录 / 已登录：账号 / 需要重新登录）；没有登录方式下拉的驱动单独一行「登录」。from_auth 字段不画输入框。
/// </summary>
internal static class StorageEditor
{
    public static void Open(JObj driver, JObj? storage, Action saved)
    {
        var title = storage == null ? L.T("storages.add_title", "driver", L.Bi(driver, "name", "name_en")) : L.T("storages.edit_title", "name", storage.Str("name"));
        var d = new Dialog(title, 640);
        var fields = driver.ArrOrEmpty("fields").Objs().ToList();
        var auth = driver.ObjOrEmpty("auth");
        var hasAuth = auth.Strs("modes").Count > 0;
        var modeField = auth.Str("mode_field");
        if (modeField.Length > 0 && !fields.Any(f => f.Str("key") == modeField && f.Str("type") == "select")) modeField = "";
        var savedConfig = storage?.ObjOrEmpty("config");
        var name = new Field(storage?.Str("name") ?? "", L.T("storages.name_ph"));
        var readOnly = K.Check(L.T("storages.read_only"), storage?.Bool("read_only") ?? false);
        var hiddenAI = K.Check(L.T("storages.hidden_ai"), storage?.Bool("hidden_from_ai") ?? false);
        var disabled = K.Check(L.T("storages.disabled"), storage?.Bool("disabled") ?? false);

        // 登录按钮与状态
        var authSession = "";
        var account = "";
        var loggedInHere = false;
        var loginBtn = K.Button(L.T("win.login.auth"), () => { }, "key");
        var stateDot = K.Dot(Theme.Text3);
        var stateText = K.Text("", 12, TK.Text2);
        var loginLine = K.Row(10, loginBtn, K.Row(6, stateDot, stateText));
        loginLine.HorizontalAlignment = HorizontalAlignment.Left;
        // 没有 WebView2 运行库时不显示需要内嵌浏览器的登录方式（AuthInfo.webview_modes）
        var hiddenModes = WebLoginWindow.RuntimeAvailable || Dialog.Suppress ? new List<string>() : auth.Strs("webview_modes");
        var form = new DriverFormView(fields, savedConfig, storage != null, true, modeField.Length > 0 ? modeField : null, modeField.Length > 0 ? loginLine : null, hiddenModes);
        var savedMode = storage != null ? DriverForm.CurrentMode(driver, DriverForm.InitialValues(fields, savedConfig)) : "";
        var lastMode = DriverForm.CurrentMode(driver, form.Values);
        FrameworkElement? loginRow = hasAuth && modeField.Length == 0 ? K.FormRow(L.T("win.login.row"), loginLine, null, 140) : null;

        void UpdateLogin()
        {
            var mode = DriverForm.CurrentMode(driver, form.Values);
            if (mode != lastMode)
            {
                // 换了登录方式：之前那次登录作废
                lastMode = mode;
                authSession = "";
                account = "";
                loggedInHere = false;
            }
            var needs = DriverForm.NeedsInteractiveAuth(driver, form.Values);
            loginLine.Visibility = needs ? Visibility.Visible : Visibility.Collapsed;
            if (loginRow != null) loginRow.Visibility = needs ? Visibility.Visible : Visibility.Collapsed;
            if (!needs) return;
            var kind = DriverForm.LoginKind(driver, mode);
            loginBtn.Child = K.Row(6, K.Icon(kind switch { "qr" => "qr", "web" => "globe", "cookie" or "token" => "paste", "device" => "link", _ => "key" }, 14), K.Label(L.T("win.login." + kind), 12));
            K.SetText(loginBtn, L.T("win.login." + kind));
            loginBtn.IsEnabled = true;
            string text;
            Color color;
            if (loggedInHere)
            {
                text = account.Length > 0 ? L.T("win.login.state_ok_account", "account", account) : L.T("win.login.state_ok");
                color = Theme.Success;
            }
            else if (storage != null && mode != savedMode)
            {
                // 换了登录方式：新内核（AuthInfo 带 mode_actions）支持 login/start 带上表单里尚未保存的配置直接登录；旧内核只能先保存
                if (DriverForm.SupportsLoginWithConfig(driver))
                {
                    text = L.T("win.login.state_none");
                    color = Theme.Text3;
                }
                else
                {
                    text = L.T("win.login.state_after_save");
                    color = Theme.Text3;
                    loginBtn.IsEnabled = false;
                }
            }
            else if (storage != null && storage.Str("status") is "auth_expired" or "needs_login")
            {
                text = L.T("win.login.state_expired");
                color = Theme.Warning;
            }
            else if (storage != null)
            {
                var acc = DriverForm.SavedAccount(driver, savedConfig);
                text = acc.Length > 0 ? L.T("win.login.state_ok_account", "account", acc) : L.T("win.login.state_ok");
                color = Theme.Success;
            }
            else
            {
                text = L.T("win.login.state_none");
                color = Theme.Text3;
            }
            stateText.Text = text;
            stateDot.Fill = new SolidColorBrush(color);
            K.Tip(stateText, text);
        }
        loginBtn.Click += () =>
        {
            var cfg = DriverForm.AuthPrefill(fields, form.Values);
            // 编辑已有存储：换了登录方式时把表单里尚未保存的配置一起交给 login/start（spec：POST /storages/{id}/login/start {"config": …}）
            var changed = storage != null && DriverForm.CurrentMode(driver, form.Values) != savedMode && DriverForm.SupportsLoginWithConfig(driver);
            LoginDialog.Open(storage?.Long("id"), storage == null ? driver.Str("id") : null, storage == null || changed ? cfg : null, (session, acc) =>
            {
                if (storage == null) authSession = session;
                account = acc;
                loggedInHere = true;
                UpdateLogin();
                if (storage != null) saved();
            });
        };
        form.Changed += UpdateLogin;
        d.SetBody(K.Col(0,
            K.FormRow(L.T("storages.col_name") + " *", name, L.T("storages.name_info"), 140),
            form, loginRow,
            K.FormRow("", K.Col(6, K.Row(4, readOnly, K.Info(L.T("storages.read_only_info"))), K.Row(4, hiddenAI, K.Info(L.T("storages.hidden_ai_info"))), storage != null ? disabled : null), null, 140)), scroll: true);
        UpdateLogin();
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.AddButton(storage == null ? L.T("common.create") : L.T("common.save"), () => Ui.Run(async () =>
        {
            d.ClearError();
            var n = name.Text.Trim();
            if (!DriverForm.ValidStorageName(n))
            {
                d.ShowError(L.T("storages.bad_name"));
                return;
            }
            var (config, errors) = DriverForm.Build(fields, form.Values, storage != null, savedConfig, authSession.Length > 0 || storage != null);
            // from_auth 字段不在表单里，由登录流程写入：不因它们为空报错
            foreach (var k in errors.Keys.ToList())
                if (fields.FirstOrDefault(x => x.Str("key") == k) is { } ff && !DriverForm.Editable(ff)) errors.Remove(k);
            if (errors.Count > 0)
            {
                var f = fields.First(x => errors.ContainsKey(x.Str("key")));
                d.ShowError(L.T("storages.field_error." + errors[f.Str("key")], "field", L.Bi(f)));
                return;
            }
            if (storage == null && DriverForm.NeedsInteractiveAuth(driver, form.Values) && authSession.Length == 0)
            {
                d.ShowError(L.T("win.login.need_login", "action", L.T("win.login." + DriverForm.LoginKind(driver, DriverForm.CurrentMode(driver, form.Values)))));
                return;
            }
            var b = Json.O("name", n, "config", config, "read_only", readOnly.IsChecked == true, "hidden_from_ai", hiddenAI.IsChecked == true, "disabled", disabled.IsChecked == true);
            try
            {
                if (storage != null) await AppState.Api.Patch($"/storages/{storage.Long("id")}", b);
                else
                {
                    b["driver"] = driver.Str("id");
                    if (authSession.Length > 0) b["auth_session"] = authSession;
                    await AppState.Api.Post("/storages", b, null, 60000);
                }
                d.Accept();
                saved();
            }
            catch (Exception e) { d.ShowError(e); }
        }), BtnKind.Primary);
        d.Loaded += (_, _) => name.FocusInput();
        d.ShowModal();
    }
}

/// <summary>
/// 交互授权（扫码 / 设备码 / 粘贴 / 内嵌官方登录页，vfs.Authenticator）：按 AuthStep 渲染，按 poll_after 轮询（对照 Web StorageLoginDialog）。
/// kind=webview 时打开 WebLoginWindow（docs/drivers.md §3.2），判定成功后把 Cookie 等经 /login/poll 一次提交。
/// </summary>
internal sealed class LoginDialog
{
    private readonly long? storageId;
    private readonly string? driverId;
    private readonly JObj? config;
    private readonly Action<string, string> onDone;
    private readonly Dialog d;
    private readonly Border content = new() { MinHeight = 260 };
    private readonly TextBlock countdown = K.Text("", 11.5, TK.Text3);
    private readonly Btn primary;
    private string session = "";
    private JObj step = new();
    private int generation;
    private System.Windows.Threading.DispatcherTimer? clock;
    private DriverFormView? inputForm;
    private WebLoginWindow? web;
    private bool webOpened;
    private string webState = "waiting";
    private string webError = "";
    private JObj? pendingWebInputs;
    /// <summary>自测：直接给定步骤，不调用接口</summary>
    public static JObj? FixedStep;

    public static void Open(long? storageId, string? driverId, JObj? config, Action<string, string> onDone) => new LoginDialog(storageId, driverId, config, onDone).Show();

    private LoginDialog(long? storageId, string? driverId, JObj? config, Action<string, string> onDone)
    {
        this.storageId = storageId;
        this.driverId = driverId;
        this.config = config;
        this.onDone = onDone;
        d = new Dialog(L.T("storages.login_title"), 440);
        d.SetBody(K.Col(8, content, K.Center(countdown)));
        d.AddButton(L.T("common.close"), d.Cancel);
        primary = d.AddButton(L.T("storages.refresh_qr"), OnPrimary, BtnKind.Primary);
        d.Closed += (_, _) => Stop();
    }

    private void Show()
    {
        if (FixedStep != null)
        {
            session = "selftest";
            Apply(FixedStep, generation);
        }
        else Start();
        d.ShowModal();
    }

    private string PollPath => storageId is { } id ? $"/storages/{id}/login/poll" : "/storages/login/poll";

    private void Stop()
    {
        generation++;
        clock?.Stop();
        clock = null;
        CloseWeb();
        pendingWebInputs = null;
    }

    private void Start()
    {
        Stop();
        var gen = generation;
        Render(loading: true);
        Ui.Run(async () =>
        {
            try
            {
                var api = AppState.Api;
                var r = storageId is { } id
                    ? await api.Post($"/storages/{id}/login/start", config != null ? Json.O("config", config) : null, null, 60000)
                    : await api.Post("/storages/login/start", Json.O("driver", driverId ?? "", "config", config ?? new JObj()), null, 60000);
                if (gen != generation) return;
                session = r.Str("session");
                Apply(r.ObjOrEmpty("step"), gen);
            }
            catch (Exception e)
            {
                if (gen != generation) return;
                Render(error: Errors.Text(e));
            }
        });
    }

    private void OnPrimary()
    {
        switch (step.Str("kind"))
        {
            case "input":
                SubmitInputs();
                break;
            case "webview":
                if (pendingWebInputs != null) SubmitWeb(pendingWebInputs);
                else OpenWeb();
                break;
            case "done":
                d.Accept();
                break;
            default:
                Start();
                break;
        }
    }

    private void Apply(JObj s, int gen)
    {
        if (s.Str("kind") != "webview") CloseWeb();
        else if (step.Str("kind") != "webview")
        {
            webOpened = false;
            webState = "waiting";
        }
        step = s;
        Render();
        var kind = s.Str("kind");
        if (kind == "done")
        {
            Stop();
            onDone(session, s.Str("account").Trim());
            Ui.After(800, () =>
            {
                try { d.Accept(); }
                catch { }
            });
            return;
        }
        if (kind == "webview" && FixedStep == null && !webOpened)
        {
            OpenWeb();
            return;
        }
        if (kind is "qrcode" or "url")
        {
            clock?.Stop();
            clock = Ui.Every(1000, Tick);
            Tick();
            if (FixedStep == null) Ui.After(DriverForm.PollDelayMs(s["poll_after"]), () => Poll(gen));
        }
    }

    private void Poll(int gen, JObj? inputs = null)
    {
        if (gen != generation || session.Length == 0) return;
        Ui.Run(async () =>
        {
            try
            {
                var b = Json.O("session", session, "inputs", inputs ?? new JObj());
                var r = await AppState.Api.Post(PollPath, b, null, 60000);
                if (gen != generation) return;
                Apply(r.Has("step") ? r.ObjOrEmpty("step") : r, gen);
            }
            catch (Exception e) when (e is ChannelException or TimeoutException)
            {
                // 通道抖动时继续轮询
                if (gen == generation) Ui.After(3000, () => Poll(gen));
            }
            catch (Exception e)
            {
                if (gen == generation) Render(error: Errors.Text(e));
            }
        });
    }

    private void SubmitInputs()
    {
        if (inputForm == null) return;
        var o = new JObj();
        foreach (var kv in inputForm.Values) o[kv.Key] = Json.AsString(kv.Value);
        Poll(generation, o);
    }

    // ---------- 内嵌官方登录页 ----------

    private void OpenWeb()
    {
        CloseWeb();
        var spec = step.Obj("webview");
        if (spec == null || !spec.Str("url").StartsWith("https://", StringComparison.OrdinalIgnoreCase))
        {
            Render(error: L.T("win.weblogin.invalid"));
            return;
        }
        webOpened = true;
        webState = "waiting";
        pendingWebInputs = null;
        Render();
        if (Dialog.Suppress) return;
        var gen = generation;
        var w = new WebLoginWindow(spec);
        w.Finished += o =>
        {
            if (gen != generation) return;
            web = null;
            switch (o.Kind)
            {
                case "success":
                    SubmitWeb(o.PollInputs());
                    break;
                case "timeout":
                    webState = "timeout";
                    Render();
                    break;
                case "error":
                    webState = "error";
                    webError = o.Error;
                    Render();
                    break;
                default:
                    webState = "cancelled";
                    Render();
                    break;
            }
        };
        web = w;
        w.Show();
    }

    private void CloseWeb()
    {
        var w = web;
        web = null;
        try { w?.Close(); }
        catch { }
    }

    /// <summary>一次提交登录页取到的凭据（不按 poll_after 轮询：没有 webview_* 键的 poll 不会推进）</summary>
    private void SubmitWeb(JObj inputs)
    {
        var gen = generation;
        if (session.Length == 0) return;
        pendingWebInputs = null;
        webState = "submitting";
        Render();
        Ui.Run(async () =>
        {
            try
            {
                var r = await AppState.Api.Post(PollPath, Json.O("session", session, "inputs", inputs), null, 90000);
                if (gen != generation) return;
                var next = r.Has("step") ? r.ObjOrEmpty("step") : r;
                if (next.Str("kind") == "webview")
                {
                    // 服务器没有接受这次提交（仍停在登录页）：显示原因，由用户重新打开登录页
                    webState = "incomplete";
                    webError = next.Str("message");
                    step = next;
                    Render();
                    return;
                }
                Apply(next, gen);
            }
            catch (Exception e)
            {
                if (gen != generation) return;
                if (e is ChannelException or TimeoutException || e is ApiError { Code: "unavailable" or "rate_limited" })
                {
                    // 网络或限流：会话保留，凭据只留在内存里，可以重新提交
                    pendingWebInputs = inputs;
                    webState = "retry";
                    webError = Errors.Text(e);
                    Render();
                }
                else Render(error: Errors.Text(e));
            }
        });
    }

    private void Tick()
    {
        var exp = Fmt.Time(step["expires_at"]);
        if (exp == null)
        {
            countdown.Text = "";
            return;
        }
        var left = (int)(exp.Value - DateTime.Now).TotalSeconds;
        countdown.Text = left > 0 ? L.T("storages.expires_in", "s", left) : L.T("storages.qr_expired");
    }

    // ---------- 渲染 ----------

    private void SetPrimary(string? text)
    {
        primary.Visibility = text == null ? Visibility.Collapsed : Visibility.Visible;
        if (text != null) K.SetText(primary, text);
    }

    private void Render(bool loading = false, string? error = null)
    {
        inputForm = null;
        if (loading)
        {
            content.Child = K.Center(K.Spin(22));
            SetPrimary(null);
            return;
        }
        if (error != null)
        {
            content.Child = EmptyState.Make("error", L.T("storages.login_failed"), error);
            SetPrimary(L.T("common.retry"));
            step = new JObj();
            return;
        }
        var msg = step.Str("message");
        switch (step.Str("kind"))
        {
            case "qrcode":
            {
                var scanned = step.Str("status") == "scanned";
                content.Child = K.Col(10, K.Center(QrImage(step, 220)), K.Center(K.Text(scanned ? L.T("storages.scanned") : msg.Length > 0 ? msg : L.T("storages.scan_hint"), 12.5, scanned ? TK.Success : TK.Text2, wrap: true)));
                SetPrimary(L.T("storages.refresh_qr"));
                break;
            }
            case "url":
            {
                var url = step.Str("url");
                var code = K.Selectable(step.Str("user_code"), 22, TK.Text, mono: true);
                code.HorizontalAlignment = HorizontalAlignment.Center;
                content.Child = K.Col(12, K.Text(msg.Length > 0 ? msg : L.T("storages.open_url_hint"), 12.5, TK.Text2, wrap: true),
                    step.Str("user_code").Length > 0 ? code : null,
                    K.Center(K.Button(L.T("storages.open_url"), () => MainWindow.OpenUrl(url), "open-external", BtnKind.Primary)),
                    K.Center(K.Selectable(url, 11, TK.Text3, mono: true)));
                SetPrimary(L.T("storages.refresh_qr"));
                break;
            }
            case "input":
            {
                inputForm = new DriverFormView(step.ArrOrEmpty("fields").Objs().ToList(), null, false, false);
                // 授权码类登录：输入框上方是「打开授权页」（用系统浏览器打开）
                var authUrl = step.Str("url");
                var open = authUrl.StartsWith("https://", StringComparison.OrdinalIgnoreCase) || authUrl.StartsWith("http://", StringComparison.OrdinalIgnoreCase)
                    ? K.Left(K.Button(L.T("win.login.open_auth_page"), () => MainWindow.OpenUrl(authUrl), "open-external"))
                    : null;
                content.Child = K.Col(10, msg.Length > 0 ? K.Text(msg, 12.5, TK.Text2, wrap: true) : null, open, inputForm);
                SetPrimary(L.T("common.continue"));
                break;
            }
            case "webview":
            {
                var host = Uri.TryCreate(step.ObjOrEmpty("webview").Str("url"), UriKind.Absolute, out var u) ? u.Host : "";
                var state = webState switch
                {
                    "submitting" => L.T("win.weblogin.submitting"),
                    "cancelled" => L.T("win.weblogin.cancelled"),
                    "timeout" => L.T("win.weblogin.timeout"),
                    "retry" => L.T("win.weblogin.retry") + (webError.Length > 0 ? "\n" + webError : ""),
                    "incomplete" => webError.Length > 0 ? webError : L.T("win.weblogin.incomplete"),
                    "error" => webError,
                    _ => L.T("win.weblogin.waiting"),
                };
                content.Child = K.Col(12, K.Center(K.Icon("globe", 40, TK.Accent)), K.Center(K.Text(host, 13, TK.Text, FontWeights.SemiBold)),
                    K.Text(msg.Length > 0 ? msg : L.T("win.weblogin.hint"), 12.5, TK.Text2, wrap: true),
                    webState == "submitting" ? K.Center(K.Spin(18)) : K.Text(state, 12, webState is "retry" or "incomplete" or "error" or "timeout" ? TK.Warning : TK.Text3, wrap: true));
                SetPrimary(webState == "submitting" ? null : pendingWebInputs != null ? L.T("win.weblogin.resubmit") : L.T("win.weblogin.open"));
                break;
            }
            case "done":
                content.Child = EmptyState.Make("success", L.T("storages.login_ok"),
                    step.Str("account").Trim().Length > 0 ? L.T("win.login.state_ok_account", "account", step.Str("account").Trim()) : null);
                SetPrimary(L.T("common.done"));
                break;
            case "expired":
                content.Child = EmptyState.Make("clock", L.T("storages.qr_expired"), msg.Length > 0 ? msg : null);
                SetPrimary(L.T("storages.refresh_qr"));
                break;
            default:
                content.Child = EmptyState.Make("error", L.T("storages.login_failed"), msg.Length > 0 ? msg : null);
                SetPrimary(L.T("common.retry"));
                break;
        }
    }

    /// <summary>二维码：qr_content 由界面编码绘制；后端只给图片时用 qr_image（data URL）</summary>
    public static FrameworkElement QrImage(JObj step, double size)
    {
        var content = step.Str("qr_content");
        if (content.Length > 0)
        {
            try { return QrView(QrCode.EncodeText(content), size); }
            catch (Exception e) { return K.Error(e.Message); }
        }
        var img = step.Str("qr_image");
        var comma = img.IndexOf(',');
        if (img.StartsWith("data:", StringComparison.Ordinal) && comma > 0)
        {
            try
            {
                var bmp = new BitmapImage();
                bmp.BeginInit();
                bmp.CacheOption = BitmapCacheOption.OnLoad;
                bmp.StreamSource = new System.IO.MemoryStream(Convert.FromBase64String(img.Substring(comma + 1)));
                bmp.EndInit();
                bmp.Freeze();
                return new Image { Source = bmp, Width = size, Height = size };
            }
            catch (Exception e) { return K.Error(e.Message); }
        }
        return K.Error(L.T("storages.login_failed"));
    }

    /// <summary>二维码绘制：白底黑块，四模块静区（深色外观下也保持白底，手机才能识别）</summary>
    public static FrameworkElement QrView(QrCode qr, double size)
    {
        var n = qr.Size + 8;
        var g = new StreamGeometry();
        using (var ctx = g.Open())
        {
            for (var y = 0; y < qr.Size; y++)
                for (var x = 0; x < qr.Size; x++)
                    if (qr[x, y])
                    {
                        ctx.BeginFigure(new Point(x + 4, y + 4), true, true);
                        ctx.LineTo(new Point(x + 5, y + 4), false, false);
                        ctx.LineTo(new Point(x + 5, y + 5), false, false);
                        ctx.LineTo(new Point(x + 4, y + 5), false, false);
                    }
        }
        g.Freeze();
        var path = new Path { Data = g, Fill = Brushes.Black, Stretch = Stretch.Fill, Width = size * qr.Size / n, Height = size * qr.Size / n, SnapsToDevicePixels = true };
        RenderOptions.SetEdgeMode(path, EdgeMode.Aliased);
        return new Border { Width = size, Height = size, Background = Brushes.White, CornerRadius = new CornerRadius(6), Child = path };
    }
}
