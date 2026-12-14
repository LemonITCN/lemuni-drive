using System.Globalization;
using System.Windows;
using System.Windows.Controls;
using TK = LemuniDrive.Theme.K;

namespace LemuniDrive;

/// <summary>远程服务器与管理代理（Web views/RemotesView.vue）：添加（地址、账号、密码、两步验证码；明文 http 二次确认）、重新登录、删除、进入「管理服务器」</summary>
internal sealed class RemotesPage : Page
{
    public override string Id => "remotes";
    public override string Title => L.T("nav.remotes");

    private Table table = null!;

    protected override void Build()
    {
        table = new Table(new[]
        {
            new Column { Header = L.T("remotes.col_name"), SortKey = r => r.Str("name"), Cell = r => K.Row(8, K.Icon("server", 15, TK.Accent), K.Grow(K.Text(r.Str("name"), 12.5))) },
            Column.Text(L.T("remotes.col_url"), r => r.Str("url"), 0, null, TK.Text2, mono: true),
            Column.Text(L.T("remotes.col_user"), r => r.Str("username") + (r.Bool("is_admin") ? " · " + L.T("users.admin") : ""), 150, null, TK.Text2),
            Column.Text(L.T("remotes.col_version"), r => r.Str("server_version"), 100, null, TK.Text2),
            new Column { Header = L.T("storages.col_status"), Width = 150, Cell = StoragesPage.StatusView },
        });
        table.Activated += r => MainWindow.Instance?.Navigate("files", "/" + r.Str("name"));
        table.DeleteRequested += sel => Remove(sel.FirstOrDefault());
        table.MenuFor = sel => sel.Count == 0 ? new MenuSpec?[] { new(L.T("remotes.add"), () => RemoteDialog.Open(null, Reload), "add") } : new MenuSpec?[]
        {
            new(L.T("storages.browse"), () => MainWindow.Instance?.Navigate("files", "/" + sel[0].Str("name")), "folder-open"),
            new(L.T("remotes.manage"), () => Manage(sel[0]), "settings"),
            new(L.T("remotes.relogin"), () => RemoteDialog.Open(sel[0], Reload), "key"),
            MenuSpec.Sep,
            new(L.T("common.delete"), () => Remove(sel[0]), "delete", Danger: true),
        };
        table.SetEmpty(EmptyState.Make("server", L.T("remotes.empty"), L.T("remotes.empty_detail"), K.Primary(L.T("remotes.add"), () => RemoteDialog.Open(null, Reload), "add")));
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        g.Children.Add(Hint(L.T("remotes.hint"), L.T("remotes.info")));
        Grid.SetRow(table, 1);
        g.Children.Add(table);
        Content.Child = g;
    }

    public override IEnumerable<UIElement?> Toolbar() => new UIElement?[]
    {
        K.ToolButton(L.T("remotes.add"), "add", () => RemoteDialog.Open(null, Reload)),
        K.IconButton("refresh", L.T("common.refresh"), Reload),
    };

    protected override async Task Load() => table.SetRows(await Api.Local.Items("/remotes"));

    private static void Manage(JObj r)
    {
        if (!r.Bool("is_admin"))
        {
            Dialogs.Error(L.T("remotes.manage"), L.T("remotes.not_admin"));
            return;
        }
        MainWindow.Instance?.ManageRemote(r);
    }

    private void Remove(JObj? r)
    {
        if (r == null) return;
        if (!Dialogs.Confirm(L.T("remotes.delete_title", "name", r.Str("name")), L.T("remotes.delete_detail"), L.T("common.delete"), danger: true)) return;
        Run(async () =>
        {
            await Api.Local.Delete($"/remotes/{r.Long("id")}");
            await AppState.RefreshRoot();
        });
    }
}

internal static class RemoteDialog
{
    public static void Open(JObj? remote, Action saved)
    {
        var d = new Dialog(remote == null ? L.T("remotes.add") : L.T("remotes.relogin_title", "name", remote.Str("name")), 520);
        var name = new Field("", L.T("remotes.name_ph"));
        var url = new Field("", "https://drive.example.com", mono: true);
        var user = new Field(remote?.Str("username") ?? "");
        var password = new PasswordField();
        var code = new Field("", "123456", mono: true);
        var rows = new List<UIElement?>();
        if (remote == null)
        {
            rows.Add(K.Margin(K.Text(L.T("remotes.hint"), 12, TK.Text2, wrap: true), 0, 0, 0, 12));
            rows.Add(K.FormRow(L.T("remotes.col_name"), name, L.T("remotes.name_info")));
            rows.Add(K.FormRow(L.T("remotes.col_url"), url));
            rows.Add(K.FormRow(L.T("remotes.col_user"), user));
        }
        rows.Add(K.FormRow(L.T("remotes.password"), password));
        rows.Add(K.FormRow(L.T("remotes.code"), code, L.T("remotes.code_info")));
        d.SetBody(K.Col(0, rows));
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.AddButton(remote == null ? L.T("remotes.add_ok") : L.T("remotes.login"), () => Ui.Run(async () =>
        {
            d.ClearError();
            try
            {
                if (remote != null)
                    await Api.Local.Post($"/remotes/{remote.Long("id")}/login", Json.O("password", password.Password, "code", code.Text.Trim()), null, 60000);
                else
                {
                    var u = url.Text.Trim();
                    var b = Json.O("name", name.Text.Trim(), "url", u, "username", user.Text.Trim(), "password", password.Password, "code", code.Text.Trim());
                    if (u.StartsWith("http://", StringComparison.OrdinalIgnoreCase))
                    {
                        // 明文 http 只允许回环与私有网段，并需二次确认（spec §11）
                        if (!Dialogs.Confirm(L.T("remotes.plain_title"), L.T("remotes.plain_detail"), L.T("remotes.plain_ok"), danger: true)) return;
                        b["confirm_plain_http"] = true;
                    }
                    await Api.Local.Post("/remotes", b, null, 60000);
                }
                d.Accept();
                saved();
                await AppState.RefreshRoot();
            }
            catch (Exception e) { d.ShowError(e); }
        }), BtnKind.Primary);
        d.ShowModal();
    }
}

/// <summary>账号与授权（Web views/admin/UsersView.vue）：新建、停用、重置密码 / 两步验证、解锁、按存储授权（read / write / delete / manage + 子目录）</summary>
internal sealed class UsersPage : Page
{
    public override string Id => "users";
    public override string Title => L.T("nav.users");

    private Table table = null!;

    protected override void Build()
    {
        table = new Table(new[]
        {
            new Column { Header = L.T("users.col_username"), SortKey = r => r.Str("username"), Cell = r => K.Row(8, K.Icon(r.Bool("is_admin") ? "shield" : "user", 15, TK.Text2), K.Grow(K.Text(r.Str("username"), 12.5))) },
            Column.Text(L.T("users.col_display"), r => r.Str("display_name"), 0, null, TK.Text2),
            Column.Text(L.T("users.col_role"), r => r.Bool("is_admin") ? L.T("users.admin") : L.T("users.member"), 100, null, TK.Text2),
            Column.Text(L.T("users.col_totp"), r => r.Bool("totp_enabled") ? L.T("users.totp_on") : L.T("users.totp_off"), 90, null, TK.Text2),
            new Column { Header = L.T("storages.col_status"), Width = 100, Cell = r => K.Left(r.Bool("disabled") ? K.Badge(L.T("users.disabled")) : Locked(r) ? K.Badge(L.T("users.locked"), TK.Warning, TK.WarningSoft) : K.Badge(L.T("users.active"), TK.Success, TK.SuccessSoft)) },
            Column.Text(L.T("users.col_last"), r => Fmt.Date(r["last_login_at"]), 150, r => Fmt.Time(r["last_login_at"]) ?? DateTime.MinValue, TK.Text2),
        });
        table.Activated += u => GrantsDialog.Open(L.T("users.grants_title", "name", u.Str("username")), async () => await AppState.Api.Items($"/admin/users/{u.Long("id")}/grants"),
            async items => { await AppState.Api.Put($"/admin/users/{u.Long("id")}/grants", Json.O("items", items)); });
        table.MenuFor = sel => sel.Count == 0 ? new MenuSpec?[] { new(L.T("users.add"), Add, "add") } : MenuFor(sel[0]);
        table.SetEmpty(EmptyState.Make("users", L.T("users.empty"), L.T("users.empty_detail"), K.Primary(L.T("users.add"), Add, "add")));
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        g.Children.Add(Hint(L.T("users.hint"), L.T("users.info")));
        Grid.SetRow(table, 1);
        g.Children.Add(table);
        Content.Child = g;
    }

    private static bool Locked(JObj u) => Fmt.Time(u["locked_until"]) is { } t && t > DateTime.Now || u.Bool("locked");

    private IEnumerable<MenuSpec?> MenuFor(JObj u) => new MenuSpec?[]
    {
        new(L.T("users.grants"), () => GrantsDialog.Open(L.T("users.grants_title", "name", u.Str("username")), async () => await Api.Items($"/admin/users/{u.Long("id")}/grants"),
            async items => { await Api.Put($"/admin/users/{u.Long("id")}/grants", Json.O("items", items)); }), "key"),
        new(u.Bool("disabled") ? L.T("users.enable") : L.T("users.disable"), () => Run(() => Api.Patch($"/admin/users/{u.Long("id")}", Json.O("disabled", !u.Bool("disabled")))), "lock"),
        Locked(u) ? new MenuSpec(L.T("users.unlock"), () => Run(() => Api.Post($"/admin/users/{u.Long("id")}/unlock")), "unlock") : null,
        new(L.T("users.reset_password"), () => ResetPassword(u), "key"),
        u.Bool("totp_enabled") ? new MenuSpec(L.T("users.reset_totp"), () =>
        {
            if (Dialogs.Confirm(L.T("users.reset_totp"), L.T("users.reset_totp_confirm"), L.T("users.reset_totp"), danger: true))
                Run(() => Api.Post($"/admin/users/{u.Long("id")}/reset-totp"));
        }, "shield") : null,
        MenuSpec.Sep,
        new(L.T("common.delete"), () =>
        {
            if (Dialogs.Confirm(L.T("users.delete_title", "name", u.Str("username")), "", L.T("common.delete"), danger: true))
                Run(() => Api.Delete($"/admin/users/{u.Long("id")}"));
        }, "delete", Danger: true),
    };

    private void ResetPassword(JObj u)
    {
        var p = Dialogs.Prompt(L.T("users.reset_password"), L.T("users.password_rule"), "", L.T("common.save"));
        if (p == null) return;
        Run(() => Api.Post($"/admin/users/{u.Long("id")}/reset-password", Json.O("password", p)));
    }

    public override IEnumerable<UIElement?> Toolbar() => new UIElement?[]
    {
        K.ToolButton(L.T("users.add"), "add", Add),
        K.IconButton("refresh", L.T("common.refresh"), Reload),
    };

    protected override async Task Load() => table.SetRows(await Api.Items("/admin/users"));

    private void Add()
    {
        var d = new Dialog(L.T("users.add"), 500);
        var username = new Field();
        var display = new Field();
        var password = new PasswordField();
        var admin = K.Check(L.T("users.make_admin"), false);
        var canAdd = K.Check(L.T("users.can_add_storage"), false);
        d.SetBody(K.Col(0, K.FormRow(L.T("users.col_username"), username), K.FormRow(L.T("users.col_display"), display),
            K.FormRow(L.T("remotes.password"), password, L.T("users.password_rule")), K.FormRow("", K.Col(6, admin, canAdd))));
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.AddButton(L.T("common.create"), () => Ui.Run(async () =>
        {
            d.ClearError();
            try
            {
                await Api.Post("/admin/users", Json.O("username", username.Text.Trim(), "display_name", display.Text.Trim(), "password", password.Password,
                    "is_admin", admin.IsChecked == true, "can_add_storage", canAdd.IsChecked == true));
                d.Accept();
                Reload();
            }
            catch (Exception e) { d.ShowError(e); }
        }), BtnKind.Primary);
        d.ShowModal();
    }
}

/// <summary>按路径授权的编辑（账号的存储授权、令牌与本机默认 AI 权限共用）：每行一个路径与权限</summary>
internal static class GrantsDialog
{
    public static readonly (string, string)[] Perms = { ("read", ""), ("write", ""), ("delete", ""), ("manage", "") };

    public static void Open(string title, Func<Task<List<JObj>>> load, Func<JArr, Task> save)
    {
        var d = new Dialog(title, 560);
        var list = new StackPanel();
        void AddRow(string path, string perm)
        {
            var p = new Field(path, "/", mono: true);
            var c = K.Combo(Perms.Select(x => (x.Item1, L.T("perm." + x.Item1))), perm.Length > 0 ? perm : "read", null, 110);
            Grid? row = null;
            var del = K.IconButton("delete", L.T("common.delete"), () => list.Children.Remove(row!), 14);
            row = new Grid { Margin = new Thickness(0, 0, 0, 6), Tag = (p, c) };
            row.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
            row.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
            row.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
            row.Children.Add(p);
            c.Margin = new Thickness(6, 0, 4, 0);
            Grid.SetColumn(c, 1);
            row.Children.Add(c);
            Grid.SetColumn(del, 2);
            row.Children.Add(del);
            list.Children.Add(row);
        }
        d.SetBody(K.Col(10, K.Row(6, K.Muted(L.T("grants.hint"), wrap: true), K.Info(L.T("grants.info"))), K.Scroll(list), K.Left(K.Button(L.T("grants.add"), () => AddRow("", "read"), "add", BtnKind.Ghost))));
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.AddButton(L.T("common.save"), () => Ui.Run(async () =>
        {
            d.ClearError();
            var items = new JArr();
            foreach (var row in list.Children.OfType<Grid>())
                if (row.Tag is ValueTuple<Field, ComboBox> t && t.Item1.Text.Trim().Length > 0)
                    items.Add(Json.O("path", t.Item1.Text.Trim(), "perm", K.ComboValue(t.Item2)));
            try
            {
                await save(items);
                d.Accept();
            }
            catch (Exception e) { d.ShowError(e); }
        }), BtnKind.Primary);
        d.Loaded += (_, _) => Ui.Run(async () =>
        {
            try
            {
                foreach (var g in await load()) AddRow(g.Str("path"), g.Str("perm"));
                if (list.Children.Count == 0) AddRow("/", "read");
            }
            catch (Exception e) { d.ShowError(e); }
        });
        d.ShowModal();
    }
}

/// <summary>
/// 个人与 MCP 令牌（Web views/me/*）：本机所有者说明 / 改密码、两步验证与恢复码、登录设备；MCP 令牌新建（只显示一次）、
/// 授权范围编辑、吊销；AI 客户端接入配置（Claude Code、Cursor、Codex 等）一键复制。
/// </summary>
internal sealed class TokensPage : Page
{
    public override string Id => "tokens";
    public override string Title => L.T("nav.tokens");

    private Table table = null!;
    private Table sessions = null!;
    private readonly Border me = new();

    protected override void Build()
    {
        table = new Table(new[]
        {
            new Column { Header = L.T("tokens.col_name"), SortKey = r => r.Str("name"), Cell = r => K.Row(8, K.Icon("key", 15, r.Bool("expired") || Fmt.Time(r["revoked"]) != null ? TK.Text3 : TK.Accent), K.Grow(K.Col(1, K.Text(r.Str("name"), 12.5), r.Str("note").Length > 0 ? K.Text(r.Str("note"), 11, TK.Text3) : null))) },
            Column.Text(L.T("tokens.col_prefix"), r => r.Str("token_hint").Length > 0 ? r.Str("token_hint") + "…" : "lmd_…", 110, null, TK.Text2, mono: true),
            Column.Text(L.T("tokens.col_scope"), r => ScopeText(r.ObjOrEmpty("scope")), 0, null, TK.Text2),
            Column.Text(L.T("tokens.col_expires"), r => Fmt.Time(r["expires"]) is { } t ? Fmt.Date(t) : L.T("tokens.never"), 140, null, TK.Text2),
            Column.Text(L.T("tokens.col_used"), r => Fmt.Time(r["last_used"]) is { } t ? Fmt.Date(t) : L.T("tokens.unused"), 140, null, TK.Text2),
        });
        table.RowHeight = 40;
        table.Activated += t => TokenEditor.Open(t, Reload);
        table.MenuFor = sel => sel.Count == 0 ? new MenuSpec?[] { new(L.T("tokens.add"), () => TokenEditor.Open(null, Reload), "add") } : new MenuSpec?[]
        {
            new(L.T("tokens.edit_scope"), () => TokenEditor.Open(sel[0], Reload), "edit"),
            new(L.T("tokens.snippets"), () => SnippetsDialog.Open(""), "code"),
            MenuSpec.Sep,
            new(L.T("tokens.revoke"), () => Revoke(sel[0]), "delete", Danger: true),
        };
        table.SetEmpty(EmptyState.Make("key", L.T("tokens.empty"), L.T("tokens.empty_detail"), K.Primary(L.T("tokens.add"), () => TokenEditor.Open(null, Reload), "add")));
        sessions = new Table(new[]
        {
            Column.Text(L.T("me.col_client"), r => r.Str("ua", r.Str("client")) + (r.Bool("current") ? " · " + L.T("me.current") : ""), 0),
            Column.Text("IP", r => r.Str("ip"), 140, null, TK.Text2, mono: true),
            Column.Text(L.T("me.col_seen"), r => Fmt.Date(r["last_seen"]), 150, null, TK.Text2),
        });
        sessions.MenuFor = sel => sel.Count == 0 || sel[0].Bool("current") ? Array.Empty<MenuSpec?>() : new MenuSpec?[]
        {
            new(L.T("me.revoke_session"), () => Run(() => Api.Delete("/me/sessions/" + Api.Encode(sel[0].Str("id")))), "close"),
        };
        sessions.Height = 160;
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.Children.Add(Hint(L.T("win.tokens.hint"), L.T("tokens.info")));
        Grid.SetRow(table, 1);
        g.Children.Add(table);
        var bottom = K.Box(me, null, 0, TK.Border, new Thickness(16, 10, 16, 12), new Thickness(0, 1, 0, 0));
        Grid.SetRow(bottom, 2);
        g.Children.Add(bottom);
        Content.Child = g;
    }

    public override IEnumerable<UIElement?> Toolbar() => new UIElement?[]
    {
        K.ToolButton(L.T("tokens.snippets"), "code", () => SnippetsDialog.Open("")),
        K.ToolButton(L.T("tokens.add"), "add", () => TokenEditor.Open(null, Reload)),
        K.IconButton("refresh", L.T("common.refresh"), Reload),
    };

    /// <summary>授权范围的一行说明</summary>
    public static string ScopeText(JObj scope)
    {
        var parts = scope.ArrOrEmpty("storages").Objs().Select(g => $"{g.Str("path")} {L.T("perm." + g.Str("perm"))}").ToList();
        if (parts.Count == 0) parts.Add(L.T("tokens.no_access"));
        if (scope.ArrOrEmpty("host_paths").Count > 0) parts.Add(L.T("tokens.host_paths", "n", scope.ArrOrEmpty("host_paths").Count));
        if (scope.Bool("manage")) parts.Add(L.T("tokens.scope_manage"));
        if (scope.Bool("purge")) parts.Add(L.T("tokens.scope_purge"));
        return string.Join("，", parts);
    }

    protected override async Task Load()
    {
        var list = await Api.Items("/me/tokens");
        table.SetRows(list.Where(t => Fmt.Time(t["revoked"]) == null));
        if (AppState.IsLocalOwner)
        {
            me.Child = K.Row(8, K.Icon("user", 15, TK.Text2), K.Grow(K.Text(L.T("me.local_owner"), 12, TK.Text2, wrap: true)), K.Info(L.T("me.local_owner_info")));
            return;
        }
        var info = await Api.Get("/me");
        try { sessions.SetRows(await Api.Items("/me/sessions")); }
        catch { }
        var user = info.Obj("user") ?? info;
        me.Child = K.Col(10,
            K.Row(10, K.Semi(L.T("me.title"), 13), K.Text(user.Str("display_name", user.Str("username")), 12, TK.Text2), K.Spacer(),
                K.Button(L.T("me.change_password"), ChangePassword, "key"),
                info.Bool("totp_enabled") || user.Bool("totp_enabled") ? K.Button(L.T("me.recovery_codes"), Recovery, "shield") : null),
            info.Bool("totp_enabled") || user.Bool("totp_enabled") ? K.Faint(L.T("me.totp_on", "n", info.Int("recovery_left"))) : null,
            K.Semi(L.T("me.sessions"), 12), sessions);
    }

    private void ChangePassword()
    {
        var d = new Dialog(L.T("me.change_password"), 460);
        var cur = new PasswordField();
        var n1 = new PasswordField();
        var n2 = new PasswordField();
        d.SetBody(K.Col(0, K.FormRow(L.T("me.current_password"), cur), K.FormRow(L.T("me.new_password"), n1, L.T("users.password_rule")), K.FormRow(L.T("me.repeat_password"), n2)));
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.AddButton(L.T("common.save"), () => Ui.Run(async () =>
        {
            if (n1.Password != n2.Password)
            {
                d.ShowError(L.T("me.password_mismatch"));
                return;
            }
            try
            {
                await Api.Patch("/me", Json.O("current_password", cur.Password, "new_password", n1.Password));
                d.Accept();
            }
            catch (Exception e) { d.ShowError(e); }
        }), BtnKind.Primary);
        d.ShowModal();
    }

    private void Recovery()
    {
        if (!Dialogs.Confirm(L.T("me.recovery_codes"), L.T("me.recovery_confirm"), L.T("me.regenerate"), danger: true)) return;
        Ui.Run(async () =>
        {
            try
            {
                var r = await Api.Post("/me/recovery-codes");
                RecoveryCodes.Show(r.Strs("recovery_codes"));
            }
            catch (Exception e) { Dialogs.Error(L.T("common.failed"), Errors.Text(e)); }
        });
    }

    private void Revoke(JObj t)
    {
        if (!Dialogs.Confirm(L.T("tokens.revoke_title", "name", t.Str("name")), L.T("tokens.revoke_detail"), L.T("tokens.revoke"), danger: true)) return;
        Run(() => Api.Delete($"/me/tokens/{t.Long("id")}"));
    }
}

internal static class RecoveryCodes
{
    public static void Show(List<string> codes)
    {
        var d = new Dialog(L.T("setup.step_codes"), 460);
        var text = string.Join("\n", codes);
        var box = K.Box(K.Selectable(text, 13, TK.Text, mono: true), TK.CodeBg, 6, null, new Thickness(12, 10, 12, 10));
        d.SetBody(K.Col(10, K.Text(L.T("setup.codes_hint"), 12.5, TK.Text2, wrap: true), box));
        d.AddButton(L.T("common.copy"), () => Clipboard2.SetText(text));
        d.AddButton(L.T("common.done"), d.Accept, BtnKind.Primary);
        d.ShowModal();
    }
}

/// <summary>新建 / 编辑 MCP 令牌（授权范围：存储路径与权限、允许管理、允许永久删除、有效期）</summary>
internal static class TokenEditor
{
    public static void Open(JObj? token, Action saved)
    {
        var d = new Dialog(token == null ? L.T("tokens.add") : L.T("tokens.edit_scope"), 600);
        var scope = token?.ObjOrEmpty("scope") ?? Json.O("storages", Json.A(Json.O("path", "/", "perm", "read")), "host_paths", new JArr(), "manage", false, "purge", false);
        var name = new Field(token?.Str("name") ?? "", "Claude Code");
        var note = new Field(token?.Str("note") ?? "");
        var grants = new StackPanel();
        void AddRow(string path, string perm)
        {
            var p = new Field(path, "/", mono: true);
            var c = K.Combo(GrantsDialog.Perms.Select(x => (x.Item1, L.T("perm." + x.Item1))), perm.Length > 0 ? perm : "read", null, 110);
            Grid? row = null;
            var del = K.IconButton("delete", L.T("common.delete"), () => grants.Children.Remove(row!), 14);
            row = new Grid { Margin = new Thickness(0, 0, 0, 6), Tag = (p, c) };
            row.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
            row.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
            row.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
            row.Children.Add(p);
            c.Margin = new Thickness(6, 0, 4, 0);
            Grid.SetColumn(c, 1);
            row.Children.Add(c);
            Grid.SetColumn(del, 2);
            row.Children.Add(del);
            grants.Children.Add(row);
        }
        foreach (var g in scope.ArrOrEmpty("storages").Objs()) AddRow(g.Str("path"), g.Str("perm"));
        var manage = K.Check(L.T("tokens.manage"), scope.Bool("manage"));
        var purge = K.Check(L.T("tokens.purge"), scope.Bool("purge"));
        var expiry = K.Combo(new[] { ("30", L.T("tokens.exp_30")), ("90", L.T("tokens.exp_90")), ("365", L.T("tokens.exp_365")), ("0", L.T("tokens.never")) }, "90", null, 140);
        d.SetBody(K.Col(0,
            K.FormRow(L.T("tokens.col_name"), name),
            K.FormRow(L.T("tokens.note"), note),
            K.FormRow(L.T("tokens.storages"), K.Col(4, grants, K.Left(K.Button(L.T("grants.add"), () => AddRow("", "read"), "add", BtnKind.Ghost))), L.T("grants.info"), top: true),
            K.FormRow("", K.Col(6, K.Row(4, manage, K.Info(L.T("tokens.manage_info"))), K.Row(4, purge, K.Info(L.T("tokens.purge_info"))))),
            token == null ? K.FormRow(L.T("tokens.col_expires"), K.Left(expiry)) : null), scroll: true);
        d.AddButton(L.T("common.cancel"), d.Cancel);
        d.AddButton(token == null ? L.T("common.create") : L.T("common.save"), () => Ui.Run(async () =>
        {
            d.ClearError();
            var items = new JArr();
            foreach (var row in grants.Children.OfType<Grid>())
                if (row.Tag is ValueTuple<Field, ComboBox> t && t.Item1.Text.Trim().Length > 0)
                    items.Add(Json.O("path", t.Item1.Text.Trim(), "perm", K.ComboValue(t.Item2)));
            var sc = Json.O("storages", items, "host_paths", scope.ArrOrEmpty("host_paths"), "manage", manage.IsChecked == true, "purge", purge.IsChecked == true);
            try
            {
                if (token != null)
                {
                    await AppState.Api.Patch($"/me/tokens/{token.Long("id")}", Json.O("name", name.Text.Trim(), "note", note.Text.Trim(), "scope", sc));
                    d.Accept();
                    saved();
                    return;
                }
                var b = Json.O("name", name.Text.Trim(), "note", note.Text.Trim(), "scope", sc);
                var days = int.Parse(K.ComboValue(expiry), CultureInfo.InvariantCulture);
                if (days == 0) b["never_expire"] = true;
                else b["expires_at"] = Fmt.Rfc3339(DateTime.UtcNow.AddDays(days));
                var r = await AppState.Api.Post("/me/tokens", b);
                d.Accept();
                saved();
                Created(r.Str("token"));
            }
            catch (Exception e) { d.ShowError(e); }
        }), BtnKind.Primary);
        d.ShowModal();
    }

    /// <summary>令牌只显示这一次：明文 + 接入片段</summary>
    public static void Created(string token)
    {
        var d = new Dialog(L.T("tokens.created_title"), 640);
        var box = K.Box(K.Row(8, K.Grow(K.Selectable(token, 13, TK.Text, mono: true)), K.Button(L.T("common.copy"), () => Clipboard2.SetText(token), "copy")), TK.CodeBg, 6, null, new Thickness(12, 8, 8, 8));
        d.SetBody(K.Col(12, K.Row(6, K.Icon("warning", 14, TK.Warning), K.Grow(K.Text(L.T("tokens.once"), 12.5, TK.Text, wrap: true))), box, SnippetsDialog.Panel(token)), scroll: true);
        d.AddButton(L.T("common.done"), d.Accept, BtnKind.Primary);
        d.ShowModal();
    }
}

/// <summary>AI 客户端接入配置片段（本机 stdio / 远程 HTTP，与 lemuni-drive token create 生成的一致）</summary>
internal static class SnippetsDialog
{
    public static void Open(string token)
    {
        var d = new Dialog(L.T("tokens.snippets"), 680, 600, resizable: true);
        d.SetBody(Panel(token), scroll: true);
        d.AddButton(L.T("common.close"), d.Accept, BtnKind.Primary);
        d.ShowModal();
    }

    public static FrameworkElement Panel(string token)
    {
        var mode = new Segmented(new[] { ("local", L.T("tokens.mode_local")), ("remote", L.T("tokens.mode_remote")) }, "local");
        var list = new StackPanel();
        void Render()
        {
            list.Children.Clear();
            var url = AppState.Server.Str("public_url");
            if (url.Length == 0 && AppState.Server.Str("listen").Length > 0) url = "http://" + AppState.Server.Str("listen");
            if (url.Length > 0) url = url.TrimEnd('/') + "/mcp";
            var dataDir = PipeHttp.CleanPath(Paths.DataDir).Equals(PipeHttp.CleanPath(Paths.DefaultDataDir), StringComparison.OrdinalIgnoreCase) ? null : Paths.DataDir;
            var items = mode.Value == "remote" ? McpSnippets.Make("", null, token, url.Length > 0 ? url : "https://drive.example.com/mcp") : McpSnippets.Make(Paths.CorePath ?? "lemuni-drive", dataDir, token, null);
            foreach (var s in items)
            {
                var text = s.Text;
                var head = K.Row(8, K.Semi(s.Client, 12.5), K.Faint(L.IsZh ? s.WhereZh : s.WhereEn), K.Spacer(), K.Button(L.T("common.copy"), () => Clipboard2.SetText(text), "copy", BtnKind.Ghost));
                var code = K.Box(K.Selectable(text, 11.5, TK.Text, mono: true, wrap: true), TK.CodeBg, 6, null, new Thickness(10, 8, 10, 8));
                list.Children.Add(K.Margin(K.Col(4, head, code), 0, 0, 0, 12));
            }
        }
        mode.Changed += _ => Render();
        Render();
        return K.Col(10, K.Row(8, K.Left(mode), K.Info(L.T("tokens.connect_info"))), list);
    }
}

/// <summary>审计（Web views/admin/AuditView.vue）：检索、筛选、导出 CSV</summary>
internal sealed class AuditPage : Page
{
    public override string Id => "audit";
    public override string Title => L.T("nav.audit");
    public override bool Searchable => true;
    public override string SearchPlaceholder => L.T("audit.search_ph");

    private Table table = null!;
    private string text = "", source = "", result = "", cursor = "";
    private readonly List<JObj> rows = new();
    private Btn more = null!;

    protected override void Build()
    {
        table = new Table(new[]
        {
            Column.Text(L.T("audit.col_time"), r => Fmt.Date(r["at"]), 140, r => Fmt.Time(r["at"]) ?? DateTime.MinValue, TK.Text2),
            Column.Text(L.T("audit.col_user"), r => r.Str("username").Length > 0 ? r.Str("username") : L.T("side.local_owner"), 110),
            Column.Text(L.T("audit.col_source"), r => r.Str("source"), 70, null, TK.Text2),
            new Column
            {
                // 有显示文案的动作（audit.action.<动作>，如访问链接 link.public）显示文案，其余照旧显示动作代码
                Header = L.T("audit.col_action"), Width = 150, SortKey = r => r.Str("action"),
                Cell = r => L.Has("audit.action." + r.Str("action"))
                    ? K.Tip(K.Text(L.T("audit.action." + r.Str("action")), 12, TK.Text), r.Str("action"))
                    : K.Text(r.Str("action"), 12, TK.Text, mono: true),
            },
            Column.Text(L.T("audit.col_path"), r => r.Str("path") + (r.Str("path2").Length > 0 ? " → " + r.Str("path2") : ""), 0, null, TK.Text2),
            new Column { Header = L.T("audit.col_result"), Width = 80, Cell = r => K.Left(r.Bool("ok") ? K.Badge(L.T("audit.ok"), TK.Success, TK.SuccessSoft) : K.Badge(L.T("audit.failed"), TK.Danger, TK.DangerSoft)) },
        });
        table.TipFor = r => string.Join("\n", new[] { r.Str("error"), r.Str("ip").Length > 0 ? "IP " + r.Str("ip") : "", r.Str("detail") }.Where(x => x.Length > 0));
        table.MenuFor = sel => sel.Count == 0 ? Array.Empty<MenuSpec?>() : new MenuSpec?[] { new(L.T("audit.copy_detail"), () => Clipboard2.SetText(Json.Pretty(sel[0])), "copy") };
        table.SetEmpty(EmptyState.Make("audit", L.T("audit.empty")));
        var src = K.Combo(new[] { ("", L.T("audit.all_sources")), ("local", "local"), ("web", "web"), ("client", "client"), ("mcp", "mcp"), ("job", "job"), ("system", "system") }, "", v =>
        {
            source = v;
            Reload();
        }, 130);
        var res = K.Combo(new[] { ("", L.T("audit.all_results")), ("ok", L.T("audit.ok")), ("failed", L.T("audit.failed")) }, "", v =>
        {
            result = v;
            Reload();
        }, 120);
        more = K.Button(L.T("audit.more"), () => Ui.Run(() => Fetch(true)), "down", BtnKind.Ghost);
        var head = K.Margin(K.Row(8, src, res, K.Spacer(), more), 16, 10, 16, 8);
        var g = new Grid();
        g.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
        g.RowDefinitions.Add(new RowDefinition { Height = new GridLength(1, GridUnitType.Star) });
        g.Children.Add(head);
        Grid.SetRow(table, 1);
        g.Children.Add(table);
        Content.Child = g;
    }

    public override IEnumerable<UIElement?> Toolbar() => new UIElement?[]
    {
        K.ToolButton(L.T("audit.export"), "export", Export),
        K.IconButton("refresh", L.T("common.refresh"), Reload),
    };

    public override void Search(string q)
    {
        text = q;
        Reload();
    }

    private Dictionary<string, string?> Query(bool next) => Api.Q("q", text.Length > 0 ? text : null, "source", source.Length > 0 ? source : null,
        "result", result.Length > 0 ? result : null, "limit", "200", "cursor", next && cursor.Length > 0 ? cursor : null);

    protected override Task Load() => Fetch(false);

    private async Task Fetch(bool next)
    {
        var r = await Api.Get("/admin/audit", Query(next));
        if (!next) rows.Clear();
        rows.AddRange(r.ArrOrEmpty("items").Objs());
        cursor = r.Str("next_cursor");
        more.Visibility = cursor.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        table.SetRows(rows);
    }

    private void Export()
    {
        var file = LocalDialogs.SaveFile(L.T("audit.export"), "lemuni-drive-audit.csv", "CSV|*.csv");
        if (file == null) return;
        Ui.Run(async () =>
        {
            try
            {
                var q = Query(false);
                q["limit"] = "100000";
                q.Remove("cursor");
                using var resp = await PipeHttp.SendAsync("GET", Api.Target("/admin/audit/export.csv", q), new[] { new KeyValuePair<string, string>("Accept", "text/csv") }, null, 120000, CancellationToken.None);
                var data = await resp.ReadAllAsync(CancellationToken.None, 512L * 1024 * 1024);
                if (!resp.Head.Ok) Api.Decode(resp.Head, data);
                System.IO.File.WriteAllBytes(file, data);
                Toast.Success(file);
            }
            catch (Exception e) { Dialogs.Error(L.T("common.failed"), Errors.Text(e)); }
        });
    }
}
